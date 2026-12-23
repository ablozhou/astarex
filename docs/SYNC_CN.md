# 1. 文件与数据库同步

[English](SYNC.md) · [示例配置](../examples/sync.yaml) · [开发路线](SYNC_ROADMAP_CN.md)

单个普通目录可继续用 `ax push --watch --interval 10m ./notes ax://~/documents/notes` 和 `ax pull`。需要管理多个周期、下载任务或备份运行中的 SQLite 时，用 `ax sync`。每个任务只沿一个方向传输。数据库备份是保留历史版本的推送，恢复可另存为独立文件。

| 任务类型 | push 的 local | pull 的 local | 行为 |
| --- | --- | --- | --- |
| directory | 本地目录 | 本地目录 | 推送加密，常驻时按内容哈希跳过未变化文件，重启全量上传。下载每轮全量拉取，逐文件覆盖同名文件。两端都保留目标独有文件。 |
| sqlite | 现有数据库文件 | 专用只读副本目录 | 推送一致快照，按块复用。下载完成并通过校验后切换 CURRENT，保留旧副本。 |

## 2. 写端配置与运行

先用 `ax init` 建立空间，已有空间直接使用。将下列配置保存为 `sync.yaml`，修改为实际路径。相对路径以配置文件所在目录为准。不要把活动数据库、下载副本、密钥或 Astarex 本地存储池放进普通目录任务。

```yaml
jobs:
  - name: notes
    type: directory
    direction: push
    local: ./notes
    remote: ax://~/documents/notes
    interval: 10m
  - name: knowledge
    type: sqlite
    direction: push
    local: ./data/knowledge.db
    remote: ax://~/databases/knowledge
    interval: 2m
```

```sh
ax sync run --config sync.yaml --job knowledge
ax sync run --config sync.yaml
ax sync run --config sync.yaml --watch
```

第 1 行只执行指定任务。第 2 行并发执行全部任务一次，任一失败时返回非零退出码，适合外部计划任务。第 3 行前台常驻，启动即执行，各任务结束后独立等待各自的间隔再执行。同一任务不会重叠，失败写入标准错误并在下一轮重试。按 Ctrl+C 停止，修改配置后重启。间隔是完成后的等待时间，实际恢复点还受执行时间和失败影响。

常驻必须配置正间隔，如 `30s`、`10m`、`1h`。任务名唯一，同一配置中的本地路径及远端前缀各自不能重叠。检查基于规范路径，避免通过链接指向同一位置。只使用可信配置。无人值守时沿用受保护的 `ASTAREX_KEY_PASSWORD_FILE`，进程解锁一次。配置里不放存储凭据。

## 3. 读端与恢复

另一台设备须能打开同一空间。使用单独的读端配置，指定一个专用本地目录。

```yaml
jobs:
  - name: knowledge-reader
    type: sqlite
    direction: pull
    local: ./replicas/knowledge
    remote: ax://~/databases/knowledge
    interval: 5m
```

运行 `ax sync run --config reader.yaml --watch`。应用每次新建连接时读取目录内的 `CURRENT`，按其中的 64 位十六进制版本 ID 打开同目录的 `<ID>.db`，使用 SQLite 只读模式。不要修改这些文件。旧连接可以继续读旧版本。一个本地目录只允许一个更新进程。

```sh
ax ls ax://~/databases/knowledge/versions
ax sync restore ax://~/databases/knowledge ./recovered.db
ax sync restore --version <ID> ax://~/databases/knowledge ./historical.db
```

从任务输出读取 ID，或从清单文件名去掉 `.json` 得到 ID。恢复要求父目录存在，目标文件及对应 WAL、SHM、journal 均不存在。Windows 使用禁止覆盖的移动操作，其他平台要求文件系统支持硬链接。先验证恢复结果，再由应用停写并决定如何替换生产库。原有 `ax restore` 仅用于离线账户归档，`ax meta sync` 管理账户元数据。

## 4. 一致性和保护范围

1. 每个数据库使用独占的 `ax://~/` 子目录，只允许一个写端。使用 AXM1 及一致的 standard 或 vault 策略，禁止 public、临时或带 TTL 的数据库路径。所有块、清单、latest 均由 Fabric 加密提交。CLI 使用当前本地账户权限。同步没有新增 UCAN 授权流程，也不授予受限 Agent 直接访问密钥或存储池的权限。
2. SQLite 通过 [Online Backup API](https://sqlite.org/backup.html) 读取 main 库，包括已提交到 [WAL](https://sqlite.org/wal.html) 的内容。只处理单个数据库，不覆盖附加库、外部资源或扩展安装。每次需要本机完整快照空间和全量扫描。快照期间的读事务可能延迟检查点或写入。临时快照和下载文件是明文，请保护本机磁盘。
3. 版本由清单的 SHA-256 标识。清单记录父版本、时间、引擎、页大小、总长度和有序块摘要。每块 1 MiB，末块可较短。每次只上传该前缀下索引缺少的块，未变化时不提交。写端依据索引和长度判断复用，未逐次重读远端块。每次恢复校验清单、块摘要、长度和 SQLite `quick_check`。应定期演练恢复并另存独立备份。
4. Fabric 固定读取版本，在一次带前缀冲突检查的 CAS 提交中发布块、`versions/<ID>.json` 和 `latest`。冲突时本次发布失败，不合并数据库。常驻下一轮会重新读取基线，无法阻止多个写端轮流覆盖。vault 主提交成功后仍可能出现[恢复副本发布待完成](DEV_GUIDE_CN.md)，按报错中的提交 ID 执行 `ax resume-vault`。
5. 下载按相同偏移复用上一完整版本中校验通过的块。失败不切换到不完整副本。重试未缓存上次中断的临时块。清单上限 16 MiB，当前单库约 240 GiB 上限，实际容量还受索引和内存限制。没有自动清理、时间点日志恢复或多主合并。不要直接删除共享块。
6. 向量库可先用普通目录任务上传已完成且独占新目录的静态导出。原生 LanceDB 和 sqlite-vec 专项恢复验证见[路线图](SYNC_ROADMAP_CN.md)。禁止让 LanceDB 直连桶，也不使用 Litestream 自有后端。
