package rag

import "context"

// Generator is optional. Only the selected passages and question cross this
// boundary. Return passage IDs for citations, never arbitrary source URIs.
type Generator interface {
	Generate(context.Context, string, []Passage) (Draft, error)
}

type Draft struct {
	Text      string
	Citations []string
}

type GeneratorFunc func(context.Context, string, []Passage) (Draft, error)

func (f GeneratorFunc) Generate(ctx context.Context, q string, p []Passage) (Draft, error) {
	return f(ctx, q, p)
}
