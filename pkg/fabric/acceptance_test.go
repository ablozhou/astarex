package fabric_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/mcp"
	"github.com/ablozhou/astarex/pkg/policy"
	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/store"
	"github.com/ablozhou/astarex/pkg/uri"
)

type testEnv struct {
	home     string
	priv     ed25519.PrivateKey
	encKey   []byte
	disc     *starmap.Discovery
	uriCfg   uri.Config
	poolADir string
	poolBDir string
}

func setupEnv(t *testing.T) *testEnv {
	t.Helper()
	home := t.TempDir()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encKey := make([]byte, 32)
	_, _ = rand.Read(encKey)

	poolADir := filepath.Join(home, "pool-a")
	poolBDir := filepath.Join(home, "pool-b")

	sm := &starmap.StarMap{
		Domain:    "local",
		Version:   1,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Pools: []starmap.Pool{
			{
				ID:       "pool-a",
				Provider: "cloudflare-r2",
				Region:   "wnam",
				Endpoint: poolADir,
				Adapter:  "localfs",
				Weight:   100,
				Tier:     "zero-egress",
				Roles:    []string{"index", "hot", "public"},
			},
			{
				ID:       "pool-b",
				Provider: "private-nas",
				Region:   "home",
				Endpoint: poolBDir,
				Adapter:  "localfs",
				Weight:   100,
				Tier:     "private",
				Roles:    []string{"index", "hot", "cold"},
			},
		},
	}
	if err := sm.Sign(priv); err != nil {
		t.Fatal(err)
	}
	disc := starmap.NewDiscovery(home)
	if err := disc.SaveLocal(sm); err != nil {
		t.Fatal(err)
	}

	cfg := uri.Config{DefaultDomain: "local", CurrentUser: "andy"}
	c := fabric.NewClient(fabric.Options{
		URIConfig:     cfg,
		Discovery:     disc,
		Policy:        policy.DefaultEngine(),
		EncryptionKey: encKey,
	})
	if _, err := c.InitAccount(context.Background(), "local", "andy", priv, "pool-a", []string{"pool-b"}); err != nil {
		t.Fatal(err)
	}

	return &testEnv{
		home:     home,
		priv:     priv,
		encKey:   encKey,
		disc:     disc,
		uriCfg:   cfg,
		poolADir: poolADir,
		poolBDir: poolBDir,
	}
}

func (e *testEnv) newClient(overrides map[string]store.ChunkStoreSPI) *fabric.FabricClient {
	return fabric.NewClient(fabric.Options{
		URIConfig:     e.uriCfg,
		Discovery:     starmap.NewDiscovery(e.home),
		Policy:        policy.DefaultEngine(),
		EncryptionKey: e.encKey,
		PoolOverrides: overrides,
	})
}

func readAll(t *testing.T, c fabric.Client, rawURI string) string {
	t.Helper()
	rc, err := c.Open(context.Background(), rawURI)
	if err != nil {
		t.Fatalf("Open(%s): %v", rawURI, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll(%s): %v", rawURI, err)
	}
	return string(b)
}

// Acceptance 1: New device finds the original root after pool weights change.
func TestAcceptance_NewDeviceAfterReweight(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)
	devA := env.newClient(nil)

	if err := devA.Put(ctx, "ax://~/docs/spec.md", bytes.NewBufferString("v1-spec"), 7); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Reweight pool-b to 9999 in StarMap v2
	smV2 := &starmap.StarMap{
		Domain:    "local",
		Version:   2,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Pools: []starmap.Pool{
			{ID: "pool-a", Provider: "cloudflare-r2", Region: "wnam", Endpoint: env.poolADir, Adapter: "localfs", Weight: 10, Tier: "zero-egress", Roles: []string{"index", "hot", "public"}},
			{ID: "pool-b", Provider: "private-nas", Region: "home", Endpoint: env.poolBDir, Adapter: "localfs", Weight: 9999, Tier: "private", Roles: []string{"index", "hot", "cold"}},
		},
	}
	if err := smV2.Sign(env.priv); err != nil {
		t.Fatal(err)
	}
	if err := env.disc.SaveLocal(smV2); err != nil {
		t.Fatal(err)
	}

	// Fresh device B must still locate home_pool_id = pool-a and read spec.md
	devB := env.newClient(nil)
	got := readAll(t, devB, "ax://andy@local/docs/spec.md")
	if got != "v1-spec" {
		t.Fatalf("got %q, want v1-spec", got)
	}
}

