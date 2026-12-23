package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/mcp"
	"github.com/ablozhou/astarex/pkg/policy"
	"github.com/ablozhou/astarex/pkg/rag"
	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/uri"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	ctx := context.Background()
	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "kb":
		err = cmdKB(ctx, args)
	case "key":
		err = cmdKey(ctx, args)
	case "r2":
		err = cmdR2(ctx, args)
	case "meta":
		err = cmdMeta(ctx, args)
	case "recover":
		err = cmdRecover(ctx, args)
	case "restore":
		err = cmdRestore(args)
	case "init":
		err = cmdInit(ctx, args)
	case "mkdir", "rmdir":
		force := false
		if cmd == "rmdir" && len(args) == 2 {
			if args[0] == "-f" || args[0] == "--force" {
				force = true
				args = args[1:]
			} else if args[1] == "-f" || args[1] == "--force" {
				force = true
				args = args[:1]
			}
		}
		if len(args) != 1 {
			err = fmt.Errorf("usage: ax %s <directory>", cmd)
			break
		}
		c, _, e := loadLocalClient()
		if e != nil {
			err = e
			break
		}
		if cmd == "mkdir" {
			err = c.Mkdir(ctx, args[0])
		} else if force {
			var id string
			id, err = c.RmdirAll(ctx, args[0])
			if id != "" {
				fmt.Println(id)
			}
		} else {
			err = c.Rmdir(ctx, args[0])
		}
	case "ls":
		err = cmdLS(ctx, args)
	case "stat":
		err = cmdStat(ctx, args)
	case "get":
		err = cmdGet(ctx, args)
	case "put":
		err = cmdPut(ctx, args)
	case "pull":
		err = cmdPull(ctx, args)
	case "sync":
		err = cmdSync(ctx, args)
	case "push":
		err = cmdPush(ctx, args)
	case "rm":
		err = cmdRM(ctx, args)
	case "locate":
		err = cmdLocate(ctx, args)
	case "snapshot":
		err = cmdSnapshot(ctx, args)
	case "resume-vault":
		if len(args) != 2 {
			err = fmt.Errorf("usage: ax resume-vault <uri> <commit-id>")
			break
		}
		c, _, loadErr := loadLocalClient()
		if loadErr != nil {
			err = loadErr
			break
		}
		err = c.ResumeVault(ctx, args[0], args[1])
	case "rollback":
		err = cmdRollback(ctx, args)
	case "starmap":
		err = cmdStarMap(ctx, args)
	case "token":
		err = cmdToken(args)
	case "mcp":
		err = cmdMCP(ctx, args)
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n", cmd)
		printUsage()
		os.Exit(1)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Print(`Astarex (ax) — AI-Native Decentralized Storage Fabric

Usage:
  ax init [--force] [--user <name>] [--domain <domain>]   Initialize local Astarex node & default account
  ax init --key-password-file PATH             Read master password from a protected file instead of prompting
  ax init --r2-bucket NAME [--r2-account-id ID]  New R2 primary + local vault backup
  ax r2 check --bucket NAME [--account-id ID]    Write, verify and delete a temporary R2 probe
  ax meta sync                             Sync encrypted account metadata to primary pool
  ax key protect [--key-password-file PATH]   Encrypt a legacy master key and publish it to vault
  ax recover --user NAME --r2-bucket NAME       Unlock remote key vault with master password and recover space
  ax pull <ax://dir> <local-dir>                Download remote directory to local folder for editing
  ax push [--encrypt] <local-dir> <ax://dir>    Atomically push local folder back to Astarex
  ax push --watch [--interval 10m] <local-dir> <ax://dir>  Periodically upload local changes
  ax sync run --config sync.yaml [--watch] [--job NAME]   Run directory and SQLite jobs once or periodically
  ax sync restore [--version ID] <ax://prefix> <new-file>  Restore a SQLite snapshot without overwriting
  ax kb create|add|list|index|rebuild|search|fetch|delete   Manage UTF-8 sources (see ax kb help)
  ax restore <backup-dir>                       Restore an encrypted backup to the original missing home
  ax mkdir <ax://...>                           Keep a directory even when empty
  ax rmdir [-f] <ax://...>                      Empty only, -f removes subtree and prints snapshot ID
  ax ls <ax://...>                              List directory entries
  ax stat <ax://...>                            Show file/directory metadata
  ax get <ax://...> [dest]                      Download file to local path or stdout
  ax put [--encrypt] <src> <ax://...>                       Upload local file (or - for stdin)
  ax rm <ax://...>                              Delete file
  ax locate <ax://...>                          Show physical cloud/region LocationHint
  ax snapshot <ax://...>                        Create immutable snapshot commit ID
  ax resume-vault <uri> <commit-id>             Retry recovery publication for a committed version
  ax rollback <ax://prefix> <snapshot-id>       Rollback subtree to snapshot
  ax starmap show [domain]                      Inspect verified StarMap topology
  ax token issue --with <uri> [--can ax/read]   Issue scoped UCAN capability token
  ax mcp serve [--stdio | --http 127.0.0.1:8090] [--rag-url URL]   Start built-in MCP tool server
`)
}

