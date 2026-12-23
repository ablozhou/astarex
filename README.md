<p align="center">
  <img src="docs/imgs/logo-text.png" alt="Astarex Logo" width="260" />
</p>

<h1 align="center">Astarex</h1>

<p align="center">
  <strong>AI-Native Decentralized Storage Fabric</strong>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-blue.svg" alt="License"></a>
  <a href="README_CN.md"><img src="https://img.shields.io/badge/Language-%E7%AE%80%E4%BD%93%E4%B8%AD%E6%96%87-blue.svg" alt="Chinese Readme"></a>
  <a href="docs/PRD.md"><img src="https://img.shields.io/badge/PRD-Document-brightgreen.svg" alt="PRD"></a>
  <a href="docs/ARCHITECTURE.md"><img src="https://img.shields.io/badge/Architecture-Specification-orange.svg" alt="Architecture"></a>
  <a href="docs/ORBIT.md"><img src="https://img.shields.io/badge/Orbit-Algorithm-purple.svg" alt="Orbit"></a>
  <a href="docs/DEV_GUIDE.md"><img src="https://img.shields.io/badge/Developer-Guide-teal.svg" alt="Developer Guide"></a>
</p>

**Cloud-vendor agnostic, AI-model agnostic—your data truly belongs to you, and your AI remains loyal to you alone.**

Astarex pools your local disks, home NAS, and cloud storage into one global space with zero servers to run.

**New accounts encrypt index metadata. File contents default to unencrypted, including `/agents`.** Use `ax put --encrypt` or [file and directory policies](docs/KEYS.md) for sensitive data. Legacy accounts retain their policy.

---

## Directory upload and download

For [knowledge retrieval and third-party RAG](docs/RAG.md), use `ax kb`. Local SQLite FTS5 indexes persist across invocations and update by source revision.

For multiple schedules or a live SQLite database, see [sync jobs and versioned restore](docs/SYNC.md). Run `ax sync run --config sync.yaml` once or add `--watch` for independent job intervals.

New accounts prompt for a master password and keep the master key encrypted locally and in the remote key vault. Migrate old accounts with `ax key protect`; use `ax recover` with the password and storage configuration on a new device. See [key management](docs/KEYS.md) and [implementation status (Chinese)](docs/ROADMAP_CN.md).

```sh
ax push ./project ax://~/project
ax push --encrypt ./private ax://~/private
ax pull ax://~/project ./project-copy
ax push --watch --interval 10m ./project ax://~/project
```

`--watch` uploads once on startup, then checks local contents every 10 minutes by default, uploading only new or changed files and new directories. Set `--interval 30s`, `5m`, or `1h`; combine with `--encrypt` if needed. Failures retry next interval; unchanged scans do not commit. Local deletions retain remote copies, and remote edits are not pulled automatically. Keep the command running; press `Ctrl+C` to stop. Restarting performs a full upload again. Each scan reads local files to hash their contents; permission and timestamp changes alone do not trigger uploads.

Transfers recursively copy the source directory's **contents** directly into the destination, including hidden files and empty directories. Matching files are overwritten; destination-only entries are retained. Push publishes files and directories in one atomic commit and rejects symbolic links and special files. Pull replaces each file only after its download succeeds; the entire directory download is not atomic. Permissions and timestamps are not preserved. Explicit directories require an AXM1 account (the default for new accounts). Push currently buffers file contents in memory, so allow memory for the uploaded directory.

## Why Astarex?

### The Background

Everyone will soon rely on personal AI agents, yet today's infrastructure leaves everyday users behind:

- **Most people use agents on their phones—and don't have a server**: In the future, most people will talk to AI agents from their phones. Ordinary users cannot and should not have to rent and maintain an always-on cloud server just to keep their agent's memory and files alive.
- **Switching devices breaks your agent**: Use an AI on your phone today, switch to your laptop or tablet tomorrow, or try a new AI model—and your context disappears. Every platform traps your agent's memory inside its own walled garden.
- **No single home for personal data & evolving agent memory**: Your documents and photos live across phones, laptops, NAS boxes, and cloud drives, while your agent's continuously evolving private data (memories, preferences, learned skills) needs a durable, encrypted, rollback-safe home you own.
- **Traditional distributed storage is too heavy and costly**: Conventional systems require central metadata servers, trigger expensive cross-cloud data transfer fees when storage nodes change, and choke on the millions of tiny files AI agents generate.

### What Problems Does Astarex Solve?

Astarex gives you a **global, cloud-vendor-agnostic user storage fabric** for both your **personal data** and your **agent's continuously evolving private data**:

1. **Phone-First & Zero Servers to Run**  
   No central metadata database and no proxy server to maintain. Pool free-tier object storage, existing cloud drives, a home NAS, or local disks—and access them directly from your phone or desktop.
2. **Switch Any Device, Always Reach *Your* Agent**  
   Move seamlessly between your phone, laptop, and cloud workers while always connecting to the same personal data and agent memory. If an agent corrupts its memory, roll back that folder to a clean snapshot in one step without losing work elsewhere.
