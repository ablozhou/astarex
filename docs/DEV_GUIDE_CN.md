<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# Astarex 开发与测试指南

[English](DEV_GUIDE.md) · 简体中文

本文档面向开发者与测试人员，详细说明 `ax` CLI 命令用途、本地存储目录结构、UCAN 授权令牌与 MCP 服务测试方法，以及自动化测试运行方式。

---

## 1. 环境准备与安装

- **环境要求**：Go `1.26.5` 或更高版本。
- **全局安装 `ax`（推荐）**：在仓库根目录执行以下命令后，可在任意目录直接运行 `ax`（Windows 下无需输入 `.\ax`）：

```sh
go install ./cmd/ax
```

> 若终端提示找不到 `ax`，请确认 `$(go env GOPATH)/bin`（Windows 为 `%USERPROFILE%\go\bin`）已在系统 `PATH` 中。临时生效可在 PowerShell 执行：`$env:Path += ";$(go env GOPATH)\bin"`。

- **隔离测试目录（`ASTAREX_HOME`）**：默认数据目录为 `~/.astarex`。建议测试时通过环境变量指向独立临时目录：

```powershell
# PowerShell
$env:ASTAREX_HOME = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString())
```

```sh
# Linux / macOS
export ASTAREX_HOME="$(mktemp -d)"
```

---

## 2. CLI 命令详解

| 命令 | 用途与目的 | 示例 |
| --- | --- | --- |
| `ax init` | 初始化本地域拓扑（`starmap.json`）、Ed25519 密钥、主加密密钥及默认账号（含 `local-primary` 与 `local-backup` 两个本地池）。 | `ax init --user andy --domain local` |
| `ax put` | 上传本地文件或标准输入（`-`）到 `ax://` 路径，按策略选择压缩、正文加密与存储布局。 | `echo "Hello" \| ax put - ax:///docs/hello.txt` |
| `ax r2 check` | 创建、检查并清理随机测试对象。 | `ax r2 check --bucket my-bucket` |
| `ax init --r2-bucket` | 新建 R2 主池和本地 vault 备池。 | `ax init --user andy --r2-bucket my-bucket` |
| `ax mkdir` | 显式保留目录，允许空目录。 | `ax mkdir ax:///work/` |
| `ax rmdir` | 默认仅删除空目录。`-f` 递归删除并输出删除前的快照 ID。 | `ax rmdir ax:///work/` |
| `ax ls` | 列出指定 `ax://` 目录下的子目录与文件。 | `ax ls ax:///docs/` |
| `ax stat` | 查看文件元数据（大小、布局类型 `inline`/`packed`/`striped`、是否加密、写入时的 `StarMapVersion`）。 | `ax stat ax:///docs/hello.txt` |
| `ax get` | 读取文件并输出到标准输出或本地目标路径；自动解密、解压并校验 BLAKE3 摘要。 | `ax get ax:///docs/hello.txt` |
| `ax rm` | 从当前目录树删除指定文件（通过 CAS 提交新版本）。 | `ax rm ax:///docs/hello.txt` |
| `ax locate` | 返回 `LocationHint` JSON，展示该文件在各云/区域的逻辑字节覆盖比例，用于“算随数动”调度。 | `ax locate ax:///docs/hello.txt` |
| `ax snapshot` | 固定当前账号提交 ID，生成不可变快照标识。 | `ax snapshot ax://~/` |
| `ax rollback` | 将指定路径前缀恢复到某个历史快照，同时保留其他目录的并发修改。 | `ax rollback ax://~/agents <snapshot-id>` |
| `ax starmap show` | 查看并验签指定域的 `StarMap` 拓扑配置。 | `ax starmap show local` |
| `ax token issue` | 签发限时、最小权限的 Ed25519 UCAN 能力令牌。 | `ax token issue --with "ax://andy@local/docs/*" --can ax/read --ttl 10m` |
| `ax mcp serve` | 启动内置 MCP 工具服务（支持 `stdio` 或 HTTP POST）。 | `ax mcp serve --http 127.0.0.1:8090` |

