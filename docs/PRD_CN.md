<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# 产品需求文档（PRD）：星云存储（Astarex）

[English](PRD.md) · 简体中文

**项目名称：** 星云存储（Astarex）

**产品定位：** AI 原生去中心化存储底座（AI-Native Decentralized Storage Fabric）

**文档版本：** 1.0.0

**当前状态：** 草案 / 准备进入架构细化与工程实现

**核心开发语言：** Go（跨平台零依赖单二进制内核）

> 版本说明：下文描述产品目标。新账号默认加密索引元数据，文件内容由用户按文件或目录选择加密，包括 `/.agents`。已有空间保留原策略。详见[保护范围与限制](KEYS_CN.md)。

## 1. 执行摘要与产品愿景

### 1.1 产品愿景

面向人类与 AI Agent 的数据应当像水一样自由流动——彻底脱离单一终端设备、操作系统、公有云厂商或大模型平台的绑架。

**星云存储（Astarex）** 是一套 **AI 原生去中心化存储底座**，它将公有云对象存储（AWS S3、Cloudflare R2、GCP GCS、阿里云 OSS）、私有云（Ceph RGW、MinIO）、家用/企业 NAS、消费级网盘以及本地硬盘池化为统一、无中心的全球 **`ax://`** 命名空间。通过客户端确定性路由算法（**Orbit** + **StarMap**）与内容寻址不可变数据块（Chunks），Astarex 彻底消灭了中心化元数据服务器，为个人与企业提供永久的数据主权、全端无缝协同以及“算随数动”的数据局部性能力。

### 1.2 产品边界：Astarex 是什么 vs. 不是什么

| Astarex **是什么** | Astarex **不是什么** | 
| ----- | ----- | 
| **跨云与异构虚拟存储底座（Meta-SDS）**：将公有云对象存储、NAS、网盘和本地磁盘统一抽象为 `ax://`。 | **不是**裸块存储系统（不提供 iSCSI / NBD / RBD 替代，不直接管理裸盘扇区）。 | 
| **无中心元数据与算路层**：基于 DNS/`.well-known` 域发现、`Orbit + StarMap` 本地直算与 CAS 版本化用户索引。 | **不是**区块链或发币项目（零挖矿、零 Gas 费、无 PoRep/PoSt 慢速共识封装）。 | 
| **跨模型、跨设备的 AI 记忆金库与个人数据舱**：支持版本快照回滚与零信任细粒度授权。 | **不是**笨重的中心化元数据数据库集群，也不是单一云厂商的封闭网盘。 | 
| **位置感知数据面**：暴露 `Locate()` 物理位置提示，赋能上层调度器将算力下发至就近数据。 | **不是**算力调度器或容器编排引擎（计算调度交由 Octpex、Kubernetes 或 Ray 等上层系统）。 | 

## 2. 行业痛点与破局方案

| 核心痛点 | 现有云存储与 AI 存储的局限 | Astarex 的破局设计 | 
| ----- | ----- | ----- | 
| **云厂商锁定与天价出网费** | 传统分布式存储（如 Ceph CRUSH）在增删节点时自动重平衡迁移数据，跨公有云会触发天价出网流量费（Egress Fee）。 | **版本固化 `Orbit + StarMap`**：拓扑升级仅影响新写入数据，老数据原地不动，彻底杜绝被动跨云搬家流量费。 | 
| **中心化元数据瓶颈** | 传统分布式文件系统依赖专用的中心元数据集群（MDS/MySQL/TiKV），运维重、成本高且存在单点故障。 | **无中心用户级分片索引**：每个用户的目录树以内容寻址对象形式存入底层云，利用云存储原生 CAS（`If-Match: ETag`）防并发覆盖。 | 
| **AI 记忆孤岛与多端割裂** | ChatGPT、Claude 与本地工具将记忆锁死在各自平台；手机、Mac、PC 与云服务器间同步海量文件体验割裂。 | **统一 `ax://` 与 `.agents/` 记忆金库**：全端共享同一份加密记忆与技能库，支持类 Git 一键快照回滚防投毒。 | 
| **海量小文件 API 成本爆炸** | AI Agent 产生海量极小文件（日志、Prompt、源码、RAG 切片），若一文件一 S3 对象，延迟和 API 账单双双爆炸。 | **三层自适应文件布局**：`< 16KB` 内联进索引页；`16KB–4MB` 按目录聚合打包为 `16–64MB` 大包；`> 4MB` 并发条带分片。 | 
| **数据重力与盲目拉取** | 手机或中心 Agent 为了做一次轻量分析，被迫跨网下载数 GB 原始文件。 | **原生 `Locate()` + 传引用代算**：根据文件元数据中的已确认副本确定云区域，将 `ax://` 指针与限时降权令牌派发给就近算力节点。 | 

