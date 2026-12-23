package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ablozhou/astarex/pkg/dbsync"
	"github.com/ablozhou/astarex/pkg/dbsync/sqlite"
	"github.com/ablozhou/astarex/pkg/fabric"
	"github.com/ablozhou/astarex/pkg/index"
	"github.com/ablozhou/astarex/pkg/uri"
)

func TestSyncSQLiteLiveWAL(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	t.Setenv("ASTAREX_HOME", filepath.Join(dir, "home"))
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(initLegacyTest(ctx, nil))
	src := filepath.Join(dir, "live #1.db")
	db, err := sql.Open("sqlite", src)
	must(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	_, err = db.Exec("PRAGMA journal_mode=WAL; PRAGMA wal_autocheckpoint=0; CREATE TABLE t(v INTEGER); INSERT INTO t VALUES(7); CREATE TABLE filler(b BLOB); INSERT INTO filler VALUES(randomblob(2400000))")
	must(err)
	if info, err := os.Stat(src + "-wal"); err != nil || info.Size() == 0 {
		t.Fatal("expected live WAL", err)
	}
	const remote = "ax://~/backups/live"
	config := filepath.Join(dir, "sync.yaml")
	must(os.Mkdir(filepath.Join(dir, "notes"), 0700))
	must(os.WriteFile(filepath.Join(dir, "notes", "a.txt"), []byte("hello"), 0600))
	must(os.WriteFile(config, []byte(`jobs:
  - name: live
    type: sqlite
    direction: push
    local: "live #1.db"
    remote: ax://~/backups/live
    interval: 10m
  - name: notes
    type: directory
    direction: push
    local: notes
    remote: ax://~/notes
    interval: 1h
`), 0600))
	must(cmdSync(ctx, []string{"run", "--config", config}))
	c, _, err := loadLocalClient()
	must(err)
	pin := func() *fabric.PrefixView { v, err := c.PinEncryptedPrefix(ctx, remote); must(err); return v }
	engine := func() dbsync.Engine { return dbsync.Engine{Store: pin(), Adapter: sqlite.Adapter{}} }
	for _, name := range []string{remote + "/latest", "ax://~/notes/a.txt"} {
		stat, err := c.Stat(ctx, name)
		must(err)
		if !stat.Encrypted {
			t.Fatal("plaintext", name)
		}
	}
	copyDir := filepath.Join(dir, "copies")
	first, err := engine().Pull(ctx, copyDir)
	must(err)
	if first.Total < 3 || first.Transferred != first.Total {
		t.Fatal(first)
	}
	same, err := engine().Push(ctx, src)
	must(err)
	if same.Version != first.Version || same.Transferred != 0 {
		t.Fatal(same)
	}
	_, err = db.Exec("UPDATE t SET v=42")
	must(err)
	second, err := engine().Push(ctx, src)
	must(err)
	if second.Version == first.Version || second.Transferred != 1 {
		t.Fatal(second)
	}
	readValue := func(name string, want int) {
		r, err := sql.Open("sqlite", name)
		must(err)
		defer r.Close()
		var value int
		must(r.QueryRow("SELECT v FROM t").Scan(&value))
		if value != want {
			t.Fatalf("got %d want %d", value, want)
		}
	}
	pulled, err := engine().Pull(ctx, copyDir)
	must(err)
	if pulled.Version != second.Version || pulled.Transferred != 1 {
		t.Fatal(pulled)
	}
	readValue(filepath.Join(copyDir, first.Version+".db"), 7)
	readValue(filepath.Join(copyDir, second.Version+".db"), 42)
	target := filepath.Join(dir, "restored.db")
	must(cmdSync(ctx, []string{"restore", "--version", first.Version, remote, target}))
	readValue(target, 7)
	if err = cmdSync(ctx, []string{"restore", remote, target}); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	// A damaged new version must never replace the previous local reference.
	_, err = db.Exec("UPDATE t SET v=88")
	must(err)
	_, err = engine().Push(ctx, src)
	must(err)
	must(c.PutEncrypted(ctx, remote+"/latest", strings.NewReader("../bad"), 6))
	if _, err = engine().Pull(ctx, copyDir); err == nil {
		t.Fatal("accepted invalid version")
	}
	raw, err := os.ReadFile(filepath.Join(copyDir, "CURRENT"))
	must(err)
	if string(raw) != second.Version {
		t.Fatal("changed CURRENT on failure")
	}
}

func TestSyncGuardedPrefix(t *testing.T) {
	ctx := t.Context()
	t.Setenv("ASTAREX_HOME", filepath.Join(t.TempDir(), "home"))
	if err := initLegacyTest(ctx, nil); err != nil {
		t.Fatal(err)
	}
	c, _, err := loadLocalClient()
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"s3://bucket/key", "ax://~/tmp/db", "ax://~/public/db", "ax://~other/db", "ax://~/"} {
		if _, err := c.PinEncryptedPrefix(ctx, bad); err == nil {
			t.Fatal(bad)
		}
	}
	v, err := c.PinEncryptedPrefix(ctx, "ax://~/db")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string) error { return v.Publish(ctx, map[string]io.Reader{name: strings.NewReader("data")}) }
	if err = write("../escape"); err == nil {
		t.Fatal("escaped prefix")
	}
	if err = c.Put(ctx, "ax://~/elsewhere", strings.NewReader("a"), 1); err != nil {
		t.Fatal(err)
	}
	if err = write("latest"); err != nil {
		t.Fatal(err)
	}
	if err = write("latest"); !errors.Is(err, index.ErrCommitConflict) {
		t.Fatal(err)
	}
}

func TestSyncJobValidation(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sync.yaml")
	const job = "  - {name: a, type: sqlite, direction: push, local: data.db, remote: ax://~/data, interval: 1m}\n"
	for _, bad := range []string{job + job, strings.Replace(job, "1m", "0s", 1), strings.Replace(job, "push", "both", 1), strings.Replace(job, "ax://~", "s3://cloud", 1), strings.Replace(job, "data.db", "s3://bucket/data", 1), strings.Replace(job, "interval", "intervaal", 1), job + "---\n{}", job + "  - {name: b, type: directory, direction: push, local: docs, remote: ax://~/data/docs, interval: 1m}\n"} {
		if err := os.WriteFile(file, []byte("jobs:\n"+bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := readSyncJobs(file, uri.DefaultConfig(), true, ""); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSyncSchedule(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	jobs := []syncJob{{Name: "slow", Interval: time.Hour}, {Name: "fast", Interval: time.Millisecond}}
	calls := make([]int, 2)
	slowStarted := make(chan struct{})
	err := runSyncJobs(ctx, jobs, true, func(ctx context.Context, j *syncJob) error {
		if j.Name == "slow" {
			calls[0]++
			close(slowStarted)
			<-ctx.Done()
			return nil
		}
		<-slowStarted
		calls[1]++
		if calls[1] == 1 {
			return errors.New("temporary failure")
		}
		cancel()
		return nil
	})
	if err != nil || calls[0] != 1 || calls[1] != 2 {
		t.Fatal(err, calls)
	}
	sentinel := errors.New("failed")
	if err = runSyncJobs(t.Context(), jobs, false, func(context.Context, *syncJob) error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatal(err)
	}
}
