package index

import (
	"encoding/json"
	"errors"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/data"
)

const (
	TargetLeafPageBytes = 512 * 1024  // 512KB target page size (within 256KB-1MB)
	MaxLeafPageBytes    = 1024 * 1024 // 1MB max page size
)

// PackRef points to a record inside an immutable Pack Object.
type PackRef struct {
	CID     string   `json:"cid"`
	Offset  int64    `json:"offset"`
	Length  int64    `json:"length"`
	PoolIDs []string `json:"pool_ids"`
}

// ChunkRef points to a striped chunk of a >4MB file.
type ChunkRef struct {
	CID           string   `json:"cid"`
	LogicalOffset int64    `json:"logical_offset"`
	LogicalSize   int64    `json:"logical_size"`
	PhysicalSize  int64    `json:"physical_size"`
	Compressed    bool     `json:"compressed"`
	Encrypted     bool     `json:"encrypted"`
	RecordDigest  string   `json:"record_digest"`
	PoolIDs       []string `json:"pool_ids"`
}

// Entry represents a logical file in the user's directory tree.
type Entry struct {
	Encryption     *data.KeyEnvelope `json:"encryption,omitempty"`
	Path           string            `json:"path"`
	Size           int64             `json:"size"`
	Layout         string            `json:"layout"` // "inline" | "packed" | "striped" | "directory"
	PolicyClass    string            `json:"policy_class"`
	PolicyGroup    string            `json:"policy_group"`
	Encrypted      bool              `json:"encrypted"`
	Compressed     bool              `json:"compressed"`
	StarMapVersion int               `json:"starmap_version"`
	ModTimeUnix    int64             `json:"mod_time_unix"`
	ExpiresAtUnix  int64             `json:"expires_at_unix,omitempty"`
	RecordDigest   string            `json:"record_digest,omitempty"`
	InlineBytes    []byte            `json:"inline_bytes,omitempty"`
	PackRef        *PackRef          `json:"pack_ref,omitempty"`
	Chunks         []ChunkRef        `json:"chunks,omitempty"`
}

// IsExpired reports whether an ephemeral entry has passed its TTL.
func (e *Entry) IsExpired(now time.Time) bool {
	return e.ExpiresAtUnix > 0 && now.Unix() > e.ExpiresAtUnix
}

// LeafPage is an immutable shard of sorted directory entries (256KB-1MB).
type LeafPage struct {
	MinPath string  `json:"min_path"`
	MaxPath string  `json:"max_path"`
	Entries []Entry `json:"entries"`
}

// PageRef is a Merkle pointer to a LeafPage stored as an immutable chunk.
type PageRef struct {
	CID            string   `json:"cid"`
	MinPath        string   `json:"min_path"`
	MaxPath        string   `json:"max_path"`
	Count          int      `json:"count"`
	PoolIDs        []string `json:"pool_ids"`
	StarMapVersion int      `json:"starmap_version"`
}

// TreeManifest is the root of the sharded Merkle Prolly Tree.
type TreeManifest struct {
	MerkleRoot string    `json:"merkle_root"`
	Pages      []PageRef `json:"pages"`
}

// MemoryTree is an in-memory map representation of a User Index tree for diffing, merging, and sharding.
type MemoryTree struct {
	Entries map[string]Entry
}

func NewMemoryTree() *MemoryTree {
	return &MemoryTree{Entries: make(map[string]Entry)}
}

func (t *MemoryTree) Clone() *MemoryTree {
	cp := NewMemoryTree()
	for k, v := range t.Entries {
		cp.Entries[k] = v
	}
	return cp
}

// SortedEntries returns all non-expired entries sorted by Path.
func (t *MemoryTree) SortedEntries(now time.Time) []Entry {
	out := make([]Entry, 0, len(t.Entries))
	for _, e := range t.Entries {
		if e.IsExpired(now) {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Path < out[j].Path
	})
	return out
}

// ShardIntoPages splits sorted entries into 256KB-1MB LeafPages.
func ShardIntoPages(entries []Entry) []LeafPage {
	if len(entries) == 0 {
		return nil
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Path < entries[j].Path
	})

	var pages []LeafPage
	var cur []Entry
	curBytes := 0

	flush := func() {
		if len(cur) == 0 {
			return
		}
		pages = append(pages, LeafPage{
			MinPath: cur[0].Path,
			MaxPath: cur[len(cur)-1].Path,
			Entries: cur,
		})
		cur = nil
		curBytes = 0
	}

	for _, e := range entries {
		est := estimateEntrySize(e)
		if len(cur) > 0 && (curBytes+est > MaxLeafPageBytes || (curBytes >= TargetLeafPageBytes && isProllyBoundary(e.Path))) {
			flush()
		}
		cur = append(cur, e)
		curBytes += est
	}
	flush()
	return pages
}

func estimateEntrySize(e Entry) int {
	return len(e.Path) + len(e.InlineBytes) + len(e.Chunks)*160 + 256
}

func isProllyBoundary(p string) bool {
	cid := data.ComputeCID([]byte(p))
	// ~1/16 probability boundary after TargetLeafPageBytes is reached
	return strings.HasSuffix(cid, "0")
}

// ComputeMerkleRoot computes the BLAKE3 root over ordered PageRef CIDs.
func ComputeMerkleRoot(pages []PageRef) string {
	b, _ := json.Marshal(pages)
	return data.ComputeCID(b)
}

var ErrPathConflict = errors.New("index: file and directory paths conflict")

// ValidatePaths applies the same namespace rules before uploads and after a CAS merge.
func (t *MemoryTree) ValidatePaths(now time.Time, additional []string) error {
	files := make(map[string]bool, len(t.Entries)+len(additional))
	for p, e := range t.Entries {
		if !e.IsExpired(now) {
			files[p] = e.Layout != "directory"
		}
	}
	for _, p := range additional {
		if isFile, ok := files[p]; ok && !isFile {
			return ErrPathConflict
		}
		files[p] = true
	}
	for p := range files {
		if p == "/" || !strings.HasPrefix(p, "/") || path.Clean(p) != p {
			return ErrPathConflict
		}
		for parent := path.Dir(p); parent != "/"; parent = path.Dir(parent) {
			if files[parent] {
				return ErrPathConflict
			}
		}
	}
	return nil
}
