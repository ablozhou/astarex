<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# System Architecture & Engineering Specification: Astarex

English · [简体中文](ARCHITECTURE_CN.md)

**Project Name:** Astarex  
**Tagline:** AI-Native Decentralized Storage Fabric  
**Document Version:** 1.0.0  
**Core Runtime Language:** Go (Single-Binary Cross-Platform Core)  
**Scope:** System Topology, Protocol Specifications, `Orbit + StarMap` Placement Engine, Canonical Data Contracts, Go SPI/SDK Interfaces, Core Execution Flows, and Repository Layout  

---

## 1. High-Level System Architecture

Astarex enforces a strict separation between the **Logical Virtual Storage Fabric** (smart, stateless client-side routing, indexing, policy, and encryption) and **Physical Storage Backends** (dumb, heterogeneous chunk stores). There are **zero mandatory central metadata servers** and **zero central data proxy nodes**.

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    subgraph NORTH["1. Northbound Access Layer (Multi-Device & AI Interfaces)"]
        direction LR
        CLI["ax CLI & Go SDK\n(Native ax:// + Locate)"]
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

Access control is enforced via stateless, cryptographically signed capability tokens supporting **monotonic hop-by-hop attenuation** (compatible with **Airlok**):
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
* **Snapshot restore:** Creating a snapshot pins its immutable commit ID as `snapshotID`. `Rollback(prefix, snapshotID)` restores that prefix into the current tree, rebuilds affected pages and publishes a new commit by CAS. Retry against the latest root if only other paths changed. Report a conflict if the target changed concurrently. Restoring `.agents/` preserves newer `/docs/` edits.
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
* `ax_snapshot_rollback(uri_prefix, snapshot_id)` — Roll back `.agents/` memory state.

For restricted agents, a trusted `ax mcp serve` process holds backend credentials and decryption keys and enforces each operation in the shared fabric access layer. A trusted desktop launcher can bind a task grant to a `stdio` subprocess. For an agent executing code inside a MicroVM, run the server outside the VM and authenticate Streamable HTTP requests with a short-lived token issued for that server. Bind the verified caller to the task grant. Only the requested file bytes cross into the sandbox; credentials and decrypted pages/Packs stay on the trusted host.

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
    HINT -->|"2. Mint 10-min Read-Only UCAN\n+ Pass ax:// URI"| SCHED["Compute Scheduler\n(Octpex / K8s / Ray)"]
    SCHED -->|"3. Dispatch Job to\nAWS us-west-2 Node"| WORKER["Edge Compute Worker\n(Airlok MicroVM)"]
    WORKER -->|"4. Task-scoped ax_read"| MCP["Trusted host outside VM\nax mcp serve"]
    MCP -->|"5. Read in-region"| S3["AWS S3 us-west-2"]
    WORKER -->|"6. Return 2KB Summary"| MOBILE
```

### 5.3 FUSE / OS Mount POSIX Permission Projection
1. **Mount Initialization:** `ax mount ax://andy@abloz.com/docs /mnt/docs --token <ucan>` parses the UCAN token and registers a local FUSE filesystem.
2. **Single-Identity / Sandbox Mode (Default):** All `getattr()` calls project `uid`/`gid` to the mounting user. POSIX mode bits are dynamically synthesized from UCAN capabilities (`ax/read` $\rightarrow$ `0444`; `ax/read+write` $\rightarrow$ `0644`). Unauthorized `write()` or `chmod +w` calls are rejected immediately in the FUSE handler with `EACCES`/`EROFS`.
3. **Multi-User Host Mode:** On each kernel syscall, the FUSE daemon inspects `fuse_ctx.uid`, resolves the mapped Astarex identity via local `/etc/passwd`/LDAP/OIDC table, and authorizes against that user's token/ACL.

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
* **Phase 1 — Core Kernel & Personal Hybrid MVP:** Implement `pkg/uri`, `pkg/starmap`, `pkg/orbit`, `pkg/store` (`s3.go` + `localfs.go`), `pkg/index` (CAS), `pkg/data` (3-tier layout + optional E2E encryption), `pkg/policy`, `cmd/ax` CLI, and `pkg/mcp`. Acceptance covers fresh-device root discovery after reweighting, concurrent commits, restoring `.agents/` while `/docs/` changes, recovering `vault` from backup alone, and granting access to just one file in a shared Pack.
* **Phase 2 — Multi-Device Mounts, Rclone & Homepage Gateway:** Deliver `pkg/mount/fuse.go` (with UCAN-to-POSIX projection), `pkg/store/rclone.go`, `pkg/mount/passthrough.go`, and `pkg/gateway/homepage.go`.
* **Phase 3 — Mobile SDK, Push Sync & Enterprise Federation:** Export mobile libraries via `gomobile` (iOS FileProvider / Android SAF), add optional lightweight index-change push notifications, `pkg/gateway/s3gw.go`, and multi-user OIDC/LDAP host mapping.