> **单机路径简写与 `--user` 说明**：`--user` 是 **Astarex 自己的逻辑用户名**（与操作系统用户名或云存储账号无关），用于在存储池内按 `index/<user_hash>/` 隔离空间。当 `default_domain = local` 时，`ax:///...`、`ax://~/...` 与 `ax://<user>@local/...` 均指向当前本地用户空间。

---

新账号默认加密元数据，所有文件正文默认不加密，包括 vault。可使用 `ax put --encrypt <src> <uri>` 或[文件与目录加密规则](KEYS_CN.md)。SDK 可调用 `PutEncrypted`。显式传入 `policy.DefaultEngine()` 仍使用原加密策略，`policy.MetadataEngine()` 仅加密元数据。凭据只写池 ID 时仅用于默认域，其他来源使用 `域名:端口/池ID`。

### 2.1 离线重建与恢复

- 普通 `ax init` 要求空目录。若发现 `.initializing`，先保留现场，用另一个空目录重新开始。不要手工覆盖密钥。
- 仅在确认需要新建空间时，关闭所有 CLI、MCP 和 SDK 写入方后运行 `ax init --force --user andy --domain local`。仅支持完整的本地池。准备足够的同盘空间。终端隐藏输入并确认口令，使用高强度长口令，最低 12 字节。自动化可指定 `--backup-password-file <path>`，文件需保存在空间之外并限制读取权限。
- 备份位于同级目录，例如 `.astarex.backup-20261213T184501Z-732149`。命令加密、读回并逐文件比对，再重建空间。请将完整备份复制至独立介质。若操作中断，保留备份及可能存在的 `.offline` 原件，排查后再处理残留锁。
- 停止所有访问，另行保留新空间并确保原路径不存在。将 `ASTAREX_HOME` 指回原绝对路径，执行 `ax restore <backup-dir>`，使用创建备份时的口令。错误口令、内容损坏或已有目标均不会覆盖现有空间。详见[密钥与元数据](KEYS_CN.md)。

### 2.2 写入和恢复结果

目标前缀在回滚期间变化会返回 `index.ErrCommitConflict`，应重新读取后决定是否重试。仅第一父链的已发布提交可作为快照。若返回 `index.RecoveryPendingError`，主根已提交，修复备池后执行 `ax resume-vault ax://~/ <commit-id>`，不要重放原写入。恢复读取最高可见代次，不能证明离线池没有更高代次。旧明文恢复记录需在主池可用时先用 `ax snapshot ax://~/` 获取当前 ID，再用该 ID 执行 resume-vault 生成 AXR1 记录。升级前保留旧备份。

### 2.3 目录与对象缓存

普通上传按完整路径段隐式创建父目录。`/docs/` 不包含 `/docs-old/`。最后一个子项删除后，隐式目录消失。新空间也可用 `ax mkdir` 显式保留目标目录，索引添加一条 `directory` 记录，无需创建 `init` 文件或额外的数据对象。显式目录参与快照和回滚。文件和目录不可同名。`ax rmdir` 默认拒绝非空目录。`-f` 或 `--force` 可删除整棵子树，始终拒绝删除账号根目录。若提交期间目标子树发生并发修改，操作会报冲突。

在 PowerShell 中可用 `$id = ax rmdir -f ax:///work/` 保存删除前的快照 ID。需要撤销时，先确认该目录下没有需要保留的新写入，再执行 `ax rollback ax:///work/ $id`。回滚不会延长文件的有效期。删除只修改当前索引，历史对象仍占用存储空间。

使用云存储时，分别核算请求次数、公网或跨区域传输量和低频存储取回量。删除目录不需要逐个下载被删文件，但当前实现会读取索引树。发布 vault 恢复记录时还会从备池读回并校验仍被引用的 Pack 和分片，可能产生额外费用。

LocalFS 池以 CID 存放对象，当前没有按原文件名镜像到磁盘的工作区。将来挂载层可呈现同一棵逻辑目录树，持久缓存应避免暴露原路径。

### 2.4 Cloudflare R2

