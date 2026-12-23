<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# Product Requirements Document (PRD): Astarex

English · [简体中文](PRD_CN.md)

**Project Name:** Astarex  
**Tagline:** AI-Native Decentralized Storage Fabric  
**Version:** 1.1.0\
**Status:** Core storage partially implemented. Knowledge collections and long-term memory are planned.\
**Core Runtime Language:** Go (Single-Binary Cross-Platform Core)  

---

> The following sections describe product goals. New accounts encrypt index metadata by default. Content encryption is opt-in per file or directory, including `/agents`. Legacy accounts retain their policy. See [protection boundaries](KEYS.md).

## 1. Executive Summary & Product Vision

### 1.1 Vision
Data for humans and AI agents should flow like water—decoupled from any single device, operating system, cloud provider, or AI model vendor.

**Astarex** is an **AI-Native Decentralized Storage Fabric** that unifies public cloud object stores (AWS S3, Cloudflare R2, GCP GCS, Aliyun OSS), private clouds (Ceph RGW, MinIO), home/enterprise NAS, consumer cloud drives, and local disks into a single global, serverless **`ax://`** namespace. By replacing centralized metadata servers with client-side deterministic routing (**Orbit** + **StarMap**) and content-addressed immutable chunks, Astarex gives individuals and enterprises permanent data sovereignty, cross-device continuity, and zero-copy compute-to-data locality.

### 1.2 Product Boundaries: What Astarex IS vs. IS NOT

| What Astarex **IS** | What Astarex **IS NOT** |
| :--- | :--- |
| A **virtual decentralized storage fabric** (Meta-SDS) unifying heterogeneous object stores, NAS, and local disks under `ax://`. | **Not** a raw block storage system (no iSCSI, NBD, or RBD replacement; does not manage raw disk sectors). |
| A **serverless metadata & placement layer** using DNS/`.well-known` discovery, `Orbit + StarMap` routing, and CAS-versioned per-user indexes. | **Not** a blockchain, cryptocurrency, or token-incentivized storage network (zero mining, zero gas fees, zero PoRep/PoSt overhead). |
| **General-purpose knowledge and memory storage** for originals, text, vectors, provenance and revisions with scoped retrieval and restore. | Model inference, knowledge extraction, business rules and workflow orchestration are outside the storage contract. |
| A **locality-aware data plane** exposing confirmed replicas through `Locate()`. | Compute scheduling and container orchestration remain independent. |

---

## 2. Problem Statement & Core Pain Points

| Pain Point | Status Quo in Cloud & AI Storage | Astarex Breakthrough |
| :--- | :--- | :--- |
| **Cloud Lock-In & Egress Fees** | Traditional distributed storage (e.g., Ceph CRUSH) auto-rebalances data on topology changes, triggering prohibitive cross-cloud egress bills. | **Version-Pinned `Orbit + StarMap`**: Topology upgrades only affect new writes; legacy data stays in place with zero forced cross-cloud migration. |
| **Centralized Metadata Bottlenecks** | Distributed filesystems require dedicated, stateful metadata server clusters (MDS/MySQL/TiKV) that add operational cost and single points of failure. | **Serverless Per-User Sharded Index**: Each user's directory index is stored as content-addressed objects updated via native object-store CAS (`If-Match: ETag`). |
| **AI Memory & Device Silos** | Separate tool histories make it difficult to verify sources and correct outdated memories across devices. | A **unified `ax://` namespace** supports export, scoped access, restore and rebuildable vector indexes. |
| **Small-File API Cost Explosion** | AI workloads generate millions of tiny files (logs, prompts, code, RAG chunks); storing 1 file per S3 object causes massive latency and API bills. | **Adaptive 3-Tier Layout**: Tiny files (`< 16KB`) inline in index leaves; medium files (`16KB–4MB`) pack into directory-affine slabs (`16–64MB`); large files stripe in parallel. |
| **Data Gravity & Blind Compute** | Agents download gigabytes of data to central servers or mobile devices just to run a lightweight filter or query. | **First-Class `Locate()` & Pass-by-Reference**: Clients use confirmed replica locations from file metadata and dispatch `ax://` URIs + scoped tokens to nearby compute nodes. |