## 3. 产品目标与量化基准

| 目标维度 | 目标基准 | 验证方式 | 
| ----- | ----- | ----- | 
| **中心元数据基础设施成本** | `0` 台强制中心元数据服务器或流量代理 | 客户端直连对象存储 / 本地存储的纯点对点路径 | 
| **小文件写入 API 降本** | 同一目录一次导入 10,000 个 1 KiB 文件，云端 `PUT` 数目标减少 $\ge 99\%$ | 同副本数下，对比一次 `PutBatch` 提交和逐文件写独立对象，计入数据、索引页和根提交。单文件 `Put` 单独测量。 |
| **极小文件读取延迟** | 索引页命中缓存后 $< 1\text{ ms}$ | 内联数据随索引页直出，`0` 次额外云端网络往返 | 
| **拓扑变更被动迁移费** | 增删云节点时被动跨云流量费为 `$0` | 元数据固化写入时的 `starmap_version` | 
| **多端并发写入一致性** | 零静默覆盖（Zero Silent Overwrite） | 底层对象存储原生 `If-Match: ETag` 乐观锁 + 冲突分支 | 
| **单二进制交付体积** | $< 30\text{ MB}$ 跨平台 Go 单文件（`ax`） | 覆盖 Linux / macOS / Windows / ARM 架构 NAS | 

## 4. 目标用户与部署形态

1. **个人与混合边缘用户（`profile: personal`）**

   * **需求**：把家里 NAS、Mac/PC 硬盘、免费额度的 Cloudflare R2 和已购网盘（Google Drive / OneDrive）池化为统一私有空间 `ax://~/`，供手机 Agent、电脑软件与分布式个人主页共用。

   * **体验**：零中心服务器月租；私密区端到端加密；手机端按需流式读取不占本地空间。

2. **AI 开发者与多智能体构建者（`profile: developer`）**

   * **需求**：为本地和云端 Agent 提供共享、可版本回滚的长期记忆与数据工件库，支持原生 MCP、POSIX FUSE 挂载与 `Locate()` 局部性提示。

   * **体验**：在沙盒中挂载只读降权令牌；发生记忆投毒时一键回滚 `.agents/` 快照。

3. **托管型跨云存储运营商（`profile: operator` — Storage MVNO）**

   * **需求**：批量采购多云批发存储，维护统一 `.well-known/starmap.json`，对外向普通用户提供开箱即用的 `ax://user@operator.com/` 账号与统一账单。

4. **企业自带云模式（`profile: enterprise` — BYOC）**

   * **需求**：统一纳管企业已有的 AWS S3、GCP GCS 与自建 Ceph RGW，消除厂商锁定，支持数据主权合规标签、LDAP/OIDC 身份映射与零信任权限收敛。

## 5. 核心概念与端到端流转

### 5.1 核心产品原语

* **`ax://` 联邦 URI 规范**：遵循 RFC 3986（`ax://[user@]domain[:port]/path`），结合 Unix 惯例提供极简本域缩写（`ax://~/` 代表当前用户，`ax://~andy/` 代表默认域内用户，`ax:///` 代表默认域公共根空间）。

* **`StarMap`（不可变多云拓扑图）**：发布在 `https://<domain>/.well-known/starmap.json`（或本地文件）的轻量级（几 KB）签名 JSON，描述云池、区域、权重、成本层级与合规标签。

* **`Orbit`（无中心确定性路由算法）**：客户端本地运行的层级化 Rendezvous Hashing 算法，输入对象/分片 ID 与 `StarMap` 直接算出物理落点，零中心查询且不触发自动重平衡。

* **用户级分片索引（User Index）**：基于分片 Merkle B-Tree / Prolly Tree 的个人目录树，按 `256KB–1MB` 不可变索引页存储，支持百万级小文件按需拉取与增量同步。

