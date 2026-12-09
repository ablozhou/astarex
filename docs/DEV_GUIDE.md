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
| `ax put` | Upload a local file or stdin (`-`), automatically compressing, encrypting, and choosing inline/packed/striped layout per `policy.yaml`. | `echo "Hello" \| ax put - ax:///docs/hello.txt` |
| `ax ls` | List files and subdirectories under an `ax://` path. | `ax ls ax:///docs/` |
| `ax stat` | Inspect file metadata (size, layout `inline`/`packed`/`striped`, encryption, write-time `StarMapVersion`). | `ax stat ax:///docs/hello.txt` |
| `ax get` | Download and verify a file to stdout or a local destination path. | `ax get ax:///docs/hello.txt` |
| `ax rm` | Remove a file from the current tree via CAS commit. | `ax rm ax:///docs/hello.txt` |
| `ax locate` | Return `LocationHint` JSON showing logical byte coverage per cloud/region for compute-near-data scheduling. | `ax locate ax:///docs/hello.txt` |
| `ax snapshot` | Pin the current account commit ID as a snapshot. | `ax snapshot ax://~/` |
| `ax rollback` | Restore a path prefix to a snapshot while preserving concurrent writes elsewhere. | `ax rollback ax://~/.agents <snapshot-id>` |
| `ax starmap show` | Inspect and verify a domain's `StarMap`. | `ax starmap show local` |
| `ax token issue` | Issue a time-bounded, least-privilege Ed25519 UCAN capability token. | `ax token issue --with "ax://andy@local/docs/*" --can ax/read --ttl 10m` |
| `ax mcp serve` | Start the built-in MCP Resource & Tool Server (`stdio` or Streamable HTTP). | `ax mcp serve --http :8090 --token "$grant"` |

> **Local shorthand**: When `default_domain = local`, `ax:///...`, `ax://~/...`, and `ax://<user>@local/...` all resolve to the current local user's space.

---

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

- **Tiny files (`< 16KB`, e.g. `hello.txt`)**: Compressed with Zstd, encrypted with AES-256-GCM, and embedded directly inside an index `LeafPage` (`inline_bytes`) stored under `pools/primary/chunks/`.
- **Medium files (`16KB – 4MB`)**: Packed per directory into `16–64MB` immutable Pack objects.
- **Large files (`> 4MB`)**: Striped into concurrent fixed or FastCDC chunks.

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

### 4.3 Testing Streamable HTTP Mode

```sh
# Terminal 1
ax mcp serve --http :8090

# Terminal 2
curl -X POST http://localhost:8090/mcp \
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
- `pkg/fabric/acceptance_test.go`: All 6 Phase 1 acceptance tests (new device discovery after reweight, concurrent CAS 3-way merge, `.agents/` rollback preserving `/docs/`, `vault` recovery from backup pools only, MCP single-file Pack isolation, and >= 99% cloud PUT reduction on 10,000 x 1 KiB `PutBatch`).