---

## 3. Product Objectives & Target Benchmarks

| Objective | Target Benchmark | Measurement Method |
| :--- | :--- | :--- |
| **Zero Central Metadata Cost** | `0` mandatory central metadata servers or proxy nodes | Pure client-to-storage direct HTTPS/local I/O path |
| **Small-File API Cost Reduction** | Target $\ge 99\%$ fewer cloud `PUT`s for one batch of 10,000 files of 1 KiB in one directory | Compare one `PutBatch` commit with one object PUT per file at the same replica count. Count data, index and root writes. Measure individual `Put` calls separately. |
| **Tiny-File Read Latency** | $< 1\text{ ms}$ after index page cache hit | Inline data resolved with `0` extra object-store round-trips |
| **Cross-Cloud Rebalance Egress** | `$0` involuntary migration cost on topology changes | `starmap_version` pinned per file/chunk in metadata |
| **Multi-Device Consistency** | Zero silent overwrites under concurrent edits | Object-store native CAS (`If-Match: ETag`) + conflict branching |
| **Single-Binary Footprint** | $< 30\text{ MB}$ cross-compiled Go binary (`ax`) | Linux / macOS / Windows / ARM NAS single-file release |

---

## 4. Target Personas & Deployment Profiles

1. **Personal / Hybrid Edge User (`profile: personal`)**
   * **Need:** Pool a home NAS, MacBook/PC disk, free-tier Cloudflare R2, and existing Google Drive/OneDrive into one private `ax://~/` drive shared by mobile agents, desktop apps, and a distributed personal homepage.
   * **Experience:** Zero monthly metadata server cost; end-to-end encryption for private vaults; on-demand streaming on mobile.
2. **AI Developer & Multi-Agent Builder (`profile: developer`)**
   * **Need:** Give local and cloud AI agents a shared, versioned memory and artifact store accessible via native MCP, POSIX FUSE mounts, and `Locate()` locality hints.
   * **Experience:** Mount `ax://` inside sandboxes with scoped read-only tokens; roll back `agents/` to a retained snapshot if prompt injection occurs.
3. **Managed Storage Operator (`profile: operator` — Storage MVNO)**
   * **Need:** Offer turnkey `ax://user@operator.com/` accounts to non-technical users by pooling wholesale multi-cloud capacity behind a single `.well-known/starmap.json` and unified billing.
4. **Enterprise BYOC (`profile: enterprise`)**
   * **Need:** Unify existing AWS S3, GCP GCS, and on-premise Ceph RGW without vendor lock-in, enforcing regional compliance tags, IAM/OIDC identity mapping, and zero-trust capability attenuation.

---

## 5. Core Product Concepts & End-to-End Flow

### 5.1 Key Architectural Concepts
* **`ax://` Federated URI:** Follows RFC 3986 (`ax://[user@]domain[:port]/path`) with Unix-style local shortcuts (`ax://~/` for current user, `ax://~alice/` for default-domain peer, `ax:///` for default-domain shared root).
* **`StarMap` (Immutable Topology Map):** A lightweight (few KB), cryptographically signed JSON document published at `https://<domain>/.well-known/starmap.json` (or local file) describing storage pools, regions, weights, cost tiers, and compliance tags.
* **`Orbit` (Deterministic Routing Algorithm):** A client-side hierarchical Rendezvous Hashing algorithm that maps object/chunk IDs onto physical `StarMap` targets with zero central lookups and zero forced rebalancing.
* **User Index (Sharded Merkle B-Tree / Prolly Tree):** A per-user decentralized directory tree stored as `256KB–1MB` content-addressed pages, enabling million-file scalability and delta sync.
* **`ChunkStoreSPI`:** Stores immutable objects and serves byte ranges. Index primaries additionally support atomic create-if-absent and version-checked replacement.

