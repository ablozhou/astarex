package fabric

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/ablozhou/astarex/pkg/index"
	"github.com/ablozhou/astarex/pkg/uri"
)

var ErrNotEmpty = errors.New("fabric: directory is not empty")

// Mkdir keeps the named directory visible even when its last child is removed.
// Other ancestors remain implicit. An existing directory is a successful no-op.
func (c *FabricClient) Mkdir(ctx context.Context, rawURI string) error {
	_, err := c.changeDirectory(ctx, rawURI, "mkdir")
	return err
}

func (c *FabricClient) Rmdir(ctx context.Context, rawURI string) error {
	_, err := c.changeDirectory(ctx, rawURI, "rmdir")
	return err
}

// RmdirAll removes one non-root subtree and returns its pre-delete snapshot.
// A nonempty ID with RecoveryPendingError means the primary committed.
func (c *FabricClient) RmdirAll(ctx context.Context, rawURI string) (string, error) {
	return c.changeDirectory(ctx, rawURI, "rmdir-all")
}

func (c *FabricClient) changeDirectory(ctx context.Context, rawURI, op string) (string, error) {
	addr, err := uri.Parse(rawURI, c.opts.URIConfig)
	if err != nil {
		return "", err
	}
	p := addr.Path
	if p == "/" {
		if op != "mkdir" {
			return "", errors.New("fabric: refusing to remove account root")
		}
		return "", nil
	}
	m, sm, err := c.managerForAddress(ctx, addr)
	if err != nil {
		return "", err
	}
	if op == "mkdir" && m.MetadataFormat != index.MetadataFormat {
		return "", errors.New("fabric: explicit directories require AXM1")
	}
	root, tag, _, base, err := m.LoadHead(ctx)
	if err != nil {
		return "", err
	}
	now := time.Now()
	e, exists := base.Entries[p]
	exists = exists && !e.IsExpired(now)
	if exists && e.Layout != "directory" {
		return "", ErrNotDirectory
	}
	next := base.Clone()
	if op != "mkdir" {
		found := exists
		for child, entry := range base.Entries {
			if !strings.HasPrefix(child, p+"/") {
				continue
			}
			if !entry.IsExpired(now) {
				if op == "rmdir" {
					return "", ErrNotEmpty
				}
				found = true
			}
			delete(next.Entries, child)
		}
		if !found {
			return "", ErrNotFound
		}
		delete(next.Entries, p)
	} else {
		if exists {
			return "", nil
		}
		rule := c.opts.Policy.Match(p)
		next.Entries[p] = index.Entry{Path: p, Layout: "directory", PolicyClass: rule.Class, StarMapVersion: sm.Version, ModTimeUnix: now.Unix()}
	}
	err = m.CommitDirectory(ctx, root, tag, base, next, sm.Version, op, p)
	var pending *index.RecoveryPendingError
	if err != nil && !errors.As(err, &pending) {
		return "", err
	}
	return root.CommitID, err
}
