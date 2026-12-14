package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/store"
	"github.com/ablozhou/astarex/pkg/uri"
)

const accountMetadataFormat = "AXMETA1"

type accountMetadataEnvelope struct {
	Format string `json:"format"`
	Sealed string `json:"sealed"`
}

// AccountMetadata locates the live encrypted file index. File metadata itself
// is committed by the index manager on every write, not copied by meta sync.
type AccountMetadata struct {
	Version       int                   `json:"version"`
	Config        homeConfig            `json:"config"`
	DomainKeyHex  string                `json:"domain_key_hex"`
	StarMaps      []starmap.StarMap     `json:"starmaps"`
	AccountRecord starmap.AccountRecord `json:"account_record"`
	PolicyYAML    string                `json:"policy_yaml,omitempty"`
}

func metadataObjectKey(userHash string) string {
	return "meta/" + userHash + ".axm"
}

func accountMetadataAAD(domain, userHash string) []byte {
	return []byte(accountMetadataFormat + "/" + strings.ToLower(domain) + "/" + userHash)
}

func sealAccountMetadata(b AccountMetadata, encKey []byte) ([]byte, error) {
	plain, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	aad := accountMetadataAAD(b.Config.DefaultDomain, b.AccountRecord.UserHash)
	sealed, err := data.EncryptAESGCM(encKey, plain, aad)
	if err != nil {
		return nil, err
	}
	env := accountMetadataEnvelope{
		Format: accountMetadataFormat,
		Sealed: base64.StdEncoding.EncodeToString(sealed),
	}
	return json.Marshal(env)
}

func unsealAccountMetadata(blob []byte, encKey []byte, domain, userHash string) (*AccountMetadata, error) {
	var env accountMetadataEnvelope
	if err := json.Unmarshal(blob, &env); err != nil {
		return nil, fmt.Errorf("invalid account metadata format: %w", err)
	}
	if env.Format != accountMetadataFormat && env.Format != "AXBOOT1" {
		return nil, fmt.Errorf("unsupported account metadata format %q", env.Format)
	}
	sealed, err := base64.StdEncoding.DecodeString(env.Sealed)
	if err != nil {
		return nil, fmt.Errorf("invalid account metadata payload: %w", err)
	}
	aad := []byte(env.Format + "/" + strings.ToLower(domain) + "/" + userHash)
	plain, err := data.DecryptAESGCM(encKey, sealed, aad)
	if err != nil {
		return nil, fmt.Errorf("decrypt account metadata failed (check master key, user, and domain): %w", err)
	}
	var bundle AccountMetadata
	if err := json.Unmarshal(plain, &bundle); err != nil {
		return nil, fmt.Errorf("corrupt account metadata: %w", err)
	}
	if bundle.Version != 1 || bundle.Config.DefaultDomain != strings.ToLower(domain) ||
		starmap.ComputeUserHash(strings.ToLower(bundle.Config.CurrentUser)) != userHash || bundle.AccountRecord.UserHash != userHash {
		return nil, errors.New("account metadata version or identity mismatch")
	}
	return &bundle, nil
}

func publishMetadataFromHome(ctx context.Context, home string) (string, error) {
	b, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil {
		return "", err
	}
	var cfg homeConfig
	if err := json.Unmarshal(b, &cfg); err != nil {
		return "", err
	}
	key, err := readHomeMasterKey(home, cfg.Config)
	if err != nil {
		return "", err
	}
	defer clear(key)
	blob, err := os.ReadFile(filepath.Join(home, "master.key"))
	if err != nil {
		return "", err
	}
	return publishMetadataWithKey(ctx, home, key, blob)
}