### 5.2 End-to-End Resolution & Data Flow

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    REQ["1. Client / Agent Request\nax://andy@abloz.com/docs/report.pdf"] --> DISCOVER["2. Domain Discovery (Cached)\nFetch https://abloz.com/.well-known/starmap.json"]
    DISCOVER --> HOME["3. Read signed account record\nResolve home_pool_id"]
    HOME --> INDEX["4. Read root and index pages\nResolve CIDs and confirmed pool IDs"]

    INDEX --> MODE{"5. Access Mode?"}
    MODE -->|"Locate() Hint\n(Compute-to-Data)"| LOC["Return Physical Cloud/Region Map\nDispatch Scoped Token to Nearby Compute"]
    MODE -->|"Inline Tiny File\n(< 16KB)"| INLINE["Return Embedded Payload Immediately\n(0 Extra Network I/O)"]
    MODE -->|"Pack / striped chunks"| POOLS["6. Resolve confirmed pools\nusing the recorded StarMap version"]

    POOLS --> IO["7. Direct Parallel HTTPS / Local I/O\n(S3 / R2 / Ceph RGW / NAS / Rclone)"]
    IO --> CRYPTO["8. Optional Client-Side Decrypt & Verify CID\nDeliver via SDK / MCP / FUSE / HTTPS Gateway"]
```

---

## 6. Core Functional Requirements

### 6.1 Federated `ax://` URI & Domain Discovery
* **FR-1.1 Standard & Shorthand Parsing:** Support full federated URIs (`ax://andy@abloz.com/path`, optional `:port` for dev/intranet), domain-only public spaces (`ax://abloz.com/public/...`), default-domain users (`ax://~andy/path`), current user (`ax://~/path`), and root shared spaces (`ax:///shared/...`).
* **FR-1.2 Zero-Center Bootstrap:** Resolve domain `StarMap` via `https://<domain>/.well-known/starmap.json` or DNS TXT (`_astarex.<domain>`), with local signature verification and offline caching. Support pure air-gapped/local mode (`default_domain = local`) without public DNS.

### 6.2 Serverless Placement (`Orbit + StarMap`) & Consistency
* **FR-2.1 Deterministic Local Routing:** Orbit selects candidate pools for new writes consistently across clients. A signed account record identifies the user's index primary.
* **FR-2.2 No-Rebalance Topology Upgrades:** Persist the write-time `starmap_version` and confirmed pool IDs. Retain referenced map versions so old data remains readable after policy or weight changes.
* **FR-2.3 Single-Primary Index CAS:** Pin each account to a `home_pool_id`. Create the root once and publish subsequent commits by CAS after their referenced objects are durable. Merge concurrent edits or preserve conflict copies. If the primary is unavailable, suspend writes and allow recovery from a complete backup. Moving the primary requires an explicit handover.
* **FR-2.4 Proximity & Lazy Geo-Migration:** Prefer lowest-latency or zero-egress replicas on read; keep data stationary during short-term travel (relying on local/edge cache) and support lazy hot-data migration when a user permanently changes `Home Region`. Changing devices or travelling changes the reader's location. A user-selected migration verifies new hot replicas before publishing their locations. Moving the account primary is a separate handover.

### 6.3 Adaptive 3-Tier Storage Layout & Content Awareness
* **FR-3.1 Size-Adaptive Placement:**
  * `< 16KB`: Inline directly inside User Index leaf pages.
  * `16KB – 4MB`: Aggregate by directory affinity into `16–64MB` immutable Pack Objects, with background compaction when tombstone ratio exceeds threshold (e.g., `> 50%`).
  * `> 4MB`: Split into `4–64MB` chunks (fixed-size for pre-compressed media/weights; optional FastCDC for mutable text/code/databases) with parallel striped transfer and `HTTP Range` reads.
* **FR-3.2 Content-Aware Compression:** Automatically skip compression for already-compressed formats (`.mp4`, `.jpg`, `.zip`, `.safetensors`) and apply fast compression (Zstd/LZ4) for text, JSON, logs, and code.

