package starmap

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
)

func TestHistoricalMapIsolation(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	ctx := context.Background()
	base := t.TempDir()
	d := NewDiscovery(base)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := 2
		if r.URL.Path == "/.well-known/starmaps/1.json" {
			version = 1
		}
		sm := &StarMap{Domain: "127.0.0.1", Version: version}
		if err := sm.Sign(key); err != nil {
			t.Error(err)
		}
		json.NewEncoder(w).Encode(sm)
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	port, _ := strconv.Atoi(u.Port())
	latest, err := d.Resolve(ctx, u.Hostname(), port)
	if err != nil {
		t.Fatal(err)
	}
	if latest.Version != 2 || latest.Port != port {
		t.Fatal(latest)
	}
	old, err := d.ResolveVersion(ctx, u.Hostname(), port, 1)
	if err != nil || old.Version != 1 {
		t.Fatal(old, err)
	}
	d = NewDiscovery(base)
	current, err := d.Resolve(ctx, u.Hostname(), port)
	if err != nil || current.Version != 2 {
		t.Fatal("tip moved", err)
	}
	if err = d.SaveLocal(old); err == nil {
		t.Fatal("version rollback")
	}
	if _, err = d.ResolveVersion(ctx, u.Hostname(), port, 3); err == nil {
		t.Fatal("wrong version")
	}
	d.TrustedKeys = map[string]string{Origin(u.Hostname(), port): "other"}
	if _, err = d.Resolve(ctx, u.Hostname(), port); err == nil {
		t.Fatal("wrong signer")
	}
	if a, _ := d.dir("localhost", 1234); a == base {
		t.Fatal("shared origin")
	}
}
