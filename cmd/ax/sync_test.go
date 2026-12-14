package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/uri"
)

func TestDirectoryRoundTrip(t *testing.T) {
	for _, encrypted := range []bool{false, true} {
		t.Run(map[bool]string{false: "plain", true: "encrypted"}[encrypted], func(t *testing.T) {
			ctx := context.Background()
			t.Setenv("ASTAREX_HOME", filepath.Join(t.TempDir(), "home"))
			if err := initLegacyTest(ctx, nil); err != nil {
				t.Fatal(err)
			}
			src, dst := t.TempDir(), t.TempDir()
			for _, dir := range []string{"nested/empty", "only-empty"} {
				if err := os.MkdirAll(filepath.Join(src, dir), 0755); err != nil {
					t.Fatal(err)
				}
			}
			files := map[string][]byte{"nested/中文 name.txt": []byte("hello"), ".hidden": bytes.Repeat([]byte("data"), 6000), "zero": {}}
			for name, content := range files {
				if err := os.WriteFile(filepath.Join(src, name), content, 0644); err != nil {
					t.Fatal(err)
				}
			}
			args := []string{src, "ax://~/tree/"}
			if encrypted {
				args = append([]string{"--encrypt"}, args...)
			}
			if err := cmdPush(ctx, args); err != nil {
				t.Fatal(err)
			}
			c, _, err := loadLocalClient()
			if err != nil {
				t.Fatal(err)
			}
			for name := range files {
				info, err := c.Stat(ctx, "ax://~/tree/"+name)
				if err != nil {
					t.Fatal(err)
				}
				if info.Encrypted != encrypted {
					t.Fatalf("encryption mismatch: %s", name)
				}
			}
			// Overwrite matching files while preserving unrelated destination files.
			if err := os.WriteFile(filepath.Join(dst, ".hidden"), []byte("old"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dst, "keep"), []byte("keep"), 0644); err != nil {
				t.Fatal(err)
			}
			if err := cmdPull(ctx, []string{"ax://~/tree", dst}); err != nil {
				t.Fatal(err)
			}
			files["keep"] = []byte("keep")
			for name, want := range files {
				got, err := os.ReadFile(filepath.Join(dst, name))
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("%s: %v, content mismatch=%v", name, err, !bytes.Equal(got, want))
				}
			}
			for _, dir := range []string{"nested/empty", "only-empty"} {
				info, err := os.Stat(filepath.Join(dst, dir))
				if err != nil || !info.IsDir() {
					t.Fatalf("missing directory %s: %v", dir, err)
				}
			}
			if err := cmdPush(ctx, []string{t.TempDir(), "ax://~/empty"}); err != nil {
				t.Fatal(err)
			}
			if err := cmdPull(ctx, []string{"ax://~/empty", filepath.Join(dst, "empty")}); err != nil {
				t.Fatal(err)
			}
			missing := filepath.Join(dst, "missing")
			if err := cmdPull(ctx, []string{"ax://~/absent", missing}); !errors.Is(err, fabric.ErrNotFound) {
				t.Fatalf("missing source: %v", err)
			}
			if _, err := os.Stat(missing); !os.IsNotExist(err) {
				t.Fatal("created destination for missing source")
			}
			// A conflicting directory must abort the entire upload.
			if err := c.Put(ctx, "ax://~/conflict/nested", strings.NewReader("original"), 8); err != nil {
				t.Fatal(err)
			}
			if err := cmdPush(ctx, []string{src, "ax://~/conflict"}); err == nil {
				t.Fatal("expected conflict")
			}
			if _, err := c.Stat(ctx, "ax://~/conflict/.hidden"); !errors.Is(err, fabric.ErrNotFound) {
				t.Fatalf("partial upload: %v", err)
			}
		})
	}
}

func TestPushWatchChanges(t *testing.T) {
	ctx := context.Background()
	t.Setenv("ASTAREX_HOME", filepath.Join(t.TempDir(), "home"))
	if err := initLegacyTest(ctx, nil); err != nil {
		t.Fatal(err)
	}
	c, cfg, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	dest, err := uri.Parse("ax://~/watch", cfg)
	if err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	file := filepath.Join(src, "file")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(s), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("first")
	baseline, err := pushDirectory(ctx, c, src, dest, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Remote edit survives an unchanged local scan, proving unchanged files are skipped.
	if err := c.Put(ctx, dest.Join("file").String(), strings.NewReader("remote"), 6); err != nil {
		t.Fatal(err)
	}
	baseline, err = pushDirectory(ctx, c, src, dest, true, baseline)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		r, err := c.Open(ctx, dest.Join("file").String())
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		b, err := io.ReadAll(r)
		if err != nil || string(b) != want {
			t.Fatalf("got %q, want %q: %v", b, want, err)
		}
	}
	check("remote")
	info, err := os.Stat(file)
	if err != nil {
		t.Fatal(err)
	}
	write("other") // Same length and timestamp still counts as a change.
	if err := os.Chtimes(file, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(src, "empty"), 0755); err != nil {
		t.Fatal(err)
	}
	baseline, err = pushDirectory(ctx, c, src, dest, true, baseline)
	if err != nil {
		t.Fatal(err)
	}
	check("other")
	if info, err := c.Stat(ctx, dest.Join("empty").String()); err != nil || !info.IsDir {
		t.Fatalf("missing empty directory: %v", err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	baseline, err = pushDirectory(ctx, c, src, dest, true, baseline)
	if err != nil {
		t.Fatal(err)
	}
	check("other")
	if _, exists := baseline["file"]; exists {
		t.Fatal("deleted file retained in local baseline")
	}
}

func TestWatchPushRetriesAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ticks := make(chan time.Time, 1)
	ticks <- time.Now()
	calls := 0
	err := watchPush(ctx, ticks, func() error {
		calls++
		if calls == 1 {
			return errors.New("temporary failure")
		}
		cancel()
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d, err=%v", calls, err)
	}
	if err := watchPush(ctx, ticks, func() error { t.Fatal("called after cancellation"); return nil }); err != nil {
		t.Fatal(err)
	}
}

func TestWatchIntervalValidation(t *testing.T) {
	for _, flags := range [][]string{{"--interval", "1m"}, {"--watch", "--interval", "0s"}, {"--watch", "--interval", "-1m"}, {"--watch", "--interval", "bad"}} {
		if err := cmdPush(context.Background(), append(flags, "src", "ax://~/dst")); err == nil {
			t.Fatalf("accepted %v", flags)
		}
	}
}

type failingDownload struct{}

func (failingDownload) Read(p []byte) (int, error) { return copy(p, "partial"), io.ErrUnexpectedEOF }

func TestPullFailedReadPreservesFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file"), []byte("original"), 0644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if _, err := writePulledFile(root, "file", failingDownload{}); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "file"))
	if err != nil || string(b) != "original" {
		t.Fatalf("file changed: %q, %v", b, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("temporary file leaked: %v", err)
	}
}

func TestSyncArgumentValidation(t *testing.T) {
	for _, args := range [][]string{nil, {"one"}, {"one", "two", "three"}} {
		if err := cmdPush(context.Background(), args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("push %v: %v", args, err)
		}
		if err := cmdPull(context.Background(), args); err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("pull %v: %v", args, err)
		}
	}
}