func publishMetadataWithKey(ctx context.Context, home string, encKey, keyBlob []byte) (string, error) {
	b, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil {
		return "", err
	}
	var conf homeConfig
	if err := json.Unmarshal(b, &conf); err != nil {
		return "", err
	}
	domKeyBytes, err := os.ReadFile(filepath.Join(home, "domain.key"))
	if err != nil {
		return "", err
	}
	domKeyHex := strings.TrimSpace(string(domKeyBytes))

	if len(encKey) != 32 {
		return "", errors.New("invalid master.key")
	}

	disc := starmap.NewDiscovery(home)
	sm, err := disc.Resolve(ctx, conf.DefaultDomain, 0)
	if err != nil {
		return "", err
	}
	userHash := starmap.ComputeUserHash(strings.ToLower(conf.CurrentUser))
	rec, err := disc.LoadAccountRecord(ctx, conf.DefaultDomain, 0, userHash, sm.PublicKey)
	if err != nil {
		return "", err
	}

	var starMaps []starmap.StarMap
	starmapsDir := filepath.Join(home, "starmaps")
	if entries, err := os.ReadDir(starmapsDir); err == nil {
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".json") {
				continue
			}
			if raw, err := os.ReadFile(filepath.Join(starmapsDir, ent.Name())); err == nil {
				var m starmap.StarMap
				if err := json.Unmarshal(raw, &m); err == nil {
					starMaps = append(starMaps, m)
				}
			}
		}
	}
	if len(starMaps) == 0 {
		starMaps = []starmap.StarMap{*sm}
	}

	var policyYAML string
	if polBytes, err := os.ReadFile(filepath.Join(home, "policy.yaml")); err == nil {
		policyYAML = string(polBytes)
	}

	bundle := AccountMetadata{
		Version:       1,
		Config:        conf,
		DomainKeyHex:  domKeyHex,
		StarMaps:      starMaps,
		AccountRecord: *rec,
		PolicyYAML:    policyYAML,
	}
	blob, err := sealAccountMetadata(bundle, encKey)
	if err != nil {
		return "", err
	}

	st, err := primaryStoreForMetadata(conf, sm)
	if err != nil {
		return "", err
	}
	key := metadataObjectKey(userHash)
	if bytes.HasPrefix(bytes.TrimSpace(keyBlob), []byte("{")) {
		if err := publishKeyEnvelope(ctx, st, vaultKey(userHash), keyBlob); err != nil {
			return "", err
		}
	}
	if _, err := st.PutChunk(ctx, key, bytes.NewReader(blob), int64(len(blob))); err != nil {
		return "", err
	}
	return key, nil
}

func primaryStoreForMetadata(conf homeConfig, sm *starmap.StarMap) (store.ChunkStoreSPI, error) {
	if conf.R2 != nil {
		cred, err := conf.R2.credentials()
		if err != nil {
			return nil, err
		}
		return store.NewS3Adapter(store.S3Config{
			Endpoint:     cred.Endpoint,
			Region:       "auto",
			AccessKey:    cred.AccessKey,
			SecretKey:    cred.SecretKey,
			SessionToken: cred.SessionToken,
		})
	}
	if sm != nil && len(sm.Pools) > 0 && sm.Pools[0].Adapter == "localfs" {
		return store.NewLocalFSAdapter(sm.Pools[0].Endpoint)
	}
	return nil, errors.New("metadata: no supported primary pool found")
}

func cmdMeta(ctx context.Context, args []string) error {
	if len(args) != 1 || args[0] != "sync" {
		return errors.New("usage: ax meta sync")
	}
	home, err := filepath.Abs(axHomeDir())
	if err != nil {
		return err
	}
	key, err := publishMetadataFromHome(ctx, home)
	if err != nil {
		return err
	}
	fmt.Printf("Synced encrypted account metadata -> %s\n", key)
	return nil
}

