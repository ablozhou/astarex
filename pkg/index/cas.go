package index

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/policy"
	"github.com/ablozhou/astarex/pkg/store"
)

var (
	ErrRootNotFound   = errors.New("index: account root not found (account not initialized)")
	ErrRootReadOnly   = errors.New("index: root is sealed read-only (primary migration in progress)")
	ErrEpochMismatch  = errors.New("index: account epoch mismatch (re-discover primary pool)")
	ErrCommitConflict = errors.New("index: rollback conflict on target prefix")
)

// RootPointer is the mutable CAS object at index/<user_hash>/root.json.
type RootPointer struct {
	UserHash   string `json:"user_hash"`
	Epoch      int    `json:"epoch"`
	Generation int64  `json:"generation"`
	CommitID   string `json:"commit_id"`
	ReadOnly   bool   `json:"read_only,omitempty"`
}

// Commit is an immutable commit object stored at chunks/<commit_id>.
type Commit struct {
	ID             string   `json:"id"`
	ParentID       string   `json:"parent_id,omitempty"`
	SecondParentID string   `json:"second_parent_id,omitempty"`
	Generation     int64    `json:"generation"`
	TreeCID        string   `json:"tree_cid"`
	TimestampUnix  int64    `json:"timestamp_unix"`
	StarMapVersion int      `json:"starmap_version"`
	PoolIDs        []string `json:"pool_ids"`
	Message        string   `json:"message,omitempty"`
}

// RecoveryRecord is published to backup pools for vault durability.
type RecoveryRecord struct {
	UserHash       string       `json:"user_hash"`
	Epoch          int          `json:"epoch"`
	Generation     int64        `json:"generation"`
	Commit         Commit       `json:"commit"`
	Tree           TreeManifest `json:"tree"`
	VaultPages     []LeafPage   `json:"vault_pages"`
	StarMapVersion int          `json:"starmap_version"`
}

// PoolResolver resolves a pool ID to its ChunkStoreSPI backend.
type PoolResolver func(poolID string) (store.ChunkStoreSPI, error)

// Manager manages CAS commits, caching, 3-way merges, snapshots/rollbacks, and vault recovery.
type Manager struct {
	UserHash      string
	Epoch         int
	PrimaryPoolID string
	PrimaryStore  store.RootStore
	BackupPoolIDs []string
	ResolvePool   PoolResolver

	mu          sync.RWMutex
	pageCache   map[string]*LeafPage // cid -> LeafPage
	commitCache map[string]*Commit   // cid -> Commit
}

func NewManager(userHash string, epoch int, primaryPoolID string, primary store.RootStore, backupPoolIDs []string, resolver PoolResolver) *Manager {
	return &Manager{
		UserHash:      userHash,
		Epoch:         epoch,
		PrimaryPoolID: primaryPoolID,
		PrimaryStore:  primary,
		BackupPoolIDs: backupPoolIDs,
		ResolvePool:   resolver,
		pageCache:     make(map[string]*LeafPage),
		commitCache:   make(map[string]*Commit),
	}
}

func (m *Manager) rootKey() string {
	return fmt.Sprintf("index/%s/root.json", m.UserHash)
}

func chunkKey(cid string) string {
	return "chunks/" + strings.TrimPrefix(cid, "b3:")
}

// InitAccount creates the initial root.json using PutIfAbsent (account creation only).
func (m *Manager) InitAccount(ctx context.Context, starMapVersion int) (*RootPointer, error) {
	tree := NewMemoryTree()
	treeCID, _, err := m.persistTree(ctx, tree, starMapVersion, []string{m.PrimaryPoolID})
	if err != nil {
		return nil, err
	}
	commit, err := m.persistCommit(ctx, Commit{
		Generation:     1,
		TreeCID:        treeCID,
		TimestampUnix:  time.Now().Unix(),
		StarMapVersion: starMapVersion,
		PoolIDs:        []string{m.PrimaryPoolID},
		Message:        "init account",
	}, []string{m.PrimaryPoolID})
	if err != nil {
		return nil, err
	}

	root := &RootPointer{
		UserHash:   m.UserHash,
		Epoch:      m.Epoch,
		Generation: 1,
		CommitID:   commit.ID,
	}
	b, _ := json.Marshal(root)
	if _, err := m.PrimaryStore.PutIfAbsent(ctx, m.rootKey(), bytes.NewReader(b), int64(len(b))); err != nil {
		return nil, err
	}
	return root, nil
}

