package fabric

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/index"
	"github.com/ablozhou/astarex/pkg/orbit"
	"github.com/ablozhou/astarex/pkg/policy"
	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/store"
	"github.com/ablozhou/astarex/pkg/uri"
)

var (
	ErrNotFound     = errors.New("fabric: path not found")
	ErrNotDirectory = errors.New("fabric: path is not a directory")
	ErrIsDirectory  = errors.New("fabric: path is a directory")
	ErrCrossAccount = errors.New("fabric: PutBatch requires all files to belong to the same account")
)

type StatInfo struct {
	Encryption     *data.CipherInfo `json:"Encryption,omitempty"`
	URI            string
	Size           int64
	IsDir          bool
	Layout         string // "inline" | "packed" | "striped" | "passthrough"
	Encrypted      bool
	StarMapVersion int
	ModTimeUnix    int64
}

func cipherInfo(e index.Entry) *data.CipherInfo {
	if !e.Encrypted {
		return nil
	}
	if e.Encryption == nil {
		return &data.CipherInfo{Algorithm: "AES-256-GCM", KeyID: "legacy-master"}
	}
	info := e.Encryption.CipherInfo
	return &info
}

type BatchFile struct {
	URI     string
	Content io.Reader
	Size    int64
}

type Client interface {
	Stat(ctx context.Context, uri string) (*StatInfo, error)
	List(ctx context.Context, uri string) ([]StatInfo, error)
	Open(ctx context.Context, uri string) (io.ReadSeekCloser, error)
	Put(ctx context.Context, uri string, r io.Reader, size int64) error
	PutBatch(ctx context.Context, files []BatchFile) error // One account, one atomic root commit.
	Delete(ctx context.Context, uri string) error
	Locate(ctx context.Context, uri string) (*orbit.LocationHint, error)
	Snapshot(ctx context.Context, uri string) (snapshotID string, err error) // Pin the current account commit.
	Rollback(ctx context.Context, uriPrefix string, snapshotID string) error
}

// PoolCredential holds optional S3 credentials for a pool ID.
type PoolCredential struct {
	Endpoint     string // Optional exact origin and bucket pin, including for historical maps.
	SessionToken string
	AccessKey    string
	SecretKey    string
}

// Options configures a FabricClient.
type Options struct {
	URIConfig       uri.Config
	Discovery       *starmap.Discovery
	Policy          *policy.Engine
	EncryptionKey   []byte // 32-byte AES-256-GCM master key for e2e encryption
	PoolCredentials map[string]PoolCredential
	PoolOverrides   map[string]store.ChunkStoreSPI // Optional injected stores (for testing or custom adapters)
}

// FabricClient implements Client over Orbit, StarMap, Prolly Index, and ChunkStoreSPI.
type FabricClient struct {
	opts        Options
	configErr   error
	useDefaults bool
	router      *orbit.HRWRouter
	mu          sync.RWMutex
	stores      map[string]store.ChunkStoreSPI
	managers    map[string]*index.Manager // "domain/userHash" -> Manager
}

func NewClient(opts Options) *FabricClient {
	useDefaults := opts.Policy == nil
	if opts.Policy == nil {
		opts.Policy = policy.DefaultEngine()
	}
	if opts.Discovery == nil {
		opts.Discovery = starmap.NewDiscovery(".astarex")
	}
	validated, configErr := opts.Policy.Validated()
	opts.Policy = validated
	opts.EncryptionKey = bytes.Clone(opts.EncryptionKey)
	c := &FabricClient{
		opts: opts, configErr: configErr, useDefaults: useDefaults,
		stores:   make(map[string]store.ChunkStoreSPI),
		managers: make(map[string]*index.Manager),
	}
	c.router = orbit.NewRouter(func(u string) (*orbit.LocationHint, error) {
		return c.Locate(context.Background(), u)
	})
	return c
}

