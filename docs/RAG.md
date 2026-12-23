# Knowledge retrieval and RAG integration

[中文](RAG_CN.md) · [Document management](KNOWLEDGE.md) · [Architecture](ARCHITECTURE.md)

## 1. Import and retrieve

Start with an initialized AXM1 account and a UTF-8 meeting transcript containing "storage". The caller supplies page or time labels.

```sh
ax kb create personal
ax kb add --id meeting-42 --locator "00:01:32" personal ./meeting.txt
ax kb index personal
ax kb search --top-k 5 personal "storage"
ax kb list personal
ax kb fetch --revision <REV> personal meeting-42
```

Commands return JSON. Substitute the hit's revision for `<REV>`. Hits include URI, source ID, revision, passage ID, score, text, optional locator and half-open UTF-8 byte offsets. Fetch rejects stale revisions. Query again if the text changed. A locator applies to the whole input. Import individual utterances for precise timestamps.

```sh
ax kb add personal ./notes
ax kb add --id meeting-42 --expected <REV> personal ./edited.txt
ax kb delete --expected <REV> personal meeting-42
```

Directory imports recursively accept txt, md, markdown, srt and vtt with relative paths as source IDs. Dot-prefixed children are skipped. Links and special files are rejected. Single files must be nonempty UTF-8 text. Limits are 2 MiB per source, 16 MiB per batch and 4 MiB per manifest. Only import trusted directories. Extract text from PDFs, images or recordings upstream. Ordinary `ax put` and `ax sync` do not ingest documents.

Identical IDs, content and locators skip publication. Supply the locator again to preserve it during edits. Missing directory entries never imply deletion. Delete removes the current managed text and manifest entry. Historical snapshots may retain older content. Use a dedicated subtree under a uniform standard or vault policy. Fabric encrypts `ax://~/knowledge/<collection>/sources/<source_id>` and the collection's `.astarex/manifest.json` in one guarded commit. Reingest after out-of-band edits to resolve digest conflicts.

## 2. Persistent incremental search

The built-in SQLite FTS5 index ranks by BM25. Passages span up to 480 Unicode code points with a 64-code-point overlap. Contiguous Han characters form phrases after character tokenization. Space-separated terms use OR. Double quotes within the query group a phrase. One source can yield multiple passages.

| Operation | Work |
| --- | --- |
| `ax kb index personal` | Prewarm or reconcile. Reports indexed, removed and reused counts. Updating a source removes the previous revision and indexes the new one. |
| First search | Builds an index if this scope has none. |
| Later searches and restarts | Compare authorized source revisions. Skip tokenization and index writes for unchanged inputs. Load only new or changed sources for indexing and remove obsolete entries. Reread matching sources for verification. |
| `ax kb rebuild personal` | Force a full local rebuild for the current account. Leave Fabric sources unchanged. |

The cache lives at `ASTAREX_HOME/cache/rag/<collection-hash>/<scope-hash>.sqlite`. The canonical collection URI includes the domain and account. MCP partitions include audience and grants and are separate from the owner's cache. Each new scope starts cold. Filter before ranking. Reconciliation and ranking use one transaction that rolls back on failure. Each search still checks the manifest and source metadata. Account for metadata overhead and disk usage when supporting large collections or many scopes.

FTS5 uses a contentless table. **The local SQLite cache is unencrypted** and still contains terms, positions and source identifiers. Protect the home directory. Keep caches out of shared sync jobs. Inactive caches may retain index information after removal or revocation. Stop processes using the cache before clearing local index files. The next search rebuilds them. Keep Fabric manifests intact.

## 3. MCP

Create the collection as the host. This read grant for `andy@local` can be narrowed to a single exact source URI.

```sh
ax token issue --with "ax://andy@local/knowledge/personal/sources/*" --can ax/read
ax mcp serve --stdio --token <TOKEN>
```

| Tool | Parameters | Source permission |
| --- | --- | --- |
| knowledge_ingest | collection, source_id, text, optional locator and expected_revision | ax/write |
| knowledge_list | collection | ax/read |
| knowledge_search | collection, query, optional top_k from 1 to 100, default 5 | ax/read |
| knowledge_fetch | collection, source_id, optional revision | ax/read |
| knowledge_delete | collection, source_id, optional expected_revision | ax/admin |

```json
{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"knowledge_search","arguments":{"collection":"personal","query":"storage","top_k":3}}}
```

## 4. Provider interfaces

| Go interface | Contract |
| --- | --- |
| `rag.IndexedRetriever` | Persistent providers receive allowed source revisions and a restricted loader for on-demand text. Rank only within the current grant set. |
| `rag.Retriever` or `rag.RetrieverFunc` | Stateless rankers receive all authorized passages per query and return ordered IDs and scores. |
| `rag.Generator` or `rag.GeneratorFunc` | A trusted Go host explicitly supplies a generator to `Service.Ask`. It receives selected passages and returns an answer with citation IDs. |

```go
svc := knowledge.Service{Client: client, Indexed: myIndex}
hits, err := svc.Search(ctx, "personal", question, 5)
```

This example assumes account-owner privileges. Restricted hosts must set `Authorize` and a stable `Scope` based on audience and grants. Select one retrieval interface. Leaving both unset selects the built-in incremental index. Use `Retriever` for stateless providers. For a generated answer, call `svc.Ask(ctx, "personal", question, 5, myGenerator)`. Citations are verified before and after generation. Unknown, duplicate and stale references fail. Valid references do not establish factual accuracy. CLI and MCP return retrieval results only.

## 5. HTTP bridge

```sh
ax kb search --rag-url http://127.0.0.1:9090/retrieve personal "storage"
```

Hosts can also set the flag at `ax mcp serve` startup. Use HTTPS or loopback HTTP. Redirects are refused. **Enabling this option sends the query and all authorized passages in plaintext to the selected service**, up to 16 MiB of source text per query. Prefer the indexed interface for larger collections. Only use a trusted service approved for these documents. No UCAN or pool credentials are forwarded. Implement this JSON contract in the provider bridge.

```json
{"collection":"ax://andy@local/knowledge/personal","query":"storage","top_k":5,"passages":[{"id":"p1","source_id":"meeting-42","revision":"r1","start":0,"end":7,"text":"storage"}]}
```

```json
{"candidates":[{"id":"p1","score":0.91}]}
```

IDs are abbreviated. Echo exact passage IDs from the request. Astarex resolves text from current Fabric sources and rejects invalid candidates and expired access. Provider errors propagate without forwarding data to another service. Built-in embedding models, vector search, hybrid ranking and long-term memory operations remain planned.
