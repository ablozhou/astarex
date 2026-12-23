<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# Astarex Developer & Testing Guide

English · [简体中文](DEV_GUIDE_CN.md)

This guide is for developers and testers. It covers the full `ax` CLI reference, on-disk storage layout, UCAN capability tokens, MCP server testing, and automated test suites.

---

## 1. Setup & Installation

- **Prerequisites**: Go `1.26.5` or later.
- **Install `ax` globally (recommended)**: From the repository root, run:

```sh
go install ./cmd/ax
```

This installs `ax` into `$(go env GOPATH)/bin` so you can run `ax` from any directory without typing `./ax` or `.\ax`. (On Windows, ensure `%USERPROFILE%\go\bin` is in your `PATH`.)

- **Isolated test directory (`ASTAREX_HOME`)**: By default, Astarex stores state under `~/.astarex`. For clean test runs, point `ASTAREX_HOME` to a temporary directory:

```sh
# Linux / macOS
export ASTAREX_HOME="$(mktemp -d)"
```

```powershell
# PowerShell
$env:ASTAREX_HOME = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
```

---

## 2. CLI Command Reference

| Command | Purpose | Example |
| --- | --- | --- |
| `ax init` | Initialize local `starmap.json`, Ed25519 keys, master encryption key, and default account (`local-primary` + `local-backup` pools). | `ax init --user andy --domain local` |
| `ax put` | Upload a local file or stdin (`-`), applying the configured compression and encryption policy and choosing inline/packed/striped layout per `policy.yaml`. | `echo "Hello" \| ax put - ax:///docs/hello.txt` |
| `ax r2 check` | Create, verify and clean up a random probe. | `ax r2 check --bucket my-bucket` |
| `ax init --r2-bucket` | Create an R2 primary and a local vault backup pool. | `ax init --user andy --r2-bucket my-bucket` |
| `ax mkdir` | Retain a directory even when empty. | `ax mkdir ax:///work/` |
| `ax rmdir` | Remove an empty directory. Use `-f` to remove a subtree and print the prior snapshot ID. | `ax rmdir ax:///work/` |
| `ax ls` | List files and subdirectories under an `ax://` path. | `ax ls ax:///docs/` |
| `ax stat` | Inspect file metadata (size, layout `inline`/`packed`/`striped`, encryption, write-time `StarMapVersion`). | `ax stat ax:///docs/hello.txt` |
| `ax get` | Download and verify a file to stdout or a local destination path. | `ax get ax:///docs/hello.txt` |
| `ax rm` | Remove a file from the current tree via CAS commit. | `ax rm ax:///docs/hello.txt` |
| `ax locate` | Return `LocationHint` JSON showing logical byte coverage per cloud/region for compute-near-data scheduling. | `ax locate ax:///docs/hello.txt` |
| `ax snapshot` | Pin the current account commit ID as a snapshot. | `ax snapshot ax://~/` |
| `ax rollback` | Restore a path prefix to a snapshot while preserving concurrent writes elsewhere. | `ax rollback ax://~/agents <snapshot-id>` |
| `ax starmap show` | Inspect and verify a domain's `StarMap`. | `ax starmap show local` |
| `ax token issue` | Issue a time-bounded, least-privilege Ed25519 UCAN capability token. | `ax token issue --with "ax://andy@local/docs/*" --can ax/read --ttl 10m` |
| `ax mcp serve` | Start the MCP tool server (`stdio` or HTTP POST). | `ax mcp serve --http 127.0.0.1:8090` |

> **Local shorthand & `--user`**: `--user` is your **Astarex logical username** (independent of your OS user or cloud provider account), used to isolate each user's tree under `index/<user_hash>/`. When `default_domain = local`, `ax:///...`, `ax://~/...`, and `ax://<user>@local/...` all resolve to the current local user's space.

---

New accounts encrypt metadata. File bytes, including vault records, are unencrypted by default. Use `ax put --encrypt <src> <uri>` or [exact file and directory policies](KEYS.md). SDK clients can call `PutEncrypted`. An explicitly provided `policy.DefaultEngine()` retains the original encrypted defaults. Use `policy.MetadataEngine()` for metadata-only defaults. Bare pool IDs apply to the default domain only. Use `domain:port/pool-id` for other origins.

### 2.1 Offline reset and restore

- Regular `ax init` requires an empty directory. If `.initializing` exists, preserve the partial home and use a new empty directory.
- For an intentional reset, stop all CLI, MCP and SDK writers. Run `ax init --force --user andy --domain local` only with a complete local home and room for a full backup on the same volume. Enter and confirm a strong passphrase at the hidden prompt (minimum 12 bytes). Automation may use `--backup-password-file <path>` with a protected file outside the home.
- An encrypted sibling directory such as `.astarex.backup-20261213T184501Z-732149` is verified file by file before reset. Copy the complete archive to independent media. If interrupted, preserve any `.offline` originals and investigate before clearing stale locks.
- Stop access and preserve the new home separately. Set `ASTAREX_HOME` to the original absolute path, which must be absent. Run `ax restore <backup-dir>` with the original passphrase. Wrong passwords, damaged data and existing destinations do not overwrite a home. See [keys and metadata](KEYS.md).

