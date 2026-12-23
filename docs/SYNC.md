# 1. Directory and database sync

[中文](SYNC_CN.md) · [Example configuration](../examples/sync.yaml) · [Roadmap](SYNC_ROADMAP.md)

For one directory, keep using `ax push --watch --interval 10m ./notes ax://~/documents/notes` and `ax pull`. Use `ax sync` for multiple schedules, recurring downloads or a running SQLite database. Each job has one direction. A database push retains recoverable versions.

| Type | Local push source | Local pull destination | Behavior |
| --- | --- | --- | --- |
| directory | Directory | Directory | Encrypt uploads. Watch mode skips unchanged files by hash until restart. Pull downloads all files each run and replaces matching files individually. Both keep destination-only files. |
| sqlite | Existing database file | Dedicated replica directory | Upload consistent snapshots with block reuse. Pull switches CURRENT after verification and retains older images. |

## 2. Configure the writer

Use an initialized account. Save this configuration as `sync.yaml` and adjust paths relative to the configuration file. Keep live databases, replicas, keys and local Astarex pools outside ordinary directory jobs.

```yaml
jobs:
  - name: notes
    type: directory
    direction: push
    local: ./notes
    remote: ax://~/documents/notes
    interval: 10m
  - name: knowledge
    type: sqlite
    direction: push
    local: ./data/knowledge.db
    remote: ax://~/databases/knowledge
    interval: 2m
```

```sh
ax sync run --config sync.yaml --job knowledge
ax sync run --config sync.yaml
ax sync run --config sync.yaml --watch
```

The first command runs one job. The second runs all jobs concurrently once and exits nonzero if any fail. Use it with an external scheduler. The third stays in the foreground. Jobs run immediately and wait their own interval after completion. A job never overlaps itself. Failures go to stderr and retry on the next cycle. Stop with Ctrl+C and restart after configuration changes. Runtime and failed attempts increase the time between recovery points.

Watch mode requires positive intervals such as `30s`, `10m` or `1h`. Use unique names and disjoint local paths and remote prefixes within a configuration. Validation compares cleaned paths. Avoid aliases through links. Only use trusted configurations. For unattended operation, use a protected `ASTAREX_KEY_PASSWORD_FILE`. The process unlocks once. Keep pool credentials out of the job file.

## 3. Read and restore

Open the same account on the reader device. Save a separate reader configuration with a dedicated local directory.

```yaml
jobs:
  - name: knowledge-reader
    type: sqlite
    direction: pull
    local: ./replicas/knowledge
    remote: ax://~/databases/knowledge
    interval: 5m
```

Run `ax sync run --config reader.yaml --watch`. For each new connection, read the 64-character hexadecimal ID from `CURRENT` and open the adjacent `<ID>.db` in SQLite read-only mode. Leave these images unchanged. Existing connections can continue reading an older version. Run one updater per local directory.

```sh
ax ls ax://~/databases/knowledge/versions
ax sync restore ax://~/databases/knowledge ./recovered.db
ax sync restore --version <ID> ax://~/databases/knowledge ./historical.db
```

Use the ID from the job output or a manifest filename without `.json`. Restore requires an existing parent and an absent target with no WAL, SHM or journal sidecars. Windows uses a no-replace move. Other platforms require hard links. Validate the recovered database before stopping production writes and switching the application. The separate `ax restore` command restores offline account archives. `ax meta sync` publishes account metadata.

## 4. Consistency and limits

1. Use a dedicated `ax://~/` subtree per database and one writer. Require AXM1 and a uniform standard or vault policy. Public, temporary and expiring database paths are rejected. Fabric encrypts blocks, manifests and latest. The CLI uses the current local account. Sync adds no new UCAN grant flow. Keep keys and raw pools inaccessible to restricted agents.
2. The SQLite [Online Backup API](https://sqlite.org/backup.html) captures main, including committed [WAL](https://sqlite.org/wal.html) data. Attached databases, external resources and extension installation are outside the snapshot. Allow disk space for a full image and a full scan per run. The read transaction may delay checkpoints or writes. Protect local storage because temporary and downloaded images are plaintext.
3. The SHA-256 of a manifest identifies its version. It records the parent version, creation time, engine, page size, length and ordered block hashes. Blocks are 1 MiB except for a possible short tail. Only missing blocks within that prefix are uploaded. Unchanged snapshots skip publication. Reuse checks the index and size without rereading every remote block. Restore verifies the manifest, block hashes, length and SQLite `quick_check`. Exercise restores periodically and retain an independent backup.
4. Fabric pins a read view, then publishes blocks, `versions/<ID>.json` and `latest` in one prefix-guarded CAS commit. A concurrent change under the prefix fails that attempt. Watch retries with a fresh baseline. Multiple writers could still overwrite one another in successive runs. If vault recovery publication is pending after a primary commit, use the reported commit ID with [ax resume-vault](DEV_GUIDE.md).
5. Pull verifies same-offset blocks in the previous complete image before reuse. An incomplete image never becomes current. Partial downloads are discarded on retry. The 16 MiB manifest limit caps images at approximately 240 GiB. Index and memory limits can be lower. Automatic pruning, log-based point-in-time recovery and multi-writer merge are unavailable. Never delete shared blocks manually.
6. A directory job can upload a completed static vector export into a fresh dedicated prefix. See the [roadmap](SYNC_ROADMAP.md) for native LanceDB and sqlite-vec validation. Keep LanceDB off direct bucket connections and never route replication through Litestream's own backend.
