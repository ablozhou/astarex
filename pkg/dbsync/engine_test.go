package dbsync

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testView struct {
	objects map[string][]byte
	fail    bool
}

func (v *testView) Check(k string, content []byte) error {
	b, ok := v.objects[k]
	if !ok {
		return fs.ErrNotExist
	}
	if !bytes.Equal(content, b) {
		return errors.New("block mismatch")
	}
	return nil
}
func (v *testView) Open(_ context.Context, k string) (io.ReadCloser, error) {
	b, ok := v.objects[k]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}
func (v *testView) Publish(_ context.Context, objects map[string]io.Reader) error {
	pending := map[string][]byte{}
	for k, r := range objects {
		b, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		pending[k] = b
	}
	if v.fail {
		return io.ErrUnexpectedEOF
	}
	for k, b := range pending {
		v.objects[k] = b
	}
	return nil
}

type testAdapter struct{}

func (testAdapter) Name() string { return "test" }
func (testAdapter) Snapshot(_ context.Context, content, dst string) error {
	return os.WriteFile(dst, []byte(content), 0600)
}
func (testAdapter) Check(context.Context, string) (int, error) { return 1, nil }

func TestFailureKeepsLastCompleteImage(t *testing.T) {
	ctx := t.Context()
	view := &testView{objects: map[string][]byte{}}
	engine := Engine{Store: view, Adapter: testAdapter{}}
	dir := t.TempDir()
	first, err := engine.Push(ctx, "first")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Pull(ctx, dir); err != nil {
		t.Fatal(err)
	}
	view.fail = true
	if _, err = engine.Push(ctx, "second"); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if string(view.objects[latest]) != first.Version {
		t.Fatal("failed push advanced latest")
	}
	view.fail = false
	second, err := engine.Push(ctx, strings.Repeat("b", blockSize)+"tail")
	if err != nil {
		t.Fatal(err)
	}
	key := "blocks/" + digest([]byte("tail"))
	view.objects[key] = []byte("fail")
	if _, err = engine.Push(ctx, strings.Repeat("b", blockSize)+"tail"); err == nil {
		t.Fatal("reused a mismatched block")
	}
	if _, err = engine.Pull(ctx, dir); err == nil {
		t.Fatal("accepted corrupt last block")
	}
	if _, err = os.Stat(filepath.Join(dir, second.Version+".db")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	current, err := os.ReadFile(filepath.Join(dir, "CURRENT"))
	if err != nil || string(current) != first.Version {
		t.Fatal(string(current), err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal("temporary files leaked", entries, err)
	}
	target := filepath.Join(dir, "restore.db")
	if err = os.WriteFile(target+"-wal", []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Restore(ctx, first.Version, target); !errors.Is(err, fs.ErrExist) {
		t.Fatal(err)
	}
	if err = os.Remove(target + "-wal"); err != nil {
		t.Fatal(err)
	}
	if _, err = engine.Restore(ctx, first.Version, target); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(target)
	if err != nil || string(data) != "first" {
		t.Fatal(string(data), err)
	}
}

func TestRepeatedBlocksAndShrink(t *testing.T) {
	ctx := t.Context()
	view := &testView{objects: map[string][]byte{}}
	engine := Engine{Store: view, Adapter: testAdapter{}}
	data := strings.Repeat("x", blockSize)
	first, err := engine.Push(ctx, data+data)
	if err != nil || first.Total != 2 || first.Transferred != 1 {
		t.Fatal(first, err)
	}
	second, err := engine.Push(ctx, data)
	if err != nil || second.Version == first.Version || second.Transferred != 0 {
		t.Fatal(second, err)
	}
	dir := t.TempDir()
	result, err := engine.Pull(ctx, dir)
	if err != nil || result.Total != 1 {
		t.Fatal(result, err)
	}
	info, err := os.Stat(filepath.Join(dir, second.Version+".db"))
	if err != nil || info.Size() != blockSize {
		t.Fatal(info, err)
	}
}