// LoadHead loads the current RootPointer, its ETag, Commit, and MemoryTree.
func (m *Manager) LoadHead(ctx context.Context) (*RootPointer, string, *Commit, *MemoryTree, error) {
	rc, meta, err := m.PrimaryStore.GetChunk(ctx, m.rootKey())
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, "", nil, nil, ErrRootNotFound
		}
		return nil, "", nil, nil, err
	}
	defer rc.Close()

	b, err := io.ReadAll(rc)
	if err != nil {
		return nil, "", nil, nil, err
	}
	var root RootPointer
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, "", nil, nil, err
	}
	if root.Epoch != m.Epoch {
		return nil, "", nil, nil, ErrEpochMismatch
	}
	if root.ReadOnly {
		return &root, meta.ETag, nil, nil, ErrRootReadOnly
	}

	commit, tree, err := m.LoadCommitTree(ctx, root.CommitID, nil)
	if err != nil {
		return nil, "", nil, nil, err
	}
	return &root, meta.ETag, commit, tree, nil
}

// LoadCommitTree loads a Commit and its full MemoryTree (using pageCache for speed).
func (m *Manager) LoadCommitTree(ctx context.Context, commitID string, hintPools []string) (*Commit, *MemoryTree, error) {
	commit, err := m.loadCommit(ctx, commitID, hintPools)
	if err != nil {
		return nil, nil, err
	}
	manifest, err := m.loadTreeManifest(ctx, commit.TreeCID, commit.PoolIDs)
	if err != nil {
		return nil, nil, err
	}

	tree := NewMemoryTree()
	for _, pr := range manifest.Pages {
		page, err := m.loadLeafPage(ctx, pr.CID, pr.PoolIDs)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range page.Entries {
			tree.Entries[e.Path] = e
		}
	}
	return commit, tree, nil
}

// CommitTree atomically commits a modified tree via CAS, performing 3-way merge on conflict.
func (m *Manager) CommitTree(
	ctx context.Context,
	baseRoot *RootPointer,
	baseETag string,
	baseTree *MemoryTree,
	newTree *MemoryTree,
	starMapVersion int,
	message string,
) (*RootPointer, *Commit, error) {
	curRoot := baseRoot
	curETag := baseETag
	curBaseTree := baseTree
	candidateTree := newTree
	secondParent := ""

	for attempt := 0; attempt < 8; attempt++ {
		treeCID, manifest, err := m.persistTree(ctx, candidateTree, starMapVersion, []string{m.PrimaryPoolID})
		if err != nil {
			return nil, nil, err
		}

		commit, err := m.persistCommit(ctx, Commit{
			ParentID:       curRoot.CommitID,
			SecondParentID: secondParent,
			Generation:     curRoot.Generation + 1,
			TreeCID:        treeCID,
			TimestampUnix:  time.Now().Unix(),
			StarMapVersion: starMapVersion,
			PoolIDs:        []string{m.PrimaryPoolID},
			Message:        message,
		}, []string{m.PrimaryPoolID})
		if err != nil {
			return nil, nil, err
		}

		nextRoot := &RootPointer{
			UserHash:   m.UserHash,
			Epoch:      m.Epoch,
			Generation: commit.Generation,
			CommitID:   commit.ID,
		}
		rb, _ := json.Marshal(nextRoot)

		_, err = m.PrimaryStore.PutIfMatch(ctx, m.rootKey(), curETag, bytes.NewReader(rb), int64(len(rb)))
		if err == nil {
			// If tree has vault entries and backup pools are configured, publish recovery record.
			if err := m.publishVaultRecovery(ctx, nextRoot, commit, manifest, candidateTree); err != nil {
				return nil, nil, err
			}
			return nextRoot, commit, nil
		}
		if !errors.Is(err, store.ErrPreconditionFailed) {
			return nil, nil, err
		}

		// CAS conflict: reload remote head and 3-way merge
		remoteRoot, remoteETag, remoteCommit, remoteTree, loadErr := m.LoadHead(ctx)
		if loadErr != nil {
			return nil, nil, loadErr
		}
		candidateTree = ThreeWayMerge(curBaseTree, candidateTree, remoteTree, commit.ID)
		curRoot = remoteRoot
		curETag = remoteETag
		curBaseTree = remoteTree
		secondParent = remoteCommit.ID
	}

	return nil, nil, errors.New("index: CAS commit failed after max retries")
}