// InitAccount bootstraps a new account on the domain: selects/records home_pool_id, signs AccountRecord, and initializes root.json.
func (c *FabricClient) InitAccount(ctx context.Context, domain string, account string, domainPriv ed25519.PrivateKey, homePoolID string, recoveryPoolIDs []string) (*starmap.AccountRecord, error) {
	if c.configErr != nil {
		return nil, c.configErr
	}
	if len(c.opts.EncryptionKey) != 32 {
		return nil, errors.New("fabric: new accounts require a 32-byte metadata key")
	}
	if len(domainPriv) != ed25519.PrivateKeySize {
		return nil, errors.New("fabric: invalid signing key")
	}
	sm, err := c.opts.Discovery.Resolve(ctx, domain, 0)
	if err != nil {
		return nil, err
	}
	userHash := starmap.ComputeUserHash(strings.ToLower(account))
	if homePoolID == "" {
		pools, err := c.router.SelectPools(userHash+"/index", sm, orbit.PlacementPolicy{
			Replicas:      1,
			RequiredRoles: []string{"index"},
		})
		if err != nil {
			return nil, err
		}
		homePoolID = pools[0].ID
	}

	if p, ok := sm.FindPool(homePoolID); !ok || !p.HasRole("index") {
		return nil, errors.New("fabric: invalid index pool")
	}
	for _, id := range recoveryPoolIDs {
		if _, ok := sm.FindPool(id); !ok || id == homePoolID {
			return nil, errors.New("fabric: invalid recovery pool")
		}
	}
	rec := &starmap.AccountRecord{
		MetadataFormat:  index.MetadataFormat,
		UserHash:        userHash,
		HomePoolID:      homePoolID,
		Epoch:           1,
		StarMapVersion:  sm.Version,
		RecoveryPoolIDs: recoveryPoolIDs,
	}
	if err := rec.Sign(domainPriv); err != nil {
		return nil, err
	}
	if err := rec.Verify(sm.PublicKey); err != nil {
		return nil, err
	}
	if err := c.opts.Discovery.CreateAccountRecord(domain, rec); err != nil {
		return nil, err
	}

	mgr, err := c.managerForAccount(ctx, domain, 0, userHash, sm)
	if err != nil {
		return nil, err
	}
	if _, err := mgr.InitAccount(ctx, sm.Version); err != nil {
		return nil, err
	}
	return rec, nil
}

func (c *FabricClient) resolveStore(sm *starmap.StarMap, pool starmap.Pool) (store.ChunkStoreSPI, error) {
	origin := starmap.Origin(sm.Domain, sm.Port)
	binding := origin + "/" + pool.ID
	def := strings.ToLower(c.opts.URIConfig.DefaultDomain)
	if def == "" {
		def = "local"
	}
	if override := c.opts.PoolOverrides[binding]; override != nil {
		return override, nil
	}
	if origin == def && c.opts.PoolOverrides[pool.ID] != nil {
		return c.opts.PoolOverrides[pool.ID], nil
	}
	cacheKey := binding + "/" + sm.Signature
	c.mu.RLock()
	if s, ok := c.stores[cacheKey]; ok {
		c.mu.RUnlock()
		return s, nil
	}
	c.mu.RUnlock()

	var s store.ChunkStoreSPI
	var err error
	switch pool.Adapter {
	case "localfs":
		dir := strings.TrimPrefix(pool.Endpoint, "file://")
		s, err = store.NewLocalFSAdapter(dir)
	case "s3":
		cred, ok := c.opts.PoolCredentials[binding]
		if !ok && origin == def {
			cred = c.opts.PoolCredentials[pool.ID]
		}
		if cred.Endpoint != "" && cred.Endpoint != pool.Endpoint {
			return nil, fmt.Errorf("fabric: credential endpoint mismatch for pool %s", pool.ID)
		}
		s, err = store.NewS3Adapter(store.S3Config{
			Endpoint:  pool.Endpoint,
			Region:    pool.Region,
			AccessKey: cred.AccessKey,
			SecretKey: cred.SecretKey, SessionToken: cred.SessionToken,
		})
	default:
		return nil, fmt.Errorf("fabric: unsupported store adapter %q for pool %s", pool.Adapter, pool.ID)
	}
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	c.stores[cacheKey] = s
	c.mu.Unlock()
	return s, nil
}

func (c *FabricClient) managerForAddress(ctx context.Context, addr *uri.Address) (*index.Manager, *starmap.StarMap, error) {
	if c.configErr != nil {
		return nil, nil, c.configErr
	}
	sm, err := c.opts.Discovery.Resolve(ctx, addr.Domain, addr.Port)
	if err != nil {
		return nil, nil, err
	}
	userHash := starmap.ComputeUserHash(addr.CanonicalAccount())
	mgr, err := c.managerForAccount(ctx, addr.Domain, addr.Port, userHash, sm)
	if err != nil {
		return nil, nil, err
	}
	return mgr, sm, nil
}

