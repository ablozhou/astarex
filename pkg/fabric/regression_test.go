package fabric_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/index"
	"github.com/ablozhou/astarex/pkg/store"
	"io"
	"strings"
	"testing"
)

type casHook struct {
	store.RootStore
	before func()
	lost   bool
}

func (s *casHook) PutIfMatch(ctx context.Context, k, etag string, r io.Reader, n int64) (string, error) {
	if f := s.before; f != nil {
		s.before = nil
		f()
	}
	tag, err := s.RootStore.PutIfMatch(ctx, k, etag, r, n)
	if err == nil && s.lost {
		return "", store.ErrUnavailable
	}
	return tag, err
}
func hooked(t *testing.T, env *testEnv, hook func(), lost bool) *fabric.FabricClient {
	a, err := store.NewLocalFSAdapter(env.poolADir)
	if err != nil {
		t.Fatal(err)
	}
	return env.newClient(map[string]store.ChunkStoreSPI{"pool-a": &casHook{a, hook, lost}})
}
func putText(t *testing.T, c fabric.Client, p, s string) {
	t.Helper()
	if err := c.Put(context.Background(), p, strings.NewReader(s), int64(len(s))); err != nil {
		t.Fatal(err)
	}
}
func TestVaultLayoutsAndEmpty(t *testing.T) {
	for _, n := range []int{64, 20000, 5000000} {
		env := setupEnv(t)
		ctx := context.Background()
		c := env.newClient(nil)
		p := "ax://~/.agents/item.zip"
		value := bytes.Repeat([]byte("v"), n)
		putText(t, c, p, string(value))
		r := env.newClient(map[string]store.ChunkStoreSPI{"pool-a": &downStore{}})
		got, err := r.RecoverVaultFile(ctx, p)
		if err != nil || !bytes.Equal(got, value) {
			t.Errorf("recover size %d: %v", n, err)
		}
		if err := c.Delete(ctx, p); err != nil {
			t.Fatal(err)
		}
		if _, err := r.RecoverVaultFile(ctx, p); !errors.Is(err, fabric.ErrNotFound) {
			t.Errorf("stale recovery %d: %v", n, err)
		}
	}
}
func TestRollbackCAS(t *testing.T) {
	for _, other := range []string{"ax://~/docs/note", "ax://~/.agents/note", "ax://~/.agents/new"} {
		env := setupEnv(t)
		ctx := context.Background()
		c := env.newClient(nil)
		p := "ax://~/.agents/note"
		putText(t, c, p, "before")
		id, err := c.Snapshot(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		putText(t, c, p, "current")
		rb := hooked(t, env, func() { putText(t, c, other, "concurrent") }, false)
		err = rb.Rollback(ctx, "ax://~/.agents", id)
		if strings.Contains(other, ".agents") {
			if !errors.Is(err, index.ErrCommitConflict) {
				t.Errorf("missing rollback conflict %s: %v", other, err)
			}
		} else if err != nil || readAll(t, c, p) != "before" {
			t.Fatal(err)
		}
		if readAll(t, c, other) != "concurrent" {
			t.Fatal("lost write")
		}
	}
}
func TestConflictLayouts(t *testing.T) {
	for _, n := range []int{64, 20000, 5000000} {
		env := setupEnv(t)
		c := env.newClient(nil)
		p := "ax://~/docs/a.zip"
		writer := hooked(t, env, func() { putText(t, c, p, "other") }, false)
		v := strings.Repeat("a", n)
		putText(t, writer, p, v)
		list, err := c.List(context.Background(), "ax://~/docs")
		if err != nil || len(list) != 2 || readAll(t, c, p) != "other" {
			t.Fatal(list, err)
		}
		if readAll(t, c, list[1].URI) != v {
			t.Fatal("conflict copy damaged")
		}
	}
}
func TestLostCASAcknowledgement(t *testing.T) {
	env := setupEnv(t)
	c := hooked(t, env, nil, true)
	putText(t, c, "ax:///docs/a", "value")
	if readAll(t, c, "ax:///docs/a") != "value" {
		t.Fatal("lost data")
	}
}

type failingRecovery struct{ *store.LocalFSAdapter }

func (f failingRecovery) PutChunk(ctx context.Context, key string, r io.Reader, n int64) (string, error) {
	if strings.Contains(key, "/recovery/") {
		return "", store.ErrUnavailable
	}
	return f.LocalFSAdapter.PutChunk(ctx, key, r, n)
}
func TestResumeAndIntegrity(t *testing.T) {
	env := setupEnv(t)
	ctx := context.Background()
	b, err := store.NewLocalFSAdapter(env.poolBDir)
	if err != nil {
		t.Fatal(err)
	}
	c := env.newClient(map[string]store.ChunkStoreSPI{"pool-b": failingRecovery{b}})
	p := "ax://~/.agents/private"
	err = c.Put(ctx, p, strings.NewReader("contents"), 8)
	var pending *index.RecoveryPendingError
	if !errors.As(err, &pending) {
		t.Fatal(err)
	}
	c = env.newClient(nil)
	if err = c.ResumeVault(ctx, p, pending.CommitID); err != nil {
		t.Fatal(err)
	}
	if id, e := c.Snapshot(ctx, p); e != nil || id != pending.CommitID {
		t.Fatal(id, e)
	}
	got, err := c.RecoverVaultFile(ctx, p)
	if err != nil || string(got) != "contents" {
		t.Fatal(err)
	}
	putText(t, c, p, "next")
	keys, err := b.ListPrefix(ctx, "index/")
	if err != nil || len(keys) != 2 {
		t.Fatal(keys, err)
	}
	if _, err = b.PutChunk(ctx, keys[1], strings.NewReader("damaged"), 7); err != nil {
		t.Fatal(err)
	}
	if _, err = c.RecoverVaultFile(ctx, p); !errors.Is(err, index.ErrIntegrity) {
		t.Fatal("silently used stale recovery", err)
	}
}

type corruptRange struct{ *store.LocalFSAdapter }

func (f corruptRange) GetRange(ctx context.Context, key string, off, n int64) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(make([]byte, n))), nil
}
func TestBrokenReplica(t *testing.T) {
	env := setupEnv(t)
	p := "ax://~/.agents/file.zip"
	data := strings.Repeat("z", 22000)
	putText(t, env.newClient(nil), p, data)
	a, _ := store.NewLocalFSAdapter(env.poolADir)
	b, _ := store.NewLocalFSAdapter(env.poolBDir)
	for _, overrides := range []map[string]store.ChunkStoreSPI{{"pool-a": corruptRange{a}}, {"pool-b": corruptRange{b}}} {
		if readAll(t, env.newClient(overrides), p) != data {
			t.Fatal("failed replica retry")
		}
	}
	c := env.newClient(map[string]store.ChunkStoreSPI{"pool-a": corruptRange{a}, "pool-b": corruptRange{b}})
	if _, err := c.Open(context.Background(), p); err == nil {
		t.Fatal("accepted corrupt replicas")
	}
}
func TestWrongSnapshotAndMissingKey(t *testing.T) {
	env := setupEnv(t)
	ctx := context.Background()
	c := fabric.NewClient(fabric.Options{URIConfig: env.uriCfg, Discovery: env.disc})
	raw, _ := store.NewLocalFSAdapter(env.poolADir)
	before, _ := raw.ListPrefix(ctx, "")
	if err := c.Put(ctx, "ax:///private", strings.NewReader("x"), 1); err == nil {
		t.Fatal("missing key")
	}
	after, _ := raw.ListPrefix(ctx, "")
	if len(after) != len(before) {
		t.Fatal("objects created")
	}
	c = env.newClient(nil)
	if _, err := c.InitAccount(ctx, "local", "bob", env.priv, "pool-a", []string{"pool-b"}); err != nil {
		t.Fatal(err)
	}
	putText(t, c, "ax://bob@local/docs/file", "bob")
	id, err := c.Snapshot(ctx, "ax://bob@local/")
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Rollback(ctx, "ax://~/", id); err == nil {
		t.Fatal("accepted different account")
	}
}

