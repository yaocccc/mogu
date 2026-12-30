# Mogu 配置说明

[首页](../README.md) · [使用指南](guide.zh-CN.md) · [Web 与手机](../web/README.md#简体中文) · [English](configuration.md)

**大多数设置不用改文件。** 换模型用 [`/model`](guide.zh-CN.md#模型面板)，改界面用 `/setting`。第一次安装只需按[快速开始](../README.md#构建与运行)选择后端。

[选后端](#选择后端) · [配对手机](#配对与远程访问) · [连不上或没生效](#故障速查) · [命令行参数](#命令行与环境变量) · [后台常驻](#systemd) · [备份和升级](#停写备份与恢复)

## 改哪里，何时生效

| 想改什么 | 在哪里改 | 影响谁、何时生效 |
| --- | --- | --- |
| 语言、主题 | 终端 `/setting appearance`；Web「设置 → 外观」 | 只影响当前客户端；保存即生效 |
| 终端快捷键 | 客户端的 [`tui.json`](#tuijson) | 只影响终端；重开 `mogu` |
| [后端](#选择后端)、[监听地址](#私网直连)、免配对、空闲回收、插件代理 | 服务主机的 [`mogud.json`](#mogudjson) | 所有客户端；重启 `mogud` |
| [子会话](#子会话配置)、[禁用工具](#后端工具) | 「设置 → 子会话 / 后端工具」 | 所有客户端；下次启动对应会话进程时生效，现有进程不变 |
| [套餐额度](#套餐额度与账号)、[插件开关](plugins.zh-CN.md#安装并启用) | 「设置 → 套餐额度 / 插件」 | 所有客户端；在界面保存后生效 |
| [审批信任](#审批与信任) | `mogud.json` | 每次新审批重新读取，不用重启 |
| [Telegram 通知](notifications.zh-CN.md#配置) | 服务主机的 `plugins/config.json` | 配好并启用插件后[重载](plugins.zh-CN.md#重载) |

默认目录是 `~/.config/mogu/`。**远程使用时有两台机器：** `mogud.json` 在跑任务的机器上，`tui.json` 在打开终端的机器上。Web 偏好存在浏览器里。`MOGU_STATE_DIR` 可分别改变各自的目录；服务端 `--state-dir` 优先级更高。

**连了多台主机？** 终端里的共享设置和 `/reload` 作用于[当前对话主机](guide.zh-CN.md#启动与连接)，不一定是左上角的工作区主机。保存前先核对设置面板里的主机名。

下文命令以源码构建后的仓库根目录为例。已安装到 `PATH` 时去掉 `bin/`。**JSON 示例只展示相关字段，已有文件请合并，不要整份覆盖。**

## 选择后端

先用将来运行 `mogud` 的账号登录要用的原生工具，确认它能独立回复。只用 Codex 或 Antigravity CLI 时，**不需要安装 Pi**，但要显式选择后端。

### mogud init

没有 `mogud.json` 时，在服务主机任选一条：

| 想用的工具 | 初始化命令 | 默认原生数据目录 |
| --- | --- | --- |
| Codex | `bin/mogud init --backend codex` | `CODEX_HOME`，否则 `~/.codex`，须已存在 |
| Pi | `bin/mogud init --backend pi` | `PI_CODING_AGENT_DIR`，否则 `~/.pi/agent` |
| Antigravity CLI | `bin/mogud init --backend agy` | `~/.gemini/antigravity-cli`，不能用桌面版的 `~/.gemini/antigravity` |
| 多个工具 | `bin/mogud init --backend codex,pi` | 每个实例使用独立目录 |

不带参数的 `bin/mogud init` 会让你选择并确认。它只创建配置，不安装工具、不登录、不启动服务，也不覆盖已有文件。

**已经有配置？** 例如只想加上 Pi，先预览，再把需要的条目合并进原文件的 `backends` 数组，保留其他实例和设置：

```sh
bin/mogud init --backend codex,pi --dry-run
```

`--dry-run` 不写文件、不提问；省略 `--backend` 时预览 Pi。需要自定义目录时，把 `--state-dir DIR` 放在 `init` 或 `doctor` 后。

**不写 `backends` 会怎样？** 默认启用 Pi，并在启动时查找 `codex` 和 `agy`。可执行文件和原生目录都可用且归属检查通过才会自动添加。启用后，已认证的客户端能浏览该实例的历史。`--auto-backends=false` 关闭额外发现，仍保留 Pi。显式写出 `backends` 后只按列表启用；`[]` 表示全部停用，此时 `doctor` 不会通过。

### mogud doctor

保存后先在**服务主机**检查配置，确认每个需要的后端都显示 `available`：

```sh
bin/mogud doctor
```

它按当前账号、环境和磁盘配置离线检查目录权限、监听地址格式、后端程序与存储路径，以及已启用插件的文件、配置和 Lua 语法。不启动后端、不连接运行中的服务、不读取其启动参数，不验证登录或模型权限。脚本可用 `bin/mogud doctor --json`，退出码 `0` 表示通过，`1` 表示发现问题。

通过后再启动或重启 `bin/mogud`。在**另一个终端**运行 `bin/mogu --check`，输出服务信息即表示能连接且协议匹配。最后发送一条简单消息，才能确认模型真的能回复。

## mogud.json

例如，下面只启用 Codex，并让**本机网页也必须配对**。本机终端仍走私有连接，无需配对。

```json
{
  "backends": [
    {"id": "codex", "driver": "codex", "enabled": true}
  ],
  "localWebAutoConnect": false
}
```

- 文件可选。必须归服务账号所有，不能是符号链接或允许组、其他用户写入。建议权限 `0600`，最大 64 KiB。不要写注释、重复键或 `null`。**未知键会被忽略**，例如旧版的 `defaultBackend` 不再选模型。
- 服务运行时，界面也可能保存配置。在状态目录执行 `flock mogud.json.lock vi mogud.json` 可避免同时写入。改完运行 [`mogud doctor`](#mogud-doctor)。启动参数优先于相应文件设置。
- **手改文件后**，`/reload` 或 `SIGHUP` 只应用 `plugins`、插件配置和源码、`planUsage`、`handoff.maxBytes`。单个插件加载失败时可能保留旧版本，其他改动仍能生效，请核对[重载结果](plugins.zh-CN.md#重载)。信任规则在新审批时读取。其他改动（包括手改 `delegates`）要重启服务，**重启前先等任务结束**。

| 字段 | 默认与用途 |
| --- | --- |
| `backends` | 省略时[自动发现](#选择后端)。每项要有唯一的 `id`、`driver`（`pi`、`codex`、`agy`）和 `"enabled": true`；缺少 `enabled` 即停用 |
| `listen`、`localWebAutoConnect` | 默认只监听回环，内嵌 Web 默认免配对（`true`）。见[访问范围](#配对与远程访问) |
| `idleTimeout` | `"2h"`。会话进程空闲多久后释放。`"0"` 关闭所有自动回收，不删除历史 |
| `maxIdleInstances`、`minIdleDuration` | 最多保留 `20` 个空闲进程；超过时优先回收已空闲至少 `"1h"` 的进程。数量设 `0` 只取消数量限制，最短时长不会延长超时 |
| `handoff.maxBytes` | [交接草稿](guide.zh-CN.md#交接到其他后端)默认上限 32 KiB。用嵌套对象，如 `{"handoff":{"maxBytes":65536}}`，整数范围 `1`–`16777216`，仍受消息大小限制 |
| `delegates` | 默认无[子会话配置](#子会话配置) |
| `planUsage` | 默认 `false`。开启[套餐额度](#套餐额度与账号)跟踪 |
| `plugins` | 默认不加载。最多 16 个不重复、区分大小写的 [Lua 插件](plugins.zh-CN.md) ID。通知使用 `tgNotify`，不是 `notify` 字段 |
| `pluginHttpProxy` | 默认直连，不读系统代理。仅影响插件 HTTP，支持 `http`、`https`、`socks5`、`socks5h`，需主机和端口，不含凭据、路径或查询。只用[可信代理](notifications.zh-CN.md#经代理访问-telegram) |
| `trustAll`、`trustedDirectories`、`backendTrust` | 默认不自动批准。请先了解[信任范围](#审批与信任) |

<a id="多实例短标识与-svg-资源归属"></a>

### 同一个工具用两个账号

同一个工具可配多个实例。例如区分工作和个人 Codex 账号，先分别准备好原生目录，再把示例路径换成自己的**绝对路径**：

```json
{
  "backends": [
    {"id": "codex-work", "driver": "codex", "name": "Work", "short": "C1", "root": "/home/alice/.codex-work", "enabled": true},
    {"id": "codex-home", "driver": "codex", "name": "Home", "short": "C2", "root": "/home/alice/.codex-home", "enabled": true}
  ]
}
```

- `id` 标识实例，`driver` 选择工具，`name` 是界面名称。**只想改显示名称就改 `name`，不要改 `id`。** 改 ID 不会转移旧会话，原历史可能只能读。误改配置后，先改回原 ID 和原存储目录，再重启。复制到新目录不等于[恢复会话身份](#停写备份与恢复)。
- `root` 覆盖原生数据目录。两个启用的实例不能共用同一目录。`bin` 可指定 `PATH` 中的命令名或可信绝对路径。不要让项目或网页决定这两项，也不要在文件中写登录凭据。
- `short` 改变终端会话和额度的标识，不改变 Web 图标、账号或路由。省略时使用默认标识；自定义值占 1–3 列、最多 16 字节，不能含空白、控制或不可见格式字符。Web 内置图标来自 Pi 和 Lobe Icons，见[第三方许可](../web/public/THIRD_PARTY_NOTICES.txt)。

### 审批与信任

**默认手动审批。** 只想允许一次，就在请求中批准一次。若选择「信任此会话」，当前批准成功后，同一会话的待处理和后续受支持请求也会自动通过，直到 `mogud` 重启。它不写配置，也不影响同目录的其他会话。

需要检查已有的持久规则时，按以下顺序查。**上层已经放行，下层不能撤销。**

1. `trustAll: true` 对所有目录、所有客户端的 Codex 和 Antigravity CLI 生效。
2. `trustedDirectories` 匹配会话的规范绝对路径，必须完全相同，不含子目录或符号链接别名。它**只筛选会话，不限制命令能操作哪些文件**。
3. 全局未命中时，再看 `backendTrust.codex` 或 `backendTrust.agy` 下的 `trustAll` 和 `trustedDirectories`。这里按**后端类型**而非实例 ID 区分。旧配置的顶层规则同时覆盖两种工具。

规则不适用于 Pi、含糊的权限选择、Codex 的 MCP `ask_question` 审批或问卷答案。Mogu 只回传一次性原生批准。撤销规则不会收回已提交的批准，也不会清除运行中的会话信任。[审批和答题的区别](guide.zh-CN.md#问卷与对话框)

## tui.json

想换中文界面？在终端用 `/setting appearance` 选择中文即可。要自定义按键，编辑**终端所在机器**的 `~/.config/mogu/tui.json`。例如把 `F3` 绑定到聚焦侧栏，`F4` 绑定到分叉：

```json
{
  "language": "zh",
  "keybindings": {
    "mogu.sidebar.focus": "f3",
    "app.session.fork": "f4"
  }
}
```

重开 `mogu`，用 `/help` 查看当前按键。**不必重启 `mogud`。** 如果终端打不开，先检查 JSON 格式、主题名和按键写法，撤回最近的编辑。

| 字段 | 怎么填 |
| --- | --- |
| `language` | `"zh"` 或 `"en"`。未设时依次看 `LC_ALL`、`LC_MESSAGES`、`LANG`，首个非空值以 `zh` 开头就是中文 |
| `theme` | 默认 `"gradient-classic"`，也可选 `"random"` 每次启动随机选一次 |
| `messageStyle` | `"style1"` 边框、`"style2"` 柔和底色（默认）、`"style3"` 左侧标记和气泡 |
| `linkClick` | `"open"`（默认）在客户端打开文件和链接，或 `"copy"` 只复制 |
| `keybindings` | [动作名](../internal/tui/config/defaults.json)对应单个按键、按键数组或 `[]`（解绑） |
| `hiddenPluginSidebar` | 隐藏的插件卡片完整 ID，如 `["todo.tasks"]`，默认 `[]` |

连接记录（`lastDaemon`、`daemonBookmarks`、`daemonAliases`、`daemonFollowAtStartup`）、侧栏分组（`sidebarByProject`、`expandedProjects`）和选模偏好（`lastRoute`、`routeThinking`、`routeSpeed`）由客户端维护。凭据另存，不要把凭据写入 `tui.json`。

## 配对与远程访问

**配对相当于允许设备以服务账号的权限运行工具。** 只配对可信设备，不要公开邀请链接、二维码、PIN 或校验码。Mogu 不是沙箱。

| 从哪里访问 | 推荐做法 |
| --- | --- |
| 本机终端 | 同一账号、同一状态目录，直接用 `bin/mogu`，走私有 `daemon.sock`，无需配对 |
| 本机浏览器 | 打开服务打印的 Web 地址。默认回环免配对，其他本机用户或端口转发使用者也可能访问。共享机器请设 `"localWebAutoConnect": false` 并重启，再从下方第 2 步开始配对 |
| 手机或同一可信局域网的电脑 | [私网直连](#私网直连)，默认需要配对。手机不能直接用电脑的 `127.0.0.1` |
| 不可信网络 | 用 [SSH 隧道](#ssh-隧道)或可信 HTTPS/WSS 反向代理。不要把端口直接暴露到公网 |

### 私网直连

1. 确认电脑的私网 IPv4，例如 `192.168.1.20`。将下面的地址换成**这台电脑的实际地址**，合并到 `mogud.json`，检查配置后重启服务：

   ```json
   {"listen": ["192.168.1.20:8765"]}
   ```

2. 确保设备能访问服务。在**服务主机的另一个终端**运行：

   ```sh
   bin/mogud --pair
   ```

3. 按构建方式打开邀请。`--pair` 优先分享首个私网地址，没有才用回环。
   - **内嵌 Web：** 用手机相机扫码或直接打开网页链接。
   - **纯 Go 构建：** 二维码是 WebSocket 链接，不是网页。在[独立网页或 Android 应用](../web/README.md#配对浏览器)中扫码、粘贴链接，或手动输入地址和一次性 PIN。
   - **终端：** 已进入 `mogu` 的用户可选「添加 daemon」导入邀请。终端启动时必须能连上本机或已获授权的服务。没有可用连接时，先用 Web，或通过 SSH 登录主机运行 `mogu`。
4. **核对两端的 6 位校验码。** 只有完全相同，才在主机按 `y`。不一致按 `n`，`Esc` 或 `Ctrl+C` 关闭配对窗口，不会停服务。过期就重新打开窗口。

丢了设备或不再信任它？先在主机查设备 ID，撤销后再删除客户端里保存的地址：

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

<details>
<summary>监听范围、免配对风险和网络限制</summary>

- `listen` 可以是数组或逗号分隔的字符串。省略或只写私网时保留 `127.0.0.1:8765` 和可用的 `[::1]:8765`；显式写任一回环地址，或使用 `--listen`，就只监听列出的地址。
- 最多显式指定 8 个不同的 `主机:端口`。主机只接受回环、`localhost` 和私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`）。不接受 `0.0.0.0`、`::`、公网 IP 或其他主机名。端口 `0` 为随机端口。任一显式地址无法绑定都会阻止启动。
- 私网地址前的 `trust@` 会让**任何能连接该监听地址的人**通过内嵌 Web 免配对操作，包括经 TCP 转发的人。授权看接收连接的监听地址，不看客户端 IP 或转发头。同一地址不能同时带和不带此前缀。免配对使用内存凭据，不登记设备，不影响独立 Web、终端认证或工具审批。
- TCP WebSocket 使用 [Noise 加密](protocol.zh-CN.md#传输加密)，但 `http://` 网页本身可能被篡改。终端仅允许回环或私网 IPv4 使用 `ws://`，其他地址须用 `wss://`。HTTPS 页面连接非回环地址也要用 `wss://`。`mogud` 不内置 TLS。

</details>

<details>
<summary>邀请链接、代理地址和非交互配对</summary>

- PIN 为 43 个区分大小写的字符，有效 2 分钟，所有设备共用 5 次尝试，断线不退还。PIN 本身不授予访问权限。校验码不能防御同样知道 PIN 的中间人。
- 已部署可信代理时，可用 `bin/mogud --pair --url https://mogu.example.com/`。`--url` 只改变这次分享的目标，不会改变监听。HTTP(S) 根地址推导同源 `/ws`；WS(S) 地址保留代理路径。HTTP/WS 仅限回环或私网 IPv4 字面地址。地址不能含凭据、查询或片段。独立 Web 可用 `#daemon=…&pin=…`。[Web 部署](../web/README.md#开发与验证)
- 重定向输入输出时，`Link:` 是原生链接，另有网页地址时见 `WebUI:`。批准须输入匹配的校验码并换行。也可经私有连接运行 `mogud pair` 的 `open`、`status`、`approve CODE`、`cancel`、`list`、`revoke ID`。`--state-dir DIR` 放在子命令后、位置参数前。

</details>

### SSH 隧道

让远端 `mogud` 仅监听回环。在本机打开隧道，保持此终端运行：

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

本例两端端口不同，内嵌 Web 不会自动连接。在**远端主机**运行 `bin/mogud --pair --url http://127.0.0.1:18765/`，在本机浏览器打开生成的链接，按上方步骤核对并批准。

若本机已经能打开终端界面，改为在远端运行 `bin/mogud --pair --url ws://127.0.0.1:18765/ws`。在本机的「添加 daemon」中配对后，保持隧道开启，用 `bin/mogu --url ws://127.0.0.1:18765/ws --check` 验证。

### 手机：EasyTier 无 TUN 模式

手机只需一条 TCP 转发：本地绑定 `127.0.0.1:8765`，转发到主机已监听的私网地址（如 `10.147.83.2:8765`）。使用内嵌 Web 时，在主机运行 `bin/mogud --pair --url http://127.0.0.1:8765/`，分享手机侧的入口。

### 启动时关注

在侧栏的主机菜单点 `⋯` 或按 `→`，开启「启动时关注」（`★`）。这只跟踪其他主机的活跃和待答会话列表，不订阅对话。终端与 Web 分别保存偏好，远端需要已保存的配对，临时凭据不够用。删除最后一个终端书签会清除该主机的本地凭据、别名和关注设置，**不等于在主机上撤销设备**。

## 故障速查

| 现象 | 先查什么 |
| --- | --- |
| `init` 拒绝写入 | 已有文件直接编辑。否则检查目录归属、`0700` 权限、符号链接和文件系统硬链接支持 |
| `doctor` 显示 `unavailable` | 用服务账号检查 `PATH`、原生数据目录和文件权限。服务环境与登录终端可能不同 |
| `mogu --check` 连不上 | 确认 `mogud` 正在运行，本机两端账号和状态目录相同；检查 `--url` 和 `MOGU_URL` |
| 检查通过，界面却连错主机 | 没指定地址时，`--check` 查本机；交互界面可能恢复上次的主机。点左上角切换 |
| 能连接，但找不到模型 | 核对实例是否 `enabled`、工具是否已登录。Pi 启动前只预览本地配置；Antigravity CLI 需能在服务环境下运行 `agy models`（草稿查询超时 6 秒）。重开 `/model` 刷新 |
| 浏览器没页面或配对失败 | `go install` 不带网页。核对[构建方式](../README.md#构建与运行)、监听地址、端口和网页协议。PIN 过期就重新配对 |
| 修改没生效 | 检查改的是哪台机器、启动参数是否覆盖配置，再看[生效方式](#改哪里何时生效)。[插件排障](plugins.zh-CN.md#排障) · [通知排障](notifications.zh-CN.md#排障) |
| 历史不见了 | 先看 `/resume` 的全部项目和已归档，再核对主机、原生目录和实例 ID。不要删索引重扫 |
| 发送结果未知、写入受阻 | [查原回执和历史](#故障恢复)，不要重发 |
| 索引报错、服务拒绝启动 | 停写，保留原库和所有备份，按[备份与恢复](#停写备份与恢复)处理 |

### 故障恢复

**超时不等于未送达，已接收也不等于已完成。** `Alt+R` 只查终端当前会话的未决回执。查无记录也不能证明未送达。按原会话 ID 重开，核对原生历史；自写客户端按原 `operationId` [查询结果](protocol.zh-CN.md#路由提交)。未查明前不要重发或换 ID 重试。崩溃后，先确认旧的后端进程已退出，不能只看 PID。

<details>
<summary>仍无法写入、Pi 历史不全或输出过长</summary>

会话空闲且原进程退出后，服务尝试核对原生记录。Pi 核对独立用户消息和活动分支末轮，Codex 核对轮次 ID 和两次一致的分页读取。后端不支持核对或证据不完整时，可能仍提示 `reconciliation_required`。不要手工清除记录。[投递账本](architecture.zh-CN.md#会话模型与投递账本)

Pi 的列表扫描可能跳过超过 64 MiB 的行，严格读取上限是**单条** JSONL 记录 256 MiB，恢复核验的文件上限为 512 MiB。`invalid Pi stdout frame` 表示运行时输出异常（单行上限 272 MiB），不一定是文件损坏。过大的 `get_entries` 可能导致当前进程不再全量刷新。保留原文件，不要截断或向不完整历史追加内容；必要时另开会话手动带入摘要。

</details>

## 其他常用设置

### 子会话配置

用 `/setting delegates` →「添加配置」。取名（如 `review`）、写明用途，选择可用的实例和模型，按需指定思考档位，保存。终端描述栏里 `Enter` 换行，`Ctrl+S` 只把文字写入编辑中的配置，**还要选择保存**。描述供主会话挑选，不会作为提示发给子会话。

配置由所有客户端共享。新开 Pi 或 Codex 会话[试用派发](guide.zh-CN.md#子会话)。删除配置不删除已有子会话。手改 `delegates` 后要重启服务，重启前设置页会拒绝覆盖这些改动。

<details>
<summary>手写 delegates 的格式</summary>

把 `backend` 换成已启用的实例 ID，`model` 换成该实例可用且唯一的模型 ID 或 `provider/model`。`description` 必填，`thinking` 可选。配置名为 1–128 个英文字母、数字和 `._-`，以字母或数字开头，不能仅用大小写区分。

```json
{
  "delegates": {
    "review": {"backend": "codex", "model": "gpt-5.4", "description": "Review changes for regressions"}
  }
}
```

</details>

### 后端工具

在 `/setting backend-tools` 中先选实例再禁用工具。禁用列表按实例保存，在**下次启动会话进程**时生效，不改变运行中的进程。工具过滤不能替代权限设置或沙箱。

- **Pi：** 可选建议项或输入区分大小写的完整名称，如 `mcp__mogu__ask_question`。不支持通配符，重新启用也不覆盖原生启动参数。
- **Codex：** `web_search`、`update_plan`、`request_user_input`、`view_image`、`shell_tool` 五个开关，最后一个同时控制 `exec_command` 和 `write_stdin`。
- **Antigravity CLI：** 看到「待生效」时，检查下面的原生 Hook。

### Antigravity CLI 工具开关

1. 选择建议项，或输入 `PreToolUse` 收到的完整 `toolCall.name`，区分大小写，不支持通配符。普通开关只保存偏好，不安装 Hook。
2. 若要应用过滤，先检查服务的 `PATH` 能找到可信的 `python3`，审阅 [Hook 模板](../internal/daemon/backend/agy/hooks.json)，再选「安装 Hook」。核对主机和完整路径后明确确认。默认路径为 `~/.gemini/config/hooks.json`；自定义 `root` 时在其父目录的 `config/hooks.json`。使用同一文件的实例共享 Hook。
3. 安装或卸载后界面立即刷新，无需重启 `mogud`。新启动的进程通过 `MOGU_AGY_DISABLED_TOOLS` 接收禁用项。卸载需单独确认，只移除匹配模板的 `mogu-tools` 条目，保留偏好。

替换前会在同目录备份为 `hooks.json.mogu-*.bak`（`0600`）。同名冲突、不可信路径、符号链接、无效或重复键 JSON、超过 1 MiB 的文件会被拒绝。不要同时编辑。**模型仍能看到工具**；Hook 未运行、失败或超时时可能放行。

### 套餐额度与账号

在终端 `/setting quota` 或 Web「设置 → 套餐额度」开启。总开关和来源选择对整台服务生效。默认关闭；只打开设置不会查询。

开启后，服务约每分钟查询一次，即使没有客户端连接。**关闭总开关不能阻止第三方客户端直接订阅 `usage.plans`。** 要禁止所有额度查询，启动时加 `--no-plan-usage`，额度设置将只读，不读取额度凭据或缓存。

<details>
<summary>数据来源、缓存及账号可见范围</summary>

- Pi 使用已有 OAuth 登录，直连 `chatgpt.com` 和 `api.anthropic.com`，不走代理、不刷新令牌。非公开接口可能失效，失败时可用 24 小时缓存。
- Codex 用短时只读 App Server 调用 `account/rateLimits/read`。Antigravity CLI 调用 `agy usage --json`，仅支持已有账号登录和默认存储目录，不支持只用 `GEMINI_API_KEY` 的账号。两者都不在 Mogu 落盘缓存。
- 账号信息 `accounts.list` 独立于额度开关，只在有订阅时读取。Pi 读取已有 `auth.json` 条目，Codex 调用 `account/read`，Antigravity CLI 不提供。已认证客户端可能看见用户名和邮箱，但不会收到密钥、令牌、账号 ID 或路径。

</details>

## 命令行与环境变量

### mogud 参数

| 参数 | 用途 |
| --- | --- |
| `--state-dir DIR`、`--cwd DIR` | 分别指定服务状态目录、默认项目目录。后者默认是启动目录 |
| `--listen` | 逗号分隔的地址，完整覆盖[监听列表](#私网直连)，不会补回环 |
| `--auto-backends=false` | 省略 `backends` 时不额外发现 Codex 和 Antigravity CLI |
| `--backend-bin ID=VALUE`、`--backend-root ID=VALUE` | 覆盖已启用实例的程序、绝对存储目录，可重复 |
| `--backend-arg ID=VALUE` | 每次追加一个允许的启动参数，参数值另传一次，见下例 |
| `--idle-timeout`、`--no-plan-usage` | 覆盖空闲超时；禁止全部额度查询 |
| `--pair`、`--url` | 给**已在运行**的服务[配对](#配对与远程访问)，后者只指定分享地址 |
| `--token` | 覆盖本机私有连接凭据。TCP 不接受本机凭据。避免把秘密写进命令行 |
| `--version` | 显示版本和可用的构建修订号 |

`--backend-*` 用实例 `id`，不会启用新实例。参阅 [Pi 允许的参数](../internal/daemon/backend/pi/args.go)和 [Antigravity CLI 允许的参数](../internal/daemon/backend/agy/args.go)（`--disable-telemetry`、`--sandbox`）。例如给 ID 为 `pi` 的实例追加两个选项：

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

### mogu 参数

| 参数 | 用途 |
| --- | --- |
| `--url` | 指定 WebSocket 地址，优先于 `MOGU_URL`。都未设时，交互界面尝试上次的主机，首次走本机发现 |
| `--token` | 显式地址使用的设备凭据，优先于 `MOGU_TOKEN`，再用精确匹配地址的已保存凭据。前两者只用一次、不落盘 |
| `--cwd DIR` | 选择服务主机上的启动目录。未指定时本机用当前目录；远程优先匹配包含客户端当前目录的已登记项目，否则用服务默认目录 |
| `--continue`、`-c` | 打开实际工作目录完全匹配的最近会话，不能与 `--session` 同用 |
| `--session FILE` | 按服务主机上的文件路径打开 Pi 会话；其他历史用 `/resume` |
| `--check` | 检查连接和协议后退出。不恢复上次的主机、不启动关注连接 |
| `--version` | 显示客户端和协议版本。界面中也可用 `/setting connection` 对照服务版本 |

自动恢复远端失败时会提示并尝试本机，不覆盖记住的目标。带 `--session` 或 `--continue` 时直接报错，避免打开另一台机器的会话。

### 环境变量

| 变量 | 作用 |
| --- | --- |
| `MOGU_STATE_DIR` | `mogud` 和 `mogu` 各自的状态目录，默认 `~/.config/mogu` |
| `MOGU_URL` | 终端连接的显式地址 |
| `MOGU_TOKEN` | 服务端是本机私有连接凭据，终端是显式地址的配对凭据。**两者不能混用** |
| `PI_BIN`、`PI_CODING_AGENT_DIR`、`CODEX_HOME` | Pi 程序名或可信绝对路径、Pi 和 Codex 的原生目录。实例 `bin`、`root` 优先 |
| `GEMINI_API_KEY` | 仅在 Antigravity CLI 要求 `gemini-api-key` 认证时用于非交互认证 |
| `EDITOR`、`VISUAL` | 终端在客户端本机使用的编辑器，最后回退 `vi` |

## systemd

想关闭登录终端后仍让服务运行？用拥有原生数据的普通账号安装[用户服务示例](../examples/systemd/mogud.service)。先停止前台服务。以下适合**全新安装**，会覆盖同名文件：

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogu bin/mogud "$HOME/.local/bin/"
install -m 0644 examples/systemd/mogud.service "$HOME/.config/systemd/user/"
```

示例以主目录为工作目录，固定 `--listen 127.0.0.1:8765`，会覆盖 `mogud.json` 的监听地址。要使用文件里的地址，先去掉单元中的 `--listen` 及其值。是否提供内嵌网页取决于安装的二进制。用户服务不读取交互式 shell 设置，请核对 `PATH` 和原生目录，或用绝对 `bin`、`root`。不要把凭据写入单元。

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
"$HOME/.local/bin/mogu" --check
```

`systemctl --user enable mogud.service` 设为随登录启动，`systemctl --user disable --now mogud.service` 停止并取消自启。用 `journalctl --user -u mogud.service` 在本机看日志，分享前先脱敏。

## 状态目录与安全

状态目录必须归当前用户所有，权限 `0700`，不能是符号链接。**同一目录只运行一个服务。** 不要手改运行时文件，不要公开凭据、配对哈希、原始日志或项目数据。

<details>
<summary>哪些文件需要保护、哪些由程序维护</summary>

| 文件 | 用途 |
| --- | --- |
| `mogud.json`、`mogud.json.lock` | 服务配置与写锁 |
| `daemon.json`、`daemon.sock`、`daemon.lock`、`token` | 本机发现、私有连接、单实例锁与本机凭据。发现记录也含秘密 |
| `paired-devices.json` | 配对设备和认证哈希，像私钥一样保护，不可公开 |
| `sessions/index.sqlite` 及同目录文件 | 会话身份、元数据、回执与备份，不存对话正文 |
| `projects.json`、`projects.json.lock`、`worktrees/` | 已保存项目、写锁和新建工作树。工作树里可能有未提交的代码 |
| `backend-tools.json`、`plugin-usage.json` | 按实例禁用的工具与额度来源偏好 |
| `plugins/`、`plugins/config.json`、`plugin-data/` | 插件代码、私有配置与插件状态 |
| `context-v1.json`、`cache/` | 正常停机保存的近期 Codex 上下文用量和 Pi 额度缓存 |
| 客户端的 `tui.json`、`tui.json.lock`、`daemon-tokens.json` | 终端偏好、写锁和按地址保存的设备凭据。凭据文件权限 `0600` |

浏览器凭据按网页来源保存在 `localStorage`；不可用时会提示并退回当前标签页的 `sessionStorage`。非可信网页可能窃取输入，不能用加密连接代替可信网页来源。

</details>

## 停写、备份与恢复

**只备份 Mogu 不能恢复对话。** 索引和回执属于 Mogu，对话正文由原生工具保存。两边要在同一时间点离线备份。

1. 另存未发送的草稿，等任务结束，记下未决操作 ID，停止 `mogud`。确认后端进程已退出，独立 CLI 也不再写入。
2. 保留权限备份整个状态目录和所有原生目录（见[默认路径](#mogud-init)，有 `root` 则按实际路径）。保留 SQLite 的 `-wal`、`-shm` 等同目录文件，不能只复制主文件。按凭据标准保管备份。
3. **先离线检查副本。** 解包到独立的私有目录（`0700`），保留原件。恢复单独的升级前快照时，用它作为 `sessions/index.sqlite`（`0600`），不要混入其他库的日志或临时 `.backup-v*` 文件。正常启动 `mogud` 会更新索引，并非只读检查。
4. **核对实例和原生存储。** 使用匹配的程序和数据版本。原生目录的路径会影响会话身份；Codex 还会检查设备号和 inode。即使在原路径重建目录，也不保证能按旧 ID 续写。不要强行把旧索引指向另一份历史。
5. **恢复访问前重新核对授权。** 旧备份可能恢复已撤销设备和旧的[信任规则](#审批与信任)。先检查监听和免配对设置，在网络隔离下启动单个服务，用 `mogud pair list` 核对设备，[再次撤销](#私网直连)弃用设备。核对会话 ID、正文与回执后，再开放访问和发送消息。

**旧版索引可能自动重建。** 可读的 v1–v13 索引会先生成含已提交 WAL 的一致快照 `sessions/backup-v<ver>-*.sqlite`，再重建空的 schema 14 索引。重新发现历史**不会恢复**旧逻辑 ID、别名、归档状态、偏好、父子关系或防重复投递的回执账本。备份失败会停止启动。

索引损坏、格式未知、版本过新，或缺库却残留备份和日志时会拒绝启动。保留现场，不要删库、删除日志或原地降级。只想停用后端时改 `"enabled": false` 并重启即可。

## 升级、回退与卸载

- **升级：** 先看[变更记录](../CHANGELOG.md)，记录当前版本，保留旧程序和 Web 构建产物，[停写并备份](#停写备份与恢复)。从相同版本构建并替换 `mogud`、`mogu` 和 Web。依次执行 `mogud doctor`、启动单个服务、`mogu --check`，另行核对历史和未决操作。
- **回退：** 停止新版服务，另存当前数据。按[恢复步骤](#停写备份与恢复)还原匹配的旧程序、Web、状态目录和原生快照。快照不含备份之后的工作。
- **卸载：** 先撤销弃用设备，停服务。使用 systemd 时禁用并移除用户单元，再执行 `systemctl --user daemon-reload`。移除安装的程序和网页即可，无需删除原生历史和索引。

## 兼容性

当前验证平台为 Linux，浏览器测试使用 Chrome/Chromium。客户端与服务须使用相同协议版本（当前 `16`），版本信息见 `mogu --version`。旧 7 位 PIN 不可用，已配对设备升级后无需重新配对。[构建要求](../README.md#构建与运行) · [测试范围](testing.zh-CN.md#pty-与多后端集成检查)

## 已知限制

模拟和离线检查不保证真实账号、模型或固定 CLI 版本可用。Lua 插件 API 仍在试用，状态栏插件插槽尚未实现。Pi 额度接口可能变化。Noise 传输加密未经独立审计；跨不可信网络请使用 SSH 或可信 HTTPS/WSS 代理。
