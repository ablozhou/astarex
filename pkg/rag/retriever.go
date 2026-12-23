// Package rag defines the retrieval boundary between a trusted host and a
// ranking engine. The host owns authorization, citations and source content.
package rag

import (
	"context"
	"errors"
	"strings"
	"unicode/utf8"
)

type Passage struct {
	ID       string `json:"id"`
	SourceID string `json:"source_id"`
	Revision string `json:"revision"`
	Start    int    `json:"start"`
	End      int    `json:"end"`
	Locator  string `json:"locator,omitempty"`
	Text     string `json:"text"`
}

type Request struct {
	Collection string    `json:"collection"`
	Query      string    `json:"query"`
	TopK       int       `json:"top_k"`
	Passages   []Passage `json:"passages"`
}

func (r Request) Validate() error {
	if strings.TrimSpace(r.Query) == "" || len(r.Query) > 2048 || !utf8.ValidString(r.Query) || strings.ContainsRune(r.Query, 0) || r.TopK < 1 || r.TopK > 100 {
		return errors.New("expected a UTF-8 query of 1..2048 bytes and top_k of 1..100")
	}
	return nil
}

// Candidate order is authoritative. Scores are local to each engine.
type Candidate struct {
	ID    string  `json:"id"`
	Score float64 `json:"score"`
}

// Retriever implementations may be called concurrently. Rank only the supplied
// passages and return their IDs. Do not retain or share request data.
type Retriever interface {
	Retrieve(context.Context, Request) ([]Candidate, error)
}

type RetrieverFunc func(context.Context, Request) ([]Candidate, error)

func (f RetrieverFunc) Retrieve(ctx context.Context, r Request) ([]Candidate, error) {
	return f(ctx, r)
}