### 6.4 Declarative Storage Policies (`policy.yaml`)
* **FR-4.1 Directory-Level Policy Classes:** Support built-in and custom policies inherited by path prefix:
  * `vault`: Retain snapshots according to policy. Configure content encryption separately. A successful write requires the configured 2–3 cross-cloud copies and a recoverable snapshot on the backup pools.
  * `standard`: Content encryption is opt-in for new accounts. A durable primary commit acknowledges the write. Cold replication and tiering proceed asynchronously.
  * `public`: Plaintext (`encryption: none`) for CDN/gateway compatibility, zero-egress cloud preference.
  * `ephemeral`: One nearby replica and no cross-cloud sync. Expired entries are hidden from reads and restores. Physical cleanup runs when a maintenance client is online.

### 6.5 Northbound & Southbound Interoperability
* **FR-5.1 Northbound Access Layers:**
  * Native `ax://` Go SDK & CLI (`ax ls`, `ax stat`, `ax get`, `ax put`, `ax locate`, `ax starmap`).
  * Built-in **MCP Resource Server** (`stdio` / Streamable HTTP) for zero-code AI agent integration.
  * **OS Mounts:** Linux FUSE, macOS FileProvider / macFUSE, Windows WinFsp / Cloud Files API, and mobile File Provider (iOS) / SAF (Android).
  * **Optional S3-Compatible Gateway** for legacy analytics/AI tools (DuckDB, Spark, Ray).
* **FR-5.2 Southbound Storage Adapters (`ChunkStoreSPI`):**
  * `S3Adapter` (AWS S3, Cloudflare R2, GCS, Aliyun OSS, Ceph RGW, MinIO).
  * `LocalFSAdapter` (local disks, mounted EBS/RBD, SMB/NFS).
  * `RcloneAdapter` / WebDAV (70+ consumer cloud drives and NAS devices).
  * Support both **Chunk Pool Mode** (encrypted, content-addressed) and **Passthrough / External Mount Mode** (read existing NAS/Google Drive files in place without restructuring). A managed pool may live on a mounted volume. Existing ordinary files require an explicit import. Planned passthrough reads external files in place; reproducible snapshots across external edits require a managed copy or a retained source version.

### 6.6 Zero-Trust Permissions & POSIX Projection
* **FR-6.1 Cloud Capability Tokens:** Issue short-lived, scoped tokens (JWT / UCAN) from resource policies and verified principal identities. Authorize each storage operation. Delegation can only narrow access.
* **FR-6.2 Local Mount Projection:**
  * *Single-Identity / Sandbox Squash Mode (Default):* Project all mounted files to the mounting local `UID/GID` and dynamically synthesize POSIX `rwx` bits from token scopes (enforcing `EACCES`/`EROFS` on unauthorized writes).
  * *Multi-User Host Mode:* Map local `UID/GID` to Astarex identities via static/LDAP/OIDC mapping tables, authorizing each kernel FUSE request per caller.
* **FR-6.3 Restricted Agent Reads:** A trusted `ax mcp serve` process checks the task grant for each logical file read. Backend credentials, decryption keys and other files in the same index page or Pack stay on the trusted host.

### 6.7 Compute-to-Data Locality, Agent Memory Vault & Distributed Homepage
* **FR-7.1 `Locate()` Locality Primitive:** Report the fraction of logical bytes covered by confirmed replicas in each region. Two regions with full copies each report 100%. The scheduler checks worker connectivity separately.
* **FR-7.2 Agent Memory Vault (`agents/`):** Apply the built-in vault replication and recovery policy to agent data under `/agents`. Content encryption is configured separately. Restoring a directory publishes a new commit for that subtree only. Section 6.8 covers independently managed knowledge and memory records.
* **FR-7.3 Distributed Personal Homepage (HTTPS Edge Gateway):** Map `https://<operator>/~<user>/<path>`, `https://<user>.<operator>/<path>`, and `https://<custom-domain>/<path>` directly to `ax://<user>@<domain>/public/<path>` without dedicated web servers.

### 6.8 Knowledge Collections, Vectors and Long-Term Memory (Planned)