func (c *FabricClient) managerForAccount(ctx context.Context, domain string, port int, userHash string, sm *starmap.StarMap) (*index.Manager, error) {
	rec, err := c.opts.Discovery.LoadAccountRecord(ctx, domain, port, userHash, sm.PublicKey)
	if err != nil {
		return nil, err
	}

	if rec.StarMapVersion > sm.Version {
		return nil, starmap.ErrInvalidSignature
	}
	key := starmap.Origin(domain, port) + "/" + userHash + "/" + rec.Signature + "/" + sm.Signature
	c.mu.RLock()
	if m, ok := c.managers[key]; ok {
		c.mu.RUnlock()
		return m, nil
	}
	c.mu.RUnlock()

	pool, ok := sm.FindPool(rec.HomePoolID)
	if !ok {
		return nil, fmt.Errorf("fabric: home pool %s not found in starmap", rec.HomePoolID)
	}
	st, err := c.resolveStore(sm, *pool)
	if err != nil {
		return nil, err
	}
	rs, ok := st.(store.RootStore)
	if !ok {
		return nil, fmt.Errorf("fabric: home pool %s does not implement RootStore", rec.HomePoolID)
	}

	resolver := func(poolID string) (store.ChunkStoreSPI, error) {
		p, ok := sm.FindPool(poolID)
		if !ok {
			// Check historical starmap versions if needed
			return nil, fmt.Errorf("%w: %s", starmap.ErrPoolNotFound, poolID)
		}
		return c.resolveStore(sm, *p)
	}

	mgr := index.NewManager(userHash, rec.Epoch, rec.HomePoolID, rs, rec.RecoveryPoolIDs, resolver)
	c.mu.Lock()
	mgr.DataKey = c.opts.EncryptionKey
	mgr.MetadataFormat = rec.MetadataFormat
	c.managers[key] = mgr
	c.mu.Unlock()
	return mgr, nil
}

func (c *FabricClient) Stat(ctx context.Context, rawURI string) (*StatInfo, error) {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return nil, err
	}
	mgr, _, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return nil, err
	}
	_, _, _, tree, err := mgr.LoadHead(ctx)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	if e, ok := tree.Entries[addr.Path]; ok && !e.IsExpired(now) {
		if e.Layout == "directory" {
			return &StatInfo{URI: addr.String(), IsDir: true, Layout: e.Layout, ModTimeUnix: e.ModTimeUnix, StarMapVersion: e.StarMapVersion}, nil
		}
		if strings.HasSuffix(rawURI, "/") {
			return nil, ErrNotDirectory
		}
		return &StatInfo{
			URI:            addr.String(),
			Size:           e.Size,
			IsDir:          false,
			Layout:         e.Layout,
			Encrypted:      e.Encrypted,
			Encryption:     cipherInfo(e),
			StarMapVersion: e.StarMapVersion,
			ModTimeUnix:    e.ModTimeUnix,
		}, nil
	}

	// Check if any entry exists under addr.Path as a directory
	if addr.Path == "/" {
		return &StatInfo{URI: addr.String(), IsDir: true}, nil
	}
	prefix := strings.TrimSuffix(addr.Path, "/") + "/"
	for p, e := range tree.Entries {
		if !e.IsExpired(now) && strings.HasPrefix(p, prefix) {
			return &StatInfo{URI: addr.String(), IsDir: true}, nil
		}
	}
	return nil, ErrNotFound
}

func (c *FabricClient) List(ctx context.Context, rawURI string) ([]StatInfo, error) {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return nil, err
	}
	_, _, _, tree, err := mgrLoadOrErr(ctx, c, addr)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	if e, ok := tree.Entries[addr.Path]; ok && !e.IsExpired(now) && e.Layout != "directory" {
		return nil, ErrNotDirectory
	}
	prefix := addr.Path
	if prefix != "/" {
		prefix = strings.TrimSuffix(prefix, "/") + "/"
	}

	dirs := make(map[string]bool)
	var out []StatInfo

	for _, e := range tree.SortedEntries(now) {
		if !strings.HasPrefix(e.Path, prefix) {
			continue
		}
		rest := strings.TrimPrefix(e.Path, prefix)
		if rest == "" {
			continue
		}
		if e.Layout == "directory" && !strings.Contains(rest, "/") {
			dirs[rest] = true
			out = append(out, StatInfo{URI: addr.Join(rest).String(), IsDir: true, Layout: e.Layout, ModTimeUnix: e.ModTimeUnix, StarMapVersion: e.StarMapVersion})
			continue
		}
		if slashIdx := strings.IndexByte(rest, '/'); slashIdx >= 0 {
			dirName := rest[:slashIdx]
			if !dirs[dirName] {
				dirs[dirName] = true
				out = append(out, StatInfo{
					URI:   addr.Join(dirName).String(),
					IsDir: true,
				})
			}
			continue
		}
		out = append(out, StatInfo{
			URI:            addr.Join(rest).String(),
			Size:           e.Size,
			IsDir:          false,
			Layout:         e.Layout,
			Encrypted:      e.Encrypted,
			Encryption:     cipherInfo(e),
			StarMapVersion: e.StarMapVersion,
			ModTimeUnix:    e.ModTimeUnix,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].URI < out[j].URI
	})
	return out, nil
}

func mgrLoadOrErr(ctx context.Context, c *FabricClient, addr *uri.Address) (*index.Manager, *starmap.StarMap, *index.RootPointer, *index.MemoryTree, error) {
	mgr, sm, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	root, _, _, tree, err := mgr.LoadHead(ctx)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return mgr, sm, root, tree, nil
}

func (c *FabricClient) Put(ctx context.Context, rawURI string, r io.Reader, size int64) error {
	return c.PutBatch(ctx, []BatchFile{{URI: rawURI, Content: r, Size: size}})
}