func cmdRecover(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("recover", flag.ContinueOnError)
	user := fs.String("user", "default", "Astarex logical username")
	domain := fs.String("domain", "local", "Astarex domain")
	localPool := fs.String("local-pool", "", "Local pool directory (when recovering from localfs instead of R2)")
	masterKeyFlag := fs.String("master-key", "", "64-hex-char master key (or ASTAREX_MASTER_KEY)")
	masterKeyFile := fs.String("master-key-file", "", "Path to master.key file")
	keyPasswordFile := fs.String("key-password-file", "", "Read master password for remote key vault")
	var target r2Target
	target.flags(fs, "r2-")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected recover arguments")
	}

	cfg := uri.Config{DefaultDomain: strings.ToLower(*domain), CurrentUser: *user}
	if err := validateIdentity(cfg); err != nil {
		return err
	}
	*domain = cfg.DefaultDomain

	var st store.ChunkStoreSPI
	var r2Conf *r2Target
	switch {
	case target.Bucket != "":
		if target.AccountID == "" {
			target.AccountID = os.Getenv("ASTAREX_R2_ACCOUNT_ID")
		}
		target.AccountID = strings.ToLower(target.AccountID)
		cred, err := target.credentials()
		if err != nil {
			return err
		}
		st, err = store.NewS3Adapter(store.S3Config{
			Endpoint:     cred.Endpoint,
			Region:       "auto",
			AccessKey:    cred.AccessKey,
			SecretKey:    cred.SecretKey,
			SessionToken: cred.SessionToken,
		})
		if err != nil {
			return err
		}
		r2Conf = &target
	case *localPool != "":
		var err error
		st, err = store.NewLocalFSAdapter(*localPool)
		if err != nil {
			return err
		}
	default:
		return errors.New("recover requires --r2-bucket NAME or --local-pool DIR")
	}

	var encKey, keyBlob []byte
	var err error
	userHash := starmap.ComputeUserHash(strings.ToLower(*user))
	if *masterKeyFlag == "" && *masterKeyFile != "" {
		keyBlob, err = os.ReadFile(*masterKeyFile)
		if err != nil {
			return err
		}
	}
	if bytes.HasPrefix(bytes.TrimSpace(keyBlob), []byte("{")) {
		password, e := masterPassword(*keyPasswordFile, false)
		if e != nil {
			return e
		}
		encKey, err = unsealMasterKey(keyBlob, password, cfg)
	} else if *masterKeyFlag != "" || *masterKeyFile != "" || os.Getenv("ASTAREX_MASTER_KEY") != "" {
		encKey, err = resolveMasterKey(*masterKeyFlag, *masterKeyFile)
		if err == nil {
			keyBlob = []byte(hex.EncodeToString(encKey))
		}
	} else {
		r, _, e := st.GetChunk(ctx, vaultKey(userHash))
		if e != nil {
			return fmt.Errorf("read remote key vault: %w", e)
		}
		keyBlob, err = io.ReadAll(io.LimitReader(r, 4097))
		r.Close()
		if err == nil {
			password, e := masterPassword(*keyPasswordFile, false)
			if e != nil {
				return e
			}
			encKey, err = unsealMasterKey(keyBlob, password, cfg)
		}
	}
	if err != nil {
		return err
	}
	defer clear(encKey)

	home, err := filepath.Abs(axHomeDir())
	if err != nil {
		return err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		return fmt.Errorf("existing state in %s: recover requires an empty ASTAREX_HOME", home)
	}

	key := metadataObjectKey(userHash)
	rc, _, err := st.GetChunk(ctx, key)
	// Read older installations without requiring the original device to migrate.
	if errors.Is(err, store.ErrNotFound) {
		rc, _, err = st.GetChunk(ctx, "bootstrap/"+userHash+".axb")
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("account metadata %s not found on pool (run `ax meta sync` on an existing device first)", key)
		}
		return err
	}
	blob, err := io.ReadAll(io.LimitReader(rc, 4<<20))
	rc.Close()
	if err != nil {
		return err
	}

	bundle, err := unsealAccountMetadata(blob, encKey, *domain, userHash)
	if err != nil {
		return err
	}
	if len(bundle.StarMaps) == 0 {
		return errors.New("account metadata contains no starmaps")
	}
	for i := range bundle.StarMaps {
		if err := bundle.StarMaps[i].Verify(); err != nil {
			return fmt.Errorf("starmap v%d signature invalid: %w", bundle.StarMaps[i].Version, err)
		}
	}

	// Verify domain key matches public key
	domPrivBytes, err := hex.DecodeString(strings.TrimSpace(bundle.DomainKeyHex))
	if err != nil || len(domPrivBytes) != ed25519.PrivateKeySize {
		return errors.New("invalid domain key in account metadata")
	}

	// Update R2 target from caller's current flags (supports re-configured endpoints/buckets if needed)
	if r2Conf != nil {
		bundle.Config.R2 = r2Conf
	}

	marker := filepath.Join(home, ".initializing")
	if err := createFile(marker, []byte("Recovery in progress.\n"), 0o600); err != nil {
		return err
	}

	if err := createFile(filepath.Join(home, "domain.key"), []byte(bundle.DomainKeyHex), 0o600); err != nil {
		return err
	}
	if err := createFile(filepath.Join(home, "master.key"), keyBlob, 0o600); err != nil {
		return err
	}
	cfgBytes, _ := json.MarshalIndent(bundle.Config, "", "  ")
	if err := createFile(filepath.Join(home, "config.json"), cfgBytes, 0o644); err != nil {
		return err
	}
	if bundle.PolicyYAML != "" {
		if err := createFile(filepath.Join(home, "policy.yaml"), []byte(bundle.PolicyYAML), 0o644); err != nil {
			return err
		}
	}

	disc := starmap.NewDiscovery(home)
	for i := range bundle.StarMaps {
		if err := disc.SaveLocal(&bundle.StarMaps[i]); err != nil {
			return err
		}
	}
	latestSM, err := disc.Resolve(ctx, *domain, 0)
	if err != nil {
		return err
	}
	if !bytes.Equal(ed25519.NewKeyFromSeed(domPrivBytes[:ed25519.SeedSize]), domPrivBytes) {
		return errors.New("invalid domain signing key")
	}
	if auth.IssuerID(ed25519.PrivateKey(domPrivBytes).Public().(ed25519.PublicKey)) != latestSM.PublicKey {
		return errors.New("domain signing key does not match topology")
	}
	if err := bundle.AccountRecord.Verify(latestSM.PublicKey); err != nil {
		return fmt.Errorf("account record signature invalid: %w", err)
	}
	if err := disc.SaveAccountRecord(*domain, &bundle.AccountRecord); err != nil {
		return err
	}

	// Verify the recovered home can list the remote root
	client, _, err := loadHomeWithKey(home, encKey)
	if err != nil {
		return err
	}
	if _, err := client.List(ctx, "ax://~/"); err != nil {
		return fmt.Errorf("recovered home could not read remote root: %w", err)
	}
	if err := os.Remove(marker); err != nil {
		return err
	}

	fmt.Printf("Recovered Astarex at %s\n", home)
	fmt.Printf("Account: ax://%s@%s/ (user_hash=%s, home_pool=%s)\n",
		bundle.Config.CurrentUser, bundle.Config.DefaultDomain, userHash[:12], bundle.AccountRecord.HomePoolID)
	return nil
}

func resolveMasterKey(flagVal, filePath string) ([]byte, error) {
	rawHex := strings.TrimSpace(flagVal)
	if rawHex == "" && filePath != "" {
		b, err := os.ReadFile(filePath)
		if err != nil {
			return nil, err
		}
		rawHex = strings.TrimSpace(string(b))
	}
	if rawHex == "" {
		rawHex = strings.TrimSpace(os.Getenv("ASTAREX_MASTER_KEY"))
	}
	if rawHex == "" {
		sec, err := readSecret("Master key (64 hex chars): ")
		if err != nil {
			return nil, err
		}
		rawHex = strings.TrimSpace(string(sec))
	}
	k, err := hex.DecodeString(rawHex)
	if err != nil || len(k) != 32 {
		return nil, errors.New("master key must be 64 hexadecimal characters (32 bytes)")
	}
	return k, nil
}