func axHomeDir() string {
	if v := os.Getenv("ASTAREX_HOME"); v != "" {
		return v
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, ".astarex")
}

func loadLocalClient() (*fabric.FabricClient, uri.Config, error) {
	home := axHomeDir()
	if _, err := os.Lstat(filepath.Join(home, ".initializing")); !os.IsNotExist(err) {
		return nil, uri.Config{}, fmt.Errorf("incomplete initialization in %s", home)
	}
	return loadHome(home)
}

func loadHome(home string) (*fabric.FabricClient, uri.Config, error) {
	return loadHomeWithKey(home, nil)
}

func loadHomeWithKey(home string, unlocked []byte) (*fabric.FabricClient, uri.Config, error) {
	var conf homeConfig
	var cfg uri.Config
	b, err := os.ReadFile(filepath.Join(home, "config.json"))
	if err != nil {
		return nil, cfg, err
	}
	if err = json.Unmarshal(b, &conf); err != nil {
		return nil, cfg, fmt.Errorf("config.json: %w", err)
	}
	cfg = conf.Config
	if err = validateIdentity(cfg); err != nil {
		return nil, cfg, err
	}
	var pol *policy.Engine
	path := filepath.Join(home, "policy.yaml")
	if _, err = os.Lstat(path); !os.IsNotExist(err) {
		if err != nil {
			return nil, cfg, err
		}
		pol, err = policy.LoadFile(path)
		if err != nil {
			return nil, cfg, err
		}
	}
	encKey := unlocked
	if encKey == nil {
		encKey, err = readHomeMasterKey(home, cfg)
		if err != nil {
			return nil, cfg, err
		}
		defer clear(encKey)
	}

	var credentials map[string]fabric.PoolCredential
	if conf.R2 != nil {
		cred, e := conf.R2.credentials()
		if e != nil {
			return nil, cfg, e
		}
		credentials = map[string]fabric.PoolCredential{cfg.DefaultDomain + "/" + r2PoolID: cred}
		if pol == nil {
			pol = policy.MetadataEngine()
		}
		// Single-copy data belongs on R2. Vault replicas still use both pools.
		for i, r := range pol.Rules {
			if r.Replicas == 1 && r.PreferredTier == "" {
				pol.Rules[i].PreferredTier = "zero-egress"
			}
		}
	}
	disc := starmap.NewDiscovery(home)
	client := fabric.NewClient(fabric.Options{
		URIConfig:       cfg,
		PoolCredentials: credentials,
		Discovery:       disc,
		Policy:          pol,
		EncryptionKey:   encKey,
	})
	return client, cfg, nil
}

