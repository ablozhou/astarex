package rag

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

// BM25 is a local, disposable FTS5 index for one collection and access scope.
type BM25 struct{ Path string }

type Reference struct{ SourceID, Revision string }
type Load func(context.Context, Reference) ([]Passage, error)

type IndexStats struct {
	Indexed int `json:"indexed"`
	Removed int `json:"removed"`
	Reused  int `json:"reused"`
}

type Match struct {
	Candidate
	SourceID string
}

// IndexedRetriever can lazily read just the changed sources. The host resolves
// match IDs against current authorized content before exposing any text.
type IndexedRetriever interface {
	Search(context.Context, Request, []Reference, Load) ([]Match, error)
}

const schema = `
CREATE TABLE IF NOT EXISTS sources (id TEXT PRIMARY KEY, revision TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS refs (rowid INTEGER PRIMARY KEY, source TEXT NOT NULL, passage TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS by_source ON refs(source);
CREATE VIRTUAL TABLE IF NOT EXISTS terms USING fts5(body,content='',contentless_delete=1);
`

func (b BM25) open(ctx context.Context) (*sql.DB, error) {
	if b.Path == "" {
		return nil, errors.New("missing index path")
	}
	abs, err := filepath.Abs(b.Path)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(filepath.Dir(abs), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(abs, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	p := "/" + strings.TrimPrefix(filepath.ToSlash(abs), "/")
	u := url.URL{Scheme: "file", Path: p, RawQuery: "_pragma=busy_timeout(5000)&_pragma=temp_store(MEMORY)&_txlock=immediate"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.ExecContext(ctx, schema); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// Reconcile and rank in the same transaction so a concurrent updater cannot
// substitute an index built for a different manifest or set of grants.
func (b BM25) run(ctx context.Context, refs []Reference, load Load, force bool, match string, k int) (IndexStats, []Match, error) {
	var stats IndexStats
	db, err := b.open(ctx)
	if err != nil {
		return stats, nil, err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return stats, nil, err
	}
	defer tx.Rollback()
	if force {
		if _, err = tx.ExecContext(ctx, "DELETE FROM terms; DELETE FROM refs; DELETE FROM sources"); err != nil {
			return stats, nil, err
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT id,revision FROM sources")
	if err != nil {
		return stats, nil, err
	}
	existing := map[string]string{}
	for rows.Next() {
		var id, rev string
		if err = rows.Scan(&id, &rev); err != nil {
			rows.Close()
			return stats, nil, err
		}
		existing[id] = rev
	}
	if err = rows.Err(); err != nil {
		return stats, nil, err
	}
	var changed []Reference
	for _, r := range refs {
		if rev, ok := existing[r.SourceID]; ok && rev == r.Revision {
			delete(existing, r.SourceID)
			stats.Reused++
		} else {
			changed = append(changed, r)
		}
	}
	for id := range existing {
		for _, q := range []string{"DELETE FROM terms WHERE rowid IN (SELECT rowid FROM refs WHERE source=?)", "DELETE FROM refs WHERE source=?", "DELETE FROM sources WHERE id=?"} {
			if _, err = tx.ExecContext(ctx, q, id); err != nil {
				return stats, nil, err
			}
		}
		stats.Removed++
	}
	for _, r := range changed {
		parts, err := load(ctx, r)
		if err != nil {
			return stats, nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO sources VALUES(?,?)", r.SourceID, r.Revision); err != nil {
			return stats, nil, err
		}
		for _, p := range parts {
			res, err := tx.ExecContext(ctx, "INSERT INTO refs(source,passage) VALUES(?,?)", r.SourceID, p.ID)
			if err != nil {
				return stats, nil, err
			}
			id, err := res.LastInsertId()
			if err != nil {
				return stats, nil, err
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO terms(rowid,body) VALUES(?,?)", id, tokenize(p.Text)); err != nil {
				return stats, nil, err
			}
		}
		stats.Indexed++
	}
	var out []Match
	if match != "" {
		rows, err = tx.QueryContext(ctx, `SELECT refs.source,refs.passage,-bm25(terms)
 FROM terms JOIN refs ON refs.rowid=terms.rowid WHERE terms MATCH ?
 ORDER BY bm25(terms),refs.passage LIMIT ?`, match, k)
		if err != nil {
			return stats, nil, err
		}
		for rows.Next() {
			var m Match
			if err = rows.Scan(&m.SourceID, &m.ID, &m.Score); err != nil {
				rows.Close()
				return stats, nil, err
			}
			out = append(out, m)
		}
		if err = rows.Err(); err != nil {
			return stats, nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return IndexStats{}, nil, err
	}
	return stats, out, nil
}

func (b BM25) Refresh(ctx context.Context, refs []Reference, load Load, force bool) (IndexStats, error) {
	stats, _, err := b.run(ctx, refs, load, force, "", 0)
	return stats, err
}

func (b BM25) Search(ctx context.Context, r Request, refs []Reference, load Load) ([]Match, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	match, err := expression(r.Query)
	if err != nil {
		return nil, err
	}
	_, hits, err := b.run(ctx, refs, load, false, match, r.TopK)
	return hits, err
}
