<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# 系统架构与工程设计文档：星云存储（Astarex）

[English](ARCHITECTURE.md) · 简体中文

**项目名称：** 星云存储（Astarex）  
**产品定位：** AI 原生去中心化存储底座（AI-Native Decentralized Storage Fabric）  
**文档版本：** 1.0.0  
**核心开发语言：** Go（跨平台零依赖单二进制内核）  
**文档范围：** 三层系统拓扑、协议规范、`Orbit + StarMap` 算路引擎、核心数据契约、Go SPI/SDK 接口定义、核心执行流程与工程目录规划  

---

## 1. 系统总体架构

Astarex 严格践行**“上层逻辑虚拟存储底座”与“底层哑物理存储”彻底解耦**的设计原则。所有寻址、索引、策略与加密均在客户端无状态完成，系统**无强制中心化元数据服务器**，也**无中心化数据流量代理**。

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    subgraph NORTH["1. 北向接入层（全端与 AI 原生接口）"]
        direction LR
        CLI["ax CLI 与 Go SDK\n（原生 ax:// + Locate）"]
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

以加密签名的无状态能力令牌作为唯一权限裁决源，原生支持**逐跳单调降权**（与 **Airlok** 无缝兼容）：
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
* **目录快照恢复**：创建快照时固定不可变提交 ID，以此作为 `snapshotID`。`Rollback(prefix, snapshotID)` 把该前缀的历史内容恢复到当前树，重建受影响的索引页，以 CAS 发布新提交。若仅其他路径并发更新，则基于最新根重试；目标路径同时变化则报告冲突。恢复 `.agents/` 会保留 `/docs/` 较新的修改。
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
* `ax_snapshot_rollback(uri_prefix, snapshot_id)` — 一键回滚 `.agents/` 记忆库快照。

受限 Agent 由可信的 `ax mcp serve` 代读。后端凭据和解密密钥由该进程持有，各项操作统一在存储访问层鉴权。桌面模式由可信启动器将任务授权绑定到 `stdio` 子进程；可执行代码的 MicroVM 通过 Streamable HTTP 访问 VM 外的服务，服务验证专为它签发的短期访问令牌，再将调用者与任务授权绑定。进入沙盒的只有获准读取的文件内容，后端凭据和解密后的索引页、Pack 留在可信宿主。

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
    HINT -->|"2. 签发 10 分钟只读 UCAN\n+ 传递 ax:// 指针"| SCHED["上层算力调度器\n（Octpex / K8s / Ray）"]
    SCHED -->|"3. 就近派发任务至\nAWS us-west-2 节点"| WORKER["边缘算力节点\n（Airlok MicroVM）"]
    WORKER -->|"4. 按任务授权调用 ax_read"| MCP["VM 外可信宿主\nax mcp serve"]
    MCP -->|"5. 在同区域读取获准数据"| S3["AWS S3 us-west-2"]
    WORKER -->|"6. 仅返回 2KB 分析结果"| MOBILE
```

### 5.3 FUSE / 操作系统挂载 POSIX 权限投影流程
1. **挂载初始化**：执行 `ax mount ax://andy@abloz.com/docs /mnt/docs --token <ucan>`，解析 UCAN 令牌并在本地注册 FUSE 文件系统。
2. **单身份 / 沙盒映射模式（默认）**：所有 `getattr()` 将文件属主投影为当前挂载用户的 `uid`/`gid`，并根据令牌作用域动态合成 POSIX 权限位（仅读 `ax/read` $\rightarrow$ `0444`；读写 $\rightarrow$ `0644`）。越权的 `write()` 或 `chmod +w` 在 FUSE 层直接拦截并返回 `EACCES`/`EROFS`。
3. **多用户宿主机模式**：每次内核系统调用传入 `fuse_ctx.uid`，守护进程通过 `/etc/passwd`/LDAP/OIDC 映射表查出对应的 Astarex 身份并实时校验其令牌与 ACL。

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
* **Phase 1 — 核心内核与个人混合云 MVP**：落地 `pkg/uri`、`pkg/starmap`、`pkg/orbit`、`pkg/store`（`s3.go` + `localfs.go`）、`pkg/index`（CAS）、`pkg/data`（三层布局 + 可选端到端加密）、`pkg/policy`、`cmd/ax` CLI 与 `pkg/mcp`。 验收覆盖：新设备在调权后找到原根；两设备并发提交；恢复 `.agents/` 时保留 `/docs/` 的并发写入；仅靠备池恢复 `vault`；只授权一个文件的 Agent 无法读取同一 Pack 的其他文件。
* **Phase 2 — 多端挂载、Rclone 桥接与个人主页网关**：交付 `pkg/mount/fuse.go`（UCAN 到 POSIX 权限投影）、`pkg/store/rclone.go`、`pkg/mount/passthrough.go` 与 `pkg/gateway/homepage.go`。
* **Phase 3 — 移动端 SDK、实时推送与企业联邦**：通过 `gomobile` 导出移动端核心库（适配 iOS FileProvider / Android SAF），增加可选轻量索引更新推送、`pkg/gateway/s3gw.go` 及企业多用户 OIDC/LDAP 身份映射。
