package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/knowledge"
)

type toolSpec struct {
	name, description  string
	required, optional []string
}

var knowledgeSpecs = []toolSpec{
	{"knowledge_ingest", "Add or update one UTF-8 source in an existing collection.", []string{"collection", "source_id", "text"}, []string{"locator", "expected_revision"}},
	{"knowledge_list", "List authorized sources and current revisions.", []string{"collection"}, nil},
	{"knowledge_search", "Rank authorized passages and return citations with UTF-8 byte offsets.", []string{"collection", "query"}, []string{"top_k"}},
	{"knowledge_fetch", "Read one current source. Supply revision to verify a citation.", []string{"collection", "source_id"}, []string{"revision"}},
	{"knowledge_delete", "Remove a managed source and its search entry. Requires admin.", []string{"collection", "source_id"}, []string{"expected_revision"}},
}

func knowledgeTools() []map[string]any {
	var defs []map[string]any
	for _, spec := range knowledgeSpecs {
		props := map[string]any{}
		for _, group := range [][]string{spec.required, spec.optional} {
			for _, name := range group {
				if name == "top_k" {
					props[name] = map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 5}
				} else {
					props[name] = map[string]string{"type": "string"}
				}
			}
		}
		defs = append(defs, map[string]any{"name": spec.name, "description": spec.description, "inputSchema": map[string]any{
			"type": "object", "properties": props, "required": spec.required, "additionalProperties": false,
		}})
	}
	return defs
}

func (s *Server) callKnowledge(ctx context.Context, name string, raw json.RawMessage, claims *auth.Claims) (string, error) {
	client, ok := s.Client.(*fabric.FabricClient)
	if !ok {
		return "", errors.New("knowledge unavailable")
	}
	var a struct {
		Collection string `json:"collection"`
		knowledge.Input
		Revision string `json:"revision"`
		Query    string `json:"query"`
		TopK     int    `json:"top_k"`
	}
	a.TopK = 5
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&a) != nil || dec.Decode(new(any)) != io.EOF || strings.Contains(a.Collection, "/") || a.Collection == "" || strings.HasPrefix(a.Collection, ".") {
		return "", errors.New("invalid knowledge arguments")
	}
	prefix, err := s.canonicalize("ax://~/knowledge/" + a.Collection + "/sources")
	if err != nil {
		return "", err
	}
	// A grant can cover the collection or a single source beneath it.
	allowed := auth.Authorize(claims, prefix+"/*", auth.CapRead) == nil
	for _, cap := range claims.Att {
		if strings.HasPrefix(cap.With, prefix+"/") {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", auth.ErrUnauthorized
	}
	grants, _ := json.Marshal(claims.Att)
	service := knowledge.Service{Client: client, Scope: claims.Aud + "\x00" + string(grants), Retriever: s.Retriever, Authorize: func(resource, action string) error {
		if time.Now().Unix() >= claims.Exp {
			return auth.ErrTokenExpired
		}
		if !strings.HasPrefix(resource, prefix+"/") {
			return auth.ErrUnauthorized
		}
		return auth.Authorize(claims, resource, action)
	}}
	var result any
	switch name {
	case "knowledge_ingest":
		result, err = service.Ingest(ctx, a.Collection, []knowledge.Input{a.Input})
	case "knowledge_list":
		result, err = service.List(ctx, a.Collection)
	case "knowledge_search":
		result, err = service.Search(ctx, a.Collection, a.Query, a.TopK)
	case "knowledge_fetch":
		result, err = service.Fetch(ctx, a.Collection, a.SourceID, a.Revision)
	case "knowledge_delete":
		err = service.Delete(ctx, a.Collection, a.SourceID, a.ExpectedRevision)
		result = map[string]string{"deleted": a.SourceID}
	}
	if err != nil {
		// Keep backend errors and other callers' data inside the trusted host.
		switch {
		case errors.Is(err, auth.ErrUnauthorized):
			return "", auth.ErrUnauthorized
		case errors.Is(err, knowledge.ErrConflict):
			return "", knowledge.ErrConflict
		case errors.Is(err, knowledge.ErrMissing):
			return "", knowledge.ErrMissing
		default:
			return "", errors.New("knowledge operation failed")
		}
	}
	b, err := json.Marshal(result)
	return string(b), err
}
