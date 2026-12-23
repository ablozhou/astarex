<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# 系统架构与工程设计文档：星云存储（Astarex）

[English](ARCHITECTURE.md) · 简体中文

**项目名称：** 星云存储（Astarex）  
**产品定位：** AI 原生去中心化存储底座（AI-Native Decentralized Storage Fabric）  
**文档版本：** 1.1.0\
**核心开发语言：** Go（跨平台零依赖单二进制内核）  
**文档范围：** 存储拓扑、协议、算路与数据契约、Go 接口、可选知识库与记忆模块、执行流程及工程规划

---

## 1. 系统总体架构

客户端负责寻址、索引、策略和加密，物理后端只需提供对象存取与约定的条件写能力。系统无需中心元数据服务器或流量代理。可选的知识库、向量与记忆模块通过统一客户端访问存储，不改变文件读写路径。

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    subgraph NORTH["1. 北向接入层（全端与 AI 原生接口）"]
        direction LR
        CLI["ax CLI 与 Go SDK\n（原生 ax:// + Locate）"]
        KB["可选 SDK 模块（规划）\n知识库 / 向量 / 长期记忆"]
        MCP["内置 MCP Server\n（stdio / Streamable HTTP）"]
        MOUNT["操作系统原生挂载\n（FUSE / FileProvider / WinFsp / SAF）"]
        GW["无状态边缘网关\n（HTTPS 个人主页 / S3 兼容网关）"]
    end

    subgraph CORE["2. Astarex 虚拟存储底座（单 Go 二进制核心引擎）"]
        direction TB
        subgraph CTRL["发现、算路与治理平面"]
            direction LR
            URI["ax:// URI 与域发现引擎\n（.well-known / DNS TXT）"]
            ORBIT["Orbit 确定性算路引擎\n（版本固化 HRW + Locate）"]
            AUTH["零信任鉴权与策略引擎\n（UCAN/JWT + POSIX 投影 + policy.yaml）"]
        end
        subgraph DATA["元数据与自适应数据平面"]
            direction LR
            INDEX["分片用户索引\n（Merkle Prolly Tree + 单主 CAS）"]
            TIER["三层自适应存储引擎\n（内联 <16KB | 聚合包 16KB-4MB | 条带 >4MB）"]
            CRYPTO["内容感知处理管道\n（Zstd/LZ4 + 可选端到端 AES-256-GCM + BLAKE3 CID）"]
        end
        CTRL <--> DATA
    end

    subgraph SOUTH["3. 南向物理存储适配层（ChunkStoreSPI）"]
        direction LR
        S3["S3Adapter\n（AWS S3 / R2 / GCS / OSS / Ceph RGW / MinIO）"]
        LOCAL["LocalFSAdapter\n（本机硬盘 / 已挂载 EBS / SMB / NFS）"]
        RCLONE["RcloneAdapter 与原样映射\n（70+ 消费级网盘 / Tailscale 家用 NAS）"]
    end

    NORTH ==> CORE
    CORE ==>|"PutChunk / GetRange / DeleteChunk / HeadChunk"| SOUTH

    style NORTH fill:none;
    style CORE fill:none,stroke-width:1.5px;
    style CTRL fill:none,stroke-dasharray: 4 4;
    style DATA fill:none,stroke-dasharray: 4 4;
    style SOUTH fill:none;
```

### 核心架构铁律
1. **无中心元数据**：每个用户的目录树以内容寻址索引页存入其主云（Primary Cloud），通过底层对象存储原生条件写（`If-Match: ETag`）实现乐观锁更新。
2. **数据块不可变，指针可变**：所有数据分片与聚合大包均不可变且以 BLAKE3 哈希（CID）寻址，彻底消除跨云分布式锁。
3. **坚决不碰裸块存储**：不提供 iSCSI / NBD / RBD 等块存储协议；用户已有的云硬盘或裸盘格式化为常规文件系统后，通过 `LocalFSAdapter` 接入即可。

---

## 2. 协议设计

### 2.1 联邦 `ax://` URI 语法规范（兼容 RFC 3986）

采用类似 Email/SSH 的 `user@domain` 联邦寻址格式，并结合 Unix `~` 惯例彻底消除“用户名”与“内网主机名”的解析歧义：

```abnf
ax-uri      = "ax://" [ authority ] "/" path
authority   = [ userinfo "@" ] host [ ":" port ]
            / "~" [ username ]           ; 省略域名，指向本地配置的 default_domain
            / ""                         ; 三斜杠空 Authority，指向默认域公共根
```

| 语法形态 | 示例 | 解析语义 |
| :--- | :--- | :--- |
| **完整跨组织联邦** | `ax://andy@abloz.com/docs/report.pdf` | 域 `abloz.com` 下的用户 `andy`（默认 HTTPS `443` 端口）。 |
| **自定义端口 / 本地调试** | `ax://andy@localhost:9000/test.txt` | 本地调试或企业内网非标端口网关。 |
| **仅指定域名（公共空间）** | `ax://abloz.com/public/dataset.parquet` | `abloz.com` 域下的组织/公共只读空间。 |
| **本域指定用户** | `ax://~andy/docs/report.pdf` | 本地配置的默认域（如 `abloz.com` 或 `local`）下的用户 `andy`。 |
| **当前登录用户** | `ax://~/docs/report.pdf` | 当前登录用户在默认域下的个人空间。 |
| **三斜杠默认根** | `ax:///shared/team-notes.md` | 默认域的共享根空间（单机个人模式下等价于 `ax://~/`）。 |

### 2.2 无中心域发现协议（Bootstrap）

客户端首次访问未知域名 `<domain>` 时执行三步引导：
1. **主发现（HTTPS Well-Known）**：请求 `GET https://<domain>/.well-known/starmap.json`（本地/内网调试可走自定义端口）。
2. **备用发现（DNS TXT）**：查询 `_astarex.<domain>` 的 TXT 记录，获取 StarMap 地址及域 Ed25519 根公钥指纹（`v=ax1; pub=<base64>; map=<url>`）。
3. **验签与本地强缓存**：验证 `starmap.json` 的 Ed25519 数字签名后缓存至本地。纯内网/单机模式（`default_domain = local`）直接读取本地 `~/.astarex/starmap.json`，零公网 DNS 依赖。

### 2.3 分布式个人主页 HTTPS 边缘网关映射

