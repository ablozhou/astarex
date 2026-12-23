package knowledge

import (
	"context"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"unicode/utf8"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/rag"
)

type Hit struct {
	rag.Passage
	URI   string  `json:"uri"`
	Score float64 `json:"score"`
}

// Split by Unicode code points but cite half-open UTF-8 byte offsets.
func split(d Document) []rag.Passage {
	const width, overlap = 480, 64
	var out []rag.Passage
	for start := 0; start < len(d.Text); {
		end := start
		for i := 0; i < width && end < len(d.Text); i++ {
			_, n := utf8.DecodeRuneInString(d.Text[end:])
			end += n
		}
		id := hash(fmt.Sprintf("%s\x00%s\x00%d:%d", d.URI, d.Revision, start, end))
		out = append(out, rag.Passage{ID: id, SourceID: d.SourceID, Revision: d.Revision, Start: start, End: end, Locator: d.Locator, Text: d.Text[start:end]})
		if end == len(d.Text) {
			break
		}
		start = end
		for i := 0; i < overlap; i++ {
			_, n := utf8.DecodeLastRuneInString(d.Text[:start])
			start -= n
		}
	}
	return out
}

func (s Service) index(c *collection) rag.BM25 {
	scope := "owner"
	if s.Authorize != nil {
		scope = "restricted:" + s.Scope
	}
	return rag.BM25{Path: filepath.Join(c.CacheDir(), "rag", hash(c.URI()), hash("fts5-v1:"+scope)+".sqlite")}
}

func (s Service) catalog(c *collection) ([]rag.Reference, rag.Load, error) {
	var refs []rag.Reference
	allowed := make(map[string]Source)
	for _, m := range s.visible(c) {
		digest, err := c.Digest("sources/" + m.SourceID)
		if err != nil || digest != m.Digest {
			return nil, nil, ErrConflict
		}
		refs = append(refs, rag.Reference{SourceID: m.SourceID, Revision: m.Revision})
		allowed[m.SourceID] = m
	}
	return refs, func(ctx context.Context, ref rag.Reference) ([]rag.Passage, error) {
		m, ok := allowed[ref.SourceID]
		if !ok || m.Revision != ref.Revision {
			return nil, auth.ErrUnauthorized
		}
		if err := s.allow(m.URI, auth.CapRead); err != nil {
			return nil, err
		}
		d, err := c.read(ctx, m)
		if err != nil {
			return nil, err
		}
		return split(d), nil
	}, nil
}

// Refresh reconciles the local index with the pinned authorized manifest.
func (s Service) Refresh(ctx context.Context, name string, force bool) (rag.IndexStats, error) {
	c, err := s.open(ctx, name, false)
	if err != nil {
		return rag.IndexStats{}, err
	}
	refs, load, err := s.catalog(c)
	if err != nil {
		return rag.IndexStats{}, err
	}
	return s.index(c).Refresh(ctx, refs, load, force)
}

func (s Service) rank(ctx context.Context, c *collection, req rag.Request, refs []rag.Reference, load rag.Load) ([]rag.Match, error) {
	if s.Retriever == nil {
		engine := s.Indexed
		if engine == nil {
			engine = s.index(c)
		}
		return engine.Search(ctx, req, slices.Clone(refs), load)
	}
	if s.Indexed != nil {
		return nil, errors.New("select one retrieval provider")
	}
	// Stateless adapters receive an explicit, bounded authorized corpus.
	ids := map[string]string{}
	total := 0
	for _, r := range refs {
		total += c.Sources[r.SourceID].Bytes
		if total > MaxBatch {
			return nil, errors.New("stateless retrieval exceeds 16 MiB of visible text")
		}
		parts, err := load(ctx, r)
		if err != nil {
			return nil, err
		}
		for _, p := range parts {
			ids[p.ID] = p.SourceID
		}
		req.Passages = append(req.Passages, parts...)
	}
	if len(req.Passages) == 0 {
		return nil, nil
	}
	ranked, err := s.Retriever.Retrieve(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(ranked) > req.TopK {
		return nil, errors.New("too many RAG candidates")
	}
	matches := make([]rag.Match, 0, len(ranked))
	for _, hit := range ranked {
		matches = append(matches, rag.Match{Candidate: hit, SourceID: ids[hit.ID]})
	}
	return matches, nil
}

// Search resolves IDs against current Fabric text, never adapter-supplied text.
func (s Service) Search(ctx context.Context, name, query string, topK int) ([]Hit, error) {
	req := rag.Request{Query: query, TopK: topK}
	if err := req.Validate(); err != nil {
		return nil, err
	}
	c, err := s.open(ctx, name, false)
	if err != nil {
		return nil, err
	}
	req.Collection = c.URI()
	refs, load, err := s.catalog(c)
	if err != nil {
		return nil, err
	}
	ranked, err := s.rank(ctx, c, req, refs, load)
	if err != nil {
		return nil, err
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if len(ranked) > topK {
		return nil, errors.New("too many RAG candidates")
	}
	hits := []Hit{}
	if len(ranked) == 0 {
		return hits, nil
	}
	current, err := s.open(ctx, name, false)
	if err != nil {
		return nil, err
	}
	allowed := map[string]bool{}
	for _, r := range refs {
		allowed[r.SourceID] = true
	}
	checked := map[string]bool{}
	byID := map[string]rag.Passage{}
	for _, candidate := range ranked {
		id := candidate.SourceID
		if !allowed[id] || math.IsNaN(candidate.Score) || math.IsInf(candidate.Score, 0) {
			return nil, errors.New("invalid RAG candidate")
		}
		m, ok := current.Sources[id]
		if !ok || m != c.Sources[id] {
			return nil, ErrConflict
		}
		if err = s.allow(m.URI, auth.CapRead); err != nil {
			return nil, err
		}
		if !checked[id] {
			d, err := current.read(ctx, m)
			if err != nil {
				return nil, err
			}
			for _, p := range split(d) {
				byID[p.ID] = p
			}
			checked[id] = true
		}
		p, ok := byID[candidate.ID]
		if !ok || p.SourceID != id {
			return nil, errors.New("invalid or duplicate RAG candidate")
		}
		delete(byID, candidate.ID)
		hits = append(hits, Hit{Passage: p, URI: m.URI, Score: candidate.Score})
	}
	return hits, nil
}
