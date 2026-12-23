# 1. Database backup and sync roadmap

[中文](SYNC_ROADMAP_CN.md) · [Operations](SYNC.md) · [Architecture](ARCHITECTURE.md)

Use recoverability as the release criterion. Revisit a repository split after two database adapters pass independent restore tests. Astarex owns account access, authorization entry points, keys, routing, conditional publication and CLI integration. The engine handles local snapshots and abstract storage views without dependencies on knowledge collections, embedding models or agents.

| Priority | State | Scope and acceptance criteria |
| --- | --- | --- |
| P0 | Initial implementation | `ax sync run` schedules directories and SQLite once or independently, with job selection. Capture committed WAL data. Skip identical images and transfer one changed block in a single-block update. Pin reads and publish blocks and manifest together. Reject conflicts. Restore by ID and keep CURRENT unchanged on invalid input. |
| P1.1 | Validation and hardening | Exercise power loss, disk exhaustion, large databases, concurrent writes, long read transactions and real R2/Ceph on Windows, macOS and Linux. Validate FTS5 and sqlite-vec extension versions, counts and query results. Measure peak memory, write stalls, bytes transferred, recovery time and last success. |
| P1.2 | Planned | Add writer leases, local process locks, backoff, job status, verification and resumable transfers. Preview time/count retention rules. Trace blocks reachable from every retained version before reclaiming unreferenced data. Test rollback and vault recovery. |
| P1.3 | Planned | Support multi-file snapshots. Pin a local LanceDB dataset version and enumerate reachable fragments, indexes, deletion records and metadata. Publish through Fabric. Verify inserts, deletion, compaction, historical reopen and query parity. |
| P2 | Planned | Evaluate DuckDB and local WAL/LTX delta input. Validate checkpoint boundaries, sequence continuity, gap rejection and point-in-time recovery. Only Fabric writes remote data. Evaluate a separate Go module and SDK. |
| P3 | Research | Evaluate logical sync only for engines with stable record IDs and conflict semantics. Detect offline edit conflicts. Never auto-merge database binaries. |

## 2. Relationship to search

Sync P0 delivers recoverable database versions. The [knowledge roadmap](PRD.md) separately targets full-text retrieval in P0 and hybrid retrieval in P1. Uploading text or a database does not automatically segment documents, compute embeddings or create indexes. The LanceDB adapter will transfer versions. Other local engines can also provide vector search.

For "AXM1 key rotation" with mandatory AXM1, apply the literal constraint before combining text and vector ranks. For "how can I read old files after changing my password?", semantic retrieval can surface passages with different wording. Both paths share source IDs, revisions and access scope. Deduplicate by source revision and preserve passage locations. See [query routing](ARCHITECTURE.md).

Text and vector data in the same SQLite main database can share a physical snapshot. Separate SQLite and LanceDB jobs cannot guarantee a common point in time even on identical schedules. A future collection manifest will bind source revisions, text snapshot ID, vector dataset version and vector space ID. Switch the collection only after publishing and verifying all dependencies. Never pair stale vectors with new text.

## 3. Integration sequence for applications

Applications can use [MCP and Go interfaces](RAG.md) for ingestion, incremental FTS5 retrieval and citation checks. The text subset of P0 is available. Multi-draft selection, incremental metadata reads for large collections and long-term memory remain planned.

1. **P0 ingestion and fetch.** Implement collection manifests, idempotent import, text selection, versioned fetch and withdrawal. Start with UTF-8 text and caller-supplied locators. Repeated imports must preserve identity and revisions must preserve historical citations.
2. **P0 cited full-text retrieval.** Build a local text index, implement `knowledge.search` and `knowledge.fetch`, and expose scoped tools through the trusted MCP host. Test Chinese transcripts and English technical documents for term and phrase matching, authorization, exclusion after deletion and accurate page or timestamp references. The application assembles context and invokes its generation model.
3. **P1 semantic and hybrid retrieval.** Accept caller-supplied vectors. Start with exact scans for small collections and rank fusion. Measure retrieval quality, citation accuracy and latency against text-only search before adding approximate indexes or external engines. Native LanceDB sync proceeds independently.
