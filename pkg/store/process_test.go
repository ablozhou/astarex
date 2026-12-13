package store

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestProcessCAS(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if dir := os.Getenv("AX_TEST_LOCK_POOL"); dir != "" {
		fs, err := NewLocalFSAdapter(dir)
		if err != nil {
			t.Fatal(err)
		}
		if os.Getenv("AX_TEST_LOCK_CRASH") != "" {
			if _, err = fs.lockCAS(ctx); err != nil {
				t.Fatal(err)
			}
			os.Exit(17)
		}
		if tag := os.Getenv("AX_TEST_ETAG"); tag != "" {
			_, err = fs.PutIfMatch(ctx, "root", tag, strings.NewReader("update"), 6)
		} else {
			_, err = fs.PutIfAbsent(ctx, "root", strings.NewReader("init"), 4)
		}
		if errors.Is(err, ErrAlreadyExists) || errors.Is(err, ErrPreconditionFailed) {
			os.Exit(18)
		}
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	dir := t.TempDir()
	child := func(extra string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestProcessCAS$")
		cmd.Env = append(os.Environ(), "AX_TEST_LOCK_POOL="+dir, extra)
		return cmd
	}
	crash := child("AX_TEST_LOCK_CRASH=1")
	if err := crash.Run(); err == nil || crash.ProcessState.ExitCode() != 17 {
		t.Fatal(err)
	}
	for _, tag := range []string{"", computeETag([]byte("init"))} {
		a, b := child("AX_TEST_ETAG="+tag), child("AX_TEST_ETAG="+tag)
		if err := a.Start(); err != nil {
			t.Fatal(err)
		}
		if err := b.Start(); err != nil {
			t.Fatal(err)
		}
		a.Wait()
		b.Wait()
		x, y := a.ProcessState.ExitCode(), b.ProcessState.ExitCode()
		if !(x == 0 && y == 18 || x == 18 && y == 0) {
			t.Fatal(x, y)
		}
	}
}