* **`ChunkStoreSPI`**：存取不可变对象并支持按范围读取。索引主池还须支持原子条件创建和按版本更新。

### 5.2 端到端寻址与数据流转图

```mermaid
%%{init: {"themeVariables": {"background": "transparent", "mainBkg": "transparent", "subGraphBkg": "transparent", "clusterBkg": "transparent", "edgeLabelBackground": "transparent"}}}%%
flowchart TD
    classDef default fill:none;

    REQ["1. 客户端 / Agent 发起请求\nax://andy@abloz.com/docs/report.pdf"] --> DISCOVER["2. 域发现（强缓存）\n拉取 https://abloz.com/.well-known/starmap.json"]
    DISCOVER --> HOME["3. 读取签名账号记录\n定位 home_pool_id"]
    HOME --> INDEX["4. 读取根指针与索引页\n解析 CID 和已确认的池 ID"]

    INDEX --> MODE{"5. 访问模式判断"}
    MODE -->|"Locate() 位置提示\n（算随数动）"| LOC["返回物理云/区域分布图\n派发降权令牌至就近算力节点"]
    MODE -->|"极小文件内联\n（< 16KB）"| INLINE["直接返回索引页内嵌数据\n（0 次额外云端 I/O）"]
    MODE -->|"聚合包 / 分片"| POOLS["6. 按记录的 StarMap 版本\n解析已确认的池位置"]

    POOLS --> IO["7. 并发直连底层存储\n（S3 / R2 / Ceph RGW / NAS / Rclone）"]
    IO --> CRYPTO["8. 可选客户端解密与 CID 校验\n通过 SDK / MCP / FUSE / HTTPS 网关交付"]

```

## 6. 核心功能需求

### 6.1 联邦 `ax://` URI 与域发现

* **FR-1.1 完整与省略语法**：支持跨组织联邦写法（`ax://andy@abloz.com/path`，支持可选 `:port` 用于本地调试或内网网关）、仅指定域名公共空间（`ax://abloz.com/public/...`）、本域用户（`ax://~andy/path`）、当前用户自身（`ax://~/path`）及默认域公共根（`ax:///shared/...`）。

* **FR-1.2 零中心引导**：通过 `https://<domain>/.well-known/starmap.json` 或 DNS TXT（`_astarex.<domain>`）发现并验证签名拓扑图；支持无公网域名纯内网/单机运行（`default_domain = local`）。

### 6.2 无中心算路（`Orbit + StarMap`）与一致性

* **FR-2.1 全端一致算路**：各端通过 Orbit 为新写入选择相同的候选池，通过签名账号记录定位用户的索引主池。

* **FR-2.2 无重平衡拓扑演进**：记录写入时的 `starmap_version` 和已确认的池 ID，保留仍被引用的历史拓扑。策略或权重变更后仍可原地读取旧数据。

* **FR-2.3 索引单主强一致 CAS**：每个账号固定 `home_pool_id`。根指针仅首次条件创建；后续提交先持久化引用对象，再以 CAS 发布。并发冲突时合并或保留冲突副本。主池不可用时暂停写入，可从完整备份只读恢复；迁主须显式交接。

* **FR-2.4 就近优先与惰性地理迁移**：读取优先走低延迟或零出网费副本；短期出差保持存量不动（依赖本地/边缘缓存），长期常驻变更 `Home Region` 后仅对热数据执行惰性迁移。 更换设备或短期漫游只改变读取端的位置。按用户选择迁移热数据时，先完成新副本校验，再提交位置变更；账号主池独立交接。

### 6.3 三层自适应文件布局与内容感知

* **FR-3.1 按体积自适应存储**：

  * `< 16KB`：直接内联存入目录索引叶子页。

  * `16KB – 4MB`：按目录亲和顺序打包为 `16–64MB` 不可变聚合大包（Pack Object），删除空洞超阈值（如 `> 50%`）时后台异步压缩回收。

  * `> 4MB`：切分为 `4–64MB` 分片（媒体/权重采用固定大块，可变文本/代码/数据库可选 FastCDC 内容定义分块），支持多云并发条带传输与精准 `HTTP Range` 读取。