// PutEncrypted encrypts a version. Subsequent overwrites retain encryption.
func (c *FabricClient) PutEncrypted(ctx context.Context, rawURI string, r io.Reader, size int64) error {
	return c.putBatch(ctx, []BatchFile{{URI: rawURI, Content: r, Size: size}}, true)
}

func (c *FabricClient) PutBatch(ctx context.Context, files []BatchFile) error {
	return c.putBatch(ctx, files, false)
}

// PutBatchEncrypted encrypts all files in the batch and commits them atomically.
func (c *FabricClient) PutBatchEncrypted(ctx context.Context, files []BatchFile) error {
	return c.putBatch(ctx, files, true)
}

func (c *FabricClient) putBatch(ctx context.Context, files []BatchFile, encrypt bool) error {
	return c.PutTree(ctx, files, nil, encrypt)
}

// PutTree merges files and explicit directories into one account in one atomic
// commit. Existing entries absent from the upload are preserved.
func (c *FabricClient) PutTree(ctx context.Context, files []BatchFile, directories []string, encrypt bool) error {
	return c.putTree(ctx, files, directories, encrypt, nil)
}

func (c *FabricClient) putTree(ctx context.Context, files []BatchFile, directories []string, encrypt bool, view *PrefixView, remove ...string) error {
	if len(files) == 0 && len(directories) == 0 {
		return nil
	}

	if c.configErr != nil {
		return c.configErr
	}
	var firstAddr *uri.Address
	parsed := make([]*uri.Address, len(files))
	paths := make([]string, len(files))
	seen := make(map[string]bool, len(files))
	for i, f := range files {
		addr, err := uri.Parse(f.URI, c.opts.URIConfig)
		if err != nil {
			return err
		}
		if i == 0 {
			firstAddr = addr
		} else if addr.Domain != firstAddr.Domain || addr.Port != firstAddr.Port || addr.CanonicalAccount() != firstAddr.CanonicalAccount() {
			return ErrCrossAccount
		}
		if (encrypt || c.opts.Policy.Match(addr.Path).IsEncrypted()) && len(c.opts.EncryptionKey) != 32 {
			return errors.New("fabric: encrypted writes require a 32-byte master key")
		}
		if addr.Path == "/" || strings.HasSuffix(f.URI, "/") {
			return ErrIsDirectory
		}
		if seen[addr.Path] {
			return index.ErrPathConflict
		}
		seen[addr.Path] = true
		paths[i] = addr.Path
		parsed[i] = addr
	}
	dirs := make([]*uri.Address, 0, len(directories))
	for _, raw := range directories {
		addr, err := uri.Parse(raw, c.opts.URIConfig)
		if err != nil {
			return err
		}
		if firstAddr == nil {
			firstAddr = addr
		} else if addr.Domain != firstAddr.Domain || addr.Port != firstAddr.Port || addr.CanonicalAccount() != firstAddr.CanonicalAccount() {
			return ErrCrossAccount
		}
		if seen[addr.Path] {
			return index.ErrPathConflict
		}
		dirs = append(dirs, addr)
	}

	var mgr *index.Manager
	var sm *starmap.StarMap
	var baseRoot *index.RootPointer
	var baseETag string
	var baseTree *index.MemoryTree
	var err error
	if view == nil {
		mgr, sm, err = c.managerForAddress(ctx, firstAddr)
		if err != nil {
			return err
		}
		baseRoot, baseETag, _, baseTree, err = mgr.LoadHead(ctx)
		if err != nil {
			return err
		}
	} else {
		mgr, sm = view.manager, view.starMap
		baseRoot, baseETag, baseTree = view.root, view.tag, view.tree
	}
	engine := c.opts.Policy
	if c.useDefaults && mgr.MetadataFormat == index.MetadataFormat {
		engine = policy.MetadataEngine()
	}
	now := time.Now()
	nextTree := baseTree.Clone()
	for _, p := range remove {
		delete(nextTree.Entries, p)
	}
	if len(dirs) > 0 && mgr.MetadataFormat != index.MetadataFormat {
		return errors.New("fabric: explicit directories require AXM1")
	}
	for _, addr := range dirs {
		if addr.Path == "/" {
			continue
		}
		if e, ok := nextTree.Entries[addr.Path]; ok && !e.IsExpired(now) {
			if e.Layout != "directory" {
				return index.ErrPathConflict
			}
			continue
		}
		nextTree.Entries[addr.Path] = index.Entry{Path: addr.Path, Layout: "directory", PolicyClass: engine.Match(addr.Path).Class, StarMapVersion: sm.Version, ModTimeUnix: now.Unix()}
	}
	if err = nextTree.ValidatePaths(now, paths); err != nil {
		return err
	}

	// Group medium files (16KB - 4MB) by (parentDir, policy.GroupKey()) for directory-affine Packs.
	type packItem struct {
		key      []byte
		envelope *data.KeyEnvelope
		addr     *uri.Address
		rule     policy.Rule
		plain    []byte
	}
	type packGroupKey struct {
		dir      string
		polGroup string
	}
	packGroups := make(map[packGroupKey][]packItem)

	for i, f := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		addr := parsed[i]
		plain, err := io.ReadAll(f.Content)
		if err != nil {
			return err
		}
		rule := engine.Match(addr.Path)
		// Preserve protection across ordinary CLI and agent updates.
		if encrypt || baseTree.Entries[addr.Path].Encrypted {
			rule.Encryption = policy.EncryptionE2E
		}
		key := c.opts.EncryptionKey
		var envelope *data.KeyEnvelope
		if rule.IsEncrypted() && mgr.MetadataFormat == index.MetadataFormat {
			key, envelope, err = data.NewFileKey(key)
			if err != nil {
				return err
			}
		}
		var expiresAt int64
		if ttl := rule.TTLDuration(); ttl > 0 {
			expiresAt = now.Add(ttl).Unix()
		}

		switch {
		// Plain records must stay outside encrypted pages. Empty files have no payload.
		case len(plain) < data.InlineThreshold && (mgr.MetadataFormat == "" || rule.IsEncrypted() || len(plain) == 0):
			enc, comp, digest, err := data.EncodeRecord(plain, path.Base(addr.Path), rule.IsEncrypted(), key, []byte(addr.Path))
			if err != nil {
				return err
			}
			nextTree.Entries[addr.Path] = index.Entry{
				Path:           addr.Path,
				Size:           int64(len(plain)),
				Layout:         "inline",
				PolicyClass:    rule.Class,
				PolicyGroup:    rule.GroupKey(),
				Encrypted:      rule.IsEncrypted(),
				Encryption:     envelope,
				Compressed:     comp,
				StarMapVersion: sm.Version,
				ModTimeUnix:    now.Unix(),
				ExpiresAtUnix:  expiresAt,
				RecordDigest:   digest,
				InlineBytes:    enc,
			}

		// Stream guarded batches one object at a time instead of buffering
		// all changed blocks of a large snapshot in the pack groups.
		case view == nil && len(plain) <= data.LargeFileThreshold:
			gk := packGroupKey{dir: path.Dir(addr.Path), polGroup: rule.GroupKey()}
			packGroups[gk] = append(packGroups[gk], packItem{key: key, envelope: envelope, addr: addr, rule: rule, plain: plain})

		default:
			chunks := data.ChunkData(plain, path.Base(addr.Path), data.DefaultChunkSize)
			var chunkRefs []index.ChunkRef
			var logicalOff int64
			placementPol := rule.PlacementPolicy()

			for _, ch := range chunks {
				enc, comp, digest, err := data.EncodeRecord(ch, path.Base(addr.Path), rule.IsEncrypted(), key, []byte(addr.Path))
				if err != nil {
					return err
				}
				cid := data.ComputeCID(enc)
				pools, err := c.router.SelectPools(cid, sm, placementPol)
				if err != nil {
					return err
				}
				poolIDs, err := c.putChunkToPools(ctx, sm, "chunks/"+strings.TrimPrefix(cid, "b3:"), enc, pools)
				if err != nil {
					return err
				}
				chunkRefs = append(chunkRefs, index.ChunkRef{
					CID:           cid,
					LogicalOffset: logicalOff,
					LogicalSize:   int64(len(ch)),
					PhysicalSize:  int64(len(enc)),
					Compressed:    comp,
					Encrypted:     rule.IsEncrypted(),
					RecordDigest:  digest,
					PoolIDs:       poolIDs,
				})
				logicalOff += int64(len(ch))
			}

			nextTree.Entries[addr.Path] = index.Entry{
				Path:           addr.Path,
				Size:           int64(len(plain)),
				Layout:         "striped",
				PolicyClass:    rule.Class,
				PolicyGroup:    rule.GroupKey(),
				Encrypted:      rule.IsEncrypted(),
				Encryption:     envelope,
				StarMapVersion: sm.Version,
				ModTimeUnix:    now.Unix(),
				ExpiresAtUnix:  expiresAt,
				RecordDigest:   data.ComputeCID(plain),
				Chunks:         chunkRefs,
			}
		}
	}

	// Build and flush directory-affine Packs
	for _, items := range packGroups {
		if len(items) == 0 {
			continue
		}
		rule := items[0].rule
		placementPol := rule.PlacementPolicy()

		pb := data.NewPackBuilder()
		type pendingEntry struct {
			envelope *data.KeyEnvelope
			addr     *uri.Address
			meta     data.PackRecordMeta
			rule     policy.Rule
			size     int64
		}
		var pending []pendingEntry

		flushPack := func() error {
			if pb.Len() == 0 {
				return nil
			}
			packCID, blob := pb.Build()
			pools, err := c.router.SelectPools(packCID, sm, placementPol)
			if err != nil {
				return err
			}
			poolIDs, err := c.putChunkToPools(ctx, sm, "chunks/"+strings.TrimPrefix(packCID, "b3:"), blob, pools)
			if err != nil {
				return err
			}
			for _, pe := range pending {
				var expiresAt int64
				if ttl := pe.rule.TTLDuration(); ttl > 0 {
					expiresAt = now.Add(ttl).Unix()
				}
				nextTree.Entries[pe.addr.Path] = index.Entry{
					Path:           pe.addr.Path,
					Size:           pe.size,
					Layout:         "packed",
					PolicyClass:    pe.rule.Class,
					PolicyGroup:    pe.rule.GroupKey(),
					Encrypted:      pe.meta.Encrypted,
					Encryption:     pe.envelope,
					Compressed:     pe.meta.Compressed,
					StarMapVersion: sm.Version,
					ModTimeUnix:    now.Unix(),
					ExpiresAtUnix:  expiresAt,
					RecordDigest:   pe.meta.RecordDigest,
					PackRef: &index.PackRef{
						CID:     packCID,
						Offset:  pe.meta.Offset,
						Length:  pe.meta.Length,
						PoolIDs: poolIDs,
					},
				}
			}
			pb = data.NewPackBuilder()
			pending = nil
			return nil
		}

		for _, it := range items {
			meta, err := pb.Append(it.plain, path.Base(it.addr.Path), it.rule.IsEncrypted(), it.key, []byte(it.addr.Path))
			if err != nil {
				return err
			}
			pending = append(pending, pendingEntry{envelope: it.envelope, addr: it.addr, meta: meta, rule: it.rule, size: int64(len(it.plain))})
			if pb.Len() >= data.DefaultPackTarget {
				if err := flushPack(); err != nil {
					return err
				}
			}
		}
		if err := flushPack(); err != nil {
			return err
		}
	}

	if view != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return mgr.CommitDirectory(ctx, baseRoot, baseETag, baseTree, nextTree, sm.Version, "publish encrypted batch", view.prefix.Path)
	}
	_, _, err = mgr.CommitTree(ctx, baseRoot, baseETag, baseTree, nextTree, sm.Version, fmt.Sprintf("put %d file(s)", len(files)))
	return err
}

