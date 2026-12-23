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

The following knowledge management features are planned. Section 1 uses existing file commands. Collection ingestion, search, rebuild and cleanup interfaces are still in design.

| Data | Suggested action | Important behavior |
| --- | --- | --- |
| `knowledge/specs/sources/s42/spec.pdf` | Retain the original and register a new revision when it changes. | Keep the original format intact and store cleaned text separately. |
| `knowledge/specs/clean/s42.md` | Review automatically cleaned text. | Processing can generate another version. Save lasting edits as human revisions. |
| `knowledge/specs/curated/s42.md` | Edit, export and select for retrieval. | Reprocessing preserves this file. Review it after the original changes. |
| `memories/`, `agents/` | View, update or export authorized records. | Manage expiration and forgetting separately. Deleting a file alone does not implement forgetting. |
| `ax://~/.astarex/` | Inspect status and usage through management interfaces. | Contains manifests, segments, vectors and indexes. Never clear the entire directory as cache. Local configuration lives separately in `~/.astarex`. |

## 3. Control what is searchable (planned)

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

**Today** you can store a complete, closed database, a consistent SQLite backup or a complete vector engine export as ordinary files. Keep live database directories outside `ax push --watch`. Copying only a live `.db` can omit committed transactions still in the WAL.

**Planned incremental sync** uses one writer and multiple readers. Start another device from a complete snapshot, then transfer only changed blocks or shards. Keep reading the previous version until the new one has downloaded and passed verification. Cloud storage retains immutable versions. Each device queries a local working copy. Concurrent writers require a database service with transaction coordination or record-level commits and conflict resolution.

If SQLite holds only a rebuildable full-text index, sync the sources and manifests and rebuild locally on each device. When the database is the sole source of data, retain a recoverable consistent snapshot.

See [product requirements](PRD.md) and [architecture](ARCHITECTURE.md) for details.
