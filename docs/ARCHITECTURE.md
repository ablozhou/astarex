<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# System Architecture & Engineering Specification: Astarex

English · [简体中文](ARCHITECTURE_CN.md)

**Project Name:** Astarex  
**Tagline:** AI-Native Decentralized Storage Fabric  
**Document Version:** 1.1.0\
**Core Runtime Language:** Go (Single-Binary Cross-Platform Core)  
**Scope:** Storage topology, protocols, placement, data contracts, Go interfaces, optional knowledge and memory modules, execution flows and repository layout.

---

## 1. High-Level System Architecture

Clients handle routing, indexing, policy and encryption. Physical backends provide object access and conditional writes where required. No central metadata server or traffic proxy is required. Optional knowledge, vector and memory modules use the same client without changing ordinary file I/O.

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    subgraph NORTH["1. Northbound Access Layer (Multi-Device & AI Interfaces)"]
        direction LR
        CLI["ax CLI & Go SDK\n(Native ax:// + Locate)"]
        KB["Optional SDK modules (planned)\nKnowledge / Vectors / Memory"]
        MCP["Built-in MCP Server\n(stdio / Streamable HTTP)"]
        MOUNT["OS Native Mounts\n(FUSE / FileProvider / WinFsp / SAF)"]
        GW["Stateless Gateways\n(HTTPS Homepage / S3 Gateway)"]
    end

    subgraph CORE["2. Astarex Virtual Storage Fabric (Single Go Binary Core)"]
        direction TB
        subgraph CTRL["Discovery, Routing & Governance Plane"]
            direction LR
            URI["ax:// URI & Domain Resolver\n(.well-known / DNS TXT)"]
            ORBIT["Orbit Placement Engine\n(Version-Pinned HRW + Locate)"]
            AUTH["Zero-Trust Auth & Policy\n(UCAN/JWT + POSIX Projection + policy.yaml)"]
        end
        subgraph DATA["Metadata & Adaptive Data Plane"]
            direction LR
            INDEX["Sharded User Index\n(Merkle Prolly Tree + Single-Primary CAS)"]
            TIER["3-Tier Adaptive Engine\n(Inline <16KB | Pack 16KB-4MB | Striped >4MB)"]
            CRYPTO["Content-Aware Pipeline\n(Zstd/LZ4 + Optional E2E AES-256-GCM + BLAKE3 CID)"]
        end
        CTRL <--> DATA
    end

    subgraph SOUTH["3. Southbound Storage Backends (ChunkStoreSPI)"]
        direction LR
        S3["S3Adapter\n(AWS S3 / R2 / GCS / OSS / Ceph RGW / MinIO)"]
        LOCAL["LocalFSAdapter\n(Local Disk / Mounted EBS / SMB / NFS)"]
        RCLONE["RcloneAdapter & Passthrough\n(70+ Cloud Drives / Home NAS via Tailscale)"]
    end

    NORTH ==> CORE
    CORE ==>|"PutChunk / GetRange / DeleteChunk / HeadChunk"| SOUTH

    style NORTH fill:none;
    style CORE fill:none,stroke-width:1.5px;
    style CTRL fill:none,stroke-dasharray: 4 4;
    style DATA fill:none,stroke-dasharray: 4 4;
    style SOUTH fill:none;
```

### Architectural Principles
1. **Serverless Metadata:** User directory trees are stored as content-addressed index pages in the user's Primary Cloud and mutated via native object-store Compare-And-Swap (`If-Match: ETag`).
2. **Immutable Chunks, Mutable Pointers:** All data chunks and pack objects are immutable and addressed by BLAKE3 Content IDs (CIDs), eliminating cross-cloud distributed locks.
3. **No Raw Block Storage:** Astarex intentionally excludes raw block protocols (iSCSI/NBD/RBD). Physical block devices are formatted with standard OS filesystems and attached via `LocalFSAdapter`.

---

## 2. Protocol Design

### 2.1 Federated `ax://` URI Grammar (RFC 3986 Compliant)

Astarex adopts an Email/SSH-style federated authority format paired with Unix-style local shorthands to eliminate ambiguity between usernames and internal hostnames:

```abnf
ax-uri      = "ax://" [ authority ] "/" path
authority   = [ userinfo "@" ] host [ ":" port ]
            / "~" [ username ]           ; Shorthand for default_domain
            / ""                         ; Triple-slash: default_domain shared root
```

| Pattern | Example | Resolution Semantics |
| :--- | :--- | :--- |
| **Full Federated** | `ax://andy@abloz.com/docs/report.pdf` | User `andy` in domain `abloz.com` (default HTTPS port `443`). |
| **Custom Port / Dev** | `ax://andy@localhost:9000/test.txt` | User `andy` on local dev or intranet gateway port `9000`. |
| **Domain Public Root** | `ax://abloz.com/public/dataset.parquet` | Public/organization shared namespace under `abloz.com`. |
| **Default-Domain Peer** | `ax://~andy/docs/report.pdf` | User `andy` in locally configured `default_domain` (e.g., `abloz.com` or `local`). |
| **Current User** | `ax://~/docs/report.pdf` | Active authenticated user's home namespace in `default_domain`. |
| **Triple-Slash Root** | `ax:///shared/team-notes.md` | Default domain's shared root (aliases to `ax://~/` in standalone mode). |

### 2.2 Zero-Center Domain Discovery Protocol

When a client encounters an unknown domain `<domain>` for the first time:
1. **Primary Lookup (HTTPS Well-Known):** `GET https://<domain>/.well-known/starmap.json` (or `http://<host>:<port>/.well-known/starmap.json` in dev/intranet mode).
2. **Fallback Lookup (DNS TXT):** Query `_astarex.<domain>` TXT record containing the canonical StarMap URL and Ed25519 root public key fingerprint (`v=ax1; pub=<base64>; map=<url>`).
3. **Verification & Caching:** The client verifies the Ed25519 signature of `starmap.json` against the pinned domain key and caches it locally (honoring `ttl_seconds` and `version`). In air-gapped/local mode (`default_domain = local`), the client loads `~/.astarex/starmap.json` directly with zero DNS queries.