func validateIdentity(cfg uri.Config) error {
	if strings.TrimSpace(cfg.CurrentUser) == "" || strings.ContainsAny(cfg.CurrentUser, "@/\\:*~ \t\n") || cfg.DefaultDomain == "" {
		return fmt.Errorf("invalid user or domain")
	}
	if !starmap.ValidDomain(cfg.DefaultDomain) {
		return fmt.Errorf("invalid domain")
	}
	a, err := uri.Parse("ax://"+cfg.CurrentUser+"@"+cfg.DefaultDomain+"/", cfg)
	if err != nil || a.Domain != cfg.DefaultDomain || a.User != cfg.CurrentUser || a.Port != 0 {
		return fmt.Errorf("invalid default domain")
	}
	return nil
}

func createFile(name string, b []byte, mode os.FileMode) error {
	f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// Reset only a verified local installation with a passphrase-protected archive.
func backupHome(ctx context.Context, home, passwordFile string) error {
	info, err := os.Lstat(home)
	if err != nil || !info.IsDir() || home == filepath.Dir(home) {
		return fmt.Errorf("unsafe home for reset")
	}
	c, cfg, err := loadLocalClient()
	if err != nil {
		return fmt.Errorf("refusing to reset invalid home: %w", err)
	}
	d := starmap.NewDiscovery(home)
	sm, err := d.Resolve(ctx, cfg.DefaultDomain, 0)
	if err != nil {
		return err
	}
	for _, pool := range sm.Pools {
		if pool.Adapter != "localfs" || !strings.HasPrefix(filepath.Clean(pool.Endpoint), filepath.Join(home, "pools")+string(os.PathSeparator)) {
			return fmt.Errorf("automatic backup requires local pools inside ASTAREX_HOME")
		}
	}
	signing, err := os.ReadFile(filepath.Join(home, "domain.key"))
	if err != nil {
		return err
	}
	priv, err := hex.DecodeString(strings.TrimSpace(string(signing)))
	if err != nil || len(priv) != ed25519.PrivateKeySize || !bytes.Equal(ed25519.NewKeyFromSeed(priv[:32]), priv) || auth.IssuerID(ed25519.PrivateKey(priv).Public().(ed25519.PublicKey)) != sm.PublicKey {
		return errors.New("invalid domain key")
	}
	if _, err = c.Snapshot(ctx, "ax://~/"); err != nil {
		return fmt.Errorf("cannot verify current account: %w", err)
	}
	if passwordFile != "" {
		path, err := filepath.Abs(passwordFile)
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
			return errors.New("keep backup passphrase outside ASTAREX_HOME")
		}
	}
	secret, err := backupPassword(passwordFile, true)
	if err != nil {
		return err
	}
	return archiveHome(home, secret)
}

