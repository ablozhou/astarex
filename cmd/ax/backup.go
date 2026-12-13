package main

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/data"
)

// AXB1 encrypts the manifest and every file independently. Memory usage is
// bounded by the largest object in the offline local pool.
type backupManifest struct {
	Home  string
	Files []string
	Dirs  []string
}

func backupPassword(file string, confirm bool) (string, error) {
	var raw []byte
	var err error
	if file != "" {
		f, e := os.Open(file)
		if e != nil {
			return "", e
		}
		defer f.Close()
		raw, err = io.ReadAll(io.LimitReader(f, 4097))
	} else {
		raw, err = readSecret("Backup passphrase: ")
		if err == nil && confirm {
			again, e := readSecret("Confirm passphrase: ")
			if e != nil {
				return "", e
			}
			if !bytes.Equal(raw, again) {
				return "", errors.New("passphrases do not match")
			}
		}
	}
	if err != nil {
		return "", err
	}
	secret := strings.TrimRight(string(raw), "\r\n")
	if len(raw) > 4096 || len(strings.TrimSpace(secret)) < 12 || strings.ContainsAny(secret, "\r\n") {
		return "", errors.New("use a single-line backup passphrase of at least 12 bytes")
	}
	return secret, nil
}

func derive(password string, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, 600000, 32)
}

func sealFile(dir, name string, key, b []byte) error {
	sealed, err := data.EncryptAESGCM(key, b, []byte("AXB1/"+name))
	if err != nil {
		return err
	}
	return createFile(filepath.Join(dir, name), sealed, 0600)
}

func unsealFile(dir, name string, key []byte) ([]byte, error) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	return data.DecryptAESGCM(key, b, []byte("AXB1/"+name))
}

func archiveHome(home, secret string) error {
	dir, err := os.MkdirTemp(filepath.Dir(home), filepath.Base(home)+".backup-"+time.Now().UTC().Format("20060102T150405Z")+"-*")
	if err != nil {
		return err
	}
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := derive(secret, salt)
	if err != nil {
		return err
	}
	if err = createFile(filepath.Join(dir, "AXB1"), salt, 0600); err != nil {
		return err
	}
	manifest := backupManifest{Home: home}
	var dirs []string
	err = filepath.WalkDir(home, func(p string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		rel, err := filepath.Rel(home, p)
		if err != nil {
			return err
		}
		if d.IsDir() {
			dirs = append(dirs, rel)
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("cannot archive link or special file %s", rel)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if err = sealFile(dir, fmt.Sprintf("%08d", len(manifest.Files)), key, b); err != nil {
			return err
		}
		manifest.Files = append(manifest.Files, rel)
		return nil
	})
	if err != nil {
		return err
	}
	manifest.Dirs = dirs
	raw, err := json.Marshal(manifest)
	if err != nil {
		return err
	}
	if err = sealFile(dir, "manifest", key, raw); err != nil {
		return err
	}
	if err = readBackup(dir, home, secret, true); err != nil {
		return fmt.Errorf("backup verification failed: %w", err)
	}
	fmt.Fprintf(os.Stderr, "Verified encrypted backup: %s\n", dir)
	// Move only after every archived file has been decrypted and compared.
	// Delete only inventoried files, never recursively remove an arbitrary home.
	old := dir + ".offline"
	if err = os.Rename(home, old); err != nil {
		return err
	}
	if err = readBackup(dir, home, secret, true); err != nil {
		if restoreErr := os.Rename(old, home); restoreErr != nil {
			return fmt.Errorf("inspect %s: %w", old, restoreErr)
		}
		return err
	}
	// Refuse to clean up a changed inventory, including newly created files.
	count := 0
	if err = filepath.WalkDir(old, func(_ string, _ fs.DirEntry, e error) error { count++; return e }); err != nil || count != len(dirs)+len(manifest.Files) {
		if err = os.Rename(old, home); err != nil {
			return fmt.Errorf("inspect %s: %w", old, err)
		}
		return errors.New("offline home changed during backup")
	}
	for _, rel := range manifest.Files {
		if err = os.Remove(filepath.Join(old, rel)); err != nil {
			return fmt.Errorf("inspect offline originals: %w", err)
		}
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err = os.Remove(filepath.Join(old, dirs[i])); err != nil {
			return fmt.Errorf("inspect offline directory: %w", err)
		}
	}
	return nil
}

func readBackup(dir, home, secret string, verify bool) error {
	salt, err := os.ReadFile(filepath.Join(dir, "AXB1"))
	if err != nil {
		return err
	}
	if len(salt) != 16 {
		return errors.New("invalid backup header")
	}
	key, err := derive(secret, salt)
	if err != nil {
		return err
	}
	raw, err := unsealFile(dir, "manifest", key)
	if err != nil {
		return err
	}
	var manifest backupManifest
	if err = json.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	if manifest.Home != home || len(manifest.Files) == 0 {
		return fmt.Errorf("restore requires original home %s", manifest.Home)
	}
	base := home
	if verify {
		if _, err = os.Stat(dir + ".offline"); err == nil {
			base = dir + ".offline"
		}
	} else {
		if _, err = os.Lstat(home); !os.IsNotExist(err) {
			return errors.New("restore requires an absent ASTAREX_HOME")
		}
		base, err = os.MkdirTemp(filepath.Dir(home), ".ax-restore-*")
		if err != nil {
			return err
		}
		defer os.RemoveAll(base)
		for _, rel := range manifest.Dirs {
			if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
				return errors.New("invalid backup directory")
			}
			if err = os.MkdirAll(filepath.Join(base, rel), 0700); err != nil {
				return err
			}
		}
	}
	for i, rel := range manifest.Files {
		if !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
			return errors.New("invalid backup path")
		}
		b, err := unsealFile(dir, fmt.Sprintf("%08d", i), key)
		if err != nil {
			return err
		}
		target := filepath.Join(base, rel)
		if verify {
			original, err := os.ReadFile(target)
			if err != nil {
				return err
			}
			if !bytes.Equal(original, b) {
				return errors.New("offline home changed during backup")
			}
		} else {
			if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
				return err
			}
			if err = createFile(target, b, 0600); err != nil {
				return err
			}
		}
	}
	if verify {
		return nil
	}
	return os.Rename(base, home)
}

func cmdRestore(args []string) error {
	flags := flag.NewFlagSet("restore", flag.ContinueOnError)
	file := flags.String("backup-password-file", "", "Read passphrase from a protected file")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return errors.New("usage: ax restore [--backup-password-file path] <backup-dir>")
	}
	home, err := filepath.Abs(axHomeDir())
	if err != nil {
		return err
	}
	secret, err := backupPassword(*file, false)
	if err != nil {
		return err
	}
	return readBackup(flags.Arg(0), home, secret, false)
}

func readLine(prompt string) ([]byte, error) {
	fmt.Fprint(os.Stderr, prompt)
	defer fmt.Fprintln(os.Stderr)
	var b []byte
	var c [1]byte
	for len(b) <= 4096 {
		if _, err := io.ReadFull(os.Stdin, c[:]); err != nil {
			return nil, err
		}
		if c[0] == '\n' {
			return bytes.TrimSuffix(b, []byte{'\r'}), nil
		}
		b = append(b, c[0])
	}
	return nil, errors.New("passphrase too long")
}