### 2.3 Distributed Homepage HTTPS Edge Gateway Mapping

A stateless edge worker (e.g., Cloudflare Worker or embedded Go HTTP handler) maps standard browser requests to `ax://` public namespaces:

| Deployment Mode | Browser URL | Resolved Astarex URI | Isolation Notes |
| :--- | :--- | :--- | :--- |
| **Operator Path Mode** | `https://op.com/~andy/blog/a.html` | `ax://andy@op.com/public/blog/a.html` | Zero wildcard DNS required. |
| **Operator Subdomain Mode** | `https://andy.op.com/blog/a.html` | `ax://andy@op.com/public/blog/a.html` | **Recommended:** Isolates browser cookies/LocalStorage per user. |
| **Personal BYOD Mode** | `https://abloz.com/blog/a.html` | `ax://andy@abloz.com/public/blog/a.html` | Gateway binds default user `andy` to root domain. |

### 2.4 Zero-Trust Capability Token Protocol (UCAN / Scoped JWT)

Trusted hosts verify signed capabilities. Each delegation can only narrow the resources, actions and validity period of its parent.
* **Claims:** `iss` (issuer DID/user), `aud` (delegatee agent/device), `exp` (short TTL), `prf` (parent token chain), and `att` (attenuated capabilities, e.g., `[{"with": "ax://andy@abloz.com/docs/*", "can": "ax/read"}]`).
* **Offline Verification:** Any client, FUSE daemon, or edge gateway verifies the signature chain locally without contacting a central IAM server.

---

## 3. Core Algorithms & Storage Engine

### 3.1 `Orbit` Placement Algorithm & `StarMap` Topology

For placement steps, a reproducible two-chunk example and cross-device reads, see [Orbit placement and distributed addressing](ORBIT.md).

To avoid Ceph CRUSH's involuntary cross-cloud rebalancing (and prohibitive egress bills), **Orbit** combines **Hierarchical Rendezvous Hashing (HRW)** with **Version-Pinned Topology**:

* **Deterministic Scoring Function:** For any key $k$ (e.g., `"andy/index"` or a chunk CID) and candidate storage pool $b$ with positive weight $w_b$ in `StarMap[v]`:
  $$h(k, b) = \frac{\text{uint64}(\text{BLAKE3}(k \parallel \text{":"} \parallel b.\text{id}))}{2^{64}}$$
  $$\text{Score}(k, b) = \frac{w_b}{-\ln(h(k, b))}$$
* **Failure-Domain Selection:** Orbit filters candidate pools by policy constraints (e.g., `compliance`, `tier`, `exclude_ephemeral`), sorts pools by descending $\text{Score}(k, b)$, and selects the top $N$ pools belonging to distinct `provider` failure domains (when `cross_cloud: true`).
* **Version pinning:** References to data, Packs and index pages carry the CID, write-time `starmap_version` and confirmed `pool_ids`. Read from those pools. Keep signed maps at `starmaps/<version>.json` relative to the bootstrap file while any live commit or retained snapshot references them. Pool IDs are never reassigned.

#### Canonical `StarMap` Contract (`starmap.json`)
```json
{
  "domain": "abloz.com",
  "version": 3,
  "updated_at": "2026-12-08T00:00:00Z",
  "public_key": "ed25519:MCowBQYDK2VwAyEA...",
  "pools": [
    {
      "id": "r2-global-hot",
      "provider": "cloudflare-r2",
      "region": "wnam",
      "endpoint": "https://<account>.r2.cloudflarestorage.com/ax-hot",
      "adapter": "s3",
      "weight": 100,
      "tier": "zero-egress",
      "roles": ["index", "hot", "public"],
      "ephemeral": false
    },
    {
      "id": "home-nas-synology",
      "provider": "private-nas",
      "region": "ca-west-home",
      "endpoint": "https://nas.tailnet.ts.net:9000/ax-chunks",
      "adapter": "s3",
      "weight": 200,
      "tier": "private",
      "roles": ["hot", "cold"],
      "ephemeral": false
    },
    {
      "id": "onedrive-cold-archive",
      "provider": "microsoft-onedrive",
      "region": "global",
      "endpoint": "rclone://onedrive-personal/astarex-packs",
      "adapter": "rclone",
      "weight": 50,
      "tier": "cold-archive",
      "roles": ["cold"],
      "ephemeral": false
    }
  ],
  "signature": "ed25519:sig_hex..."
}
```

### 3.2 Sharded User Index & Single-Primary CAS

**Current format.** New signed account records specify `metadata_format=AXM1`. The `root.json` and recovery keys retain the `.json` suffix but contain AXM1 and AXR1 binary ciphertext respectively. New roots, commits, manifests and pages are encrypted. Metadata CIDs hash ciphertext. CAS uses backend ETags. File contents default to unencrypted. Nonempty plaintext small files use Packs. Vault replication is independent of content encryption. Legacy accounts retain the original index format. See [keys and cloud access](KEYS.md).

Asynchronous cold replication, primary migration and physical reclamation below are design targets. LocalFS requires a local filesystem supporting file locks and atomic replacement. All writers must use the updated lock protocol. Avoid unverified shared mounts for multi-writer primaries.

