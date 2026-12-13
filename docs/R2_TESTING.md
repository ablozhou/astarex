# astarex test readiness and Cloudflare R2 walkthrough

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

Use a dedicated PowerShell 7.1+ session in the repository root. Run the project binary as `.\ax.exe` throughout. A globally installed `ax` may be older. To build from source, use the Go version in [go.mod](../go.mod).

```powershell
go build -o .\ax.exe ./cmd/ax
if ($LASTEXITCODE -ne 0) { throw "Build failed" }
.\ax.exe --help
```

Check that help lists `r2 check` and `init --r2-bucket`. For a local-only run, use the following block and skip to section 5. For R2, skip this block and continue with section 3.

```powershell
$env:ASTAREX_HOME = Join-Path ([IO.Path]::GetTempPath()) ("ax-test-" + [guid]::NewGuid())
.\ax.exe init --user andy
if ($LASTEXITCODE -ne 0) { throw "Local initialization failed" }
```

## 3. Check a private R2 bucket

Create a dedicated private Standard bucket. Follow [Cloudflare's R2 credentials guide](https://developers.cloudflare.com/r2/api/tokens/) to grant **Object Read & Write** for that bucket only. Have the Cloudflare account ID, S3 Access Key ID and S3 Secret Access Key ready. Enter them locally. Keep credentials out of chat, command arguments, screenshots and source control.

```powershell
$env:ASTAREX_R2_ACCOUNT_ID = Read-Host "Cloudflare account ID"
$env:ASTAREX_R2_ACCESS_KEY_ID = Read-Host "R2 Access Key ID" -MaskInput
$env:ASTAREX_R2_SECRET_ACCESS_KEY = Read-Host "R2 Secret Access Key" -MaskInput
$bucket = Read-Host "Private R2 bucket name"
```

Temporary credentials also require `$env:ASTAREX_R2_SESSION_TOKEN`. Use `Read-Host -MaskInput` to set it. For an EU bucket, add `--jurisdiction eu` to the check and `--r2-jurisdiction eu` to initialization. For FedRAMP, substitute `fedramp` for `eu`.

```powershell
.\ax.exe r2 check --bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 check failed. Stop before initialization." }
```

**Pass condition.** The CLI prints `R2 check passed`. It creates a random object under `astarex-probe/`, checks duplicate creation and stale ETag rejection, updates the object, reads a byte range, lists the key and attempts cleanup. These requests count toward bucket usage. The check does not create an astarex account.

## 4. Initialize a new R2 space once

Choose a new, persistent local directory. This procedure creates a new space and leaves existing local spaces in place. It does not migrate their files.

```powershell
$env:ASTAREX_HOME = Join-Path $HOME ".astarex-r2-test"
if (Test-Path -LiteralPath $env:ASTAREX_HOME) { throw "Choose a new test home or reopen the existing one." }
.\ax.exe init --user andy --r2-bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 initialization failed" }
```

Look for `home_pool=r2-primary`. Initialization repeats the bucket check and rejects an existing remote root for the same username. Cloud homes do not support `--force`.

**Back up the local home.** R2 holds the encrypted index and default single-copy files. The local home holds the account records, signed topology, keys and a backup for vault data. The active keys are stored locally as plaintext hex. Protect the directory and keep an encrypted copy on separate media. R2 credentials alone cannot recover the space.

## 5. Verify file placement and encryption

Run these checks in the new test space. The examples use `ax://~/` to address the current user. New accounts encrypt metadata by default. File contents, including files under `/.agents`, default to plaintext unless you request encryption or set a [file or directory policy](KEYS.md#2-metadata-boundaries).

```powershell
"hello astarex" | .\ax.exe put - ax://~/test/hello.txt
if ($LASTEXITCODE -ne 0) { throw "Plain upload failed" }
.\ax.exe ls ax://~/test/
.\ax.exe stat ax://~/test/hello.txt
.\ax.exe locate ax://~/test/hello.txt
.\ax.exe get ax://~/test/hello.txt
```

Expect `hello.txt` in the listing, `Encrypted` set to `false`, and `hello astarex` on readback. On R2, `primary_provider` should be `cloudflare-r2`. The local-only run uses a local provider.

```powershell
"sample private text" | .\ax.exe put --encrypt - ax://~/test/private.txt
if ($LASTEXITCODE -ne 0) { throw "Encrypted upload failed" }
.\ax.exe stat ax://~/test/private.txt
.\ax.exe get ax://~/test/private.txt
```

Expect `Encrypted` set to `true` and an `Encryption` object containing `algorithm` (`AES-256-GCM`), `version` and `key_id`. The CLI decrypts the file locally and prints `sample private text`.

## 6. Verify directory recovery

This check creates a unique test directory and deletes only that directory. Run the block in the same shell. The first deletion should report `directory is not empty`. The second deletion returns the previous snapshot ID.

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

## 7. Reopen the space and record results

Record the path printed by `$env:ASTAREX_HOME` before closing the dedicated shell. In a new shell, return to the repository root and set `ASTAREX_HOME` to that same path. For R2, also re-enter the key variables from section 3. Skip initialization. Run `.\ax.exe get ax://~/test/private.txt` and confirm that it prints `sample private text`.

| Symptom | What to check |
| --- | --- |
| Unknown command or flag | Run `.\ax.exe --help` from the repository root and rebuild if necessary. |
| R2 authentication or access failure | Check the account ID, bucket name, jurisdiction, key pair, bucket permissions and any temporary session token. |
| Existing account root | Reopen the original local home or use a different test username or bucket. Preserve any partial home until you understand the failure. |
| Backup publication pending | The primary write committed. Follow [vault recovery instructions](DEV_GUIDE.md#22-write-and-recovery-outcomes) before retrying. |

When reporting a failure, include the step, exit code, sanitized error and expected result. Remove credentials, authorization headers, private paths and account identifiers.

## 8. Remaining work

1. Verify the full workflow against live R2, including reopening the space and checking actual request counts.
2. Add master-password protection and key rotation. Two-factor authentication remains a design option.
3. Define snapshot retention and garbage collection before physically removing historical objects.
4. Reduce repeated reads through bounded caching and incremental index updates. Add usage and cost reporting.
5. Validate demand for enterprise identity, group access and attribute-based policies before expanding that scope.
