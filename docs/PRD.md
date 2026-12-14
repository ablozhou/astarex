<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# Product Requirements Document (PRD): Astarex

English · [简体中文](PRD_CN.md)

**Project Name:** Astarex  
**Tagline:** AI-Native Decentralized Storage Fabric  
**Version:** 1.0.0  
**Status:** Draft / Ready for Architecture & Implementation  
**Core Runtime Language:** Go (Single-Binary Cross-Platform Core)  

---

> The following sections describe product goals. New accounts encrypt index metadata by default. Content encryption is opt-in per file or directory, including `/.agents`. Legacy accounts retain their policy. See [protection boundaries](KEYS.md).

## 1. Executive Summary & Product Vision

### 1.1 Vision
Data for humans and AI agents should flow like water—decoupled from any single device, operating system, cloud provider, or AI model vendor.

**Astarex** is an **AI-Native Decentralized Storage Fabric** that unifies public cloud object stores (AWS S3, Cloudflare R2, GCP GCS, Aliyun OSS), private clouds (Ceph RGW, MinIO), home/enterprise NAS, consumer cloud drives, and local disks into a single global, serverless **`ax://`** namespace. By replacing centralized metadata servers with client-side deterministic routing (**Orbit** + **StarMap**) and content-addressed immutable chunks, Astarex gives individuals and enterprises permanent data sovereignty, cross-device continuity, and zero-copy compute-to-data locality.

### 1.2 Product Boundaries: What Astarex IS vs. IS NOT

| What Astarex **IS** | What Astarex **IS NOT** |
| :--- | :--- |
| A **virtual decentralized storage fabric** (Meta-SDS) unifying heterogeneous object stores, NAS, and local disks under `ax://`. | **Not** a raw block storage system (no iSCSI, NBD, or RBD replacement; does not manage raw disk sectors). |
| A **serverless metadata & placement layer** using DNS/`.well-known` discovery, `Orbit + StarMap` routing, and CAS-versioned per-user indexes. | **Not** a blockchain, cryptocurrency, or token-incentivized storage network (zero mining, zero gas fees, zero PoRep/PoSt overhead). |
| A **cross-model, cross-device AI Memory Vault** and **Personal Data Pod** with snapshot rollback and scoped zero-trust access. | **Not** a heavy centralized metadata database cluster or a single-vendor cloud lock-in service. |
| A **locality-aware data plane** exposing `Locate()` hints so upper-layer compute schedulers can dispatch jobs next to data. | **Not** a compute scheduler or container orchestrator (delegates execution to systems like Octpex, Kubernetes, or Ray). |

---

## 2. Problem Statement & Core Pain Points

| Pain Point | Status Quo in Cloud & AI Storage | Astarex Breakthrough |
| :--- | :--- | :--- |
| **Cloud Lock-In & Egress Fees** | Traditional distributed storage (e.g., Ceph CRUSH) auto-rebalances data on topology changes, triggering prohibitive cross-cloud egress bills. | **Version-Pinned `Orbit + StarMap`**: Topology upgrades only affect new writes; legacy data stays in place with zero forced cross-cloud migration. |
| **Centralized Metadata Bottlenecks** | Distributed filesystems require dedicated, stateful metadata server clusters (MDS/MySQL/TiKV) that add operational cost and single points of failure. | **Serverless Per-User Sharded Index**: Each user's directory index is stored as content-addressed objects updated via native object-store CAS (`If-Match: ETag`). |
| **AI Memory & Device Silos** | ChatGPT, Claude, and local coding tools lock user memory inside proprietary silos; syncing TBs across phone, Mac, PC, and cloud is fragmented. | **Unified `ax://` Namespace & `.agents/` Vault**: One encrypted memory and skill vault accessible from mobile, desktop, and cloud agents with Git-like rollback. |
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
   * **Experience:** Mount `ax://` inside sandboxes with scoped read-only tokens; roll back `.agents/` to a retained snapshot if prompt injection occurs.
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
  * `vault`: Mandatory `e2e` encryption and permanent snapshot history. A successful write requires the configured 2–3 cross-cloud copies and a recoverable snapshot on the backup pools.
  * `standard`: `e2e` enabled by default, configurable. A durable primary commit acknowledges the write. Cold replication and tiering proceed asynchronously.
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
* **FR-6.1 Cloud Capability Tokens:** Use cryptographically signed, scoped, attenuable tokens (JWT / UCAN) as the sole source of truth for access control.
* **FR-6.2 Local Mount Projection:**
  * *Single-Identity / Sandbox Squash Mode (Default):* Project all mounted files to the mounting local `UID/GID` and dynamically synthesize POSIX `rwx` bits from token scopes (enforcing `EACCES`/`EROFS` on unauthorized writes).
  * *Multi-User Host Mode:* Map local `UID/GID` to Astarex identities via static/LDAP/OIDC mapping tables, authorizing each kernel FUSE request per caller.
* **FR-6.3 Restricted Agent Reads:** A trusted `ax mcp serve` process checks the task grant for each logical file read. Backend credentials, decryption keys and other files in the same index page or Pack stay on the trusted host.

