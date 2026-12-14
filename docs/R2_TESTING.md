<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# astarex test readiness and Cloudflare R2 walkthrough

English · [简体中文](R2_TESTING_CN.md)

**December 13, 2026 · Ready for testing with disposable data.** The local CLI and simulated R2 tests passed. A live R2 bucket still needs to pass the checks below. Keep an independent copy of any important files.

## 1. What has been verified

| Area | Result |
| --- | --- |
| Core reliability | All 10 P0 fixes are implemented. They cover initialization, configuration validation, concurrent writes, conflict handling, integrity checks, rollback, vault recovery, agent authorization and isolation between domains. |
| Local CLI | Verified repeat initialization is rejected. Tested encrypted upload, empty directories, recursive deletion and recovery from a snapshot. |
| Local backup | An offline `ax init --force` creates a timestamped, passphrase-protected backup and verifies it before resetting a local space. [Restore instructions](DEV_GUIDE.md#21-offline-reset-and-restore) |
| R2 integration | Simulated tests cover conditional writes, range reads, credentials, existing account protection, reopening a space and rollback. Live permissions, network behavior and billing remain unverified. |
| Build and tests | All 11 Go packages passed on Windows. `go vet ./...` and `go mod verify` passed. Linux and macOS builds cross-compiled. The race detector has not run locally. |

## 2. Prepare a test environment

Use a dedicated terminal in the repository root and run the binary built from source (`./ax` on Linux/macOS, `.\ax.exe` on Windows) so an older global `ax` is not used. For the required Go version, see [go.mod](../go.mod).

**Linux / macOS (bash / zsh)**

```sh
go build -o ./ax ./cmd/ax
./ax --help
```

**Windows (PowerShell 7.1+)**

```powershell
go build -o .\ax.exe ./cmd/ax
if ($LASTEXITCODE -ne 0) { throw "Build failed" }
.\ax.exe --help
```

Check that help lists `r2 check` and `init --r2-bucket`. For a local-only run, use the block below and skip to section 5. For R2, skip this block and continue with section 3.

**Linux / macOS**

```sh
export ASTAREX_HOME="$(mktemp -d)"
./ax init --user andy
```

**Windows (PowerShell)**

```powershell
$env:ASTAREX_HOME = Join-Path ([IO.Path]::GetTempPath()) ("ax-test-" + [guid]::NewGuid())
.\ax.exe init --user andy
if ($LASTEXITCODE -ne 0) { throw "Local initialization failed" }
```

## 3. Check a private R2 bucket

Create a dedicated private Standard bucket. Follow [Cloudflare's R2 credentials guide](https://developers.cloudflare.com/r2/api/tokens/) to grant **Object Read & Write** for that bucket only. Have the Cloudflare account ID, S3 Access Key ID and S3 Secret Access Key ready. Enter them locally and keep credentials out of chat, command arguments, screenshots and source control.

### 3.1 Session-only environment variables

**Linux / macOS (bash / zsh)**

```sh
read -r -p "Cloudflare account ID: " ASTAREX_R2_ACCOUNT_ID
read -r -s -p "R2 Access Key ID: " ASTAREX_R2_ACCESS_KEY_ID; echo
read -r -s -p "R2 Secret Access Key: " ASTAREX_R2_SECRET_ACCESS_KEY; echo
read -r -p "Private R2 bucket name: " bucket
export ASTAREX_R2_ACCOUNT_ID ASTAREX_R2_ACCESS_KEY_ID ASTAREX_R2_SECRET_ACCESS_KEY
```

**Windows (PowerShell)**

```powershell
$env:ASTAREX_R2_ACCOUNT_ID = Read-Host "Cloudflare account ID"
$env:ASTAREX_R2_ACCESS_KEY_ID = Read-Host "R2 Access Key ID" -MaskInput
$env:ASTAREX_R2_SECRET_ACCESS_KEY = Read-Host "R2 Secret Access Key" -MaskInput
$bucket = Read-Host "Private R2 bucket name"
```

### 3.2 Persistent environment variables (survive reboots / new terminals)

**Linux / macOS**

Append to `~/.zshrc` (default on macOS) or `~/.bashrc` (Linux), then run `source ~/.zshrc` (or `source ~/.bashrc`):

```sh
export ASTAREX_R2_ACCOUNT_ID="<32-char Account ID>"
export ASTAREX_R2_ACCESS_KEY_ID="<Access Key ID>"
export ASTAREX_R2_SECRET_ACCESS_KEY="<Secret Access Key>"
export ASTAREX_HOME="$HOME/.axstore"
```

**Windows (PowerShell)**

```powershell
[Environment]::SetEnvironmentVariable("ASTAREX_R2_ACCOUNT_ID", "<32-char Account ID>", "User")
[Environment]::SetEnvironmentVariable("ASTAREX_R2_ACCESS_KEY_ID", "<Access Key ID>", "User")
[Environment]::SetEnvironmentVariable("ASTAREX_R2_SECRET_ACCESS_KEY", "<Secret Access Key>", "User")
[Environment]::SetEnvironmentVariable("ASTAREX_HOME", (Join-Path $HOME ".axstore"), "User")
```

> Open a **new terminal** for persistent variables to take effect. To clean up later, set them to `""` on Windows or remove the lines from `~/.zshrc` / `~/.bashrc`.

### 3.3 Run the R2 probe check

Temporary credentials also require `ASTAREX_R2_SESSION_TOKEN`. For an EU bucket, add `--jurisdiction eu` to the check and `--r2-jurisdiction eu` to initialization. For FedRAMP, substitute `fedramp` for `eu`.

**Linux / macOS**

```sh
./ax r2 check --bucket "$bucket"
```

**Windows (PowerShell)**

```powershell
.\ax.exe r2 check --bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 check failed. Stop before initialization." }
```

**Pass condition.** The CLI prints `R2 check passed`. It creates a random object under `astarex-probe/`, checks duplicate creation and stale ETag rejection, updates the object, reads a byte range, lists the key and attempts cleanup. These requests count toward bucket usage. The check does not create an astarex account.

## 4. Initialize a new R2 space once

Choose a new, persistent local directory. This procedure creates a new space and leaves existing local spaces in place. It does not migrate their files.

**Linux / macOS**

```sh
export ASTAREX_HOME="$HOME/.axstore"
./ax init --user andy --r2-bucket "$bucket"
```

**Windows (PowerShell)**

```powershell
$env:ASTAREX_HOME = Join-Path $HOME ".axstore"
if (Test-Path -LiteralPath $env:ASTAREX_HOME) { throw "Choose a new test home or reopen the existing one." }
.\ax.exe init --user andy --r2-bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 initialization failed" }
```

Look for `home_pool=r2-primary` in the output, for example:

```text
Index metadata is encrypted. File contents, including /.agents, are unencrypted by default. Use ax put --encrypt for private data.
Keep a protected offline copy of this home. R2 alone cannot restore your keys, account configuration or local vault backup.
Initialized Astarex at C:\Users\abloz\.axstore
Default account: ax://andy@local/ (user_hash=769d7462e32c, home_pool=r2-primary)
```

Initialization repeats the bucket check and rejects an existing remote root for the same username. Cloud homes do not support `--force`. Note that `ASTAREX_HOME` is Astarex's internal config and key directory—keep it empty before `init` rather than placing user files inside it.

> **About `--user`**: Here `andy` is **neither your OS username nor your Cloudflare R2 account name**—it is your **Astarex logical username** (corresponding to `ax://andy@local/...`). You can pick any name; Astarex hashes it with `BLAKE3` (`user_hash`) to isolate each user's index root (`index/<user_hash>/root.json`) inside the R2 bucket.

**Back up the local home.** R2 holds the encrypted index and default single-copy files. The local home holds the account records, signed topology, keys and a backup for vault data. The active keys are stored locally as plaintext hex. Protect the directory and keep an encrypted copy on separate media. R2 credentials alone cannot recover the space.

## 5. Verify file placement and encryption

Run these checks in the new test space. The examples use `ax://~/` to address the current user. New accounts encrypt metadata by default. File contents, including files under `/.agents`, default to plaintext unless you request encryption or set a [file or directory policy](KEYS.md#2-metadata-boundaries).

**Linux / macOS**

```sh
printf "hello astarex\n" | ./ax put - ax://~/test/hello.txt
./ax ls ax://~/test/
./ax stat ax://~/test/hello.txt
./ax locate ax://~/test/hello.txt
./ax get ax://~/test/hello.txt

printf "sample private text\n" | ./ax put --encrypt - ax://~/test/private.txt
./ax stat ax://~/test/private.txt
./ax get ax://~/test/private.txt

# Verify files >= 16 KB are written as Pack objects under chunks/ in R2
python3 -c 'print("A" * 20480, end="")' | ./ax put - ax://~/test/pack-test.txt
./ax stat ax://~/test/pack-test.txt
./ax locate ax://~/test/pack-test.txt
```

**Windows (PowerShell)**

```powershell
"hello astarex" | .\ax.exe put - ax://~/test/hello.txt
if ($LASTEXITCODE -ne 0) { throw "Plain upload failed" }
.\ax.exe ls ax://~/test/
.\ax.exe stat ax://~/test/hello.txt
.\ax.exe locate ax://~/test/hello.txt
.\ax.exe get ax://~/test/hello.txt

"sample private text" | .\ax.exe put --encrypt - ax://~/test/private.txt
if ($LASTEXITCODE -ne 0) { throw "Encrypted upload failed" }
.\ax.exe stat ax://~/test/private.txt
.\ax.exe get ax://~/test/private.txt

# Verify files >= 16 KB are written as Pack objects under chunks/ in R2
"A" * 20480 | .\ax.exe put - ax://~/test/pack-test.txt
if ($LASTEXITCODE -ne 0) { throw "Pack upload failed" }
.\ax.exe stat ax://~/test/pack-test.txt
.\ax.exe locate ax://~/test/pack-test.txt
```

Expect `hello.txt` with `Encrypted: false`, `private.txt` with `Encrypted: true` (`AES-256-GCM`), and `pack-test.txt` with `Layout: packed`. On R2, `primary_provider` should be `cloudflare-r2`, and `index/<user_hash>/root.json` plus `chunks/<cid>` should appear in your R2 bucket.

## 6. Verify directory recovery

This check creates a unique test directory and deletes only that directory. Run the block in the same shell. The first deletion should report `directory is not empty`. The second deletion returns the previous snapshot ID.

**Linux / macOS**

```sh
dir="ax://~/rollback-$(date +%s)/"
./ax mkdir "${dir}empty/"
printf "restore me\n" | ./ax put --encrypt - "${dir}note.txt"
./ax rmdir "$dir" || true
id="$(./ax rmdir -f "$dir")"
./ax rollback "$dir" "$id"
./ax ls "$dir"
./ax get "${dir}note.txt"
```

**Windows (PowerShell)**

```powershell
$dir = "ax://~/rollback-$([guid]::NewGuid())/"
.\ax.exe mkdir "${dir}empty/"
if ($LASTEXITCODE -ne 0) { throw "Directory creation failed" }
"restore me" | .\ax.exe put --encrypt - "${dir}note.txt"
if ($LASTEXITCODE -ne 0) { throw "Upload failed" }
.\ax.exe rmdir $dir
if ($LASTEXITCODE -eq 0) { throw "Unexpected removal of a nonempty directory" }
$id = .\ax.exe rmdir -f $dir
if ($LASTEXITCODE -ne 0 -or !$id) { throw "Check the deletion result before continuing" }
.\ax.exe rollback $dir $id
if ($LASTEXITCODE -ne 0) { throw "Rollback failed" }
.\ax.exe ls $dir
.\ax.exe get "${dir}note.txt"
```

Expect both `empty` and `note.txt` in the listing and `restore me` on readback. Deletion updates the current index. Historical objects can still occupy billable storage.

## 7. Reopen encrypted remote metadata on another device

File metadata (directory entries, file references and versions) is stored in the encrypted AXM1 index and committed remotely with file writes. `ax init` also publishes encrypted account metadata (configuration, signed topology, account record, signing key and policy) to `meta/<user_hash>.axm`. Run `ax meta sync` after changing this configuration. This is metadata publication, not a separate archive of the file index. The user's master key is not included in the new metadata object. Recovery can still read the old `bootstrap/<user_hash>.axb` format.

On a new device, supply R2 configuration and credentials, the original username/domain and the master password. New accounts publish a password-encrypted key at `vault/keys/<user_hash>.axk` and retain the same ciphertext locally. Migrate legacy accounts with `ax key protect` first. All required index and data objects must remain available; local-only data is not recovered. Recovery rebuilds local configuration and reads the live remote index without downloading all files.

**Linux / macOS**

```sh
export ASTAREX_HOME="$HOME/.axstore-device2"
./ax recover --user andy --r2-bucket "$bucket"
./ax get ax://~/test/private.txt
```

**Windows (PowerShell)**

```powershell
$env:ASTAREX_HOME = Join-Path $HOME ".axstore-device2"
.\ax.exe recover --user andy --r2-bucket $bucket
.\ax.exe get ax://~/test/private.txt
```

> Enter the master password interactively, or use `--key-password-file` / `ASTAREX_KEY_PASSWORD_FILE` for automation. Unmigrated legacy accounts can still explicitly use `--master-key-file` or `ASTAREX_MASTER_KEY`.

## 8. Reopen the space and record results

Record `ASTAREX_HOME` before closing the dedicated shell. In a new shell, return to the repository root, ensure `ASTAREX_HOME` and the R2 variables from section 3 are set (or loaded from your profile), and skip initialization. Run `./ax get ax://~/test/private.txt` (`.\ax.exe get ax://~/test/private.txt` on Windows) and confirm it prints `sample private text`.

| Symptom | What to check |
| --- | --- |
| Unknown command or flag | Run `./ax --help` (`.\ax.exe --help` on Windows) from the repository root and rebuild if necessary. |
| R2 authentication or access failure (403) | Check the account ID, bucket name, jurisdiction, key pair, bucket permissions (**Object Read & Write**), local system UTC clock, and any temporary session token. |
| Existing account root | Reopen the original local home or use a different test username or bucket. Preserve any partial home until you understand the failure. |
| Backup publication pending | The primary write committed. Follow [vault recovery instructions](DEV_GUIDE.md#22-write-and-recovery-outcomes) before retrying. |

When reporting a failure, include the step, exit code, sanitized error and expected result. Remove credentials, authorization headers, private paths and account identifiers.

## 8. Remaining work

1. Verify the full workflow against live R2, including reopening the space and checking actual request counts.
2. Add password changes, key rotation, recovery codes and Argon2id migration. Password-encrypted keys and remote password recovery are implemented. Two-factor authentication remains a design option.
3. Define snapshot retention and garbage collection before physically removing historical objects.
4. Reduce repeated reads through bounded caching and incremental index updates. Add usage and cost reporting.
5. Validate demand for enterprise identity, group access and attribute-based policies before expanding that scope.