// Acceptance 2: Two devices concurrent commits merge cleanly via CAS + 3-way merge.
func TestAcceptance_ConcurrentCommitsAndMerge(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)
	devA := env.newClient(nil)
	devB := env.newClient(nil)

	errCh := make(chan error, 2)
	go func() {
		errCh <- devA.Put(ctx, "ax://~/docs/a.md", bytes.NewBufferString("from-A"), 6)
	}()
	go func() {
		errCh <- devB.Put(ctx, "ax://~/docs/b.md", bytes.NewBufferString("from-B"), 6)
	}()

	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("concurrent Put %d failed: %v", i, err)
		}
	}

	verifier := env.newClient(nil)
	if got := readAll(t, verifier, "ax://~/docs/a.md"); got != "from-A" {
		t.Fatalf("a.md = %q, want from-A", got)
	}
	if got := readAll(t, verifier, "ax://~/docs/b.md"); got != "from-B" {
		t.Fatalf("b.md = %q, want from-B", got)
	}
}

// Acceptance 3: Rollback /.agents/ preserves concurrent writes to /docs/.
func TestAcceptance_RollbackAgentsPreservesDocs(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)
	c := env.newClient(nil)

	if err := c.Put(ctx, "ax://~/.agents/memory.json", bytes.NewBufferString(`{"clean":true}`), 14); err != nil {
		t.Fatal(err)
	}
	snapID, err := c.Snapshot(ctx, "ax://~/.agents/")
	if err != nil {
		t.Fatal(err)
	}

	// Poison .agents and concurrently write /docs/note.md
	if err := c.Put(ctx, "ax://~/.agents/memory.json", bytes.NewBufferString(`{"poisoned":true}`), 17); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx, "ax://~/docs/note.md", bytes.NewBufferString("keep-me"), 7); err != nil {
		t.Fatal(err)
	}

	if err := c.Rollback(ctx, "ax://~/.agents", snapID); err != nil {
		t.Fatalf("Rollback: %v", err)
	}

	if got := readAll(t, c, "ax://~/.agents/memory.json"); got != `{"clean":true}` {
		t.Fatalf("rolled back memory.json = %q, want clean", got)
	}
	if got := readAll(t, c, "ax://~/docs/note.md"); got != "keep-me" {
		t.Fatalf("docs/note.md = %q, want keep-me", got)
	}
}

type downStore struct{ store.RootStore }

func (d *downStore) GetChunk(ctx context.Context, key string) (io.ReadCloser, store.ChunkMeta, error) {
	return nil, store.ChunkMeta{}, store.ErrUnavailable
}
func (d *downStore) GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error) {
	return nil, store.ErrUnavailable
}

// Acceptance 4: Recover vault data using only backup pools when primary is down.
func TestAcceptance_VaultRecoveryFromBackupOnly(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)
	c := env.newClient(nil)

	// /.agents is vault-class (replicas: 2, cross_cloud: true, recovery record on pool-b)
	if err := c.Put(ctx, "ax://~/.agents/vault-secret.txt", bytes.NewBufferString("top-secret-vault"), 16); err != nil {
		t.Fatalf("Put vault: %v", err)
	}

	// Simulate pool-a completely down
	recoveryClient := env.newClient(map[string]store.ChunkStoreSPI{
		"pool-a": &downStore{},
	})

	recovered, err := recoveryClient.RecoverVaultFile(ctx, "ax://~/.agents/vault-secret.txt")
	if err != nil {
		t.Fatalf("RecoverVaultFile: %v", err)
	}
	if string(recovered) != "top-secret-vault" {
		t.Fatalf("recovered = %q, want top-secret-vault", string(recovered))
	}
}

