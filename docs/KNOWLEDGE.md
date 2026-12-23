# Managing documents in Astarex

English · [简体中文](KNOWLEDGE_CN.md)

## 1. Store and retrieve files today

The current CLI manages files and snapshots. This example stores an original specification and a human revision separately. You choose the directories. Uploads do not trigger parsing, cleaning or embedding.

Start in an initialized space with local files `spec.pdf` and `s42.md`. Choose a safe export destination. The following `ax get` overwrites `s42-export.md` if it exists.

```sh
ax put --encrypt ./spec.pdf ax://~/knowledge/specs/sources/s42/spec.pdf
ax ls ax://~/knowledge/specs/sources/s42/
ax stat ax://~/knowledge/specs/sources/s42/spec.pdf
ax snapshot ax://~/
ax put --encrypt ./s42.md ax://~/knowledge/specs/curated/s42.md
ax get ax://~/knowledge/specs/curated/s42.md ./s42-export.md
```

Check the original's `Encrypted` field with `ax stat`. New accounts encrypt index metadata by default. Explicitly encrypt sensitive file contents. Downloaded copies are plaintext. Keep the commit ID from `ax snapshot` for [scoped restore](DEV_GUIDE.md). Retain an independent backup.

## 2. Decide what to edit

Use [ax kb](RAG.md) for managed UTF-8 text, incremental FTS5 search, version checks and third-party providers. The table below describes the broader planned workflow for binary originals, cleaning and curation.

| Data | Suggested action | Important behavior |
| --- | --- | --- |
| `knowledge/specs/sources/s42/spec.pdf` | Retain the original and register a new revision when it changes. | Keep the original format intact and store cleaned text separately. |
| `knowledge/specs/clean/s42.md` | Review automatically cleaned text. | Processing can generate another version. Save lasting edits as human revisions. |
| `knowledge/specs/curated/s42.md` | Edit, export and select for retrieval. | Reprocessing preserves this file. Review it after the original changes. |
| `memories/`, `agents/` | View, update or export authorized records. | Manage expiration and forgetting separately. Deleting a file alone does not implement forgetting. |
| `ax://~/.astarex/` | Inspect status and usage through management interfaces. | Contains manifests, segments, vectors and indexes. Never clear the entire directory as cache. Local configuration lives separately in `~/.astarex`. |

See [architecture section 4.5.4](ARCHITECTURE.md#454-file-layout-from-source-to-vectors) for paths and retention rules for originals, extracted text, cleaned text, human revisions, segments, vectors, indexes and local scratch files. Embedding scratch stays local. Retain accepted pending batches until publication is confirmed or explicitly abandoned.

## 3. Control what is searchable (planned)

Choose a model per collection or omit it for text-only search. The caller runs the model and the collection registers its [vector space definition](ARCHITECTURE.md#452-versioned-data-contracts). Today `ax sync` handles transfers only. It accepts no model settings in `sync.yaml`. Each process uses one account from `ASTAREX_HOME`. Use separate homes, credentials and local replica paths for personal and work accounts.

1. **Include.** Choose a collection and stable source ID. Verify the original revision, processing status and access grants. Archive-only files do not need a content index.
2. **Select.** Choose an original text, cleaned version or human revision. Compare the selected and indexed revisions after edits. Display coverage during updates and exclude stale hits from current results.
3. **Find.** Fetch a known path directly. Use full text for part numbers or specific terms and vectors for related concepts. Combine rankings when both inputs exist. Binary originals such as PDFs use available text or vectors. Verify the source location using the citation.
4. **Maintain.** Inspect errors and retry failed batches. Changing the vector model requires new vectors and a corresponding index rebuild only. Include provenance and revisions in readable exports. For full recovery, also preserve durable manifests and irreplaceable vectors.

## 4. Reclaim space (planned)

| Goal | Action | Effect |
| --- | --- | --- |
| Free local space | Evict rebuildable caches and completed jobs' temporary files. | Keep pending batches, originals and durable vectors. Future queries may download indexes again. |
| Pause retrieval | Exclude an item from search. | Hits disappear while the original stays readable. |
| Repair an index | Select a collection revision and rebuild. | Preserve originals and edits. Reuse compatible durable vectors. |
| Delete a document | Review dependencies before deleting the managed original. | Current search excludes invalid references. External originals remain. Snapshots, other references and backups can still consume space. |
| Forget a memory | Mark the selected record forgotten. | Recall stops. Restoring a collection does not automatically reactivate it. |

Review usage by category and estimated reclaimable space before cleanup. Avoid deleting shards or Packs directly in a bucket. Other files or retained snapshots may still reference them.

## 5. Use a database on another device

For live SQLite, configure [database sync](SYNC.md). One writer runs `ax sync run --config sync.yaml --watch` to publish changed blocks of consistent snapshots through Fabric. Reader devices use separate pull jobs. After the first full transfer, they reuse verified blocks of the previous image and switch CURRENT after integrity checks.

Use ordinary directory jobs or `ax push --watch` only for completed, consistent exports. Copying a live `.db` can miss committed WAL transactions. Native vector shard synchronization is planned. Concurrent writers require a database service with transaction coordination or record-level commits and conflict resolution.

If SQLite holds only a rebuildable full-text index, sync the sources and manifests and rebuild locally on each device. When the database is the sole source of data, retain a recoverable consistent snapshot.

See [product requirements](PRD.md) and [architecture](ARCHITECTURE.md) for details.
