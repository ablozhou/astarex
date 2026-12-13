package store

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/zeebo/blake3"
)

// LocalFSAdapter implements RootStore and PrefixLister on a local or mounted filesystem.
type LocalFSAdapter struct {
	rootDir string
}

// The lock file must stay in place. Closing its handle releases the OS lock,
// including on process exit. All writers to this pool must use this protocol.
func (l *LocalFSAdapter) lockCAS(ctx context.Context) (*os.File, error) {
	f, err := os.OpenFile(filepath.Join(l.rootDir, ".ax-cas.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, err
		}
		if ok {
			return f, nil
		}
		select {
		case <-ctx.Done():
			f.Close()
			return nil, ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// NewLocalFSAdapter creates a LocalFSAdapter rooted at rootDir.
func NewLocalFSAdapter(rootDir string) (*LocalFSAdapter, error) {
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	return &LocalFSAdapter{rootDir: abs}, nil
}

func (l *LocalFSAdapter) keyPath(key string) (string, error) {
	cleaned := filepath.Clean(filepath.FromSlash(strings.TrimPrefix(key, "/")))
	if strings.EqualFold(cleaned, ".ax-cas.lock") || cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", fmt.Errorf("store: invalid key %q", key)
	}
	full := filepath.Join(l.rootDir, cleaned)
	rel, err := filepath.Rel(l.rootDir, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("store: key escapes root %q", key)
	}
	return full, nil
}

func computeETag(data []byte) string {
	sum := blake3.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (l *LocalFSAdapter) PutChunk(ctx context.Context, key string, r io.Reader, size int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p, err := l.keyPath(key)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}
	if err := l.atomicWrite(p, data); err != nil {
		return "", err
	}
	return computeETag(data), nil
}

func (l *LocalFSAdapter) PutIfAbsent(ctx context.Context, key string, r io.Reader, size int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p, err := l.keyPath(key)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}

	lock, err := l.lockCAS(ctx)
	if err != nil {
		return "", err
	}
	defer lock.Close()

	if _, err := os.Stat(p); err == nil {
		return "", ErrAlreadyExists
	} else if !os.IsNotExist(err) {
		return "", err
	}

	if err := l.atomicWrite(p, data); err != nil {
		return "", err
	}
	return computeETag(data), nil
}

func (l *LocalFSAdapter) PutIfMatch(ctx context.Context, key string, expectedETag string, r io.Reader, size int64) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	p, err := l.keyPath(key)
	if err != nil {
		return "", err
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}

	lock, err := l.lockCAS(ctx)
	if err != nil {
		return "", err
	}
	defer lock.Close()

	existing, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrNotFound
		}
		return "", err
	}
	curETag := computeETag(existing)
	if curETag != expectedETag {
		return "", ErrPreconditionFailed
	}

	if err := l.atomicWrite(p, data); err != nil {
		return "", err
	}
	return computeETag(data), nil
}

func (l *LocalFSAdapter) atomicWrite(targetPath string, data []byte) error {
	dir := filepath.Dir(targetPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".ax-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, targetPath); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func (l *LocalFSAdapter) GetChunk(ctx context.Context, key string) (io.ReadCloser, ChunkMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, ChunkMeta{}, err
	}
	p, err := l.keyPath(key)
	if err != nil {
		return nil, ChunkMeta{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ChunkMeta{}, ErrNotFound
		}
		return nil, ChunkMeta{}, err
	}
	etag := computeETag(data)
	meta := ChunkMeta{
		CID:  filepath.Base(key),
		Size: int64(len(data)),
		ETag: etag,
	}
	return io.NopCloser(bytes.NewReader(data)), meta, nil
}

func (l *LocalFSAdapter) GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if offset < 0 || length < 0 {
		return nil, fmt.Errorf("store: invalid range offset=%d length=%d", offset, length)
	}
	p, err := l.keyPath(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, err
	}
	return &limitedFileReadCloser{
		f: f,
		r: io.LimitReader(f, length),
	}, nil
}

type limitedFileReadCloser struct {
	f *os.File
	r io.Reader
}

func (l *limitedFileReadCloser) Read(p []byte) (int, error) { return l.r.Read(p) }
func (l *limitedFileReadCloser) Close() error               { return l.f.Close() }

func (l *LocalFSAdapter) DeleteChunk(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := l.keyPath(key)
	if err != nil {
		return err
	}
	err = os.Remove(p)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

func (l *LocalFSAdapter) HeadChunk(ctx context.Context, key string) (ChunkMeta, error) {
	if err := ctx.Err(); err != nil {
		return ChunkMeta{}, err
	}
	p, err := l.keyPath(key)
	if err != nil {
		return ChunkMeta{}, err
	}
	data, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return ChunkMeta{}, ErrNotFound
		}
		return ChunkMeta{}, err
	}
	return ChunkMeta{
		CID:  filepath.Base(key),
		Size: int64(len(data)),
		ETag: computeETag(data),
	}, nil
}

func (l *LocalFSAdapter) ListPrefix(ctx context.Context, prefix string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cleanPref := strings.TrimPrefix(filepath.ToSlash(prefix), "/")
	var keys []string
	err := filepath.WalkDir(l.rootDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Name() == ".ax-cas.lock" || strings.HasPrefix(d.Name(), ".ax-tmp-") {
			return nil
		}
		rel, err := filepath.Rel(l.rootDir, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		if strings.HasPrefix(slashRel, cleanPref) {
			keys = append(keys, slashRel)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(keys)
	return keys, nil
}
