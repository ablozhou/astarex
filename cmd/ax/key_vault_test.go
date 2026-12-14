package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/store"
	"github.com/ablozhou/astarex/pkg/uri"
)

// Existing fixtures exercise compatibility with pre-vault homes.
func initLegacyTest(ctx context.Context, args []string) error {
	return cmdInit(ctx, append([]string{"--legacy-plaintext-key"}, args...))
}

func testMasterPassword(t *testing.T, password string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "password")
	if err := os.WriteFile(p, []byte(password), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASTAREX_KEY_PASSWORD_FILE", p)
	return p
}

func TestKeyEnvelopeAuthentication(t *testing.T) {
	cfg := uri.Config{CurrentUser: "andy", DefaultDomain: "local"}
	key := bytes.Repeat([]byte{9}, 32)
	blob, err := sealMasterKey(key, "correct horse battery staple", cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := unsealMasterKey(blob, "correct horse battery staple", cfg)
	if err != nil || !bytes.Equal(got, key) {
		t.Fatalf("unlock: %v", err)
	}
	if _, err := unsealMasterKey(blob, "wrong password", cfg); err == nil {
		t.Fatal("accepted wrong password")
	}
	if _, err := unsealMasterKey(blob, "correct horse battery staple", uri.Config{CurrentUser: "bob", DefaultDomain: "local"}); err == nil {
		t.Fatal("accepted wrong identity")
	}
	var envelope keyEnvelope
	if err := json.Unmarshal(blob, &envelope); err != nil {
		t.Fatal(err)
	}
	envelope.Iterations = 2147483647
	bad, _ := json.Marshal(envelope)
	if _, err := unsealMasterKey(bad, "correct horse battery staple", cfg); err == nil {
		t.Fatal("accepted unbounded KDF cost")
	}
	envelope.Iterations = 600000
	envelope.Sealed[0] ^= 1
	bad, _ = json.Marshal(envelope)
	if _, err := unsealMasterKey(bad, "correct horse battery staple", cfg); err == nil {
		t.Fatal("accepted tampered envelope")
	}
}

func TestPasswordOnlyRecovery(t *testing.T) {
	ctx := context.Background()
	testMasterPassword(t, "correct horse battery staple")
	home := filepath.Join(t.TempDir(), "first")
	t.Setenv("ASTAREX_HOME", home)
	if err := cmdInit(ctx, []string{"--user", "andy"}); err != nil {
		t.Fatal(err)
	}
	blob, err := os.ReadFile(filepath.Join(home, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(blob, []byte("AXK1")) {
		t.Fatal("key is not encrypted")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.PutEncrypted(ctx, "ax://~/private/note", strings.NewReader("secret"), 6); err != nil {
		t.Fatal(err)
	}
	if err := cmdMeta(ctx, []string{"sync"}); err != nil {
		t.Fatal(err)
	}
	pool := filepath.Join(home, "pools", "primary")
	remote, err := os.ReadFile(filepath.Join(pool, filepath.FromSlash(vaultKey(starmap.ComputeUserHash("andy")))))
	if err != nil || !bytes.Equal(blob, remote) {
		t.Fatalf("remote envelope: %v", err)
	}
	newHome := filepath.Join(t.TempDir(), "second")
	t.Setenv("ASTAREX_HOME", newHome)
	testMasterPassword(t, "incorrect password here")
	if err := cmdRecover(ctx, []string{"--user", "andy", "--local-pool", pool}); err == nil {
		t.Fatal("wrong password recovered account")
	}
	if _, err := os.Stat(filepath.Join(newHome, "master.key")); !os.IsNotExist(err) {
		t.Fatal("wrong password wrote local key")
	}
	testMasterPassword(t, "correct horse battery staple")
	if err := cmdRecover(ctx, []string{"--user", "andy", "--local-pool", pool}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(newHome, "master.key"))
	if err != nil || !bytes.Equal(got, blob) {
		t.Fatalf("recovered plaintext or different envelope: %v", err)
	}
	c, _, err = loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Open(ctx, "ax://~/private/note")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	content, err := io.ReadAll(r)
	if err != nil || string(content) != "secret" {
		t.Fatalf("recovered file: %q %v", content, err)
	}
}

func TestProtectLegacyKey(t *testing.T) {
	ctx := context.Background()
	t.Setenv("ASTAREX_HOME", filepath.Join(t.TempDir(), "home"))
	if err := initLegacyTest(ctx, nil); err != nil {
		t.Fatal(err)
	}
	before, err := readHomeMasterKey(axHomeDir(), uri.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	testMasterPassword(t, "correct horse battery staple")
	if err := cmdKey(ctx, []string{"protect"}); err != nil {
		t.Fatal(err)
	}
	after, err := readHomeMasterKey(axHomeDir(), uri.DefaultConfig())
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("migration changed key: %v", err)
	}
	if _, _, err := loadLocalClient(); err != nil {
		t.Fatal(err)
	}
}

func TestVaultDoesNotOverwriteKey(t *testing.T) {
	st, err := store.NewLocalFSAdapter(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := publishKeyEnvelope(ctx, st, "vault/key", []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := publishKeyEnvelope(ctx, st, "vault/key", []byte("first")); err != nil {
		t.Fatal(err)
	}
	if err := publishKeyEnvelope(ctx, st, "vault/key", []byte("other")); err == nil {
		t.Fatal("overwrote key")
	}
}

func TestPasswordRecoveryFromR2(t *testing.T) {
	setupR2(t)
	testMasterPassword(t, "correct horse battery staple")
	ctx := context.Background()
	if err := cmdInit(ctx, []string{"--r2-bucket", "ax-test", "--user", "andy", "--domain", "test.local"}); err != nil {
		t.Fatal(err)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.PutEncrypted(ctx, "ax://~/docs/password-test", strings.NewReader("remote secret"), 13); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASTAREX_HOME", filepath.Join(t.TempDir(), "recovered"))
	if err := cmdRecover(ctx, []string{"--r2-bucket", "ax-test", "--user", "andy", "--domain", "test.local"}); err != nil {
		t.Fatal(err)
	}
	c, _, err = loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Open(ctx, "ax://~/docs/password-test")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "remote secret" {
		t.Fatalf("content: %q, %v", b, err)
	}
}
