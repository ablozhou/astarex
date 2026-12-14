<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# 常见问题（FAQ）

[English](FAQ.md) · 简体中文

---

### 1. `ax init --user andy` 里的 `--user` 是系统用户名还是云账号名？

**都不是。** 它是 **Astarex 自己的逻辑用户名**（对应 `ax://andy@local/...`）。
- 你可以自由命名（例如 `--user abloz`），与 Windows/Linux/macOS 用户名或 Cloudflare R2 账号毫无关系。
- Astarex 会对其计算 `BLAKE3` 哈希（`user_hash`），用来在存储池内按 `index/<user_hash>/` 隔离各自的数据与索引根。换一台设备时，只要使用相同的逻辑用户名和密钥即可访问同一个空间。

---

### 2. 为什么初始化时没有要求设置密码？本地密钥安全吗？

在当前 Phase 1 版本中，`ax init` 会自动生成随机的 `master.key` 和 `domain.key`，以受限权限（`0600`）保存在本地 `$ASTAREX_HOME` 目录中，因此初始化时会提示你离线备份并保护好该目录。
- **为什么暂未强制交互输密码**：除了个人桌面交互使用外，Astarex 也需要支持后台守护进程、MCP Server（`ax mcp serve`）及无交互算力节点。
- **后续规划**：我们计划增加**主口令封装（Key Wrapping）**与操作系统钥匙串（Windows DPAPI / macOS Keychain / Linux Secret Service）集成，支持初次解锁时输入口令，后续操作无感缓存。

---

### 3. 为什么 `ASTAREX_HOME` 初始化前必须是空目录？能直接把文件放进去吗？

**不能直接放进去。** `ASTAREX_HOME`（默认 `~/.astarex`，或自定义为 `~/.axstore`）是 Astarex 存放内部配置、签名密钥、加密主密钥与本地块池的仓库目录，不是普通文件的工作区。
- 请把待上传的文件放在电脑其他普通目录，通过 `ax put <本地路径> ax:///...` 上传；
- 初始化前若手动在 `ASTAREX_HOME` 中建了目录，会导致 `init` 拒绝执行以防误覆盖已有数据。

---

### 4. 如何证明文件在 R2 / 云端真的是端到端加密存储的？

可通过三种方式直接验证：
1. **查看元数据**：运行 `ax stat ax://~/test/private.txt`，确认 `"Encrypted": true` 与 `"Encryption"`（`AES-256-GCM`）。
2. **在 R2 桶中直接检查**：在 Cloudflare R2 控制台下载 `chunks/` 下的原始对象，搜索文件明文内容，只能看到不可读的随机密文（新账号的索引元数据也默认加密）。
3. **密钥反证**：临时把 `$ASTAREX_HOME/master.key` 改名备份并换成假密钥（注意不要删除原文件），再执行 `ax get` 会立刻因认证/解密失败而报错；恢复原 `master.key` 后即可正常读取。

---

### 5. 为什么 R2 桶 `chunks/` 里有很多几十 B 到 1KB 多的文件？我传了 20KB 文件怎么也没看到大对象？

1. **那些极小对象是不可变元数据对象**：每次 `init`、`put`、`mkdir`、`rmdir`、`rollback` 都会产生一次提交，包含 `Commit`（~200B）、`TreeManifest`（~200B）和 `LeafPage` 索引页。当前测试文件很少，索引页本身只有几百 B ~ 1KB 多；如果一次 `PutBatch` 写入 10,000 个小文件，它们会共同聚合成几个 `256KB–1MB` 的大索引页。
2. **`< 16 KB` 文件直接内联在索引页中**，不会单独生成数据对象。
3. **为什么 20KB 测试文件也很小？** 如果测试内容是重复字符（例如 `"A" * 20480`），Zstd 会把 20KB 相同的 `'A'` 压缩成**几十字节**再写入 Pack！如果上传一张真实图片（`.jpg`/`.png`）或随机不可压缩文件，就能在 `chunks/` 里直接看到对应大小的 Pack 或分片对象。

---

### 6. 对象存储（S3 / R2）本身就有版本控制，为什么 Astarex 还要自己做版本管理？

主要有 4 个原因：
1. **跨后端一致**：本地磁盘、家用 NAS、WebDAV、消费级网盘等并不具备 S3 Versioning，R2 默认也不开启。
2. **文件 ≠ 对象**：`<16KB` 内联进索引页、`16KB–4MB` 打包进同一个 Pack，一个底层对象里装着许多逻辑文件，对象存储无法单独回滚其中某个文件。
3. **目录级原子提交与子树回滚**：对象存储只管单对象版本，无法把 `PutBatch` 做成目录级原子提交，也无法用一条 `snapshotID` 一键回滚 `/.agents/` 同时保留 `/docs/` 的最新修改。
4. **多端并发防静默覆盖**：多设备并发写入时依赖 `root.json` 的 `If-Match: ETag` 乐观锁与三路合并，杜绝静默覆盖。

---

### 7. 为什么 `ax mcp serve` 运行后卡住不返回？`ax token issue` 的令牌过期后会怎样？

- **`ax mcp serve` 卡住是正常的**：它默认作为常驻 stdio MCP 服务端等待 JSON-RPC 输入（按 `Ctrl+C` 退出）。在终端单次测试时，请通过管道输入 JSON-RPC 请求（见 [开发与测试指南](DEV_GUIDE_CN.md#42-测试-stdio-模式无需常驻挂起)），或改用 `--http 127.0.0.1:8090`。
- **令牌过期后**：超过 `--ttl` 后，服务端本地离线校验会立即拦截请求并返回 `unauthorized: auth: token expired`，无需联系中心服务器；MCP 进程本身不会崩溃退出，重新签发新令牌即可恢复访问。

---

### 8. Windows PowerShell 下怎么不用每次输 `.\ax.exe`？持久化环境变量为何新开标签页不生效？

- **全局直接运行 `ax`**：在仓库根目录执行 `go install ./cmd/ax`，并确保 `%USERPROFILE%\go\bin` 已加入系统 `PATH`，之后可在任意目录直接输入 `ax`。
- **持久化环境变量不生效**：使用 `[Environment]::SetEnvironmentVariable(..., "User")` 写入的是 Windows 注册表。如果你在 **IDE（如 VS Code / Antigravity）内置终端**里只重开标签页，新标签页仍会继承 IDE 主进程启动时的旧环境变量；需要**重启一次 IDE**（或从开始菜单打开新终端），或者在当前终端用 `[Environment]::GetEnvironmentVariable(..., "User")` 手动同步一次。
