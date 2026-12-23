package fabric

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/ablozhou/astarex/pkg/data"
	"github.com/ablozhou/astarex/pkg/index"
	"github.com/ablozhou/astarex/pkg/policy"
	"github.com/ablozhou/astarex/pkg/starmap"
	"github.com/ablozhou/astarex/pkg/uri"
)

// PrefixView pins one encrypted subtree for consistent reads and guarded writes.
type PrefixView struct {
	client  *FabricClient
	prefix  *uri.Address
	manager *index.Manager
	starMap *starmap.StarMap
	root    *index.RootPointer
	tag     string
	tree    *index.MemoryTree
	group   string
}

func (c *FabricClient) PinEncryptedPrefix(ctx context.Context, raw string) (*PrefixView, error) {
	a, err := uri.Parse(raw, c.opts.URIConfig)
	if err != nil {
		return nil, err
	}
	if a.Path == "/" || a.IsPublic || a.User != c.opts.URIConfig.CurrentUser || !strings.EqualFold(a.Domain, c.opts.URIConfig.DefaultDomain) || a.Port != 0 {
		return nil, errors.New("fabric: require a private prefix in the current account")
	}
	rule := c.opts.Policy.Match(a.Path)
	if rule.Class != policy.ClassStandard && rule.Class != policy.ClassVault || rule.TTLDuration() != 0 {
		return nil, errors.New("fabric: require a durable standard or vault policy")
	}
	rule.Encryption = policy.EncryptionE2E
	m, sm, err := c.managerForAddress(ctx, a)
	if err != nil {
		return nil, err
	}
	if m.MetadataFormat != index.MetadataFormat {
		return nil, errors.New("fabric: encrypted prefix requires AXM1")
	}
	root, tag, _, tree, err := m.LoadHead(ctx)
	if err != nil {
		return nil, err
	}
	v := &PrefixView{c, a, m, sm, root, tag, tree, rule.GroupKey()}
	for p, e := range tree.Entries {
		if uri.HasPathPrefix(p, a.Path) && e.Layout != "directory" {
			if !e.Encrypted || e.ExpiresAtUnix != 0 || e.PolicyGroup != v.group || !v.compatible(p) {
				return nil, fmt.Errorf("fabric: incompatible protection at %s", p)
			}
		}
	}
	return v, nil
}

func (v *PrefixView) compatible(p string) bool {
	r := v.client.opts.Policy.Match(p)
	r.Encryption = policy.EncryptionE2E
	return r.TTLDuration() == 0 && r.GroupKey() == v.group
}

func (v *PrefixView) path(name string) (string, error) {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\\x00") {
		return "", errors.New("fabric: invalid relative object path")
	}
	return v.prefix.Join(name).Path, nil
}

// Check validates reuse against the protected index without a pool download.
func (v *PrefixView) Check(name string, content []byte) error {
	p, err := v.path(name)
	if err != nil {
		return err
	}
	e, ok := v.tree.Entries[p]
	if !ok {
		return fs.ErrNotExist
	}
	if e.Size != int64(len(content)) || e.RecordDigest != data.ComputeCID(content) {
		return index.ErrIntegrity
	}
	return nil
}

func (v *PrefixView) Open(ctx context.Context, name string) (io.ReadCloser, error) {
	p, err := v.path(name)
	if err != nil {
		return nil, err
	}
	e, ok := v.tree.Entries[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return v.client.openEntry(ctx, v.starMap, e)
}

// Publish commits relative objects only if this prefix is still unchanged.
// Other prefixes can advance independently through the index merge path.
func (v *PrefixView) Publish(ctx context.Context, objects map[string]io.Reader) error {
	return v.PublishChanges(ctx, objects, nil)
}

// URI returns the canonical account-qualified prefix of this view.
func (v *PrefixView) URI() string { return v.prefix.String() }

// CacheDir is the local, disposable cache root for this client home.
func (v *PrefixView) CacheDir() string {
	return filepath.Join(v.client.opts.Discovery.BaseDir, "cache")
}

// Digest reports the protected index digest without downloading the body.
func (v *PrefixView) Digest(name string) (string, error) {
	p, err := v.path(name)
	if err != nil {
		return "", err
	}
	e, ok := v.tree.Entries[p]
	if !ok {
		return "", fs.ErrNotExist
	}
	if e.Layout == "directory" {
		return "", ErrIsDirectory
	}
	return e.RecordDigest, nil
}

// PublishChanges atomically replaces objects and removes named files.
// A removal is never recursive and cannot escape the pinned subtree.
func (v *PrefixView) PublishChanges(ctx context.Context, objects map[string]io.Reader, remove []string) error {
	var paths []string
	for _, name := range remove {
		p, err := v.path(name)
		if err != nil {
			return err
		}
		if _, ok := objects[name]; ok {
			return errors.New("fabric: conflicting changes")
		}
		e, ok := v.tree.Entries[p]
		if !ok {
			return fs.ErrNotExist
		}
		if e.Layout == "directory" {
			return ErrIsDirectory
		}
		paths = append(paths, p)
	}
	if len(paths) > 0 && len(objects) == 0 {
		return errors.New("fabric: removal requires a replacement batch")
	}
	files := make([]BatchFile, 0, len(objects))
	for name, r := range objects {
		p, err := v.path(name)
		if err != nil {
			return err
		}
		if !v.compatible(p) {
			return fmt.Errorf("fabric: incompatible protection at %s", p)
		}
		files = append(files, BatchFile{URI: v.prefix.Join(name).String(), Content: r, Size: -1})
	}
	return v.client.putTree(ctx, files, nil, true, v, paths...)
}
