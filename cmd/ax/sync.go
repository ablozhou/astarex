package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/uri"
)

func cmdPull(ctx context.Context, args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: ax pull <ax://dir> <local-dir>")
	}
	c, cfg, err := loadLocalClient()
	if err != nil {
		return err
	}
	return pullDirectory(ctx, c, cfg, args[0], args[1])
}

func pullDirectory(ctx context.Context, c *fabric.FabricClient, cfg uri.Config, remote, localRoot string) error {
	rootAddr, err := uri.Parse(remote, cfg)
	if err != nil {
		return err
	}
	info, err := c.Stat(ctx, rootAddr.String())
	if err != nil {
		return err
	}
	if !info.IsDir {
		return fabric.ErrNotDirectory
	}
	if err := os.MkdirAll(localRoot, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(localRoot)
	if err != nil {
		return err
	}
	defer root.Close()

	var filesPulled int
	var totalBytes int64

	var walkRemote func(dirAddr *uri.Address, localDir string) error
	walkRemote = func(dirAddr *uri.Address, localDir string) error {
		items, err := c.List(ctx, dirAddr.String())
		if err != nil {
			return err
		}
		for _, it := range items {
			if err := ctx.Err(); err != nil {
				return err
			}
			itemAddr, err := uri.Parse(it.URI, cfg)
			if err != nil {
				return err
			}
			base := path.Base(itemAddr.Path)
			if !filepath.IsLocal(base) || strings.ContainsAny(base, "\\/:") || path.Dir(itemAddr.Path) != dirAddr.Path {
				return fmt.Errorf("unsafe remote path %q", itemAddr.Path)
			}
			targetPath := filepath.Join(localDir, base)
			if it.IsDir {
				if err := root.MkdirAll(targetPath, 0o755); err != nil {
					return err
				}
				if err := walkRemote(itemAddr, targetPath); err != nil {
					return err
				}
				continue
			}

			rc, err := c.Open(ctx, it.URI)
			if err != nil {
				return err
			}
			n, err := writePulledFile(root, targetPath, rc)
			closeErr := rc.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			filesPulled++
			totalBytes += n
		}
		return nil
	}

	if err := walkRemote(rootAddr, "."); err != nil {
		return err
	}
	fmt.Printf("Pulled %d file(s) (%d bytes) from %s -> %s\n", filesPulled, totalBytes, rootAddr.String(), localRoot)
	return nil
}

// Stage each download beside its destination so read failures leave it intact.
// Root confines all filesystem operations even when existing symlinks are present.
func writePulledFile(root *os.Root, target string, src io.Reader) (int64, error) {
	tmp := filepath.Join(filepath.Dir(target), ".ax-pull-"+rand.Text())
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, err
	}
	defer root.Remove(tmp)
	n, err := io.Copy(f, src)
	closeErr := f.Close()
	if err != nil {
		return n, err
	}
	if closeErr != nil {
		return n, closeErr
	}
	return n, renameDownload(root, tmp, target)
}

func cmdPush(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("push", flag.ContinueOnError)
	encrypt := flags.Bool("encrypt", false, "Encrypt uploaded files")
	watch := flags.Bool("watch", false, "Keep running and upload local changes periodically")
	interval := flags.Duration("interval", 10*time.Minute, "Check interval in watch mode (e.g. 30s, 10m, 1h)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	args = flags.Args()
	if len(args) != 2 {
		return fmt.Errorf("usage: ax push [--encrypt] [--watch] [--interval 10m] <local-dir> <ax://dir>")
	}
	if *interval <= 0 {
		return fmt.Errorf("--interval must be positive")
	}
	intervalSet := false
	flags.Visit(func(f *flag.Flag) {
		if f.Name == "interval" {
			intervalSet = true
		}
	})
	if intervalSet && !*watch {
		return fmt.Errorf("--interval requires --watch")
	}
	c, cfg, err := loadLocalClient()
	if err != nil {
		return err
	}
	localRoot := args[0]
	info, err := os.Lstat(localRoot)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("push source %q is not a directory (use `ax put` for a single file)", localRoot)
	}
	destAddr, err := uri.Parse(args[1], cfg)
	if err != nil {
		return err
	}
	if !*watch {
		_, err := pushDirectory(ctx, c, localRoot, destAddr, *encrypt, nil)
		return err
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	fmt.Printf("Watching %s -> %s every %s (Ctrl+C to stop)\n", localRoot, destAddr.String(), *interval)
	ticker := time.NewTicker(*interval)
	defer ticker.Stop()
	var previous map[string]string
	return watchPush(ctx, ticker.C, func() error {
		next, err := pushDirectory(ctx, c, localRoot, destAddr, *encrypt, previous)
		if err == nil {
			previous = next
		}
		return err
	})
}

// One upload at a time. Failed attempts keep the last successful baseline and
// are retried on the next tick, including failures during the initial upload.
func watchPush(ctx context.Context, ticks <-chan time.Time, sync func() error) error {
	for {
		if ctx.Err() != nil {
			return nil
		}
		if err := sync(); err != nil && ctx.Err() == nil {
			fmt.Fprintf(os.Stderr, "push failed (will retry next interval): %v\n", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case _, ok := <-ticks:
			if !ok {
				return nil
			}
		}
	}
}

func pushDirectory(ctx context.Context, c *fabric.FabricClient, localRoot string, destAddr *uri.Address, encrypt bool, previous map[string]string) (map[string]string, error) {
	info, err := os.Lstat(localRoot)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("push source %q is not a directory", localRoot)
	}
	next := make(map[string]string)

	var batch []fabric.BatchFile
	var directories []string
	var totalBytes int64
	err = filepath.WalkDir(localRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(localRoot, p)
		if err != nil {
			return err
		}
		targetURI := destAddr.Join(filepath.ToSlash(rel)).String()
		if d.IsDir() {
			next[rel] = "directory"
			if previous[rel] != next[rel] {
				directories = append(directories, targetURI)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("unsupported source file %q (only regular files and directories are supported)", p)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		next[rel] = fmt.Sprintf("%x", sha256.Sum256(b))
		if previous[rel] == next[rel] {
			return nil
		}
		batch = append(batch, fabric.BatchFile{
			URI:     targetURI,
			Content: bytes.NewReader(b),
			Size:    int64(len(b)),
		})
		totalBytes += int64(len(b))
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(batch) == 0 && len(directories) == 0 {
		return next, nil
	}
	err = c.PutTree(ctx, batch, directories, encrypt)
	if err != nil {
		return nil, err
	}
	fmt.Printf("Pushed %d file(s) (%d bytes, encrypted=%v) from %s -> %s (1 atomic commit)\n",
		len(batch), totalBytes, encrypt, localRoot, destAddr.String())
	return next, nil
}
