package starmap

import (
	"context"
	"encoding/hex"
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

	// TrustedKeys optionally pins each origin before first contact.
	TrustedKeys map[string]string
	mu          sync.Mutex
}

func NewDiscovery(baseDir string) *Discovery {
	return &Discovery{BaseDir: baseDir, HTTPClient: &http.Client{Timeout: 10 * time.Second}}
}

func Origin(domain string, port int) string {
	domain = strings.ToLower(domain)
	if port == 0 {
		return domain
	}
	return net.JoinHostPort(domain, strconv.Itoa(port))
}

func ValidDomain(domain string) bool {
	if net.ParseIP(domain) != nil {
		return true
	}
	for _, label := range strings.Split(domain, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return len(domain) <= 253
}

func (d *Discovery) dir(domain string, port int) (string, error) {
	if !ValidDomain(domain) || port < 0 || port > 65535 {
		return "", errors.New("starmap: invalid origin")
	}
	if domain == "local" && port == 0 {
		return d.BaseDir, nil
	}
	if port != 0 || strings.Contains(domain, ":") {
		return filepath.Join(d.BaseDir, "origins", hex.EncodeToString([]byte(Origin(domain, port)))), nil
	}
	return filepath.Join(d.BaseDir, "domains", domain), nil
}

func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err = os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".ax-tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func validate(sm *StarMap, domain string, version int, pin string) error {
	if sm.Domain != domain || sm.Version < 1 || version != 0 && sm.Version != version || pin != "" && sm.PublicKey != pin {
		return ErrInvalidSignature
	}
	seen := map[string]bool{}
	for _, p := range sm.Pools {
		if p.ID == "" || seen[p.ID] || strings.ContainsAny(p.ID, "/\\") {
			return errors.New("starmap: invalid or duplicate pool ID")
		}
		seen[p.ID] = true
	}
	return sm.Verify()
}
func loadMap(file, domain string, port, version int, pin string) (*StarMap, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var sm StarMap
	if err = json.Unmarshal(b, &sm); err != nil {
		return nil, err
	}
	sm.Port = port
	if err = validate(&sm, domain, version, pin); err != nil {
		return nil, err
	}
	return &sm, nil
}

func (d *Discovery) SaveLocal(sm *StarMap) error { return d.save(sm, true) }

