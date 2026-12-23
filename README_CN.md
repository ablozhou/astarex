<p align="center">
  <img src="docs/imgs/logo-text.png" alt="Astarex Logo" width="260" />
</p>

<h1 align="center">星云存储（Astarex）</h1>

<p align="center">
  <strong>AI 原生去中心化存储底座</strong>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-blue.svg" alt="License"></a>
  <a href="README.md"><img src="https://img.shields.io/badge/Language-English-blue.svg" alt="English Readme"></a>
  <a href="docs/PRD_CN.md"><img src="https://img.shields.io/badge/PRD-%E4%BA%A7%E5%93%81%E9%9C%80%E6%B1%82-brightgreen.svg" alt="PRD"></a>
  <a href="docs/ARCHITECTURE_CN.md"><img src="https://img.shields.io/badge/Architecture-%E7%B3%BB%E7%BB%9F%E6%9E%B6%E6%9E%84-orange.svg" alt="Architecture"></a>
  <a href="docs/ORBIT_CN.md"><img src="https://img.shields.io/badge/Orbit-%E8%B7%AF%E7%94%B1%E7%AE%97%E6%B3%95-purple.svg" alt="Orbit"></a>
  <a href="docs/DEV_GUIDE_CN.md"><img src="https://img.shields.io/badge/Dev_Guide-%E5%BC%80%E5%8F%91%E6%8C%87%E5%8D%97-teal.svg" alt="Developer Guide"></a>
</p>

**云厂商无关，大模型厂商无关——数据真正属于你自己，AI 也永远忠于你个人。**

Astarex 将本地设备、家用 NAS 与多云存储池化为无需自建服务器的统一空间。

**新账号默认加密索引元数据，文件正文默认不加密，包括 `/agents`。** 敏感文件使用 `ax put --encrypt` 或[按文件和目录配置加密](docs/KEYS_CN.md)。旧账号沿用原策略。

---

## 目录上传与下载

[知识检索与第三方 RAG 接入](docs/RAG_CN.md)使用 `ax kb`。本机 SQLite FTS5 索引跨进程复用，按来源修订增量更新。

多个定时任务或运行中的 SQLite 数据库请看[同步与版本恢复](docs/SYNC_CN.md)。`ax sync run --config sync.yaml` 执行一次，加 `--watch` 按各任务间隔常驻。

新账户默认设置主密码，本地和远端 vault 保存加密主密钥。旧账户用 `ax key protect` 迁移；新设备通过 `ax recover` 输入密码并提供存储配置恢复。详见[密钥说明](docs/KEYS_CN.md)和[实施路线](docs/ROADMAP_CN.md)。

```sh
ax push ./project ax://~/project
ax push --encrypt ./private ax://~/private
ax pull ax://~/project ./project-copy
ax push --watch --interval 10m ./project ax://~/project
```

`--watch` 在启动时同步一次，之后默认每 10 分钟检查本地内容，仅上传新增或内容变化的文件及新目录。用 `--interval 30s`、`5m` 或 `1h` 调整周期，可与 `--encrypt` 同用。失败后下一周期重试；无变化不提交。本地删除不会删除远端副本，远端修改也不会自动拉取。命令需保持运行，按 `Ctrl+C` 停止；重启后会重新全量上传。每次检查会读取本地文件计算哈希，权限及时间戳变化不触发上传。

递归复制源目录的**内容**到目标目录，包含隐藏文件和空目录。同名文件会被覆盖，目标中独有的内容会保留。`push` 将文件和目录作为一次原子提交发布，遇到符号链接或特殊文件会报错。`pull` 在每个文件下载成功后才替换原文件，整个目录的下载不是原子操作。不保留权限和时间戳。显式目录需要 AXM1 账户（新账户默认使用）。目前上传会将文件内容缓存在内存中，请为整个上传目录预留足够内存。

## 为什么会有 Astarex？

### 项目背景

在 AI 时代，每个人都会拥有自己的智能体（Agent），但现有的存储与云计算架构却把普通人挡在了门外：

- **大多数人用手机使用 Agent，却没有自己的服务器**：未来绝大多数人会在手机上随时随地唤起 AI Agent，但普通用户不可能为了跑 Agent 的记忆和数据去租一台 24 小时开机的云服务器。
- **换了设备，就“失忆”或被平台绑架**：今天在手机上用这个 AI，明天换到电脑或平板，或者换一个大模型平台，你的私人记忆、偏好和工具链就断开了；每个平台都把你的上下文锁在自己的围墙花园里。
- **个人数据与 Agent 迭代数据无处安放**：个人文档、照片散落在电脑、手机、家用 NAS 和各类网盘里，而 Agent 在日常交互中不断学习、迭代沉淀下来的私人记忆与技能，更需要一个长期、安全、随时可回滚的家。
- **传统分布式存储成本与门槛太高**：依赖中心元数据服务器，增删存储节点还会触发跨云迁移和天价出网流量费；AI 产生的海量极小文件更是让传统对象存储账单和延迟双双失控。

### Astarex 解决什么问题？

Astarex 为每个人提供**全球化、云厂商无关的用户级存储底座**，同时保存你的**个人数据**与 **Agent 不断迭代的私人数据**：

1. **手机可用、零服务器运维**  
   无需自建中心元数据服务器或流量代理。你可以直接把免额度的云存储、已有网盘、家用 NAS 或本地磁盘池化在一起，手机端直接安全读写，低成本甚至零月租运行自己的个人存储舱。
