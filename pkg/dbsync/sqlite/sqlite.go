// Package sqlite captures a self-contained snapshot of the main SQLite database.
package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"modernc.org/sqlite"
)

type Adapter struct{}

func (Adapter) Name() string { return "sqlite" }

func fileURI(name string, query string) (string, error) {
	abs, err := filepath.Abs(name)
	if err != nil {
		return "", err
	}
	p := filepath.ToSlash(abs)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p, RawQuery: query}).String(), nil
}

func (Adapter) Snapshot(ctx context.Context, src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return errors.New("sqlite: expected a non-empty database file")
	}
	source, err := fileURI(src, "mode=ro")
	if err != nil {
		return err
	}
	target, err := fileURI(dst, "mode=rwc")
	if err != nil {
		return err
	}
	db, err := sql.Open("sqlite", source)
	if err != nil {
		return err
	}
	defer db.Close()
	c, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	// Hold a consistent read transaction so writes cannot restart the copy.
	if _, err = c.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	defer c.ExecContext(context.Background(), "ROLLBACK")
	var count int
	if err = c.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&count); err != nil {
		return err
	}
	return c.Raw(func(driver any) (err error) {
		b, err := driver.(interface {
			NewBackup(string) (*sqlite.Backup, error)
		}).NewBackup(target)
		if err != nil {
			return err
		}
		defer func() { err = errors.Join(err, b.Finish()) }()
		for ctx.Err() == nil {
			more, err := b.Step(256)
			if err != nil || !more {
				return err
			}
		}
		return ctx.Err()
	})
}

// Check the standalone image without creating WAL or shared-memory sidecars.
func (Adapter) Check(ctx context.Context, name string) (int, error) {
	uri, err := fileURI(name, "mode=ro&immutable=1")
	if err != nil {
		return 0, err
	}
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var size int
	if err = db.QueryRowContext(ctx, "PRAGMA page_size").Scan(&size); err != nil {
		return 0, err
	}
	var result string
	if err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&result); err != nil {
		return 0, err
	}
	if result != "ok" {
		return 0, fmt.Errorf("sqlite: quick_check: %s", result)
	}
	return size, nil
}
