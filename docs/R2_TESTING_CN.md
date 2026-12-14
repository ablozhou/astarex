<p align="center">
  <img src="imgs/logo.png" alt="Astarex Logo" width="80" />
</p>

# astarex 测试就绪状态与 Cloudflare R2 实测指南

[English](R2_TESTING.md) · 简体中文

**2026 年 12 月 13 日 · 可使用测试数据进行实测。** 本地 CLI 与模拟 R2 测试均已通过，真实 R2 存储桶仍需完成以下验证步骤。请务必为重要文件保留独立备份。

## 1. 已验证范围

| 领域 | 结果 |
| --- | --- |
| 核心可靠性 | 全部 10 项 P0 修复已落地，涵盖初始化、配置校验、并发写入、冲突合并、完整性校验、快照回滚、Vault 恢复、Agent 鉴权与跨域隔离。 |
| 本地 CLI | 已验证重复初始化拦截、加密上传、空目录保留、递归删除与快照恢复。 |
| 本地备份 | 离线执行 `ax init --force` 会在重置前创建带时间戳和口令保护的归档并校验。[恢复说明](DEV_GUIDE_CN.md#21-离线重置与恢复) |
| R2 集成 | 模拟测试已覆盖条件写、Range 读取、凭据校验、已有账号保护、重新打开空间与回滚。真实权限、网络表现与计费仍需实测确认。 |
| 构建与测试 | Windows 下全部 11 个 Go 包测试通过；`go vet ./...` 与 `go mod verify` 通过；Linux 与 macOS 交叉编译通过。 |

## 2. 准备测试环境

在仓库根目录打开独立终端，使用项目源码编译出的二进制文件（避免与全局旧版 `ax` 混淆）。构建所需 Go 版本见 [go.mod](../go.mod)。

**Linux / macOS（bash / zsh）**

```sh
go build -o ./ax ./cmd/ax
./ax --help
```

**Windows（PowerShell 7.1+）**

```powershell
go build -o .\ax.exe ./cmd/ax
if ($LASTEXITCODE -ne 0) { throw "Build failed" }
.\ax.exe --help
```

确认帮助信息中包含 `r2 check` 与 `init --r2-bucket`。若仅做纯本地测试，运行下面命令后可直接跳到第 5 节；若测 R2，请跳过此段并继续第 3 节。

**Linux / macOS**

```sh
export ASTAREX_HOME="$(mktemp -d)"
./ax init --user andy
```

**Windows（PowerShell）**

```powershell
$env:ASTAREX_HOME = Join-Path ([IO.Path]::GetTempPath()) ("ax-test-" + [guid]::NewGuid())
.\ax.exe init --user andy
if ($LASTEXITCODE -ne 0) { throw "Local initialization failed" }
```

## 3. 检查私有 R2 存储桶

在 Cloudflare 控制台创建一个专用私有 **R2 Standard** 存储桶，参考 [Cloudflare R2 API Tokens 指南](https://developers.cloudflare.com/r2/api/tokens/) 仅授予该桶的 **Object Read & Write** 权限。准备好 Cloudflare Account ID、S3 Access Key ID 与 S3 Secret Access Key，并在本地交互式输入（切勿将凭据写入聊天记录、命令行参数、截图或版本库）。

### 3.1 临时环境变量（仅当前终端有效）

**Linux / macOS（bash / zsh）**

```sh
read -r -p "Cloudflare account ID: " ASTAREX_R2_ACCOUNT_ID
read -r -s -p "R2 Access Key ID: " ASTAREX_R2_ACCESS_KEY_ID; echo
read -r -s -p "R2 Secret Access Key: " ASTAREX_R2_SECRET_ACCESS_KEY; echo
read -r -p "Private R2 bucket name: " bucket
export ASTAREX_R2_ACCOUNT_ID ASTAREX_R2_ACCESS_KEY_ID ASTAREX_R2_SECRET_ACCESS_KEY
```

**Windows（PowerShell）**

```powershell
$env:ASTAREX_R2_ACCOUNT_ID = Read-Host "Cloudflare account ID"
$env:ASTAREX_R2_ACCESS_KEY_ID = Read-Host "R2 Access Key ID" -MaskInput
$env:ASTAREX_R2_SECRET_ACCESS_KEY = Read-Host "R2 Secret Access Key" -MaskInput
$bucket = Read-Host "Private R2 bucket name"
```

### 3.2 持久化环境变量（重启 / 新开终端依然有效）

**Linux / macOS**

将以下内容写入 `~/.zshrc`（macOS 默认）或 `~/.bashrc`（Linux），并执行 `source ~/.zshrc`（或 `source ~/.bashrc`）：

```sh
export ASTAREX_R2_ACCOUNT_ID="<你的32位AccountID>"
export ASTAREX_R2_ACCESS_KEY_ID="<Access Key ID>"
export ASTAREX_R2_SECRET_ACCESS_KEY="<Secret Access Key>"
export ASTAREX_HOME="$HOME/.axstore"
```

**Windows（PowerShell）**

```powershell
[Environment]::SetEnvironmentVariable("ASTAREX_R2_ACCOUNT_ID", "<你的32位AccountID>", "User")
[Environment]::SetEnvironmentVariable("ASTAREX_R2_ACCESS_KEY_ID", "<Access Key ID>", "User")
[Environment]::SetEnvironmentVariable("ASTAREX_R2_SECRET_ACCESS_KEY", "<Secret Access Key>", "User")
[Environment]::SetEnvironmentVariable("ASTAREX_HOME", (Join-Path $HOME ".axstore"), "User")
```

> 执行后请**重新打开终端**使其自动生效。测试结束后如需清理，将值设为空字符串（Windows）或从 `~/.zshrc` / `~/.bashrc` 删除对应行即可。

### 3.3 运行 R2 探针自检

若使用临时凭据，还需设置 `ASTAREX_R2_SESSION_TOKEN`。若桶位于欧洲区，检查时加 `--jurisdiction eu`，初始化时加 `--r2-jurisdiction eu`（FedRAMP 则替换为 `fedramp`）。

**Linux / macOS**

```sh
./ax r2 check --bucket "$bucket"
```

**Windows（PowerShell）**

```powershell
.\ax.exe r2 check --bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 check failed. Stop before initialization." }
```

**通过标准**：CLI 输出 `R2 check passed`。该探针会在 `astarex-probe/` 下创建随机对象，依次验证重复创建拦截、陈旧 ETag 拒绝、条件更新、Range 字节读取、前缀列举并清理探针。这些请求会计入桶用量，不会创建 astarex 账号。

## 4. 初始化新的 R2 空间

选择一个全新的持久化本地目录。该步骤会创建新空间，不会影响或迁移已有本地空间。

**Linux / macOS**

```sh
export ASTAREX_HOME="$HOME/.axstore"
./ax init --user andy --r2-bucket "$bucket"
```

**Windows（PowerShell）**

```powershell
$env:ASTAREX_HOME = Join-Path $HOME ".axstore"
if (Test-Path -LiteralPath $env:ASTAREX_HOME) { throw "Choose a new test home or reopen the existing one." }
.\ax.exe init --user andy --r2-bucket $bucket
if ($LASTEXITCODE -ne 0) { throw "R2 initialization failed" }
```

确认输出中包含 `home_pool=r2-primary`，完整预期输出示例如下：

```text
Index metadata is encrypted. File contents, including /.agents, are unencrypted by default. Use ax put --encrypt for private data.
Keep a protected offline copy of this home. R2 alone cannot restore your keys, account configuration or local vault backup.
Initialized Astarex at C:\Users\abloz\.axstore
Default account: ax://andy@local/ (user_hash=769d7462e32c, home_pool=r2-primary)
```

初始化会再次检查桶连通性，若同一用户名已存在远端根则会拒绝覆盖；云端主池不支持 `--force`。注意 `ASTAREX_HOME` 是 Astarex 内部配置与密钥目录，初始化前须保持为空，不要把待上传文件直接放进该目录。

> **关于 `--user` 参数**：这里的 `andy` **既不是 Windows/Linux/macOS 系统用户名，也不是 Cloudflare R2 账号名**，而是 **Astarex 自己的逻辑用户名**（对应 `ax://andy@local/...`）。可按需替换为任意名字，Astarex 会用它的 `BLAKE3` 哈希值 `user_hash` 在 R2 桶中隔离该用户的目录树根路径（`index/<user_hash>/root.json`）。

**备份本地目录**：R2 保存加密索引与默认单副本数据；本地目录保存账号记录、签名拓扑、密钥与 `vault` 备份。活跃密钥以明文十六进制保存在本地，请妥善保护并在独立介质留存加密副本，仅靠 R2 凭据无法恢复空间。

## 5. 验证文件落盘与加密

在新建的测试空间中执行以下验证（Linux/macOS 将 `.\ax.exe` 替换为 `./ax`）。示例使用 `ax://~/` 指向当前用户；新账号默认加密元数据，而文件内容（含 `/.agents` 下文件）默认不加密，除非显式指定 `--encrypt` 或配置[文件/目录策略](KEYS_CN.md#2-元数据边界)。

**Linux / macOS**

```sh
printf "hello astarex\n" | ./ax put - ax://~/test/hello.txt
./ax ls ax://~/test/
./ax stat ax://~/test/hello.txt
./ax locate ax://~/test/hello.txt
./ax get ax://~/test/hello.txt

printf "sample private text\n" | ./ax put --encrypt - ax://~/test/private.txt
./ax stat ax://~/test/private.txt
./ax get ax://~/test/private.txt

# 验证 >= 16 KB 文件以 Pack 对象形式写入 R2 chunks/
python3 -c 'print("A" * 20480, end="")' | ./ax put - ax://~/test/pack-test.txt
./ax stat ax://~/test/pack-test.txt
./ax locate ax://~/test/pack-test.txt
```

**Windows（PowerShell）**

```powershell
"hello astarex" | .\ax.exe put - ax://~/test/hello.txt
if ($LASTEXITCODE -ne 0) { throw "Plain upload failed" }
.\ax.exe ls ax://~/test/
.\ax.exe stat ax://~/test/hello.txt
.\ax.exe locate ax://~/test/hello.txt
.\ax.exe get ax://~/test/hello.txt

"sample private text" | .\ax.exe put --encrypt - ax://~/test/private.txt
if ($LASTEXITCODE -ne 0) { throw "Encrypted upload failed" }
.\ax.exe stat ax://~/test/private.txt
.\ax.exe get ax://~/test/private.txt

# 验证 >= 16 KB 文件以 Pack 对象形式写入 R2 chunks/
"A" * 20480 | .\ax.exe put - ax://~/test/pack-test.txt
if ($LASTEXITCODE -ne 0) { throw "Pack upload failed" }
.\ax.exe stat ax://~/test/pack-test.txt
.\ax.exe locate ax://~/test/pack-test.txt
```

预期：`hello.txt` 为明文（`Encrypted: false`）、`private.txt` 为 `AES-256-GCM` 加密（`Encrypted: true`）、`pack-test.txt` 为 `Layout: packed`；在 R2 模式下 `primary_provider` 均为 `cloudflare-r2`，且 R2 桶中可见 `index/<user_hash>/root.json` 与 `chunks/<cid>`。

## 6. 验证目录恢复

该测试创建唯一测试目录并仅删除该目录。请在同一个终端执行：第一次 `rmdir` 应提示 `directory is not empty`，第二次带 `-f` 删除并返回快照 ID。

**Linux / macOS**

```sh
dir="ax://~/rollback-$(date +%s)/"
./ax mkdir "${dir}empty/"
printf "restore me\n" | ./ax put --encrypt - "${dir}note.txt"
./ax rmdir "$dir" || true
id="$(./ax rmdir -f "$dir")"
./ax rollback "$dir" "$id"
./ax ls "$dir"
./ax get "${dir}note.txt"
```

**Windows（PowerShell）**

```powershell
$dir = "ax://~/rollback-$([guid]::NewGuid())/"
.\ax.exe mkdir "${dir}empty/"
if ($LASTEXITCODE -ne 0) { throw "Directory creation failed" }
"restore me" | .\ax.exe put --encrypt - "${dir}note.txt"
if ($LASTEXITCODE -ne 0) { throw "Upload failed" }
.\ax.exe rmdir $dir
if ($LASTEXITCODE -eq 0) { throw "Unexpected removal of a nonempty directory" }
$id = .\ax.exe rmdir -f $dir
if ($LASTEXITCODE -ne 0 -or !$id) { throw "Check the deletion result before continuing" }
.\ax.exe rollback $dir $id
if ($LASTEXITCODE -ne 0) { throw "Rollback failed" }
.\ax.exe ls $dir
.\ax.exe get "${dir}note.txt"
```

预期列表同时包含 `empty` 与 `note.txt`，且 `get` 输出 `restore me`。

## 7. 跨设备加载远端加密元数据

文件元数据（目录项、文件引用和版本）存放在加密的 AXM1 索引中，随文件写入提交到远端。`ax init` 还会将账户配置、签名拓扑、账户记录、签名密钥和策略作为账户元数据，用主密钥加密后发布到 `meta/<user_hash>.axm`；修改这些配置后执行 `ax meta sync`。这不是额外打包文件索引的恢复归档，新元数据对象也不包含用户主密钥。恢复仍兼容旧的 `bootstrap/<user_hash>.axb` 格式。

在新设备上提供 R2 配置与凭据、原用户名/域名和主密码即可恢复。新账户将密码加密的主密钥另存于 `vault/keys/<user_hash>.axk`，本地也只保存同一密文。旧账户先执行 `ax key protect`。所需索引和文件对象必须仍可访问，仅存在于丢失本地池的数据无法恢复。恢复会重建本地配置并读取实时远端索引，不会下载全部文件。

**Linux / macOS**

```sh
export ASTAREX_HOME="$HOME/.axstore-device2"
./ax recover --user andy --r2-bucket "$bucket"
./ax get ax://~/test/private.txt
```

**Windows（PowerShell）**

```powershell
$env:ASTAREX_HOME = Join-Path $HOME ".axstore-device2"
.\ax.exe recover --user andy --r2-bucket $bucket
.\ax.exe get ax://~/test/private.txt
```

> 默认交互输入主密码。自动化可使用 `--key-password-file` 或 `ASTAREX_KEY_PASSWORD_FILE`。未迁移的旧账户仍可显式通过 `--master-key-file` 或 `ASTAREX_MASTER_KEY` 恢复。

## 8. 重新打开空间与排障

关闭终端前记录 `ASTAREX_HOME` 路径。打开新终端回到仓库根目录，确认环境变量（`ASTAREX_HOME` 与第 3 节的 R2 变量，若已持久化会自动加载），**不要重新运行 `init`**，直接执行 `./ax get ax://~/test/private.txt`（Windows 为 `.\ax.exe get ax://~/test/private.txt`），确认输出 `sample private text`。

| 现象 | 排查项 |
| --- | --- |
| 未知命令或参数 | 在仓库根目录执行 `./ax --help`（Windows `.\ax.exe --help`）并按需重新 `go build`。 |
| R2 鉴权或访问失败（403） | 核对 Account ID、桶名、管辖区（`eu`/`fedramp`）、Access/Secret Key、桶权限（须为 **Object Read & Write**）、本机 UTC 系统时间及临时 Session Token。 |
| 账号根已存在 | 重新打开原有本地目录，或更换测试用户名/存储桶；查明原因前勿删除已有本地目录。 |
| 备份发布待重试 | 主写入已提交，按[Vault 恢复说明](DEV_GUIDE_CN.md#22-写入与恢复结果说明)处理后再重试。 |

## 8. 后续待办

1. 在真实 R2 上完成全流程实测，包括重开空间与核对实际请求计数。
2. 增加主口令保护与密钥轮换机制。
3. 在物理清理历史对象前明确快照保留策略与垃圾回收机制。
4. 通过有界缓存与增量索引更新减少重复读取，并补充用量与成本统计。
5. 结合实际需求推进企业身份映射、群组权限与属性策略。