### 2.2 Write and recovery outcomes

A concurrent change inside the rollback prefix returns `index.ErrCommitConflict`. Reread before retrying. Snapshots must belong to the published first-parent history. On `index.RecoveryPendingError` the primary has committed. Repair the backup and use `ax resume-vault ax://~/ <commit-id>` without replaying the write. Recovery uses the highest visible generation. Offline pools may have a newer one. For legacy plaintext recovery records, preserve the original backup, run `ax snapshot ax://~/` while the primary is online, then resume that ID to generate AXR1.

### 2.3 Directories and object caching

Uploads imply parent directories at path-segment boundaries. `/docs/` excludes `/docs-old/`. An implicit directory disappears with its last child. In new accounts `ax mkdir` adds a persistent `directory` entry to the encrypted index. Snapshots and rollback retain it. No placeholder or additional data object is needed. Files and directories cannot share a path. `ax rmdir` rejects nonempty directories by default. Use `-f` or `--force` to remove a subtree. The account root is protected. Concurrent changes inside the subtree cause a conflict.

In PowerShell, capture the previous snapshot ID with `$id = ax rmdir -f ax:///work/`. To undo the deletion, check for newer writes under that path before running `ax rollback ax:///work/ $id`. Rollback does not extend file lifetimes. Deletion updates the current index. Historical objects still occupy storage.

For cloud pools, budget separately for requests, internet or cross-region traffic, and retrieval from infrequent access tiers. Directory removal reads the index tree without downloading each deleted file. Publishing a vault recovery record also reads and verifies the remaining referenced Packs and chunks from backup pools, which can incur additional charges.

LocalFS stores objects by CID. There is no disk mirror using original names. Future mounts can expose the logical tree while persistent caches avoid original paths.

### 2.4 Cloudflare R2

For a complete test run with expected results, see the [R2 walkthrough](R2_TESTING.md). It covers local testing, live bucket checks, encryption, rollback and reopening a space.

