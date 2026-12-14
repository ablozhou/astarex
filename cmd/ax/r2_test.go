package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const accountID = "0123456789abcdef0123456789abcdef"

type mockR2 struct {
	t                *testing.T
	objects          map[string][]byte
	ignoreConditions bool
	calls            int
}

func (m *mockR2) RoundTrip(r *http.Request) (*http.Response, error) {
	m.calls++
	w := httptest.NewRecorder()
	if r.URL.Scheme != "https" || r.URL.Host != accountID+".r2.cloudflarestorage.com" || !strings.HasPrefix(r.URL.Path, "/ax-test") {
		m.t.Fatalf("unexpected R2 endpoint %s", r.URL)
	}
	auth := r.Header.Get("Authorization")
	if !strings.Contains(auth, "Credential=mock-access-key/") || !strings.Contains(auth, "/auto/s3/aws4_request") || !strings.Contains(auth, ";x-amz-security-token, Signature=") || r.Header.Get("X-Amz-Security-Token") != "mock-session-token" {
		m.t.Fatal("invalid R2 credential scope")
	}
	if r.URL.Query().Get("list-type") == "2" {
		if r.URL.Path != "/ax-test" {
			m.t.Fatal("wrong ListObjectsV2 path")
		}
		fmt.Fprint(w, "<ListBucketResult>")
		for k := range m.objects {
			if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", k)
			}
		}
		fmt.Fprint(w, "</ListBucketResult>")
		return w.Result(), nil
	}
	key := strings.TrimPrefix(r.URL.Path, "/ax-test/")
	b, ok := m.objects[key]
	tag := fmt.Sprintf("\"%x\"", sha256.Sum256(b))
	switch r.Method {
	case http.MethodPut:
		defer r.Body.Close()
		match := r.Header.Get("If-Match")
		if !m.ignoreConditions && ((r.Header.Get("If-None-Match") == "*" && ok) || (match != "" && (match != tag || !ok))) {
			w.WriteHeader(http.StatusPreconditionFailed)
			break
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		if r.Header.Get("X-Amz-Content-Sha256") != fmt.Sprintf("%x", sha256.Sum256(data)) {
			m.t.Fatal("bad payload hash")
		}
		m.objects[key] = data
		w.Header().Set("ETag", fmt.Sprintf("\"%x\"", sha256.Sum256(data)))
	case http.MethodGet, http.MethodHead:
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			break
		}
		w.Header().Set("ETag", tag)
		http.ServeContent(w, r, "blob", time.Time{}, bytes.NewReader(b))
	case http.MethodDelete:
		if !strings.HasPrefix(key, "astarex-probe/") {
			m.t.Fatal("deleted a non-probe object")
		}
		delete(m.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		m.t.Fatalf("unexpected method %s", r.Method)
	}
	return w.Result(), nil
}

func setupR2(t *testing.T) *mockR2 {
	t.Helper()
	t.Setenv("ASTAREX_HOME", t.TempDir())
	t.Setenv("ASTAREX_R2_ACCOUNT_ID", accountID)
	t.Setenv("ASTAREX_R2_ACCESS_KEY_ID", "mock-access-key")
	t.Setenv("ASTAREX_R2_SECRET_ACCESS_KEY", "mock-secret")
	t.Setenv("ASTAREX_R2_SESSION_TOKEN", "mock-session-token")
	m := &mockR2{t: t, objects: make(map[string][]byte)}
	before := http.DefaultTransport
	http.DefaultTransport = m
	t.Cleanup(func() { http.DefaultTransport = before })
	return m
}

