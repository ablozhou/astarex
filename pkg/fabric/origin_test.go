package fabric

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/uri"
)

func TestScopedCredentials(t *testing.T) {
	auth := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth <- r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c := NewClient(Options{URIConfig: uri.Config{DefaultDomain: "one"}, PoolCredentials: map[string]PoolCredential{
		"p":          {AccessKey: "first", SecretKey: "key"},
		"two:1234/p": {AccessKey: "second", SecretKey: "key"},
	}})
	pool := starmap.Pool{ID: "p", Adapter: "s3", Endpoint: srv.URL}
	for _, tc := range []struct {
		domain string
		port   int
		want   string
	}{{"one", 0, "first"}, {"two", 1234, "second"}, {"one", 1234, ""}, {"two", 0, ""}} {
		st, err := c.resolveStore(&starmap.StarMap{Domain: tc.domain, Port: tc.port}, pool)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.HeadChunk(context.Background(), "item"); err != nil {
			t.Fatal(err)
		}
		got := <-auth
		if tc.want == "" && got != "" || tc.want != "" && !strings.Contains(got, "Credential="+tc.want+"/") {
			t.Fatal(tc.domain, tc.port)
		}
	}
}
