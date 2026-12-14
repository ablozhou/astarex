# astarex keys, metadata and cloud access

English · [简体中文](KEYS_CN.md)

## 1. Current implementation

`ax init --user` selects an account name and prompts for a master password by default. The random 32-byte master key is stored as AXK1 ciphertext in local `master.key` and published to the primary pool at `vault/keys/<user_hash>.axk`. PBKDF2-HMAC-SHA256 (600,000 iterations, random 16-byte salt) derives a wrapping key; AES-256-GCM protects the master key with format, domain and username as authenticated data. Neither the password nor the plaintext master key is uploaded. Storage access credentials remain separate.

Each command unlocks the key into process memory as needed. A shared unlock agent and idle locking are not implemented. Go runtime copies, password strings, swap and crash dumps prevent a guarantee of complete memory erasure. `domain.key` remains a plaintext signing key. The local host and metadata cache are trusted; do not expose the active home to restricted agents.

For automation, init/recover/key protect accept `--key-password-file PATH`; ordinary commands use `ASTAREX_KEY_PASSWORD_FILE`. Protect that file separately and keep it outside uploaded folders. Existing plaintext keys remain readable. `ax key protect` publishes the encrypted key and account metadata before replacing the local key file; it cannot erase plaintext keys in old backups. `--legacy-plaintext-key` explicitly creates a compatibility account.

On a new device, run `ax recover --user NAME --domain DOMAIN --r2-bucket BUCKET` and enter the master password. `--local-pool DIR` is also supported. Password recovery requires a previously published AXK1 object. `--master-key-file` accepts encrypted keys and legacy hex keys; explicit raw-key recovery retains the legacy local format. `ax meta sync` publishes account metadata and the encrypted key; file indexes commit with ordinary file writes.

The AXB1 archive created by `ax init --force` includes both keys, configuration, signed topology, account records and local pools. A 16-byte random salt and PBKDF2-HMAC-SHA256 with 600,000 iterations derive a 32-byte key from the backup passphrase. AES-256-GCM protects each file and the manifest separately with a fresh nonce and format and entry identifiers as associated data. Recovery requires the complete archive, its original passphrase and the original home path. The archive contains no passphrase. Losing the passphrase without another copy makes the archive unrecoverable. See the [developer guide](DEV_GUIDE.md).

## 2. Metadata boundaries

New signed accounts specify `metadata_format=AXM1`. The client derives a purpose-specific per-account metadata key from the local master key. AES-256-GCM protects roots, commits, tree manifests and pages with separate associated data and fresh nonces. Immutable metadata CIDs identify ciphertext. Root CAS still uses the backend ETag. Legacy accounts retain their original format and default content policy. Upgrading does not rewrite historical objects. Use updated clients with new accounts.

**All new-account file contents default to unencrypted**, including `/.agents`. The vault class controls replication and recovery. An object reader can inspect unencrypted bytes and correlate formats, known content or timing. Hiding names does not guarantee anonymity. Encrypt sensitive content before sending it to untrusted storage.

Use `ax put --encrypt ./tax.pdf ax:///docs/tax.pdf` for an individual file. For persistent rules, add these keys to `$ASTAREX_HOME/policy.yaml`. They also work on their own.

```yaml
encrypt_files: ["/docs/tax.pdf"]
encrypt_directories: ["/private", "/.agents/secrets"]
```

File selectors match exact paths. Directory selectors cover complete path segments recursively. The `Encrypted` field in `ax stat` describes file bytes. Overwriting a protected file preserves encryption, including agent updates. Rules apply to subsequent writes. Existing objects and snapshots are unchanged. Configure all writers consistently. The trusted MCP host authorizes a request before decrypting the requested record. It retains all keys and passwords. Authorized agents receive plaintext, so control forwarding to external models separately.

**File keys.** Each encrypted file version in AXM1 gets a random 256-bit data encryption key (DEK). Chunks use independent nonces. A purpose-specific key encryption key (KEK) derived from the local master wraps the DEK. The index stores `version`, `algorithm`, `key_id` and `wrapped_key` under `encryption`. Only the first three appear in `ax stat`. The identifier fingerprints the KEK. Each version records its own format independently of the directory policy. Old encrypted entries report `legacy-master`.

