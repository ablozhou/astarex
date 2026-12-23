// Package knowledge manages small encrypted UTF-8 collections on Fabric.
package knowledge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/ablozhou/astarex/pkg/auth"
	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/rag"
)

const (
	MaxText      = 2 << 20
	MaxBatch     = 16 << 20
	maxManifest  = 4 << 20
	manifestFile = ".astarex/manifest.json"
)

var (
	ErrConflict = errors.New("knowledge: source revision changed")
	ErrInvalid  = errors.New("knowledge: invalid collection data")
	ErrMissing  = errors.New("knowledge: collection or source not found")
)

// Service is used by trusted account owners. Restricted hosts must supply
// Authorize on every request. It receives canonical source URIs and actions.
type Service struct {
	Client    *fabric.FabricClient
	Retriever rag.Retriever
	Indexed   rag.IndexedRetriever
	Scope     string
	Authorize func(string, string) error
}

type Input struct {
	SourceID         string `json:"source_id"`
	Text             string `json:"text"`
	Locator          string `json:"locator,omitempty"`
	ExpectedRevision string `json:"expected_revision,omitempty"`
}

type Source struct {
	SourceID string `json:"source_id"`
	Revision string `json:"revision"`
	Locator  string `json:"locator,omitempty"`
	Bytes    int    `json:"bytes"`
	URI      string `json:"uri"`
	Digest   string `json:"digest"`
}

type Document struct {
	Source
	Text string `json:"text"`
}

type manifest struct {
	Format     int               `json:"format"`
	Collection string            `json:"collection"`
	Sources    map[string]Source `json:"sources"`
}

type collection struct {
	*fabric.PrefixView
	manifest
}

func validName(name string) bool {
	return name != "" && len(name) <= 512 && fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, "\\:*?#") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func (s Service) allow(resource, action string) error {
	if s.Authorize != nil {
		return s.Authorize(resource, action)
	}
	return nil
}