The [implemented subset](RAG.md) includes text collections, revision checks, incremental full-text indexing and retrieval adapters. Reuse indexes across processes. Repeated searches on unchanged collections must skip tokenization and index writes. A single source edit updates only that source. Apply removals and revocations before ranking.

Astarex offers optional collection, index and memory interfaces over `ax://` files. Each collection has an identity, scope and revision for personal, project or organizational use. Basic reads, writes and full-text search can run on LocalFS without a server, vector database or model account. Ordinary files need no registration.

* **FR-8.1 Sources and revisions.** Accept original files, UTF-8 text, structured metadata and existing `ax://` references. Preserve original formats, source IDs, source versions and import times. Update incrementally by collection and source ID. Retrying an unchanged revision must not duplicate records. Keep imported versions when an external directory becomes unavailable.

* **FR-8.2 Visibility and portability.** Support viewing, editing and exporting knowledge and memory records as Markdown or JSON. Default to configurable `knowledge/` and `memories/` roots with an optional `agents/` root for per-principal data. Keep internal manifests, segments, vectors and indexes under `.astarex/`. Hiding affects presentation only.

* **FR-8.3 Retrieval and provenance.** Provide full-text, vector and hybrid search with collection, source, tag, time and top-K constraints. Support batch upserts, nearest-neighbor queries and deletion of vectors bound to file, segment or record revisions. Text hits return excerpts, source URIs, revisions and locators that resolve to the cited version. Callers supply vectors. When compatible vectors are unavailable, hybrid search reports a full-text fallback and vector-only search explains why it cannot run.

* **FR-8.4 Long-term memory.** Write, recall, revise and forget scoped records with provenance, status, validity and revision history. Recall only authorized, active records within their validity period. Writes, activation and corrections require explicit requests. Search never creates memories. Callers define record semantics, extraction and conflict resolution.

* **FR-8.5 Permissions and privacy.** Restrict resources and actions by user, group or verified principal attributes, then narrow access per task. Authorize search, read, memory writes and restore separately. Source permissions govern counts, snippets, vectors and references. Derived files must maintain source content encryption requirements.

* **FR-8.6 Deletion and recovery.** Support collection snapshots and scoped restore. Stale indexes and caches must exclude superseded, deleted, forgotten or inaccessible content. Reindexing and collection restore must not revive forgotten memories. Report logical deletion separately from physical reclamation of historical snapshots and backups.

* **FR-8.7 Document management.** List originals, cleaned text and edits by collection. Show the indexed revision, processing status, errors and storage use. Support selecting a revision for retrieval, pausing inclusion, retrying failed batches, rebuilding indexes and exporting. Separate removal from a collection, source deletion and cache cleanup. Preview the impact of each action. See the [document management guide](KNOWLEDGE.md).

* **FR-8.8 Retrieval for RAG.** Provide built-in full-text, vector and hybrid retrieval with authorized excerpts and citations. Callers supply embeddings and generate answers. Optional external search engines can accelerate retrieval. Their unavailability must not affect source reads or writes.

* **FR-8.9 Retrieval priorities.** Distinguish file lookup, full-text and vector retrieval. Select the query mode as specified in section 6.8.2.

* **FR-8.10 Database sync.** Persist consistent snapshots to object storage for local use on other devices. Sync changed SQLite snapshot blocks or vector delta shards and deletion records. Start with one writer and multiple readers. Preserve the previous complete version through interruptions.

* **FR-8.11 Scheduled sync.** [Sync jobs](SYNC.md) cover directories and SQLite with explicit push or pull, one-shot and per-job watch intervals, failure isolation and restore by version to a new file. All remote paths go through Fabric with the current account and pool policy. Database content and manifests require encryption. Vector adapters follow the [roadmap](SYNC_ROADMAP.md).

* **FR-8.12 Model selection (planned).** Each collection may register multiple vector spaces and select its active space. The caller configures and runs the embedding model. Astarex validates writes and queries against the space definition. A model-only change preserves originals, selected text, segments and full-text indexes. Text-only collections require no model.

