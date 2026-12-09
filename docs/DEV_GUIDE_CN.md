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
| `ax put` | 上传本地文件或标准输入（`-`）到 `ax://` 路径，按 `policy.yaml` 自动压缩、端到端加密并选择存储布局。 | `echo "Hello" \| ax put - ax:///docs/hello.txt` |
| `ax ls` | 列出指定 `ax://` 目录下的子目录与文件。 | `ax ls ax:///docs/` |
| `ax stat` | 查看文件元数据（大小、布局类型 `inline`/`packed`/`striped`、是否加密、写入时的 `StarMapVersion`）。 | `ax stat ax:///docs/hello.txt` |
| `ax get` | 读取文件并输出到标准输出或本地目标路径；自动解密、解压并校验 BLAKE3 摘要。 | `ax get ax:///docs/hello.txt` |
| `ax rm` | 从当前目录树删除指定文件（通过 CAS 提交新版本）。 | `ax rm ax:///docs/hello.txt` |
| `ax locate` | 返回 `LocationHint` JSON，展示该文件在各云/区域的逻辑字节覆盖比例，用于“算随数动”调度。 | `ax locate ax:///docs/hello.txt` |
| `ax snapshot` | 固定当前账号提交 ID，生成不可变快照标识。 | `ax snapshot ax://~/` |
| `ax rollback` | 将指定路径前缀恢复到某个历史快照，同时保留其他目录的并发修改。 | `ax rollback ax://~/.agents <snapshot-id>` |
| `ax starmap show` | 查看并验签指定域的 `StarMap` 拓扑配置。 | `ax starmap show local` |
| `ax token issue` | 签发限时、最小权限的 Ed25519 UCAN 能力令牌。 | `ax token issue --with "ax://andy@local/docs/*" --can ax/read --ttl 10m` |
| `ax mcp serve` | 启动内置 MCP Resource & Tool Server（支持 `stdio` 或 Streamable HTTP）。 | `ax mcp serve --http :8090 --token "$grant"` |

> **单机路径简写说明**：当 `default_domain = local` 时，`ax:///...`、ax://~/... 与 `ax://<user>@local/...` 均指向当前本地用户空间。

---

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

- **`< 16KB` 极小文件**（如 `hello.txt`）：经 Zstd 压缩与 AES-256-GCM 加密后直接内联进索引叶子页（`inline_bytes`），以内容寻址块存于 `pools/primary/chunks/`，读取无需额外网络往返。
- **`16KB – 4MB` 中小文件**：按目录亲和打包进 `16–64MB` 不可变 Pack 对象。
- **`> 4MB` 大文件**：按固定块或 FastCDC 切分为多云并发条带分片。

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

### 4.3 测试 Streamable HTTP 模式

```powershell
# 终端 1：启动 HTTP MCP 服务
ax mcp serve --http :8090
```

```powershell
# 终端 2：携带 Bearer Token 调用
Invoke-RestMethod -Method Post -Uri http://localhost:8090/mcp `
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
- `pkg/fabric/acceptance_test.go`：Phase 1 六大核心验收测试（拓扑调权后新设备寻址、双端并发 CAS 三路合并、`.agents/` 回滚保留 `/docs/`、主池宕机仅靠备池恢复 `vault`、MCP 同 Pack 单文件权限隔离、10,000 个 1 KiB 小文件 `PutBatch` 减少 ≥99% 云端 PUT）。