// ThreeWayMerge merges localNew against remote using base as the common ancestor.
// Non-overlapping path changes merge cleanly; same-path conflicts preserve remote and write a conflict copy.
func ThreeWayMerge(base, localNew, remote *MemoryTree, localCommitID string) *MemoryTree {
	merged := remote.Clone()
	shortID := strings.TrimPrefix(localCommitID, "b3:")
	if len(shortID) > 8 {
		shortID = shortID[:8]
	}

	// Collect all paths in base and localNew
	allLocal := make(map[string]struct{})
	for p := range base.Entries {
		allLocal[p] = struct{}{}
	}
	for p := range localNew.Entries {
		allLocal[p] = struct{}{}
	}

	for p := range allLocal {
		bEntry, inBase := base.Entries[p]
		lEntry, inLocal := localNew.Entries[p]
		rEntry, inRemote := remote.Entries[p]

		localChanged := !entriesEqual(bEntry, inBase, lEntry, inLocal)
		if !localChanged {
			continue
		}

		remoteChanged := !entriesEqual(bEntry, inBase, rEntry, inRemote)
		if !remoteChanged {
			// Only local changed this path: apply local change cleanly
			if inLocal {
				merged.Entries[p] = lEntry
			} else {
				delete(merged.Entries, p)
			}
			continue
		}

		// Both sides changed this path
		if entriesEqual(lEntry, inLocal, rEntry, inRemote) {
			continue // identical change
		}

		// Conflict: preserve remote at p, and save local version as conflict copy
		if inLocal {
			conflictPath := fmt.Sprintf("%s.conflict-%s", p, shortID)
			cp := lEntry
			cp.Path = conflictPath
			merged.Entries[conflictPath] = cp
		}
	}

	return merged
}

func entriesEqual(a Entry, hasA bool, b Entry, hasB bool) bool {
	if hasA != hasB {
		return false
	}
	if !hasA {
		return true
	}
	return a.RecordDigest == b.RecordDigest && a.Size == b.Size && a.Layout == b.Layout && a.ModTimeUnix == b.ModTimeUnix
}

// Rollback restores all entries under prefix from snapshotID while preserving concurrent changes outside prefix.
func (m *Manager) Rollback(ctx context.Context, prefix string, snapshotID string, starMapVersion int) (*RootPointer, *Commit, error) {
	_, snapTree, err := m.LoadCommitTree(ctx, snapshotID, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("index: load snapshot %s: %w", snapshotID, err)
	}

	root, etag, _, curTree, err := m.LoadHead(ctx)
	if err != nil {
		return nil, nil, err
	}

	nextTree := curTree.Clone()
	// Remove current entries under prefix
	for p := range nextTree.Entries {
		if hasPathPrefix(p, prefix) {
			delete(nextTree.Entries, p)
		}
	}
	// Restore snapshot entries under prefix
	for p, e := range snapTree.Entries {
		if hasPathPrefix(p, prefix) && !e.IsExpired(time.Now()) {
			nextTree.Entries[p] = e
		}
	}

	return m.CommitTree(ctx, root, etag, curTree, nextTree, starMapVersion, fmt.Sprintf("rollback %s to %s", prefix, snapshotID))
}

func hasPathPrefix(p, prefix string) bool {
	if prefix == "/" || prefix == "" {
		return true
	}
	pref := strings.TrimSuffix(prefix, "/")
	return p == pref || strings.HasPrefix(p, pref+"/")
}

func (m *Manager) persistTree(ctx context.Context, tree *MemoryTree, starMapVersion int, poolIDs []string) (string, TreeManifest, error) {
	entries := tree.SortedEntries(time.Now())
	pages := ShardIntoPages(entries)
	pageRefs := make([]PageRef, 0, len(pages))

	for _, pg := range pages {
		pgCopy := pg
		b, err := json.Marshal(pgCopy)
		if err != nil {
			return "", TreeManifest{}, err
		}
		cid := data.ComputeCID(b)
		if err := m.putToPools(ctx, chunkKey(cid), b, poolIDs); err != nil {
			return "", TreeManifest{}, err
		}
		m.mu.Lock()
		m.pageCache[cid] = &pgCopy
		m.mu.Unlock()

		pageRefs = append(pageRefs, PageRef{
			CID:            cid,
			MinPath:        pg.MinPath,
			MaxPath:        pg.MaxPath,
			Count:          len(pg.Entries),
			PoolIDs:        poolIDs,
			StarMapVersion: starMapVersion,
		})
	}

	manifest := TreeManifest{
		MerkleRoot: ComputeMerkleRoot(pageRefs),
		Pages:      pageRefs,
	}
	mb, err := json.Marshal(manifest)
	if err != nil {
		return "", TreeManifest{}, err
	}
	treeCID := data.ComputeCID(mb)
	if err := m.putToPools(ctx, chunkKey(treeCID), mb, poolIDs); err != nil {
		return "", TreeManifest{}, err
	}
	return treeCID, manifest, nil
}

func (m *Manager) persistCommit(ctx context.Context, c Commit, poolIDs []string) (*Commit, error) {
	c.ID = ""
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	c.ID = data.ComputeCID(raw)
	full, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	if err := m.putToPools(ctx, chunkKey(c.ID), full, poolIDs); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.commitCache[c.ID] = &c
	m.mu.Unlock()
	return &c, nil
}

