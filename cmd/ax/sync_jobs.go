package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ablozhou/astarex/pkg/dbsync"
	"github.com/ablozhou/astarex/pkg/dbsync/sqlite"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/uri"
	"gopkg.in/yaml.v3"
)

type syncJob struct {
	Name      string        `yaml:"name"`
	Type      string        `yaml:"type"`
	Direction string        `yaml:"direction"`
	Local     string        `yaml:"local"`
	Remote    string        `yaml:"remote"`
	Interval  time.Duration `yaml:"interval"`
	addr      *uri.Address
	previous  map[string]string
}

func readSyncJobs(config string, cfg uri.Config, watch bool, selected string) ([]syncJob, error) {
	f, err := os.Open(config)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var doc struct {
		Jobs []syncJob `yaml:"jobs"`
	}
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err = dec.Decode(&doc); err != nil {
		return nil, err
	}
	if dec.Decode(new(any)) != io.EOF || len(doc.Jobs) == 0 {
		return nil, errors.New("expected one YAML document with jobs")
	}
	var jobs []syncJob
	for i := range doc.Jobs {
		j := &doc.Jobs[i]
		if strings.TrimSpace(j.Name) == "" || (j.Type != "directory" && j.Type != "sqlite") || (j.Direction != "push" && j.Direction != "pull") {
			return nil, fmt.Errorf("job %d requires name, type (directory or sqlite) and direction (push or pull)", i+1)
		}
		if j.Interval < 0 || watch && j.Interval == 0 {
			return nil, fmt.Errorf("%s: positive interval required for --watch", j.Name)
		}
		if strings.TrimSpace(j.Local) == "" || strings.Contains(j.Local, "://") {
			return nil, fmt.Errorf("%s: expected local filesystem path", j.Name)
		}
		if !filepath.IsAbs(j.Local) {
			j.Local = filepath.Join(filepath.Dir(config), j.Local)
		}
		j.Local, err = filepath.Abs(j.Local)
		if err != nil {
			return nil, err
		}
		remotePath := strings.TrimPrefix(j.Remote, "ax://~")
		if !strings.HasPrefix(j.Remote, "ax://~/") || strings.ContainsAny(j.Remote, "\\?#") || path.Clean(remotePath) != strings.TrimSuffix(remotePath, "/") {
			return nil, fmt.Errorf("%s: use a canonical ax://~/path", j.Name)
		}
		j.addr, err = uri.Parse(j.Remote, cfg)
		if err != nil {
			return nil, err
		}
		for _, other := range doc.Jobs[:i] {
			if j.Name == other.Name {
				return nil, fmt.Errorf("duplicate job %q", j.Name)
			}
			if uri.HasPathPrefix(j.addr.Path, other.addr.Path) || uri.HasPathPrefix(other.addr.Path, j.addr.Path) ||
				localWithin(j.Local, other.Local) || localWithin(other.Local, j.Local) {
				return nil, fmt.Errorf("overlapping paths in jobs %q and %q", other.Name, j.Name)
			}
		}
		if selected == "" || selected == j.Name {
			jobs = append(jobs, *j)
		}
	}
	if len(jobs) == 0 {
		return nil, fmt.Errorf("unknown job %q", selected)
	}
	return jobs, nil
}

func localWithin(name, dir string) bool {
	rel, err := filepath.Rel(dir, name)
	return err == nil && filepath.IsLocal(rel)
}

func (j *syncJob) run(ctx context.Context, c *fabric.FabricClient, cfg uri.Config) error {
	if j.Type == "directory" {
		if j.Direction == "pull" {
			return pullDirectory(ctx, c, cfg, j.Remote, j.Local)
		}
		next, err := pushDirectory(ctx, c, j.Local, j.addr, true, j.previous)
		if err == nil {
			j.previous = next
		}
		return err
	}
	view, err := c.PinEncryptedPrefix(ctx, j.Remote)
	if err != nil {
		return err
	}
	engine := dbsync.Engine{Store: view, Adapter: sqlite.Adapter{}}
	var result dbsync.Result
	if j.Direction == "push" {
		result, err = engine.Push(ctx, j.Local)
	} else {
		result, err = engine.Pull(ctx, j.Local)
	}
	if err == nil {
		fmt.Printf("%s: %s version=%s transferred=%d total_blocks=%d\n", j.Name, j.Direction, result.Version, result.Transferred, result.Total)
	}
	return err
}

// Each job waits its own interval after completion and never overlaps itself.
func runSyncJobs(ctx context.Context, jobs []syncJob, watch bool, run func(context.Context, *syncJob) error) error {
	var wg sync.WaitGroup
	failures := make([]error, len(jobs))
	for i := range jobs {
		wg.Go(func() {
			job := &jobs[i]
			for ctx.Err() == nil {
				err := run(ctx, job)
				if err != nil {
					err = fmt.Errorf("%s: %w", job.Name, err)
					if !watch {
						failures[i] = err
						return
					}
					if ctx.Err() == nil {
						fmt.Fprintf(os.Stderr, "%v (retry in %s)\n", err, job.Interval)
					}
				}
				if !watch {
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(job.Interval):
				}
			}
		})
	}
	wg.Wait()
	if !watch && ctx.Err() != nil {
		return ctx.Err()
	}
	return errors.Join(failures...)
}

func cmdSync(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: ax sync run|restore")
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	flags := flag.NewFlagSet("sync "+args[0], flag.ContinueOnError)
	switch args[0] {
	case "run":
		config := flags.String("config", "", "Path to sync YAML")
		watch := flags.Bool("watch", false, "Repeat each job at its configured interval")
		selected := flags.String("job", "", "Only run this job")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if *config == "" || flags.NArg() != 0 {
			return errors.New("usage: ax sync run --config sync.yaml [--watch] [--job NAME]")
		}
		c, cfg, err := loadLocalClient()
		if err != nil {
			return err
		}
		jobs, err := readSyncJobs(*config, cfg, *watch, *selected)
		if err != nil {
			return err
		}
		return runSyncJobs(ctx, jobs, *watch, func(ctx context.Context, j *syncJob) error { return j.run(ctx, c, cfg) })
	case "restore":
		id := flags.String("version", "", "Version ID (default latest)")
		if err := flags.Parse(args[1:]); err != nil {
			return err
		}
		if flags.NArg() != 2 {
			return errors.New("usage: ax sync restore [--version ID] <ax://prefix> <new-file>")
		}
		c, _, err := loadLocalClient()
		if err != nil {
			return err
		}
		view, err := c.PinEncryptedPrefix(ctx, flags.Arg(0))
		if err != nil {
			return err
		}
		engine := dbsync.Engine{Store: view, Adapter: sqlite.Adapter{}}
		result, err := engine.Restore(ctx, *id, flags.Arg(1))
		if err == nil {
			fmt.Printf("Restored %s to %s\n", result.Version, flags.Arg(1))
		}
		return err
	default:
		return errors.New("usage: ax sync run|restore")
	}
}