* **FR-3.2 内容感知压缩**：对已压缩文件（`.mp4`、`.jpg`、`.zip`、`.safetensors`）自动跳过压缩；对文本、代码、JSON 和日志自动启用 Zstd/LZ4 高速压缩。

### 6.4 声明式存储策略（`policy.yaml`）

* **FR-4.1 目录级策略模板**：按路径前缀继承加密、跨云备份与自动清理策略：

  * `vault`（金库级）：强制 `e2e` 加密，永久保留历史快照。配置的 2–3 个跨云副本写齐、备池具备可恢复快照后才向调用方确认成功。

  * `standard`（标准级）：默认开启 `e2e`，可关闭。主副本持久化并提交后返回成功，异步完成冷备和冷热分层。

  * `public`（公开级）：明文（`encryption: none`）兼容 CDN/网关、优先零出网费云。

  * `ephemeral`（临时级）：单个就近副本，不跨云同步。TTL 到期后读取和恢复均不再暴露该条目；维护客户端在线时执行物理清理。

### 6.5 北向与南向生态兼容

* **FR-5.1 北向接入接口**：

  * 原生 `ax://` Go SDK 与 CLI（`ax ls`、`ax stat`、`ax get`、`ax put`、`ax locate`、`ax starmap`）。

  * 内置 **MCP Resource Server**（`stdio` / Streamable HTTP），零代码接入任意 AI Agent。

  * **操作系统原生挂载**：Linux FUSE、macOS FileProvider / macFUSE、Windows WinFsp / Cloud Files API、手机端 iOS File Provider / Android SAF。

  * **可选 S3 兼容网关**：让 DuckDB、Spark、Ray 等传统数据工具零改造读写 `ax://`。

* **FR-5.2 南向存储适配（`ChunkStoreSPI`）**：

  * `S3Adapter`（AWS S3、Cloudflare R2、GCS、阿里云 OSS、Ceph RGW、MinIO）。

  * `LocalFSAdapter`（本机硬盘、已挂载的 EBS/RBD、局域网 SMB/NFS）。

  * `RcloneAdapter` / WebDAV（一键接入全球 70+ 消费级网盘与 NAS）。

  * 同时支持**切片池化模式（Chunk Pool）**与**原样映射模式（Passthrough / External Mount）**。 托管池可直接建在已挂载的本地卷上；其中已有的普通文件需显式导入。规划中的原样映射直接读取外部文件，要对外部变化保留可复现快照，需要导入托管副本或使用源端保留的版本。

### 6.6 零信任权限与本地 POSIX 映射

* **FR-6.1 云端能力令牌**：以加密签名的作用域短期令牌（JWT / UCAN）作为唯一权限裁决源。

* **FR-6.2 本地挂载权限投影**：

  * *单身份 / 沙盒映射模式（默认）*：将挂载目录下所有文件属主投影为当前本地 `UID/GID`，根据令牌作用域动态合成 POSIX `rwx` 权限位，越权写操作由 FUSE 层直接拦截返回 `EACCES`/`EROFS`。

  * *多用户宿主机模式*：对接本地 `/etc/passwd`、LDAP 或 OIDC 映射表，按内核传入的调用者 `UID` 实时鉴权。

* **FR-6.3 受限 Agent 代读**：可信宿主上的 `ax mcp serve` 按任务授权逐次校验逻辑文件读取。后端凭据、解密密钥，以及同一索引页或 Pack 中的其他文件均留在可信侧。

### 6.7 算随数动、AI 记忆金库与分布式个人主页

* **FR-7.1 `Locate()` 局部性接口**：按区域返回已确认副本覆盖的逻辑字节比例。两个区域各有完整副本时各报 100%，计算节点的网络可达性由调度端另行判断。

* **FR-7.2 AI Agent 记忆金库（`.agents/`）**：规范化存储跨模型长期记忆、嵌入式向量分片（如 LanceDB）、进化沉淀的动态 MCP 工具与人工纠错规则，支持快照一键回滚防记忆污染。 恢复目录时仅对目标子树提交新版本，保留其他目录的当前内容。

* **FR-7.3 分布式个人主页（HTTPS 边缘网关）**：通过极轻量无状态边缘网关，将 `https://<operator>/~<user>/<path>`、`https://<user>.<operator>/<path>` 或个人独立域名 `https://<custom-domain>/<path>` 直接映射至 `ax://<user>@<domain>/public/<path>`。