* **FR-8.13 Accounts and tenants (planned).** Keep one active account per personal client home. Deliver account selection separately from enterprise tenancy. Enterprise services validate the origin, tenant, principal and resource ownership per request. Sharing across users requires explicit authorization. Scope text and vector indexes, caches, pending data and restore targets consistently.

#### 6.8.1 Acceptance by priority

| Priority | Test | Expected result |
| --- | --- | --- |
| P0 | On disconnected LocalFS, import two texts twice, change one and restart the process. | Two current records remain. Unchanged text retains its segments. Full-text hits resolve to the correct source revision. |
| P0 | Write, revise and forget a memory, then restore an older collection snapshot. | Recall returns the original value, the revision, no result and no result, in order. Unrelated updates survive. |
| P0 | Select a human revision for retrieval, rerun cleaning, then remove the item from the collection. | Edits survive, the indexed revision is visible, and removal stops retrieval while keeping the original downloadable. |
| P0 | Grant two principals access to disjoint sources. Search for the same term and attempt cross-scope fetches. | Counts, titles, excerpts and citations reveal no other source. Unauthorized reads fail. |
| P1 | Write a vector for a non-text file, query neighbors and delete the file. | The query returns the authorized file revision and excludes it after deletion. |
| P1 | Switch embedding model versions, interrupt the index rebuild and resume. | Full-text search remains available. Vector versions stay separate. Hybrid hits resolve to the same source revision after rebuild. |
| P1 | Query one collection with two models of equal dimension in separate spaces. | Reject incompatible query vectors. Keep the old space active until cutover. Reuse unchanged segments and full-text indexes. |
| Enterprise | Create identically named accounts and collections in separate domains or tenants. Alternate queries, reuse caches and attempt cross-tenant restore. | Exclude unauthorized content from candidates, counts and cached results. Reject writes to another tenant's restore target. |
| P1 | Interrupt a vector batch write, evict the cache and restart. | Accepted batches resume without duplicate publication. No manifest references a partially uploaded shard. |
| P2 | Reconnect two devices after offline edits to the same memory. | Report a conflict and preserve both edits. Unresolved copies stay out of recall. |
| P2 | After the first sync, change a few pages or append a vector shard. Interrupt and resume a download. | Reuse unchanged blocks. Transfer only new or changed data and manifests. Readers retain the previous version until the verified snapshot matches the writer. |

#### 6.8.2 Full-text and vector retrieval priorities

Ordinary binary originals support storage and file lookup. Content retrieval for PDFs, images, audio and similar files uses authorized text or vector representations when available. Filename, type and time are lookup or filter fields. File format carries no relevance weight.

| Intent | Default behavior | Missing inputs or results |
| --- | --- | --- |
| Locate a file or revision | Match an explicit URI, filename or revision exactly. | Return no hit without relaxing constraints. |
| Find a term, identifier or phrase | Prefer full text. Explicit literal constraints are mandatory. | Never substitute a semantic near match. |
| Find similar material | Explicit vector mode returns top-K by similarity, including objects without text. | Explain missing or incompatible vectors. |
| General content search | When text and a compatible query vector are present, retrieve in parallel and fuse with equal weights. Text alone uses full-text search. | Report the effective mode and gaps in coverage. |

Delivery order is independent of ranking. P0 delivers file lookup and full-text search. P1 adds vector and hybrid retrieval. Hybrid results can match through both channels. Deduplicate by source revision and retain hit locations.