func (d *Discovery) save(sm *StarMap, current bool) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	dir, err := d.dir(sm.Domain, sm.Port)
	if err != nil {
		return err
	}
	pin := d.TrustedKeys[Origin(sm.Domain, sm.Port)]
	if err = validate(sm, sm.Domain, sm.Version, pin); err != nil {
		return err
	}
	tip := filepath.Join(dir, "starmap.json")
	old, err := loadMap(tip, sm.Domain, sm.Port, 0, pin)
	if err == nil {
		if old.PublicKey != sm.PublicKey || current && old.Version > sm.Version || old.Version == sm.Version && old.Signature != sm.Signature {
			return ErrInvalidSignature
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	hist := filepath.Join(dir, "starmaps", strconv.Itoa(sm.Version)+".json")
	if saved, err := loadMap(hist, sm.Domain, sm.Port, sm.Version, sm.PublicKey); err == nil {
		if saved.Signature != sm.Signature {
			return ErrInvalidSignature
		}
	} else if !os.IsNotExist(err) {
		return err
	} else if err = writeJSON(hist, sm); err != nil {
		return err
	}
	if current {
		return writeJSON(tip, sm)
	}
	return nil
}

// CreateAccountRecord reserves a new local account without changing an existing one.
func (d *Discovery) CreateAccountRecord(domain string, rec *AccountRecord) error {
	dir, err := d.dir(strings.ToLower(domain), 0)
	if err != nil {
		return err
	}
	if !validHash(rec.UserHash) {
		return ErrInvalidSignature
	}
	target := filepath.Join(dir, "accounts", rec.UserHash+".json")
	if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	if err = rec.Verify(d.TrustedKeys[Origin(domain, 0)]); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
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

func (d *Discovery) SaveAccountRecord(domain string, rec *AccountRecord) error {
	return d.saveRecord(strings.ToLower(domain), 0, rec)
}
func validHash(h string) bool {
	_, err := hex.DecodeString(h)
	return len(h) == 64 && err == nil
}
func (d *Discovery) saveRecord(domain string, port int, rec *AccountRecord) error {
	dir, err := d.dir(domain, port)
	if err != nil {
		return err
	}
	if !validHash(rec.UserHash) || rec.Epoch < 1 || rec.HomePoolID == "" {
		return ErrInvalidSignature
	}
	if err = rec.Verify(d.TrustedKeys[Origin(domain, port)]); err != nil {
		return err
	}
	return writeJSON(filepath.Join(dir, "accounts", rec.UserHash+".json"), rec)
}

func (d *Discovery) LoadAccountRecord(ctx context.Context, domain string, port int, userHash, expectedPubKey string) (*AccountRecord, error) {
	domain = strings.ToLower(domain)
	dir, err := d.dir(domain, port)
	if err != nil {
		return nil, err
	}
	if !validHash(userHash) || expectedPubKey == "" {
		return nil, ErrInvalidSignature
	}
	b, err := os.ReadFile(filepath.Join(dir, "accounts", userHash+".json"))
	remote := os.IsNotExist(err)
	if remote {
		if domain == "local" {
			return nil, ErrNotFound
		}
		b, err = d.fetchURL(ctx, domainBaseURL(domain, port)+"/.well-known/astarex/accounts/"+userHash+".json")
	}
	if err != nil {
		return nil, err
	}
	var rec AccountRecord
	if err = json.Unmarshal(b, &rec); err != nil {
		return nil, err
	}
	if rec.UserHash != userHash || rec.Epoch < 1 || rec.HomePoolID == "" || rec.StarMapVersion < 1 {
		return nil, ErrInvalidSignature
	}
	if err = rec.Verify(expectedPubKey); err != nil {
		return nil, err
	}
	if remote {
		if err = d.saveRecord(domain, port, &rec); err != nil {
			return nil, err
		}
	}
	return &rec, nil
}

func (d *Discovery) Resolve(ctx context.Context, domain string, port int) (*StarMap, error) {
	return d.resolve(ctx, strings.ToLower(domain), port, 0)
}
func (d *Discovery) ResolveVersion(ctx context.Context, domain string, port, version int) (*StarMap, error) {
	if version < 1 {
		return nil, ErrNotFound
	}
	return d.resolve(ctx, strings.ToLower(domain), port, version)
}

func (d *Discovery) resolve(ctx context.Context, domain string, port, version int) (*StarMap, error) {
	dir, err := d.dir(domain, port)
	if err != nil {
		return nil, err
	}
	pin := d.TrustedKeys[Origin(domain, port)]
	file := filepath.Join(dir, "starmap.json")
	suffix := "/.well-known/starmap.json"
	if version > 0 {
		latest, err := d.Resolve(ctx, domain, port)
		if err != nil {
			return nil, err
		}
		if version == latest.Version {
			return latest, nil
		}
		pin = latest.PublicKey
		file = filepath.Join(dir, "starmaps", strconv.Itoa(version)+".json")
		suffix = fmt.Sprintf("/.well-known/starmaps/%d.json", version)
	}
	sm, err := loadMap(file, domain, port, version, pin)
	if !os.IsNotExist(err) {
		return sm, err
	}
	if domain == "local" {
		return nil, ErrNotFound
	}
	b, err := d.fetchURL(ctx, domainBaseURL(domain, port)+suffix)
	if err != nil && version == 0 && port == 0 {
		pub, url, e := lookupDNSTXT(ctx, domain)
		if e != nil {
			return nil, err
		}
		if !strings.HasPrefix(url, "https://") || pub == "" || pub == "ed25519:" || pin != "" && pin != pub {
			return nil, ErrInvalidSignature
		}
		pin = pub
		b, err = d.fetchURL(ctx, url)
	}
	if err != nil {
		return nil, err
	}
	sm = &StarMap{Port: port}
	if err = json.Unmarshal(b, sm); err != nil {
		return nil, err
	}
	if err = validate(sm, domain, version, pin); err != nil {
		return nil, err
	}
	for _, p := range sm.Pools {
		if p.Adapter == "localfs" {
			return nil, errors.New("starmap: remote discovery cannot configure local files")
		}
	}
	if err = d.save(sm, version == 0); err != nil {
		return nil, err
	}
	return sm, nil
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
		return scheme + "://" + Origin(domain, port)
	}
	if strings.Contains(domain, ":") {
		domain = "[" + domain + "]"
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
