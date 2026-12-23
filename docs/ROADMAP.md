# Astarex 现状检查与研发计划（不提交）

> 2026-12-13 更新：[代码复核与改进计划](REVIEW-2026-12-13.md) 记录了新增的发布阻断项、复现实验和验收条件。以下保留 12 月 8 日的历史计划，优先级和排期以新计划为准。

> 生成日期：2026-12-08  
> 对照基准：`docs/PRD_CN.md`、`docs/ARCHITECTURE_CN.md`、`docs/ORBIT_CN.md`

---

## 一、现状盘点：已完成 vs. 缺失项

### 1. 已完成（Phase 1 核心内核与验收基准）
- **协议与路由层**：`pkg/uri`（`ax://` 解析与 `~` / `///` 展开）、`pkg/starmap`（Ed25519 签验、`.well-known` / DNS TXT 发现与历史版本缓存）、`pkg/orbit`（版本固化 HRW 算路、`Locate()` 区域覆盖率）。
- **策略与零信任鉴权**：`pkg/policy`（`vault`/`standard`/`public`/`ephemeral`）、`pkg/auth`（EdDSA UCAN/JWT 离线验证与逐跳单调降权）。
- **存储与数据平面**：`pkg/store`（`ChunkStoreSPI`、`RootStore`、`LocalFSAdapter`、`S3Adapter`）、`pkg/data`（BLAKE3 CID、Zstd、AES-256-GCM、FastCDC、PackBuilder）。
- **分片索引与上层接入**：`pkg/index`（256KB–1MB 分片 Prolly Tree、单主 CAS、三路合并、子树快照回滚、`vault` 备池恢复）、`pkg/fabric`（统一 `Client` SDK）、`pkg/mcp`（`stdio`/HTTP MCP Server）、`cmd/ax`（单二进制 `ax` CLI，约 11.15 MB）。
- **测试验证**：`go test ./...` 全部通过，包括 `PutBatch` 10,000 小文件减少 99.91% PUT 请求、并发 CAS 合并、`.agents/` 回滚保留 `/docs/`、主池宕机仅靠备池恢复 `vault`、MCP Pack 隔离。

### 2. 当前代码与文档对比的缺失项

#### A. Phase 1 工程加固与细节缺口
1. **多云凭证持久化配置（`credentials.yaml`）**：`cmd/ax` 尚未读取池级 S3/R2 凭据配置，CLI 暂不能直接连入真实 S3/R2 端点。
2. **显式迁主流程（`MigratePrimary`）**：`ARCHITECTURE_CN.md` §3.2 定义了“封锁旧根（`ReadOnly: true`）→ 拷贝并校验最终提交 → 提升 `epoch` 发布新账号记录”，目前仅实现客户端只读/世代不匹配报错，缺少迁主执行器与 CLI 命令。
3. **Pack 空洞回收与 TTL 物理清理（GC）**：目前已有 `NeedsCompaction()` 判断与 `IsExpired()` 逻辑隐藏，缺少独占维护窗口下的重打包与无引用对象清理器。
4. **索引页端到端加密**：目前文件内容已 E2E 加密，但 `LeafPage` 与 `TreeManifest` 仍为明文 JSON，文件名与目录结构对底层存储可见。
5. **MCP HTTP 安全边界加固**：`pkg/mcp/server.go` 的 HTTP 模式尚未强制校验受信签发者（`iss`）白名单与服务受众（`aud`）。
6. **包级独立单测与跨语言向量**：`pkg/starmap`、`pkg/policy`、`pkg/index`、`pkg/mcp` 缺少独立单元测试文件；`ORBIT_CN.md` §6 提到的跨语言兼容性测试向量（含 `u == 1` 边界与近同分排序）尚未固化为独立向量集。

#### B. Phase 2 规划未实现模块
1. **操作系统原生挂载（`pkg/mount/fuse.go`）**：Linux FUSE / macOS macFUSE / Windows WinFsp 挂载驱动与 UCAN → POSIX `UID/GID/rwx` 权限投影。
2. **原样映射外部挂载（`pkg/mount/passthrough.go`）**：不改写已有 NAS 或网盘文件结构，直接映射进 `ax://`。
3. **Rclone 存储适配器（`pkg/store/rclone.go`）**：桥接 70+ 消费级网盘（OneDrive / Google Drive / WebDAV 等）。
4. **分布式个人主页边缘网关（`pkg/gateway/homepage.go`）**：无状态 HTTPS 网关，将 `https://user.op.com/...` 或独立域名映射至 `ax://user@domain/public/...`。

