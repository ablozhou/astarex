package index

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/policy"
	"github.com/ablozhou/astarex/pkg/store"
	"io"
	"sort"
	"strings"
	"time"
)

type RecoveryPendingError struct {
	CommitID string
	Err      error
}

func (e *RecoveryPendingError) Error() string {
	return fmt.Sprintf("index: committed %s, backup pending: %v", e.CommitID, e.Err)
}
func (e *RecoveryPendingError) Unwrap() error { return e.Err }

func hasVault(tree *MemoryTree) bool {
	for _, e := range tree.Entries {
		if e.PolicyClass == policy.ClassVault {
			return true
		}
	}
	return false
}

// ResumeVault republishes only a previously committed account version.
func (m *Manager) ResumeVault(ctx context.Context, id string) error {
	ok, err := m.published(ctx, id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrIntegrity
	}
	commit, tree, err := m.LoadCommitTree(ctx, id, nil)
	if err != nil {
		return err
	}
	manifest, err := m.loadTreeManifest(ctx, commit.TreeCID, commit.PoolIDs)
	if err != nil {
		return err
	}
	return m.publishVaultRecovery(ctx, &RootPointer{Epoch: m.Epoch, Generation: commit.Generation}, commit, *manifest, tree)
}

func (m *Manager) recoveryKey() ([]byte, error) {
	if len(m.DataKey) != 32 {
		return nil, errors.New("index: recovery needs a master key")
	}
	mac := hmac.New(sha256.New, m.DataKey)
	mac.Write([]byte("astarex/recovery/v1/" + m.UserHash))
	return mac.Sum(nil), nil
}

func (m *Manager) publishVaultRecovery(ctx context.Context, root *RootPointer, commit *Commit, manifest TreeManifest, tree *MemoryTree) error {
	if len(m.BackupPoolIDs) == 0 {
		return errors.New("index: missing backup pools")
	}
	key, err := m.recoveryKey()
	if err != nil {
		return err
	}
	// Collect vault entries into pages for self-contained recovery
	var vaultEntries []Entry
	for _, e := range tree.SortedEntries(time.Now()) {
		if e.PolicyClass == policy.ClassVault {
			vaultEntries = append(vaultEntries, e)
		}
	}

	rec := RecoveryRecord{
		UserHash:       m.UserHash,
		Epoch:          root.Epoch,
		Generation:     root.Generation,
		Commit:         *commit,
		Tree:           manifest,
		VaultPages:     ShardIntoPages(vaultEntries),
		StarMapVersion: commit.StarMapVersion,
	}
	rb, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	recKey := fmt.Sprintf("index/%s/recovery/%012d-%s.json", m.UserHash, root.Generation, strings.TrimPrefix(commit.ID, "b3:"))

	sealed, err := data.EncryptAESGCM(key, rb, []byte(recKey))
	if err != nil {
		return err
	}
	rb = append([]byte("AXR1"), sealed...)
	var pending error
	wrote := false
	for _, pid := range m.BackupPoolIDs {
		if pid == m.PrimaryPoolID {
			continue
		}
		wrote = true
		if err := m.publishPool(ctx, pid, recKey, rb, vaultEntries); err != nil {
			pending = errors.Join(pending, fmt.Errorf("pool %s: %w", pid, err))
		}
	}
	if !wrote {
		return errors.New("index: no independent recovery pool")
	}
	return pending
}