func TestR2Home(t *testing.T) {
	m := setupR2(t)
	ctx := context.Background()
	if err := cmdR2(ctx, []string{"check", "--bucket", "ax-test"}); err != nil || len(m.objects) != 0 {
		t.Fatal(err, len(m.objects))
	}
	args := []string{"--r2-bucket", "ax-test", "--user", "andy", "--domain", "test.local"}
	if err := initLegacyTest(ctx, args); err != nil {
		t.Fatal(err)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	const path = "ax://~/docs/r2-private-name"
	if err = c.Put(ctx, path, strings.NewReader("original"), 8); err != nil {
		t.Fatal(err)
	}
	h, err := c.Locate(ctx, path)
	if err != nil || h.PrimaryProvider != "cloudflare-r2" || len(h.Distribution) != 1 {
		t.Fatal(h, err)
	}
	snap, err := c.Snapshot(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.PutEncrypted(ctx, path, strings.NewReader("private-payload"), 15); err != nil {
		t.Fatal(err)
	}
	if err = c.Put(ctx, "ax://~/.agents/log", strings.NewReader("vault"), 5); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ASTAREX_R2_ACCOUNT_ID", "")
	c, _, err = loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		r, e := c.Open(ctx, path)
		if e != nil {
			t.Fatal(e)
		}
		defer r.Close()
		b, e := io.ReadAll(r)
		if e != nil || string(b) != want {
			t.Fatal(string(b), e)
		}
	}
	check("private-payload")
	if err = c.Rollback(ctx, "ax://~/docs/", snap); err != nil {
		t.Fatal(err)
	}
	check("original")
	root := false
	for k, b := range m.objects {
		if strings.HasSuffix(k, "/root.json") {
			root = bytes.HasPrefix(b, []byte("AXM1"))
		}
		if strings.HasPrefix(k, "astarex-probe/") || bytes.Contains(b, []byte("r2-private-name")) || bytes.Contains(b, []byte("private-payload")) {
			t.Fatal("unexpected remote content", k)
		}
	}
	if !root {
		t.Fatal("missing encrypted R2 root")
	}
	backup := false
	if err = filepath.WalkDir(axHomeDir(), func(path string, d os.DirEntry, e error) error {
		if e != nil || d.IsDir() {
			return e
		}
		if strings.Contains(filepath.ToSlash(path), "/pools/backup/") {
			backup = true
		}
		data, e := os.ReadFile(path)
		for _, v := range []string{"mock-access-key", "mock-secret", "mock-session-token"} {
			if bytes.Contains(data, []byte(v)) {
				t.Fatal("credential written to disk", path)
			}
		}
		return e
	}); err != nil || !backup {
		t.Fatal("local backup", err)
	}
	if err = initLegacyTest(ctx, []string{"--force"}); err == nil {
		t.Fatal("cloud home reset")
	}
	configPath := filepath.Join(axHomeDir(), "config.json")
	cfg, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(configPath, bytes.ReplaceAll(cfg, []byte("ax-test"), []byte("other-bucket")), 0600); err != nil {
		t.Fatal(err)
	}
	altered, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	calls := m.calls
	if _, err = altered.Snapshot(ctx, path); err == nil || !strings.Contains(err.Error(), "endpoint mismatch") || m.calls != calls {
		t.Fatal("bucket pin failed", err)
	}
	t.Setenv("ASTAREX_R2_ACCOUNT_ID", accountID)
	t.Setenv("ASTAREX_HOME", t.TempDir())
	before := m.calls
	if err = initLegacyTest(ctx, args); err == nil || !strings.Contains(err.Error(), "already exists") || m.calls != before+1 {
		t.Fatal("existing remote root", err)
	}
	if files, e := os.ReadDir(axHomeDir()); e != nil || len(files) > 0 {
		t.Fatal(files, e)
	}
}

func TestR2Preflight(t *testing.T) {
	m := setupR2(t)
	ctx := context.Background()
	for _, args := range [][]string{
		{"--r2-bucket", "ax-test", "--force"},
		{"--r2-bucket", "bad.example.org"},
		{"--r2-bucket", "ax-test", "--r2-jurisdiction", "bad"},
		{"--r2-bucket", "ax-test", "--r2-account-id", "other.example.org/"},
		{"--r2-bucket", ""},
	} {
		if initLegacyTest(ctx, args) == nil {
			t.Fatal("unexpected success", args)
		}
	}
	t.Setenv("ASTAREX_R2_SECRET_ACCESS_KEY", "")
	args := []string{"--r2-bucket", "ax-test"}
	if initLegacyTest(ctx, args) == nil || m.calls != 0 {
		t.Fatal("unconfigured credentials caused HTTP calls")
	}
	t.Setenv("ASTAREX_R2_SECRET_ACCESS_KEY", "mock-secret")
	m.ignoreConditions = true
	if initLegacyTest(ctx, args) == nil || len(m.objects) != 0 {
		t.Fatal("broken CAS or leaked probe")
	}
	if files, e := os.ReadDir(axHomeDir()); e != nil || len(files) > 0 {
		t.Fatal(files, e)
	}
}