#### C. Phase 3 规划未实现模块
1. **移动端 SDK（`gomobile`）**：导出 iOS FileProvider / Android SAF 核心库，真正支撑“手机无服务器直连多云”。
2. **轻量索引更新推送**：多端实时同步最新提交，降低移动设备轮询功耗与延迟。
3. **北向 S3 兼容网关（`pkg/gateway/s3gw.go`）**：让 DuckDB / Spark / Ray 零改造读写 `ax://`。
4. **企业级多用户身份映射**：OIDC / LDAP 对接与合规审计日志。

---

## 二、分阶段研发计划

### Milestone 1：Phase 1 生产可用加固（建议 1–2 周）
- **M1.1 真实多云 CLI 接入**：在 `cmd/ax` 增加 `~/.astarex/credentials.yaml` 加载与 `ax pool add/test`，打通 Cloudflare R2 + AWS S3 + LocalFS 混合云联调。
- **M1.2 显式迁主与 GC 维护**：实现 `index.Manager.MigratePrimary()` 与独占窗口 GC（Pack >50% 空洞重打包 + 过期 `ephemeral` 与悬空 Chunk 清理）。
- **M1.3 索引页加密与 MCP 安全加固**：支持 `LeafPage` / `TreeManifest` 可选 AEAD 加密；为 `mcp.Server` 增加 `TrustedIssuers` 与 `ExpectedAudience` 配置。
- **M1.4 完善单测与 Orbit 测试向量**：补齐 `starmap`、`policy`、`index`、`mcp` 单测，输出 `docs/vectors/orbit_v1.json` 跨语言测试向量。
- **M1.5 无公网域名下的加密引导与极简恢复（Serverless Bootstrap）**：在 `init` / 拓扑变更时，将 `starmap.json`、`starmaps/`、`accounts/<user_hash>.json`（及可选加密封装的 `domain.key`）用 `master.key` / 口令派生的 KEK 端到端加密后同步存入主池（如 `bootstrap/<user_hash>.enc`）；新设备只需配好存储接入（如 R2 桶与凭据）+ 提供主密钥/口令，即可通过 `ax recover` 一键拉取解密并恢复全部状态，无需 `.well-known` 公网服务。
- **M1.6 整目录批量拉取与同步**：增加 `ax pull` 与 `ax push`（底层复用 `PutBatch` 原子提交），方便本地编辑后一键同步。

### Milestone 2：去中心个人主页与生态挂载（Phase 2，建议 3–4 周）
- **M2.1 HTTPS 个人主页网关**：实现 `pkg/gateway/homepage.go`（支持路径模式 `/~user/`、子域名模式 `user.op.com` 与独立域名 BYOD）及 `ax gateway serve` 命令，并补充中英文部署指南。
- **M2.2 Rclone 适配器**：实现 `pkg/store/rclone.go`，支持个人网盘作为冷备与普通数据池。
- **M2.3 原样映射与 FUSE 挂载**：实现 `pkg/mount/passthrough.go` 与 `pkg/mount/fuse.go`（优先交付 Linux FUSE + Windows WinFsp / macOS 适配），验证单身份沙盒权限拦截（`EACCES`/`EROFS`）。

### Milestone 3：手机优先与企业扩展（Phase 3，建议 4–6 周）
- **M3.1 移动端核心库**：使用 `gomobile` 封装 `pkg/fabric` 为 Android AAR / iOS XCFramework，验证手机端无服务器直连 R2/NAS 读取与 `Locate()` 派算。
- **M3.2 北向 S3 兼容网关**：实现 `pkg/gateway/s3gw.go`，配合 DuckDB 验证零改造查询 `ax://` 中的 Parquet 数据集。
- **M3.3 轻量索引推送与企业联邦**：增加可选 WebSocket/SSE 提交通知与 OIDC/LDAP 多用户映射。