// Store and verify all referenced objects before publishing the record.
func (m *Manager) publishPool(ctx context.Context, pid, name string, record []byte, entries []Entry) error {
	st, err := m.ResolvePool(pid)
	if err != nil {
		return err
	}
	if _, ok := st.(store.PrefixLister); !ok {
		return errors.New("recovery pool lacks prefix listing")
	}
	seen := map[string]bool{}
	copyObject := func(cid string, pools []string) error {
		if seen[cid] {
			return nil
		}
		seen[cid] = true
		if _, err := m.getFromPools(ctx, cid, []string{pid}); err == nil {
			return nil
		}
		b, err := m.getFromPools(ctx, cid, pools)
		if err != nil {
			return err
		}
		if _, err = st.PutChunk(ctx, chunkKey(cid), bytes.NewReader(b), int64(len(b))); err != nil {
			return err
		}
		_, err = m.getFromPools(ctx, cid, []string{pid})
		return err
	}
	for _, e := range entries {
		if e.PackRef != nil {
			if err := copyObject(e.PackRef.CID, e.PackRef.PoolIDs); err != nil {
				return err
			}
		}
		for _, ch := range e.Chunks {
			if err := copyObject(ch.CID, ch.PoolIDs); err != nil {
				return err
			}
		}
	}
	if _, err = st.PutChunk(ctx, name, bytes.NewReader(record), int64(len(record))); err != nil {
		return err
	}
	rc, _, err := st.GetChunk(ctx, name)
	if err != nil {
		return err
	}
	defer rc.Close()
	got, err := io.ReadAll(io.LimitReader(rc, int64(len(record))+1))
	if err != nil {
		return err
	}
	if !bytes.Equal(got, record) {
		return ErrIntegrity
	}
	return nil
}

// RecoverVaultFromBackups recovers the latest complete vault tree from backup pools when the primary pool is down.
func (m *Manager) RecoverVaultFromBackups(ctx context.Context) (*RecoveryRecord, *MemoryTree, error) {
	prefix := fmt.Sprintf("index/%s/recovery/", m.UserHash)
	key, err := m.recoveryKey()
	if err != nil {
		return nil, nil, err
	}
	var latest string
	var sources []store.ChunkStoreSPI
	for _, pid := range m.BackupPoolIDs {
		if pid == m.PrimaryPoolID {
			continue
		}
		st, err := m.ResolvePool(pid)
		if err != nil {
			continue
		}
		lister, ok := st.(store.PrefixLister)
		if !ok {
			continue
		}
		keys, err := lister.ListPrefix(ctx, prefix)
		if err != nil || len(keys) == 0 {
			continue
		}
		sort.Strings(keys)
		name := keys[len(keys)-1]
		if name > latest {
			latest = name
			sources = nil
		}
		if name == latest {
			sources = append(sources, st)
		}
	}
	if latest == "" {
		return nil, nil, errors.New("index: no recovery record available")
	}
	// Never silently select an older generation if the newest one is damaged.
	for _, st := range sources {
		rc, _, err := st.GetChunk(ctx, latest)
		if err != nil {
			continue
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil || !bytes.HasPrefix(b, []byte("AXR1")) {
			continue
		}
		raw, err := data.DecryptAESGCM(key, b[4:], []byte(latest))
		if err != nil {
			continue
		}
		var rec RecoveryRecord
		if json.Unmarshal(raw, &rec) != nil || rec.UserHash != m.UserHash || rec.Epoch != m.Epoch || rec.Generation != rec.Commit.Generation || !validCID(rec.Commit.ID) || rec.Commit.UserHash != "" && rec.Commit.UserHash != m.UserHash {
			continue
		}
		if latest != fmt.Sprintf("%s%012d-%s.json", prefix, rec.Generation, strings.TrimPrefix(rec.Commit.ID, "b3:")) {
			continue
		}
		manifest, _ := json.Marshal(rec.Tree)
		// AXM1 CIDs cover the randomized ciphertext. The AXR1 tag authenticates
		// the embedded plaintext commit and tree together with their record name.
		if m.MetadataFormat == "" && (!validCommit(rec.Commit, rec.Commit.ID, m.UserHash) || data.ComputeCID(manifest) != rec.Commit.TreeCID) {
			continue
		}
		if rec.Tree.MerkleRoot != ComputeMerkleRoot(rec.Tree.Pages) {
			continue
		}
		tree := NewMemoryTree()
		for _, pg := range rec.VaultPages {
			for _, e := range pg.Entries {
				if e.PolicyClass != policy.ClassVault || !validEntry(e) {
					return nil, nil, ErrIntegrity
				}
				if !e.IsExpired(time.Now()) {
					tree.Entries[e.Path] = e
				}
			}
		}
		return &rec, tree, nil
	}
	return nil, nil, fmt.Errorf("%w: latest recovery %s unreadable or legacy, republish from primary", ErrIntegrity, latest)
}