func (c *FabricClient) putChunkToPools(ctx context.Context, sm *starmap.StarMap, key string, blob []byte, pools []starmap.Pool) ([]string, error) {
	poolIDs := make([]string, 0, len(pools))
	for _, p := range pools {
		st, err := c.resolveStore(sm, p)
		if err != nil {
			return nil, err
		}
		if _, err := st.PutChunk(ctx, key, bytes.NewReader(blob), int64(len(blob))); err != nil {
			return nil, err
		}
		poolIDs = append(poolIDs, p.ID)
	}
	return poolIDs, nil
}

func (c *FabricClient) Open(ctx context.Context, rawURI string) (io.ReadSeekCloser, error) {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return nil, err
	}
	if strings.HasSuffix(rawURI, "/") {
		return nil, ErrIsDirectory
	}
	_, sm, _, tree, err := mgrLoadOrErr(ctx, c, addr)
	if err != nil {
		return nil, err
	}
	e, ok := tree.Entries[addr.Path]
	if !ok || e.IsExpired(time.Now()) {
		return nil, ErrNotFound
	}

	return c.openEntry(ctx, sm, e)
}
func (c *FabricClient) openEntry(ctx context.Context, sm *starmap.StarMap, e index.Entry) (io.ReadSeekCloser, error) {
	if e.Layout == "directory" {
		return nil, ErrIsDirectory
	}
	key, err := data.FileKey(c.opts.EncryptionKey, e.Encryption)
	if err != nil {
		return nil, err
	}
	switch e.Layout {
	case "inline":
		plain, err := data.DecodeRecord(e.InlineBytes, e.Compressed, e.Encrypted, key, []byte(e.Path), e.RecordDigest)
		if err != nil {
			return nil, err
		}
		return &bytesReadSeekCloser{Reader: bytes.NewReader(plain)}, nil

	case "packed":
		if e.PackRef == nil {
			return nil, errors.New("fabric: missing pack_ref")
		}
		plain, err := c.getRangeFromPools(ctx, sm, e.StarMapVersion, "chunks/"+strings.TrimPrefix(e.PackRef.CID, "b3:"), e.PackRef.PoolIDs, e.PackRef.Offset, e.PackRef.Length, func(raw []byte) ([]byte, error) {
			return data.DecodeRecord(raw, e.Compressed, e.Encrypted, key, []byte(e.Path), e.RecordDigest)
		})
		if err != nil {
			return nil, err
		}
		return &bytesReadSeekCloser{Reader: bytes.NewReader(plain)}, nil

	case "striped":
		return &stripedReader{
			fileKey: key,
			ctx:     ctx,
			client:  c,
			sm:      sm,
			entry:   e,
			aad:     []byte(e.Path),
			cache:   make(map[int][]byte),
		}, nil

	default:
		return nil, fmt.Errorf("fabric: unsupported layout %q", e.Layout)
	}
}

