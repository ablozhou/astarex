package starmap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ErrNotFound = errors.New("starmap: not found")

// Discovery resolves, verifies, and caches StarMap topologies and AccountRecords.
type Discovery struct {
	BaseDir    string // e.g. ~/.astarex
	HTTPClient *http.Client

	mu       sync.RWMutex
	byDomain map[string]map[int]*StarMap // domain -> version -> StarMap
	latest   map[string]int              // domain -> latest version
}

// NewDiscovery creates a Discovery client backed by baseDir for local state and cache.
func NewDiscovery(baseDir string) *Discovery {
	return &Discovery{
		BaseDir: baseDir,
		HTTPClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		byDomain: make(map[string]map[int]*StarMap),
		latest:   make(map[string]int),
	}
}

// SaveLocal persists a StarMap and its versioned snapshot starmaps/<version>.json under BaseDir.
func (d *Discovery) SaveLocal(sm *StarMap) error {
	if err := sm.Verify(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(sm, "", "  ")
	if err != nil {
		return err
	}

	domainDir := d.domainDir(sm.Domain)
	if err := os.MkdirAll(filepath.Join(domainDir, "starmaps"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(domainDir, "starmap.json"), data, 0o644); err != nil {
		return err
	}
	verPath := filepath.Join(domainDir, "starmaps", fmt.Sprintf("%d.json", sm.Version))
	if err := os.WriteFile(verPath, data, 0o644); err != nil {
		return err
	}

	d.cacheStarMap(sm)
	return nil
}

// SaveAccountRecord writes a signed AccountRecord to accounts/<user_hash>.json relative to the domain dir.
func (d *Discovery) SaveAccountRecord(domain string, rec *AccountRecord) error {
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	accDir := filepath.Join(d.domainDir(domain), "accounts")
	if err := os.MkdirAll(accDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(accDir, rec.UserHash+".json"), data, 0o644)
}

// LoadAccountRecord loads and verifies an AccountRecord for (domain, userHash).
func (d *Discovery) LoadAccountRecord(ctx context.Context, domain string, port int, userHash string, expectedPubKey string) (*AccountRecord, error) {
	localPath := filepath.Join(d.domainDir(domain), "accounts", userHash+".json")
	if b, err := os.ReadFile(localPath); err == nil {
		var rec AccountRecord
		if err := json.Unmarshal(b, &rec); err != nil {
			return nil, err
		}
		if err := rec.Verify(expectedPubKey); err != nil {
			return nil, err
		}
		return &rec, nil
	}

	if domain == "local" {
		return nil, fmt.Errorf("%w: account %s", ErrNotFound, userHash)
	}

	baseURL := domainBaseURL(domain, port)
	url := fmt.Sprintf("%s/.well-known/astarex/accounts/%s.json", baseURL, userHash)
	b, err := d.fetchURL(ctx, url)
	if err != nil {
		return nil, err
	}
	var rec AccountRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, err
	}
	if err := rec.Verify(expectedPubKey); err != nil {
		return nil, err
	}
	_ = d.SaveAccountRecord(domain, &rec)
	return &rec, nil
}

// Resolve returns the latest StarMap for domain, using local files or .well-known / DNS TXT discovery.
func (d *Discovery) Resolve(ctx context.Context, domain string, port int) (*StarMap, error) {
	domain = strings.ToLower(domain)

	d.mu.RLock()
	if v, ok := d.latest[domain]; ok {
		if sm := d.byDomain[domain][v]; sm != nil {
			d.mu.RUnlock()
			return sm, nil
		}
	}
	d.mu.RUnlock()

	// Try local file first (for local mode or cached domain)
	localPath := filepath.Join(d.domainDir(domain), "starmap.json")
	if b, err := os.ReadFile(localPath); err == nil {
		var sm StarMap
		if err := json.Unmarshal(b, &sm); err == nil {
			if err := sm.Verify(); err == nil {
				d.cacheStarMap(&sm)
				return &sm, nil
			}
		}
	}

	if domain == "local" {
		return nil, fmt.Errorf("%w: local starmap at %s", ErrNotFound, localPath)
	}

	// 1. Primary discovery: HTTPS .well-known/starmap.json
	baseURL := domainBaseURL(domain, port)
	var expectedPub string
	mapURL := baseURL + "/.well-known/starmap.json"

	b, err := d.fetchURL(ctx, mapURL)
	if err != nil {
		// 2. Fallback discovery: DNS TXT _astarex.<domain>
		txtPub, txtURL, txtErr := lookupDNSTXT(ctx, domain)
		if txtErr != nil {
			return nil, fmt.Errorf("starmap discovery failed for %s: http=%v, dns=%v", domain, err, txtErr)
		}
		expectedPub = txtPub
		if txtURL != "" {
			b, err = d.fetchURL(ctx, txtURL)
			if err != nil {
				return nil, err
			}
		}
	}

	var sm StarMap
	if err := json.Unmarshal(b, &sm); err != nil {
		return nil, err
	}
	if expectedPub != "" && sm.PublicKey != expectedPub {
		return nil, fmt.Errorf("%w: DNS TXT public key mismatch", ErrInvalidSignature)
	}
	if err := sm.Verify(); err != nil {
		return nil, err
	}

	_ = d.SaveLocal(&sm)
	return &sm, nil
}

// ResolveVersion returns a specific historical StarMap version for domain.
func (d *Discovery) ResolveVersion(ctx context.Context, domain string, port int, version int) (*StarMap, error) {
	domain = strings.ToLower(domain)

	d.mu.RLock()
	if vers, ok := d.byDomain[domain]; ok {
		if sm, ok := vers[version]; ok {
			d.mu.RUnlock()
			return sm, nil
		}
	}
	d.mu.RUnlock()

	verPath := filepath.Join(d.domainDir(domain), "starmaps", fmt.Sprintf("%d.json", version))
	if b, err := os.ReadFile(verPath); err == nil {
		var sm StarMap
		if err := json.Unmarshal(b, &sm); err != nil {
			return nil, err
		}
		if err := sm.Verify(); err != nil {
			return nil, err
		}
		d.cacheStarMap(&sm)
		return &sm, nil
	}

	// Try resolving latest and see if it matches or fetch versioned starmap over HTTP.
	if domain != "local" {
		url := fmt.Sprintf("%s/.well-known/starmaps/%d.json", domainBaseURL(domain, port), version)
		if b, err := d.fetchURL(ctx, url); err == nil {
			var sm StarMap
			if err := json.Unmarshal(b, &sm); err == nil {
				if err := sm.Verify(); err == nil {
					_ = d.SaveLocal(&sm)
					return &sm, nil
				}
			}
		}
	}

	latest, err := d.Resolve(ctx, domain, port)
	if err == nil && latest.Version == version {
		return latest, nil
	}

	return nil, fmt.Errorf("%w: %s version %d", ErrNotFound, domain, version)
}

func (d *Discovery) domainDir(domain string) string {
	if domain == "" || domain == "local" {
		return d.BaseDir
	}
	return filepath.Join(d.BaseDir, "domains", strings.ToLower(domain))
}

func (d *Discovery) cacheStarMap(sm *StarMap) {
	d.mu.Lock()
	defer d.mu.Unlock()
	dom := strings.ToLower(sm.Domain)
	if d.byDomain[dom] == nil {
		d.byDomain[dom] = make(map[int]*StarMap)
	}
	d.byDomain[dom][sm.Version] = sm
	if sm.Version >= d.latest[dom] {
		d.latest[dom] = sm.Version
	}
}

func (d *Discovery) fetchURL(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := d.HTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("http %d fetching %s", resp.StatusCode, url)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func domainBaseURL(domain string, port int) string {
	scheme := "https"
	if domain == "localhost" || domain == "127.0.0.1" {
		scheme = "http"
	}
	if port > 0 {
		return fmt.Sprintf("%s://%s:%d", scheme, domain, port)
	}
	return fmt.Sprintf("%s://%s", scheme, domain)
}

func lookupDNSTXT(ctx context.Context, domain string) (pubKey string, mapURL string, err error) {
	txts, err := net.DefaultResolver.LookupTXT(ctx, "_astarex."+domain)
	if err != nil {
		return "", "", err
	}
	for _, txt := range txts {
		if !strings.Contains(txt, "v=ax1") {
			continue
		}
		parts := strings.Split(txt, ";")
		for _, p := range parts {
			kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
			if len(kv) != 2 {
				continue
			}
			switch kv[0] {
			case "pub":
				pubKey = "ed25519:" + kv[1]
			case "map":
				mapURL = kv[1]
			}
		}
		if mapURL != "" {
			return pubKey, mapURL, nil
		}
	}
	return "", "", errors.New("no valid _astarex TXT record found")
}

// ParseVersion parses a string version safely.
func ParseVersion(s string) (int, error) {
	return strconv.Atoi(s)
}
