package knowledge

import (
	"context"
	"errors"
	"strings"

	"github.com/ablozhou/astarex/pkg/rag"
)

type Answer struct {
	Text      string `json:"text"`
	Citations []Hit  `json:"citations"`
}

// Ask is opt-in for trusted Go hosts. It validates references, not whether the
// generated statements logically follow from the cited passages.
func (s Service) Ask(ctx context.Context, name, query string, topK int, g rag.Generator) (Answer, error) {
	if g == nil {
		return Answer{}, errors.New("a generator is required")
	}
	hits, err := s.Search(ctx, name, query, topK)
	if err != nil {
		return Answer{}, err
	}
	if len(hits) == 0 {
		return Answer{}, ErrMissing
	}
	parts := make([]rag.Passage, 0, len(hits))
	byID := make(map[string]Hit, len(hits))
	for _, h := range hits {
		parts = append(parts, h.Passage)
		byID[h.ID] = h
	}
	draft, err := g.Generate(ctx, query, parts)
	if err != nil {
		return Answer{}, err
	}
	if err = ctx.Err(); err != nil {
		return Answer{}, err
	}
	if strings.TrimSpace(draft.Text) == "" || len(draft.Citations) == 0 {
		return Answer{}, errors.New("expected an answer with citations")
	}
	answer := Answer{Text: draft.Text}
	checked := map[string]bool{}
	for _, id := range draft.Citations {
		h, ok := byID[id]
		if !ok {
			return Answer{}, errors.New("unknown or duplicate citation")
		}
		delete(byID, id)
		if !checked[h.SourceID] {
			if _, err = s.Fetch(ctx, name, h.SourceID, h.Revision); err != nil {
				return Answer{}, err
			}
			checked[h.SourceID] = true
		}
		answer.Citations = append(answer.Citations, h)
	}
	return answer, nil
}