## 7. 生态定位与对比矩阵

| 系统 / 项目 | 核心定位 | 与 Astarex 的关系 | 
| ----- | ----- | ----- | 
| **Ceph** | 数据中心级统一存储（块/对象/文件） | **南向互补**：私有云 Ceph RGW 可直接作为 Astarex `ChunkStoreSPI` 下的高性能底层存储池。 | 
| **JuiceFS / SeaweedFS** | 基于对象存储的分布式 POSIX 文件系统 | **架构差异**：依赖中心化元数据引擎（Redis/TiKV/MySQL）或 Master 节点；Astarex 用 `Orbit + StarMap` 消灭中心元数据，并原生引入联邦 `ax://` 与 AI 记忆原语。 | 
| **IPFS / Storj / Filecoin** | Web3 内容寻址 / 去中心化存储 | **取精华去糟粕**：吸收 CID、端到端加密与 UCAN 能力令牌，彻底剥离公链共识、挖矿与代币结算。 | 
| **Octpex** | 仿生分布式端云多智能体调度底座 | **深度协同**：Astarex 担任持久化跨云数据面与 `.agents/` 长期记忆库；Octpex 调用 `Locate()` 将边缘 Octo-Arm 调度至就近数据。 | 
| **Airlok** | 零信任多智能体安全隔离气闸 | **深度协同**：Airlok 将 `ax://` 路径通过逐跳降权令牌安全挂载进 MicroVM 沙盒。 | 

## 8. 典型应用场景示例

1. **跨设备个人 AI 记忆舱**：个人开发者将家里 8TB NAS（通过 Tailscale 接入）、免费额度 Cloudflare R2（存放索引与热数据）及 1TB OneDrive（加密冷包归档）池化，让 Mac、手机 Agent 与云端编程 Agent 共享 `ax://~/.agents/` 且随时可回滚。

2. **手机 Agent 传引用代算**：在手机上让 Agent 分析 5GB Parquet 数据集，手机不下载原始文件，而是将 `ax://andy@abloz.com/data/sales.parquet` 与 10 分钟只读令牌发给位于同区域的云端算力节点就地处理。

3. **零运维分布式个人主页**：在 Mac Finder 里把 Markdown 文章或简历拖入 `ax://~/public/`，个人主页 `https://abloz.com/` 全球即时更新，多云冗余永不宕机。

4. **企业跨云 AI 数据湖**：企业将 AWS S3、GCP GCS 与自建 Ceph RGW 统一纳入 `ax://corp.com/`，供 DuckDB / Ray 通过 `Locate()` 与 FUSE 零改造高速分析，彻底规避云厂商锁定。

## 9. v1.0 非目标边界与演进路线

### 9.1 明确非目标（v1.0 Non-Goals）

* 不支持原生裸块存储（iSCSI / NBD / RBD）或高 IOPS 关系型数据库直挂。

* 不引入加密货币、区块链共识或去中心化带宽计费协议。

* 不提供类似 Google Docs 的字符级实时协同编辑（CRDT）。

### 9.2 分阶段演进路线

Phase 1 的完成状态与剩余工作见[实施状态与下一步](ROADMAP_CN.md)，包括密码加密 key、远端元数据、按需缓存和离线一致性。

* **Phase 1 — 核心内核与个人混合云 MVP（`ax` CLI + MCP）**：实现 `ax://` 解析、`.well-known/starmap.json` 加载、`Orbit` 算路、`S3Adapter` + `LocalFSAdapter`、三层大小文件自适应布局、CAS 用户索引、`policy.yaml` 策略、`Locate()` 及内置 MCP Server。

* **Phase 2 — 多端挂载与 Rclone 桥接**：交付 Linux/macOS/Windows FUSE 挂载与 POSIX 权限投影、`RcloneAdapter`（70+ 网盘与 NAS）、原样映射外部挂载，以及 `/public/` 分布式个人主页 HTTPS 边缘网关。

* **Phase 3 — 移动端 SDK、运营商模式与企业联邦**：通过 `gomobile` 导出移动端核心库适配 iOS FileProvider / Android SAF，增加可选轻量索引更新推送、北向 S3 兼容网关与企业多用户 OIDC/LDAP 身份映射。