func (c *FabricClient) getRangeFromPools(ctx context.Context, latestSM *starmap.StarMap, version int, key string, poolIDs []string, offset, length int64, decode func([]byte) ([]byte, error)) ([]byte, error) {
	sm := latestSM
	if version > 0 && latestSM.Version != version {
		hist, err := c.opts.Discovery.ResolveVersion(ctx, latestSM.Domain, latestSM.Port, version)
		if err != nil {
			return nil, err
		}
		sm = hist
	}
	var lastErr error
	for _, pid := range poolIDs {
		p, ok := sm.FindPool(pid)
		if !ok {
			lastErr = starmap.ErrPoolNotFound
			continue
		}
		st, err := c.resolveStore(sm, *p)
		if err != nil {
			lastErr = err
			continue
		}
		rc, err := st.GetRange(ctx, key, offset, length)
		if err != nil {
			lastErr = err
			continue
		}
		b, err := io.ReadAll(io.LimitReader(rc, length+1))
		rc.Close()
		if err == nil && int64(len(b)) != length {
			err = index.ErrIntegrity
		}
		if err == nil {
			b, err = decode(b)
		}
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

func (c *FabricClient) Delete(ctx context.Context, rawURI string) error {
	if strings.HasSuffix(rawURI, "/") {
		return ErrIsDirectory
	}
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return err
	}
	mgr, sm, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return err
	}
	baseRoot, baseETag, _, baseTree, err := mgr.LoadHead(ctx)
	if err != nil {
		return err
	}
	if e, ok := baseTree.Entries[addr.Path]; ok && e.Layout == "directory" {
		return ErrIsDirectory
	} else if !ok {
		return ErrNotFound
	}
	nextTree := baseTree.Clone()
	delete(nextTree.Entries, addr.Path)
	_, _, err = mgr.CommitTree(ctx, baseRoot, baseETag, baseTree, nextTree, sm.Version, "delete")
	return err
}

