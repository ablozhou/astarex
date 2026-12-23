package dbsync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Restore creates a new standalone file. An empty ID selects the pinned latest.
func (e Engine) Restore(ctx context.Context, id, target string) (Result, error) {
	m, id, err := e.load(ctx, id)
	if err != nil {
		return Result{}, err
	}
	return e.materialize(ctx, m, id, target, nil)
}

// Pull maintains immutable local images. Consumers resolve CURRENT once and
// open the corresponding image read-only. A previous image remains usable.
func (e Engine) Pull(ctx context.Context, dir string) (Result, error) {
	m, id, err := e.load(ctx, "")
	if err != nil {
		return Result{}, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return Result{}, err
	}
	pointer := filepath.Join(dir, "CURRENT")
	var base *os.File
	raw, err := os.ReadFile(pointer)
	if err == nil {
		if !validID(string(raw)) {
			return Result{}, errors.New("invalid local CURRENT")
		}
		base, err = os.Open(filepath.Join(dir, string(raw)+".db"))
		if err == nil {
			defer base.Close()
		}
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return Result{}, err
	}
	target := filepath.Join(dir, id+".db")
	result := Result{Version: id, Total: len(m.Blocks)}
	if _, err = os.Lstat(target); errors.Is(err, fs.ErrNotExist) {
		result, err = e.materialize(ctx, m, id, target, base)
	} else if err == nil {
		// A previous run may have installed the image but missed the pointer swap.
		err = e.verifyLocal(ctx, m, target)
	}
	if err != nil || string(raw) == id {
		return result, err
	}
	tmp, err := os.CreateTemp(dir, ".current-*")
	if err != nil {
		return result, err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(id)
	if err = errors.Join(err, tmp.Sync(), tmp.Close(), ctx.Err()); err != nil {
		return result, err
	}
	return result, os.Rename(tmp.Name(), pointer)
}

func (e Engine) verifyLocal(ctx context.Context, m manifest, name string) error {
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() != m.Size {
		return errors.New("invalid local image")
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	buf := make([]byte, blockSize)
	for i, hash := range m.Blocks {
		if err = ctx.Err(); err != nil {
			return err
		}
		off := int64(i) * blockSize
		b := buf[:min(blockSize, m.Size-off)]
		if _, err = f.ReadAt(b, off); err != nil {
			return err
		}
		if digest(b) != hash {
			return fmt.Errorf("local image failed verification at block %d", i)
		}
	}
	return nil
}

func (e Engine) materialize(ctx context.Context, m manifest, id, target string, base *os.File) (Result, error) {
	result := Result{Version: id, Total: len(m.Blocks)}
	// Do not resurrect an old WAL or rollback journal beside a restored file.
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(target + suffix); err == nil {
			return result, fmt.Errorf("%s: %w", target+suffix, fs.ErrExist)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return result, err
		}
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".ax-restore-*")
	if err != nil {
		return result, err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	buf := make([]byte, blockSize)
	for i, hash := range m.Blocks {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		off := int64(i) * blockSize
		n := min(blockSize, m.Size-off)
		b := buf[:n]
		if base == nil || !matches(base, b, off, hash) {
			b, err = e.read(ctx, "blocks/"+hash, n)
			if err != nil {
				return result, err
			}
			if int64(len(b)) != n || digest(b) != hash {
				return result, fmt.Errorf("invalid block %d", i)
			}
			result.Transferred++
		}
		if _, err = f.Write(b); err != nil {
			return result, err
		}
	}
	if err = errors.Join(f.Sync(), f.Close()); err != nil {
		return result, err
	}
	page, err := e.Adapter.Check(ctx, f.Name())
	if err != nil {
		return result, err
	}
	if page != m.PageSize {
		return result, errors.New("restored page size mismatch")
	}
	if err = ctx.Err(); err != nil {
		return result, err
	}
	return result, installNew(f.Name(), target)
}

func matches(f *os.File, b []byte, off int64, hash string) bool {
	_, err := f.ReadAt(b, off)
	return err == nil && digest(b) == hash
}