// Acceptance 5: Agent authorized for only one file cannot read other files in the same Pack.
func TestAcceptance_MCPPackIsolation(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)
	c := env.newClient(nil)

	// Two 20KB files in /docs -> packed together into the SAME Pack Object
	allowedData := bytes.Repeat([]byte("A"), 20*1024)
	secretData := bytes.Repeat([]byte("S"), 20*1024)

	err := c.PutBatch(ctx, []fabric.BatchFile{
		{URI: "ax://~/docs/allowed.txt", Content: bytes.NewReader(allowedData), Size: int64(len(allowedData))},
		{URI: "ax://~/docs/secret.txt", Content: bytes.NewReader(secretData), Size: int64(len(secretData))},
	})
	if err != nil {
		t.Fatalf("PutBatch: %v", err)
	}

	info1, _ := c.Stat(ctx, "ax://~/docs/allowed.txt")
	info2, _ := c.Stat(ctx, "ax://~/docs/secret.txt")
	if info1.Layout != "packed" || info2.Layout != "packed" {
		t.Fatalf("expected packed layout, got %s and %s", info1.Layout, info2.Layout)
	}

	// Issue UCAN scoped ONLY to allowed.txt
	tok, err := auth.IssueRoot(env.priv, "sandbox-agent", time.Hour, []auth.Capability{
		{With: "ax://andy@local/docs/allowed.txt", Can: auth.CapRead},
	})
	if err != nil {
		t.Fatal(err)
	}

	srv := mcp.NewServer(c, env.uriCfg, tok)
	srv.TrustedIssuer = auth.IssuerID(env.priv.Public().(ed25519.PublicKey))
	srv.ExpectedAudience = "sandbox-agent"

	allowedArgs, _ := json.Marshal(map[string]any{"uri": "ax://~/docs/allowed.txt"})
	got, err := srv.CallTool(ctx, "ax_read", allowedArgs, tok)
	if err != nil {
		t.Fatalf("ax_read allowed.txt failed: %v", err)
	}
	if len(got) != len(allowedData) {
		t.Fatalf("allowed.txt length = %d, want %d", len(got), len(allowedData))
	}

	secretArgs, _ := json.Marshal(map[string]any{"uri": "ax://~/docs/secret.txt"})
	if _, err := srv.CallTool(ctx, "ax_read", secretArgs, tok); err == nil {
		t.Fatalf("expected ax_read secret.txt to be denied")
	}
}

type countingRootStore struct {
	store.RootStore
	puts atomic.Int64
}

func (c *countingRootStore) PutChunk(ctx context.Context, key string, r io.Reader, size int64) (string, error) {
	c.puts.Add(1)
	return c.RootStore.PutChunk(ctx, key, r, size)
}
func (c *countingRootStore) PutIfAbsent(ctx context.Context, key string, r io.Reader, size int64) (string, error) {
	c.puts.Add(1)
	return c.RootStore.PutIfAbsent(ctx, key, r, size)
}
func (c *countingRootStore) PutIfMatch(ctx context.Context, key string, expectedETag string, r io.Reader, size int64) (string, error) {
	c.puts.Add(1)
	return c.RootStore.PutIfMatch(ctx, key, expectedETag, r, size)
}

// Benchmark / PRD section 3 verification: PutBatch of 10,000 1 KiB files reduces cloud PUTs by >= 99%.
func TestAcceptance_PutBatch10kSmallFilesPUTReduction(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)

	rawPoolA, err := store.NewLocalFSAdapter(env.poolADir)
	if err != nil {
		t.Fatal(err)
	}
	counter := &countingRootStore{RootStore: rawPoolA}
	c := env.newClient(map[string]store.ChunkStoreSPI{
		"pool-a": counter,
	})

	const numFiles = 10000
	payload := bytes.Repeat([]byte("x"), 1024)
	batch := make([]fabric.BatchFile, numFiles)
	for i := 0; i < numFiles; i++ {
		batch[i] = fabric.BatchFile{
			URI:     fmt.Sprintf("ax://~/many/f-%05d.txt", i),
			Content: bytes.NewReader(payload),
			Size:    1024,
		}
	}

	if err := c.PutBatch(ctx, batch); err != nil {
		t.Fatalf("PutBatch 10k: %v", err)
	}

	puts := counter.puts.Load()
	t.Logf("10,000 x 1 KiB files PutBatch total cloud PUTs = %d (reduction = %.2f%%)", puts, (1.0-float64(puts)/float64(numFiles))*100.0)
	if puts > 100 { // <= 100 PUTs means >= 99% reduction vs 10,000 PUTs
		t.Fatalf("expected <= 100 PUTs (>= 99%% reduction), got %d", puts)
	}
}
