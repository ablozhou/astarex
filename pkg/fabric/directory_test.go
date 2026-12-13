package fabric_test

import (
	"context"
	"errors"
	"testing"

	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/index"
)

func TestExplicitDirectory(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)
	c := env.newClient(nil)
	d := "ax:///work/empty/"
	if err := c.Mkdir(ctx, d); err != nil {
		t.Fatal(err)
	}
	snap, err := c.Snapshot(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if list, err := c.List(ctx, d); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	putText(t, c, d+"init", "user data")
	if err := c.Rmdir(ctx, d); !errors.Is(err, fabric.ErrNotEmpty) {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, "ax:///work/empty"); !errors.Is(err, fabric.ErrIsDirectory) {
		t.Fatal(err)
	}
	if list, err := c.List(ctx, "ax:///work/"); err != nil || len(list) != 1 || !list[0].IsDir {
		t.Fatal(list, err)
	}
	if err := c.Delete(ctx, d+"init"); err != nil {
		t.Fatal(err)
	}
	if st, err := env.newClient(nil).Stat(ctx, d); err != nil || !st.IsDir {
		t.Fatal(st, err)
	}
	if err := c.Rmdir(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Stat(ctx, d); !errors.Is(err, fabric.ErrNotFound) {
		t.Fatal(err)
	}
	if err := c.Rollback(ctx, d, snap); err != nil {
		t.Fatal(err)
	}
	if st, err := c.Stat(ctx, d); err != nil || !st.IsDir {
		t.Fatal(st, err)
	}
	concurrent := hooked(t, env, func() { putText(t, c, d+"note", "new") }, false)
	if err := concurrent.Rmdir(ctx, d); !errors.Is(err, index.ErrCommitConflict) {
		t.Fatal(err)
	}
	if readAll(t, c, d+"note") != "new" {
		t.Fatal("lost child")
	}
}

func TestRemoveTree(t *testing.T) {
	ctx := context.Background()
	env := setupEnv(t)
	c := env.newClient(nil)
	for _, p := range []string{"ax:///", "ax://~/docs/..", "ax://~/absent"} {
		if _, err := c.RmdirAll(ctx, p); err == nil {
			t.Fatal(p)
		}
	}
	d := "ax:///docs/"
	putText(t, c, d+"nested/a", "first")
	putText(t, c, "ax:///docs-old/a", "kept")
	if _, err := c.RmdirAll(ctx, d+"nested/a"); !errors.Is(err, fabric.ErrNotDirectory) {
		t.Fatal(err)
	}
	concurrent := hooked(t, env, func() { putText(t, c, d+"b", "second") }, false)
	if id, err := concurrent.RmdirAll(ctx, d); id != "" || !errors.Is(err, index.ErrCommitConflict) {
		t.Fatal(id, err)
	}
	if err := c.Mkdir(ctx, d+"empty"); err != nil {
		t.Fatal(err)
	}
	before, err := c.Snapshot(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.RmdirAll(ctx, d)
	if err != nil || id != before {
		t.Fatal(id, err)
	}
	if _, err := c.Stat(ctx, d); !errors.Is(err, fabric.ErrNotFound) {
		t.Fatal(err)
	}
	if readAll(t, c, "ax:///docs-old/a") != "kept" {
		t.Fatal("removed sibling")
	}
	if err = c.Rollback(ctx, d, id); err != nil {
		t.Fatal(err)
	}
	if readAll(t, c, d+"nested/a") != "first" || readAll(t, c, d+"b") != "second" {
		t.Fatal("restore incomplete")
	}
	if st, err := c.Stat(ctx, d+"empty"); err != nil || !st.IsDir {
		t.Fatal(st, err)
	}
}
