<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# Frequently Asked Questions (FAQ)

English · [简体中文](FAQ_CN.md)

---

### 1. Is `--user` in `ax init --user andy` my OS username or my Cloudflare R2 account?

**Neither.** It is your **Astarex logical username** (corresponding to `ax://andy@local/...`).
- You can choose any name (e.g. `--user abloz`), completely independent of Windows/Linux/macOS usernames or cloud provider accounts.
- Astarex hashes it with `BLAKE3` (`user_hash`) to isolate your directory tree under `index/<user_hash>/` inside the storage pool. Using the same logical username and keys on another device connects you to the same space.

---

### 2. Why didn't `ax init` ask me for a password? Are local keys protected?

In the current Phase 1 release, `ax init` generates random `master.key` and `domain.key` files stored with restricted permissions (`0600`) inside `$ASTAREX_HOME`, which is why it warns you to keep a protected offline copy of that directory.
- **Why interactive prompts aren't mandatory yet**: Beyond desktop interactive use, Astarex also supports background daemons, `ax mcp serve`, and unattended compute workers.
- **Planned improvement**: We plan to add **master passphrase key wrapping** and OS keychain integration (Windows DPAPI / macOS Keychain / Linux Secret Service) so you unlock once per session while keeping background automation supported.

---

### 3. Why must `ASTAREX_HOME` be empty before `init`? Can I put files directly inside it?

**No.** `ASTAREX_HOME` (default `~/.astarex`, or custom e.g. `~/.axstore`) is Astarex's internal repository for configuration, signing/encryption keys, and local chunk pools—not a user workspace folder.
- Keep your working files in any normal directory and upload them with `ax put <local-path> ax:///...`.
- Placing folders inside `ASTAREX_HOME` before `init` causes `init` to abort so existing data is never accidentally overwritten.

---

### 4. How can I prove files uploaded with `--encrypt` are actually encrypted in R2?

You can verify in three ways:
1. **Check metadata**: Run `ax stat ax://~/test/private.txt` and verify `"Encrypted": true` and `"Encryption"` (`AES-256-GCM`).
2. **Inspect raw objects in R2**: Download recent objects from `chunks/` in the Cloudflare R2 dashboard and search for your plaintext—only unreadable high-entropy ciphertext is stored (new accounts also encrypt index metadata by default).
3. **Key-removal test**: Temporarily rename `$ASTAREX_HOME/master.key` (never delete it!) and put a dummy 64-hex-zero key in its place. `ax get` will immediately fail decryption/authentication; restoring your real `master.key` recovers the plaintext.

---

### 5. Why are there tiny (tens of bytes to ~1 KB) files in R2 `chunks/`? Where did my 20 KB test file go?

1. **Those tiny objects are immutable metadata objects**: Every `init`, `put`, `mkdir`, `rmdir`, or `rollback` creates a `Commit` (~200 B), `TreeManifest` (~200 B), and `LeafPage`. With only a few test files, the `LeafPage` is tiny; when `PutBatch` writes 10,000 small files, they are packed together into just a few `256 KB–1 MB` leaf pages.
2. **Files `< 16 KB` are inlined** directly inside the `LeafPage` rather than creating separate objects.
3. **Why was a 20 KB test file also tiny?** If your test file was repeated characters (e.g. `"A" * 20480`), Zstd compressed those 20,480 identical bytes down to **tens of bytes** inside the Pack! Upload a real image (`.jpg`/`.png`) or random bytes to see a full-sized Pack or striped chunk in `chunks/`.

---

### 6. Object stores (S3 / R2) already have bucket versioning—why does Astarex implement its own?

Four reasons:
1. **Cross-backend consistency**: Local disks, home NAS, WebDAV, and consumer drives lack S3 versioning, and R2 leaves it off by default.
2. **Files ≠ Objects**: Tiny files are inlined in index pages and medium files are packed together in Packs—one S3 object can hold hundreds of logical files, so bucket versioning cannot roll back an individual file.
3. **Atomic directory commits & prefix rollback**: Bucket versioning is per-object only; it cannot commit 100 files atomically in one `PutBatch` or roll back `/.agents/` to a `snapshotID` while preserving concurrent edits in `/docs/`.
4. **Zero silent overwrites**: Multi-device concurrent writes rely on `If-Match: ETag` CAS on `root.json` and 3-way Merkle merges.

---

### 7. Why does `ax mcp serve` hang without returning? What happens when a UCAN token expires?

- **`ax mcp serve` waiting is expected**: By default it runs as a long-lived `stdio` MCP server waiting for JSON-RPC messages (press `Ctrl+C` to exit). For one-off shell tests, pipe a JSON-RPC request into stdin (see [Developer Guide](DEV_GUIDE.md#42-testing-stdio-mode-non-blocking-pipe)) or use `--http 127.0.0.1:8090`.
- **On token expiry**: Once `--ttl` elapses, offline verification immediately rejects requests with `unauthorized: auth: token expired` without contacting any central server. The server process stays running; issue a new token to continue.

---

### 8. How do I run `ax` without `.\` in PowerShell, and why don't persistent env vars show up in a new IDE terminal tab?

- **Run `ax` globally**: Run `go install ./cmd/ax` from the repo root and ensure `%USERPROFILE%\go\bin` is in your `PATH`.
- **IDE terminal caching**: `[Environment]::SetEnvironmentVariable(..., "User")` writes to the Windows registry, but new terminal tabs inside an IDE (VS Code / Antigravity) inherit the parent IDE process's old environment. Restart the IDE (or open a standalone terminal from the Start Menu), or sync them in the current shell with `[Environment]::GetEnvironmentVariable(..., "User")`.
