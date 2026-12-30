# Mogu 配置说明

[首页](../README.md) · [使用指南](guide.zh-CN.md) · [Web 与手机](../web/README.md#简体中文) · [English](configuration.md)

[选后端](#选择后端) · [配对手机](#配对与远程访问) · [排障](#故障速查) · [命令行](#命令行与环境变量) · [后台常驻](#systemd) · [备份与升级](#停写备份与恢复)

## 改哪里，何时生效

默认目录 `~/.config/mogu/`。**`mogud.json` 在服务主机，`tui.json` 在终端所在机器，Web 偏好在浏览器。** 多机连接时，终端的共享设置和 `/reload` 作用于[当前对话主机](guide.zh-CN.md#启动与连接)，保存前核对主机名。

| 要改什么 | 在哪里改 | 生效范围与时机 |
| --- | --- | --- |
| 语言、主题 | `/setting appearance` 或 Web「设置 → 外观」 | 当前客户端，保存后 |
| 终端按键 | [`tui.json`](#tuijson) | 本机，重开 `mogu` |
| [后端](#选择后端)、[监听](#私网直连)、免配对、空闲回收、插件代理 | [`mogud.json`](#mogudjson) | 全部客户端，重启 `mogud` |
| [子会话](#子会话配置)、[后端工具](#后端工具) | 设置 → 子会话 / 后端工具 | 共享，下次启动会话进程时 |
| [额度](#套餐额度与账号)、[插件开关](plugins.zh-CN.md#安装并启用) | 设置 → 套餐额度 / 插件 | 共享，保存后 |
| [审批信任](#审批与信任) | `mogud.json` | 每次新审批重读 |
| [Telegram 通知](notifications.zh-CN.md#配置) | `plugins/config.json` | 启用插件并[重载](plugins.zh-CN.md#重载) |

下文命令在仓库根目录执行，已加入 `PATH` 时去掉 `bin/`。**JSON 只列相关字段，请合并，不要覆盖原文件。**

## 选择后端

用服务账号登录原生工具，确认能独立回复。只用 Codex 或 Antigravity CLI 时，显式选择即可，无需安装 Pi。

### mogud init

首次运行 `bin/mogud init` 交互选择，或直接指定：

| 工具 | 命令 | 默认原生目录 |
| --- | --- | --- |
| Codex | `bin/mogud init --backend codex` | `CODEX_HOME` 或 `~/.codex`，须已存在 |
| Pi | `bin/mogud init --backend pi` | `PI_CODING_AGENT_DIR` 或 `~/.pi/agent` |
| Antigravity CLI | `bin/mogud init --backend agy` | `~/.gemini/antigravity-cli`，不能用桌面版的 `~/.gemini/antigravity` |

`init` 只创建 `mogud.json`，不覆盖旧文件。已有配置可先预览，再把所需条目合入 `backends`：

```sh
bin/mogud init --backend codex,pi --dry-run
```

`--dry-run` 不写入，未指定工具时预览 Pi。自定义目录用 `init --state-dir DIR` 或 `doctor --state-dir DIR`。

- **列出 `backends`：** 只启用列表中 `enabled` 为 `true` 的实例。`[]` 全停，`doctor` 不通过。
- **省略 `backends`：** 默认启用 Pi，启动时还会发现程序和目录可用、归属检查通过的 Codex 和 Antigravity CLI。已认证客户端可浏览其历史。`--auto-backends=false` 关闭额外发现，保留 Pi。

### mogud doctor

1. 在服务主机运行 `bin/mogud doctor`，检查所需后端是否 `available`。它离线检查目录权限、监听格式、程序路径、存储及已启用插件的文件、配置和 Lua 语法，不读取运行参数或验证登录。`--json` 适合脚本，退出码 `0` 通过、`1` 有问题。
2. 启动或重启 `bin/mogud`，另开终端运行 `bin/mogu --check` 验证连接和协议。**发一条消息才能验证模型。**

## mogud.json

只启用 Codex，并要求本机 Web 也配对：

```json
{
  "backends": [{"id": "codex", "driver": "codex", "enabled": true}],
  "localWebAutoConnect": false
}
```

文件可选，最大 64 KiB，须归服务账号所有，不能是符号链接或允许组、其他用户写入，建议 `0600`。不允许注释、重复键和 `null`；未知键（含旧 `defaultBackend`）会被忽略。

服务运行中，在状态目录用 `flock mogud.json.lock vi mogud.json` 避免与界面同时写。改后运行 `mogud doctor`。启动参数优先。

**手改后**，`/reload` 或 `SIGHUP` 只应用 `plugins`、插件配置和源码、`planUsage`、`handoff.maxBytes`。单个插件失败可能保留旧版，见[重载结果](plugins.zh-CN.md#重载)。信任规则按审批重读。其他改动（含 `delegates`）请等任务结束再重启。

| 字段 | 默认值与限制 |
| --- | --- |
| `backends` | 每项用唯一 `id`、`driver`（`pi`、`codex`、`agy`）和 `enabled`。[省略时自动发现](#mogud-init) |
| `listen`、`localWebAutoConnect` | 仅回环，内嵌 Web 免配对（`true`）。见[访问范围](#配对与远程访问) |
| `idleTimeout` | 空闲 `"2h"` 释放进程，保留历史。`"0"` 关闭所有自动回收 |
| `maxIdleInstances`、`minIdleDuration` | 超过 `20` 个空闲进程时回收空闲至少 `"1h"` 的进程。数量 `0` 只取消数量限制，最短时长不延长超时 |
| `handoff.maxBytes` | [交接](guide.zh-CN.md#交接到其他后端)默认 32 KiB。例：`{"handoff":{"maxBytes":65536}}`，整数 `1`–`16777216`，仍受消息上限约束 |
| `delegates`、`planUsage` | 默认无[子会话配置](#子会话配置)，[额度跟踪](#套餐额度与账号)默认 `false` |
| `plugins` | 默认空，最多 16 个不同的 [Lua 插件](plugins.zh-CN.md) ID，区分大小写。通知用 `tgNotify`，不是 `notify` 字段 |
| `pluginHttpProxy` | 仅插件 HTTP，默认直连，忽略系统代理。须含主机和端口，不含凭据、路径或查询。[代理格式与限制](notifications.zh-CN.md#经代理访问-telegram) |
| `trustAll`、`trustedDirectories`、`backendTrust` | 默认不自动批准。见[信任范围](#审批与信任) |

<a id="多实例短标识与-svg-资源归属"></a>

### 同一个工具用两个账号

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

### 审批与信任

默认手动批准一次。选「信任此会话」且批准成功后，该会话待处理及后续受支持的请求对所有客户端自动通过，直到 `mogud` 重启，不写配置。

持久规则依次检查，**下层不能收回上层授权**：

1. `trustAll: true` 放行所有目录和客户端的 Codex、Antigravity CLI 请求。
2. `trustedDirectories` 精确匹配会话的规范绝对路径，不含子目录或符号链接别名。**只筛选会话，不限制命令能访问的文件。**
3. 全局未命中时，再查 `backendTrust.codex` 或 `backendTrust.agy` 下的同名规则，按工具类型而非实例 ID 区分。

不适用于 Pi、不明确的权限选择、Codex MCP `ask_question` 审批或[问卷答案](guide.zh-CN.md#问卷与对话框)。Mogu 只回传一次性批准。删除规则不会撤回已提交的批准或清除会话信任。

## tui.json

语言可直接用 `/setting appearance` 切换。要自定义按键，在终端所在机器编辑 `tui.json`，重开 `mogu` 后用 `/help` 核对。例：`F3` 聚焦侧栏，`F4` 分叉。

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
| `hiddenPluginSidebar` | 隐藏的卡片 ID，如 `["todo.tasks"]`，默认 `[]` |

连接、分组和选模偏好由客户端维护，凭据另存。改完打不开终端时，撤回最近编辑，检查 JSON、主题名和按键。

## 配对与远程访问

**只配对可信设备，它们能以服务账号的权限运行工具。** 不要分享邀请链接、二维码、PIN 或校验码。

| 设备 | 连接方式 |
| --- | --- |
| 本机终端 | 同账号、同状态目录的 `bin/mogu` 走私有 `daemon.sock`，不需配对 |
| 本机浏览器 | 打开服务打印的网址。默认回环免配对，其他本机用户和端口转发使用者也可能访问。共享主机设 `"localWebAutoConnect": false`，重启后从第 2 步配对 |
| 可信私网的手机或电脑 | [私网直连](#私网直连)。手机上的 `127.0.0.1` 不是电脑 |
| 不可信网络 | [SSH 隧道](#ssh-隧道)或可信 HTTPS/WSS 代理，不要暴露公网端口 |

### 私网直连

1. 将电脑实际的私网 IPv4 写入 `mogud.json`，检查配置后重启。例如：

   ```json
   {"listen": ["192.168.1.20:8765"]}
   ```

2. 在主机另开终端，运行 `bin/mogud --pair`。优先分享首个私网地址，否则用回环。
3. **内嵌 Web** 用手机相机扫码或打开链接。**纯 Go 版**的二维码是 WebSocket 地址，不是网页，用[独立 Web 或 Android](../web/README.md#配对浏览器)扫码、粘贴或手输地址和 PIN。**终端**须先连上本机或已授权服务，才能用「添加 daemon」；否则先用 Web 或 SSH 登录主机运行 `mogu`。
4. **两端 6 位校验码相同才在主机按 `y`。** 不符按 `n`，`Esc` 或 `Ctrl+C` 关闭配对窗口，过期重新打开。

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
- [Noise 加密](protocol.zh-CN.md#传输加密)不保护 HTTP 网页。`mogud` 不提供 TLS。终端仅对回环和私网 IPv4 允许 `ws://`，其他地址须用 `wss://`；HTTPS 网页连接非回环也须用 `wss://`。

</details>

<details>
<summary>PIN、代理和非交互配对</summary>

- PIN 为 43 个区分大小写的字符，有效 2 分钟，所有设备共用 5 次尝试，断线不退还。仅凭 PIN 不能连接，校验码也无法防范已知 PIN 的中间人。
- `bin/mogud --pair --url https://mogu.example.com/` 只改分享地址。HTTP(S) 根地址推导同源 `/ws`，WS(S) 保留路径。明文限回环和私网 IPv4。地址不能含凭据、查询或片段。[独立 Web](../web/README.md#开发与验证) 可用 `#daemon=…&pin=…`。
- 重定向时 `Link:` 为原生链接，`WebUI:` 为可选网页链接。批准须输入匹配的校验码并换行。私有连接支持 `mogud pair` 的 `open`、`status`、`approve CODE`、`cancel`、`list`、`revoke ID`。`--state-dir DIR` 放在子命令后、位置参数前。

</details>

### SSH 隧道

远端只监听回环。本机执行并保持隧道开启：

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

两端端口不同，内嵌 Web 不会自动连接。按需在**远端**生成邀请，核对并批准：

- 浏览器：`bin/mogud --pair --url http://127.0.0.1:18765/`，在本机打开链接。
- 已打开的本机终端客户端：`bin/mogud --pair --url ws://127.0.0.1:18765/ws`，用「添加 daemon」配对。本机用 `bin/mogu --url ws://127.0.0.1:18765/ws --check` 验证。

### 手机：EasyTier 无 TUN 模式

手机将 `127.0.0.1:8765` 的 TCP 流量转发到主机私网监听地址（如 `10.147.83.2:8765`）。主机用 `bin/mogud --pair --url http://127.0.0.1:8765/` 分享内嵌 Web 入口。

### 启动时关注

主机菜单 `⋯` 或 `→` 开启 `★`，只跟踪活跃和待答列表，不订阅正文。远端须有持久配对，终端与 Web 分别保存。删除最后一个终端书签会清除本机凭据、别名和关注，不撤销设备。

## 故障速查

| 现象 | 先查什么 |
| --- | --- |
| `init` 写入失败 | 是否已有文件、目录归属和 `0700` 权限、符号链接、硬链接支持 |
| `doctor` 报 `unavailable` | 服务账号的 `PATH`、原生目录和权限，特别是 systemd 环境 |
| `mogu --check` 失败或界面连错主机 | 服务是否启动、本机账号和状态目录、`--url` 和 `MOGU_URL`。未指定地址时，检查走本机，界面可能恢复上次主机 |
| 找不到模型 | 确认 `enabled` 和登录，重开 `/model`。Pi 启动前只预览本地配置；Antigravity CLI 需能运行 `agy models`（草稿超时 6 秒） |
| 没有网页或无法配对 | `go install` 不带网页。检查地址、端口、网页协议和 PIN 有效期 |
| 设置没生效 | 核对主机、参数覆盖和[生效时机](#改哪里何时生效)。[插件](plugins.zh-CN.md#排障) · [通知](notifications.zh-CN.md#排障) |
| 历史缺失 | 查 `/resume` 全部项目和已归档、主机、原生目录及实例 ID。不要删索引重扫 |
| 发送结果不明或禁止写入 | [查原回执](#故障恢复)，不要重发 |
| 索引报错 | 停写，保留原库和备份，按[恢复步骤](#停写备份与恢复)处理 |

### 故障恢复

**超时不等于未送达。** [查回执和历史](guide.zh-CN.md#发送消息)，自写客户端按原 `operationId` [查询](protocol.zh-CN.md#路由提交)，不要换 ID 重试。崩溃后确认原进程已退出，不能只看 PID。

会话空闲且原进程退出后，服务尝试核对原生记录。证据不足或后端不支持时可能仍报 `reconciliation_required`，不要手动清除。[投递账本](architecture.zh-CN.md#会话模型与投递账本)

Pi 列表可能跳过超过 64 MiB 的行。严格读取上限为单条 JSONL 256 MiB，恢复核验为文件 512 MiB。`invalid Pi stdout frame` 指输出异常（单行上限 272 MiB），未必是文件损坏。`get_entries` 过大可能中断全量刷新。不要截断或续写不完整历史，必要时另开会话带入摘要。

## 其他常用设置

### 子会话配置

`/setting delegates` →「添加配置」→ 填名称和用途、选实例和模型 → 保存。终端描述栏 `Enter` 换行，`Ctrl+S` 结束编辑，**仍需保存**。描述供父会话选择，不作为子会话提示词。

新开 Pi 或 Codex 会话[试用](guide.zh-CN.md#子会话)。删配置不删会话。手改文件后，重启前界面会拒绝覆盖改动。

```json
{
  "delegates": {
    "review": {"backend": "codex", "model": "gpt-5.4", "description": "Review changes for regressions"}
  }
}
```

`backend` 用已启用实例 ID，`model` 用唯一模型 ID 或 `provider/model`，`description` 必填，`thinking` 可选。名称限 1–128 个英文字母、数字和 `._-`，以字母或数字开头，不能仅用大小写区分。

### 后端工具

`/setting backend-tools` 按实例禁用工具。**过滤不等于权限隔离。**

- Pi：选建议项或输入完整名称，如 `mcp__mogu__ask_question`。区分大小写，不支持通配符。重新启用不覆盖原生参数。
- Codex：`web_search`、`update_plan`、`request_user_input`、`view_image`、`shell_tool`。最后一项控制 `exec_command` 和 `write_stdin`。

### Antigravity CLI 工具开关

1. 选建议项或输入 `PreToolUse` 收到的完整 `toolCall.name`，区分大小写，无通配符。开关只保存偏好。
2. 确认服务能从 `PATH` 找到可信 `python3`，审阅 [Hook 模板](../internal/daemon/backend/agy/hooks.json)，选择「安装 Hook」，核对主机和路径后确认。默认 `~/.gemini/config/hooks.json`，自定义 `root` 时用其父目录下的 `config/hooks.json`。同文件的实例共享 Hook。
3. 新进程通过 `MOGU_AGY_DISABLED_TOOLS` 接收禁用项，无需重启服务。卸载另行确认，只移除匹配模板的 `mogu-tools`，保留偏好。

替换前备份到 `hooks.json.mogu-*.bak`（`0600`），别同时编辑。拒绝同名冲突、不可信路径、符号链接、无效或重复键 JSON 及超过 1 MiB 的文件。**模型仍看得到工具，Hook 未运行、失败或超时可能放行。**

### 套餐额度与账号

`/setting quota` 或 Web「设置 → 套餐额度」按服务开启，默认关闭。仅打开设置不查询。开启后约每分钟查询一次，无客户端时也会查。关闭总开关不阻止订阅 `usage.plans`。**禁止所有额度查询用 `--no-plan-usage`**，此时设置只读，不读额度凭据或缓存。

- Pi 用已有 OAuth 直连 `chatgpt.com` 和 `api.anthropic.com`，不走代理、不刷新令牌。失败可用 24 小时缓存。
- Codex 用只读 App Server 的 `account/rateLimits/read`。Antigravity CLI 用 `agy usage --json`，需默认目录和已登录账号，不支持仅用 `GEMINI_API_KEY`。两者都不落盘缓存。
- `accounts.list` 独立于额度，仅订阅时读取 Pi `auth.json` 或 Codex `account/read`，Antigravity CLI 不提供。已认证客户端可能看到用户名和邮箱，不会收到密钥、令牌、账号 ID 或路径。

## 命令行与环境变量

完整参数见 `bin/mogud --help` 和 `bin/mogu --help`。两端用 `--version` 查版本。

### mogud 参数

- `--state-dir DIR` 选状态目录，`--cwd DIR` 选默认项目目录（默认启动目录）。`--listen` 完整覆盖监听列表，不补回环。
- `--backend-bin ID=VALUE`、`--backend-root ID=VALUE` 覆盖已启用实例的程序和绝对目录，可重复。`--backend-arg ID=VALUE` 每次追加一个参数或值。见 [Pi](../internal/daemon/backend/pi/args.go) 和 [Antigravity CLI](../internal/daemon/backend/agy/args.go) 允许列表。
- `--idle-timeout` 覆盖空闲超时。`--pair` 给运行中的服务配对，`--url` 只改邀请地址。

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

### mogu 参数

- `--url` 优先于 `MOGU_URL`。显式地址按 `--token`、`MOGU_TOKEN`、精确匹配地址的已存凭据依次取值，前两者不落盘。
- `--cwd DIR` 指服务主机目录。省略时本机用当前目录；远程先匹配包含客户端当前目录的项目，否则用服务默认目录。
- `--continue`（`-c`）按实际目录精确续接；`--session FILE` 按服务端文件路径打开 Pi 会话。两者互斥。自动恢复远端失败时通常提示并尝试本机，带任一参数则直接报错。
- `--check` 只查连接和协议，不恢复上次主机或启动关注连接。

### 环境变量

| 变量 | 作用 |
| --- | --- |
| `MOGU_STATE_DIR` | 两端各自的状态目录，服务端 `--state-dir` 优先 |
| `MOGU_TOKEN` | 服务端为本机私有凭据，终端为显式地址的配对凭据。**不能混用，也别把秘密写入命令行** |
| `PI_BIN`、`PI_CODING_AGENT_DIR`、`CODEX_HOME` | Pi 程序、Pi 和 Codex 原生目录。实例 `bin`、`root` 优先 |
| `GEMINI_API_KEY` | 仅在 Antigravity CLI 要求 `gemini-api-key` 时用于非交互认证 |
| `EDITOR`、`VISUAL` | 终端依次尝试的本机编辑器，最后用 `vi` |

## systemd

先停前台服务，用拥有原生数据的普通账号安装[用户服务](../examples/systemd/mogud.service)。以下命令**会覆盖同名文件**：

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogu bin/mogud "$HOME/.local/bin/"
install -m 0644 examples/systemd/mogud.service "$HOME/.config/systemd/user/"
```

示例在主目录运行，固定 `--listen 127.0.0.1:8765`。要用文件配置，先移除单元中的该参数和值。用户服务不读交互式 shell 设置，核对 `PATH` 和原生目录，别把凭据写入单元。

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
"$HOME/.local/bin/mogu" --check
```

随登录启动用 `systemctl --user enable mogud.service`，停止并取消用 `systemctl --user disable --now mogud.service`。用 `journalctl --user -u mogud.service` 查日志，分享前脱敏。

## 状态目录与安全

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

## 停写、备份与恢复

**只备份 Mogu 恢复不了对话。** 索引和回执在 Mogu，对话正文在原生工具。

1. **停写。** 另存草稿，等任务结束，记下未决操作 ID，停 `mogud`。确认后端进程退出、独立 CLI 停写。
2. **同时备份**整个状态目录和[原生目录](#mogud-init)（配置了 `root` 则以它为准）。保留权限及 SQLite 的 `-wal`、`-shm` 等配套文件。像保护凭据一样保管备份。
3. **离线检查副本。** 解包到独立目录（`0700`），保留原件。单独的升级前快照应还原为 `sessions/index.sqlite`（`0600`），不混用其他库的日志或临时 `.backup-v*`。启动服务会写索引。
4. **核对身份。** 使用匹配的程序、实例和原生目录。路径影响身份，Codex 还核对设备号与 inode。即使原地重建也未必能按旧 ID 续写，不要强行关联另一份历史。
5. **核查访问权限。** 旧备份可能恢复已撤销设备和旧[审批信任](#审批与信任)。检查监听和免配对，隔离网络后启动单个服务，用 `mogud pair list` 检查并[重新撤销](#私网直连)弃用设备。核对会话 ID、正文和回执后再开放访问、发送消息。

可读的 v1–v13 索引会先生成含已提交 WAL 的一致快照 `sessions/backup-v<ver>-*.sqlite`，再重建空的 schema 14 索引。重新发现历史**不恢复**旧逻辑 ID、别名、归档、偏好、父子关系或防重复投递账本。

备份失败、库损坏、格式未知、版本过新或缺库却残留备份和日志时拒绝启动。保留现场，不删库或日志，不原地降级。

## 升级、回退与卸载

- **升级：** 看[变更记录](../CHANGELOG.md)，保留旧版程序和网页，[停写备份](#停写备份与恢复)。同版替换 `mogud`、`mogu` 和 Web。运行 `mogud doctor`，启动单个服务后用 `mogu --check` 检查，另核对历史和未决操作。
- **回退：** 停新版服务，另存当前数据，还原匹配的旧程序、网页、状态和原生快照。快照不含之后的工作。
- **卸载：** 撤销弃用设备，停服务。禁用并移除 systemd 用户单元后运行 `systemctl --user daemon-reload`。移除程序和网页即可，不必删历史或索引。

## 兼容性

验证平台为 Linux 和 Chrome/Chromium。两端协议须一致（当前 `16`），用 `mogu --version` 核对。旧 7 位 PIN 不可用，已配对设备无需重配。

## 已知限制

离线检查不能验证真实账号或模型。Lua API 仍在试用，状态栏插件插槽尚未实现。Pi 额度接口可能变化。Noise 未经独立审计，跨不可信网络请用 SSH 或可信 HTTPS/WSS 代理。