极轻量无状态边缘网关（如 Cloudflare Worker 或内置 Go HTTP 服务）将传统浏览器请求直接映射至 `ax://` 公开区：

| 部署模式 | 浏览器访问 URL | 映射目标 Astarex URI | 安全与隔离说明 |
| :--- | :--- | :--- | :--- |
| **运营商路径模式** | `https://op.com/~andy/blog/a.html` | `ax://andy@op.com/public/blog/a.html` | 零泛解析 DNS 配置，极速上手。 |
| **运营商子域名模式** | `https://andy.op.com/blog/a.html` | `ax://andy@op.com/public/blog/a.html` | **生产推荐**：浏览器按子域名隔离 Cookie 与 LocalStorage，防跨站攻击。 |
| **个人独立域名（BYOD）** | `https://abloz.com/blog/a.html` | `ax://andy@abloz.com/public/blog/a.html` | 网关将默认用户 `andy` 绑定至根域名，省略 `/~andy/`。 |

### 2.4 零信任能力令牌协议（UCAN / 作用域 JWT）

可信端验证签名能力令牌，授权链只允许逐跳缩小资源范围、操作和有效期。
* **核心载荷**：`iss`（签发者）、`aud`（被授权 Agent/设备）、`exp`（短有效期）、`prf`（父令牌链）、`att`（收敛后的权限范围，如 `[{"with": "ax://andy@abloz.com/docs/*", "can": "ax/read"}]`）。
* **离线校验**：任何客户端、FUSE 守护进程或边缘网关均可在本地离线验证签名链，无需请求中心鉴权服务器。

---

## 3. 核心算法与存储引擎设计

### 3.1 `Orbit` 路由算法与 `StarMap` 拓扑图

选池步骤、可复算的双分片示例与跨设备读取流程见 [Orbit 算法与分布式寻址](ORBIT_CN.md)。

为规避原生 Ceph CRUSH 在跨公有云拓扑变更时触发天价重平衡出网费，**Orbit** 采用**版本固化的层级化 Rendezvous Hashing（HRW）**：

* **确定性打分公式**：对于任意键 $k$（如 `"andy/index"` 或分片 CID）与 `StarMap[v]` 中权重为 $w_b$ 的候选存储池 $b$：
  $$h(k, b) = \frac{\text{uint64}(\text{BLAKE3}(k \parallel \text{":"} \parallel b.\text{id}))}{2^{64}}$$
  $$\text{Score}(k, b) = \frac{w_b}{-\ln(h(k, b))}$$
* **故障域筛选**：Orbit 先按策略标签（`compliance`、`tier`、`ephemeral`）过滤候选池，按 $\text{Score}(k, b)$ 降序排列，并在开启 `cross_cloud: true` 时强制挑选属于不同 `provider` 故障域的前 $N$ 个存储池。
* **版本固化**：数据、Pack 和索引页的引用记录 CID、写入时的 `starmap_version` 和已确认的 `pool_ids`。读取时使用这些池。只要当前提交或保留快照仍引用某版本，就保留相对于引导文件的签名拓扑 `starmaps/<version>.json`。池 ID 永不复用。

#### 标准 `StarMap` 数据契约（`starmap.json`）
```json
{
  "domain": "abloz.com",
  "version": 3,
  "updated_at": "2026-12-08T00:00:00Z",
  "public_key": "ed25519:MCowBQYDK2VwAyEA...",
  "pools": [
    {
      "id": "r2-global-hot",
      "provider": "cloudflare-r2",
      "region": "wnam",
      "endpoint": "https://<account>.r2.cloudflarestorage.com/ax-hot",
      "adapter": "s3",
      "weight": 100,
      "tier": "zero-egress",
      "roles": ["index", "hot", "public"],
      "ephemeral": false
    },
    {
      "id": "home-nas-synology",
      "provider": "private-nas",
      "region": "ca-west-home",
      "endpoint": "https://nas.tailnet.ts.net:9000/ax-chunks",
      "adapter": "s3",
      "weight": 200,
      "tier": "private",
      "roles": ["hot", "cold"],
      "ephemeral": false
    },
    {
      "id": "onedrive-cold-archive",
      "provider": "microsoft-onedrive",
      "region": "global",
      "endpoint": "rclone://onedrive-personal/astarex-packs",
      "adapter": "rclone",
      "weight": 50,
      "tier": "cold-archive",
      "roles": ["cold"],
      "ephemeral": false
    }
  ],
  "signature": "ed25519:sig_hex..."
}
```

### 3.2 分片用户索引与单主强一致 CAS

**当前格式。** 新账号的签名 `AccountRecord` 包含 `metadata_format=AXM1`。`root.json` 和恢复记录路径保留 `.json` 后缀，实际分别保存 AXM1 和 AXR1 二进制密文。新账号根、提交、清单、页均加密，元数据 CID 基于密文计算，存储端仍按 ETag 条件写。新账号文件正文默认不加密，除空文件外，明文小文件进入 Pack。`vault` 的副本要求和正文加密独立。旧账号继续使用原索引格式。见[密钥、元数据与云授权](KEYS_CN.md)。

本节的异步冷备、迁主和物理回收是目标设计。当前 LocalFS 依赖同一主机上支持文件锁和原子替换的文件系统，所有写入进程必须使用新版加锁协议。不要将未经验证的共享挂载作为多写主池。

