// Package dbsync publishes recoverable single-file snapshots to an atomic store.
package dbsync

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"time"
)

const (
	blockSize   = 1 << 20
	maxManifest = 16 << 20
	latest      = "latest"
)

// View provides a pinned baseline. Publish must reject concurrent changes.
// It must consume the readers before returning and protect names and contents.
type View interface {
	// Check returns fs.ErrNotExist for absent objects and rejects mismatches.
	Check(string, []byte) error
	Open(context.Context, string) (io.ReadCloser, error)
	Publish(context.Context, map[string]io.Reader) error
}

// Adapter exports a consistent file and returns its verified page size.
type Adapter interface {
	Name() string
	Snapshot(context.Context, string, string) error
	Check(context.Context, string) (int, error)
}

type Engine struct {
	Store   View
	Adapter Adapter
}

type manifest struct {
	Format    int       `json:"format"`
	Engine    string    `json:"engine"`
	Parent    string    `json:"parent,omitempty"`
	Created   time.Time `json:"created"`
	Size      int64     `json:"size"`
	PageSize  int       `json:"page_size"`
	BlockSize int       `json:"block_size"`
	Blocks    []string  `json:"blocks"`
}

type Result struct {
	Version     string
	Transferred int
	Total       int
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func validID(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (e Engine) read(ctx context.Context, key string, limit int64) ([]byte, error) {
	r, err := e.Store.Open(ctx, key)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, fmt.Errorf("oversized object: %s", key)
	}
	return b, nil
}

var errNoSnapshot = errors.New("no published snapshot")

func (e Engine) load(ctx context.Context, id string) (manifest, string, error) {
	var m manifest
	if id == "" {
		b, err := e.read(ctx, latest, 64)
		if errors.Is(err, fs.ErrNotExist) {
			return m, "", errNoSnapshot
		}
		if err != nil {
			return m, "", err
		}
		id = string(b)
	}
	if !validID(id) {
		return m, "", errors.New("invalid version ID")
	}
	b, err := e.read(ctx, "versions/"+id+".json", maxManifest)
	if err != nil {
		return m, "", err
	}
	if digest(b) != id || json.Unmarshal(b, &m) != nil || m.Format != 1 || m.Engine != e.Adapter.Name() ||
		m.PageSize <= 0 || m.BlockSize != blockSize || blockSize%m.PageSize != 0 || m.Size <= 0 || m.Size%int64(m.PageSize) != 0 ||
		(m.Size-1)/blockSize+1 != int64(len(m.Blocks)) || (m.Parent != "" && !validID(m.Parent)) {
		return m, "", errors.New("invalid snapshot manifest")
	}
	for _, hash := range m.Blocks {
		if !validID(hash) {
			return m, "", errors.New("invalid block ID")
		}
	}
	return m, id, nil
}

func (e Engine) Push(ctx context.Context, source string) (Result, error) {
	var result Result
	prev, parent, err := e.load(ctx, "")
	if err != nil && !errors.Is(err, errNoSnapshot) {
		return result, err
	}
	dir, err := os.MkdirTemp("", "ax-snapshot-*")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(dir)
	name := filepath.Join(dir, "image")
	if err = e.Adapter.Snapshot(ctx, source, name); err != nil {
		return result, err
	}
	page, err := e.Adapter.Check(ctx, name)
	if err != nil {
		return result, err
	}
	f, err := os.Open(name)
	if err != nil {
		return result, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return result, err
	}
	if page <= 0 || blockSize%page != 0 || info.Size() == 0 || info.Size()%int64(page) != 0 || info.Size() > int64(maxManifest/68)*blockSize {
		return result, errors.New("invalid or unsupported snapshot size")
	}
	m := manifest{Format: 1, Engine: e.Adapter.Name(), Parent: parent, Created: time.Now().UTC(), Size: info.Size(), PageSize: page, BlockSize: blockSize}
	objects := make(map[string]io.Reader)
	buf := make([]byte, blockSize)
	for off := int64(0); off < m.Size; off += blockSize {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		n := min(m.Size-off, blockSize)
		if _, err = io.ReadFull(f, buf[:n]); err != nil {
			return result, err
		}
		hash := digest(buf[:n])
		m.Blocks = append(m.Blocks, hash)
		key := "blocks/" + hash
		err := e.Store.Check(key, buf[:n])
		switch {
		case errors.Is(err, fs.ErrNotExist):
			objects[key] = io.NewSectionReader(f, off, n)
		case err != nil:
			return result, err
		}
	}
	result = Result{Version: parent, Transferred: len(objects), Total: len(m.Blocks)}
	if len(objects) == 0 && prev.Size == m.Size && prev.PageSize == page && slices.Equal(prev.Blocks, m.Blocks) {
		return result, nil
	}
	b, err := json.Marshal(m)
	if err != nil {
		return result, err
	}
	result.Version = digest(b)
	objects["versions/"+result.Version+".json"] = bytes.NewReader(b)
	objects[latest] = bytes.NewBufferString(result.Version)
	return result, e.Store.Publish(ctx, objects)
}