func (c *FabricClient) Locate(ctx context.Context, rawURI string) (*orbit.LocationHint, error) {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return nil, err
	}
	mgr, latestSM, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return nil, err
	}
	_, _, _, tree, err := mgr.LoadHead(ctx)
	if err != nil {
		return nil, err
	}
	e, ok := tree.Entries[addr.Path]
	if !ok || e.IsExpired(time.Now()) {
		return nil, ErrNotFound
	}

	if e.Layout == "directory" {
		return nil, ErrIsDirectory
	}
	sm := latestSM
	if e.StarMapVersion > 0 && latestSM.Version != e.StarMapVersion {
		hist, err := c.opts.Discovery.ResolveVersion(ctx, addr.Domain, addr.Port, e.StarMapVersion)
		if err != nil {
			return nil, err
		}
		sm = hist
	}

	var segments []orbit.SegmentPlacement
	switch e.Layout {
	case "inline":
		segments = append(segments, orbit.SegmentPlacement{
			Start:   0,
			End:     e.Size,
			PoolIDs: []string{mgr.PrimaryPoolID},
		})
	case "packed":
		if e.PackRef != nil {
			segments = append(segments, orbit.SegmentPlacement{
				Start:   0,
				End:     e.Size,
				PoolIDs: e.PackRef.PoolIDs,
			})
		}
	case "striped":
		for _, ch := range e.Chunks {
			segments = append(segments, orbit.SegmentPlacement{
				Start:   ch.LogicalOffset,
				End:     ch.LogicalOffset + ch.LogicalSize,
				PoolIDs: ch.PoolIDs,
			})
		}
	}

	return orbit.ComputeLocationHint(addr.String(), e.StarMapVersion, e.Size, segments, sm), nil
}

func (c *FabricClient) Snapshot(ctx context.Context, rawURI string) (string, error) {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return "", err
	}
	mgr, _, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return "", err
	}
	root, _, _, _, err := mgr.LoadHead(ctx)
	if err != nil {
		return "", err
	}
	return root.CommitID, nil
}

func (c *FabricClient) Rollback(ctx context.Context, uriPrefix string, snapshotID string) error {
	addr, err := uri.Parse(uriPrefix, c.opts.URIConfig)
	if err != nil {
		return err
	}
	mgr, sm, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return err
	}
	_, _, err = mgr.Rollback(ctx, addr.Path, snapshotID, sm.Version)
	return err
}

