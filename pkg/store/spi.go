package store

import (
	"context"
	"errors"
	"io"
)

var (
	ErrNotFound           = errors.New("store: chunk not found")
	ErrPreconditionFailed = errors.New("store: precondition failed (etag mismatch)")
	ErrAlreadyExists      = errors.New("store: chunk already exists")
	ErrUnavailable        = errors.New("store: backend unavailable")
)

type ChunkMeta struct {
	CID  string
	Size int64
	ETag string
}

// ChunkStoreSPI stores immutable objects. Index primaries also implement RootStore.
type ChunkStoreSPI interface {
	PutChunk(ctx context.Context, key string, r io.Reader, size int64) (etag string, err error)
	GetChunk(ctx context.Context, key string) (io.ReadCloser, ChunkMeta, error)
	GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	DeleteChunk(ctx context.Context, key string) error
	HeadChunk(ctx context.Context, key string) (ChunkMeta, error)
}

// RootStore extends ChunkStoreSPI with atomic conditional create and CAS update.
type RootStore interface {
	ChunkStoreSPI
	PutIfAbsent(ctx context.Context, key string, r io.Reader, size int64) (etag string, err error)
	PutIfMatch(ctx context.Context, key string, expectedETag string, r io.Reader, size int64) (etag string, err error)
}

// PrefixLister lists object keys matching a prefix (used for vault recovery pools).
type PrefixLister interface {
	ListPrefix(ctx context.Context, prefix string) ([]string, error)
}