To scale to millions of files without downloading a monolithic index on mobile devices:
* **Data Structure:** A **Sharded Merkle Prolly Tree** (Content-Addressed B-Tree) split into immutable `256KB–1MB` index pages. Each page is stored as a normal chunk addressed by its BLAKE3 CID.
* **Account home:** At provisioning, choose an `index` pool once and publish a domain-signed `{user_hash, home_pool_id, epoch, starmap_version, recovery_pool_ids}` at `/.well-known/astarex/accounts/<user_hash>.json` over HTTP, or `accounts/<user_hash>.json` under the local domain directory. Compute `user_hash` as lowercase hex BLAKE3 of the canonical account name in UTF-8 within its domain. New devices resolve this record before reading `index/<user_hash>/root.json`. Only provisioning may create the initial root. An absent or unreachable root pauses writes.
* **Commit:** The mutable root names an immutable commit (tree reference and parent commit) and carries the home epoch. Create the root with `PutIfAbsent`. For updates, persist new objects, index pages and the commit at the required replica count, then use `PutIfMatch` on the observed root version. On conflict, merge both trees against their common base, preserve conflicting edits, persist the merged pages and commit, and retry CAS. After an ambiguous response, check the commit ID against the current history before retrying.
* **Snapshot restore:** Creating a snapshot pins its immutable commit ID as `snapshotID`. `Rollback(prefix, snapshotID)` restores that prefix into the current tree, rebuilds affected pages and publishes a new commit by CAS. Retry against the latest root if only other paths changed. Report a conflict if the target changed concurrently. Restoring `agents/` preserves newer `/docs/` edits.
* **Replica acknowledgement:** `standard` acknowledges the primary commit and queues cold replication. Once a new replica is verified, a subsequent CAS commit adds its pool ID. For `vault`, keep an independently readable copy of the protected subtree and its metadata in each configured failure domain. After primary CAS, publish an immutable recovery record on every configured backup before acknowledging success. Resume interrupted publication by commit ID. Each recovery pool in the account record uses `index/<user_hash>/recovery/<generation>-<commit_id>.json`. Recovery selects the highest complete generation; the root generation increases on every CAS and survives handover.
* **Primary handover:** Pause writers, atomically fence the old root by CAS, copy and verify its final commit on the destination, then publish the signed account record with a higher epoch. Writers refresh discovery on a fenced root or epoch mismatch. Keep the old root fenced. If it cannot be fenced, recovery is read-only.

### 3.3 3-Tier Adaptive File Layout & Declarative Policy

| File Size | Layout Strategy | Metadata Representation | Compression & Chunking |
| :--- | :--- | :--- | :--- |
| **Tiny (`< 16KB`)** | **Inline** inside Index Leaf | `inline_bytes` (base64/binary) | Zstd if compressible; `0` extra cloud I/O on read. |
| **Small–Medium (`16KB–4MB`)** | **Directory-Affine Pack** (`16–64MB`) | Pack reference, stored offset and length, logical length, record digest | Compress each file record independently; if encrypted, give each record its own nonce and authentication tag. Verify the fetched record before returning a logical byte range. |
| **Large (`> 4MB`)** | **Parallel Striped Chunks** (`4–64MB`) | `ChunkManifest` (`[]ChunkRef`) | Fixed-size + skip compression for `.mp4/.jpg/.zip/.safetensors`; optional FastCDC + Zstd for mutable text/code/DBs. |

Group inline pages and Packs by replication, encryption and retention policy so a `vault` backup does not copy `ephemeral` content.

Compaction above 50% dead space writes a new Pack and commits its references. For v1, run physical collection in an exclusive maintenance window covering all writers to the affected pools, including replication. Defer deletion if exclusivity cannot be established. Mark objects reachable from current trees, retained snapshots and backup recovery records, and protect pending commits and replication work. Delete only unreferenced objects after that check. TTL controls logical visibility immediately, including on restore; cleanup can wait until a client is online.

---

## 4. Interface Design (Go Core SPIs & Northbound APIs)

### 4.1 Southbound Storage Interface (`pkg/store/spi.go`)
```go
package store

import (
	"context"
	"io"
)

type ChunkMeta struct {
	CID  string
	Size int64
	ETag string
}

// ChunkStoreSPI stores immutable objects. Index primaries also implement RootStore.
type ChunkStoreSPI interface {
	PutChunk(ctx context.Context, key string, r io.Reader, size int64) (etag string, err error)
	GetChunk(ctx context.Context, key string) (io.ReadCloser, ChunkMeta, error)
	GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	DeleteChunk(ctx context.Context, key string) error
	HeadChunk(ctx context.Context, key string) (ChunkMeta, error)
}

type RootStore interface {
	ChunkStoreSPI
	PutIfAbsent(ctx context.Context, key string, r io.Reader, size int64) (etag string, err error)
	PutIfMatch(ctx context.Context, key string, expectedETag string, r io.Reader, size int64) (etag string, err error)
}
```

| Backend | Data / cold storage | Index primary |
| --- | --- | --- |
| S3-compatible | Immutable objects and byte ranges | Enable after verifying atomic conditional create/update and strong reads on that endpoint. |
| LocalFS, including mounted volumes | Files and range reads | Enable only with durable replacement and conditional updates serialized across all writers on that volume. |
| Rclone / WebDAV | Cold storage; range reads depend on the remote | Data-only by default. |

Recovery pools must also support listing published recovery records by account prefix.


### 4.2 Orbit Placement & Locality Interface (`pkg/orbit/router.go`)
```go
package orbit

import "github.com/ablozhou/astarex/pkg/starmap"

type PlacementPolicy struct {
	Replicas       int
	CrossCloud     bool
	RequiredRoles  []string // e.g., ["index"], ["hot"], ["cold"]
	PreferredTier  string   // e.g., "zero-egress"
	ComplianceZone string
}

type LocationHint struct {
	URI             string             `json:"uri"`
	StarMapVersion  int                `json:"starmap_version"`
	PrimaryProvider string             `json:"primary_provider"`
	PrimaryRegion   string             `json:"primary_region"`
	Distribution    map[string]float64 `json:"distribution"` // e.g., {"aws:us-west-2": 0.85, "private-nas:ca-west": 0.15}
}

type Router interface {
	SelectPools(key string, sm *starmap.StarMap, policy PlacementPolicy) ([]starmap.Pool, error)
	Locate(uri string) (*LocationHint, error)
}
```

`Distribution` counts distinct logical bytes with a confirmed copy in each provider/region divided by logical size (empty map for zero bytes). Full replicas in two regions each yield `1.0`. The scheduler checks worker reachability separately.