Create a dedicated private Standard bucket with public access disabled. Follow the [R2 credentials guide](https://developers.cloudflare.com/r2/api/tokens/) to grant Object Read & Write for that bucket only. Use the S3 Access Key ID and Secret Access Key. Keep secrets out of command arguments, chats, source control and StarMap.

Run the newly built CLI from the repository root using PowerShell 7.1+. The check uses a few requests for a random object under `astarex-probe/` and leaves account state untouched.

```powershell
$env:ASTAREX_R2_ACCOUNT_ID = Read-Host "Cloudflare Account ID"
$env:ASTAREX_R2_ACCESS_KEY_ID = Read-Host "R2 Access Key ID" -MaskInput
$env:ASTAREX_R2_SECRET_ACCESS_KEY = Read-Host "R2 Secret Access Key" -MaskInput
$bucket = Read-Host "Private R2 bucket name"
.\ax.exe r2 check --bucket $bucket
```

After a successful check, choose an empty persistent home for a new account. Replace `andy` with your username. Initialization repeats the check and rejects an existing remote account root.

```powershell
$env:ASTAREX_HOME = Join-Path $HOME ".astarex-r2"
.\ax.exe init --user andy --r2-bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 initialization failed" }
"hello R2" | .\ax.exe put --encrypt - ax://~/test/hello.txt
.\ax.exe get ax://~/test/hello.txt
.\ax.exe locate ax://~/test/hello.txt
```

- The default is the global endpoint with signing region `auto`. For EU buckets, add `--jurisdiction eu` to the check and `--r2-jurisdiction eu` to init. For FedRAMP, use `fedramp` in place of `eu`.
- In a new shell set the same `ASTAREX_HOME` and both key variables. Temporary credentials also require `ASTAREX_R2_SESSION_TOKEN`. Replace expired credentials. Close the dedicated shell afterwards to avoid passing credentials to unrelated child processes. Do not repeat init.
- R2 holds the encrypted index and default single-copy files. File contents default to plaintext. The example opts into encryption. Vault recovery records and required data also go to the local backup pool. Keep a separate encrypted backup of the entire home including keys, account records and signed maps. R2 credentials alone cannot restore the space.
- This flow creates new spaces only. Migration and cloud resets with `--force` are unsupported. Automated tests use a mock service. Verify live buckets separately.

### 2.5 Scheduled jobs and database restore

Use [sync jobs](SYNC.md) to schedule directories and SQLite with one unlocked client. Start with [sync.yaml](../examples/sync.yaml), adjust the paths, then run `ax sync run --config sync.yaml --job knowledge`. Check that a second run without writes transfers zero blocks. Exercise `ax sync restore ax://~/databases/knowledge ./check.db` and verify application queries before enabling `--watch`.

## 3. On-Disk Storage Layout

After `ax init`, `$ASTAREX_HOME` contains:

```text
~/.astarex/
├── config.json                 # Default domain & current user
├── domain.key                  # Domain Ed25519 private key (signs StarMap, AccountRecord, UCAN)
├── master.key                  # 32-byte AES-256-GCM master encryption key
├── starmap.json                # Signed current StarMap
├── starmaps/<version>.json     # Archived historical StarMap versions
├── accounts/<user_hash>.json   # Signed AccountRecord (home_pool_id & epoch)
└── pools/
    ├── primary/
    │   ├── index/<user_hash>/root.json   # Mutable CAS root pointer
    │   └── chunks/<blake3_cid>           # Immutable leaf pages, manifests, commits, packs & chunks
    └── backup/
        └── ...                           # Backup pool replicas & vault recovery records
```

- **Tiny files (< 16 KiB)** use inline records when encrypted. Non-empty plaintext files use Packs with AXM1.
- **Medium files (`16KB – 4MB`)**: Packed per directory into `16–64MB` immutable Pack objects.
- **Large files (`> 4MB`)**: Striped into fixed or FastCDC chunks.

---

## 4. UCAN Tokens & MCP Server Testing

### 4.1 Purpose & Expiry of `ax token issue`

```sh
grant=$(ax token issue --with "ax://andy@local/docs/hello.txt" --can ax/read --ttl 10m)
```

- **Purpose**: Issues a signed, time-limited capability token granting `ax/read` **only** on `ax://andy@local/docs/hello.txt`. An untrusted agent or compute worker never sees your storage credentials or encryption keys; the trusted host enforces the token on every call.
- **Capability levels**: `ax/read` (read/list/locate) < `ax/write` (read/write/delete) < `ax/admin` (rollback & delegation).
- **What happens on expiry**: Once the `--ttl` (10 minutes) elapses, `auth.Verify` rejects any request offline with `unauthorized: auth: token expired`. A running `ax mcp serve` process stays alive, but all calls using the expired token are denied.

### 4.2 Testing `stdio` Mode (Non-Blocking Pipe)

`ax mcp serve` is a long-lived server that reads JSON-RPC requests from `stdin` (press `Ctrl+C` to exit if run interactively). To test a single call from the shell, pipe a JSON-RPC line into it:

```sh
# List tools
echo '{"jsonrpc":"2.0","id":1,"method":"tools/list"}' | ax mcp serve --token "$grant"

# Read authorized file
echo '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ax_read","arguments":{"uri":"ax:///docs/hello.txt"}}}' | ax mcp serve --token "$grant"

# Attempt unauthorized file (must return unauthorized)
echo '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ax_read","arguments":{"uri":"ax:///docs/other.txt"}}}' | ax mcp serve --token "$grant"
```

### 4.3 Testing HTTP tool calls

Only tools are registered. `--token` is for stdio. Every HTTP tool call requires a Bearer token. The CLI trusts the local domain signing key and serves only the configured account. The final audience defaults to `agent`, configurable via `--aud`. Embedded servers must set `TrustedIssuer` and `ExpectedAudience`. Reads are limited to 4 MiB per call with a 30-second tool timeout. Use loopback for this example.

```sh
# Terminal 1
ax mcp serve --http 127.0.0.1:8090

# Terminal 2
curl -X POST http://127.0.0.1:8090/mcp \
  -H "Authorization: Bearer $grant" \
  -H "Content-Type: application/json" \
  -d '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ax_read","arguments":{"uri":"ax:///docs/hello.txt"}}}'
```

---

## 5. Running Automated Tests

```sh
go test -v ./...
```

Suites included:
- `pkg/uri`: RFC 3986 `ax://` parsing and `~` / `///` expansion.
- `pkg/orbit`: Deterministic HRW scoring, cross-cloud filtering, and `ComputeLocationHint` deduplication.
- `pkg/auth`: UCAN issuance, offline verification, and monotonic attenuation.
- `pkg/store`: `LocalFSAdapter` serialized CAS and `S3Adapter` (SigV4, `If-None-Match`, `If-Match`, `Range`).
- `pkg/data`: Zstd, AES-256-GCM, FastCDC, and `PackBuilder`.
- `pkg/fabric/acceptance_test.go`: All 6 Phase 1 acceptance tests (new device discovery after reweight, concurrent CAS 3-way merge, `agents/` rollback preserving `/docs/`, `vault` recovery from backup pools only, MCP single-file Pack isolation, and >= 99% cloud PUT reduction on 10,000 x 1 KiB `PutBatch`).