func TestPortIsolationAndOldData(t *testing.T) {
	env := setupEnv(t)
	ctx := context.Background()
	c := env.newClient(nil)
	p := "ax://~/docs/item.zip"
	for _, n := range []int{20000, 5000000} {
		data := strings.Repeat("v", n)
		putText(t, c, p, data)
		sm, err := env.disc.Resolve(ctx, "local", 0)
		if err != nil {
			t.Fatal(err)
		}
		sm.Version++
		sm.Pools[1].Weight++
		if err = sm.Sign(env.priv); err != nil {
			t.Fatal(err)
		}
		if err = env.disc.SaveLocal(sm); err != nil {
			t.Fatal(err)
		}
		if readAll(t, env.newClient(nil), p) != data {
			t.Fatal("historical read")
		}
	}
	if err := c.PutBatch(ctx, []fabric.BatchFile{{URI: "ax://andy@localhost:8010/x"}, {URI: "ax://andy@localhost:8011/y"}}); !errors.Is(err, fabric.ErrCrossAccount) {
		t.Fatal(err)
	}
}

func TestMetadataAndOrdinaryData(t *testing.T) {
	env := setupEnv(t)
	ctx := context.Background()
	opts := fabric.Options{URIConfig: env.uriCfg, Discovery: env.disc, EncryptionKey: env.encKey}
	c := fabric.NewClient(opts)
	const plain = "ordinary-payload-5af70"
	const secret = "private-payload-c0441"
	const file = "ax://~/unlisted-name.txt"
	putText(t, c, file, plain)
	if err := c.PutEncrypted(ctx, "ax://~/.agents/private-name", strings.NewReader(secret), int64(len(secret))); err != nil {
		t.Fatal(err)
	}
	putText(t, c, "ax://~/.agents/ordinary-name", plain)
	infoVault, err := c.Stat(ctx, "ax://~/.agents/ordinary-name")
	if err != nil || infoVault.Encrypted {
		t.Fatal("default vault encryption", err)
	}
	if b, err := c.RecoverVaultFile(ctx, "ax://~/.agents/ordinary-name"); err != nil || string(b) != plain {
		t.Fatal("vault recovery", err)
	}
	info, err := c.Stat(ctx, file)
	if err != nil || info.Encrypted || info.Layout != "packed" {
		t.Fatal(info, err)
	}
	found := false
	for _, dir := range []string{env.poolADir, env.poolBDir} {
		st, err := store.NewLocalFSAdapter(dir)
		if err != nil {
			t.Fatal(err)
		}
		keys, err := st.ListPrefix(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, key := range keys {
			r, _, err := st.GetChunk(ctx, key)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(r)
			r.Close()
			if err != nil {
				t.Fatal(err)
			}
			for _, bad := range []string{"unlisted-name", "private-name", secret, "inline_bytes", "min_path", "tree_cid"} {
				if bytes.Contains(b, []byte(bad)) {
					t.Fatalf("exposed %s in %s", bad, key)
				}
			}
			if bytes.Contains(b, []byte(plain)) {
				found = true
			}
		}
	}
	if !found || readAll(t, fabric.NewClient(opts), file) != plain {
		t.Fatal("ordinary record layout")
	}
	opts.EncryptionKey = make([]byte, 32)
	wrong := fabric.NewClient(opts)
	if _, err = wrong.List(ctx, "ax://~/"); !errors.Is(err, index.ErrIntegrity) {
		t.Fatal("accepted wrong key", err)
	}
	if err = wrong.Put(ctx, file, strings.NewReader("oops"), 4); !errors.Is(err, index.ErrIntegrity) {
		t.Fatal(err)
	}
}

func TestDirectoryBoundary(t *testing.T) {
	env := setupEnv(t)
	c := env.newClient(nil)
	ctx := context.Background()
	putText(t, c, "ax:///docs/a", "a")
	putText(t, c, "ax:///docs-old/b", "b")
	items, err := c.List(ctx, "ax:///docs/")
	if err != nil || len(items) != 1 || !strings.HasSuffix(items[0].URI, "/docs/a") {
		t.Fatal(items, err)
	}
	if stat, err := c.Stat(ctx, "ax:///docs"); err != nil || !stat.IsDir {
		t.Fatal(stat, err)
	}
	for _, p := range []string{"ax:///docs", "ax:///docs/a/x", "ax:///docs/", "ax:///"} {
		if err := c.Put(ctx, p, strings.NewReader("value"), 5); err == nil {
			t.Fatal("accepted file/directory collision", p)
		}
	}
	if err := c.Delete(ctx, "ax:///docs/a/"); !errors.Is(err, fabric.ErrIsDirectory) {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "ax:///docs/a"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Stat(ctx, "ax:///docs"); !errors.Is(err, fabric.ErrNotFound) {
		t.Fatal(err)
	}
}