创建专用的私有 Standard 桶，关闭公开访问。按照 [R2 凭据指南](https://developers.cloudflare.com/r2/api/tokens/) 为这个桶单独签发 Object Read & Write 权限，使用 S3 Access Key ID 和 Secret Access Key。请勿把密钥写进命令行参数、聊天、仓库或 StarMap。

在仓库根目录使用 PowerShell 7.1+ 和刚构建的 `ax.exe`。检查会产生少量请求，只操作 `astarex-probe/` 下的随机对象，不创建账号。

```powershell
$env:ASTAREX_R2_ACCOUNT_ID = Read-Host "Cloudflare Account ID"
$env:ASTAREX_R2_ACCESS_KEY_ID = Read-Host "R2 Access Key ID" -MaskInput
$env:ASTAREX_R2_SECRET_ACCESS_KEY = Read-Host "R2 Secret Access Key" -MaskInput
$bucket = Read-Host "Private R2 bucket name"
.\ax.exe r2 check --bucket $bucket
```

如需新建空间，检查通过后选择空的持久目录，替换示例用户名。初始化会自动执行同样的检查，拒绝已有的远端账号根。

```powershell
$env:ASTAREX_HOME = Join-Path $HOME ".astarex-r2"
.\ax.exe init --user andy --r2-bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 initialization failed" }
"hello R2" | .\ax.exe put --encrypt - ax://~/test/hello.txt
.\ax.exe get ax://~/test/hello.txt
.\ax.exe locate ax://~/test/hello.txt
```

- 默认使用全局端点和 `auto` 签名区域。欧盟桶在检查和初始化时分别增加 `--jurisdiction eu` 和 `--r2-jurisdiction eu`。FedRAMP 桶将 `eu` 换成 `fedramp`。
- 新终端中重新指定同一 `ASTAREX_HOME` 和两项密钥即可。使用临时凭据还需设置 `ASTAREX_R2_SESSION_TOKEN`，过期后更换。结束后关闭专用终端，避免其他子进程继承凭据。不要重复初始化。
- R2 保存加密索引及默认单副本文件。文件内容默认明文，示例用 `--encrypt` 加密。vault 在本地另存恢复记录及所需数据。请另行加密备份整个本地目录，包括密钥、账号记录和签名拓扑。单凭 R2 凭据无法重建空间。
- 此流程不迁移已有空间，不支持云端 `--force`。自动测试使用模拟服务，真实桶需另行验证。

### 2.5 定时任务与数据库恢复

通过[同步任务](SYNC_CN.md)共用一次账户解锁，调度目录和 SQLite。按实际路径修改[示例配置](../examples/sync.yaml)，执行 `ax sync run --config sync.yaml --job knowledge`。无新增写入时再次执行，确认传输块数为零。通过 `ax sync restore ax://~/databases/knowledge ./check.db` 恢复，核对应用查询结果后再启用 `--watch`。

## 3. 本地存储布局说明

执行 `ax init` 后，`$ASTAREX_HOME` 目录结构如下：

```text
~/.astarex/
├── config.json                 # 默认域与当前用户配置
├── domain.key                  # 域 Ed25519 私钥（用于签发 StarMap、AccountRecord、UCAN）
├── master.key                  # 32 字节 AES-256-GCM 主加密密钥
├── starmap.json                # 当前已签名的拓扑图
├── starmaps/<version>.json     # 历史版本拓扑存档
├── accounts/<user_hash>.json   # 域签名账号记录（固定 home_pool_id 与 epoch）
└── pools/
    ├── primary/
    │   ├── index/<user_hash>/root.json   # 账号可变根指针（CAS 乐观锁）
    │   └── chunks/<blake3_cid>           # 不可变索引页、TreeManifest、Commit、Pack 与分片
    └── backup/
        └── ...                           # 异地/备份池副本及 vault 恢复记录
```

- **小于 16 KiB 的文件**在启用正文加密时可以内联。AXM1 的非空明文小文件使用 Pack。
- **`16KB – 4MB` 中小文件**：按目录亲和打包进 `16–64MB` 不可变 Pack 对象。
- **`> 4MB` 大文件**：按固定块或 FastCDC 切分为条带分片。

---

## 4. UCAN 授权令牌与 MCP 服务测试

### 4.1 `ax token issue` 的作用与过期行为

```powershell
$grant = ax token issue --with "ax://andy@local/docs/hello.txt" --can ax/read --ttl 10m
```

- **作用**：签发一张带 Ed25519 数字签名的“临时门禁卡”，仅授予对单个文件 `ax://andy@local/docs/hello.txt` 的 `ax/read` 只读权限，有效期 10 分钟。第三方 Agent 或沙盒只需持有该令牌即可代读受限文件，后端存储凭据与主加密密钥始终留在可信宿主侧。
- **权限级别**：`ax/read`（只读/列举/Locate）< `ax/write`（含读写删）< `ax/admin`（含快照回滚与再授权）。
- **到期行为**：超过 `--ttl`（如 10 分钟）后，任何使用该令牌的请求会在本地离线验签阶段立即失败（返回 `unauthorized: auth: token expired`），无需查询中心鉴权服务器；正在运行的 `ax mcp serve` 进程不会退出，但会拒绝后续所有过期请求。

### 4.2 测试 `stdio` 模式（无需常驻挂起）

`ax mcp serve` 默认监听标准输入/输出等待 JSON-RPC 请求，直接执行会阻塞等待输入（`Ctrl+C` 退出）。在终端测试时可通过管道发送单条请求：

```powershell
# 查看暴露的 MCP 工具列表
'{"jsonrpc":"2.0","id":1,"method":"tools/list"}' | ax mcp serve --token $grant

# 通过 MCP 读取授权文件
'{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"ax_read","arguments":{"uri":"ax:///docs/hello.txt"}}}' | ax mcp serve --token $grant

# 越权读取未授权文件（应返回 isError: true / unauthorized）
'{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"ax_read","arguments":{"uri":"ax:///docs/other.txt"}}}' | ax mcp serve --token $grant
```

### 4.3 测试 HTTP 工具调用

只注册 tools。`--token` 限于 stdio。HTTP 每次工具调用都需 Bearer 令牌。CLI 以本地域签名公钥为信任根，仅访问配置账号，最终受众默认 `agent`，可用 `--aud` 指定。嵌入 SDK 时设置 `TrustedIssuer` 和 `ExpectedAudience`。单次读取最大 4 MiB，工具调用超时 30 秒。示例只在本机回环地址使用。

```powershell
# 终端 1：启动 HTTP MCP 服务
ax mcp serve --http 127.0.0.1:8090
```

```powershell
# 终端 2：携带 Bearer Token 调用
Invoke-RestMethod -Method Post -Uri http://127.0.0.1:8090/mcp `
  -Headers @{ Authorization = "Bearer $grant" } `
  -ContentType "application/json" `
  -Body '{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"ax_read","arguments":{"uri":"ax:///docs/hello.txt"}}}'
```

---

## 5. 运行自动化测试

在仓库根目录执行：

```sh
go test -v ./...
```

关键测试套件说明：
- `pkg/uri`：`ax://` RFC 3986 解析与 `~` / `///` 本域缩写测试。
- `pkg/orbit`：HRW 确定性算路、跨云故障域筛选与 `ComputeLocationHint` 覆盖率去重测试。
- `pkg/auth`：UCAN 签发、离线验签与逐跳单调降权防越权测试。
- `pkg/store`：`LocalFSAdapter` 串行化 CAS 与 `S3Adapter`（SigV4 + `If-None-Match` / `If-Match` / `Range`）测试。
- `pkg/data`：Zstd 压缩、AES-256-GCM 加解密、FastCDC 分块与 Pack 构建测试。
- `pkg/fabric/acceptance_test.go`：Phase 1 六大核心验收测试（拓扑调权后新设备寻址、双端并发 CAS 三路合并、`agents/` 回滚保留 `/docs/`、主池宕机仅靠备池恢复 `vault`、MCP 同 Pack 单文件权限隔离、10,000 个 1 KiB 小文件 `PutBatch` 减少 ≥99% 云端 PUT）。