为支撑单用户数百万小文件且不拖垮手机内存与流量：
* **数据结构**：采用**分片 Merkle Prolly Tree（内容寻址 B-Tree）**，按路径前缀拆分为 `256KB–1MB` 的不可变索引页，每一页本身作为普通 Chunk 存入底层存储。
* **账号主池**：开户时选定一个 `index` 池，通过 HTTP 路径 `/.well-known/astarex/accounts/<user_hash>.json` 发布域签名记录 `{user_hash, home_pool_id, epoch, starmap_version, recovery_pool_ids}`，本地记录位于域目录下的 `accounts/<user_hash>.json`。`user_hash` 取域内规范账号名 UTF-8 字节的 BLAKE3 小写十六进制值。新设备先读该记录，再访问主池的 `index/<user_hash>/root.json`。仅开户流程可初始化根；正常访问时根缺失或不可达即暂停写入。
* **提交**：可变根记录主池世代 `epoch` 并指向不可变提交（目录树引用、父提交）。首次用 `PutIfAbsent` 创建根。更新时先按策略写齐新增对象、索引页和提交记录，再按读到的根版本执行 `PutIfMatch`。冲突时以共同基线三路合并，保留冲突副本，落盘新生成的页和提交记录后重试 CAS。响应丢失时先按提交 ID 核对当前历史，再决定是否重试。
* **目录快照恢复**：创建快照时固定不可变提交 ID，以此作为 `snapshotID`。`Rollback(prefix, snapshotID)` 把该前缀的历史内容恢复到当前树，重建受影响的索引页，以 CAS 发布新提交。若仅其他路径并发更新，则基于最新根重试；目标路径同时变化则报告冲突。恢复 `agents/` 会保留 `/docs/` 较新的修改。
* **副本确认**：`standard` 在主池提交后返回，冷备异步执行。新副本校验完成后，通过后续 CAS 提交补记其池 ID。`vault` 在每个配置的故障域保留可独立读取的受保护子树及其元数据。主根 CAS 成功后，在各备池发布不可变记录，再确认写入成功。中断可按提交 ID 续办。账号记录给出备池位置，恢复记录路径为 `index/<user_hash>/recovery/<generation>-<commit_id>.json`，恢复时选取最新完整代次。根的提交代次随每次 CAS 递增，迁主时承接。
* **显式迁主**：暂停写入，用 CAS 将旧根置为禁止写入，复制并验证其最终提交，在目标池就绪后发布更高 `epoch` 的签名账号记录。客户端遇到禁写根或世代不符时重新发现主池。旧根保持禁写；无法封锁旧根时只做只读恢复。

### 3.3 三层自适应文件布局与内容感知

| 文件体积 | 物理存储布局 | 元数据记录形式 | 压缩与分块策略 |
| :--- | :--- | :--- | :--- |
| **极小文件（`< 16KB`）** | **内联（Inline）**于索引叶子页 | `inline_bytes` | 可压缩文本启用 Zstd；读取时 `0` 次额外云端 I/O。 |
| **中小文件（`16KB–4MB`）** | **目录亲和聚合包**（`16–64MB`） | Pack 引用、物理偏移和长度、逻辑长度、记录摘要 | 每条文件记录独立压缩；启用加密时分别使用独立 nonce 和认证标签。验证取回的记录后再返回逻辑字节范围。 |
| **极大文件（`> 4MB`）** | **多云并发条带分片（`4–64MB`）** | `ChunkManifest`（`[]ChunkRef`） | `.mp4/.jpg/.zip/.safetensors` 采用固定大块并跳过压缩；可变文本/代码/DB 可选 FastCDC + Zstd。 |

内联页和 Pack 按副本、加密及保留策略分组，避免把 `ephemeral` 内容复制进 `vault` 备份。

Pack 空洞超过 50% 时可重打包并提交新引用。首版仅在相关池所有写入方（含复制任务）暂停的独占维护窗口执行物理回收。无法确认独占时延后删除。从当前目录树、保留快照和备池恢复记录标记可达对象，并保护待完成的提交与复制任务，核对后才删除无引用对象。TTL 到期即对读取和恢复隐藏条目，物理清理可等维护客户端上线。

---

## 4. Go 核心接口设计（SPI 与北向 API）

### 4.1 南向物理存储接口（`pkg/store/spi.go`）
```go
package store

import (
	"context"
	"io"
)

type ChunkMeta struct {
	CID  string
	Size int64
	ETag string
}

// ChunkStoreSPI stores immutable objects. Index primaries also implement RootStore.
type ChunkStoreSPI interface {
	PutChunk(ctx context.Context, key string, r io.Reader, size int64) (etag string, err error)
	GetChunk(ctx context.Context, key string) (io.ReadCloser, ChunkMeta, error)
	GetRange(ctx context.Context, key string, offset, length int64) (io.ReadCloser, error)
	DeleteChunk(ctx context.Context, key string) error
	HeadChunk(ctx context.Context, key string) (ChunkMeta, error)
}

type RootStore interface {
	ChunkStoreSPI
	PutIfAbsent(ctx context.Context, key string, r io.Reader, size int64) (etag string, err error)
	PutIfMatch(ctx context.Context, key string, expectedETag string, r io.Reader, size int64) (etag string, err error)
}
```

| 后端 | 数据池 / 冷备 | 索引主池 |
| --- | --- | --- |
| S3 兼容端点 | 不可变对象和范围读 | 验证该端点支持原子条件创建、条件更新和强一致读后启用。 |
| LocalFS（含挂载卷） | 文件和范围读 | 仅在该卷具备持久化替换能力，且所有写入方的条件更新可串行化时启用。 |
| Rclone / WebDAV | 冷备；范围读能力取决于远端 | 默认仅作数据池。 |

恢复池还须能按账号前缀枚举已发布的恢复记录。


### 4.2 Orbit 算路与局部性接口（`pkg/orbit/router.go`）
```go
package orbit

import "github.com/ablozhou/astarex/pkg/starmap"

type PlacementPolicy struct {
	Replicas       int
	CrossCloud     bool
	RequiredRoles  []string // 如 ["index"], ["hot"], ["cold"]
	PreferredTier  string   // 如 "zero-egress"
	ComplianceZone string
}

type LocationHint struct {
	URI             string             `json:"uri"`
	StarMapVersion  int                `json:"starmap_version"`
	PrimaryProvider string             `json:"primary_provider"`
	PrimaryRegion   string             `json:"primary_region"`
	Distribution    map[string]float64 `json:"distribution"` // 如 {"aws:us-west-2": 0.85, "private-nas:ca-west": 0.15}
}

type Router interface {
	SelectPools(key string, sm *starmap.StarMap, policy PlacementPolicy) ([]starmap.Pool, error)
	Locate(uri string) (*LocationHint, error)
}
```

`Distribution` 按云和区域统计：对当地已确认副本覆盖的逻辑字节去重，再除以逻辑总长度（长度为零返回空映射）。两个区域各有完整副本时均为 `1.0`。计算节点可达性由调度端另行确认。

