package mcp

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/uri"
)

func TestServerTrust(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sub, delegate, _ := ed25519.GenerateKey(rand.Reader)
	caps := []auth.Capability{{With: "ax://andy@local/docs/*", Can: auth.CapRead}}
	grant, err := auth.IssueRoot(priv, auth.IssuerID(sub), time.Hour, caps)
	if err != nil {
		t.Fatal(err)
	}
	good, err := auth.Attenuate(grant, delegate, "agent", time.Minute, caps)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(nil, uri.Config{CurrentUser: "andy", DefaultDomain: "local"}, good)
	srv.TrustedIssuer = auth.IssuerID(pub)
	srv.ExpectedAudience = "agent"
	if _, err := auth.VerifyFor(good, time.Now(), srv.TrustedIssuer, "agent"); err != nil {
		t.Fatal(err)
	}
	if _, err := auth.VerifyFor(good, time.Now().Add(time.Minute), srv.TrustedIssuer, "agent"); err == nil {
		t.Fatal("accepted expired token")
	}
	stranger, _ := auth.IssueRoot(delegate, "agent", time.Minute, caps)
	for _, token := range []string{grant, stranger, ""} {
		if _, err := srv.CallTool(context.Background(), "ax_read", []byte(`{"uri":"ax:///docs/file"}`), token); err == nil {
			t.Fatal("request accepted")
		}
	}
	for _, u := range []string{"ax://bob@local/docs/file", "ax://andy@local:8080/docs/file", "ax://andy@other/docs/file"} {
		if _, err := srv.canonicalize(u); err == nil {
			t.Fatal(u)
		}
	}
	req := httptest.NewRequest("POST", "/mcp", strings.NewReader(`{"method":"tools/call","params":{"name":"ax_read","arguments":{"uri":"ax:///docs/file"}}}`))
	res := httptest.NewRecorder()
	srv.HTTPHandler().ServeHTTP(res, req)
	if res.Code != 401 {
		t.Fatal(res.Code)
	}
}
