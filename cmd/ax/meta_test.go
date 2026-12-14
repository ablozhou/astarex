package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/starmap"
)

func TestInitPublishesEncryptedMetadataAndRecoverRestoresSpace(t *testing.T) {
	ctx := context.Background()
	home1 := filepath.Join(t.TempDir(), "device1")
	t.Setenv("ASTAREX_HOME", home1)

	if err := initLegacyTest(ctx, []string{"--user", "andy", "--domain", "local"}); err != nil {
		t.Fatalf("cmdInit: %v", err)
	}

	// Upload an encrypted file from device1
	c1, _, err := loadLocalClient()
	if err != nil {
		t.Fatalf("loadLocalClient: %v", err)
	}
	if err := c1.PutEncrypted(ctx, "ax://~/secret/note.txt", strings.NewReader("hello-from-device1"), 18); err != nil {
		t.Fatalf("PutEncrypted: %v", err)
	}

	// Verify account metadata exists in primary pool and is encrypted (not plaintext)
	poolDir := filepath.Join(home1, "pools", "primary")
	userHash := starmap.ComputeUserHash("andy")
	bootFile := filepath.Join(poolDir, "meta", userHash+".axm")
	rawBoot, err := os.ReadFile(bootFile)
	if err != nil {
		t.Fatalf("expected account metadata at %s: %v", bootFile, err)
	}
	if bytes.Contains(rawBoot, []byte("domain_key_hex")) || bytes.Contains(rawBoot, []byte("local-primary")) {
		t.Fatalf("account metadata must be encrypted, found plaintext metadata")
	}

	masterKeyFile := filepath.Join(home1, "master.key")
	keyHex, err := os.ReadFile(masterKeyFile)
	if err != nil {
		t.Fatal(err)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(keyHex)))
	if err != nil {
		t.Fatal(err)
	}
	meta, err := unsealAccountMetadata(rawBoot, key, "local", userHash)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(plain, []byte("master_key_hex")) || bytes.Contains(plain, bytes.TrimSpace(keyHex)) {
		t.Fatal("metadata contains the user's master key")
	}
	if err := cmdMeta(ctx, []string{"sync"}); err != nil {
		t.Fatal(err)
	}
	if err := cmdMeta(ctx, []string{"sync", "unexpected"}); err == nil {
		t.Fatal("accepted extra arguments")
	}

	// Wrong master key must fail recovery
	homeBad := filepath.Join(t.TempDir(), "device-bad")
	t.Setenv("ASTAREX_HOME", homeBad)
	err = cmdRecover(ctx, []string{
		"--user", "andy",
		"--local-pool", poolDir,
		"--master-key", strings.Repeat("0", 64),
	})
	if err == nil {
		t.Fatalf("expected cmdRecover with wrong master key to fail")
	}

	// Recover on device2 using only the pool directory + master.key
	home2 := filepath.Join(t.TempDir(), "device2")
	t.Setenv("ASTAREX_HOME", home2)
	err = cmdRecover(ctx, []string{
		"--user", "andy",
		"--local-pool", poolDir,
		"--master-key-file", masterKeyFile,
	})
	if err != nil {
		t.Fatalf("cmdRecover: %v", err)
	}

	c2, _, err := loadLocalClient()
	if err != nil {
		t.Fatalf("loadLocalClient device2: %v", err)
	}
	rc, err := c2.Open(ctx, "ax://~/secret/note.txt")
	if err != nil {
		t.Fatalf("Open on device2: %v", err)
	}
	defer rc.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(rc)
	if buf.String() != "hello-from-device1" {
		t.Fatalf("recovered content = %q, want hello-from-device1", buf.String())
	}
}

func TestLegacyAccountMetadataDecryption(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	hash := starmap.ComputeUserHash("andy")
	legacy := map[string]any{
		"version":        1,
		"config":         map[string]string{"CurrentUser": "andy", "DefaultDomain": "local"},
		"account_record": starmap.AccountRecord{UserHash: hash},
		"master_key_hex": hex.EncodeToString(key),
	}
	plain, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := data.EncryptAESGCM(key, plain, []byte("AXBOOT1/local/"+hash))
	if err != nil {
		t.Fatal(err)
	}
	blob, err := json.Marshal(struct {
		Format string `json:"format"`
		Sealed []byte `json:"sealed"`
	}{"AXBOOT1", sealed})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unsealAccountMetadata(blob, key, "local", hash); err != nil {
		t.Fatal(err)
	}
	if _, err := unsealAccountMetadata(blob, key, "other", hash); err == nil {
		t.Fatal("accepted wrong domain")
	}
}

func TestPullAndPushDirectory(t *testing.T) {
	ctx := context.Background()
	home := filepath.Join(t.TempDir(), "home")
	t.Setenv("ASTAREX_HOME", home)

	if err := initLegacyTest(ctx, []string{"--user", "andy", "--domain", "local"}); err != nil {
		t.Fatalf("cmdInit: %v", err)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.PutEncrypted(ctx, "ax://~/work/a.txt", strings.NewReader("v1-a"), 4); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(ctx, "ax://~/work/sub/b.txt", strings.NewReader("v1-b"), 4); err != nil {
		t.Fatal(err)
	}

	// Pull remote directory to local workspace
	localEditDir := filepath.Join(t.TempDir(), "workspace")
	if err := cmdPull(ctx, []string{"ax://~/work/", localEditDir}); err != nil {
		t.Fatalf("cmdPull: %v", err)
	}

	gotA, err := os.ReadFile(filepath.Join(localEditDir, "a.txt"))
	if err != nil || string(gotA) != "v1-a" {
		t.Fatalf("pulled a.txt = %q, err=%v", string(gotA), err)
	}
	gotB, err := os.ReadFile(filepath.Join(localEditDir, "sub", "b.txt"))
	if err != nil || string(gotB) != "v1-b" {
		t.Fatalf("pulled sub/b.txt = %q, err=%v", string(gotB), err)
	}

	// Edit locally and push atomically back up with --encrypt
	if err := os.WriteFile(filepath.Join(localEditDir, "a.txt"), []byte("v2-edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localEditDir, "sub", "c.txt"), []byte("new-c"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cmdPush(ctx, []string{"--encrypt", localEditDir, "ax://~/work/"}); err != nil {
		t.Fatalf("cmdPush: %v", err)
	}

	infoA, err := c.Stat(ctx, "ax://~/work/a.txt")
	if err != nil || !infoA.Encrypted {
		t.Fatalf("expected a.txt encrypted=true, got %+v err=%v", infoA, err)
	}
	rc, err := c.Open(ctx, "ax://~/work/sub/c.txt")
	if err != nil {
		t.Fatalf("Open sub/c.txt: %v", err)
	}
	defer rc.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(rc)
	if buf.String() != "new-c" {
		t.Fatalf("pushed sub/c.txt = %q, want new-c", buf.String())
	}
}