Future KEK rotation can rewrap DEKs and update metadata while retaining file bytes. A compromised DEK requires fresh keys and re-encryption of affected content. The current implementation has one active master key. Automatic rotation and a historical keyring are future work.

| Data | Current behavior | Recommended trade-off |
| --- | --- | --- |
| Private file bytes | Unencrypted by default with file and directory opt-in | Keep random nonces and independent authentication for range reads. |
| Paths, names, plaintext digests, path ranges and policy labels | AXM1 encrypts these fields. Old indexes and messages can contain paths. | Full-tree loads remain. Move to on-demand reads and cache decrypted pages on trusted clients. Avoid public lookup keys derived from plaintext names. |
| Vault recovery | New AXR1 records bind encrypted metadata to the account and recovery path | Preserve generation listing. Fail on an unreadable highest visible generation. |
| Bootstrap and CAS | Signed topology, account records and object IDs remain visible. AXM1 encrypts root contents | Expose only routing fields. Check a persisted generation watermark. Store credentials separately. |
| Object routing | Object CIDs, sizes, timestamps and traffic patterns can be visible | Retain range access and ciphertext addressing. Padding and batching can reduce leakage at a cost in bytes and requests. |
| Public content | Default /public policy allows plaintext | Publish a separate public index that cannot expose private paths. |

Trusted rollback protection and selective page loading are planned. CID checks detect mismatches against known references. A provider that can substitute the entire chain or hide objects can still present an earlier state. Keep independent backups and trusted client checkpoints.

## 3. Master password implementation and next steps

Password wrapping, remote encrypted keys, password recovery and legacy-key migration are implemented. Never replace the master key manually. Backup passphrases remain separate. The following full design still requires Argon2id, stable account IDs, password changes, recovery codes, OS key storage and multi-pool key replication. Currently key objects are published only to the primary pool, and conflicting envelopes are never overwritten.

In this proposal, the user enters an account identifier and one master password. The client derives an unlock key from the password and uses it to unwrap the account key. The platform stores authentication verifiers, key derivation parameters, a random salt and the wrapped account key. The master password and unwrapped account key stay on the client.

1. Generate a random account key. Derive an unlock key with Argon2id, separating authentication and wrapping purposes. Use a stable account ID so renaming an account does not change its keys.
2. Wrap distinct content, metadata and signing keys. Share directory keys with members using their public keys, keeping the account key private.
3. Use a device keystore for trusted unlock. Offer passkeys or a second factor for new devices, permission changes and recovery. Online checks cannot prevent offline guesses against a stolen archive.
4. Rewrap the account key for routine password changes. Rotate affected keys and migrate data after compromise. An offline backup can retain the original password wrapper and KDF parameters or use a separate export passphrase. A platform login reset must not unlock old content. Provision a separately stored recovery key.
5. Support old readers during migration by retaining old objects. Validate versioned replacements before switching the root with CAS. Keep the keys required for snapshots and plan cleanup of older plaintext metadata and backups.

## 4. Cloud ownership

Self-managed users bring their own cloud account or local pool. In a proposed managed service, the platform owns the cloud tenancy, billing and quotas. Users have only an astarex account. A broker obtains temporary credentials for a specific user and device. Trusted clients transfer ciphertext directly without sending decryption keys to the platform. The provider can still observe traffic, withhold access or delete objects.

- [S3 Access Grants](https://docs.aws.amazon.com/AmazonS3/latest/userguide/access-grants-credentials.html) and [R2 temporary credentials](https://developers.cloudflare.com/r2/api/s3/temporary-credentials/) support scoped sessions. The SDK includes `PoolCredential.SessionToken` in SigV4. Issuance, refresh, quotas and a hosted identity service are future work.
- Current keys include shared `chunks/<cid>` objects. Before hosting multiple tenants, isolate all chunks, indexes and recovery objects by tenant prefix or bucket. Do not grant an entire shared bucket to a tenant.
- Cloud policies govern physical objects. UCAN governs logical resources. A whole-Pack grant cannot express single-file access. Restricted agents use a trusted host that retains storage credentials and keys and returns only authorized records.
