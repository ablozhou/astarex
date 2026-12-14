package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestInitOnce(t *testing.T) {
	home := t.TempDir()
	t.Setenv("ASTAREX_HOME", home)
	ctx := context.Background()
	if err := initLegacyTest(ctx, nil); err != nil {
		t.Fatal(err)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Put(ctx, "ax:///note", bytes.NewBufferString("old"), 3); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(home, "master.key"))
	if initLegacyTest(ctx, nil) == nil {
		t.Fatal("init succeeded twice")
	}
	after, _ := os.ReadFile(filepath.Join(home, "master.key"))
	if !bytes.Equal(before, after) {
		t.Fatal("master key changed")
	}
	c, _, err = loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Open(ctx, "ax:///note")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "old" {
		t.Fatal(string(b), err)
	}
	for _, name := range []string{"config.json", "policy.yaml", "master.key"} {
		p := filepath.Join(home, name)
		old, err := os.ReadFile(p)
		if e := os.WriteFile(p, []byte("bad"), 0600); e != nil {
			t.Fatal(e)
		}
		if _, _, e := loadLocalClient(); e == nil {
			t.Errorf("accepted invalid %s", name)
		}
		if err == nil {
			os.WriteFile(p, old, 0600)
		} else {
			os.Remove(p)
		}
	}
}

func TestIncompleteAndConcurrentInit(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("ASTAREX_HOME", home)
	p := filepath.Join(home, "domain.key")
	if err := os.WriteFile(p, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	if initLegacyTest(ctx, nil) == nil {
		t.Fatal("partial home overwritten")
	}
	if b, _ := os.ReadFile(p); string(b) != "existing" {
		t.Fatal("changed existing key")
	}
	t.Setenv("ASTAREX_HOME", t.TempDir())
	done := make(chan error, 2)
	for range 2 {
		go func() { done <- initLegacyTest(ctx, nil) }()
	}
	if (<-done == nil) == (<-done == nil) {
		t.Fatal("expected one successful init")
	}
	if _, _, err := loadLocalClient(); err != nil {
		t.Fatal(err)
	}
}
func TestForceBackup(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	home := filepath.Join(dir, "current")
	t.Setenv("ASTAREX_HOME", home)
	if err := initLegacyTest(ctx, nil); err != nil {
		t.Fatal(err)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Put(ctx, "ax:///note", bytes.NewBufferString("private"), 7); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(filepath.Join(home, "master.key"))
	pw := filepath.Join(dir, "passphrase")
	if err = os.WriteFile(pw, []byte("private test passphrase"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = initLegacyTest(ctx, []string{"--force", "--backup-password-file", pw}); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(home + ".backup-*")
	if len(matches) != 1 {
		t.Fatal(matches)
	}
	newKey, _ := os.ReadFile(filepath.Join(home, "master.key"))
	if bytes.Equal(old, newKey) {
		t.Fatal("keys reused")
	}
	if err = os.Rename(home, filepath.Join(dir, "new")); err != nil {
		t.Fatal(err)
	}
	if err = readBackup(matches[0], home, "wrong password", false); err == nil {
		t.Fatal("accepted wrong password")
	}
	if _, e := os.Stat(home); !os.IsNotExist(e) {
		t.Fatal("created incomplete home")
	}
	obj := filepath.Join(matches[0], "00000000")
	blob, e := os.ReadFile(obj)
	if e != nil {
		t.Fatal(e)
	}
	if err = os.WriteFile(obj, blob[:len(blob)-1], 0600); err != nil {
		t.Fatal(err)
	}
	if err = readBackup(matches[0], home, "private test passphrase", false); err == nil {
		t.Fatal("restored damaged backup")
	}
	if _, err = os.Stat(home); !os.IsNotExist(err) {
		t.Fatal("published incomplete restore")
	}
	if err = os.WriteFile(obj, blob, 0600); err != nil {
		t.Fatal(err)
	}
	if err = cmdRestore([]string{"--backup-password-file", pw, matches[0]}); err != nil {
		t.Fatal(err)
	}
	c, _, err = loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.Open(ctx, "ax:///note")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil || string(b) != "private" {
		t.Fatal(err)
	}
	t.Setenv("ASTAREX_HOME", t.TempDir())
	if err = os.WriteFile(filepath.Join(axHomeDir(), "master.key"), old, 0600); err != nil {
		t.Fatal(err)
	}
	if initLegacyTest(ctx, []string{"--force"}) == nil {
		t.Fatal("reset incomplete directory")
	}
}

func TestEncryptedFileAndDirectory(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("ASTAREX_HOME", home)
	if err := initLegacyTest(ctx, nil); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(t.TempDir(), "input")
	if err := os.WriteFile(src, []byte("test payload"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := cmdPut(ctx, []string{"--encrypt", src, "ax:///one"}); err != nil {
		t.Fatal(err)
	}
	rules := "encrypt_files: [/tax]\nencrypt_directories: [/private]\n"
	if err := os.WriteFile(filepath.Join(home, "policy.yaml"), []byte(rules), 0600); err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]bool{"/one": true, "/tax": true, "/tax2": false, "/private/data": true, "/private2/data": false, "/.agents/note": false} {
		u := "ax://" + p
		if err := cmdPut(ctx, []string{src, u}); err != nil {
			t.Fatal(err)
		}
		c, _, err := loadLocalClient()
		if err != nil {
			t.Fatal(err)
		}
		info, err := c.Stat(ctx, u)
		if err != nil || info.Encrypted != want || want && (info.Encryption == nil || info.Encryption.KeyID == "" || info.Encryption.Algorithm != "AES-256-GCM" || info.Encryption.Version != 1) || !want && info.Encryption != nil {
			t.Fatal(p, info, err)
		}
		r, err := c.Open(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(b) != "test payload" {
			t.Fatal(p, err)
		}
	}
}