// RecoverVaultFile recovers a vault-protected file from backup pools when the primary pool is unavailable.
func (c *FabricClient) RecoverVaultFile(ctx context.Context, rawURI string) ([]byte, error) {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return nil, err
	}
	sm, err := c.opts.Discovery.Resolve(ctx, addr.Domain, addr.Port)
	if err != nil {
		return nil, err
	}
	userHash := starmap.ComputeUserHash(addr.CanonicalAccount())
	rec, err := c.opts.Discovery.LoadAccountRecord(ctx, addr.Domain, addr.Port, userHash, sm.PublicKey)
	if err != nil {
		return nil, err
	}
	resolver := func(poolID string) (store.ChunkStoreSPI, error) {
		p, ok := sm.FindPool(poolID)
		if !ok {
			return nil, starmap.ErrPoolNotFound
		}
		return c.resolveStore(sm, *p)
	}
	mgr := index.NewManager(userHash, rec.Epoch, rec.HomePoolID, nil, rec.RecoveryPoolIDs, resolver)
	mgr.DataKey = c.opts.EncryptionKey
	mgr.MetadataFormat = rec.MetadataFormat
	_, tree, err := mgr.RecoverVaultFromBackups(ctx)
	if err != nil {
		return nil, err
	}
	e, ok := tree.Entries[addr.Path]
	if !ok {
		return nil, ErrNotFound
	}
	// Recovery pools carry independent copies, even if Orbit chose other pools.
	e.StarMapVersion = sm.Version
	if e.PackRef != nil {
		e.PackRef.PoolIDs = rec.RecoveryPoolIDs
	}
	for i := range e.Chunks {
		e.Chunks[i].PoolIDs = rec.RecoveryPoolIDs
	}
	reader, err := c.openEntry(ctx, sm, e)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	b, err := io.ReadAll(reader)
	if err == nil && (int64(len(b)) != e.Size || data.ComputeCID(b) != e.RecordDigest) {
		return nil, index.ErrIntegrity
	}
	return b, err
}

// ResumeVault retries backup publication without creating another commit.
func (c *FabricClient) ResumeVault(ctx context.Context, rawURI, id string) error {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return err
	}
	mgr, _, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return err
	}
	return mgr.ResumeVault(ctx, id)
}

type bytesReadSeekCloser struct {
	*bytes.Reader
}

func (b *bytesReadSeekCloser) Close() error { return nil }

type stripedReader struct {
	fileKey []byte
	ctx     context.Context
	client  *FabricClient
	sm      *starmap.StarMap
	entry   index.Entry
	aad     []byte
	pos     int64
	cache   map[int][]byte
}

func (s *stripedReader) Read(p []byte) (int, error) {
	if s.pos >= s.entry.Size {
		return 0, io.EOF
	}
	totalRead := 0
	for len(p) > 0 && s.pos < s.entry.Size {
		idx, chunkOff := s.findChunk(s.pos)
		if idx < 0 {
			return totalRead, io.EOF
		}
		plain, err := s.loadChunk(idx)
		if err != nil {
			return totalRead, err
		}
		n := copy(p, plain[chunkOff:])
		s.pos += int64(n)
		totalRead += n
		p = p[n:]
	}
	return totalRead, nil
}

func (s *stripedReader) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = s.pos + offset
	case io.SeekEnd:
		next = s.entry.Size + offset
	default:
		return 0, errors.New("fabric: invalid whence")
	}
	if next < 0 {
		return 0, errors.New("fabric: negative seek position")
	}
	s.pos = next
	return s.pos, nil
}

func (s *stripedReader) Close() error {
	s.cache = nil
	return nil
}

func (s *stripedReader) findChunk(pos int64) (int, int64) {
	for i, ch := range s.entry.Chunks {
		if pos >= ch.LogicalOffset && pos < ch.LogicalOffset+ch.LogicalSize {
			return i, pos - ch.LogicalOffset
		}
	}
	return -1, 0
}

func (s *stripedReader) loadChunk(idx int) ([]byte, error) {
	if b, ok := s.cache[idx]; ok {
		return b, nil
	}
	ch := s.entry.Chunks[idx]
	plain, err := s.client.getRangeFromPools(s.ctx, s.sm, s.entry.StarMapVersion, "chunks/"+strings.TrimPrefix(ch.CID, "b3:"), ch.PoolIDs, 0, ch.PhysicalSize, func(raw []byte) ([]byte, error) {
		if data.ComputeCID(raw) != ch.CID {
			return nil, index.ErrIntegrity
		}
		b, err := data.DecodeRecord(raw, ch.Compressed, ch.Encrypted, s.fileKey, s.aad, ch.RecordDigest)
		if err == nil && int64(len(b)) != ch.LogicalSize {
			return nil, index.ErrIntegrity
		}
		return b, err
	})
	if err != nil {
		return nil, err
	}
	s.cache[idx] = plain
	return plain, nil
}