### 4.3 Northbound Fabric Client (`pkg/fabric/client.go`)
```go
package fabric

import (
	"context"
	"io"
	"github.com/ablozhou/astarex/pkg/orbit"
)

type StatInfo struct {
	URI            string
	Size           int64
	IsDir          bool
	Layout         string // "inline" | "packed" | "striped" | "passthrough"
	Encrypted      bool
	StarMapVersion int
	ModTimeUnix    int64
}

type BatchFile struct {
	URI     string
	Content io.Reader
	Size    int64
}

type Client interface {
	Stat(ctx context.Context, uri string) (*StatInfo, error)
	List(ctx context.Context, uri string) ([]StatInfo, error)
	Open(ctx context.Context, uri string) (io.ReadSeekCloser, error)
	Put(ctx context.Context, uri string, r io.Reader, size int64) error
	PutBatch(ctx context.Context, files []BatchFile) error // One account, one atomic root commit.
	Delete(ctx context.Context, uri string) error
	Locate(ctx context.Context, uri string) (*orbit.LocationHint, error)
	Snapshot(ctx context.Context, uri string) (snapshotID string, err error) // Pin the current account commit.
	Rollback(ctx context.Context, uriPrefix string, snapshotID string) error
}
```

### 4.4 Built-in MCP Resource & Tool Surface

The current server registers tools only. A trusted host binds the account to a root issuer and a final audience. HTTP tools authenticate each call independently. Default stdio tokens never authorize HTTP calls.
The `ax mcp serve` command exposes standardized Model Context Protocol tools over `stdio` or Streamable HTTP:
* `ax_read(uri, offset?, length?)` — Check task expiry, read permission and canonical URI on each call. Bound the result to the requested logical file, including for inline and packed files.
* `ax_write(uri, content)` — Write/update file with automatic policy enforcement.
* `ax_list(uri)` — Requires directory-list permission and returns authorized entries only.
* `ax_locate(uri)` — Return `LocationHint` JSON for compute-to-data scheduling.
* `ax_snapshot_rollback(uri_prefix, snapshot_id)` — Roll back `agents/` memory state.

For restricted agents, a trusted `ax mcp serve` process holds backend credentials and decryption keys and enforces each operation in the shared fabric access layer. A trusted desktop launcher can bind a task grant to a `stdio` subprocess. For an agent executing code inside a MicroVM, run the server outside the VM and authenticate Streamable HTTP requests with a short-lived token issued for that server. Bind the verified caller to the task grant. Only the requested file bytes cross into the sandbox; credentials and decrypted pages/Packs stay on the trusted host.

### 4.5 Knowledge and Memory Interfaces (Planned)