### 6.7 Compute-to-Data Locality, Agent Memory Vault & Distributed Homepage
* **FR-7.1 `Locate()` Locality Primitive:** Report the fraction of logical bytes covered by confirmed replicas in each region. Two regions with full copies each report 100%. The scheduler checks worker connectivity separately.
* **FR-7.2 AI Agent Memory Vault (`.agents/`):** Provide structured conventions for cross-model long-term memory, vector index shards (e.g., LanceDB), distilled Dynamic MCP tools, and one-click snapshot rollback against memory poisoning. Restoring a directory publishes a new commit for that subtree and preserves current data elsewhere.
* **FR-7.3 Distributed Personal Homepage (HTTPS Edge Gateway):** Map `https://<operator>/~<user>/<path>`, `https://<user>.<operator>/<path>`, and `https://<custom-domain>/<path>` directly to `ax://<user>@<domain>/public/<path>` without dedicated web servers.

---

## 7. Ecosystem Positioning & Comparison Matrix

| System / Project | Primary Scope | Relationship to Astarex |
| :--- | :--- | :--- |
| **Ceph** | On-premise datacenter unified storage (Block/Object/File) | **Complementary (Southbound):** Ceph RGW serves as a high-performance private cloud backend underneath Astarex's `ChunkStoreSPI`. |
| **JuiceFS / SeaweedFS** | POSIX distributed filesystems over object storage | **Differentiated:** Require centralized metadata databases (Redis/TiKV/MySQL) or master servers; Astarex eliminates central metadata via `Orbit + StarMap` and adds federated `ax://` + AI memory primitives. |
| **IPFS / Storj / Filecoin** | Web3 content-addressed / decentralized storage | **Inspired & Pragmatized:** Astarex adopts CIDs, client-side encryption, and UCAN capabilities while stripping out blockchains, tokens, and slow consensus. |
| **Octpex** | Biomimetic distributed edge-cloud multi-agent fabric | **Native Integration:** Astarex acts as the durable cross-cloud data plane and long-term `.agents/` memory vault; Octpex consumes `Locate()` to schedule edge Octo-Arms next to data. |
| **Airlok** | Zero-trust multi-agent governance & sandbox airlock | **Native Integration:** Airlok mounts `ax://` paths into MicroVM sandboxes using hop-by-hop attenuated capability tokens. |

---

## 8. Reference Application Use Cases

1. **Cross-Device Personal AI Memory Pod:** A developer pools a home 8TB NAS (via Tailscale), free-tier Cloudflare R2 (for `User Index` & hot files), and a 1TB OneDrive (encrypted cold Pack backups). Their MacBook, iPhone agent, and cloud coding agent all share `ax://~/.agents/` with subtree rollback.
2. **Mobile Agent with Cloud Offload (Pass-by-Reference):** A user asks their mobile agent to analyze a 5GB Parquet dataset. The mobile agent never downloads the file—it passes `ax://andy@abloz.com/data/sales.parquet` plus a 10-minute read-only token to a cloud compute node located in the same AWS region via `Locate()`.
3. **Zero-Maintenance Distributed Personal Homepage:** Dragging `post.md` or `resume.pdf` into `ax://~/public/` via macOS Finder immediately updates `https://abloz.com/` globally, backed by multi-cloud redundancy and zero vendor lock-in.
4. **Enterprise Multi-Cloud AI Data Lake:** An organization unifies AWS S3, GCP GCS, and on-prem Ceph RGW under `ax://corp.com/`, running DuckDB/Ray jobs via `Locate()` and FUSE mounts without paying cross-cloud migration fees.

---

## 9. Non-Goals (v1.0) & Phased Roadmap

### 9.1 Explicit Non-Goals (v1.0)
* Native raw block storage (iSCSI / NBD / RBD) or high-IOPS OLTP database hosting.
* Cryptocurrency tokens, blockchain consensus, or decentralized bandwidth billing protocols.
* Real-time collaborative character-level document editing (e.g., Google Docs CRDTs).

### 9.2 Phased Roadmap

See the [implementation status and next steps (Chinese)](ROADMAP_CN.md) for Phase 1 completion and remaining work: password-wrapped keys, remote metadata, demand-loaded caches and offline consistency.
* **Phase 1 — Core Kernel & Personal Hybrid MVP (`ax` CLI + MCP):** Implement `ax://` parser, `.well-known/starmap.json` loader, `Orbit` routing, `S3Adapter` + `LocalFSAdapter`, 3-tier adaptive chunking/packing, CAS-versioned User Index, `policy.yaml` encryption/TTL, `Locate()`, and built-in MCP Server.
* **Phase 2 — Multi-Device Mounts & Rclone Bridge:** Add Linux/macOS/Windows FUSE mounts with capability-to-POSIX permission projection, `RcloneAdapter` (70+ cloud drives/NAS), Passthrough External Mounts, and the stateless HTTPS Edge Gateway for `/public/` homepages.
* **Phase 3 — Mobile SDK, Operator Mode & Enterprise Federation:** Export mobile libraries (`gomobile`) for iOS FileProvider / Android SAF, add optional lightweight index-update push notifications, S3-compatible Northbound Gateway, and multi-user OIDC/LDAP identity mapping.
