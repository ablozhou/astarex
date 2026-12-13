package index

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/ablozhou/astarex/pkg/data"
	"reflect"
	"strings"
)

var ErrIntegrity = errors.New("index: object integrity check failed")

func validCID(cid string) bool {
	if len(cid) != 67 || !strings.HasPrefix(cid, "b3:") {
		return false
	}
	_, err := hex.DecodeString(cid[3:])
	return err == nil
}

func validCommit(c Commit, cid, user string) bool {
	if c.ID != cid || c.Generation < 1 || c.UserHash != "" && c.UserHash != user {
		return false
	}
	c.ID = ""
	b, _ := json.Marshal(c)
	return data.ComputeCID(b) == cid
}

// First parents represent published roots. Second parents are candidates.
func (m *Manager) published(ctx context.Context, id string) (bool, error) {
	if !validCID(id) {
		return false, ErrIntegrity
	}
	root, _, c, _, err := m.LoadHead(ctx)
	if err != nil {
		return false, err
	}
	for generation := root.Generation; generation > 0; generation-- {
		if c.Generation != generation {
			return false, ErrIntegrity
		}
		if c.ID == id {
			return true, nil
		}
		if c.ParentID == "" {
			return false, nil
		}
		c, err = m.loadCommit(ctx, c.ParentID, nil)
		if err != nil {
			return false, err
		}
	}
	return false, ErrIntegrity
}
func prefixEqual(a, b *MemoryTree, prefix string) bool {
	for p, e := range a.Entries {
		if hasPathPrefix(p, prefix) && !reflect.DeepEqual(e, b.Entries[p]) {
			return false
		}
	}
	for p := range b.Entries {
		if _, ok := a.Entries[p]; !ok && hasPathPrefix(p, prefix) {
			return false
		}
	}
	return true
}

// Re-seal the compressed record with the new path as AAD.
func (m *Manager) rebind(ctx context.Context, e Entry, dest string) (Entry, error) {
	old := e.Path
	e.Path = dest
	if !e.Encrypted {
		return e, nil
	}
	fileKey, err := data.FileKey(m.DataKey, e.Encryption)
	if err != nil {
		return e, err
	}
	seal := func(b []byte) ([]byte, error) {
		raw, err := data.DecryptAESGCM(fileKey, b, []byte(old))
		if err != nil {
			return nil, err
		}
		return data.EncryptAESGCM(fileKey, raw, []byte(dest))
	}
	move := func(cid string, pools []string, offset, length int64) (string, error) {
		b, err := m.getFromPools(ctx, cid, pools)
		if err != nil {
			return "", err
		}
		if offset < 0 || length <= 0 || offset > int64(len(b))-length {
			return "", ErrIntegrity
		}
		enc, err := seal(b[offset : offset+length])
		if err != nil {
			return "", err
		}
		id := data.ComputeCID(enc)
		return id, m.putToPools(ctx, chunkKey(id), enc, pools)
	}
	switch e.Layout {
	case "inline":
		b, err := seal(e.InlineBytes)
		e.InlineBytes = b
		return e, err
	case "packed":
		if e.PackRef == nil {
			return e, ErrIntegrity
		}
		ref := *e.PackRef
		cid, err := move(ref.CID, ref.PoolIDs, ref.Offset, ref.Length)
		ref.CID = cid
		ref.Offset = 0
		e.PackRef = &ref
		return e, err
	case "striped":
		e.Chunks = append([]ChunkRef(nil), e.Chunks...)
		for i, ch := range e.Chunks {
			cid, err := move(ch.CID, ch.PoolIDs, 0, ch.PhysicalSize)
			if err != nil {
				return e, err
			}
			e.Chunks[i].CID = cid
		}
		return e, nil
	}
	return e, ErrIntegrity
}

func validEntry(e Entry) bool {
	if e.Layout == "directory" {
		return e.Path != "/" && strings.HasPrefix(e.Path, "/") && e.Size == 0 && !e.Encrypted && e.Encryption == nil && e.PackRef == nil && len(e.Chunks) == 0 && len(e.InlineBytes) == 0
	}
	if !e.Encrypted && e.Encryption != nil {
		return false
	}
	if !strings.HasPrefix(e.Path, "/") || e.Size < 0 || !validCID(e.RecordDigest) {
		return false
	}
	switch e.Layout {
	case "inline":
		return true
	case "packed":
		r := e.PackRef
		return r != nil && validCID(r.CID) && r.Offset >= 0 && r.Length > 0 && len(r.PoolIDs) > 0
	case "striped":
		var off int64
		for _, ch := range e.Chunks {
			if !validCID(ch.CID) || !validCID(ch.RecordDigest) || ch.LogicalOffset != off || ch.LogicalSize <= 0 || ch.LogicalSize > e.Size-off || ch.PhysicalSize <= 0 || len(ch.PoolIDs) == 0 || ch.Encrypted != e.Encrypted {
				return false
			}
			off += ch.LogicalSize
		}
		return off > 0 && off == e.Size
	}
	return false
}