func (m *Manager) publishVaultRecovery(ctx context.Context, root *RootPointer, commit *Commit, manifest TreeManifest, tree *MemoryTree) error {
	if len(m.BackupPoolIDs) == 0 {
		return nil
	}
	// Collect vault entries into pages for self-contained recovery
	var vaultEntries []Entry
	for _, e := range tree.SortedEntries(time.Now()) {
		if e.PolicyClass == policy.ClassVault {
			vaultEntries = append(vaultEntries, e)
		}
	}
	if len(vaultEntries) == 0 {
		return nil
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

	for _, pid := range m.BackupPoolIDs {
		if pid == m.PrimaryPoolID {
			continue
		}
		st, err := m.ResolvePool(pid)
		if err != nil {
			return fmt.Errorf("vault recovery resolve pool %s: %w", pid, err)
		}
		if _, err := st.PutChunk(ctx, recKey, bytes.NewReader(rb), int64(len(rb))); err != nil {
			return fmt.Errorf("vault recovery write to pool %s: %w", pid, err)
		}
	}
	return nil
}

// RecoverVaultFromBackups recovers the latest complete vault tree from backup pools when the primary pool is down.
func (m *Manager) RecoverVaultFromBackups(ctx context.Context) (*RecoveryRecord, *MemoryTree, error) {
	prefix := fmt.Sprintf("index/%s/recovery/", m.UserHash)
	var latest *RecoveryRecord

	for _, pid := range m.BackupPoolIDs {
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
		// Try newest recovery record first
		for i := len(keys) - 1; i >= 0; i-- {
			rc, _, err := st.GetChunk(ctx, keys[i])
			if err != nil {
				continue
			}
			b, err := io.ReadAll(rc)
			rc.Close()
			if err != nil {
				continue
			}
			var rec RecoveryRecord
			if err := json.Unmarshal(b, &rec); err != nil {
				continue
			}
			if latest == nil || rec.Generation > latest.Generation {
				latest = &rec
			}
			break
		}
	}

	if latest == nil {
		return nil, nil, errors.New("index: no recoverable vault record found on backup pools")
	}

	tree := NewMemoryTree()
	for _, pg := range latest.VaultPages {
		for _, e := range pg.Entries {
			if !e.IsExpired(time.Now()) {
				tree.Entries[e.Path] = e
			}
		}
	}
	return latest, tree, nil
}

func (m *Manager) putToPools(ctx context.Context, key string, b []byte, poolIDs []string) error {
	for _, pid := range poolIDs {
		st, err := m.ResolvePool(pid)
		if err != nil {
			return err
		}
		if _, err := st.PutChunk(ctx, key, bytes.NewReader(b), int64(len(b))); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) loadCommit(ctx context.Context, cid string, hintPools []string) (*Commit, error) {
	m.mu.RLock()
	if c, ok := m.commitCache[cid]; ok {
		m.mu.RUnlock()
		return c, nil
	}
	m.mu.RUnlock()

	b, err := m.getFromPools(ctx, chunkKey(cid), hintPools)
	if err != nil {
		return nil, err
	}
	var c Commit
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, err
	}
	c.ID = cid
	m.mu.Lock()
	m.commitCache[cid] = &c
	m.mu.Unlock()
	return &c, nil
}

func (m *Manager) loadTreeManifest(ctx context.Context, cid string, hintPools []string) (*TreeManifest, error) {
	b, err := m.getFromPools(ctx, chunkKey(cid), hintPools)
	if err != nil {
		return nil, err
	}
	var tm TreeManifest
	if err := json.Unmarshal(b, &tm); err != nil {
		return nil, err
	}
	return &tm, nil
}

func (m *Manager) loadLeafPage(ctx context.Context, cid string, hintPools []string) (*LeafPage, error) {
	m.mu.RLock()
	if p, ok := m.pageCache[cid]; ok {
		m.mu.RUnlock()
		return p, nil
	}
	m.mu.RUnlock()

	b, err := m.getFromPools(ctx, chunkKey(cid), hintPools)
	if err != nil {
		return nil, err
	}
	var p LeafPage
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.pageCache[cid] = &p
	m.mu.Unlock()
	return &p, nil
}

func (m *Manager) getFromPools(ctx context.Context, key string, hintPools []string) ([]byte, error) {
	pools := hintPools
	if len(pools) == 0 {
		pools = []string{m.PrimaryPoolID}
	}
	var lastErr error
	for _, pid := range pools {
		st, err := m.ResolvePool(pid)
		if err != nil {
			lastErr = err
			continue
		}
		rc, _, err := st.GetChunk(ctx, key)
		if err != nil {
			lastErr = err
			continue
		}
		b, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			lastErr = err
			continue
		}
		return b, nil
	}
	if lastErr == nil {
		lastErr = store.ErrNotFound
	}
	return nil, lastErr
}
