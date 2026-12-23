package rag_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ablozhou/astarex/pkg/rag"
)

func TestBM25(t *testing.T) {
	engine := rag.BM25{Path: filepath.Join(t.TempDir(), "index.sqlite")}
	req := rag.Request{TopK: 3, Passages: []rag.Passage{
		{ID: "a", Text: "今天讨论知识库同步。Cloud backup."},
		{ID: "b", Text: "知识和库是两个词。Cloud native backup."},
		{ID: "c", Text: "AXM1 backup backup backup."},
	}}
	var refs []rag.Reference
	for _, p := range req.Passages {
		refs = append(refs, rag.Reference{SourceID: p.ID, Revision: "1"})
	}
	load := func(_ context.Context, r rag.Reference) ([]rag.Passage, error) {
		for _, p := range req.Passages {
			if p.ID == r.SourceID {
				return []rag.Passage{p}, nil
			}
		}
		panic("unexpected reference")
	}
	for _, tc := range []struct{ q, want string }{{"知识库", "a"}, {"\"cloud backup\"", "a"}, {"axm1", "c"}, {"ignored OR *", ""}} {
		req.Query = tc.q
		result, err := engine.Search(t.Context(), req, refs, load)
		if err != nil {
			t.Fatal(err)
		}
		if tc.want == "" {
			if len(result) != 0 {
				t.Fatal(result)
			}
			continue
		}
		if len(result) != 1 || result[0].ID != tc.want || result[0].Score <= 0 {
			t.Fatalf("query=%q hits=%+v", tc.q, result)
		}
	}
	req.Query = "\"open"
	if _, err := engine.Search(t.Context(), req, refs, load); err == nil {
		t.Fatal("unbalanced quote")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req.Query = "backup"
	if _, err := engine.Search(ctx, req, refs, load); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestHTTP(t *testing.T) {
	for _, url := range []string{"http://example.org", "file:///dir", "https://user:passwd@example.org/", "https://example.org?secret=1"} {
		if _, err := rag.NewHTTP(url, nil); err == nil {
			t.Fatal(url)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in rag.Request
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Passages) != 1 {
			t.Error("unexpected request")
		}
		switch in.Query {
		case "ok":
			json.NewEncoder(w).Encode(map[string]any{"candidates": []rag.Candidate{{ID: in.Passages[0].ID, Score: 0.8}}})
		case "redirect":
			http.Redirect(w, r, "/other", 307)
		case "malformed":
			w.Write([]byte(`{"candidates":[{"id":"a","text":"injected"}]}`))
		default:
			http.Error(w, "private backend data", 500)
		}
	}))
	defer srv.Close()
	httpEngine, err := rag.NewHTTP(srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	var engine rag.Retriever = httpEngine
	req := rag.Request{Collection: "example", TopK: 1, Query: "ok", Passages: []rag.Passage{{ID: "a", Text: "go"}}}
	hits, err := engine.Retrieve(t.Context(), req)
	if err != nil || len(hits) != 1 || hits[0].ID != "a" {
		t.Fatal(hits, err)
	}
	for _, q := range []string{"redirect", "malformed", "error"} {
		req.Query = q
		if _, err = engine.Retrieve(t.Context(), req); err == nil {
			t.Fatal(q)
		}
	}
}
func TestPersistentIncrementalIndex(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "local cache #1.sqlite")
	refs := []rag.Reference{{SourceID: "a", Revision: "old"}, {SourceID: "b", Revision: "same"}}
	var reads []string
	load := func(_ context.Context, r rag.Reference) ([]rag.Passage, error) {
		reads = append(reads, r.SourceID)
		return []rag.Passage{{ID: r.SourceID, Text: r.Revision}}, nil
	}
	run := func(q, want, read string) {
		t.Helper()
		reads = nil
		engine := rag.BM25{Path: path}
		hits, err := engine.Search(ctx, rag.Request{Query: q, TopK: 5}, refs, load)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, h := range hits {
			got += h.ID
		}
		if got != want || strings.Join(reads, ",") != read {
			t.Fatalf("query=%s got=%s reads=%v", q, got, reads)
		}
	}
	run("old", "a", "a,b")
	run("same", "b", "")
	run("missing", "", "")
	refs[0].Revision = "new"
	run("old", "", "a")
	run("new", "a", "")
	refs = refs[:1]
	run("same", "", "")
	refs[0].Revision = "broken"
	_, err := (rag.BM25{Path: path}).Refresh(ctx, refs, func(context.Context, rag.Reference) ([]rag.Passage, error) { return nil, context.Canceled }, false)
	if err == nil {
		t.Fatal("failed refresh committed")
	}
	refs[0].Revision = "new"
	run("new", "a", "")
	stats, err := (rag.BM25{Path: path}).Refresh(ctx, refs, load, true)
	if err != nil || stats.Indexed != 1 {
		t.Fatal(stats, err)
	}
}
