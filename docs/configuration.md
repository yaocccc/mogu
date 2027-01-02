# Mogu 配置说明 / Configuration

## 简体中文

[English](#english) · [首页](../README.md) · [使用指南](guide.md) · [Web 与手机](../web/README.md#简体中文)

[选后端](#选择后端) · [配对手机](#配对与远程访问) · [排障](#故障速查) · [命令行](#命令行与环境变量) · [后台常驻](#systemd-用户服务) · [备份与升级](#停写备份与恢复)

### 改哪里，何时生效

默认目录 `~/.config/mogu/`。服务主机用 `mogud.json`，终端本机用 `tui.json`，Web 偏好存在浏览器。**保存共享设置或 `/reload` 前核对[对话主机](guide.md#启动与连接)**，Web「连接」页显示的可能是另一台工作区主机。

| 要改什么 | 在哪里改 | 生效范围与时机 |
| --- | --- | --- |
| 语言、主题 | `/setting appearance` 或 Web「设置 → 外观」 | 当前客户端，保存后 |
| 终端按键 | [`tui.json`](#终端配置tuijson) | 本机，重开 `mogu` |
| [后端](#选择后端)、[监听](#私网直连)、免配对、空闲回收、插件代理 | [`mogud.json`](#服务端配置mogudjson) | 全部客户端，重启 `mogud` |
| [子会话](#子会话配置)、[后端工具](#后端工具) | 设置 → 子会话 / 后端工具 | 共享，下次启动会话进程时 |
| [额度](#套餐额度与账号)、[插件开关](plugins.md#安装并启用) | 设置 → 套餐额度 / 插件 | 共享，保存后 |
| [审批信任](#审批与信任) | `mogud.json` | 每次新审批重读 |
| [Telegram 通知](notifications.md#配置) | `plugins/config.json` | 启用插件并[重载](plugins.md#重载) |

在[下载目录](../README.md#安装与运行)执行命令；已加入 `PATH` 可省略 `bin/`。**JSON 示例只列相关字段，请合并，不要覆盖。**

### 选择后端

#### 初始化配置（mogud init）

用服务账号登录所选工具，确认能独立回复。首次运行 `bin/mogud init` 交互选择，或指定工具（不用 Pi 就不必安装）：

| 工具 | 命令 | 默认原生目录 |
| --- | --- | --- |
| Codex | `bin/mogud init --backend codex` | `CODEX_HOME` 或 `~/.codex`，须已存在 |
| Pi | `bin/mogud init --backend pi` | `PI_CODING_AGENT_DIR` 或 `~/.pi/agent` |
| Antigravity CLI | `bin/mogud init --backend agy` | `~/.gemini/antigravity-cli`，不能用桌面版的 `~/.gemini/antigravity` |

已有 `mogud.json` 不会被覆盖。用 `bin/mogud init --backend codex,pi --dry-run` 预览后合并 `backends`（不指定工具时预览 Pi）。自定义目录用 `init --state-dir DIR` 或 `doctor --state-dir DIR`。

- 列出 `backends` 时只启用 `enabled: true` 的实例。`[]` 全停，`doctor` 不通过。
- 省略时默认启用 Pi，另发现程序和目录可用、归属检查通过的 Codex 和 Antigravity CLI。**已认证客户端可浏览其历史。** `--auto-backends=false` 仅保留 Pi。

#### 离线检查（mogud doctor）

1. `bin/mogud doctor`：确认后端为 `available`。离线检查权限、监听、程序路径、存储及已启用插件的文件、配置和 Lua 语法，不读启动参数或验证登录。脚本用 `--json`；退出码 `0` 通过、`1` 异常。
2. 启动 `bin/mogud`，另开终端用 `bin/mogu --check` 验证连接和协议。模型需实际发送消息验证。

### 服务端配置（mogud.json）

只启用 Codex，并要求本机 Web 也配对：

```json
{
  "backends": [{"id": "codex", "driver": "codex", "enabled": true}],
  "localWebAutoConnect": false
}
```

- **格式：** 可选，≤64 KiB，归服务账号，建议 `0600`。禁止符号链接、组或其他用户可写、注释、重复键、`null`。未知键（含旧 `defaultBackend`）忽略。
- **编辑：** 运行中在状态目录用 `flock mogud.json.lock vi mogud.json` 防止界面并发写。改后跑 `mogud doctor`；启动参数优先。
- **手动改后：** `/reload` 或 `SIGHUP` 只应用 `plugins`、插件配置和源码、`planUsage`、`handoff.maxBytes`（[失败可能保留旧插件](plugins.md#重载)）。信任规则按审批重读。其他改动含 `delegates` 等任务结束后重启。

| 字段 | 默认值与限制 |
| --- | --- |
| `backends` | 每项用唯一 `id`、`driver`（`pi`、`codex`、`agy`）和 `enabled`。[省略时自动发现](#初始化配置mogud-init) |
| `listen`、`localWebAutoConnect` | 仅回环，内嵌 Web 免配对（`true`）。见[访问范围](#配对与远程访问) |
| `idleTimeout` | 空闲 `"2h"` 释放进程，保留历史。`"0"` 关闭所有自动回收 |
| `maxIdleInstances`、`minIdleDuration` | 超过 `20` 个空闲进程时回收空闲至少 `"1h"` 的进程。数量 `0` 只取消数量限制，最短时长不延长超时 |
| `handoff.maxBytes` | [交接](guide.md#交接到其他后端)默认 32 KiB。例：`{"handoff":{"maxBytes":65536}}`，整数 `1`–`16777216`，仍受消息上限约束 |
| `delegates`、`planUsage` | 默认无[子会话配置](#子会话配置)，[额度跟踪](#套餐额度与账号)默认 `false` |
| `plugins` | 默认空，最多 16 个不同的 [Lua 插件](plugins.md) ID，区分大小写。通知用 `tgNotify`，不是 `notify` 字段 |
| `pluginHttpProxy` | 仅插件 HTTP，默认直连，忽略系统代理。只填协议、主机和端口，不含凭据。[代理格式与限制](notifications.md#经代理访问-telegram) |
| `trustAll`、`trustedDirectories`、`backendTrust` | 默认不自动批准。见[信任范围](#审批与信任) |

<a id="多实例短标识与-svg-资源归属"></a>

#### 同一个工具用两个账号

先分别登录，给每个实例指定独立的绝对路径：

```json
{
  "backends": [
    {"id": "codex-work", "driver": "codex", "name": "Work", "short": "C1", "root": "/home/alice/.codex-work", "enabled": true},
    {"id": "codex-home", "driver": "codex", "name": "Home", "short": "C2", "root": "/home/alice/.codex-home", "enabled": true}
  ]
}
```

- **改名用 `name`，不要改 `id`。** 改 ID 不会迁移会话，历史可能只读。误改后恢复原 ID 和 `root` 再重启。[复制目录未必能恢复身份](#停写备份与恢复)。
- `root` 是原生目录；`bin` 用 `PATH` 中的命令名或可信绝对路径。不要让项目或网页指定它们，也不要写入登录凭据。
- `short` 只改终端会话和额度标识。限 1–3 列、16 字节，不含空白、控制或不可见格式字符。[Web 图标署名（Pi、Lobe Icons）](../web/public/THIRD_PARTY_NOTICES.txt)

#### 审批与信任

默认手动批准一次。选「信任此会话」且批准成功后，该会话待处理及后续受支持的请求对所有客户端自动通过，直到 `mogud` 重启，不写配置。

持久规则依次检查，**下层不能收回上层授权**：

1. `trustAll: true` 在所有目录、所有客户端放行受支持的 Codex 和 Antigravity CLI 审批请求。
2. `trustedDirectories` 精确匹配会话的规范绝对路径，不含子目录或符号链接别名。**只筛选会话，不限制命令能访问的文件。**
3. 全局未命中时，再查 `backendTrust.codex` 或 `backendTrust.agy` 下的同名规则，按工具类型而非实例 ID 区分。

自动批准不适用于 Pi、含糊的权限选项或 Codex MCP 工具审批（如 `ask_question`、`send_message`），也不会代答[问卷](guide.md#问卷与对话框)。Mogu 每次只回传一次性批准。删除规则不会撤回已提交的批准或清除会话信任。

### 终端配置（tui.json）

改键后重开 `mogu`，用 `/help` 核对。例：`F3` 聚焦侧栏，`F4` 分叉。

```json
{
  "language": "zh",
  "keybindings": {"mogu.sidebar.focus": "f3", "app.session.fork": "f4"}
}
```

| 字段 | 可用值 |
| --- | --- |
| `language` | `"zh"`、`"en"`；默认按 `LC_ALL`、`LC_MESSAGES`、`LANG` 首个非空值是否以 `zh` 开头选择 |
| `theme` | 默认 `"gradient-classic"`，`"random"` 每次启动随机选 |
| `messageStyle` | `"style1"` 边框、`"style2"` 底色（默认）、`"style3"` 左标记和气泡 |
| `linkClick` | `"open"` 本机打开（默认）或 `"copy"` 复制 |
| `keybindings` | [动作名](../internal/tui/config/defaults.json)对应按键、按键数组或 `[]`（解绑） |

连接、分组和选模偏好由客户端维护，凭据另存。改完打不开终端时，撤回最近编辑，检查 JSON、主题名和按键。

### 配对与远程访问

**只配对可信设备，它们能以服务账号的权限运行工具。** 不要分享邀请链接、二维码、PIN 或校验码。

| 设备 | 连接方式 |
| --- | --- |
| 本机终端 | 同账号、同状态目录的 `bin/mogu` 走私有 `daemon.sock`，不需配对 |
| 本机浏览器 | 打开服务打印的网址。默认回环免配对，其他本机用户和端口转发使用者也可能访问。共享主机设 `"localWebAutoConnect": false`，重启后从第 2 步配对 |
| 可信私网的手机或电脑 | [私网直连](#私网直连)。手机上的 `127.0.0.1` 不是电脑 |
| 不可信网络 | [SSH 隧道](#ssh-隧道)或可信 HTTPS/WSS 代理，不要暴露公网端口 |

#### 私网直连

1. 将电脑实际的私网 IPv4 写入 `mogud.json`，检查配置后重启。例如：

   ```json
   {"listen": ["192.168.1.20:8765"]}
   ```

2. 主机另开终端运行 `bin/mogud --pair`（优先分享首个私网地址，否则用回环）。
3. 在设备上打开邀请：
   - **内嵌 Web：** 手机相机扫码或打开链接。
   - **不含网页（`-tags noweb`）：** 二维码是 WebSocket 地址。用[独立 Web 或 Android](../web/README.md#配对浏览器)扫码、粘贴或手输地址和 PIN。
   - **终端：** 从已连接的本机或已授权服务选「添加 daemon」。尚未连接时先用 Web，或 SSH 到主机运行 `mogu`。
4. **两端 6 位校验码一致才在主机按 `y`。** 不符按 `n`，`Esc` 或 `Ctrl+C` 关闭窗口，过期重开。

**撤销要在主机操作，删除客户端记录不算撤销。** 先查设备 ID，再替换 `DEVICE_ID`：

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

<details>
<summary>监听地址与免配对范围</summary>

- `listen` 可用数组或逗号分隔。省略或只写私网时保留 `127.0.0.1:8765` 和可用的 `[::1]:8765`。显式写回环或用 `--listen` 时只监听所列地址。
- 最多 8 个显式地址，仅限回环、`localhost` 和私网 IPv4（`10/8`、`172.16/12`、`192.168/16`），不接受 `0.0.0.0`、`::`、公网或其他主机名。端口 `0` 随机。显式地址绑定失败会阻止启动。
- 私网前缀 `trust@` 允许**能访问该监听地址的任何人**用内嵌 Web 免配对，包括 TCP 转发者。看接收连接的监听器，不看来源 IP 或转发头。同址不能混用两种模式。免配对只用内存凭据，不登记设备，不影响独立 Web、终端或工具审批。
- [Noise 加密](protocol.md#传输加密)不保护 HTTP 网页。`mogud` 不提供 TLS。终端仅对回环和私网 IPv4 允许 `ws://`，其他地址须用 `wss://`；HTTPS 网页连接非回环也须用 `wss://`。

</details>

<details>
<summary>PIN、代理和非交互配对</summary>

- PIN 为 43 个区分大小写的字符，有效 2 分钟，所有设备共用 5 次尝试，断线不退还。仅凭 PIN 不能连接，校验码也无法防范已知 PIN 的中间人。
- `bin/mogud --pair --url https://mogu.example.com/` 只改分享地址。HTTP(S) 根地址推导同源 `/ws`，WS(S) 保留路径。明文限回环和私网 IPv4。地址不能含凭据、查询或片段。[独立 Web](../web/README.md#开发与验证) 可用 `#daemon=…&pin=…`。
- 重定向时 `Link:` 为原生链接，`WebUI:` 为可选网页链接。批准须输入匹配的校验码并换行。私有连接支持 `mogud pair` 的 `open`、`status`、`approve CODE`、`cancel`、`list`、`revoke ID`。`--state-dir DIR` 放在子命令后、位置参数前。

</details>

#### SSH 隧道

远端只监听回环。本机执行并保持隧道开启：

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

两端端口不同，内嵌 Web 不会自动连接。按需在**远端**生成邀请，核对并批准：

- 浏览器：`bin/mogud --pair --url http://127.0.0.1:18765/`，在本机打开链接。
- 已打开的本机终端客户端：`bin/mogud --pair --url ws://127.0.0.1:18765/ws`，用「添加 daemon」配对。本机用 `bin/mogu --url ws://127.0.0.1:18765/ws --check` 验证。

#### 手机：EasyTier 无 TUN 模式

手机将 `127.0.0.1:8765` 的 TCP 流量转发到主机私网监听地址（如 `10.147.83.2:8765`）。主机用 `bin/mogud --pair --url http://127.0.0.1:8765/` 分享内嵌 Web 入口。

#### 启动时关注

主机菜单 `⋯` 或 `→` 开启 `★`，只跟踪活跃和待答列表，不订阅正文。远端须有持久配对，终端与 Web 分别保存。删除最后一个终端书签会清除本机凭据、别名和关注，不撤销设备。

### 故障速查

| 现象 | 先查什么 |
| --- | --- |
| `init` 写入失败 | 是否已有文件、目录归属和 `0700` 权限、符号链接、硬链接支持 |
| `doctor` 报 `unavailable` | 服务账号的 `PATH`、原生目录和权限，特别是 systemd 环境 |
| `mogu --check` 失败或界面连错主机 | 服务是否启动、本机账号和状态目录、`--url` 和 `MOGU_URL`。未指定地址时，检查走本机，界面可能恢复上次主机 |
| 找不到模型 | 确认 `enabled` 和登录，重开 `/model`。Pi 启动前只预览本地配置；Antigravity CLI 需能运行 `agy models`（草稿超时 6 秒） |
| 没有网页或无法配对 | 确认 `mogud` 启动时打印了 Web 地址（`-tags noweb` 和 v0.5.0 及更早的 `go install` 不含网页）。检查地址、端口、网页协议和 PIN 有效期 |
| 设置没生效 | 核对主机、参数覆盖和[生效时机](#改哪里何时生效)。[插件](plugins.md#排障) · [通知](notifications.md#排障) |
| 历史缺失 | 查 `/resume` 全部项目和已归档、主机、原生目录及实例 ID。不要删索引重扫 |
| 发送结果不明或禁止写入 | [查原回执](#故障恢复)，不要重发 |
| 索引报错 | 停写，保留原库和备份，按[恢复步骤](#停写备份与恢复)处理 |

#### 旧版 Linux 压缩包

仅当[最新版](https://github.com/yaocccc/mogu/releases/latest)仍将两个程序打包为一个 `.tar.gz` 时使用。在空目录执行，再回到[启动服务](../README.md#安装与运行)：

```sh
releases=https://github.com/yaocccc/mogu/releases
latest=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$releases/latest") &&
tag=${latest##*/} &&
curl -fL "$releases/download/$tag/mogu-$tag-linux-amd64.tar.gz" -o mogu-linux-amd64.tar.gz &&
tar -xzf mogu-linux-amd64.tar.gz bin/mogud bin/mogu
```

#### 故障恢复

**超时不等于未送达。** [查回执和历史](guide.md#发送消息)，自写客户端按原 `operationId` [查询](protocol.md#路由提交)，不要换 ID 重试。崩溃后确认原进程已退出，不能只看 PID。

会话空闲且原进程退出后，服务尝试核对原生记录。证据不足或后端不支持时可能仍报 `reconciliation_required`，不要手动清除。[投递账本](architecture.md#会话模型与投递账本)

Pi 列表可能跳过超过 64 MiB 的行。严格读取上限为单条 JSONL 256 MiB，恢复核验为文件 512 MiB。`invalid Pi stdout frame` 指输出异常（单行上限 272 MiB），未必是文件损坏。`get_entries` 过大可能中断全量刷新。不要截断或续写不完整历史，必要时另开会话带入摘要。

### 其他常用设置

#### 子会话配置

`/setting delegates` →「添加配置」→ 填名称和用途、选实例和模型 → 保存。终端描述栏 `Enter` 换行，`Ctrl+S` 结束编辑，**仍需保存**。描述供父会话选择，不作为子会话提示词。

新开 Pi 或 Codex 会话[试用](guide.md#子会话)。删配置不删会话。手改文件后，重启前界面会拒绝覆盖改动。

```json
{
  "delegates": {
    "review": {"backend": "codex", "model": "gpt-5.4", "description": "Review changes for regressions"}
  }
}
```

`backend` 用已启用实例 ID，`model` 用唯一模型 ID 或 `provider/model`，`description` 必填，`thinking` 可选。名称限 1–128 个英文字母、数字和 `._-`，以字母或数字开头，不能仅用大小写区分。

#### 后端工具

`/setting backend-tools` 按实例禁用工具。**过滤不等于权限隔离。**

- Pi：选建议项或输入完整名称，如 `mcp__mogu__ask_question`。区分大小写，不支持通配符。重新启用不覆盖原生参数。
- Codex：`web_search`、`update_plan`、`request_user_input`、`view_image`、`shell_tool`。最后一项控制 `exec_command` 和 `write_stdin`。

#### Antigravity CLI 工具开关

1. 选建议项或输入 `PreToolUse` 收到的完整 `toolCall.name`，区分大小写，无通配符。开关只保存偏好。
2. 确认服务能从 `PATH` 找到可信 `python3`，审阅 [Hook 模板](../internal/daemon/backend/agy/hooks.json)，选择「安装 Hook」，核对主机和路径后确认。默认 `~/.gemini/config/hooks.json`，自定义 `root` 时用其父目录下的 `config/hooks.json`。同文件的实例共享 Hook。
3. 新进程通过 `MOGU_AGY_DISABLED_TOOLS` 接收禁用项，无需重启服务。卸载另行确认，只移除匹配模板的 `mogu-tools`，保留偏好。

替换前备份到 `hooks.json.mogu-*.bak`（`0600`），别同时编辑。拒绝同名冲突、不可信路径、符号链接、无效或重复键 JSON 及超过 1 MiB 的文件。**模型仍看得到工具，Hook 未运行、失败或超时可能放行。**

#### 套餐额度与账号

`/setting quota` 或 Web「设置 → 套餐额度」按服务开启，默认关闭。仅打开设置不查询。开启后约每分钟查询一次，无客户端时也会查。关闭总开关不阻止订阅 `usage.plans`。**禁止所有额度查询用 `--no-plan-usage`**，此时设置只读，不读额度凭据或缓存。

- Pi 用已有 OAuth 直连 `chatgpt.com` 和 `api.anthropic.com`，不走代理、不刷新令牌。失败可用 24 小时缓存。
- Codex 用只读 App Server 的 `account/rateLimits/read`。Antigravity CLI 用 `agy usage --json`，需默认目录和已登录账号，不支持仅用 `GEMINI_API_KEY`。两者都不落盘缓存。
- `accounts.list` 独立于额度，仅订阅时读取 Pi `auth.json` 或 Codex `account/read`，Antigravity CLI 不提供。已认证客户端可能看到用户名和邮箱，不会收到密钥、令牌、账号 ID 或路径。

### 命令行与环境变量

完整参数见 `bin/mogud --help` 和 `bin/mogu --help`。两端用 `--version` 查版本。

#### mogud 参数

- `--state-dir DIR` 选状态目录，`--cwd DIR` 选默认项目目录（默认启动目录）。`--listen` 完整覆盖监听列表，不补回环。
- `--backend-bin ID=VALUE`、`--backend-root ID=VALUE` 覆盖已启用实例的程序和绝对目录，可重复。`--backend-arg ID=VALUE` 每次追加一个参数或值。见 [Pi](../internal/daemon/backend/pi/args.go) 和 [Antigravity CLI](../internal/daemon/backend/agy/args.go) 允许列表。
- `--idle-timeout` 覆盖空闲超时。`--pair` 给运行中的服务配对，`--url` 只改邀请地址。

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

#### mogu 参数

- `--url` 优先于 `MOGU_URL`。显式地址按 `--token`、`MOGU_TOKEN`、精确匹配地址的已存凭据依次取值，前两者不落盘。
- `--cwd DIR` 指服务主机目录。省略时本机用当前目录；远程先匹配包含客户端当前目录的项目，否则用服务默认目录。
- `--continue`（`-c`）按实际目录精确续接；`--session FILE` 按服务端文件路径打开 Pi 会话。两者互斥。自动恢复远端失败时通常提示并尝试本机，带任一参数则直接报错。
- `--check` 只查连接和协议，不恢复上次主机或启动关注连接。

#### 环境变量

| 变量 | 作用 |
| --- | --- |
| `MOGU_STATE_DIR` | 两端各自的状态目录，服务端 `--state-dir` 优先 |
| `MOGU_TOKEN` | `mogud` 使用本机私有凭据（TCP 不接受），`mogu` 为显式地址使用已配对设备的凭据。`--token` 优先。**不能混用，也别把秘密写入命令行** |
| `PI_BIN`、`PI_CODING_AGENT_DIR`、`CODEX_HOME` | Pi 程序、Pi 和 Codex 原生目录。实例 `bin`、`root` 优先 |
| `GEMINI_API_KEY` | 仅在 Antigravity CLI 要求 `gemini-api-key` 时用于非交互认证 |
| `EDITOR`、`VISUAL` | 终端依次尝试的本机编辑器，最后用 `vi` |

### systemd 用户服务

先停前台服务。用拥有原生数据的普通账号将[用户服务文件](../examples/systemd/mogud.service)保存为当前目录的 `mogud.service`，检查内容后安装。**会覆盖同名文件**：

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogud "$HOME/.local/bin/"
install -m 0644 mogud.service "$HOME/.config/systemd/user/"
```

示例在主目录运行。用配置文件监听时移除单元中的 `--listen 127.0.0.1:8765`。用户服务不读交互式 shell 设置，请核对 `PATH` 和原生目录，别把凭据写进单元。

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
```

装了终端客户端可用 `bin/mogu --check` 验证。

随登录启动用 `systemctl --user enable mogud.service`，停止并取消用 `systemctl --user disable --now mogud.service`。用 `journalctl --user -u mogud.service` 查日志，分享前脱敏。

### 状态目录与安全

目录须归当前用户，权限 `0700`，不能是符号链接。**每个目录只运行一个服务。** 不要手改运行时文件或公开凭据、认证哈希、日志和项目数据。

| 文件 | 内容 |
| --- | --- |
| `daemon.json`、`daemon.sock`、`daemon.lock`、`token` | 本机发现、私有连接、实例锁与凭据。发现记录也含秘密 |
| `paired-devices.json`、客户端 `daemon-tokens.json` | 服务端设备和认证哈希、客户端凭据（`0600`） |
| `sessions/index.sqlite` 及同目录文件 | 会话身份、元数据、回执和备份，不含正文 |
| `projects.json`、`worktrees/` | 项目与工作树，可能含未提交代码 |
| `backend-tools.json`、`plugin-usage.json` | 禁用工具与额度来源偏好 |
| `plugins/`、`plugins/config.json`、`plugin-data/` | 代码、私有配置与状态 |
| `context-v1.json`、`cache/` | Codex 近期上下文用量和 Pi 额度缓存 |

[浏览器凭据](../web/README.md#配对浏览器)按网页来源保存。加密连接不能替代可信网页。

### 停写、备份与恢复

**只备份 Mogu 恢复不了对话。** 索引和回执在 Mogu，对话正文在原生工具。

1. **停写。** 另存草稿，等任务结束，记下未决操作 ID，停 `mogud`。确认后端进程退出、独立 CLI 停写。
2. **同时备份**整个状态目录和各实例实际使用的原生目录。按优先级核对 `--backend-root`、配置中的 `root`、环境变量和[默认目录](#初始化配置mogud-init)。保留权限及 SQLite 的 `-wal`、`-shm` 等配套文件。像保护凭据一样保管备份。
3. **离线检查副本。** 解包到独立目录（`0700`），保留原件。单独的升级前快照应还原为 `sessions/index.sqlite`（`0600`），不混用其他库的日志或临时 `.backup-v*`。启动服务会写索引。
4. **核对身份。** 使用匹配的程序、实例和原生目录。路径影响身份，Codex 还核对设备号与 inode。即使原地重建也未必能按旧 ID 续写，不要强行关联另一份历史。
5. **核查访问权限。** 旧备份可能恢复已撤销设备和旧[审批信任](#审批与信任)。检查监听和免配对，隔离网络后启动单个服务，用 `mogud pair list` 检查并[重新撤销](#私网直连)弃用设备。核对会话 ID、正文和回执后再开放访问、发送消息。

可读的 v1–v13 索引会先生成含已提交 WAL 的一致快照 `sessions/backup-v<ver>-*.sqlite`，再重建空的 schema 14 索引。重新发现历史**不恢复**旧逻辑 ID、别名、归档、偏好、父子关系或防重复投递账本。

备份失败、库损坏、格式未知、版本过新或缺库却残留备份和日志时拒绝启动。保留现场，不删库或日志，不原地降级。

### 升级、回退与卸载

- **升级：** 看[变更记录](../CHANGELOG.md)，保留旧版程序和网页，[停写备份](#停写备份与恢复)。同版替换 `mogud`、`mogu` 和 Web。运行 `mogud doctor`，启动单个服务后用 `mogu --check` 检查，另核对历史和未决操作。
- **回退：** 停新版服务，另存当前数据，还原匹配的旧程序、网页、状态和原生快照。快照不含之后的工作。
- **卸载：** 撤销弃用设备，停服务。禁用并移除 systemd 用户单元后运行 `systemctl --user daemon-reload`。移除程序和网页即可，不必删历史或索引。

### 兼容性

验证平台为 Linux 和 Chrome/Chromium。两端协议须一致（当前 `17`），用 `mogu --version` 核对。旧 7 位 PIN 不可用，已配对设备无需重配。

### 已知限制

离线检查不能验证真实账号或模型。Lua API 仍在试用，状态栏插件插槽尚未实现。Pi 额度接口可能变化。Noise 未经独立审计，跨不可信网络请用 SSH 或可信 HTTPS/WSS 代理。

## English

<a id="mogu-configuration"></a>
<a id="configuration-security-and-operations"></a>
[简体中文](#简体中文) · [Home](../README.en.md) · [User guide](guide.md#english) · [Web and mobile](../web/README.md#use)

[Backends](#choosing-backends) · [Pair a phone](#pairing-and-remote-access) · [Troubleshooting](#troubleshooting) · [CLI](#command-line-and-environment) · [Run at login](#systemd) · [Backup and upgrades](#backup-and-restore)

### Where and when settings apply

Default: `~/.config/mogu/`. Edit `mogud.json` on the service host and `tui.json` on the terminal machine. Web preferences stay in the browser. **Check the [chat host](guide.md#starting-and-connecting) before saving shared settings or running `/reload`.** Web's Connection page may show a different workspace host.

| Change | Where | Scope and timing |
| --- | --- | --- |
| Language, theme | `/setting appearance` or Web Settings → Appearance | This client, on save |
| Terminal keys | [`tui.json`](#tuijson) | Local, reopen `mogu` |
| [Backends](#choosing-backends), [listeners](#private-network), pairing exemptions, idle timeouts, plugin proxy | [`mogud.json`](#mogudjson) | All clients, restart `mogud` |
| [Subagents](#subagent-profiles), [backend tools](#backend-tools) | Settings → Subagents / Backend tools | Shared, next session process startup |
| [Quota](#plan-usage-and-accounts), [plugin switches](plugins.md#install-and-enable) | Settings → Plan quota / Plugins | Shared, on save |
| [Approval trust](#approvals-and-trust) | `mogud.json` | Reread for each new approval |
| [Telegram notifications](notifications.md#setup) | `plugins/config.json` | Enable the plugin, then [reload](plugins.md#reload) |

Run commands from the [download directory](../README.en.md#install-and-run). Omit `bin/` if on `PATH`. **Merge JSON examples into existing files; don't overwrite them.**

### Choosing backends

#### mogud init

Sign in as the service user and check each tool can reply independently. Run `bin/mogud init` to choose interactively or specify a tool. Pi is optional:

| Tool | Command | Default native directory |
| --- | --- | --- |
| Codex | `bin/mogud init --backend codex` | `CODEX_HOME` or `~/.codex`, must already exist |
| Pi | `bin/mogud init --backend pi` | `PI_CODING_AGENT_DIR` or `~/.pi/agent` |
| Antigravity CLI | `bin/mogud init --backend agy` | `~/.gemini/antigravity-cli`, not the desktop app's `~/.gemini/antigravity` |

`init` won't overwrite `mogud.json`. Preview with `bin/mogud init --backend codex,pi --dry-run` and merge `backends` (defaults to a Pi preview). For a custom directory use `init --state-dir DIR` or `doctor --state-dir DIR`.

- Explicit `backends`: only `enabled: true` instances run. `[]` disables all and fails `doctor`.
- Omitted: Pi plus any Codex and Antigravity CLI installations passing executable, directory, and ownership checks. **Authenticated clients can browse their history.** Use `--auto-backends=false` for Pi only.

#### mogud doctor

1. `bin/mogud doctor`: look for `available`. Checks permissions, listeners, executables, storage, and enabled plugin files, config, and Lua syntax offline. Doesn't read startup flags or verify sign-in. Scripts can use `--json`; exit `0` for success, `1` for problems.
2. Start `bin/mogud`. In another terminal, `bin/mogu --check` verifies connectivity and protocol. Send a message to test the model.

### mogud.json

Enable only Codex and require even local Web clients to pair:

```json
{
  "backends": [{"id": "codex", "driver": "codex", "enabled": true}],
  "localWebAutoConnect": false
}
```

- **Format:** Optional, ≤64 KiB, owned by the service user. Prefer `0600`. No symlinks, group/other write access, comments, duplicate keys, or `null`. Unknown keys (including old `defaultBackend`) are ignored.
- **Edit:** While running, use `flock mogud.json.lock vi mogud.json` in the state directory to avoid concurrent UI writes. Then run `mogud doctor`. Flags take precedence.
- **Apply manual edits:** `/reload` or `SIGHUP` applies only `plugins`, plugin config and code, `planUsage`, and `handoff.maxBytes`. [Failed plugins may keep old code](plugins.md#reload). Approvals reread trust rules. For anything else, including `delegates`, finish tasks and restart.

| Field | Defaults and limits |
| --- | --- |
| `backends` | Each entry uses a unique `id`, `driver` (`pi`, `codex`, `agy`), and `enabled`. [Automatic discovery if omitted](#mogud-init) |
| `listen`, `localWebAutoConnect` | Loopback only, embedded Web skips pairing (`true`). See [access scope](#pairing-and-remote-access) |
| `idleTimeout` | Release processes after `"2h"` idle, preserving history. `"0"` disables all automatic release |
| `maxIdleInstances`, `minIdleDuration` | Above `20` idle processes, release those idle for at least `"1h"`. A count of `0` disables only the count limit. The minimum doesn't extend the timeout |
| `handoff.maxBytes` | [Handoffs](guide.md#hand-off-to-another-backend) default to 32 KiB. Example: `{"handoff":{"maxBytes":65536}}`. Integer `1`–`16777216`, still subject to message limits |
| `delegates`, `planUsage` | No [subagent profiles](#subagent-profiles) by default. [Quota tracking](#plan-usage-and-accounts) defaults to `false` |
| `plugins` | Empty by default. Up to 16 distinct case-sensitive [Lua plugin](plugins.md#english) IDs. Use `tgNotify`, not a `notify` field |
| `pluginHttpProxy` | Plugin HTTP only. Direct by default, ignores system proxies. Specify only the scheme, host, and port, without credentials. [Proxy format and limits](notifications.md#proxy) |
| `trustAll`, `trustedDirectories`, `backendTrust` | No automatic approvals by default. See [trust scope](#approvals-and-trust) |

<a id="multi-instance-short-identifiers-and-svg-attribution"></a>

#### Two accounts for one tool

Sign in separately and give each instance its own absolute path:

```json
{
  "backends": [
    {"id": "codex-work", "driver": "codex", "name": "Work", "short": "C1", "root": "/home/alice/.codex-work", "enabled": true},
    {"id": "codex-home", "driver": "codex", "name": "Home", "short": "C2", "root": "/home/alice/.codex-home", "enabled": true}
  ]
}
```

- **Rename with `name`, not `id`.** Changing the ID doesn't move sessions and may leave history read-only. Restore the original ID and `root` after accidental edits, then restart. [Copying directories may not restore identity](#backup-and-restore).
- `root` is the native directory. Use a command on `PATH` or a trusted absolute path for `bin`. Don't let projects or pages supply either, or put credentials here.
- `short` changes only terminal session and quota labels. Use 1–3 columns, at most 16 bytes, without whitespace, control, or invisible formatting characters. [Web icon credits: Pi and Lobe Icons](../web/public/THIRD_PARTY_NOTICES.txt)

#### Approvals and trust

The default is one manual approval. After a successful approval with Trust this session, supported pending and future requests in that session are approved for all clients until `mogud` restarts. Nothing is written to configuration.

Persistent rules apply in order. **A later rule can't undo an earlier grant.**

1. `trustAll: true` covers eligible Codex and Antigravity CLI approvals in all directories for all clients.
2. `trustedDirectories` matches exact canonical absolute session paths, not subdirectories or symlink aliases. **It selects sessions, not the files a command can access.**
3. If neither matches, check the same rules under `backendTrust.codex` or `backendTrust.agy` by tool type, not instance ID.

Automatic approval excludes Pi, ambiguous permission choices, and Codex MCP tool requests such as `ask_question` and `send_message`. It never answers [questionnaires](guide.md#questionnaires-and-dialogs). Mogu sends only one-time approvals. Removing a rule doesn't revoke past approvals or clear session trust.

### tui.json

After editing keys, reopen `mogu` and check `/help`. Example: `F3` focuses the sidebar; `F4` forks.

```json
{
  "language": "zh",
  "keybindings": {"mogu.sidebar.focus": "f3", "app.session.fork": "f4"}
}
```

| Field | Values |
| --- | --- |
| `language` | `"zh"`, `"en"`. Defaults to Chinese if the first nonempty `LC_ALL`, `LC_MESSAGES`, or `LANG` starts with `zh` |
| `theme` | `"gradient-classic"` by default, `"random"` picks at startup |
| `messageStyle` | `"style1"` border, `"style2"` tint (default), `"style3"` left marker and bubbles |
| `linkClick` | `"open"` locally (default) or `"copy"` |
| `keybindings` | [Action name](../internal/tui/config/defaults.json) mapped to a key, array of keys, or `[]` to unbind |

The client manages connections, grouping, and model preferences. Credentials live separately. If startup fails after edits, revert them and check JSON, theme names, and key syntax.

### Pairing and remote access

**Pair only trusted devices. They can run tools with the service user's permissions.** Keep invitations, QR codes, PINs, and verification codes private.

| Device | Connection |
| --- | --- |
| Local terminal | Same user and state directory: `bin/mogu` uses private `daemon.sock`, no pairing |
| Local browser | Open the printed URL. Loopback skips pairing by default, so other local users or port-forwarding users may have access. On shared hosts, set `"localWebAutoConnect": false`, restart, and pair from step 2 |
| Phone or computer on a trusted LAN | [Private network](#private-network). The phone's `127.0.0.1` isn't your computer |
| Untrusted network | [SSH tunnel](#ssh-tunnel) or trusted HTTPS/WSS proxy. Don't expose the port publicly |

#### Private network

1. Put the computer's actual private IPv4 address in `mogud.json`, check configuration, and restart. Example:

   ```json
   {"listen": ["192.168.1.20:8765"]}
   ```

2. In another host terminal run `bin/mogud --pair` (shares the first private address, otherwise loopback).
3. Open the invitation on the device:
   - **Embedded Web:** Scan with the phone camera or open the link.
   - **No embedded page (`-tags noweb`):** The QR code is a WebSocket URL. Scan, paste, or enter the address and PIN in [standalone Web or Android](../web/README.md#pair-a-browser).
   - **Terminal:** Use Add daemon from an existing local or authorized connection. Otherwise use Web or SSH into the host and run `mogu`.
4. **Press `y` on the host only if both six-digit codes match.** Reject with `n`. Close with `Esc` or `Ctrl+C`. Reopen if expired.

**Revoke on the host. Removing a client entry doesn't revoke access.** Look up the device ID and substitute it for `DEVICE_ID`:

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

<details>
<summary>Listeners and pairing exemptions</summary>

- `listen` accepts an array or comma-separated string. Omitted or private-only lists retain `127.0.0.1:8765` and `[::1]:8765` when available. Specifying loopback or using `--listen` limits binding to listed addresses.
- Up to 8 explicit addresses: loopback, `localhost`, or private IPv4 (`10/8`, `172.16/12`, `192.168/16`). No `0.0.0.0`, `::`, public IPs, or other hostnames. Port `0` picks a random port. Any explicit bind failure prevents startup.
- Prefixing a private address with `trust@` lets **anyone reaching that listener** use embedded Web without pairing, including via TCP forwarding. The receiving listener matters, not source IP or forwarding headers. Don't mix modes on one address. Exemptions use memory-only credentials, register no device, and don't affect standalone Web, terminal, or tool approvals.
- [Noise encryption](protocol.md#transport-encryption) doesn't protect HTTP pages. `mogud` has no built-in TLS. The terminal allows `ws://` only on loopback or private IPv4. Other addresses and non-loopback connections from HTTPS pages require `wss://`.

</details>

<details>
<summary>PINs, proxies, and non-interactive pairing</summary>

- The 43-character case-sensitive PIN lasts 2 minutes. All devices share 5 attempts, not refunded on disconnect. The PIN alone doesn't grant access. Codes can't protect against an intermediary who knows the PIN.
- `bin/mogud --pair --url https://mogu.example.com/` changes only the invitation. An HTTP(S) root implies same-origin `/ws`. WS(S) preserves the path. Plaintext is limited to loopback and private IPv4. No credentials, queries, or fragments. [Standalone Web](../web/README.md#develop) accepts `#daemon=…&pin=…`.
- With redirected I/O, `Link:` is the native link and `WebUI:` the optional page. Approve with the matching code and a newline. Over a private connection, `mogud pair` supports `open`, `status`, `approve CODE`, `cancel`, `list`, and `revoke ID`. Place `--state-dir DIR` after the subcommand and before positional arguments.

</details>

#### SSH tunnel

Bind only to loopback remotely. Run this locally and keep it open:

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

The ports differ, so embedded Web won't auto-connect. Generate an invitation **on the remote host**, compare codes, and approve:

- Browser: `bin/mogud --pair --url http://127.0.0.1:18765/`. Open the link locally.
- Already connected local terminal client: `bin/mogud --pair --url ws://127.0.0.1:18765/ws`. Pair with Add daemon. Check locally with `bin/mogu --url ws://127.0.0.1:18765/ws --check`.

#### EasyTier TUN-less mobile

Forward TCP on the phone from `127.0.0.1:8765` to the host's private listener, e.g. `10.147.83.2:8765`. On the host, share embedded Web with `bin/mogud --pair --url http://127.0.0.1:8765/`.

#### Follow on startup

Enable `★` in the host menu with `⋯` or `→`. It tracks active and pending sessions, not transcripts. Remote hosts require persistent pairing. Terminal and Web save preferences separately. Removing the last terminal bookmark clears local credentials, aliases, and follow preferences without revoking the device.

### Troubleshooting

| Symptom | Check first |
| --- | --- |
| `init` can't write | Existing file, directory ownership and `0700` mode, symlinks, hard-link support |
| `doctor` says `unavailable` | Service user's `PATH`, native directories, and permissions, especially under systemd |
| `mogu --check` fails or UI connects to the wrong host | Service running, same local user and state directory, `--url` and `MOGU_URL`. Without an address, checks run locally but the UI may restore the last host |
| Missing model | Check `enabled` and sign-in. Reopen `/model`. Pi only previews local configuration before startup. Antigravity CLI needs `agy models` (6-second draft timeout) |
| Missing Web page or pairing failure | Check that `mogud` printed a Web URL at startup (`-tags noweb` and `go install` through v0.5.0 omit Web). Check address, port, page scheme, and PIN expiry |
| Edits have no effect | Check host, flag overrides, and [when settings apply](#where-and-when-settings-apply). [Plugins](plugins.md#troubleshooting) · [Notifications](notifications.md#troubleshooting) |
| Missing history | Check All projects and Archived in `/resume`, host, native directories, and instance ID. Don't delete the index to rescan |
| Unknown delivery or blocked writes | [Check the original receipt](#recovery). Don't resend |
| Index error | Stop writes, preserve the database and backups, and follow [recovery steps](#backup-and-restore) |

#### Older Linux archives

Use this only if the [latest release](https://github.com/yaocccc/mogu/releases/latest) still bundles both programs in one `.tar.gz`. Run in an empty directory, then [start the service](../README.en.md#install-and-run):

```sh
releases=https://github.com/yaocccc/mogu/releases
latest=$(curl -fsSL -o /dev/null -w '%{url_effective}' "$releases/latest") &&
tag=${latest##*/} &&
curl -fL "$releases/download/$tag/mogu-$tag-linux-amd64.tar.gz" -o mogu-linux-amd64.tar.gz &&
tar -xzf mogu-linux-amd64.tar.gz bin/mogud bin/mogu
```

#### Recovery

**Timeout doesn't mean non-delivery.** [Check receipts and history](guide.md#sending-messages). Custom clients should [query](protocol.md#routed-submissions) the original `operationId`. Don't retry with a different ID. After a crash, verify the old process exited. A PID alone isn't enough.

Once idle and the original process has exited, the service tries to reconcile native records. Insufficient evidence or unsupported backends may leave `reconciliation_required`. Don't clear it manually. [Delivery ledger](architecture.md#session-model-and-delivery-ledger)

Pi lists may skip lines over 64 MiB. Strict reads allow 256 MiB per JSONL record; recovery checks allow 512 MiB per file. `invalid Pi stdout frame` means invalid output (272 MiB per line), not necessarily a corrupt file. Oversized `get_entries` may interrupt full refreshes. Don't truncate or append to incomplete history. Start a new session with a summary if needed.

### More settings

#### Subagent profiles

In `/setting delegates`, add a profile, name it, describe its purpose, select an instance and model, and save. In the terminal description field, `Enter` inserts a newline and `Ctrl+S` finishes editing. **You still need to save.** The description guides the parent's choice, not the child's prompt.

[Try it](guide.md#subagents) in a new Pi or Codex session. Deleting a profile doesn't delete sessions. After manual edits, the UI refuses to overwrite changes until restart.

```json
{
  "delegates": {
    "review": {"backend": "codex", "model": "gpt-5.4", "description": "Review changes for regressions"}
  }
}
```

Use an enabled instance ID for `backend` and a unique model ID or `provider/model` for `model`. `description` is required, `thinking` optional. Names use 1–128 ASCII letters, digits, or `._-`, start with a letter or digit, and can't differ only by case.

#### Backend tools

Use `/setting backend-tools` to disable tools per instance. **Filtering isn't permission isolation.**

- Pi: Select a suggestion or enter an exact name such as `mcp__mogu__ask_question`. Case-sensitive, no wildcards. Re-enabling doesn't override native arguments.
- Codex: `web_search`, `update_plan`, `request_user_input`, `view_image`, `shell_tool`. The last controls `exec_command` and `write_stdin`.

#### Antigravity CLI tool switches

1. Select a suggestion or enter the exact `toolCall.name` received by `PreToolUse`. Case-sensitive, no wildcards. Switches only save preferences.
2. Verify the service can find a trusted `python3` on `PATH`. Review the [hook template](../internal/daemon/backend/agy/hooks.json), choose Install hook, and confirm the host and path. The default is `~/.gemini/config/hooks.json`, or `config/hooks.json` under the parent of a custom `root`. Instances using one file share the hook.
3. New processes receive `MOGU_AGY_DISABLED_TOOLS` without a service restart. Uninstall requires separate confirmation, removes only the matching `mogu-tools` entry, and retains preferences.

Replacement creates a `hooks.json.mogu-*.bak` backup (`0600`). Avoid concurrent edits. Name conflicts, untrusted paths, symlinks, invalid or duplicate-key JSON, and files over 1 MiB are rejected. **The model still sees tools. Missing, failed, or timed-out hooks may allow calls.**

#### Plan usage and accounts

Enable tracking per service in `/setting quota` or Web Settings → Plan quota. It's off by default. Opening settings doesn't query usage. Once enabled, polling runs about every minute even without clients. Switching off doesn't prevent `usage.plans` subscriptions. **Use `--no-plan-usage` to block all quota queries.** Settings become read-only and quota credentials and caches aren't read.

- Pi uses existing OAuth access directly at `chatgpt.com` and `api.anthropic.com` without proxies or token refresh. Failures may use a 24-hour cache.
- Codex uses read-only App Server `account/rateLimits/read`. Antigravity CLI uses `agy usage --json`, requiring the default directory and a signed-in account, not just `GEMINI_API_KEY`. Neither caches to disk in Mogu.
- `accounts.list` is independent of quota and reads Pi `auth.json` or Codex `account/read` only with subscribers. Antigravity CLI doesn't provide it. Authenticated clients may see names and emails, not keys, tokens, account IDs, or paths.

### Command line and environment

See `bin/mogud --help` and `bin/mogu --help` for all options. Both accept `--version`.

#### mogud options

- `--state-dir DIR` sets the state directory. `--cwd DIR` sets the default project directory (otherwise the launch directory). `--listen` replaces all listeners without adding loopback.
- Repeat `--backend-bin ID=VALUE` or `--backend-root ID=VALUE` to override an enabled instance's executable or absolute directory. Each `--backend-arg ID=VALUE` adds one argument or value. See allowed [Pi](../internal/daemon/backend/pi/args.go) and [Antigravity CLI](../internal/daemon/backend/agy/args.go) arguments.
- `--idle-timeout` overrides the idle limit. `--pair` pairs with a running service. `--url` changes only the invitation address.

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

#### mogu options

- `--url` overrides `MOGU_URL`. Explicit addresses use `--token`, then `MOGU_TOKEN`, then credentials saved for the exact address. The first two aren't persisted.
- `--cwd DIR` selects a directory on the host. The local default is the current directory. Remote connections try a project containing the client's current directory, then the service default.
- `--continue` (`-c`) requires an exact directory match. `--session FILE` opens a Pi session by host file path. They're mutually exclusive. Failed remote restoration normally warns and tries locally; either flag makes it fail instead.
- `--check` checks connectivity and protocol only, without restoring the last host or starting follow connections.

#### Environment variables

| Variable | Purpose |
| --- | --- |
| `MOGU_STATE_DIR` | Each side's state directory. Service `--state-dir` takes precedence |
| `MOGU_TOKEN` | Private local credential for `mogud` (never accepted over TCP), paired device credential for an explicit `mogu` address. `--token` takes precedence. **Don't interchange them or put secrets on the command line** |
| `PI_BIN`, `PI_CODING_AGENT_DIR`, `CODEX_HOME` | Pi executable, Pi and Codex native directories. Instance `bin` and `root` take precedence |
| `GEMINI_API_KEY` | Non-interactive authentication only when Antigravity CLI requires `gemini-api-key` |
| `EDITOR`, `VISUAL` | Local editors tried in order, then `vi` |

### systemd

Stop the foreground service. As the regular user who owns the native data, save the [user unit](../examples/systemd/mogud.service) as `mogud.service` in the current directory. Review it first. Installation **overwrites existing files**:

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogud "$HOME/.local/bin/"
install -m 0644 mogud.service "$HOME/.config/systemd/user/"
```

The unit runs in the home directory. Remove `--listen 127.0.0.1:8765` to use file settings. User services don't read interactive shell settings. Check `PATH` and native directories. Keep credentials out of the unit.

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
```

If installed, check the terminal client with `bin/mogu --check`.

Use `systemctl --user enable mogud.service` for startup at login, `systemctl --user disable --now mogud.service` to stop and disable, and `journalctl --user -u mogud.service` for logs. Redact before sharing.

### State directory and security

The current user must own this directory. Use `0700`, never a symlink. **Run one service per directory.** Don't edit runtime files or publish credentials, authentication hashes, logs, or project data.

| File | Contents |
| --- | --- |
| `daemon.json`, `daemon.sock`, `daemon.lock`, `token` | Local discovery, private connection, instance lock, and credentials. Discovery also contains secrets |
| `paired-devices.json`, client `daemon-tokens.json` | Paired devices and authentication hashes on the host, credentials on the client (`0600`) |
| `sessions/index.sqlite` and adjacent files | Session identity, metadata, receipts, and backups, not transcripts |
| `projects.json`, `worktrees/` | Projects and checkouts, possibly uncommitted code |
| `backend-tools.json`, `plugin-usage.json` | Disabled tools and quota source preferences |
| `plugins/`, `plugins/config.json`, `plugin-data/` | Code, private configuration, and state |
| `context-v1.json`, `cache/` | Recent Codex context usage and Pi quota cache |

[Browser credentials](../web/README.md#pair-a-browser) are stored by origin. An encrypted connection can't replace a trusted page.

### Backup and restore

**Backing up Mogu alone won't restore conversations.** Mogu owns the index and receipts. Native tools own transcripts.

1. **Stop writes.** Save drafts separately, let tasks finish, note pending operation IDs, and stop `mogud`. Verify backend processes exited and independent CLIs stopped writing.
2. **Back up the entire state directory and each instance's actual native directory together.** Check `--backend-root`, `root` in the configuration, environment variables, and [defaults](#mogud-init), in that order. Preserve permissions and SQLite `-wal`, `-shm`, and related files. Protect backups like credentials.
3. **Inspect a copy offline.** Extract into a separate directory (`0700`), keeping originals. Restore a standalone pre-upgrade snapshot as `sessions/index.sqlite` (`0600`), without unrelated logs or temporary `.backup-v*` files. Starting the service writes to the index.
4. **Check identity.** Match binaries, instances, and native directories. Paths affect identity. Codex also checks device number and inode. Recreating the same path may not allow writes under old IDs. Don't force an index onto different history.
5. **Review access.** Old backups may restore revoked devices and old [approval trust](#approvals-and-trust). Check listeners and pairing exemptions. Start one service under network isolation, check `mogud pair list`, and [revoke retired devices again](#private-network). Verify session IDs, transcripts, and receipts before reopening access or sending.

For readable v1–v13 indexes, Mogu saves a consistent snapshot including committed WAL data in `sessions/backup-v<ver>-*.sqlite`, then creates an empty schema 14 index. Rediscovery **doesn't restore** old logical IDs, aliases, archive status, preferences, parent links, or the deduplication ledger.

Startup stops if the backup fails, the index is damaged, unrecognized, or too new, or the database is missing but backups and logs remain. Preserve the files. Don't delete the database or logs or downgrade in place.

### Upgrade, rollback, and uninstall

- **Upgrade:** Read the [changelog](../CHANGELOG.md#english), retain old binaries and Web files, then [stop writes and back up](#backup-and-restore). Replace `mogud`, `mogu`, and Web together from one version. Run `mogud doctor`, start one service, run `mogu --check`, and verify history and pending operations separately.
- **Roll back:** Stop the new service, save current data separately, and restore matching old binaries, Web files, state, and native snapshots. Snapshots exclude later work.
- **Uninstall:** Revoke retired devices and stop the service. Disable and remove the systemd user unit, then run `systemctl --user daemon-reload`. Remove binaries and Web files, not history or indexes.

### Compatibility

Tested on Linux and Chrome/Chromium. Protocol versions must match (currently `17`). Check `mogu --version`. Old 7-digit PINs no longer work; paired devices don't need to pair again.

### Known limitations

Offline checks can't verify real accounts or models. The Lua API is experimental; status bar plugin slots aren't implemented. Pi quota endpoints may change. Noise hasn't been independently audited. Use SSH or trusted HTTPS/WSS on untrusted networks.
