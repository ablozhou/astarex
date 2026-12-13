package index

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/ablozhou/astarex/pkg/data"

	"github.com/ablozhou/astarex/pkg/store"
)

var (
	ErrRootNotFound   = errors.New("index: account root not found (account not initialized)")
	ErrRootReadOnly   = errors.New("index: root is sealed read-only (primary migration in progress)")
	ErrEpochMismatch  = errors.New("index: account epoch mismatch (re-discover primary pool)")
	ErrCommitConflict = errors.New("index: concurrent change on target prefix")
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
	UserHash       string   `json:"user_hash,omitempty"`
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
	MetadataFormat string
	DataKey        []byte
	UserHash       string
	Epoch          int
	PrimaryPoolID  string
	PrimaryStore   store.RootStore
	BackupPoolIDs  []string
	ResolvePool    PoolResolver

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
	b, err := m.encodeMetadata("root", root)
	if err != nil {
		return nil, err
	}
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
	if err := m.decodeMetadata("root", b, &root); err != nil {
		return nil, "", nil, nil, err
	}
	if root.UserHash != m.UserHash || root.Generation < 1 || meta.ETag == "" {
		return nil, "", nil, nil, ErrIntegrity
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
	if root.Generation != commit.Generation {
		return nil, "", nil, nil, ErrIntegrity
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
		if len(page.Entries) == 0 || len(page.Entries) != pr.Count || page.MinPath != pr.MinPath || page.MaxPath != pr.MaxPath || page.Entries[0].Path != pr.MinPath || page.Entries[len(page.Entries)-1].Path != pr.MaxPath {
			return nil, nil, ErrIntegrity
		}
		for _, e := range page.Entries {
			if _, duplicate := tree.Entries[e.Path]; duplicate || !validEntry(e) {
				return nil, nil, ErrIntegrity
			}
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
	return m.commitTree(ctx, baseRoot, baseETag, baseTree, newTree, starMapVersion, message, "")
}

// CommitDirectory rejects changes to the target subtree during the operation.
func (m *Manager) CommitDirectory(ctx context.Context, root *RootPointer, tag string, base, next *MemoryTree, version int, operation, prefix string) error {
	_, _, err := m.commitTree(ctx, root, tag, base, next, version, operation, prefix)
	return err
}

func (m *Manager) commitTree(ctx context.Context, baseRoot *RootPointer, baseETag string, baseTree, newTree *MemoryTree, starMapVersion int, message, guardedPrefix string) (*RootPointer, *Commit, error) {
	if hasVault(baseTree) || hasVault(newTree) {
		if len(m.DataKey) != 32 || len(m.BackupPoolIDs) == 0 {
			return nil, nil, errors.New("index: vault requires a master key and recovery pools")
		}
	}
	curRoot := baseRoot
	curETag := baseETag
	curBaseTree := baseTree
	candidateTree := newTree
	secondParent := ""

	for attempt := 0; attempt < 8; attempt++ {
		if err := candidateTree.ValidatePaths(time.Now(), nil); err != nil {
			return nil, nil, err
		}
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
		rb, err := m.encodeMetadata("root", nextRoot)
		if err != nil {
			return nil, nil, err
		}

		_, err = m.PrimaryStore.PutIfMatch(ctx, m.rootKey(), curETag, bytes.NewReader(rb), int64(len(rb)))
		if err != nil && !errors.Is(err, store.ErrPreconditionFailed) {
			published, checkErr := m.published(ctx, commit.ID)
			if checkErr != nil {
				return nil, nil, fmt.Errorf("index: uncertain commit %s (%w), history check: %v", commit.ID, err, checkErr)
			}
			if !published {
				return nil, nil, err
			}
			err = nil
		}
		finish := func() (*RootPointer, *Commit, error) {
			if !hasVault(curBaseTree) && !hasVault(candidateTree) {
				return nextRoot, commit, nil
			}
			if err := m.publishVaultRecovery(ctx, nextRoot, commit, manifest, candidateTree); err != nil {
				return nextRoot, commit, &RecoveryPendingError{CommitID: commit.ID, Err: err}
			}
			return nextRoot, commit, nil
		}
		if err == nil {
			return finish()
		}
		// CAS conflict: reload remote head and 3-way merge
		remoteRoot, remoteETag, _, remoteTree, loadErr := m.LoadHead(ctx)
		if loadErr != nil {
			return nil, nil, loadErr
		}
		if guardedPrefix != "" && !prefixEqual(baseTree, remoteTree, guardedPrefix) {
			return nil, nil, ErrCommitConflict
		}
		if remoteRoot.CommitID == commit.ID {
			return finish()
		}
		merged, moves := mergeTrees(curBaseTree, candidateTree, remoteTree, commit.ID)
		for dest, src := range moves {
			entry, err := m.rebind(ctx, src, dest)
			if err != nil {
				return nil, nil, err
			}
			merged.Entries[dest] = entry
		}
		candidateTree = merged
		curRoot = remoteRoot
		curETag = remoteETag
		curBaseTree = remoteTree
		secondParent = commit.ID
	}

	return nil, nil, errors.New("index: CAS commit failed after max retries")
}

// ThreeWayMerge previews metadata changes. CommitTree also re-seals moved records.
// ThreeWayMerge merges localNew against remote using base as the common ancestor.
// Non-overlapping path changes merge cleanly; same-path conflicts preserve remote and write a conflict copy.
func ThreeWayMerge(base, localNew, remote *MemoryTree, localCommitID string) *MemoryTree {
	merged, _ := mergeTrees(base, localNew, remote, localCommitID)
	return merged
}

func mergeTrees(base, localNew, remote *MemoryTree, localCommitID string) (*MemoryTree, map[string]Entry) {
	moves := make(map[string]Entry)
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
			for i := 1; ; i++ {
				_, exists := merged.Entries[conflictPath]
				_, reserved := allLocal[conflictPath]
				if !exists && !reserved {
					break
				}
				conflictPath = fmt.Sprintf("%s.conflict-%s-%d", p, shortID, i)
			}
			moves[conflictPath] = lEntry
			cp := lEntry
			cp.Path = conflictPath
			merged.Entries[conflictPath] = cp
		}
	}

	return merged, moves
}

func entriesEqual(a Entry, hasA bool, b Entry, hasB bool) bool {
	if hasA != hasB {
		return false
	}
	if !hasA {
		return true
	}
	return reflect.DeepEqual(a, b)
}

// Rollback restores all entries under prefix from snapshotID while preserving concurrent changes outside prefix.
func (m *Manager) Rollback(ctx context.Context, prefix string, snapshotID string, starMapVersion int) (*RootPointer, *Commit, error) {
	if prefix == "" {
		prefix = "/"
	}
	ok, err := m.published(ctx, snapshotID)
	if err != nil {
		return nil, nil, err
	}
	if !ok {
		return nil, nil, errors.New("index: snapshot outside account history")
	}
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

	return m.commitTree(ctx, root, etag, curTree, nextTree, starMapVersion, "rollback to "+snapshotID, prefix)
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
		b, err := m.encodeMetadata("page", pgCopy)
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
	mb, err := m.encodeMetadata("tree", manifest)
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
	c.UserHash = m.UserHash
	c.ID = ""
	raw, err := m.encodeMetadata("commit", c)
	if err != nil {
		return nil, err
	}
	c.ID = data.ComputeCID(raw)
	full := raw
	if m.MetadataFormat == "" {
		full, err = json.Marshal(c)
		if err != nil {
			return nil, err
		}
	}
	if err := m.putToPools(ctx, chunkKey(c.ID), full, poolIDs); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.commitCache[c.ID] = &c
	m.mu.Unlock()
	return &c, nil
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

	b, err := m.readVerified(ctx, cid, hintPools, m.MetadataFormat == "")
	if err != nil {
		return nil, err
	}
	var c Commit
	if err := m.decodeMetadata("commit", b, &c); err != nil {
		return nil, err
	}
	if m.MetadataFormat != "" {
		if c.ID != "" || c.UserHash != m.UserHash || c.Generation < 1 {
			return nil, ErrIntegrity
		}
		c.ID = cid
	} else if !validCommit(c, cid, m.UserHash) {
		return nil, ErrIntegrity
	}
	m.mu.Lock()
	m.commitCache[cid] = &c
	m.mu.Unlock()
	return &c, nil
}

func (m *Manager) loadTreeManifest(ctx context.Context, cid string, hintPools []string) (*TreeManifest, error) {
	b, err := m.getFromPools(ctx, cid, hintPools)
	if err != nil {
		return nil, err
	}
	var tm TreeManifest
	if err := m.decodeMetadata("tree", b, &tm); err != nil {
		return nil, err
	}
	if tm.MerkleRoot != ComputeMerkleRoot(tm.Pages) {
		return nil, ErrIntegrity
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

	b, err := m.getFromPools(ctx, cid, hintPools)
	if err != nil {
		return nil, err
	}
	var p LeafPage
	if err := m.decodeMetadata("page", b, &p); err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.pageCache[cid] = &p
	m.mu.Unlock()
	return &p, nil
}

func (m *Manager) getFromPools(ctx context.Context, cid string, hintPools []string) ([]byte, error) {
	return m.readVerified(ctx, cid, hintPools, false)
}
func (m *Manager) readVerified(ctx context.Context, cid string, hintPools []string, isCommit bool) ([]byte, error) {
	if !validCID(cid) {
		return nil, ErrIntegrity
	}
	key := chunkKey(cid)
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
		if !isCommit && data.ComputeCID(b) != cid {
			lastErr = ErrIntegrity
			continue
		}
		if isCommit {
			// Commit IDs hash the canonical object with a blank ID.
			var c Commit
			if json.Unmarshal(b, &c) != nil || !validCommit(c, cid, m.UserHash) {
				lastErr = ErrIntegrity
				continue
			}
			canonical, _ := json.Marshal(c)
			if !bytes.Equal(b, canonical) {
				lastErr = ErrIntegrity
				continue
			}
		}
		return b, nil
	}
	if lastErr == nil {
		lastErr = store.ErrNotFound
	}
	return nil, lastErr
}
