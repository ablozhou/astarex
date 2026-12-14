package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/store"
	"github.com/ablozhou/astarex/pkg/uri"
)

const keyVaultFormat = "AXK1"

type keyEnvelope struct {
	Format     string `json:"format"`
	KDF        string `json:"kdf"`
	Iterations int    `json:"iterations"`
	Salt       []byte `json:"salt"`
	Sealed     []byte `json:"sealed"`
}

func keyAAD(cfg uri.Config) []byte {
	return []byte(keyVaultFormat + "/" + strings.ToLower(cfg.DefaultDomain) + "/" + strings.ToLower(cfg.CurrentUser))
}

func sealMasterKey(key []byte, password string, cfg uri.Config) ([]byte, error) {
	if len(key) != 32 {
		return nil, errors.New("invalid master key")
	}
	e := keyEnvelope{Format: keyVaultFormat, KDF: "pbkdf2-sha256", Iterations: 600000, Salt: make([]byte, 16)}
	if _, err := rand.Read(e.Salt); err != nil {
		return nil, err
	}
	kek, err := derive(password, e.Salt)
	if err != nil {
		return nil, err
	}
	defer clear(kek)
	e.Sealed, err = data.EncryptAESGCM(kek, key, keyAAD(cfg))
	if err != nil {
		return nil, err
	}
	return json.Marshal(e)
}

func unsealMasterKey(blob []byte, password string, cfg uri.Config) ([]byte, error) {
	var e keyEnvelope
	if len(blob) > 4096 || json.Unmarshal(blob, &e) != nil || e.Format != keyVaultFormat || e.KDF != "pbkdf2-sha256" || e.Iterations != 600000 || len(e.Salt) != 16 || len(e.Sealed) != 60 {
		return nil, errors.New("invalid or unsupported encrypted master key")
	}
	kek, err := derive(password, e.Salt)
	if err != nil {
		return nil, err
	}
	defer clear(kek)
	key, err := data.DecryptAESGCM(kek, e.Sealed, keyAAD(cfg))
	if err != nil {
		return nil, errors.New("cannot unlock master key: wrong password, account or damaged key")
	}
	return key, nil
}

func masterPassword(file string, confirm bool) (string, error) {
	if file == "" {
		file = os.Getenv("ASTAREX_KEY_PASSWORD_FILE")
	}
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
		raw, err = readSecret("Master password: ")
		if err == nil && confirm {
			again, e := readSecret("Confirm master password: ")
			defer clear(again)
			if e != nil {
				clear(raw)
				return "", e
			}
			if !bytes.Equal(raw, again) {
				clear(raw)
				return "", errors.New("passwords do not match")
			}
		}
	}
	defer clear(raw)
	if err != nil {
		return "", err
	}
	password := strings.TrimRight(string(raw), "\r\n")
	if len(raw) > 4096 || len(strings.TrimSpace(password)) < 12 || strings.ContainsAny(password, "\r\n") {
		return "", errors.New("master password must be a single line of at least 12 bytes")
	}
	return password, nil
}

func readHomeMasterKey(home string, cfg uri.Config) ([]byte, error) {
	blob, err := os.ReadFile(filepath.Join(home, "master.key"))
	if err != nil {
		return nil, err
	}
	if bytes.HasPrefix(bytes.TrimSpace(blob), []byte("{")) {
		password, err := masterPassword("", false)
		if err != nil {
			return nil, err
		}
		return unsealMasterKey(blob, password, cfg)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(blob)))
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid master.key")
	}
	return key, nil // Legacy installations remain readable until key protect.
}

func vaultKey(userHash string) string { return "vault/keys/" + userHash + ".axk" }

// Never overwrite an existing key envelope from another device or password.
func publishKeyEnvelope(ctx context.Context, st store.ChunkStoreSPI, object string, blob []byte) error {
	rs, ok := st.(store.RootStore)
	if !ok {
		return errors.New("key vault requires conditional object creation")
	}
	_, err := rs.PutIfAbsent(ctx, object, bytes.NewReader(blob), int64(len(blob)))
	if errors.Is(err, store.ErrAlreadyExists) || errors.Is(err, store.ErrPreconditionFailed) {
		r, _, e := st.GetChunk(ctx, object)
		if e != nil {
			return e
		}
		defer r.Close()
		existing, e := io.ReadAll(io.LimitReader(r, 4097))
		if e != nil {
			return e
		}
		if !bytes.Equal(existing, blob) {
			return errors.New("remote key envelope differs; refusing to overwrite it")
		}
		return nil
	}
	return err
}

func cmdKey(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] != "protect" {
		return errors.New("usage: ax key protect [--key-password-file PATH]")
	}
	f := flag.NewFlagSet("key protect", flag.ContinueOnError)
	passwordFile := f.String("key-password-file", "", "Read master password from a protected file")
	if err := f.Parse(args[1:]); err != nil {
		return err
	}
	if f.NArg() != 0 {
		return errors.New("unexpected key protect arguments")
	}
	home := axHomeDir()
	blob, err := os.ReadFile(filepath.Join(home, "master.key"))
	if err != nil {
		return err
	}
	if bytes.HasPrefix(bytes.TrimSpace(blob), []byte("{")) {
		return errors.New("master key is already encrypted")
	}
	c, cfg, err := loadLocalClient()
	if err != nil {
		return err
	}
	if _, err := c.Stat(ctx, "ax://~/"); err != nil {
		return err
	}
	key, err := readHomeMasterKey(home, cfg)
	if err != nil {
		return err
	}
	defer clear(key)
	password, err := masterPassword(*passwordFile, true)
	if err != nil {
		return err
	}
	envelope, err := sealMasterKey(key, password, cfg)
	if err != nil {
		return err
	}
	// Stage the encrypted replacement first. Failed publication leaves the old file intact.
	tmp := filepath.Join(home, ".master-key-"+rand.Text())
	if err := createFile(tmp, envelope, 0600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := publishMetadataWithKey(ctx, home, key, envelope); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(home, "master.key")); err != nil {
		return err
	}
	fmt.Println("Master key encrypted locally and published to the remote key vault.")
	return nil
}