3. **Cloud-Vendor Agnostic & `$0` Passive Migration Fees**  
   Never locked into one cloud or AI provider. When you add a cheaper cloud bucket or a new NAS, new writes use it immediately while older files stay in place—eliminating surprise cross-cloud egress bills.
4. **A Truly Decentralized Personal Homepage**  
   Drop articles, notes, or a resume into your public folder and serve a globally reachable, multi-cloud-redundant personal homepage—owned by you, never locked into a social platform or single host.
5. **Built for Tiny AI Files & Compute-Near-Data**  
   Tiny files are embedded directly into index pages or packed together automatically (99.91% fewer primary write requests in a local simulation with explicit content encryption and one batch of 10,000 identical 1 KiB text files, one directory and one replica). For multi-gigabyte datasets, your phone sends a temporary, read-only link so nearby cloud compute processes the data in place.

---

## Try It Locally

Use an empty directory. Repeated initialization is refused. Reserve `ax init --force` for an intentional offline reset. Read [keys and backups](docs/KEYS.md) first.

From the repository root (requires Go 1.26.5 or later), try the basic **init, write, list, locate, and read** workflow locally with no cloud account required:

```sh
export ASTAREX_HOME="$(mktemp -d)"
# 1. Install the ax binary into GOPATH/bin (so you can run `ax` directly)
go install ./cmd/ax

# 2. Initialize your local space and default account
ax init --user andy --domain local

# 3. Write, list, locate, and read a file
echo "Hello Astarex" | ax put - ax:///docs/hello.txt
ax ls ax:///docs/
ax locate ax:///docs/hello.txt
ax get ax:///docs/hello.txt
```

- `ax get` prints `Hello Astarex`.
- `ax locate` shows which storage pool region holds the file and its logical byte coverage.

For snapshots, scoped UCAN tokens, MCP server testing, on-disk layout, and automated tests, see the [Developer & Testing Guide](docs/DEV_GUIDE.md).

---

## Current Status & Backends

Mobile access, homepages and compute placement above describe product goals. The CLI and MCP tools run locally. Both default pools share the local filesystem and provide no independent hardware redundancy. The SDK accepts temporary S3 credentials. Hosted issuance and refresh are planned. Validate real endpoints separately.

| Area | Current Scope |
| --- | --- |
| **Core Storage & Versioning** | Go SDK and `ax` CLI, local filesystem pools, adaptive inline / packed / striped file layouts, atomic batch writes, snapshots, and prefix rollback. |
| **Cloudflare R2** | [Set up a private bucket and local vault backup](docs/DEV_GUIDE.md#24-cloudflare-r2). Use `ax r2 check` to verify connectivity and `ax init --r2-bucket` to create a new space. Tested against a mock service. |
| **S3-Compatible Storage** | Built-in SigV4 adapter supporting custom endpoints and per-pool credentials (`fabric.Options.PoolCredentials`). Verify range reads and conditional writes (`If-None-Match` / `If-Match`) before using an endpoint as an index primary. |
| **Declarative Policies** | Path-prefix rules for encryption, cross-cloud replication, and TTL expiry. See [default_policy.yaml](examples/default_policy.yaml) and [personal_hybrid_starmap.json](examples/personal_hybrid_starmap.json). |
| **Planned (Phase 2 & 3)** | OS mounts (FUSE / FileProvider / WinFsp), passthrough external mounts, Rclone bridge (70+ cloud drives), HTTPS personal homepage gateway, and northbound S3 gateway. |

---

## Documentation

| Guide | English | 简体中文 |
| --- | --- | --- |
| Test readiness and R2 setup | [R2 test walkthrough](docs/R2_TESTING.md) | [R2 配置与测试](docs/DEV_GUIDE_CN.md#24-cloudflare-r2) |
| Product vision, use cases & roadmap | [PRD](docs/PRD.md) | [产品需求文档](docs/PRD_CN.md) |
| Store, edit, find and clean up documents | [Document management](docs/KNOWLEDGE.md) | [资料管理指南](docs/KNOWLEDGE_CN.md) |
| Schedule directory and SQLite transfers | [Sync](docs/SYNC.md) · [Roadmap](docs/SYNC_ROADMAP.md) | [同步](docs/SYNC_CN.md) · [路线图](docs/SYNC_ROADMAP_CN.md) |
| System architecture, protocols & Go SPI | [Architecture](docs/ARCHITECTURE.md) | [系统架构文档](docs/ARCHITECTURE_CN.md) |
| Orbit (Object Routing Based on Immutable Topology) | [Orbit](docs/ORBIT.md) | [Orbit 算法文档](docs/ORBIT_CN.md) |
| CLI reference, MCP debugging & testing | [Developer Guide](docs/DEV_GUIDE.md) | [开发与测试指南](docs/DEV_GUIDE_CN.md) |
| Live Cloudflare R2 testing walkthrough | [R2 Testing](docs/R2_TESTING.md) | [R2 实测指南](docs/R2_TESTING_CN.md) |
| Frequently asked questions | [FAQ](docs/FAQ.md) | [常见问题](docs/FAQ_CN.md) |
