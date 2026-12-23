package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/knowledge"
	"github.com/ablozhou/astarex/pkg/mcp"
	"github.com/ablozhou/astarex/pkg/rag"
	"github.com/ablozhou/astarex/pkg/uri"
)

func collectionFixture(t *testing.T) (knowledge.Service, uri.Config) {
	t.Helper()
	t.Setenv("ASTAREX_HOME", filepath.Join(t.TempDir(), "home"))
	if err := initLegacyTest(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	c, cfg, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	s := knowledge.Service{Client: c}
	if err = s.Create(t.Context(), "demo"); err != nil {
		t.Fatal(err)
	}
	return s, cfg
}

func TestKnowledgeLifecycle(t *testing.T) {
	ctx := t.Context()
	s, _ := collectionFixture(t)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	source := knowledge.Input{SourceID: "notes/a.md", Text: strings.Repeat("会", 477) + "知识库全文检索：AXM1", Locator: "00:01:32"}
	first, err := s.Ingest(ctx, "demo", []knowledge.Input{source})
	must(err)
	for _, path := range []string{first[0].URI, "ax://~/knowledge/demo/.astarex/manifest.json"} {
		info, err := s.Client.Stat(ctx, path)
		must(err)
		if !info.Encrypted {
			t.Fatal("unencrypted", path)
		}
	}
	before, err := s.Client.Snapshot(ctx, "ax://~/")
	must(err)
	c, _, err := loadLocalClient()
	must(err)
	s.Client = c
	_, err = s.Ingest(ctx, "demo", []knowledge.Input{source})
	must(err)
	after, err := s.Client.Snapshot(ctx, "ax://~/")
	must(err)
	if before != after {
		t.Fatal("unnecessary commit")
	}
	hits, err := s.Search(ctx, "demo", "知识库全文检索", 5)
	must(err)
	if len(hits) != 1 || hits[0].Text != source.Text[hits[0].Start:hits[0].End] || hits[0].Locator != source.Locator {
		t.Fatal(hits)
	}
	source.ExpectedRevision = "stale"
	source.Text = "updated"
	if _, err = s.Ingest(ctx, "demo", []knowledge.Input{source}); !errors.Is(err, knowledge.ErrConflict) {
		t.Fatal(err)
	}
	source.ExpectedRevision = first[0].Revision
	second, err := s.Ingest(ctx, "demo", []knowledge.Input{source})
	must(err)
	if _, err = s.Fetch(ctx, "demo", source.SourceID, first[0].Revision); !errors.Is(err, knowledge.ErrConflict) {
		t.Fatal(err)
	}
	if hits, err = s.Search(ctx, "demo", "AXM1", 5); err != nil || len(hits) > 0 {
		t.Fatal(hits, err)
	}
	if err = s.Delete(ctx, "demo", source.SourceID, first[0].Revision); !errors.Is(err, knowledge.ErrConflict) {
		t.Fatal(err)
	}
	must(s.Delete(ctx, "demo", source.SourceID, second[0].Revision))
	if _, err = s.Fetch(ctx, "demo", source.SourceID, ""); !errors.Is(err, knowledge.ErrMissing) {
		t.Fatal(err)
	}
	if hits, err = s.Search(ctx, "demo", "updated", 5); err != nil || len(hits) > 0 {
		t.Fatal(hits, err)
	}
}

func TestKnowledgeDirectory(t *testing.T) {
	s, _ := collectionFixture(t)
	dir := t.TempDir()
	for name, content := range map[string]string{"a.md": "hello", "b.txt": "world", "skip.pdf": "pdf", ".secret.md": "private"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := cmdKB(t.Context(), []string{"add", "demo", dir}); err != nil {
		t.Fatal(err)
	}
	got, err := s.List(t.Context(), "demo")
	if err != nil || len(got) != 2 || got[0].SourceID != "a.md" || got[1].SourceID != "b.txt" {
		t.Fatal(got, err)
	}
	for _, id := range []string{"../hidden", "a/../b", "/root", "a\\b", "a*", "."} {
		if _, err = s.Ingest(t.Context(), "demo", []knowledge.Input{{SourceID: id, Text: "bad"}}); err == nil {
			t.Fatal(id)
		}
	}
	if _, err = s.Ingest(t.Context(), "demo", []knowledge.Input{{SourceID: "valid", Text: "ok"}, {SourceID: "binary", Text: "x\x00y"}}); err == nil {
		t.Fatal("accepted binary")
	}
	if _, err = s.Fetch(t.Context(), "demo", "valid", ""); !errors.Is(err, knowledge.ErrMissing) {
		t.Fatal(err)
	}
}

func TestKnowledgeMCPScopedAdapter(t *testing.T) {
	s, cfg := collectionFixture(t)
	ctx := t.Context()
	docs, err := s.Ingest(ctx, "demo", []knowledge.Input{{SourceID: "public", Text: "allowed"}, {SourceID: "other", Text: "forbidden"}})
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	issue := func(with, can string) string {
		token, err := auth.IssueRoot(priv, "agent", time.Hour, []auth.Capability{{With: with, Can: can}})
		if err != nil {
			t.Fatal(err)
		}
		return token
	}
	token := issue(docs[0].URI, auth.CapRead)
	server := mcp.NewServer(s.Client, cfg, token)
	server.TrustedIssuer = auth.IssuerID(pub)
	server.ExpectedAudience = "agent"
	calls := 0
	server.Retriever = rag.RetrieverFunc(func(_ context.Context, r rag.Request) ([]rag.Candidate, error) {
		calls++
		if len(r.Passages) != 1 || r.Passages[0].Text != "allowed" || !strings.HasSuffix(r.Collection, "@local/knowledge/demo") {
			t.Fatalf("wrong scope: %#v", r)
		}
		r.Passages[0].Text = "forged"
		return []rag.Candidate{{ID: r.Passages[0].ID, Score: 4}}, nil
	})
	result, err := server.CallTool(ctx, "knowledge_search", []byte(`{"collection":"demo","query":"question"}`), token)
	if err != nil || calls != 1 || !strings.Contains(result, "allowed") || strings.Contains(result, "forged") {
		t.Fatal(result, err)
	}
	for name, args := range map[string]string{
		"knowledge_fetch":  `{"collection":"demo","source_id":"other"}`,
		"knowledge_delete": `{"collection":"demo","source_id":"public"}`,
		"knowledge_ingest": `{"collection":"demo","source_id":"public","text":"new"}`,
		"knowledge_search": `{"collection":"demo","query":"q","rag_url":"http://example.org"}`,
	} {
		if _, err = server.CallTool(ctx, name, []byte(args), token); err == nil {
			t.Fatal(name)
		}
	}
	listing, err := server.CallTool(ctx, "knowledge_list", []byte(`{"collection":"demo"}`), token)
	if err != nil || strings.Contains(listing, "other") {
		t.Fatal(listing, err)
	}
	denied := issue("ax://default@local/knowledge/other/*", auth.CapRead)
	if _, err = server.CallTool(ctx, "knowledge_search", []byte(`{"collection":"demo","query":"secret"}`), denied); err == nil || calls != 1 {
		t.Fatal(err)
	}
	admin := issue(docs[0].URI, auth.CapAdmin)
	for _, op := range []struct{ name, args string }{
		{"knowledge_ingest", `{"collection":"demo","source_id":"public","text":"new"}`},
		{"knowledge_fetch", `{"collection":"demo","source_id":"public"}`},
		{"knowledge_delete", `{"collection":"demo","source_id":"public"}`},
	} {
		if _, err = server.CallTool(ctx, op.name, json.RawMessage(op.args), admin); err != nil {
			t.Fatal(op.name, err)
		}
	}
}

func TestKnowledgeUntrustedCandidates(t *testing.T) {
	ctx := t.Context()
	s, _ := collectionFixture(t)
	in := knowledge.Input{SourceID: "a", Text: "hello"}
	if _, err := s.Ingest(ctx, "demo", []knowledge.Input{in}); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"unknown", "duplicate", "nan", "concurrent"} {
		s.Retriever = rag.RetrieverFunc(func(ctx context.Context, r rag.Request) ([]rag.Candidate, error) {
			hit := rag.Candidate{ID: r.Passages[0].ID, Score: 1}
			switch mode {
			case "unknown":
				hit.ID = "other"
			case "duplicate":
				return []rag.Candidate{hit, hit}, nil
			case "nan":
				hit.Score = math.NaN()
			case "concurrent":
				in.Text = "changed"
				if _, err := s.Ingest(ctx, "demo", []knowledge.Input{in}); err != nil {
					t.Fatal(err)
				}
			}
			return []rag.Candidate{hit}, nil
		})
		if _, err := s.Search(ctx, "demo", "query", 2); err == nil {
			t.Fatal(mode)
		}
	}
}

func TestKnowledgeIndexAndGenerator(t *testing.T) {
	ctx := t.Context()
	s, _ := collectionFixture(t)
	doc := knowledge.Input{SourceID: "note", Text: "Searchable transcript.", Locator: "02:30"}
	if _, err := s.Ingest(ctx, "demo", []knowledge.Input{doc, {SourceID: "another", Text: "private record"}}); err != nil {
		t.Fatal(err)
	}
	stats, err := s.Refresh(ctx, "demo", false)
	if err != nil || stats.Indexed != 2 {
		t.Fatal(stats, err)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	s.Client = c
	stats, err = s.Refresh(ctx, "demo", false)
	if err != nil || stats.Reused != 2 || stats.Indexed != 0 {
		t.Fatal(stats, err)
	}
	limited := s
	limited.Scope = "only-note"
	limited.Authorize = func(resource, action string) error {
		if strings.HasSuffix(resource, "/note") {
			return nil
		}
		return auth.ErrUnauthorized
	}
	if hits, err := limited.Search(ctx, "demo", "private", 1); err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
	if hits, err := s.Search(ctx, "demo", "private", 1); err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	for _, mode := range []string{"good", "forged", "changed"} {
		g := rag.GeneratorFunc(func(ctx context.Context, q string, p []rag.Passage) (rag.Draft, error) {
			if len(p) != 1 || p[0].Locator != "02:30" {
				t.Fatal(p)
			}
			id := p[0].ID
			if mode == "forged" {
				id = "foreign"
			}
			if mode == "changed" {
				doc.Text = "changed transcript."
				if _, err := s.Ingest(ctx, "demo", []knowledge.Input{doc}); err != nil {
					t.Fatal(err)
				}
			}
			return rag.Draft{Text: "Answer", Citations: []string{id}}, nil
		})
		ans, err := limited.Ask(ctx, "demo", "transcript", 5, g)
		if mode == "good" {
			if err != nil || len(ans.Citations) != 1 || ans.Citations[0].SourceID != "note" {
				t.Fatal(ans, err)
			}
		} else if err == nil {
			t.Fatal(mode)
		}
	}
	stats, err = s.Refresh(ctx, "demo", false)
	if err != nil || stats.Reused != 1 || stats.Indexed != 1 {
		t.Fatal(stats, err)
	}
}