2. **全端切换设备，永远访问同一个“你的 Agent”**  
   无论你在手机、Mac、Windows 还是云端算力节点间切换，都能无缝连回同一份个人数据与 Agent 记忆金库；一旦 Agent 记忆被污染或误改，可一键按目录回滚历史快照，其他目录毫发无损。
3. **云厂商无关、扩容换云 `$0` 被动迁移费**  
   不绑定任何单一云厂商或大模型平台。接入更便宜的新云盘或新 NAS 后，新数据直接落入新池，老数据原地不动，彻底告别跨云搬家出网费。
4. **真正去中心化的个人主页**  
   只需把文章、简历或作品放入公开目录，即可通过轻量无状态边缘网关直接对外发布为一个全球可访问、多云冗余、永不被单一平台封号或绑架的**个人独立主页**。
5. **专为 AI 小文件与“算随数动”优化**  
   海量小文件自动内联或打包，在显式启用内容加密、单副本、一次批量写入同目录 10,000 个相同的 1 KiB 文本文件的本地模拟中，主池写请求减少了 **99.91%**；面对几 GB 的大文件，手机端只需派发限时降权只读令牌，让同区域算力节点就地处理并只回传结果。

---

## 本地快速体验

建议使用空目录。已有空间会拒绝重复初始化。仅在停写并确认需要重建时使用 `ax init --force`。请先阅读[密钥和备份说明](docs/KEYS_CN.md)。

在项目根目录使用 Go 1.26.5 或更高版本，无需任何云账号即可在本地体验最基础的**初始化、写入、查看、读取**流程：

```sh
export ASTAREX_HOME="$(mktemp -d)"
# 1. 安装 ax 命令到 GOPATH/bin（之后可直接运行 ax，无需 ./ 或 .\）
go install ./cmd/ax

# 2. 初始化本地空间与默认账号
ax init --user andy --domain local

# 3. 写入、列出、查找并读取文件
echo "Hello Astarex" | ax put - ax:///docs/hello.txt
ax ls ax:///docs/
ax locate ax:///docs/hello.txt
ax get ax:///docs/hello.txt
```

- `ax get` 会输出 `Hello Astarex`。
- `ax locate` 会显示文件所在的存储池区域及逻辑字节覆盖比例。

更多进阶操作（目录快照回滚、UCAN 授权令牌、MCP 服务调试、本地存储结构与测试套件），请参阅[开发与测试指南](docs/DEV_GUIDE_CN.md)。

---

## 当前进展与存储后端

上述手机、主页和就近计算描述产品目标。当前可在本地测试 CLI 和 MCP 工具。默认两个池位于同一目录树，不提供独立硬件容灾。S3 临时凭据由 SDK 接收，尚未提供托管签发和续期服务。生产端点需要单独联调。

| 模块 | 当前状态 |
| --- | --- |
| **核心存储与版本控制** | Go SDK 与 `ax` CLI、本地文件系统池、内联 / 聚合包 / 分片三层布局、原子批量写入、快照与按前缀回滚。 |
| **Cloudflare R2** | [配置私有桶与本地 vault 备份](docs/DEV_GUIDE_CN.md#24-cloudflare-r2)。使用 `ax r2 check` 检查连接，`ax init --r2-bucket` 新建空间。已通过模拟服务测试。 |
| **S3 兼容存储** | 内置 SigV4 适配器，支持自定义端点与按池凭据（`fabric.Options.PoolCredentials`）；作为索引主池前需确认端点支持范围读与条件写。 |
| **声明式存储策略** | 按路径前缀配置端到端加密、跨云副本与 TTL 过期策略，参见 [default_policy.yaml](examples/default_policy.yaml) 与 [personal_hybrid_starmap.json](examples/personal_hybrid_starmap.json)。 |
| **后续规划（Phase 2 & 3）** | 操作系统原生挂载（FUSE / FileProvider / WinFsp）、原样映射外部挂载、Rclone 70+ 网盘桥接、HTTPS 个人主页网关与北向 S3 兼容网关。 |

---

## 文档导航

| 文档 | English | 简体中文 |
| --- | --- | --- |
| 产品愿景、痛点场景与演进路线 | [PRD](docs/PRD.md) | [产品需求文档](docs/PRD_CN.md) |
| 保存、校订、检索及清理资料 | [Document management](docs/KNOWLEDGE.md) | [资料管理指南](docs/KNOWLEDGE_CN.md) |
| 定时同步目录与 SQLite | [Sync](docs/SYNC.md) · [Roadmap](docs/SYNC_ROADMAP.md) | [同步](docs/SYNC_CN.md) · [路线图](docs/SYNC_ROADMAP_CN.md) |
| 系统架构、协议规范与 Go 接口 | [Architecture](docs/ARCHITECTURE.md) | [系统架构文档](docs/ARCHITECTURE_CN.md) |
| Orbit（基于不可变拓扑的对象路由） | [Orbit](docs/ORBIT.md) | [Orbit 算法文档](docs/ORBIT_CN.md) |
| CLI 命令详解、MCP 调试与测试指南 | [Developer Guide](docs/DEV_GUIDE.md) | [开发与测试指南](docs/DEV_GUIDE_CN.md) |
| Cloudflare R2 实测与验证步骤 | [R2 Testing](docs/R2_TESTING.md) | [R2 实测指南](docs/R2_TESTING_CN.md) |
| 常见问题解答 | [FAQ](docs/FAQ.md) | [常见问题](docs/FAQ_CN.md) |