### 4.3 北向统一客户端 SDK（`pkg/fabric/client.go`）
```go
package fabric

import (
	"context"
	"io"
	"github.com/ablozhou/astarex/pkg/orbit"
)

type StatInfo struct {
	URI            string
	Size           int64
	IsDir          bool
	Layout         string // "inline" | "packed" | "striped" | "passthrough"
	Encrypted      bool
	StarMapVersion int
	ModTimeUnix    int64
}

type BatchFile struct {
	URI     string
	Content io.Reader
	Size    int64
}

type Client interface {
	Stat(ctx context.Context, uri string) (*StatInfo, error)
	List(ctx context.Context, uri string) ([]StatInfo, error)
	Open(ctx context.Context, uri string) (io.ReadSeekCloser, error)
	Put(ctx context.Context, uri string, r io.Reader, size int64) error
	PutBatch(ctx context.Context, files []BatchFile) error // One account, one atomic root commit.
	Delete(ctx context.Context, uri string) error
	Locate(ctx context.Context, uri string) (*orbit.LocationHint, error)
	Snapshot(ctx context.Context, uri string) (snapshotID string, err error) // Pin the current account commit.
	Rollback(ctx context.Context, uriPrefix string, snapshotID string) error
}
```

### 4.4 内置 MCP Resource & Tool 协议面

当前仅注册工具。可信宿主按账号绑定根签发者和最终受众。HTTP 每次工具调用独立验证，禁止复用 stdio 默认令牌。
通过 `ax mcp serve`（支持 `stdio` 或 Streamable HTTP）向任意 AI Agent 暴露标准工具：
* `ax_read(uri, offset?, length?)` — 每次校验任务有效期、读取权限与规范化 URI。内联和 Pack 文件均按逻辑文件边界返回指定范围。
* `ax_write(uri, content)` — 自动匹配 `policy.yaml` 策略的写入与更新。
* `ax_list(uri)` — 单独校验目录列举权限，仅返回授权范围内的条目。
* `ax_locate(uri)` — 返回 `LocationHint` JSON，供上层调度器实现算随数动。
* `ax_snapshot_rollback(uri_prefix, snapshot_id)` — 一键回滚 `agents/` 记忆库快照。

受限 Agent 由可信的 `ax mcp serve` 代读。后端凭据和解密密钥由该进程持有，各项操作统一在存储访问层鉴权。桌面模式由可信启动器将任务授权绑定到 `stdio` 子进程；可执行代码的 MicroVM 通过 Streamable HTTP 访问 VM 外的服务，服务验证专为它签发的短期访问令牌，再将调用者与任务授权绑定。进入沙盒的只有获准读取的文件内容，后端凭据和解密后的索引页、Pack 留在可信宿主。

### 4.5 知识库与长期记忆接口（规划）

