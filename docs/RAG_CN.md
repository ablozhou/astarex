# 知识检索与第三方 RAG 接入

[English](RAG.md) · [资料管理](KNOWLEDGE_CN.md) · [架构](ARCHITECTURE_CN.md)

## 1. 导入与检索

在已初始化的 AXM1 账号执行。首次示例使用一份 UTF-8 会议转写稿，其中包含“知识库同步”。时间或页码由调用方提供。

```sh
ax kb create personal
ax kb add --id meeting-42 --locator "00:01:32" personal ./meeting.txt
ax kb index personal
ax kb search --top-k 5 personal "知识库同步"
ax kb list personal
ax kb fetch --revision <REV> personal meeting-42
```

命令输出 JSON。用命中的 `revision` 替换 `<REV>`。命中包含来源 URI、来源 ID、修订、片段 ID、分数、正文、可选位置和 UTF-8 字节范围 `[start,end)`。若内容已更新，按旧修订取回会报冲突，需重新查询。时间是整份输入的位置标签，分秒级引用可按发言段分别导入。

```sh
ax kb add personal ./notes
ax kb add --id meeting-42 --expected <REV> personal ./edited.txt
ax kb delete --expected <REV> personal meeting-42
```

目录导入递归接受 txt、md、markdown、srt、vtt，以相对路径为来源 ID。跳过点开头的子目录和文件，拒绝链接和特殊文件。单文件按非空 UTF-8 文本读取，最多 2 MiB，批次最多 16 MiB，清单最多 4 MiB。只导入可信文本目录。PDF、图片和录音须先由上层提取文本。普通 `ax put` 和 `ax sync` 不触发收录。

同一 ID、正文和位置重复导入不会重复提交。修改时重新传入需保留的 locator。目录中缺少文件不会触发删除。删除命令移除当前托管文本和清单条目，历史快照仍可能保留原文。建议为每个集合使用独占、策略一致的 standard 或 vault 目录。正文位于 `ax://~/knowledge/<collection>/sources/<source_id>`，首版清单位于同集合的 `.astarex/manifest.json`，由 Fabric 加密并在同一次条件提交中发布。直接改写正文会导致校验失败，应重新收录。

## 2. 持久增量索引

内置检索使用 SQLite FTS5 和 BM25。每个片段最多 480 个 Unicode 码点，相邻片段重叠 64 个。汉字按字切分，连续汉字按短语搜索。空格分开的词默认取并集，查询字符串内的双引号组合短语。结果按片段返回，同一资料可以有多个命中。

| 操作 | 发生的工作 |
| --- | --- |
| `ax kb index personal` | 提前建索引或应用增量，报告 indexed、removed、reused。一次修订计为移除旧版并写入新版。 |
| 首次搜索 | 当前权限范围还没有索引时建立本地索引。 |
| 后续搜索及重启 | 比对获准来源及修订，未变来源跳过分词和索引写入。只为新增和变化的来源读取正文建索引，移除不再有效的条目。最后读取命中来源复核引用。 |
| `ax kb rebuild personal` | 显式全量重建当前账号的本地索引，不改写 Fabric 原文。 |

索引保存在 `ASTAREX_HOME/cache/rag/<集合哈希>/<范围哈希>.sqlite`。集合哈希包含规范账号和域。MCP 的范围包含受众和授权列表，和账号直接调用分别建索引。不同授权第一次使用时各自建库。权限过滤在排名前执行。索引更新与排名使用同一事务，失败回滚。搜索仍需核对集合清单和来源元数据。大集合和大量权限组合需要评估元数据开销与本机空间。

FTS5 使用无正文模式，磁盘仍有词项、位置和来源标识，**本机 SQLite 缓存未加密**。只放在受保护的本机目录，避免将缓存目录同步给其他主体。删除或撤权后，未再访问的缓存可能保留旧索引信息。停止使用该缓存的进程后可清除对应的本机索引，下次自动重建。不要删除 Fabric 清单。

## 3. MCP

由宿主创建集合。示例为 `andy@local` 的只读授权，可缩小到单个来源的完整 URI。

```sh
ax token issue --with "ax://andy@local/knowledge/personal/sources/*" --can ax/read
ax mcp serve --stdio --token <TOKEN>
```

| 工具 | 参数 | 来源权限 |
| --- | --- | --- |
| knowledge_ingest | collection、source_id、text，可选 locator、expected_revision | ax/write |
| knowledge_list | collection | ax/read |
| knowledge_search | collection、query，可选 top_k，默认 5，范围 1 至 100 | ax/read |
| knowledge_fetch | collection、source_id，可选 revision | ax/read |
| knowledge_delete | collection、source_id，可选 expected_revision | ax/admin |

```json
{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"knowledge_search","arguments":{"collection":"personal","query":"知识库同步","top_k":3}}}
```

## 4. 适配接口

| Go 接口 | 适用方式 |
| --- | --- |
| `rag.IndexedRetriever` | 有持久索引的实现。接收获准来源和修订，通过受限加载函数按需获取片段。每次只对当前获准集合排名。 |
| `rag.Retriever` 或 `rag.RetrieverFunc` | 无状态检索器或重排器。每次接收全部获准片段，返回按顺序排列的 ID 和分数。 |
| `rag.Generator` 或 `rag.GeneratorFunc` | 仅由可信 Go 宿主显式传给 `Service.Ask`。根据命中生成回答并给出引用 ID。 |

```go
svc := knowledge.Service{Client: client, Indexed: myIndex}
hits, err := svc.Search(ctx, "personal", question, 5)
```

上述为账号所有者示例。受限宿主必须设置 `Authorize`，并按受众和授权设置稳定的 `Scope`。只选一种检索接口，均为空时使用内置增量索引。更换为无状态实现时设置 `Retriever`。需要生成答案时调用 `svc.Ask(ctx, "personal", question, 5, myGenerator)`。生成前后校验引用，拒绝未知或重复 ID 及已变更的来源。引用有效不保证答案的推理正确。默认 CLI 与 MCP 只返回检索结果。

## 5. HTTP 适配器

```sh
ax kb search --rag-url http://127.0.0.1:9090/retrieve personal "知识库同步"
```

也可由宿主在 `ax mcp serve` 启动时设置同名参数。仅允许 HTTPS 或回环 HTTP，不跟随重定向。**启用即向该服务发送查询及全部获准片段的明文**，每次查询最多 16 MiB 来源正文。此方式适合小集合。大集合优先用增量接口。仅配置可信且获准接收资料的服务。客户端不转发 UCAN 或存储凭据。第三方服务需适配以下 JSON 契约。

```json
{"collection":"ax://andy@local/knowledge/personal","query":"知识库同步","top_k":5,"passages":[{"id":"p1","source_id":"meeting-42","revision":"r1","start":0,"end":15,"text":"知识库同步"}]}
```

```json
{"candidates":[{"id":"p1","score":0.91}]}
```

示例 ID 已简写。服务必须原样返回请求中的片段 ID。Astarex 从当前 Fabric 版本重新取回正文，拒绝无效候选和失效授权。接口失败会报错，不自动转发给其他服务。尚未内置 Embedding 模型、向量检索、混合检索或长期记忆管理。
