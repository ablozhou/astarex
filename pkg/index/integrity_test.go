package index

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/ablozhou/astarex/pkg/store"
)

func TestMetadataIntegrity(t *testing.T) {
	ctx := context.Background()
	for _, part := range []string{"commit", "manifest", "page"} {
		st, err := store.NewLocalFSAdapter(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		manager := func() *Manager {
			return NewManager("u", 1, "p", st, nil, func(string) (store.ChunkStoreSPI, error) { return st, nil })
		}
		m := manager()
		if _, err = m.InitAccount(ctx, 1); err != nil {
			t.Fatal(err)
		}
		root, tag, _, base, err := m.LoadHead(ctx)
		if err != nil {
			t.Fatal(err)
		}
		next := base.Clone()
		next.Entries["/x"] = Entry{Path: "/x", Layout: "inline"}
		_, c, err := m.CommitTree(ctx, root, tag, base, next, 1, "test")
		if err != nil {
			t.Fatal(err)
		}
		tm, err := m.loadTreeManifest(ctx, c.TreeCID, c.PoolIDs)
		if err != nil {
			t.Fatal(err)
		}
		id := map[string]string{"commit": c.ID, "manifest": c.TreeCID, "page": tm.Pages[0].CID}[part]
		if _, err = st.PutChunk(ctx, chunkKey(id), bytes.NewBufferString("{}"), 2); err != nil {
			t.Fatal(err)
		}
		if _, _, _, _, err = manager().LoadHead(ctx); !errors.Is(err, ErrIntegrity) {
			t.Fatal(part, err)
		}
	}
}
func TestMergePreservesNameCollision(t *testing.T) {
	base, local, remote := NewMemoryTree(), NewMemoryTree(), NewMemoryTree()
	local.Entries["/a"] = Entry{Path: "/a", Size: 1}
	remote.Entries["/a"] = Entry{Path: "/a", Size: 2}
	remote.Entries["/a.conflict-12345678"] = Entry{Path: "/a.conflict-12345678", Size: 3}
	combined := ThreeWayMerge(base, local, remote, "b3:12345678")
	if len(combined.Entries) != 3 || combined.Entries["/a.conflict-12345678"].Size != 3 {
		t.Fatal(combined)
	}
}