func cmdInit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	passwordFile := fs.String("backup-password-file", "", "Read backup passphrase from a protected file")
	keyPasswordFile := fs.String("key-password-file", "", "Read master password from a protected file")
	legacyKey := fs.Bool("legacy-plaintext-key", false, "Create a legacy plaintext master key (compatibility only)")
	force := fs.Bool("force", false, "Back up a valid, offline home before initializing a new one")
	user := fs.String("user", "default", "Default local username")
	domain := fs.String("domain", "local", "Default domain")
	var target r2Target
	target.flags(fs, "r2-")
	_ = fs.Parse(args)
	r2 := false
	fs.Visit(func(f *flag.Flag) {
		if strings.HasPrefix(f.Name, "r2-") {
			r2 = true
		}
	})
	if r2 && (*force || target.Bucket == "") {
		return errors.New("R2 init requires --r2-bucket and a new home without --force")
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("unexpected init arguments")
	}
	if *legacyKey && *keyPasswordFile != "" {
		return errors.New("--legacy-plaintext-key cannot be combined with --key-password-file")
	}
	cfg := uri.Config{DefaultDomain: strings.ToLower(*domain), CurrentUser: *user}
	if err := validateIdentity(cfg); err != nil {
		return err
	}
	*domain = cfg.DefaultDomain
	home, err := filepath.Abs(axHomeDir())
	if err != nil {
		return err
	}
	if _, err := os.Lstat(home + ".reset-lock"); !os.IsNotExist(err) {
		return errors.New("offline reset in progress")
	}
	if err = os.MkdirAll(home, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(home)
	if err != nil {
		return err
	}
	if len(entries) > 0 {
		if !*force {
			return fmt.Errorf("existing state in %s: use --force only for an offline reset with backup", home)
		}
		lock := home + ".reset-lock"
		if err = createFile(lock, nil, 0600); err != nil {
			return err
		}
		defer os.Remove(lock)
		if err = backupHome(ctx, home, *passwordFile); err != nil {
			return err
		}
		if err = os.Mkdir(home, 0700); err != nil {
			return err
		}
	}
	var keyPassword string
	if !*legacyKey {
		keyPassword, err = masterPassword(*keyPasswordFile, true)
		if err != nil {
			return err
		}
	}
	conf := homeConfig{Config: cfg}
	var endpoint string
	if r2 {
		endpoint, err = target.check(ctx, cfg.CurrentUser)
		if err != nil {
			return err
		}
		conf.R2 = &target
	}
	marker := filepath.Join(home, ".initializing")
	if err = createFile(marker, []byte("Initialization incomplete. Preserve this directory and use a new empty home.\n"), 0600); err != nil {
		return err
	}
	// A competing initializer may have finished between ReadDir and exclusive creation.
	entries, err = os.ReadDir(home)
	if err != nil || len(entries) != 1 {
		os.Remove(marker)
		return fmt.Errorf("home changed during initialization")
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := createFile(filepath.Join(home, "domain.key"), []byte(hex.EncodeToString(priv)), 0o600); err != nil {
		return err
	}

	encKey := make([]byte, 32)
	if _, err := rand.Read(encKey); err != nil {
		return err
	}
	defer clear(encKey)
	keyBlob := []byte(hex.EncodeToString(encKey))
	if !*legacyKey {
		keyBlob, err = sealMasterKey(encKey, keyPassword, cfg)
		if err != nil {
			return err
		}
	}
	if err := createFile(filepath.Join(home, "master.key"), keyBlob, 0o600); err != nil {
		return err
	}

	cfgBytes, _ := json.MarshalIndent(conf, "", "  ")
	if err := createFile(filepath.Join(home, "config.json"), cfgBytes, 0o644); err != nil {
		return err
	}

	poolPrimary := filepath.Join(home, "pools", "primary")
	poolBackup := filepath.Join(home, "pools", "backup")

	sm := &starmap.StarMap{
		Domain:    *domain,
		Version:   1,
		UpdatedAt: time.Now().UTC().Format(time.RFC3339),
		Pools: []starmap.Pool{
			{
				ID:       "local-primary",
				Provider: "local-disk",
				Region:   "local",
				Endpoint: poolPrimary,
				Adapter:  "localfs",
				Weight:   100,
				Tier:     "zero-egress",
				Roles:    []string{"index", "hot", "public"},
			},
			{
				ID:       "local-backup",
				Provider: "local-backup",
				Region:   "local-archive",
				Endpoint: poolBackup,
				Adapter:  "localfs",
				Weight:   100,
				Tier:     "private",
				Roles:    []string{"hot", "cold"},
			},
		},
	}
	if r2 {
		primary := &sm.Pools[0]
		primary.ID = r2PoolID
		primary.Provider = "cloudflare-r2"
		primary.Adapter = "s3"
		primary.Region = "auto"
		primary.Endpoint = endpoint
	}
	if err := sm.Sign(priv); err != nil {
		return err
	}

	disc := starmap.NewDiscovery(home)
	if err := disc.SaveLocal(sm); err != nil {
		return err
	}

	client, _, err := loadHomeWithKey(home, encKey)
	if err != nil {
		return err
	}
	rec, err := client.InitAccount(ctx, *domain, *user, priv, sm.Pools[0].ID, []string{"local-backup"})
	if err != nil {
		return err
	}

	if err = os.Remove(marker); err != nil {
		return err
	}
	if bootKey, bootErr := publishMetadataWithKey(ctx, home, encKey, keyBlob); bootErr != nil {
		return fmt.Errorf("account initialized, but remote metadata/key publication failed; retry ax meta sync: %w", bootErr)
	} else if r2 {
		fmt.Fprintf(os.Stderr, "Published encrypted account metadata -> %s\n", bootKey)
	}
	fmt.Fprintln(os.Stderr, "Index metadata is encrypted. File contents, including /agents, are unencrypted by default. Use ax put --encrypt for private data.")
	if r2 {
		fmt.Fprintln(os.Stderr, "Keep your master password and R2 access configuration available. Remote recovery cannot restore data that exists only in a lost local pool.")
	}
	fmt.Printf("Initialized Astarex at %s\n", home)
	fmt.Printf("Default account: ax://%s@%s/ (user_hash=%s, home_pool=%s)\n", *user, *domain, rec.UserHash[:12], rec.HomePoolID)
	return nil
}

func cmdLS(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: ax ls <ax://...>")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	items, err := c.List(ctx, args[0])
	if err != nil {
		return err
	}
	for _, it := range items {
		kind := "FILE"
		if it.IsDir {
			kind = "DIR "
		}
		fmt.Printf("%s  %8d  %-7s  %s\n", kind, it.Size, it.Layout, it.URI)
	}
	return nil
}

func cmdStat(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: ax stat <ax://...>")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	info, err := c.Stat(ctx, args[0])
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(info, "", "  ")
	fmt.Println(string(b))
	return nil
}

func cmdGet(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: ax get <ax://...> [dest]")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	rc, err := c.Open(ctx, args[0])
	if err != nil {
		return err
	}
	defer rc.Close()

	var out io.Writer = os.Stdout
	if len(args) >= 2 && args[1] != "-" {
		f, err := os.Create(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		out = f
	}
	_, err = io.Copy(out, rc)
	return err
}

func cmdPut(ctx context.Context, args []string) error {
	encrypt := len(args) > 0 && args[0] == "--encrypt"
	if encrypt {
		args = args[1:]
	}
	if len(args) < 2 {
		return fmt.Errorf("usage: ax put [--encrypt] <src> <ax://...>")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	var dataBytes []byte
	if args[0] == "-" {
		dataBytes, err = io.ReadAll(os.Stdin)
	} else {
		dataBytes, err = os.ReadFile(args[0])
	}
	if err != nil {
		return err
	}
	put := c.Put
	if encrypt {
		put = c.PutEncrypted
	}
	if err := put(ctx, args[1], bytes.NewReader(dataBytes), int64(len(dataBytes))); err != nil {
		return err
	}
	summary := fmt.Sprintf("Uploaded %d bytes -> %s", len(dataBytes), args[1])
	if info, statErr := c.Stat(ctx, args[1]); statErr == nil {
		summary += fmt.Sprintf(" (layout=%s, encrypted=%v", info.Layout, info.Encrypted)
		if hint, locErr := c.Locate(ctx, args[1]); locErr == nil && len(hint.Distribution) > 0 {
			locs := make([]string, 0, len(hint.Distribution))
			for k := range hint.Distribution {
				locs = append(locs, k)
			}
			summary += fmt.Sprintf(", data_pools=%v", locs)
		}
		summary += ")"
	}
	fmt.Println(summary)
	return nil
}

func cmdRM(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: ax rm <ax://...>")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	return c.Delete(ctx, args[0])
}

func cmdLocate(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: ax locate <ax://...>")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	hint, err := c.Locate(ctx, args[0])
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(hint, "", "  ")
	fmt.Println(string(b))
	return nil
}

func cmdSnapshot(ctx context.Context, args []string) error {
	if len(args) < 1 {
		return fmt.Errorf("usage: ax snapshot <ax://...>")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	id, err := c.Snapshot(ctx, args[0])
	if err != nil {
		return err
	}
	fmt.Println(id)
	return nil
}

func cmdRollback(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return fmt.Errorf("usage: ax rollback <ax://prefix> <snapshot-id>")
	}
	c, _, err := loadLocalClient()
	if err != nil {
		return err
	}
	return c.Rollback(ctx, args[0], args[1])
}

func cmdStarMap(ctx context.Context, args []string) error {
	domain := "local"
	if len(args) >= 2 {
		domain = args[1]
	} else if len(args) == 1 && args[0] != "show" && args[0] != "verify" {
		domain = args[0]
	}
	disc := starmap.NewDiscovery(axHomeDir())
	sm, err := disc.Resolve(ctx, domain, 0)
	if err != nil {
		return err
	}
	b, _ := json.MarshalIndent(sm, "", "  ")
	fmt.Println(string(b))
	return nil
}

func cmdToken(args []string) error {
	if len(args) < 1 || args[0] != "issue" {
		return fmt.Errorf("usage: ax token issue --with <uri> [--can ax/read] [--ttl 1h]")
	}
	fs := flag.NewFlagSet("token issue", flag.ExitOnError)
	withURI := fs.String("with", "", "Target ax:// URI or wildcard")
	can := fs.String("can", auth.CapRead, "Capability: ax/read | ax/write | ax/admin")
	aud := fs.String("aud", "agent", "Audience identifier")
	ttl := fs.Duration("ttl", time.Hour, "Token TTL")
	_ = fs.Parse(args[1:])

	if *withURI == "" {
		return fmt.Errorf("--with is required")
	}
	privBytes, err := os.ReadFile(filepath.Join(axHomeDir(), "domain.key"))
	if err != nil {
		return err
	}
	rawPriv, err := hex.DecodeString(strings.TrimSpace(string(privBytes)))
	if err != nil {
		return err
	}
	tok, err := auth.IssueRoot(ed25519.PrivateKey(rawPriv), *aud, *ttl, []auth.Capability{
		{With: *withURI, Can: *can},
	})
	if err != nil {
		return err
	}
	fmt.Println(tok)
	return nil
}

func cmdMCP(ctx context.Context, args []string) error {
	if len(args) < 1 || args[0] != "serve" {
		return fmt.Errorf("usage: ax mcp serve [--stdio | --http 127.0.0.1:8090] [--token <ucan>]")
	}
	fs := flag.NewFlagSet("mcp serve", flag.ExitOnError)
	ragURL := fs.String("rag-url", "", "Send authorized plaintext to this trusted retrieval endpoint")
	stdio := fs.Bool("stdio", false, "Use the standard input/output transport")
	aud := fs.String("aud", "agent", "Expected final audience")
	httpAddr := fs.String("http", "", "Listen address for HTTP POST (e.g. :8090)")
	token := fs.String("token", "", "UCAN capability token")
	_ = fs.Parse(args[1:])

	c, cfg, err := loadLocalClient()
	if err != nil {
		return err
	}
	if *aud == "" || (*httpAddr != "" && (*stdio || *token != "")) {
		return fmt.Errorf("set --aud and use --token only with stdio")
	}
	priv, err := os.ReadFile(filepath.Join(axHomeDir(), "domain.key"))
	if err != nil {
		return err
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(priv)))
	if err != nil || len(raw) != ed25519.PrivateKeySize {
		return fmt.Errorf("invalid domain key")
	}
	srv := mcp.NewServer(c, cfg, *token)
	if *ragURL != "" {
		srv.Retriever, err = rag.NewHTTP(*ragURL, nil)
		if err != nil {
			return err
		}
	}
	srv.TrustedIssuer = auth.IssuerID(ed25519.PrivateKey(raw).Public().(ed25519.PublicKey))
	srv.ExpectedAudience = *aud
	if *httpAddr != "" {
		fmt.Fprintf(os.Stderr, "Astarex MCP HTTP server listening on %s\n", *httpAddr)
		server := http.Server{Addr: *httpAddr, Handler: srv.HTTPHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 40 * time.Second, IdleTimeout: 60 * time.Second}
		return server.ListenAndServe()
	}
	return srv.ServeStdio(ctx, os.Stdin, os.Stdout)
}