func (s Service) open(ctx context.Context, name string, create bool) (*collection, error) {
	if !validName(name) || strings.Contains(name, "/") || strings.HasPrefix(name, ".") {
		return nil, errors.New("invalid collection name")
	}
	v, err := s.Client.PinEncryptedPrefix(ctx, "ax://~/knowledge/"+name)
	if err != nil {
		return nil, err
	}
	c := &collection{PrefixView: v}
	f, err := v.Open(ctx, manifestFile)
	if errors.Is(err, fs.ErrNotExist) {
		if !create {
			return nil, ErrMissing
		}
		c.manifest = manifest{Format: 1, Collection: v.URI(), Sources: map[string]Source{}}
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxManifest+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxManifest || json.Unmarshal(b, &c.manifest) != nil || c.Format != 1 || c.Collection != v.URI() || c.Sources == nil {
		return nil, ErrInvalid
	}
	for id, m := range c.Sources {
		if !validName(id) || m.SourceID != id || m.URI != c.sourceURI(id) || m.Bytes < 1 || m.Bytes > MaxText || len(m.Revision) != 64 || len(m.Locator) > 512 {
			return nil, ErrInvalid
		}
	}
	return c, nil
}

func (c *collection) sourceURI(id string) string { return c.URI() + "/sources/" + id }

func (c *collection) save(ctx context.Context, files map[string]io.Reader, remove ...string) error {
	b, err := json.Marshal(c.manifest)
	if err != nil {
		return err
	}
	if len(b) > maxManifest {
		return errors.New("collection manifest exceeds 4 MiB")
	}
	files[manifestFile] = bytes.NewReader(b)
	return c.PublishChanges(ctx, files, remove)
}

func (s Service) Create(ctx context.Context, name string) error {
	c, err := s.open(ctx, name, true)
	if err != nil {
		return err
	}
	if err = s.allow(c.URI(), auth.CapAdmin); err != nil {
		return err
	}
	if f, err := c.Open(ctx, manifestFile); err == nil {
		return f.Close()
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return c.save(ctx, map[string]io.Reader{})
}

func hash(text string) string {
	d := sha256.Sum256([]byte(text))
	return hex.EncodeToString(d[:])
}

func revision(locator, text string) string { return hash(locator + "\x00" + text) }

func checkInput(in Input) error {
	if !validName(in.SourceID) || strings.TrimSpace(in.Text) == "" || len(in.Text) > MaxText || !utf8.ValidString(in.Text) || strings.ContainsRune(in.Text, 0) ||
		len(in.Locator) > 512 || !utf8.ValidString(in.Locator) || strings.IndexFunc(in.Locator, unicode.IsControl) >= 0 {
		return errors.New("expected a safe source ID, non-empty UTF-8 text up to 2 MiB and an optional locator up to 512 bytes")
	}
	return nil
}

// Ingest publishes one batch and the manifest in the same guarded commit.
func (s Service) Ingest(ctx context.Context, name string, inputs []Input) ([]Source, error) {
	if len(inputs) == 0 {
		return nil, errors.New("no inputs")
	}
	c, err := s.open(ctx, name, false)
	if err != nil {
		return nil, err
	}
	updates := map[string]io.Reader{}
	seen := map[string]bool{}
	out := make([]Source, 0, len(inputs))
	size := 0
	for _, in := range inputs {
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if err = checkInput(in); err != nil {
			return nil, err
		}
		id := in.SourceID
		if seen[id] {
			return nil, errors.New("duplicate source ID")
		}
		seen[id] = true
		size += len(in.Text)
		if size > MaxBatch {
			return nil, errors.New("batch exceeds 16 MiB")
		}
		m := Source{SourceID: id, Revision: revision(in.Locator, in.Text), Locator: in.Locator, Bytes: len(in.Text), URI: c.sourceURI(id), Digest: data.ComputeCID([]byte(in.Text))}
		if err = s.allow(m.URI, auth.CapWrite); err != nil {
			return nil, err
		}
		old, exists := c.Sources[id]
		if in.ExpectedRevision != "" && in.ExpectedRevision != old.Revision {
			return nil, ErrConflict
		}
		out = append(out, m)
		key := "sources/" + id
		if exists {
			if err = c.Check(key, []byte(in.Text)); err == nil && old == m {
				continue
			}
		} else {
			// Do not silently replace a file created outside the collection API.
			if f, err := c.Open(ctx, key); err == nil {
				f.Close()
				return nil, ErrConflict
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
		c.Sources[id] = m
		updates[key] = strings.NewReader(in.Text)
	}
	if len(updates) > 0 {
		if err = c.save(ctx, updates); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (c *collection) read(ctx context.Context, m Source) (Document, error) {
	f, err := c.Open(ctx, "sources/"+m.SourceID)
	if err != nil {
		return Document{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, int64(m.Bytes)+1))
	if err != nil {
		return Document{}, err
	}
	text := string(b)
	if len(b) != m.Bytes || !utf8.Valid(b) || revision(m.Locator, text) != m.Revision {
		return Document{}, ErrConflict
	}
	return Document{Source: m, Text: text}, nil
}

func (s Service) List(ctx context.Context, name string) ([]Source, error) {
	c, err := s.open(ctx, name, false)
	if err != nil {
		return nil, err
	}
	return s.visible(c), nil
}

func (s Service) visible(c *collection) []Source {
	out := make([]Source, 0, len(c.Sources))
	for _, m := range c.Sources {
		if s.allow(m.URI, auth.CapRead) == nil {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SourceID < out[j].SourceID })
	return out
}

func (s Service) lookup(ctx context.Context, name, id, expected, action string) (*collection, Source, error) {
	if !validName(id) {
		return nil, Source{}, errors.New("invalid source ID")
	}
	c, err := s.open(ctx, name, false)
	if err != nil {
		return nil, Source{}, err
	}
	if err = s.allow(c.sourceURI(id), action); err != nil {
		return nil, Source{}, err
	}
	m, ok := c.Sources[id]
	if !ok {
		return nil, Source{}, ErrMissing
	}
	if expected != "" && expected != m.Revision {
		return nil, Source{}, ErrConflict
	}
	return c, m, nil
}

// Fetch refuses stale citations instead of substituting newer text.
func (s Service) Fetch(ctx context.Context, name, id, expected string) (Document, error) {
	c, m, err := s.lookup(ctx, name, id, expected, auth.CapRead)
	if err != nil {
		return Document{}, err
	}
	return c.read(ctx, m)
}

func (s Service) Delete(ctx context.Context, name, id, expected string) error {
	c, m, err := s.lookup(ctx, name, id, expected, auth.CapAdmin)
	if err != nil {
		return err
	}
	if _, err = c.read(ctx, m); err != nil {
		return fmt.Errorf("refusing to remove changed source: %w", err)
	}
	delete(c.Sources, id)
	return c.save(ctx, map[string]io.Reader{}, "sources/"+id)
}