The [implemented subset](RAG.md) covers UTF-8 collections, scoped MCP tools, persistent local FTS5 retrieval, pluggable ranking and optional host-supplied generation. The following sections describe the target contracts in [PRD section 6.8](PRD.md#68-knowledge-collections-vectors-and-long-term-memory-planned). The initial implementation stores the encrypted manifest beside the sources under the collection's `.astarex/` for a single guarded prefix commit. It derives passage boundaries locally. Vector and memory interfaces remain planned.

The default `rag.IndexedRetriever` reconciles allowed source IDs and revisions in one SQLite transaction. Only changes invoke the passage loader. A query against an unchanged index performs no indexing writes. Search verifies candidate passage IDs against the current Fabric revision and authorization. The separate stateless `rag.Retriever` interface is opt-in and sends the complete allowed corpus per query. A trusted Go caller may provide `rag.Generator` to produce answers with validated citations.

#### 4.5.1 Namespace and data ownership

| Setting | Default logical root | Contents and maintenance |
| --- | --- | --- |
| `knowledge.root` | `ax://~/knowledge/` | Originals, normalized text and editable records by collection. Existing managed files can be referenced by version. |
| `memory.root` | `ax://~/memories/` | Exportable memory records and revisions by scope. |
| `agents.root` | `ax://~/agents/` | Optional per-principal subtrees using the same collection and record contracts. |
| `internal.root` | `ax://~/.astarex/` | Durable manifests, source mappings, forget markers and retained vectors stored separately from rebuildable segments and indexes. |

These proposed logical roots are separate from the local configuration directory `~/.astarex`. Canonicalize paths, reject overlaps and exclude internal data from recursive imports. The built-in `vault` policy applies to `/agents`. A custom root requires its own explicit policy. Deny restricted principals direct access to the internal root. Device caches stay local. Eviction must preserve durable records, pending writes and recovery manifests.

**Current client.** Multiple OS users can share one installed `ax` binary. Each invocation loads one default domain, current account and master key from one `ASTAREX_HOME` (default `~/.astarex`). All jobs within one `ax sync run` process use that account. Personal and work accounts can run in separate processes with private homes and credentials. The environment variable selects a directory. OS permissions govern access to it. The current client has no per-request tenant selection.

**Domains, tenants and users (planned).** Identify a personal collection by `(origin, owner, collection_id)`. Use the canonical Fabric domain and explicit port for `origin` and the canonical resource account for `owner`. Enterprise services extend this to `(origin, tenant_id, owner, collection_id)`. One domain may host multiple organizations and a principal may join several. Team collections use a team owner ID and remain shared across readers. Verify membership in the active tenant and access to the resource. Bind distinct keys, storage roots and client contexts. Never change process-wide `ASTAREX_HOME` to switch request identities.

The trusted host expands `ax://~/`, resolves ownership and selects permitted shards using the authenticated caller and grants. Shared reads retain the owner's namespace. Tenant IDs, usernames, collection names and vector space IDs in requests never grant access.

Separate local database directories by origin and owner by default. Bind text indexes, vector tables, caches, pending batches and restore targets to that identity. Further separate vector indexes by collection, protection boundary and vector space. Shared engines must restrict candidates before Top-K selection. Use separate partitions if they cannot enforce this. Recheck access when fetching content and returning hits. Never reuse decrypted query results across accounts.

`user_hash` covers only the canonical account name. When domains with identically named accounts share infrastructure, give each domain a separate bucket or storage root to avoid collisions under the existing `index/<user_hash>/` path. A domain column in a vector table cannot prevent storage root collisions.

#### 4.5.2 Versioned data contracts

| Object | Key fields | Constraints |
| --- | --- | --- |
| Collection manifest | `schema_version, origin, tenant_id, owner, collection_id, revision, scope, entries, vector_spaces, active_vector_space, index_refs` | Omit the tenant in personal mode and require a verified tenant in enterprise mode. Validate origin, owner and collection identity. Track active record revisions, vector space definitions and index references. Reject writes on unknown major versions. |
| Source | `source_id, source_uri, source_version, text_uri, revision, tags, imported_at` | Keep stable identity separate from content version. Import external originals or pin a readable historical version. Never redirect a broken citation to the latest revision. |
| Text segment | `segment_id, source_id, revision, splitter_version, start, end, locator` | Use UTF-8 byte offsets `[start,end)` on character boundaries in normalized text. Optional locators include pages, paragraphs or time ranges. Logical segments are independent of physical Chunks and Packs. |
| Vector | `vector_id, target_ref, vector_space_id, vector_ref` | Bind `target_ref` to a specific file, segment or record revision. Validate input against the immutable space definition in the manifest. Reject unknown spaces, mismatched dimensions and non-finite values. |
| Memory | `memory_id, scope, revision, value, source_refs, state, valid_from, expires_at, supersedes` | Allow standalone records and multiple sources. Recall only valid `active` revisions. Preserve supersession history. Forget markers retain only the information needed to suppress older revisions. |

Treat text, the only copy of a caller-supplied vector, manifests and memory records as durable data. Inverted and nearest-neighbor indexes can be rebuilt from retained inputs. If vectors were discarded, callers must resupply them before a rebuild. Persist indexes as immutable shards and manifests. Keep live database files and locks local.

**Per-collection embedding configuration (planned).** This illustrative collection manifest fragment uses an example model ID. The transfer scheduler does not read these fields from `sync.yaml`.

```yaml
collection_id: specs
active_vector_space: v1
vector_spaces:
  v1:
    model_id: example/multilingual
    model_version: "2026-01"
    dimensions: 768
    metric: cosine
    normalization: l2
```

Text-only collections can omit vector settings. The caller configures the runtime, endpoint and credentials, generating document vectors and compatible query vectors. Only reproducible space definitions belong in the manifest. Writes and queries supply a `vector_space_id`. Check the model, revision, dimensions, metric and normalization. Equal dimensions do not establish compatibility across models. If a model uses different document and query encoders, pin their pairing in the same space definition.

Register a new space when changing models. Build its vectors alongside the existing space over the same active inputs and check coverage before switching `active_vector_space` through a conditional manifest commit. Keep the old space active until success. When only the database engine changes, retained compatible vectors can rebuild the index directly.

#### 4.5.3 Operations and results

| Logical operation | Semantics |
| --- | --- |
| `knowledge.ingest / update / delete` | Write or remove records by collection and source ID. Return the revision and commit ID. Mutations carry `expected_revision` and a `request_id` for idempotent retries. |
| `knowledge.search / fetch` | Accept text, a query vector or both, filters and `top_k`. Return the effective mode, index version, coverage and hits. Each hit includes source, revision, locator, score and an authorized excerpt. Reauthorize every fetch by reference. |
| `knowledge.status / select / exclude / rebuild / export` | Inspect progress and usage, choose a revision, exclude records, rebuild derivatives or export authorized files. Check write access by target revision. Rebuilds preserve originals. |
| `vector.upsert / search / delete` | Batch write, query nearest neighbors or delete within a collection and vector space. Return target references with distance or similarity. Exclude invalid targets. Non-text objects need no placeholder text segments. |
| `memory.remember / recall / update / forget` | Create, query, conditionally revise or mark records forgotten within an authorized scope. Repeated forget requests are idempotent. A scope name conveys no permissions. |
| `knowledge.snapshot / rollback` | Pin the account commit and collection ID. Restore only the target collection's records and required references. Preserve other collections, current grants and forget markers. |

#### 4.5.4 File layout from source to vectors

These proposed logical paths are relative to `ax://~/`. For collection `specs` and source `s42`, let `K` stand for `knowledge/specs` and `I` for `.astarex/collections/specs`. Account commits pin file versions. The paths below are independent of backend object keys.

| Data | Example path | Persistence and cleanup |
| --- | --- | --- |
| Original | `K/sources/s42/spec.pdf` | Preserve the original bytes and format or reference a retained version of an existing managed file. Cleaning, editing and splitting leave the original intact. |
| Extracted intermediate | `I/extracted/s42/r3.txt` | Process locally by default. Retain this version only for expensive or irreproducible extraction or audit requirements. |
| Automatically cleaned text and location map | `K/clean/s42.md`, `I/maps/s42/r3.json` | Persist normalized input by default. Track original revision, processor version and parameter digest. Map text ranges to original locations such as pages. Without a mapping, cite only the normalized text. |
| Human revision | `K/curated/s42.md` | Persist separately. Cleaning jobs must never overwrite edits. The manifest selects the input and revision for splitting. Flag revisions for review when the original changes. |
| Text segments | `I/segments/g7/0001.jsonl` | One row per segment with ID, input revision, splitter version, byte range and location reference. Read text by range by default or optionally embed excerpts. One file suffices for a small collection. |
| Final vectors | `I/vectors/v1/g7/0001.f32`, `0001.ids` | Store contiguous little-endian float32 rows for one vector space with matching target IDs. Validate row counts, dimensions and byte lengths before publishing both under one manifest. Persist by default to rebuild nearest-neighbor indexes. |
| Search indexes | `I/indexes/g7/text/0001.idx`, `I/indexes/g7/v1/0001.idx` | Build text and optional nearest-neighbor indexes independently. Cache locally or sync immutable shards. Exact vector scans need no extra nearest-neighbor index. |
| Manifests and deletions | `I/manifests/g7.json`, `I/deletions/g7.jsonl` | Persist input versions, shard references, counts, checksums and invalidated IDs. The current account commit selects the active manifest. Store memory forget markers separately in `.astarex/forget/specs/` outside collection rollback. |

The source revision `r3`, collection generation `g7` and vector space ID `v1` change independently. New manifests can reuse unchanged shards. Changing only the embedding model preserves originals, cleaned text, segments and the full-text index. Text or splitter changes invalidate affected segments and vectors. Retained snapshots may still reference previous versions.

**Local workspace.** Resolve the paths below under private device storage at `<origin_id>/<owner_id>/`, or a separate enterprise root at `<origin_id>/<tenant_id>/<owner_id>/`. Use filesystem-safe identifiers. These paths reside outside `ax://`. Exclude them from directory imports, remote sync and snapshots.

| Relative path | Purpose | Eviction |
| --- | --- | --- |
| `tmp/<job_id>/` | Parser scratch, embedding batch inputs, unverified responses and sorting runs. Prefer memory. | Clean up after success or cancellation. After a crash, remove only inactive files no longer required for resumption. |
| `pending/<job_id>/` | Accepted vector batches, request IDs, input revisions and progress required for durable retries. | Persist before acknowledging acceptance. On restart, reconcile published commits and resume. Remove only after commit and required replica confirmation or explicit abandonment. Exclude from cache eviction. |
| `cache/<collection>/<generation>/` | Read-only shards and indexes that can be fetched or rebuilt, partitioned by protection boundary and vector space. | Evict by capacity. Recheck revisions, access and expiration on reads. |

Protect temporary and pending files according to source sensitivity. Restrict local access and encrypt according to policy. Log only job IDs, counts and error codes. Generate vectors only in an authorized processing environment. Astarex never automatically uploads text to embedding services.

#### 4.5.5 Retrieval engine and object storage

Astarex provides retrieval for retrieval-augmented generation (RAG), returning context with versioned citations. Start with an embedded inverted index and BM25 ranking. Add exact scans over authorized vectors, using normalized dot products for cosine similarity and rejecting zero-norm inputs. Fuse hybrid results as in section 5.4. Callers handle embedding, prompt assembly and answer generation.

| Layer | Boundaries | Purpose |
| --- | --- | --- |
| Text segments | Headings, paragraphs, length limits and optional overlap | Control context length and citation precision independently of object size. |
| Immutable retrieval shards | Batch within a collection, protection boundary and vector space | Start with one shard for small collections. Append delta shards and invalidate superseded or deleted rows. Split or compact based on cache budget, write latency and rebuild cost. |
| Storage objects | Inline, Pack and Chunk layouts in section 3.3 | Fabric handles compression, encryption, chunking, placement and replication. One logical shard may span multiple objects. Individual vectors and segments need no separate PUT. |

For example, 10,000 float32 vectors of dimension 768 occupy 30,720,000 bytes (about 29.3 MiB) before overhead. Start with one logical vector shard and let the existing large-file policy split it. Pin the manifest, cache needed shards, compute top-K locally per shard and merge. Exact queries must cover all eligible live shards. Fail or report incomplete coverage if a shard is missing. Sharding alone does not reduce the work of an exhaustive scan.

If measured memory, cold download volume or P95 latency exceeds the target, an optional retrieval adapter can use approximate indexes or an external vector database. Sync authorized data and deletions by collection revision. Return candidate IDs, scores and indexed revision. The trusted client filters against the current manifest and fetches text. If the index lags, search deltas, fall back locally or report incomplete coverage. External services stay outside the account root commit path. File access survives service outages.

#### 4.5.6 Query routing and memory use

1. **Select representations.** Track media type, revision, processing state and available representations. Build full-text indexes only from validated text or supplied extractions. Search only registered vector spaces. Ordinary binary originals are never scanned for content. Uploading a database file does not automatically open or index it.
2. **Route queries.** Pin the collection revision and authorization scope on the trusted host. Resolve exact paths and revisions through the file index. Content queries can specify `text`, `vector` or `hybrid`. Apply explicit phrase or identifier constraints first. General queries use parallel retrieval for text and compatible vectors, full text for text alone or similarity for vectors alone. Cross-modal comparisons require a shared vector space.
3. **Rank and deduplicate.** Map both result lists to source revisions and keep each source's best rank per channel. Fuse using `sum(weight / (k + rank))` with one-based ranks, zero contribution from missing hits and a positive smoothing constant `k`. Use equal weights unless the query overrides them. Preserve authorized locations and break ties by stable ID. Keep raw BM25 and cosine scores separate.
4. **Load on demand.** Select compatible immutable shards from the manifest, verify and decrypt them, then hand them to the engine. Small indexes may stay in memory. Scan large vector files in batches while maintaining top-K. Restore registered local index databases from consistent snapshots into protected device storage. The engine may use a page cache or read-only memory mapping. Bound disk cache and working memory, preserving durable copies on eviction. Exact scans can bound memory use but still read every eligible vector.

#### 4.5.7 Database snapshots and incremental sync

See the [sync guide](SYNC.md) for implemented behavior. `cmd/ax` schedules YAML jobs and unlocks the local account. Directory jobs reuse push/pull. The independent `pkg/dbsync` core consumes a snapshot adapter and a conditional storage view. The SQLite adapter accesses local files only. Fabric's `PinEncryptedPrefix` pins the AXM1 index, root version and policy, using Orbit placement, encryption and directory CAS for publication. A dedicated prefix identifies one database. Its manifest references the parent manifest while the view retains the account root version. Pull reuses the previous complete local image. Partial download resume and vector shards are on the [roadmap](SYNC_ROADMAP.md).

The target design follows. All remote I/O passes through Fabric. A future LanceDB adapter reads a pinned local file set and log adapters emit local deltas only. Exclude direct LanceDB S3 connections and replication to a separate Litestream backend.

Object storage holds consistent versions. A database engine on a device or server executes queries. Any database file can be stored as an ordinary file. Enable database synchronization only for formats with known consistent export, verification and restore procedures. Today `ax push --watch` skips unchanged files using in-process content hashes. A restart resets its baseline. It guarantees neither within-file deltas nor transactional database consistency.

| Object | Writer output | Subsequent transfers |
| --- | --- | --- |
| SQLite | Create a consistent snapshot through the Online Backup API or accept a completed consistent export. Group whole pages into fixed-size logical blocks. | Compare protected block digests within the same database. Upload changed blocks and a new manifest. Snapshot creation and comparison may still read the entire file. |
| Vector collection | Publish an immutable manifest for added vectors, invalidated IDs and index shards. | Sync new or replaced shards and deletion records. Compaction, model changes or rebuilding a monolithic index can cause large transfers. |
| Third-party database | Obtain a complete file set and version information via an engine-supported snapshot or export. | Reuse individual files only when the engine guarantees a consistent restore. Transfer a complete snapshot when uncertain. |

1. **Publish.** Start with one writer and multiple readers. Record database ID, engine and format versions, base commit, file length, page size, ordered block references and checksums. Reuse unchanged immutable blocks and their decryption metadata under the same protection policy. Persist new objects before publishing a complete manifest by root CAS. Reject competing updates to the same database revision. Never merge database binaries.
2. **Restore.** Pin one published generation. Reuse verified local blocks, download missing blocks and reconstruct to the target length in a separate directory. Verify checksums and engine integrity before atomically switching the local active version reference. Use the new version for new connections and retain the previous one until its readers close. Resume by requesting missing blocks. Never overwrite an open database in place.
3. **Limits.** SQLite WAL can contain committed transactions. Never assemble a snapshot from independently synchronized live `.db`, `-wal` and `-shm` files or use a shared mount for cross-host WAL writes. Lower recovery latency would require separate engine-aware log replication and checkpoint handling. For rebuildable local databases, devices can sync just the sources and vectors and rebuild indexes locally.

See the [SQLite Online Backup API](https://www.sqlite.org/backup.html) and [SQLite WAL](https://www.sqlite.org/wal.html).

---

## 5. Key Execution Flows

### 5.1 Multi-Device Write & CAS Conflict Resolution Flow

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
sequenceDiagram
    participant DevA as Device A (Mac)
    participant Policy as Policy & Adaptive Engine
    participant Pool as Data Pool (Orbit Target)
    participant Prim as Primary Cloud (Index)

    DevA->>Policy: Put("ax://~/docs/spec.md", bytes)
    Policy->>Policy: Match policy.yaml (e2e, replicas=2)
    Policy->>Policy: Compress (Zstd) -> Encrypt (AES-256-GCM) -> BLAKE3 CID
    Policy->>Pool: PutChunk(cid, encrypted_bytes) [Parallel]
    Pool-->>Policy: Required failure domains confirm data replicas
    Policy->>Pool: Persist new pages and commit at required replica count
    Policy->>Prim: PutIfMatch(root.json, If-Match: etag_v10)
    alt No Concurrent Edit
        Prim-->>DevA: 200 OK (etag_v11)
    else Concurrent Edit by Phone Agent (412 Precondition Failed)
        Prim-->>DevA: 412 Precondition Failed
        DevA->>Prim: GetChunk(root.json) -> etag_v11
        DevA->>DevA: 3-Way Merkle Tree Merge (Auto-merge or Conflict Copy)
        DevA->>Pool: Persist merged pages and commit at required replica count
        DevA->>Prim: PutIfMatch(root.json, If-Match: etag_v11)
        Prim-->>DevA: 200 OK (etag_v12)
    end
    DevA->>Pool: For vault, publish backup recovery records before acknowledging success
```

### 5.2 Compute-to-Data (`Locate()` + Pass-by-Reference) Flow

For a mobile query against a remote Parquet file, the phone supplies the URI, task grant and query. A reproducible job should pin its input commit. The scheduler weighs `Locate()` coverage, reachability, transfer cost and authorization. If it splits the job, workers use independently processable ranges defined by the file format and process each logical range once across replicas. A worker returns a summary or a result URI. Publishing a result requires a separate write grant on its output path.

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    MOBILE["Mobile Agent\n(Low Bandwidth / Battery)"] -->|"1. Local Locate()"| HINT["LocationHint:\n85% AWS us-west-2"]
    HINT -->|"2. Mint 10-min Read-Only UCAN\n+ Pass ax:// URI"| SCHED["Compute Scheduler\n(Region and access constraints)"]
    SCHED -->|"3. Dispatch Job to\nAWS us-west-2 Node"| WORKER["Edge Compute Worker\n(MicroVM)"]
    WORKER -->|"4. Task-scoped ax_read"| MCP["Trusted host outside VM\nax mcp serve"]
    MCP -->|"5. Read in-region"| S3["AWS S3 us-west-2"]
    WORKER -->|"6. Return 2KB Summary"| MOBILE
```

### 5.3 FUSE / OS Mount POSIX Permission Projection
1. **Mount Initialization:** `ax mount ax://andy@abloz.com/docs /mnt/docs --token <ucan>` parses the UCAN token and registers a local FUSE filesystem.
2. **Single-Identity / Sandbox Mode (Default):** All `getattr()` calls project `uid`/`gid` to the mounting user. POSIX mode bits are dynamically synthesized from UCAN capabilities (`ax/read` $\rightarrow$ `0444`; `ax/read+write` $\rightarrow$ `0644`). Unauthorized `write()` or `chmod +w` calls are rejected immediately in the FUSE handler with `EACCES`/`EROFS`.
3. **Multi-User Host Mode:** On each kernel syscall, the FUSE daemon inspects `fuse_ctx.uid`, resolves the mapped Astarex identity via local `/etc/passwd`/LDAP/OIDC table, and authorizes against that user's token/ACL.

### 5.4 Collection Writes, Retrieval and Recovery (Planned)

1. **Writes and concurrency.** Check account, scope, operation and source permissions. Identify repeated imports by collection, source ID, input revision and processing parameters. Reusing a request ID for the same principal, collection and payload returns the previous result. Reject different payloads under that ID. Regenerate only affected segments. After direct file edits, compare file versions on read, invalidate stale derivatives and revalidate before inclusion.
2. **Atomic publication.** Persist new content, derivatives and the manifest within one account, then publish by root CAS as in section 3.2. Check the expected record revision before committing. Retry unrelated concurrent changes against the new root. Return a conflict for edits to the same record. Existing `PutBatch` supports single-account batch writes. Conditional writes, deletions and manifest updates together require an extended commit interface. Authorize cross-account references independently. Atomic commits cover one account only.
3. **Index construction.** Build new shards in the background against a collection revision and index parameters. Verify input versions and completeness before publication. Discard failed or stale builds. Filter superseded hits, scan current unindexed text to fill gaps and report vector coverage with full-text results. Switching models replaces only related vectors and index references.
4. **Query and fetch.** The trusted host narrows user, group and verified attribute grants to task permissions before selecting candidates. Fuse text and vector results as described in section 4.5.6. Before returning top-K results or counts, check source revisions, grants, validity and forget markers. Require read access to every referenced source. Exclude records when permissions cannot be verified. Apply the same checks to cached hits and require historical read access for older citations.
5. **Deletion and recovery.** Removing a source drops its current reference and suppresses dependent segments and memories. Store protected forget markers outside the collection restore scope. Reapply current markers and validate source revisions during restore. Rebuild incompatible indexes. Suspend affected recall if marker state is unavailable or unverifiable. The existing single-prefix `Rollback` cannot atomically restore a collection spanning several roots. Publish the restore in one new collection commit. Physical reclamation follows the reachability and retention rules in section 3.3.

Explicitly encrypt sensitive derivatives according to source requirements. Separate indexes by protection level. AXM1 covers filesystem metadata only. It does not automatically encrypt collection manifests, text or vectors written as regular files. Trusted hosts must keep index shards, keys and unauthorized hits from restricted principals.

---

## 6. Go Repository Layout & Phased Implementation Roadmap

### 6.1 Recommended Go Project Structure
```text
astarex/
├── go.mod                           # module github.com/ablozhou/astarex
├── README.md                        # Overview, quickstart & CLI examples
├── docs/
│   ├── PRD.md                       # Product Requirements Document (English)
│   ├── PRD_CN.md                    # Product Requirements Document (Chinese)
│   ├── ARCHITECTURE.md              # System Architecture & Spec (English)
│   └── ARCHITECTURE_CN.md           # System Architecture & Spec (Chinese)
├── cmd/
│   └── ax/
│       └── main.go                  # Single-binary CLI: ls, stat, get, put, locate, mount, mcp, gateway
├── pkg/
│   ├── uri/
│   │   └── parser.go                # RFC 3986 ax:// parser & Unix ~ shorthand expander
│   ├── starmap/
│   │   ├── schema.go                # StarMap & Pool structs + Ed25519 signature verification
│   │   └── discovery.go             # .well-known/starmap.json & DNS TXT resolver + cache
│   ├── orbit/
│   │   └── router.go                # Hierarchical Rendezvous Hashing + Locate() engine
│   ├── index/
│   │   ├── prolly.go                # Sharded Merkle Prolly Tree & inline tiny-file storage
│   │   └── cas.go                   # Single-Primary CAS commit & 3-way conflict merger
│   ├── data/
│   │   ├── packer.go                # Directory-affine 16-64MB Pack Object builder & compactor
│   │   ├── chunker.go               # Fixed-size & FastCDC chunker + content-aware compression
│   │   └── crypto.go                # Optional AES-256-GCM / ChaCha20-Poly1305 + BLAKE3 CID
│   ├── policy/
│   │   └── engine.go                # policy.yaml loader (vault / standard / public / ephemeral TTL)
│   ├── auth/
│   │   └── ucan.go                  # Scoped JWT / UCAN verifier & hop-by-hop attenuation
│   ├── store/
│   │   ├── spi.go                   # ChunkStoreSPI interface
│   │   ├── s3.go                    # AWS S3 / R2 / GCS / OSS / Ceph RGW / MinIO adapter
│   │   ├── localfs.go               # Local disk / SMB / NFS adapter
│   │   └── rclone.go                # Rclone backend bridge (70+ cloud drives & NAS)
│   ├── fabric/
│   │   └── client.go                # Unified high-level FabricClient SDK
│   ├── mount/
│   │   ├── fuse.go                  # Linux/macOS/Windows FUSE driver + POSIX projection
│   │   └── passthrough.go           # External Mount (read existing NAS/Drive files in place)
│   ├── mcp/
│   │   └── server.go                # Native MCP Resource & Tool Server (stdio / HTTP)
│   └── gateway/
│       ├── homepage.go              # Stateless HTTPS personal homepage edge gateway
│       └── s3gw.go                  # Optional Northbound S3-compatible gateway
└── examples/
    ├── personal_hybrid_starmap.json # R2 + Home NAS + OneDrive sample StarMap
    └── default_policy.yaml          # Reference vault/standard/public/ephemeral policies
```

### 6.2 Phased Implementation Roadmap

Optional modules follow section 4.5. P0 covers records, conditional commits, exact file lookup, full-text search and scope isolation. P1 adds vector shards and hybrid search. P2 enables offline multi-device edits once a durable operations log and conflict handling are available. The core storage roadmap follows independently.

* **Phase 1 — Core Kernel & Personal Hybrid MVP:** Implement `pkg/uri`, `pkg/starmap`, `pkg/orbit`, `pkg/store` (`s3.go` + `localfs.go`), `pkg/index` (CAS), `pkg/data` (3-tier layout + optional E2E encryption), `pkg/policy`, `cmd/ax` CLI, and `pkg/mcp`. Acceptance covers fresh-device root discovery after reweighting, concurrent commits, restoring `agents/` while `/docs/` changes, recovering `vault` from backup alone, and granting access to just one file in a shared Pack.
* **Phase 2 — Multi-Device Mounts, Rclone & Homepage Gateway:** Deliver `pkg/mount/fuse.go` (with UCAN-to-POSIX projection), `pkg/store/rclone.go`, `pkg/mount/passthrough.go`, and `pkg/gateway/homepage.go`.
* **Phase 3 — Mobile SDK, Push Sync & Enterprise Federation:** Export mobile libraries via `gomobile` (iOS FileProvider / Android SAF), add optional lightweight index-change push notifications, `pkg/gateway/s3gw.go`, and multi-user OIDC/LDAP host mapping.