See [architecture sections 4.5 and 5.4](ARCHITECTURE.md#45-knowledge-and-memory-interfaces-planned).

---

## 7. Ecosystem Positioning & Comparison Matrix

| System / Project | Primary Scope | Relationship to Astarex |
| :--- | :--- | :--- |
| **Ceph** | On-premise datacenter unified storage (Block/Object/File) | **Complementary (Southbound):** Ceph RGW serves as a high-performance private cloud backend underneath Astarex's `ChunkStoreSPI`. |
| **JuiceFS / SeaweedFS** | POSIX distributed filesystems over object storage | **Differentiated:** Require centralized metadata databases (Redis/TiKV/MySQL) or master servers; Astarex eliminates central metadata via `Orbit + StarMap` and adds federated `ax://` + AI memory primitives. |
| **IPFS / Storj / Filecoin** | Web3 content-addressed / decentralized storage | **Inspired & Pragmatized:** Astarex adopts CIDs, client-side encryption, and UCAN capabilities while stripping out blockchains, tokens, and slow consensus. |
| **Compute schedulers** | Job and resource allocation | Use `Locate()` to inspect replicas and choose execution locations independently. |
| **Isolated execution environments** | Restricted tasks | Access logical files under short-lived grants. Credentials remain on the trusted host. |

---

## 8. Reference Application Use Cases

1. **Cross-Device Personal AI Memory Pod:** A developer pools a home 8TB NAS (via Tailscale), free-tier Cloudflare R2 (for `User Index` & hot files), and a 1TB OneDrive (encrypted cold Pack backups). Their MacBook, iPhone agent, and cloud coding agent all share `ax://~/agents/` with subtree rollback.
2. **Mobile Agent with Cloud Offload (Pass-by-Reference):** A user asks their mobile agent to analyze a 5GB Parquet dataset. The mobile agent never downloads the file—it passes `ax://andy@abloz.com/data/sales.parquet` plus a 10-minute read-only token to a cloud compute node located in the same AWS region via `Locate()`.
3. **Zero-Maintenance Distributed Personal Homepage:** Dragging `post.md` or `resume.pdf` into `ax://~/public/` via macOS Finder immediately updates `https://abloz.com/` globally, backed by multi-cloud redundancy and zero vendor lock-in.
4. **Enterprise Multi-Cloud AI Data Lake:** An organization unifies AWS S3, GCP GCS, and on-prem Ceph RGW under `ax://corp.com/`, running DuckDB/Ray jobs via `Locate()` and FUSE mounts without paying cross-cloud migration fees.
5. **Versioned technical collection.** A specification has several revisions. Default search returns only the current one. Authorized historical citations resolve while the cited revision is retained. Switching vector models leaves specifications and memories intact.

---

## 9. Non-Goals (v1.0) & Phased Roadmap

### 9.1 Explicit Non-Goals (v1.0)
* Native raw block storage (iSCSI / NBD / RBD) or high-IOPS OLTP database hosting.
* Cryptocurrency tokens, blockchain consensus, or decentralized bandwidth billing protocols.
* Real-time collaborative character-level document editing (e.g., Google Docs CRDTs).

### 9.2 Phased Roadmap

See the [implementation status and next steps (Chinese)](ROADMAP_CN.md) for Phase 1 completion and remaining work: password-wrapped keys, remote metadata, demand-loaded caches and offline consistency.

P0–P2 in section 6.8 apply to optional knowledge capabilities. Start with record formats, versioning, full-text search and memory management. Add vector and hybrid search next, then offline multi-device sync.

* **Phase 1 — Core Kernel & Personal Hybrid MVP (`ax` CLI + MCP):** Implement `ax://` parser, `.well-known/starmap.json` loader, `Orbit` routing, `S3Adapter` + `LocalFSAdapter`, 3-tier adaptive chunking/packing, CAS-versioned User Index, `policy.yaml` encryption/TTL, `Locate()`, and built-in MCP Server.
* **Phase 2 — Multi-Device Mounts & Rclone Bridge:** Add Linux/macOS/Windows FUSE mounts with capability-to-POSIX permission projection, `RcloneAdapter` (70+ cloud drives/NAS), Passthrough External Mounts, and the stateless HTTPS Edge Gateway for `/public/` homepages.
* **Phase 3 — Mobile SDK, Operator Mode & Enterprise Federation:** Export mobile libraries (`gomobile`) for iOS FileProvider / Android SAF, add optional lightweight index-update push notifications, S3-compatible Northbound Gateway, and multi-user OIDC/LDAP identity mapping.