[当前已实现](RAG_CN.md) UTF-8 集合、受限 MCP 工具、持久化本机 FTS5 检索、可替换排序和宿主可选的生成接口。以下给出 [PRD 第 6.8 节](PRD_CN.md#68-知识库向量与长期记忆规划) 的目标契约。首版为保证同一前缀内条件提交，将加密清单放在集合下的 `.astarex/`，片段边界由本机计算。向量与记忆接口仍在规划。

默认 `rag.IndexedRetriever` 用一个 SQLite 事务核对获准来源 ID 和修订，只有变更才触发片段加载。索引未变化时，查询不写入索引。返回候选前对照当前 Fabric 修订和授权复核片段 ID。另有显式启用的无状态 `rag.Retriever`，每次发送全部获准片段。可信 Go 调用方可接入 `rag.Generator`，生成带可核对引用的答案。

#### 4.5.1 命名空间和数据归属

| 配置项 | 默认逻辑根 | 数据与维护方式 |
| --- | --- | --- |
| `knowledge.root` | `ax://~/knowledge/` | 按集合存放原件、规范化文本和可编辑条目。已有托管文件可按版本引用。 |
| `memory.root` | `ax://~/memories/` | 按作用域存放可导出的记忆记录和修订信息。 |
| `agents.root` | `ax://~/agents/` | 可选的主体专属子树，使用相同的集合和记录契约。 |
| `internal.root` | `ax://~/.astarex/` | 持久清单、来源映射、遗忘标记和需保留的向量，以及独立存放的可重建分段与索引。 |

这些是逻辑路径建议，与本机配置目录 `~/.astarex` 分离。根路径须规范化，拒绝重叠和递归导入内部目录。内置 `vault` 策略匹配 `/agents`。自定义根须单独配置策略。受限主体不能直接读取内部根。设备缓存仅存于本机，清理缓存不得影响持久记录、待提交数据或恢复所需的清单。

**当前客户端。** 同一份 `ax` 可供多个操作系统用户使用。每次启动从一个 `ASTAREX_HOME`（默认 `~/.astarex`）加载一组默认域、当前账号和主密钥。单个 `ax sync run` 进程内的所有任务使用同一账号。个人与工作账号可分别指定私有配置目录及凭据，使用不同进程运行。切换环境变量只选择目录，目录访问权限由操作系统控制。现有客户端没有按请求切换租户的机制。

**域、租户与用户（规划）。** 个人集合由 `(origin, owner, collection_id)` 定位。`origin` 取 Fabric 规范域及显式端口，`owner` 取资源所属规范账号。企业服务扩展为 `(origin, tenant_id, owner, collection_id)`，允许一个域托管多个组织、一个主体加入多个组织。团队集合使用团队所有者标识，不因访问者变化而复制。服务须验证当前租户成员关系和资源授权，绑定独立的密钥、存储根与客户端上下文。禁止通过修改进程级 `ASTAREX_HOME` 切换请求身份。

可信宿主展开 `ax://~/` 后解析归属，按已验证的调用主体及授权范围选择允许读取的分片。共享读取仍使用所有者的命名空间。请求中的租户 ID、用户名、集合名或向量空间 ID 均不能授予访问权。

本地默认按域和所有者分开数据库目录。全文索引、向量表、缓存、待提交批次和恢复目标均绑定该归属。向量索引另按集合、保护边界和向量空间分开。共享引擎须在 Top-K 召回前限定授权范围，无法保证时使用独立分区。取正文和返回结果时复核当前授权。禁止跨账号复用已解密的查询结果。

`user_hash` 只包含规范账号名。不同域的同名账号若共用物理池，须为各域分配独立的桶或存储根，避免现有 `index/<user_hash>/` 路径重合。只在向量表中增加域字段无法解决底层根路径冲突。

#### 4.5.2 版本化数据契约

| 对象 | 关键字段 | 约束 |
| --- | --- | --- |
| 集合清单 | `schema_version, origin, tenant_id, owner, collection_id, revision, scope, entries, vector_spaces, active_vector_space, index_refs` | 个人模式省略租户，企业模式必须校验租户。校验域、所有者与集合归属。记录有效条目版本、向量空间定义与索引引用，未知主版本拒绝写入。 |
| 资料 | `source_id, source_uri, source_version, text_uri, revision, tags, imported_at` | 稳定来源 ID 与内容版本分离。外部原件须导入托管副本或固定可读取的历史版本，失效引用不得改指最新版。 |
| 文本片段 | `segment_id, source_id, revision, splitter_version, start, end, locator` | 以规范文本的 UTF-8 字节区间 `[start,end)` 定位，边界须落在字符之间。可附页码、段落或时间范围。逻辑分段独立于物理 Chunk 与 Pack。 |
| 向量 | `vector_id, target_ref, vector_space_id, vector_ref` | `target_ref` 绑定文件、片段或记录的具体版本。按清单中的不可变向量空间定义校验输入。拒绝未知空间、维度错误和非有限值。 |
| 记忆 | `memory_id, scope, revision, value, source_refs, state, valid_from, expires_at, supersedes` | 允许独立记录或引用多个来源。仅召回有效期内的 `active` 版本。替代关系保留历史，遗忘标记只保存阻止旧版本重现所需的信息。 |

正文、调用方提供的唯一向量副本、清单和记忆记录按持久数据保护。全文倒排表与向量近邻索引均可由已保留的输入重建。若选择不保留向量，重建前须由调用方重新提供。索引只持久化不可变分片与清单，运行中的数据库文件和锁留在本机。

**集合级 Embedding 配置（规划）。** 以下为集合清单片段示例，模型标识为示意值。`sync.yaml` 只调度传输，不读取这些字段。

```yaml
collection_id: specs
active_vector_space: v1
vector_spaces:
  v1:
    model_id: example/multilingual
    model_version: "2026-01"
    dimensions: 768
    metric: cosine
    normalization: l2
```

允许纯全文集合省略向量配置。调用方配置模型运行环境、服务地址和凭据，生成资料向量和兼容的查询向量。清单只保存可复现的空间定义。向量写入和查询携带 `vector_space_id`，校验模型、版本、维度、度量和归一化约定。不同模型即使维度相同也不能混查。若模型要求不同的文档与查询编码方式，将两者的配对规则固定在同一空间定义中。

更换模型时登记新空间，针对同一批有效输入并行构建新向量并核对覆盖范围。通过集合清单条件提交切换 `active_vector_space`。切换前继续使用旧空间，失败不切换。只替换数据库引擎时，若保留了兼容的向量，可以直接重建索引。

#### 4.5.3 操作与返回值

| 逻辑操作 | 语义 |
| --- | --- |
| `knowledge.ingest / update / delete` | 按集合和来源 ID 写入或移除，返回记录版本与提交 ID。变更携带 `expected_revision`，写入携带 `request_id` 供幂等重试。 |
| `knowledge.search / fetch` | 接收文本、查询向量或两者，以及过滤条件和 `top_k`。返回实际模式、索引版本、覆盖状态和命中项。每项含来源、版本、位置、分数与获准片段。按引用读取时重新鉴权。 |
| `knowledge.status / select / exclude / rebuild / export` | 查看处理进度与占用，指定检索用稿，移出检索范围，重建派生数据或导出授权文件。按目标版本检查写权限，重建不修改原件。 |
| `vector.upsert / search / delete` | 按集合和向量空间批量写入、近邻查询或删除。返回目标引用与距离或相似度。目标失效时排除关联向量，无需为非文本对象创建虚拟文本片段。 |
| `memory.remember / recall / update / forget` | 在授权作用域内显式创建、查询、条件修订或写入遗忘标记。重复遗忘幂等。作用域名称本身不授予权限。 |
| `knowledge.snapshot / rollback` | 固定账号提交和集合标识。恢复时仅发布目标集合的历史记录与所需引用，保留其他集合、当前授权及遗忘标记。 |

#### 4.5.4 从原件到向量的文件布局

以下路径为建议的逻辑布局，均相对于 `ax://~/`。示例集合为 `specs`，来源为 `s42`。表中 `K` 代表 `knowledge/specs`，`I` 代表 `.astarex/collections/specs`。文件版本由账号提交固定，表中的路径不直接用作对象存储的 Key。

| 数据 | 路径示例 | 持久化与清理规则 |
| --- | --- | --- |
| 原始文件 | `K/sources/s42/spec.pdf` | 保留原始字节和格式。已在托管空间的文件可直接引用保留版本。清洗、纠错和重新分段不覆盖原件。 |
| 提取中间稿 | `I/extracted/s42/r3.txt` | 默认只在本机处理。提取成本高、结果不可复现或需要审计时才保留该版本。 |
| 自动清洗稿与位置映射 | `K/clean/s42.md`、`I/maps/s42/r3.json` | 默认持久化用于分段的规范文本。记录原件版本、处理器版本和参数摘要，映射规范文本区间到原始页码等位置。无映射时只引用规范文本。 |
| 人工校订稿 | `K/curated/s42.md` | 独立持久化，禁止重跑清洗任务覆盖。清单明确指定参与分段的稿件及版本。原件更新后标记校订稿待复核。 |
| 文本切片 | `I/segments/g7/0001.jsonl` | 每行记录片段 ID、输入版本、分段器版本、字节范围及位置引用。默认按范围读取正文，可选内嵌片段。小集合一个文件即可。 |
| 最终向量 | `I/vectors/v1/g7/0001.f32`、`0001.ids` | 同一向量空间按行连续存放小端 float32 和对应目标 ID。两文件随同一清单发布，校验行数、维度和字节长度。默认持久化，可直接重建近邻索引。 |
| 检索索引 | `I/indexes/g7/text/0001.idx`、`I/indexes/g7/v1/0001.idx` | 全文与可选近邻索引独立构建。允许仅在本机缓存或同步不可变分片。精确向量扫描无需额外近邻索引。 |
| 清单与删除记录 | `I/manifests/g7.json`、`I/deletions/g7.jsonl` | 持久记录输入版本、分片引用、行数、校验值及失效 ID。当前账号提交选择生效清单。记忆遗忘标记另存于 `.astarex/forget/specs/`，不随集合回滚。 |

`r3` 是来源修订，`g7` 是集合的一次发布，`v1` 是向量空间 ID。三者独立变化。新清单可以引用上一代未变化的分片。只切换嵌入模型时复用原件、清洗稿、切片与全文索引。修改稿件或分段参数时重算受影响的片段和向量，旧版本只供保留快照读取。

**本机工作区。** 下表路径相对于应用私有目录中的 `<origin_id>/<owner_id>/`，企业模式使用独立根下的 `<origin_id>/<tenant_id>/<owner_id>/`。各级使用文件系统安全标识。工作区不属于 `ax://`，不参加目录导入、远端同步或快照。

| 相对路径 | 用途 | 回收条件 |
| --- | --- | --- |
| `tmp/<job_id>/` | 解析临时文件、Embedding 批次输入、尚未校验的响应和排序临时文件，优先使用内存 | 成功或取消后清理。崩溃后仅清理确认无活动任务且不再需要续传的文件。 |
| `pending/<job_id>/` | 已接收且需保证不丢失的分批向量、请求 ID、输入版本和续传进度 | 写入承诺前先持久化。重启后核对已发布提交并续传，仅在提交及所需副本确认后或显式放弃后清理。禁止按缓存淘汰。 |
| `cache/<collection>/<generation>/` | 可重新取得或构建的只读分片和索引，按保护边界及向量空间再细分 | 按容量淘汰。读取时重新检查版本、授权和有效期。 |

临时文件与待提交数据按来源敏感度保护，限制本机访问并按策略加密。日志只记录任务 ID、数量和错误码。仅在获准的处理环境中生成向量，Astarex 不自动上传原文到嵌入服务。

#### 4.5.5 检索引擎与对象存储分片

Astarex 提供检索增强生成（RAG）所需的检索接口，输出带版本和位置引用的上下文。首版内置全文倒排索引和 BM25 排序，向量阶段先对已授权向量做精确扫描，用归一化点积计算余弦相似度，拒绝零范数向量。混合查询按第 5.4 节融合。向量生成、提示词组装与答案生成留给调用方。

| 层次 | 划分依据 | 目的 |
| --- | --- | --- |
| 文本片段 | 标题、段落、长度上限和可选重叠 | 控制命中内容与引用精度，独立于物理对象大小。 |
| 不可变检索分片 | 集合、保护边界和向量空间内分批封存 | 小集合从单片开始。新增数据写增量片，更新和删除使旧行失效。按缓存预算、写入延迟与重建成本决定何时拆分或合并。 |
| 存储对象 | 第 3.3 节的 Inline、Pack 和 Chunk | Fabric 负责压缩、加密、分块、放置与副本。同一检索分片可跨多个对象。无需为每条向量或每个片段单独发起 PUT。 |

例如，10,000 条 768 维 float32 向量的净数据为 30,720,000 字节（约 29.3 MiB）。可先存为一个逻辑向量分片，底层按现有大文件策略分块。查询端固定清单版本，缓存所需分片，在本机计算每片 Top-K 再合并。精确查询须覆盖全部符合条件的有效分片。缺片时报告不完整或失败，禁止将部分结果标为精确。分片本身不会减少全量扫描工作量。

当实测内存、冷启动下载量或 P95 延迟超过目标时，可通过可选检索适配器接入近似索引或外部向量库。适配器按集合版本同步授权数据与删除记录，返回候选 ID、分数和已索引版本。可信端按当前清单过滤并取回正文。外部索引滞后时补查增量、回退本机或报告覆盖不足。外部服务不参与账号根提交，其失效不阻断文件存取。

#### 4.5.6 查询路由与内存使用

1. **选择表示。** 文件记录媒体类型、版本、处理状态和可用表示。只对通过编码校验的文本或调用方提供的提取稿建全文索引，只对已登记的向量空间做相似度检索。普通二进制原件不做内容扫描，上传数据库文件也不会触发自动打开或建索引。
2. **查询路由。** 可信端先固定集合版本并限定权限。精确路径和版本走文件索引。内容查询可指定 `text`、`vector` 或 `hybrid`。显式短语或编号约束先过滤。一般查询有文本和兼容向量时并行检索，只有文本时走全文，只有向量时走向量。跨模态比较要求共享向量空间。
3. **排序与去重。** 两路结果映射到同一来源版本，每路保留该来源的最佳排名，再以 `sum(weight / (k + rank))` 融合。名次从 1 开始，缺失的排名贡献为 0，`k` 为正的平滑常数。默认等权，可按查询调整。保留获准的命中位置，同分按稳定 ID 排序。BM25 和余弦分值不直接相加。
4. **按需加载。** 从清单选择兼容的不可变分片，校验并解密后交给对应引擎。小索引可常驻内存，大向量文件按批扫描并维护 Top-K。已登记的本地索引数据库可从一致快照恢复到受保护的设备目录，由引擎使用页缓存或只读内存映射。限定本机缓存与工作内存，淘汰时保留持久副本。精确扫描可限制内存用量，仍需读取所有符合条件的向量。

#### 4.5.7 数据库快照与增量同步

**已实现的范围**见[同步指南](SYNC_CN.md)。`cmd/ax` 负责 YAML 调度和本地身份解锁，普通目录复用 push/pull。独立的 `pkg/dbsync` 只依赖快照适配器和可条件提交的存储视图接口。SQLite 适配器只访问本机。Fabric 的 `PinEncryptedPrefix` 固定 AXM1 索引、根版本和路径策略，使用现有 Orbit 选池、加密及目录 CAS 发布。每个专用前缀标识一个数据库。清单父版本指向上一清单，账户根版本由视图持有。首版恢复只复用上一完整本地副本，断点续传及向量分片仍在[规划](SYNC_ROADMAP_CN.md)中。

以下是目标设计。所有远端读写必须经过 Fabric。后续 LanceDB 适配器读取固定版本的本地文件集，日志适配器只输出本地增量，禁止 LanceDB 直连 S3 或由 Litestream 向独立后端复制。

对象存储保存一致版本，查询由设备或服务上的数据库引擎执行。任意数据库文件可作为普通文件存储。只有明确支持一致性导出、校验与恢复的格式才启用数据库同步。当前 `ax push --watch` 在进程内按文件内容跳过未变化的文件，重启后重新建立基线，不保证文件内部增量或数据库事务一致性。

| 对象 | 写端生成的版本 | 后续同步 |
| --- | --- | --- |
| SQLite | 通过 Online Backup API 生成一致快照，或接收已完成的一致导出。按页边界聚合为固定大小的逻辑块。 | 比较同一数据库的受保护块摘要，只上传变化块和新清单。生成快照及比较仍可能读取整库。 |
| 向量集合 | 发布新增向量、失效 ID 和索引分片的不可变清单。 | 同步新增或替换的分片以及删除记录。合并分片、切换模型或重建单体索引可能导致大范围传输。 |
| 第三方数据库 | 通过引擎支持的快照或导出接口取得完整文件集和版本信息。 | 仅在引擎保证可独立恢复时复用部分文件。无法判定时传输完整快照。 |

1. **发布。** 首版采用单写多读。清单记录数据库 ID、引擎与格式版本、基线提交、文件长度、页大小、有序块引用和校验值。按相同保护策略复用未变化的不可变块及其解密所需信息。先持久化新增对象，再以预期根版本 CAS 发布完整清单。写端发现同库版本已前进时拒绝覆盖，不合并数据库二进制内容。
2. **恢复。** 读端固定一个已发布版本，在独立目录中复用本机已验证块、下载缺块并按目标长度重组。完成校验及引擎完整性检查后，原子切换本机活动版本引用。新连接使用新版，旧连接关闭前保留旧版。同步中断只重试缺块，禁止就地覆盖打开的数据库。
3. **边界。** SQLite WAL 可能包含已提交事务。不能把活动的 `.db`、`-wal`、`-shm` 当作独立文件定时上传后拼接，也不能让不同主机通过共享挂载共同写入 WAL 数据库。若需更低恢复延迟，另行设计由引擎支持的日志复制与检查点机制。可重建的本地数据库可选择只同步资料与向量，按设备重建索引。

参考 [SQLite Online Backup API](https://www.sqlite.org/backup.html) 和 [SQLite WAL](https://www.sqlite.org/wal.html)。

---

## 5. 核心执行流程

### 5.1 多端并发写入与 CAS 冲突合并流程

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
sequenceDiagram
    participant DevA as 设备 A（Mac）
    participant Policy as 策略与自适应引擎
    participant Pool as 数据存储池（Orbit 目标）
    participant Prim as 主云（User Index）

    DevA->>Policy: Put("ax://~/docs/spec.md", bytes)
    Policy->>Policy: 匹配 policy.yaml（e2e 加密，2 副本）
    Policy->>Policy: Zstd 压缩 -> AES-256-GCM 加密 -> 计算 BLAKE3 CID
    Policy->>Pool: PutChunk(cid, encrypted_bytes) [并发写]
    Pool-->>Policy: 所需故障域已确认数据副本
    Policy->>Pool: 持久化新索引页和提交记录（含所需副本）
    Policy->>Prim: PutIfMatch(root.json, If-Match: etag_v10)
    alt 无并发修改
        Prim-->>DevA: 200 OK (etag_v11)
    else 手机 Agent 并发提交（412 Precondition Failed）
        Prim-->>DevA: 412 Precondition Failed
        DevA->>Prim: GetChunk(root.json) -> etag_v11
        DevA->>DevA: 三路 Merkle 树合并（自动无感合并或生成冲突副本）
        DevA->>Pool: 持久化合并后的页和提交记录（含所需副本）
        DevA->>Prim: PutIfMatch(root.json, If-Match: etag_v11)
        Prim-->>DevA: 200 OK (etag_v12)
    end
    DevA->>Pool: vault 在所有备池发布恢复记录后确认成功
```

### 5.2 算随数动（`Locate()` + 传引用代算）流程

以手机分析远端 Parquet 为例，手机只提交 URI、任务授权和查询条件。一次可复现的任务应固定输入提交；调度器结合 `Locate()` 覆盖率、节点可达性、传输成本和授权范围选择执行位置。若按分区分发，工作节点须按文件格式划分可独立处理的区间，同一逻辑区间的多个副本只计算一次。工作节点回传摘要或结果 URI。发布结果文件需要单独的输出路径写权限。

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    MOBILE["手机端 Agent\n（低带宽 / 电量敏感）"] -->|"1. 本地调用 Locate()"| HINT["LocationHint:\n85% 位于 AWS us-west-2"]
    HINT -->|"2. 签发 10 分钟只读 UCAN\n+ 传递 ax:// 指针"| SCHED["上层算力调度器\n（按区域与权限选址）"]
    SCHED -->|"3. 就近派发任务至\nAWS us-west-2 节点"| WORKER["边缘算力节点\n（MicroVM）"]
    WORKER -->|"4. 按任务授权调用 ax_read"| MCP["VM 外可信宿主\nax mcp serve"]
    MCP -->|"5. 在同区域读取获准数据"| S3["AWS S3 us-west-2"]
    WORKER -->|"6. 仅返回 2KB 分析结果"| MOBILE
```

### 5.3 FUSE / 操作系统挂载 POSIX 权限投影流程
1. **挂载初始化**：执行 `ax mount ax://andy@abloz.com/docs /mnt/docs --token <ucan>`，解析 UCAN 令牌并在本地注册 FUSE 文件系统。
2. **单身份 / 沙盒映射模式（默认）**：所有 `getattr()` 将文件属主投影为当前挂载用户的 `uid`/`gid`，并根据令牌作用域动态合成 POSIX 权限位（仅读 `ax/read` $\rightarrow$ `0444`；读写 $\rightarrow$ `0644`）。越权的 `write()` 或 `chmod +w` 在 FUSE 层直接拦截并返回 `EACCES`/`EROFS`。
3. **多用户宿主机模式**：每次内核系统调用传入 `fuse_ctx.uid`，守护进程通过 `/etc/passwd`/LDAP/OIDC 映射表查出对应的 Astarex 身份并实时校验其令牌与 ACL。

### 5.4 集合写入、检索与恢复（规划）

1. **写入与并发。** 验证账号、作用域、操作和来源权限。以集合、来源 ID、输入版本和处理参数识别重复导入。同一主体在集合内重用同一请求 ID 和载荷时返回原结果，载荷不同则拒绝。只重建受影响的片段。直接编辑可见文件后，读取时对照文件版本，标记旧派生数据失效，重新校验后再纳入集合。
2. **原子发布。** 先持久化同一账号内新增的正文、派生对象与清单，再按第 3.2 节以根 CAS 发布。提交前校验预期记录版本。遇到并发写时，仅无关变更可基于新根重试，同一记录变化则返回版本冲突。现有 `PutBatch` 支持单账号批量写入，带版本前提的写入、删除和清单更新需要扩展提交接口。跨账号引用独立验权，不承诺跨账号原子提交。
3. **构建索引。** 按集合版本和索引参数在后台构建新分片。发布前复核输入版本和完整性，失败或过期时丢弃未发布结果。更新期间过滤旧版本并对未索引的当前文本补查，可用全文结果应标记向量覆盖情况。切换模型只替换相关向量和索引引用。
4. **查询与取回。** 可信端先将用户、组和已验证属性对应的授权收敛为任务权限，再限定候选范围。全文与向量按第 4.5.6 节融合。返回 Top-K 和计数前复核来源版本、授权、有效期及遗忘标记。多来源记录要求所有来源均可读。无法确认权限时排除该项。缓存命中也执行相同检查，历史引用须有历史读取权限。
5. **删除与恢复。** 删除来源时撤销当前引用，屏蔽依赖该来源的片段和记忆。遗忘时在集合恢复范围外保留受保护的标记。恢复时叠加当前标记并检查来源版本，索引不匹配则重建。标记缺失或无法核实时暂停相关召回。现有单前缀 `Rollback` 无法原子恢复分散在多个根的集合，须通过一次新的集合提交完成。物理清理遵循第 3.3 节的可达性和保留规则。

敏感派生文件按来源要求显式启用正文加密，保护等级不同的数据分开建索引。AXM1 仅保护文件系统元数据，不会自动加密作为普通文件写入的集合清单、文本或向量。可信宿主不得向受限主体暴露索引分片、密钥或未授权的命中信息。

---

## 6. Go 工程目录规划与分阶段演进

### 6.1 推荐 Go 仓库目录结构
```text
astarex/
├── go.mod                           # module github.com/ablozhou/astarex
├── README.md                        # 项目简介、架构图与快速上手
├── docs/
│   ├── PRD.md                       # 产品需求文档（英文）
│   ├── PRD_CN.md                    # 产品需求文档（中文）
│   ├── ARCHITECTURE.md              # 系统架构设计文档（英文）
│   └── ARCHITECTURE_CN.md           # 系统架构设计文档（中文）
├── cmd/
│   └── ax/
│       └── main.go                  # 单二进制入口：ls, stat, get, put, locate, mount, mcp, gateway
├── pkg/
│   ├── uri/
│   │   └── parser.go                # RFC 3986 ax:// 解析器与 Unix ~ 缩写展开
│   ├── starmap/
│   │   ├── schema.go                # StarMap 与 Pool 数据结构 + Ed25519 验签
│   │   └── discovery.go             # .well-known/starmap.json 与 DNS TXT 发现及缓存
│   ├── orbit/
│   │   └── router.go                # 版本固化层级 HRW 路由与 Locate() 引擎
│   ├── index/
│   │   ├── prolly.go                # 分片 Merkle Prolly Tree 与极小文件内联存储
│   │   └── cas.go                   # 单主 CAS 提交与三路冲突合并器
│   ├── data/
│   │   ├── packer.go                # 目录亲和 16-64MB Pack 大包构建与空洞回收
│   │   ├── chunker.go               # 固定分块 / FastCDC 与内容感知压缩
│   │   └── crypto.go                # 可选 AES-256-GCM / ChaCha20-Poly1305 与 BLAKE3 CID
│   ├── policy/
│   │   └── engine.go                # policy.yaml 解析引擎（vault/standard/public/ephemeral TTL）
│   ├── auth/
│   │   └── ucan.go                  # 作用域 JWT / UCAN 验签与逐跳降权
│   ├── store/
│   │   ├── spi.go                   # ChunkStoreSPI 极简存储接口
│   │   ├── s3.go                    # AWS S3 / R2 / GCS / OSS / Ceph RGW / MinIO 适配器
│   │   ├── localfs.go               # 本地硬盘 / SMB / NFS 适配器
│   │   └── rclone.go                # Rclone 驱动桥接（70+ 消费级网盘与 NAS）
│   ├── fabric/
│   │   └── client.go                # 北向统一 FabricClient SDK
│   ├── mount/
│   │   ├── fuse.go                  # Linux/macOS/Windows FUSE 驱动与 POSIX 权限投影
│   │   └── passthrough.go           # 原样映射外部挂载（不动原文件读取 NAS/网盘）
│   ├── mcp/
│   │   └── server.go                # 原生 MCP Resource & Tool Server（stdio / HTTP）
│   └── gateway/
│       ├── homepage.go              # 无状态 HTTPS 分布式个人主页边缘网关
│       └── s3gw.go                  # 可选北向 S3 兼容网关
└── examples/
    ├── personal_hybrid_starmap.json # R2 + 家用 NAS + OneDrive 混合云 StarMap 示例
    └── default_policy.yaml          # vault / standard / public / ephemeral 策略模板
```

### 6.2 分阶段研发路线

可选模块按第 4.5 节的接口划分。P0 实现记录、条件提交、文件精确查找、全文检索和作用域隔离。P1 增加向量分片与混合检索。P2 在独立的离线操作日志与冲突处理就绪后支持多端离线编辑。以下为存储核心的独立路线。

* **Phase 1 — 核心内核与个人混合云 MVP**：落地 `pkg/uri`、`pkg/starmap`、`pkg/orbit`、`pkg/store`（`s3.go` + `localfs.go`）、`pkg/index`（CAS）、`pkg/data`（三层布局 + 可选端到端加密）、`pkg/policy`、`cmd/ax` CLI 与 `pkg/mcp`。 验收覆盖：新设备在调权后找到原根；两设备并发提交；恢复 `agents/` 时保留 `/docs/` 的并发写入；仅靠备池恢复 `vault`；只授权一个文件的 Agent 无法读取同一 Pack 的其他文件。
* **Phase 2 — 多端挂载、Rclone 桥接与个人主页网关**：交付 `pkg/mount/fuse.go`（UCAN 到 POSIX 权限投影）、`pkg/store/rclone.go`、`pkg/mount/passthrough.go` 与 `pkg/gateway/homepage.go`。
* **Phase 3 — 移动端 SDK、实时推送与企业联邦**：通过 `gomobile` 导出移动端核心库（适配 iOS FileProvider / Android SAF），增加可选轻量索引更新推送、`pkg/gateway/s3gw.go` 及企业多用户 OIDC/LDAP 身份映射。
