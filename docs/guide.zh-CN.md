# Mogu 使用与参考手册

[English](guide.md) · [返回 README](../README.zh-CN.md) · [协议](protocol.zh-CN.md) · [贡献指南](../CONTRIBUTING.zh-CN.md) · [路线图](../README.zh-CN.md#路线图) · [文档导航](README.zh-CN.md)

Mogu 是「daemon + 客户端」形态的编码 agent 界面，源码：<https://github.com/yaocccc/mogu>（Go 模块 `github.com/yaocccc/mogu`）。支持 [Pi](https://pi.dev/) 与原生 Codex App Server。

- **`mogud`**：常驻 daemon。管理运行中的后端会话（进程、会话投影、排队消息、扩展对话框），通过 WebSocket 提供统一协议。
- **`mogu`**：终端界面（Bubble Tea），**纯客户端**。不读会话文件、不启动 agent、不访问 daemon 主机的文件系统，所有数据与操作都走协议，因此可以和 daemon 不在同一台机器上。
- **[Mogu Web](../web/README.md#简体中文)** 使用同一协议。网页单独部署，浏览器即使在本机也要配对。

Mogu 从 Pi 原生 JSONL 和 Codex 线程读取历史。同一 daemon 内每个会话最多一个写者。Mogu 不加跨进程会话锁，既不检测也不阻止其他 daemon 或程序（例如手动启动的 `pi`）写入，不要让它们同时写 Mogu 正在打开的会话。项目列表是状态目录中的 `projects.json`。更多客户端、插件、后端与多机部署都在计划中，见[路线图](../README.zh-CN.md#路线图)。

- **安装配置** · [构建与启动](#构建与启动) · [选择后端](#选择后端) · [mogud.json](#mogudjson) · [配对](#配对) · [环境变量](#环境变量)
- **日常操作** · [会话模型](#会话模型) · [使用](#使用) · [快捷键](#快捷键) · [斜杠命令](#斜杠命令) · [客户端配置](#客户端配置-tuijson)
- **运维排查** · [状态目录与安全](#状态目录与安全) · [写入被阻止](#消息结束后仍提示写入被阻止怎么办) · [备份与恢复](#停写备份与恢复) · [通知](notifications.zh-CN.md)
- **参考** · [协议概览](#协议概览) · [开发与测试](#开发与测试) · [已知限制](#已知限制) · [许可与来源](#许可与来源)

## 构建与启动

在 Linux 上使用 Go 1.26+ 和 `make` 构建。在 daemon 主机上配置 `pi`、`codex` 或两者。启动前可通过[后端配置](#选择后端)指定要扫描哪些历史。

```sh
git clone https://github.com/yaocccc/mogu.git
cd mogu
make build   # 生成 bin/mogu 和 bin/mogud；不启动或重启服务

# 终端 1：手动启动 daemon（前台运行，Ctrl+C 结束）
bin/mogud

# 终端 2：进入同一仓库根目录
bin/mogu --check
bin/mogu
```

也可以用 `go install github.com/yaocccc/mogu/cmd/mogu@latest` 和 `go install github.com/yaocccc/mogu/cmd/mogud@latest` 把两个程序安装到 `$GOBIN`（默认 `$(go env GOPATH)/bin`），之后直接运行 `mogud`、`mogu`。

daemon 必须手动启动，`mogu` 不会自动拉起它。daemon 未运行时 `mogu` 输出 `mogu: daemon 未运行，请先在另一个终端启动 mogud` 并以 1 退出。`bin/mogu --check` 只检查连接：成功时打印 `daemon.info` 的 JSON 并以 0 退出。

## 选择后端

默认直接运行 `bin/mogud` 即可。未配置 `backends` 时，启动时保留默认 Pi，并在宿主机 `PATH` 中查找 `codex`。只有命令可用且已有的 `CODEX_HOME`（默认 `~/.codex`）通过目录身份检查时，才添加 Codex 并扫描其会话列表。已配对客户端也能浏览这些记录。自动发现不会写入配置或自动登录。可用 `--auto-backends=false` 关闭自动发现。

显式配置的 `backends` 列表始终优先，空数组会禁用全部后端。可参考[仅 Pi](../examples/backends/pi-only.json)、[仅 Codex](../examples/backends/codex-only.json) 或 [Pi 与 Codex](../examples/backends/pi-and-codex.json)。**先备份原来的 `<state-dir>/mogud.json`**，合并已有监听等配置。配置使用本用户的普通文件（0600），所在目录 0700。重启 daemon 后生效。

1. 在 daemon 宿主机上先配置好原生 CLI。Pi 使用其 agent 目录（`PI_CODING_AGENT_DIR`）；Codex 使用已存在的私有 `CODEX_HOME` 或 `~/.codex`。示例继承这些目录；也可为实例明确设置绝对目录 `root` 和命令名或可信绝对路径 `bin`。不同实例不要指向同一个原生库。不要把原生后端登录凭据写进 JSON，也不能让项目文件或网页决定这些路径。Mogu 不复制登录信息、不启动登录、不改变原生沙箱。
2. 在 TUI 或 Web 的模型菜单选择实例、模型和思考档位。选择暂存在当前标签，可反复更改。发送时，同实例继续原生会话，跨实例自动创建新会话并在原标签打开。Pi A → Codex B → Pi C 会留下三个独立的会话。打开 A 仍可继续之前的任务。新草稿也只在首次发送时创建，目标不可用时不会改投。
3. 跨实例发送会等待前序回复和原生队列结束。目标的首条普通用户消息包含**公开对话的 Markdown 节选和本次请求**，只触发一次推理。本次图片按目标能力发送。历史图片、推理过程、工具调用与结果不复制。历史大小受 [`handoff.maxBytes`](#mogudjson)、目标上下文和传输大小限制。优先保留原任务、用户要求和近期对话。再次切换会展开已有交接文本，无需访问之前的会话。公开文本可能包含代码或敏感数据，请先确认目标可以接收。
4. 重连按会话 ID 重开。删除源会话不会删除已复制到其他会话的文本，删除目标也不影响源会话。**永久删除会清除原生历史**。对 Codex 或旧版混合会话，确认一次就会删除该会话的所有原生成员，包括 Codex 派生的所有子线程，无法撤销。旧版 Codex 不支持删除，或仍有分支或附属线程引用此历史时，可另行确认隐藏。隐藏保留原生历史，可在 `/resume` 的「已隐藏」中恢复。在浏览器中，隐藏会关闭标签，但按会话 ID 保留未发送的草稿；恢复并重开会话后可继续编辑。永久删除成功后会清除草稿及其内存中的附件，即使列表不显示文件名。浏览器只在按文件删除时提供**强制删除**。按 `logicalId` 删除遇到忙碌只提示失败，不能强停运行或绕过未决操作。

### Codex 上下文占用

输入框下方显示 Codex 最近一次报告的上下文用量。窗口大小已知时显示百分比和已用量，未知时只显示已用 token 数。首次打开没有用量记录的旧会话，需要等 Codex 下一次上报。

daemon 正常退出时会把最近 512 个线程的用量缓存到 `<state-dir>/context-v1.json`。文件只包含身份和历史指纹的摘要以及用量数字。重新打开时，只有原生线程和历史版本都匹配才会恢复显示。

## 启动选项与连接

### mogud 参数

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--listen` | `mogud.json` 的 `listen`，否则 `127.0.0.1:8765` | 一个或多个 TCP 监听地址，逗号分隔（最多 8 个，自动去重），例如 `127.0.0.1:8765,192.168.31.141:8765`。主机必须是回环地址（`127.0.0.1`、`::1`、`localhost`）或私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`）；通配地址（`0.0.0.0`、`::`）、公网地址和主机名都会被拒绝；任一地址绑定失败时 daemon 不会启动。端口 `0` 表示随机端口。私网地址上的监听使用明文 `ws://`，见[私网直连](#私网直连明文-ws) |
| `--token` | 空 | 本机客户端在私有 socket 上使用的私有 token，TCP 上不接受。同时设置时 `--token` 优先于 `MOGU_TOKEN`；推荐用环境变量，避免 token 出现在进程列表。都没有时读取或生成状态目录下的 `token` |
| `--pi` | `$PI_BIN`，否则 `PATH` 中的 `pi` | Pi 可执行文件 |
| `--auto-backends` | `true` | 省略 `backends` 时，启动时在默认 Pi 之外自动发现本机 Codex 并扫描历史 |
| `--agent-dir` | `$PI_CODING_AGENT_DIR`，否则 Pi 默认目录 | Pi agent 目录（会话、设置、模型目录） |
| `--cwd` | daemon 启动时的当前目录 | 默认项目目录（`daemon.info` 的 `defaultCwd`） |
| `--idle-timeout` | `10m` | 无订阅者的会话持续空闲达到此时长后，释放后端写者。`0` 关闭超时回收 |
| `--no-plan-usage` | `false` | 禁用套餐额度：不读取额度凭据或缓存，也不请求额度接口 |
| `--state-dir` | `$MOGU_STATE_DIR`，否则 `~/.config/mogu` | 私有状态目录 |
| `--version` | | 打印版本 |
| `--pair` | | 为**正在运行**的 daemon 配对设备并等待（见[配对](#配对)）；可配合 `--public-url`、`--web-url` |

主机端也可用 `mogud pair` 加 `open`、`status`、`approve CODE`、`cancel`、`list` 或 `revoke ID` 分步操作。指定状态目录时将 `--state-dir DIR` 放在子命令后、位置参数前，例如 `mogud pair revoke --state-dir DIR ID`。这些命令和 `--pair` 都只通过私有 socket 通信。

daemon 只提供 WebSocket 接口（`/ws`、`/pair`）和 `/healthz`，不提供 WebUI 网页。WebUI 的静态文件（`web/dist`）请用任意 Web 服务器在**另一个端口**提供（见 [web/README.md](../web/README.md)）。

#### mogud.json

daemon 启动时读取可选的 `<state-dir>/mogud.json`，命令行参数优先。使用本用户的普通文件，建议权限 `0600`。符号链接、他人可写或大于 64 KiB 的文件，以及 JSON 格式错误、未知键、重复键和 `null` 值都会导致启动失败。下例假设主机已配置列出的私网地址。

```json
{
  "listen": ["127.0.0.1:8765", "192.168.31.141:8765", "10.147.83.2:8765"],
  "publicUrl": "ws://192.168.31.141:8765/ws",
  "webUrl": "http://192.168.31.141:8080/",
  "trustAll": false,
  "trustedDirectories": []
}
```

- `listen`：同 `--listen`（数组，或一个逗号分隔的字符串）。
- `publicUrl`、`webUrl`：`mogud --pair` 的 `--public-url`、`--web-url` 默认值。
- `backends` 列出原生实例。每项使用唯一的 `id`，`driver` 为 `pi` 或 `codex`，设置 `"enabled": true` 才启用，省略时该项停用。可选的 `name`、`root`、`bin` 分别指定显示名、原生存储绝对目录和可执行命令。见[示例与自动发现](#选择后端)。
- `defaultBackend` 填启用实例的 ID，默认取第一个启用项。默认模型不可用时需手动选模。
- `handoff.maxBytes` 限制跨实例发送时复制的历史大小，默认 32 KiB。显式值为 1 到 16777216 之间的整数字节数，实际可用空间还受目标上下文与传输帧限制。
- `notify.webhook`：可选。一轮执行完成、失败或被中止，或 agent 等待回答、审批时，向 `url` 发送 HTTP `POST`（JSON 事件）；`headers`（字符串到字符串）会加到每个请求上，例如 `{"Authorization": "Bearer …"}`。不配置即关闭通知。事件包含会话正文（输入、最终回复、问题），只应配置可信服务。详见[通知](notifications.zh-CN.md)。
- `plugins`：可选，要启用的 Lua 插件 ID 列表，例如 `["turns"]`。未列出的插件一律不加载。ID 须匹配 `[a-z][a-z0-9_-]{0,31}`，最多 16 个且不可重复；列表无效时 mogud 拒绝启动。见 [Lua 插件（试用）](#lua-插件试用)。
- `trustedDirectories`：daemon 主机上的规范绝对路径列表，例如 `["/home/me/work/mogu"]`。选择「信任(mogu)」并成功批准后，只追加这一条路径。按工作目录精确匹配，不含子目录，不通过符号链接别名匹配。新会话会继承同一路径的规则，改变目录用途前请先撤销。
- `trustAll`：默认 `false`。设为 `true` 会**自动批准所有目录、所有客户端的受支持 Codex 审批**，即使目录列表为空。两种信任都涵盖命令、联网、文件修改和权限请求。目录只决定哪些会话匹配，**不限制操作的影响范围**。普通提问仍需回答，Pi 不受影响。

`/reload`（或 `SIGHUP`）无需重启即可应用 `plugins`、`notify` 和 `handoff.maxBytes`，见 [Lua 插件（试用）](#lua-插件试用)中的**重载**。`listen`、`backends` 等其他键仍需重启。

撤销时将 `trustAll` 设为 `false`，并从 `trustedDirectories` 移除对应路径。已打开的会话也会在下一次审批时重新读取这两个字段。撤销不会收回已提交的批准或 Codex 原生授权。手动修改时请避免与客户端保存信任同时进行；Linux 下可在状态目录执行 `flock mogud.json.lock vi mogud.json`，与 daemon 共用写锁。

`--` 之后的参数原样传给每个 Pi 实例，但只接受启动配置类选项（如 `--provider`、`--model`、`--thinking`、`--extension`/`-e`、`--skill`、`--no-extensions`、`--offline` 等，完整列表见 [cmd/mogud/args.go](../cmd/mogud/args.go)）；模式、会话类选项和位置参数会被拒绝：

```sh
bin/mogud -- --no-extensions --thinking high
```

### mogu 参数

| 参数 | 说明 |
| --- | --- |
| `--url` | daemon 的 WebSocket 地址：`wss://`（可信 TLS 代理），或指向回环地址（SSH 隧道）或私网 IPv4 字面地址（[私网直连](#私网直连明文-ws)）的 `ws://`；未指定时用 `MOGU_URL`；都没有时 TUI 恢复上次成功连接的 daemon，首次使用则发现本机 daemon |
| `--token` | 显式地址使用的已配对设备凭据（`mogu_dev_…`）；同时设置时优先于 `MOGU_TOKEN`（推荐用环境变量）。都没有时使用为该地址精确保存的凭据。本机私有 token 不会发送到显式地址 |
| `--cwd` | daemon 主机上的项目目录；指定后，启动项目只按它选择。默认：本机发现时为当前目录；显式指定地址或恢复远程地址时为 daemon 的默认目录，但如果已登记的项目包含本客户端的当前目录，则优先选它（见下方项目头说明） |
| `--session` | 按 daemon 主机的文件路径打开兼容的 Pi 会话。其他原生会话用 `/resume` 浏览 |
| `--continue`、`-c` | 打开当前项目最近的会话（不能与 `--session` 同用） |
| `--check` | 只检查连接，不进入界面 |
| `--version` | 打印协议版本 |

### 配对

恢复远程 daemon 时只使用为该地址保存的配对凭据。恢复失败时，TUI 会提示并尝试本机 daemon，不覆盖记住的目标；若指定 `--session` 或 `--continue`，则直接报错，以免打开另一台机器上的会话。`--check` 不使用也不更新这条记录。

本机 TUI 无需设置：它通过私有 socket 连接本机 daemon。其他客户端——其他机器上的 TUI、WebUI（即使在同一台机器上）或脚本——都要通过配对获得自己的设备凭据。配对始终由 daemon 主机发起，并在两边确认。

1. 让 daemon 可达：在前面放一个可信的 HTTPS/WSS 反向代理（设备使用例如 `wss://mogu.example.com/ws`），或使用 [SSH 隧道](#ssh-隧道)；在可信私网中也可以让它直接监听私网地址（见[私网直连](#私网直连明文-ws)）。客户端只对回环地址或私网 IPv4 字面地址接受明文 `ws://`。
2. 在 `mogud` 已运行的 daemon 主机上执行：

   ```sh
   bin/mogud --pair --public-url wss://mogu.example.com/ws --web-url https://mogu-web.example.com/
   ```

   它会显示 7 位 PIN、链接和二维码，然后等待。PIN 只能使用一次，最长有效 2 分钟。每个窗口所有设备合计只有 5 次尝试；daemon 一旦应答即计一次，设备随后断开也不退还。
   - 指定 `--web-url` 时，链接和二维码会打开 WebUI，并通过 URL 片段（`#daemon=…&pin=…`）预填地址和 PIN；浏览器不会把片段发给服务器。用手机相机扫码即可。
   - 未指定 `--web-url` 时，链接就是 daemon 地址本身（`wss://…/ws#pin=…`）。可粘贴到 TUI 或 WebUI，或用 WebUI 内置的扫码功能扫描；手机系统相机无法直接打开它。
   - 未指定 `--public-url` 时，使用 `mogud.json` 的 `publicUrl`；没有时使用 daemon 的第一个私网监听地址（其余私网地址以「Also reachable at」列出）；仍没有时使用回环地址，只能在本机使用。未指定 `--web-url` 时使用 `mogud.json` 的 `webUrl`。
   - 无效地址（来自参数或 `mogud.json`）会在打开配对窗口前被拒绝。
   - 二维码在本地绘制，不会上传。
3. 在设备上打开「+ 添加 daemon」（TUI 的 daemon 列表或 WebUI），粘贴链接或填写地址和 PIN，可选填写名称，确认目标地址后提交。
4. 设备和主机会显示同一个 6 位校验码。核对一致后，在主机输入该码批准。只有这样设备才会收到凭据：PIN 只用于发起申请，本身不授予访问权限。

在 `mogud --pair` 中按 `Esc` 或 `Ctrl+C` 只会取消本次配对窗口，daemon 继续运行。没有交互式终端时，可使用独立命令 `mogud pair open`、`mogud pair status`、`mogud pair approve 123456` 和 `mogud pair cancel`。

请只在可信设备上配对。配对或重新配对成功后，客户端会按 daemon 地址自动保存凭据：TUI 写入 `daemon-tokens.json`（`0600`），Web 写入页面来源的 `localStorage`。若浏览器无法持久保存，Web 会提示并改用仅当前标签页有效的 `sessionStorage`。若两者均不可用，请允许浏览器存储后重新配对。设备不再可信时，在主机撤销（见下文）并从客户端列表中移除该地址。凭据丢失后需要重新配对。命令行传入的 `--token` 或 `MOGU_TOKEN` 只用于本次运行，不会保存。

主机批准后，客户端直接进入该 daemon 的工作区，无需再点「连接」，也不返回列表。之后通过左下角的 daemon 列表切换工作区；除配对成功外，只有在这里明确选择才会切换；本次连过的其他 daemon 的会话仍留在「活跃」列表中（见下文）；Web 中开启了「启动时关注活跃会话」的 daemon 在刷新后会重新加入。旧 daemon 的任务继续执行。切回时 TUI 恢复标签和草稿，浏览器的恢复规则见 [Web 会话与输入](../web/README.md#会话与输入)。

在主机上查看和撤销已配对设备；撤销后设备连接会立即断开：

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

升级说明：以前远程使用 daemon token 的客户端需要重新配对。该 token 现在只在私有 socket 上有效。

升级到加密传输（`auth` 2）：已有配对继续有效，无需重新配对；但新旧版本之间无法互连，也不会回退到明文。请同时升级 `mogud`、远程 TUI 和已部署的 WebUI 文件。通过私有 socket 连接的本机 TUI 不受影响。详见[传输加密](protocol.zh-CN.md#传输加密)。

#### 私网直连（明文 ws://）

在可信局域网或加密的覆盖网络（如 EasyTier）中，daemon 可以直接监听私网地址，不需要代理或隧道，用 `ws://` 服务设备（WebSocket 内容仍然加密）：

```sh
bin/mogud --listen 127.0.0.1:8765,192.168.31.141:8765,10.147.83.2:8765
# WebUI 静态文件放在另一个端口，例如：
python3 -m http.server 8080 --bind 192.168.31.141 --directory web/dist
# 配对（默认分享 daemon 的第一个私网地址）：
bin/mogud --pair --web-url http://192.168.31.141:8080/
```

Go 客户端和 TUI 接受指向任意主机的 `wss://`，而 `ws://` 只接受回环地址或私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`）；不需要白名单。指向公网地址或主机名的明文 `ws://` 会被拒绝；连接私网地址时不走代理、拒绝重定向，并校验实际连接的对端正是 URL 中的地址。WebUI 只看页面自身的协议：`https://` 页面必须使用 `wss://`（回环地址的 `ws://` 除外）；`http://` 页面可以使用指向任意主机的 `ws://` 或 `wss://`，对非回环的 `ws://` 会提示连接已加密但 `http://` 页面本身不受保护，是否可信由你判断。网页和 daemon 使用不同端口。`mogud --pair` 接受 `--public-url ws://私网IP:端口/ws` 和 `--web-url http://私网IP:端口/`。通过 `https://` 提供的网页无法打开其他主机上的明文 `ws://` daemon（浏览器会拦截混合内容）：请在私网内使用 `http://` 的 WebUI，或改用 `wss://`。请用手机系统相机扫码或粘贴链接：WebUI 页面内扫码需要 HTTPS。

**安全性**：即使使用明文 `ws://`，连到 `mogud` 的 WebSocket 也是[加密的](protocol.zh-CN.md#传输加密)：PIN、设备凭据和会话内容在网络上无法被读取或篡改。配对使用 CPace，旁观者无法离线猜测 PIN，每个窗口只有 5 次尝试。它不保护 WebUI 页面本身：通过明文 `http://` 加载的页面可能在网络上被篡改，从而窃取你输入或看到的内容。流量元数据（地址、时间、大小）仍然可见。只在可信网络中使用明文 `http://`；跨公网请使用 HTTPS/`wss://` 或 SSH 隧道。不要把这些端口转发到公网。

#### 手机：EasyTier 无 TUN 模式

假设主机的组网 IP 是 `10.147.83.2`。Nginx 用 **8888** 提供 `web/dist` 静态文件；`mogud` 用 **8765** 提供 `/ws`、`/pair`。防火墙在 EasyTier 接口上只需放行这两个 TCP 端口，不必开放公网端口。Nginx 的配置可放在 `~/.config/mogu/web/nginx.conf`，不要把 `~/.config/mogu` 当作网页根目录。

无 TUN 模式下，手机浏览器不直接访问组网 IP。在手机 EasyTier 中建立**两条 TCP 转发**：

| 手机监听 | 转发到 | 用途 |
| --- | --- | --- |
| `127.0.0.1:65535` | `10.147.83.2:8888` | 网页 |
| `127.0.0.1:8765` | `10.147.83.2:8765` | daemon |

在手机打开 `http://127.0.0.1:65535/`。要扫码配对，在**主机**执行下面的命令；两个地址都从**手机浏览器的角度**填写：

```sh
bin/mogud --pair --public-url ws://127.0.0.1:8765/ws --web-url http://127.0.0.1:65535/
```

从旧的单端口部署升级时，已批准的设备记录会迁移；已保存的客户端地址不会自动改端口。将 daemon 地址从网页端口改到新 WS 端口；若客户端提示凭据不适用于新地址，就重新配对。两条转发都只绑定手机回环，不要把它们监听在 `0.0.0.0` 上。

#### SSH 隧道

让 `mogud` 留在远程主机的回环地址上。在本地终端转发一个本地端口（替换 `user@host`）：

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

在远程主机运行 `bin/mogud --pair --public-url ws://127.0.0.1:18765/ws`。在本地 TUI 中用此地址配对，凭据会被保存，单独启动的 `--check` 也能读取。保持隧道开启，用以下命令检查连接，去掉 `--check` 即可进入界面。

```sh
bin/mogu --url ws://127.0.0.1:18765/ws --check
```

### 环境变量

| 变量 | 作用于 | 说明 |
| --- | --- | --- |
| `MOGU_STATE_DIR` | 两者 | 状态目录，默认 `~/.config/mogu` |
| `MOGU_TOKEN` | 两者 | mogud：本机 socket 的私有 token；mogu：`MOGU_URL` 对应的已配对设备凭据 |
| `MOGU_URL` | mogu | daemon 地址，覆盖本机发现 |
| `PI_BIN` | mogud | Pi 可执行文件 |
| `PI_CODING_AGENT_DIR` | mogud | Pi agent 目录 |
| `CODEX_HOME` | mogud | 启用的 Codex 实例默认原生存储目录 |

## 状态目录与安全

状态目录（默认 `~/.config/mogu`）权限必须为 `0700`，不能是符号链接：

| 文件 | 说明 |
| --- | --- |
| `daemon.json` | 发现记录：PID、URL（首个回环地址，无回环时取首个监听地址）与 URLs（全部监听地址）、私有 socket 路径、token、agent 目录、启动时间。`0600`，daemon 正常退出时删除 |
| `mogud.json` | 可选的 daemon 配置（见 [mogud.json](#mogudjson)） |
| `plugins/` | Lua 插件源码，`plugins/<id>.lua` 或 `plugins/<id>/init.lua`；只加载 `mogud.json` 中 `plugins` 列出的 ID |
| `AGENTS.md` | 英文指南，供编码助手协助编写配置或 [Lua 插件](#lua-插件试用)（默认内容见 [cmd/mogud/assets/AGENTS.md](../cmd/mogud/assets/AGENTS.md)）。mogud 启动时只要缺失就创建，从不覆盖；修改会保留，删除后下次启动恢复默认内容 |
| `paired-devices.json` | 本 daemon 的已配对设备（只有哈希），`0600` |
| `daemon.sock` | 私有 Unix socket（`0600`），供本机客户端和主机端配对控制使用 |
| `token` | 持久 token（未用 `--token`/`MOGU_TOKEN` 时生成），`0600` |
| `daemon.lock` | 单实例锁：同一状态目录只能运行一个 daemon |
| `sessions/index.sqlite` | 原生会话身份引用、用户元数据、操作收据和旧版混合会话证据。`sessions/`（`0700`）及其中的索引、日志和备份（`0600`）都应归 daemon 用户所有。[停机后备份整个状态目录](#停写备份与恢复)。 |
| `projects.json`（及 `projects.json.lock`） | 该 daemon 用户的项目列表，`0600`；持锁后原子替换 |
| `dashboard/` | daemon 按历史来源隔离的统计快照与去重账本；包含项目路径、模型名和用量，不保存对话原文 |
| `tui.json` | 客户端偏好（见下文），只由 `mogu` 读写 |
| `daemon-tokens.json` | TUI 配对时保存的设备凭据，按 daemon 地址保存，`0600` |
| `context-v1.json` | 正常停机时保存的 [Codex 上下文用量](#codex-上下文占用)缓存 |
| `cache/quota-v1/`、`cache/claude-quota-v1/` | Codex 与 Claude 按账号的套餐额度缓存（24 小时内有效，可自动重建） |

Mogu 不再使用跨进程会话锁。状态目录中的 `daemon.lock` 只防止两个 daemon 共用同一状态目录，使用不同状态目录的 daemon 仍可同时启动。旧版本留在 `~/.config/mogu/locks` 的文件会被忽略，无需清理。

`tui.json` 和 `daemon-tokens.json` 在运行 `mogu` 的机器上。表中其余文件位于 daemon 主机。浏览器偏好和草稿保存在浏览器中。

已配对设备按 daemon 实例保存在其状态目录的 `paired-devices.json`（`0600`）。其中只有每台设备的 ID、名称、批准时间和凭据哈希，不保存 PIN、校验码或凭据。旧版本保存在 `~/.config/mogud/pairing/<instance>/paired-devices.json`；状态目录中没有 `paired-devices.json` 时，`mogud` 会校验旧文件，原子写入新位置，然后删除旧文件及其空目录。旧文件不安全或格式错误时，daemon 会拒绝启动，而不是悄悄丢掉设备。

- 在 TCP 上，`GET /ws` 和 `GET /pair` 都要求子协议 `mogu.noise.v1` 和[加密传输](protocol.zh-CN.md#传输加密)。`/ws` 只接受已配对设备，设备在加密通道内证明自己持有凭据；放在请求头、子协议或 URL 查询参数中的凭据以及私有 token 都会被拒绝（HTTP 401），未知设备以关闭码 4401 关闭。`GET /healthz` 无需认证，返回 `{"ok":true,"protocol":1,"auth":2}`。
- `paired-devices.json` 中的凭据哈希也用于向设备证明 daemon 的身份：持有这些哈希的人可以冒充 daemon 并拿到这些设备的凭据。请像保管私钥一样保护该文件。加密无法挽救已经泄露的凭据（例如旧版本经明文 `ws://` 发送过的）：请撤销该设备并重新配对。
- 私有 token 只在 `daemon.sock` 上有效。token 和凭据不会写入日志或错误信息，`mogud --help` 也不显示。
- **持有凭据的人可以用 daemon 用户的权限运行启用的 agent 及其工具（读写文件、执行命令）。Mogu 不是沙箱。** 只配对可信设备，丢失的设备请及时撤销。
- daemon 没有内置 TLS。它监听回环地址，也可选择监听私网 IPv4 字面地址（见[私网直连](#私网直连明文-ws)）；两种情况下 WebSocket 都已加密，但通过明文 `http://` 加载的 WebUI 页面不受保护。跨不可信网络请使用可信的 HTTPS/WSS 反向代理或 SSH 隧道。

### 套餐额度（对外请求）

daemon 有 Pi agent 目录时默认启用。仅配置原生 Codex 时不查询套餐额度。有客户端连接时，daemon 读取本机 Pi 已配置的官方 OAuth 登录，最多每分钟向 `chatgpt.com`（Codex）和 `api.anthropic.com`（Claude）的额度接口各查询一次；只用 HTTPS、不走代理、不跟随重定向，也不刷新登录凭据。这些是非公开接口，随时可能变化。查询失败时回退到状态目录中自己的按账号缓存（`cache/quota-v1/`、`cache/claude-quota-v1/`，24 小时内有效）。客户端只收到额度展示数据，不接触 OAuth 凭据。不需要这项外联时，用 `mogud --no-plan-usage` 启动：不读凭据或缓存，也不发请求。

## 会话模型

- **即使没有 writer，daemon 也记录会话归属。** `sessions.list` 包含冷历史，`sessions.live` 用于活动会话。多个客户端可同时连接同一运行中会话，看到的内容一致，扩展对话框先答先得。TUI 在消息区末尾显示可随对话滚动的提问卡片，不遮挡历史。卡片内按 `Tab` 可暂缓作答，按 `Esc` 取消；点击卡片或在空输入框按回车可继续。切换会话保留已选项和输入；其他客户端已答或超时后，卡片消失。
- **打开了哪些会话由客户端自己管理**：标签、草稿、滚动、折叠都是客户端状态，daemon 不记录。
- **新会话先是本地草稿**：`Ctrl+N`、`+ New session`、`/new` 不创建 daemon 会话；第一次发送时才在所选后端创建会话，草稿期间选的模型和思考档位随之生效。从未产生对话的会话文件会在其 Pi 停止时删除。
- **冷开历史不启动写者**：Codex 可以使用独立的只读元数据连接；首次写操作才启动写者。其他 daemon 和程序（例如手动启动的 `pi`）无法被检测到，不要同时用它们写同一个会话。
- **关闭标签 = 退订**：最后一个订阅者退订后，daemon 确认会话空闲才停止写者；仍在运行的任务在后台继续，`RECENTS` 中的标题上会有一道暗带扫过，结束并空闲满 `--idle-timeout` 后回收。客户端断线不等于关闭，会话保留到空闲超时，重连后按会话 ID 重开（旧客户端按已核验的 Pi 文件重开）。
- daemon 退出时关闭其原生执行绑定。结果未知的操作（超时、Pi 意外退出）会明确报告，从不自动重发。

## 使用

### Dashboard（空会话首页）

空白草稿或已载入但没有消息的会话会显示 Dashboard；发送后立即切回对话。首页包含活动热力图、今日统计、当前项目 Git 工作区、最近 7 天的模型和 Token 用量、项目活动、每周活动、套餐额度和快捷键。宽屏并排、窄屏单列；滚动可看下面的卡片，悬停热力格可看日期和轮数。

历史统计覆盖 **daemon 可用的所有 Pi 和原生 Codex 实例中的项目**，按 daemon 所在地的日历日计算；工作区卡片按该客户端选中的目录查询。多个客户端看首页时共用一次后台扫描和同一份快照，正常至多每分钟刷新一次。客户端切到对话或断开连接即退订。隐藏全部历史组件时，支持插件的客户端保留被动订阅以接收[插件卡片](#lua-插件试用)，不会触发扫描；没有订阅者需要历史统计后不再发起新扫描。Codex 只扫描各 `CODEX_HOME/sessions/` 下的 `rollout-*.jsonl` 和 `.jsonl.zst`，不扫描归档目录。已统计的活动不会因文件被归档或删除而消失。压缩文件损坏、解压窗口超过 8 MiB 或解压后超过 512 MiB 时跳过。不同后端中的同一工作目录计为一个项目，会话按存储区分；没有记录用量的回复不计 token。只看 Dashboard 不会启动 Pi 或 Codex、创建会话或请求模型。持有 token 的客户端可以订阅这些跨项目统计，不应将 token 交给不受信任的客户端。

在 `/setting` 中选择「Dashboard」预览本地布局：`Enter` 或 `Space` 切换组件显隐，`[` 上移、`]` 下移。在「欢迎语」编辑框中按 `Ctrl+S` 将文字写入草稿，留空则隐藏标题。「恢复默认布局」只重置草稿中的组件顺序与显隐，不改欢迎语。回到 Dashboard 内页后，选择「应用并保存」或按 `Ctrl+S` 一次保存所有调整；按 `Esc` 则放弃草稿并返回设置。这些偏好不影响其他客户端收到的数据。

### 侧栏

默认在左侧（`tui.json` 中 `sidebarPosition` 或 `/setting` 中的「侧栏位置」可改）。从上到下：

- **项目头**：当前项目名与会话数。点击（或 `/project`）在侧栏下方展开项目列表：`↑↓` 选择、`Enter` 切换、`→` 或点击 `⋯` 打开置顶/重命名/删除，最后一行添加项目（名称 + 路径）。项目保存在 daemon 状态目录的 `projects.json`；当前选中哪个项目是客户端状态。启动时，客户端会选中自己工作区所在的项目：目录等于启动目录，或是其最深的上级目录（按完整路径段比较，`/a/foo` 不包含 `/a/foobar`；不解析任何一端的路径）；同一目录有多个项目时取最近使用的。随后使用该项目的目录，在子目录里启动也一样。指定地址且没有 `--cwd` 时，先用本客户端的当前目录匹配，再用 daemon 的默认目录；不会自动把本机路径登记到 daemon。这个选择只属于本客户端：不标记为最近使用，也不影响其他客户端。没有项目包含该目录时，主区显示「Set up a project」表单，默认填入启动目录（`--cwd`、本机当前目录，或指定地址时 daemon 的默认目录）。`--continue` 会等这一步完成后再打开会话。列表展开时，即使其他客户端改变了顺序，高亮行和 `⋯` 菜单也仍停在同一个项目上。
- **历史（RECENTS）**：当前项目的会话，按分支关系缩进。工作中的会话标题保持正常亮度，一道暗带从左向右扫过；等待应答时，标题左侧显示静态 `?`；悬停显示详情，可删除。
- **+ New session** 在当前项目中打开本地草稿。
- **已打开会话**每个占两行。第一行显示状态和标题，悬停时可点右侧的「关闭」。第二行显示项目名；列出的会话来自多台 daemon 时前面加 `主机名 · `，涉及多个后端时后面加 `· 后端名`。运行时长靠右显示，其他 daemon 上的会话同样显示（需要 daemon 在 `sessions.live` 中提供 `workingStartedAt`；较旧的 daemon 只显示当前对话的时长）。主机名优先使用你给 daemon 起的名字。启动或切换 daemon 时，TUI 在后台打开所有可见的活动会话，包括空闲、其他项目及其他客户端打开的会话。当前标签保持选中，用 `--continue` 或指定会话文件启动时仍打开该会话。当前对话所在 daemon 的打开标签会保持订阅，防止空闲回收；其他主机只更新列表，不订阅对话内容。同一 daemon 断线重连不会重新打开已关闭的标签。本次运行中连过多台 daemon 时，各台的会话一起留在列表中。选中会话只切换对话：工作区 daemon、顶部项目和 RECENTS 不变，新建和历史仍用工作区，发送、作答和停止发往会话所属的 daemon。不会自动连接从未使用的已保存地址。关闭其他 daemon 的会话只是从本地列表移除，不停止任务。重启客户端后不恢复完整的多机列表。
- **Todo**：当前会话的计划步骤（`update_plan`），仅在插件把计划位置设为 `sidebar` 时显示在这里（见 [Lua 插件](#lua-插件试用)中的**计划位置**）；悬停看完整目标与状态。
- **底栏**：固定在最下一行。左侧圆点加右箭头（`● ›`，命名后显示为 `● 名称 ›`）表示连接状态（已连接为绿色，断开时为错误色），点击后打开 `DAEMON` 列表，样式与项目列表一致：每个 daemon 占两行，第一行是名称，第二行是地址和连接状态。每个条目右上角的 `⋯` 可以命名；已保存的地址还可以删除，删除前需要确认，只移除本客户端保存的地址和名称，不影响 daemon 或其中的会话。列表底部有独立的「+ 添加 daemon」按钮。命名时留空恢复默认名称。名称只保存在本客户端 `tui.json` 的 `daemonAliases` 中（最多 40 个字符；本机自动发现的 daemon 以 `local` 为键，其余以 WebSocket 地址为键）。「+ 添加 daemon」会打开配对表单（见[配对](#配对)）：地址或分享链接、7 位 PIN（不回显）、可选名称。主机批准后，地址保存到 `tui.json` 的 `daemonBookmarks`，凭据保存到 `daemon-tokens.json`，TUI 直接切换到该 daemon；原 daemon 继续运行其会话。凭据缺失或被拒绝的 daemon 可以重新配对。在列表中选择其他 daemon 即可切换（本机 daemon 始终列出）：TUI 只保留一个前台工作区，切换时连上新的 daemon；旧 daemon 继续运行其会话，切回时恢复其标签和草稿。没有可用凭据的 daemon 会改为打开配对表单；凭据被拒绝时会提示重新配对。有套餐额度时，额度显示在选择器之后并靠右对齐；没有套餐额度时仍显示选择器。设置通过 `/setting` 打开。
- **Plan Usage**：底栏中部右对齐显示各套餐的**剩余额度**，不随当前会话切换，统一为 `12% | 42% | 12%`（分隔符为暗色，百分比保留低额度的警示色）。放不下时只保留前面的完整百分比，并以 ` | …` 表示其余部分；数字不会被截断。悬停中部约 200 毫秒可看进度条和重置倒计时。只有剩余额度已知的套餐才会显示；重置时间未知时不显示倒计时。

**原生 Codex 会话标题**：新建的未命名会话接受首轮请求后，若消息含文字，Mogu 会在只读临时线程中用所选模型额外推理一次（可能消耗配额），在后台生成标题并写回原生线程。只取首条消息文本开头最多 960 字节，不附图，生成过程不写入对话。失败时仍显示首条消息。在 Mogu 中手动命名优先。恢复、分叉或跨实例转交不会触发自动命名。

终端较窄时侧栏自动隐藏，`Tab` 可切换为全屏侧栏。

拖动侧栏的分隔线（指针移上去会变为左右调节箭头）可调整宽度：至少 24 列，对话区至少保留 40 列。宽度在本客户端退出前有效，不会保存；终端变小时会暂时收窄，恢复后回到原宽度。

### 模型面板

- `Ctrl+L`、点击页脚模型名、`/model` 或无参数的 `/thinking` 打开。模型按提供方分组；`↑/↓` 选择、`Enter` 应用并关闭面板，`Tab` 切换已启用范围和全部模型。配置了多个后端时，面板顶部有后端筛选项（全部 + 各后端），`Tab`/`Shift+Tab` 在筛选项间循环；打开时默认筛到当前所选模型所在的后端，筛选只影响列表显示，不改变选择。Web 的模型面板也有相同的筛选项。TUI 的“全部”按后端分组列出模型，方向键会跳过分组标题。点击 `Thinking` 或 `Fastmode` 行可展开选项，也可在行上滚轮切换。面板内 `←/→` 切思考强度，`Alt+←/→` 切 Fastmode；`Esc` 先收起下拉，再关闭面板。
- **思考档位**：切换模型或新建草稿时，优先恢复该后端、该模型上次手动选择的档位。没有记录或档位已不支持时，依次尝试 `high`、`medium`、`xhigh`，都不支持则不指定。TUI 和 WebUI 按 daemon 分开记忆，分别保存在 `tui.json` 和浏览器本地存储中。
- 活跃列表可从其他项目单独补查标题。打开历史会话时会显示原生记录中的模型和思考档位。已有的模型选择优先。未选择过模型时，只有原后端、提供方、模型及已记录的思考档位都能匹配，才会在首次发送时沿用该路由。否则请在模型面板手动选择。
- **原生 Codex 速度**在模型面板选择。可用档位由当前模型报告，`auto` 沿用当前 Codex 线程的速度设置，`normal` 使用标准速度。`/fast` 和 `/ultrafast` 切换相应档位，再次输入同一命令恢复标准速度。与思考档位一样，选择按 daemon、后端实例、提供方和模型分别记忆，TUI 存在 `tui.json`，WebUI 存在浏览器本地存储，互不共享。客户端重启、重新打开会话或新建会话后仍然生效，但只作用于新轮次，不影响转向和追加消息。`normal` 也会作为明确选择保存。选择 `auto` 会清除记录，重新沿用线程设置。模型已不支持的已存档位会被忽略。
- **Codex 审批**除拒绝、允许一次和原生窄范围授权外，还可能提供「信任(目录名)」。请先核对完整路径。信任对工作目录完全相同的所有 Codex 会话生效，涵盖各客户端尚未答复和后续发起的受支持审批，重启后仍有效。见 [mogud.json](#mogudjson)。
- **Codex 异步提问**在对话区显示，支持选择或自由填写。提交答案会向同一模型发送输入，取消则关闭问题。
- **Pi Fastmode**：`openai-codex` 可选 `normal`、`fast`、`ultrafast`。在同一 Pi 后端切换模型时，TUI 仍显示该 Pi 的实际档位。运行中的 Pi 需要 `codex-fast` 与 `pi-ui` 扩展支持，不支持时隐藏该行。草稿或从原生 Codex 切回 Pi 时，TUI 显示 daemon 的期望档位；若有多个 Pi 后端都提供 `openai-codex`，无法确认设置归属时则隐藏。页脚跟随实际档位显示倍率，`normal` 不加后缀；`ultrafast` 的实际服务档位取决于扩展和模型。该设置由同一 daemon 的所有客户端共享；没有可用 Pi 时只记在 daemon 内存中，不会为此启动 Pi，下一次由支持的 Pi 保存。并发保存可能返回 `busy`。
- 修改 Pi 设置后，重新打开 TUI 或 Web 的模型面板即可刷新路由列表。Pi 尚未启动时，Mogu 根据本地目录（`models-store.json` 和 `models.json`）及设置中明确指定的 `defaultProvider` 和 `defaultModel` 预览模型，并按 `enabledModels` 筛选。重启 `mogud` 不会更新 Pi 的本地目录。实际可用模型由运行中的 Pi 确认。若新草稿没有可用的默认路由，请手动选择后端和模型。

### 查看工具结果

点击工具卡片标题展开（`Ctrl+O` 可展开或折叠全部卡片），把鼠标移到卡片右上角内侧，点击「查看 ↗」。在详情里滚动可以看完整结果，不会改变对话的滚动位置。按 `Esc` 或点击「关闭 ×」返回。详情面板与对话区并排显示，拖动其左边框可调整宽度（至少 20 列，对话区保留 40 列；退出客户端前有效，不会保存）。按住分隔线时各面板只做裁剪、松开后再重新排版；拖动分隔线不会选中或复制文字。窄屏（不足 60 列）下详情占满整个终端，没有可拖动的边框。

原生 Codex 的协作调用会在实时对话和重开的历史中显示为工具卡片，并列出 Codex 报告的各个 agent 状态。下文的 Worker 任务记录功能适用于 Pi 扩展。

Worker 卡片展开后，每个任务占一行，显示状态、标题和已有的运行指标。点击**任务行**（整行任意位置，或行右端的 `查看 ↗`；整批任务的标题没有按钮），在检查器中只读打开该任务自己的会话：标题为 `只读 · <任务>`，渲染方式与主会话相同（Markdown、思考、工具卡片），状态行显示如 `实时 · 只读 · <模型>`。任务运行时约每半秒更新一次并跟随到末尾；向上滚动即停止跟随，滚回末尾后恢复。鼠标在面板上（或窄屏）时，`Ctrl+O`、`Ctrl+T` 只展开记录里的工具卡片、显示其中的思考内容，不改变主会话；点击内容块可折叠。点记录中工具卡片的 `查看 ↗` 会进入嵌套页面，按 `Esc` 或点 `← 返回` 回到上一层；在任务页按 `Esc` 关闭检查器，主会话的位置和草稿保持不变。很长的记录会省略开头部分并加以说明；没有完整结束标记的记录会在末尾显示“记录不完整”和原始错误。

读取记录需要该会话的 Pi 正在运行，并装有 Worker 与 pi-ui 扩展（daemon 经由 Pi 读取，不会为此启动 Pi）。否则，或任务没有保存记录、记录已丢失、无权读取或格式无效时，页面回退为 `简要详情 · <任务>`，内容取自批次卡片并说明原因。记录中嵌套的 Worker 任务只有简要详情。

### 从此轮分叉

分叉沿用原会话的后端，不受下一轮所选模型影响。若要换后端继续任务，请看[跨实例发送](#选择后端)。

在已保存的会话中，鼠标悬停在自己的某条消息上，点击其标题处的 `[从此轮fork]`（短气泡显示在其左侧空白处，否则覆盖在顶边右端）。也可以用 `/fork` 列出本会话的各轮（最新在前，`第 N 轮 · <消息>`，详情为回复），按 `Enter` 选择；键位 `app.session.fork` 打开同一列表，默认未绑定。选择后无需确认。

- **Pi** 需要首个 Pi 实例上的兼容会话文件。daemon 把对话复制到该轮回复结束为止（不含你的下一条消息），写入同目录的新会话文件，命名为 `[n]<原名>`。
- **Codex** 保留到所选原生轮次结束，包括该轮的工具调用及追加输入。请选择已完成的轮次。Codex 版本须支持 `thread/fork` 的 `lastTurnId` 参数；不支持混合历史或归属无法核实的会话。

分叉在新标签中冷打开并获得焦点，输入框为空；历史列表中显示在原会话之下。原标签及其运行中的任务、滚动位置和草稿保持不变。

以下情况不显示按钮：打开了弹窗、表单或项目选择器，侧栏有焦点，正在创建分叉，草稿与 Dashboard，终端低于 8 行或过窄，检查器占满全屏，以及被 toast、模型面板、侧栏浮窗或检查器遮住的位置。以下情况会拒绝分叉并说明原因：该轮仍在运行、回复未完成、对话期间发生变化（请重选）、消息不在当前对话中、会话暂时没有可用写者、daemon 版本过旧不支持分叉。若创建分叉时连接断开，结果未知且不会自动重试，请查看历史列表。

### 快捷键

默认键位如下，`/help` 显示当前实际生效的键位。

| 范围 | 键 | 动作 |
| --- | --- | --- |
| 输入 | `Enter` | 发送。运行中若当前路由支持则插话，否则在允许时排队到下一轮 |
| | `Alt+Enter` | 支持时追加 follow-up，本轮结束后发送。否则在允许时请求下一轮 |
| | `Ctrl+J`、`Shift+Enter` | 换行 |
| | `Ctrl+G` | 在运行 `mogu` 的本机编辑当前草稿。优先使用 `$EDITOR`，未设置时用 `$VISUAL`，两者都未设置时用 `vi`。图形编辑器需使用等待参数（如 `EDITOR='code --wait'`）。保存并关闭后，文本回到输入框，不会自动发送；编辑失败时保留原草稿。 |
| | `Esc` | 中止运行（补全/浮层打开时先关闭它） |
| | `Ctrl+V`（Windows/WSL 为 `Alt+V`） | 从系统剪贴板粘贴：图片以 `[imageN]` 附加，复制的文件转为图片或 `@路径` 引用，文本直接插入 |
| | `Ctrl+C` | 清空输入；输入为空时连按两次退出客户端 |
| | `Ctrl+C`、`Ctrl+X`（有鼠标选区时） | 再次复制选区（优先于清空或退出） |
| | `Alt+↑` | 取回排队消息到输入框 |
| | `Alt+R` | 执行界面提示的操作。结果未确认时只查回执，队列暂停且可以继续时恢复未发送的消息。也可直接点击提示 |
| | `↑`（输入为空） | 回溯已发送消息 |
| 会话 | `Ctrl+N` | 在当前项目新建会话（首次发送时才创建） |
| | `Ctrl+↑` / `Ctrl+↓` | 切换到上一个 / 下一个已打开会话 |
| | `Ctrl+D` | 关闭当前标签（任务在后台继续）；只剩空草稿时退出客户端 |
| | `F2` | 重命名当前会话或侧栏选中项 |
| | （未绑定） | `app.session.fork`：从某一轮分叉（同 `/fork`） |
| 模型 | `Ctrl+L` | 打开页脚模型面板（也可点页脚模型名） |
| | `Ctrl+P` / `Shift+Ctrl+P` | 切换到下一个 / 上一个模型 |
| | `Shift+Tab` | 循环思考档位 |
| 视图 | `Ctrl+T` | 显示/隐藏思考内容 |
| | `Ctrl+O` | 展开/折叠全部工具卡片 |
| | `PgUp` / `PgDn` | 翻页 |
| | `Ctrl+Home` / `Ctrl+End` | 跳到开头 / 回到最新并跟随 |
| 侧栏 | `Tab` | 聚焦侧栏（`↑↓` 选择、`Enter` 打开、`Esc` 返回）；有补全时接受补全 |
| | `Alt+S` | 显示/隐藏侧栏 |
| | `Delete`、`Ctrl+D`、`Ctrl+Backspace` | 侧栏聚焦时删除选中会话（需确认） |
| | `Ctrl+R` | 侧栏/恢复列表中重命名选中会话 |

鼠标：点击侧栏各项、工具卡片、浮层选项和页脚模型；悬停自己的消息可从该轮分叉；悬停历史与计划步骤查看详情；滚轮滚动。对话内容超出一屏时，滚动（滚轮、`PgUp`/`PgDn`、跳到开头或回到最新、拖动选区越过边缘）会在对话区最右一列短暂显示滚动条，不到一秒后自动隐藏；滚动条不可点击，也不会被复制。滚动条与分隔线拖动移植自 pi-goui（MIT）。输入 `/` 弹出命令补全，`@` 补全当前会话或新草稿项目目录中的文件（daemon 主机上）。文件补全支持模糊匹配：`@gitn` 可找到 `.gitignore`，文件名匹配排在完整路径匹配之前；旧版 daemon 回退为子串匹配。

**粘贴图片和文件**：`Ctrl+V`（`app.clipboard.pasteImage`）通过 `wl-paste`（Wayland）或 `xclip`（X11）读取系统剪贴板，因此在任意终端里都能粘贴图片和文件管理器复制的文件。图片以 `[imageN]` 标记插入到光标处；只发送文本中仍有标记的图片（按顺序重新编号），删除标记即移除该图片，`Ctrl+C` 清空全部。复制的图片文件同样附加为图片；其他文件转为本机路径的 `@路径` 引用，daemon 在其他主机时可能无法访问。没有可用的 helper 时改为向终端剪贴板（OSC 52）读取文本。剪贴板读取未完成时发送会等待；消息连同图片须小于 daemon 的 16 MiB 帧上限，超出时不附加图片或保留草稿不发送。发送失败时图片随文本一并恢复。移植自 pi-goui（MIT）。

**悬停看图**：鼠标在已发送消息的 `[imageN]` 上停留约 100 毫秒即可预览对应附件，移开或滚动即收起。TUI 启动时查询终端的 Kitty 图形协议支持，收到确认后优先使用原生预览，无需额外程序。未收到确认或原生显示失败时，尝试使用本机的 `ueberzugpp`（需要 Linux、X11、`DISPLAY`，且命令在 `PATH` 中），仅在需要时启动。两者都不可用、消息不含图片数据或图片超出大小限制时，只显示文字标记。预览不读取 daemon 主机上的文件。

**划选复制**：在对话区、检查器（包括 Worker 任务的会话）或输入框中的草稿上按住左键拖动。拖动时文字高亮，松开即复制，并提示“已复制”；有选区时按 `Ctrl+C`（或 `Ctrl+X`）会再次复制，而不是清空输入或退出。拖过对话区或检查器底部会向下滚动。没有移动的点击仍在松开时折叠内容块或打开任务，因此拖动不会折叠卡片。选区只用于复制：光标和草稿保持不变，按其他键或再次点击即取消。复制的对话内容与屏幕显示一致：外框、行尾填充和 Mogu 的按钮不会复制，嵌套卡片中的文字按显示复制。草稿按原样复制：自动换行会接回原行，手动换行和行尾空格保留，占位提示不会被复制。拖动时输入框不会滚动。复制通过 OSC 52 完成，需要终端允许（经 SSH 和 tmux 时可能需要 `set -g set-clipboard on`）；按住 `Shift` 可改用终端自身的选择。文本选择移植自 pi-goui（MIT）。

**文件和链接**：消息中的链接和文件路径（对话区以及 Worker 任务的会话中；工具详情中没有）在悬停时显示手型指针。点击（按下后不移动就松开；拖动或按住 `Shift` 点击都不算）后的行为由 `/setting` 中的**点击文件和链接**决定（`tui.json` 的 `linkClick`）。**打开**（默认）：`http`/`https` 链接用浏览器打开（Linux 与 BSD 用 `xdg-open`，macOS 用 `open`，其他系统会提示不支持）；普通文件用 `$EDITOR` 打开，未设置时用 `$VISUAL`，再没有则用 `vi`，编辑器退出前占用整个终端。相对路径按会话目录解析，`:行[:列]` 后缀会被忽略。变量可以是程序名，也可以是 `code --wait` 这样的简单命令行：引号用于分组，不做任何展开，也不经过 shell。其他协议、网络路径（`//host/…`）和目录一律拒绝。**复制**：通过 OSC 52 复制链接或路径。打开操作只在运行 `mogu` 的这台机器上进行。使用远端 daemon 时，同路径打开的是**本机**文件，不是远端文件。本机找不到时，Mogu 会复制路径并提示，不会让 daemon 打开文件。移植自 pi-goui（MIT）。

### 斜杠命令

| 命令 | 说明 |
| --- | --- |
| `/new` | 新建会话（本地草稿） |
| `/project`、`/cd` | 在侧栏选择、添加或管理项目 |
| `/resume`、`/sessions` | 浏览并恢复历史会话。已打开的恢复和已隐藏列表随会话列表变化刷新；TUI 的本地隐藏标记仅在权威列表刷新前暂用。TUI 和 Web 先加载最近的消息（最多 64 KiB、100 个条目）。向上滚动到距离已加载内容顶部约两屏时，会预取更早的记录，每批最多 256 KiB、256 个条目。过大而被延后的条目在滚动到其附近时自动加载（一次一个，流式更新暂停后才开始），加载前后阅读位置不变。只有读取失败时，占位处才出现重试入口：Web 点击“重试”，TUI 按提示使用 `/load-item 编号`。旧 daemon 仍会发送完整记录。 |
| `/fast`、`/ultrafast` | 切换原生 Codex 速度，可加 `on` 或 `off` |
| `/model` | 打开模型面板（模型、思考档位、Fastmode） |
| `/thinking [档位]` | 打开模型面板；带参数时直接设置思考强度 |
| `/name <名称>`、`/rename` | 重命名当前会话 |
| `/fork` | 从某一轮分叉出新会话（在新标签打开） |
| `/delete` | 确认后永久删除当前会话的全部原生历史和 Codex 子线程。若只删除了一部分，刷新并检查剩余记录后可再次确认。若结果未知，先核查原生历史。 |
| `/close` | 关闭当前标签（运行中的任务在 daemon 后台继续） |
| `/compact [说明]` | 压缩上下文。Pi 可附加说明；Codex 不支持自定义说明，请直接输入 `/compact`。压缩完成后才提示成功。 |
| `/abort` | 中止当前运行 |
| `/recover-input [ID]` | 取回保留的输入，不发送。省略 ID 时，只有一条则直接取回，多条则列出 ID |
| `/setting` | 打开客户端设置（与 Pi 的 `/settings` 不同）。在「主题」中上下浏览时整个界面即时换成该配色预览，`Enter` 应用并保存，`Esc` 恢复原主题并返回。在「Dashboard」中可预览布局和欢迎语，`Ctrl+S` 一次保存，`Esc` 放弃草稿。侧栏位置、语言、消息列表样式、点击文件和链接按 `Enter` 原地切换并保存。 |
| `/reload` | 重载当前对话所在 mogud 的插件和可热更新的配置，对所有客户端生效。不带参数；不创建会话、不重启 Pi，也不重读 `tui.json` |
| `/help`、`/hotkeys` | 快捷键与命令速查 |
| `/quit` | 退出客户端（daemon 与任务继续运行） |

`/<命令> [参数]` 按注册名调用 daemon 的 [Lua 插件](#lua-插件试用)命令，草稿中也可用；`/<id>.<命令>` 指定插件。其他 `/命令`（扩展、提示词模板、技能）原样发送给 Pi。草稿与未运行的会话只补全内置命令和插件命令。

### Lua 插件（试用）

mogud 可以运行显式启用的小型 Lua 插件（基于 gopher-lua 的 Lua 5.1）。插件可以响应轮次事件、添加斜杠命令，在 TUI 和 Web 客户端的 Dashboard 上显示纯文本卡片、在侧栏显示纯文本，并启用会话计划（todos）。插件只在 mogud 中运行；客户端通过协议接收声明式数据，从不运行 Lua。配置仍然使用 JSON。

命令结果只是通知或未发送的草稿，由你修改后自行发送。保存在 Lua 变量中的状态位于 daemon 内存：所有客户端看到同一份内容，重载或重启后清空。

安装读过的插件：仅在 `~/.config/mogu/plugins/<id>.lua`（或 `<状态目录>/plugins/<id>.lua`，权限 `0600`）不存在时复制过去，在 `mogud.json` 的 `plugins` 列表中加入 `"<id>"` 并保留其他插件和键，然后执行 `/reload`（或重启 mogud）。

- **加载**：只读取 `<状态目录>/plugins/<id>.lua` 或 `<状态目录>/plugins/<id>/init.lua`（二者不能同时存在）。状态目录、`plugins/` 与源码须归 daemon 用户所有，且组和其他用户不可写；拒绝符号链接；源码不超过 64 KiB。文件须返回一个表，其 `id` 与配置中的 ID 相同。项目目录与 `add-ons/` 从不加载。
- **重载**：修改文件或 `mogud.json` 后，在 TUI 或 Web 中输入 `/reload`（作用于当前对话所在的 mogud，对所有客户端生效），或向已确认的 mogud 进程发送 `SIGHUP`（`kill -HUP <pid>`，PID 见 `daemon.json`），也可重启 mogud。会重读并校验整个 `mogud.json`，但只应用 `plugins` 列表与已启用插件的源码、`notify.webhook` 和 `handoff.maxBytes`；监听地址、后端等启动设置仍需重启，信任设置本来就在每次审批时重读。不会重载 Pi、Pi 扩展或 `tui.json`。重载成功会换用新 VM，保存在 Lua 变量中的状态随之清空。未列出的插件被卸载（执行 `teardown`）；加载失败的插件保留旧版本，其他插件照常更新，`/reload` 会列出失败项（不含 Lua 报错原文）；`mogud.json` 无效时不做任何改动。启动时加载失败只记录日志，不阻止 mogud 启动。没有文件监听。
- **事件**：`turn.completed`、`turn.failed`、`turn.cancelled`、`input.required`、`approval.required`，未配置 webhook 时同样触发。回调只收到 `event`、`backend` 与 `logicalId`，不含输入、回复或凭据。事件进入每个插件的有界队列，队列满时丢弃新事件。
- **命令**：只有发起命令的客户端会收到通知或未发送的草稿，不会自动发给模型或重试。命令也可以更新所有客户端可见的共享卡片。命令名区分大小写，为 1–32 个字母、数字、`_` 或 `-`（任意文字，如 `待办`）；插件 ID 与卡片名仍为小写 ASCII 规则。协议中命令始终是 `<id>.<命令>`。客户端内置命令优先于插件，插件优先于同名 Pi 命令。两个插件注册同名命令时不发送 `/<命令>`，请改用 `/<id>.<命令>`。同一连接内已卸载的命令仍不会当作提示词发送；重连后未知的 `/命令` 照常交给 Pi。旧写法 `/plugin:<id>.<命令>` 仍可用且始终保留：即使 daemon 版本过旧也不会变成提示词。
- **卡片**：标题与纯文本（不解析 Markdown 或 HTML）显示在内置组件之后，所有查看 Dashboard 的客户端都能看到；每次事件或命令后重新计算。
- **侧栏**：`mogu.sidebar.register(name, {title = ..., render = function() return text end})` 在主侧栏的计划与底栏之间添加一项，会话进行中也显示，不依赖 Dashboard。内容为纯文本、不可点击，与卡片同时重新计算，按侧栏当前浏览的工作区所属 daemon 显示。返回 `""` 时隐藏该项。每个插件最多 2 项；标题为单行、不含制表符，不超过 64 字节；正文最多 4 行、512 字节。过长的行以 `…` 省略；TUI 最多显示 6 行（可在该区域用滚轮滚动），终端较矮时先隐藏该区域，保证导航可用。所有已认证的客户端都能看到，不要放入敏感信息。
- **计划位置**：`mogu.plan.place(function() return "floating" end)`（只能在 `setup` 中调用，每个插件一次）为该 daemon 的所有客户端启用当前会话的计划。返回值必须是 `"floating"`（消息列表右上角的面板）或 `"sidebar"`（主侧栏中会话列表与底栏之间），返回其他值时本次调用失败并保留原状态。函数不带参数，与卡片同时求值。多个插件都设置时取插件 ID 最小者。按当前对话所在的 daemon 取值；计划内容仍来自各自的会话，不会传给 Lua，也不会广播。没有此类插件、daemon 不支持 `pluginsV1` 或插件卸载后，完全不显示计划，不再有内置 Todo。旧版客户端忽略该位置，仍在侧栏显示自带的 Todo。
- **限制**：每个插件有独立的 VM，一次只执行一个回调，每次限时 100 ms；错误和超时被隔离，不会让 mogud 停止。Lua 只提供基础函数以及 `string`、`math` 的部分函数：没有 `os`、`io`、`require`、`load`、`debug`、网络或 shell。每个插件最多 16 个命令、8 张卡片，每种事件一个处理函数；参数 4 KiB、通知 1 KiB、草稿 8 KiB、标题 128 字节、卡片正文 2 KiB。
- **安全**：插件是可信的本地代码，不是沙箱（例如不限制内存）。只安装读过的代码。所有已认证的客户端都能看到卡片和侧栏内容，并能运行命令。

API 见状态目录中的 `AGENTS.md`（默认内容见 [cmd/mogud/assets/AGENTS.md](../cmd/mogud/assets/AGENTS.md)）。mogud 只在该文件缺失时创建，从不覆盖你的修改；删除后下次启动会写入当前版本的内容。

## 客户端配置 `tui.json`

位于客户端机器的状态目录（默认 `~/.config/mogu/tui.json`），只影响本机客户端：

```json
{
  "theme": "gradient-classic",
  "sidebarPosition": "left",
  "dashboard": [{"id": "worktree"}, {"id": "weekly-activity", "hidden": true}],
  "dashboardWelcome": "",
  "language": "en",
  "linkClick": "open",
  "messageStyle": "style2",
  "keybindings": {
    "app.session.new": "ctrl+n",
    "tui.input.newLine": ["ctrl+j"],
    "app.thinking.toggle": []
  }
}
```

- `theme`：内置主题名，默认 `gradient-classic`；`/setting` 中的「主题」会保存到这里。
- `sidebarPosition`：`left`（默认）或 `right`；其他值启动时提示并使用左侧。`/setting` 中的「侧栏位置」会保存到这里。
- `dashboard`：有序组件列表；未列出的已知组件按默认顺序追加。`dashboardWelcome` 设置欢迎语，`""` 隐藏。也可在 `/setting` 中选择「Dashboard」修改。
- `language`：界面语言，`en` 或 `zh`；`/setting` 会保存到这里。未设置或取值无效时按客户端的 locale 判断：依次取 `LC_ALL`、`LC_MESSAGES`、`LANG` 中第一个非空值，语言部分为 `zh`（如 `zh_CN.UTF-8`）时用中文，否则用英文；都未设置时用英文。语言只影响 Mogu 客户端自身的界面文字；你的消息、模型回复、工具输出、会话与项目名、daemon 或 Pi 扩展发来的通知（daemon 带 `code` 发送的已知事实除外，如自动命名、上下文压缩、敏感文件隐藏和 Worker/Codex 设置，其措辞随语言切换，名称、路径和原因仍原样显示），以及 Pi 自身的命令说明都原样显示。
- `linkClick`：点击消息中的文件或链接时的行为，`open`（默认）或 `copy`；其他取值会在启动时提示并按 `open` 处理。`/setting` 会保存到这里。
- `messageStyle`：消息列表样式，`style1`（消息带边框；展开的工具结果不再套框，改为调用行下方的暗色树形引导线（每行 `│`，最后一行 `└`））、`style2`（默认；极简无边框，用户消息与工具结果带随主题生成的柔和底色）或 `style3`（用户消息使用侧栏选中会话的底色，助手回复不铺底色；左侧标记表示归属：Agent 回复在内容栏左侧，你的消息在右对齐气泡左侧；展开的工具结果与 `style1` 一样使用暗色 `│`/`└` 引导线）；其他取值会在启动时提示并按 `style2` 处理。`/setting` 会保存到这里。各样式下消息区与输入框共用居中的内容栏：主窗格不超过 110 列时占满，更宽时为 110 列加超出宽度的 80%，最多 180 列。
- `keybindings`：动作名 → 一个键或键列表，空列表表示解绑。动作名与默认值见 [internal/tui/config/defaults.json](../internal/tui/config/defaults.json)。

保存某一项时保留文件中的其他项。

## 故障恢复与维护

### 消息结束后仍提示写入被阻止怎么办

按会话 ID 重开会话，在同一 daemon 查询原操作或创建 ID。**结果不明时不要重发，也不要换新 ID 再试**。ACK 不代表完成。浏览器中的**确认知悉不确定结果 → 确认结束等待**只会结束等待，不证明未送达，也不解锁写入或继续队列。待决提示可能在可写前就已消失。

浏览器查不到回执时，可用**取回输入，不发送**将本地副本放回草稿。再次发送前，请在原生历史中核对是否已送达。图片仅在当前页面保留。

写者退出后，daemon 若能保持会话空闲并重读原生历史，可解除已确认发送的写入屏障。只有旧版混合会话需要核验活动段及交接前缀。Pi 核对活动分支上距叶最近的用户消息时间是否达到本次发送的下界，以及终态回复是否不早于该消息；标为中断可能只是缺少该时段的证据，不代表输入未执行。Codex 核对已记录的 turn ID，找不到该轮不能结算已接受的发送。历史不可读（包括恢复核验时 Pi 文件超过 512 MiB 或单条 JSONL 记录超过 256 MiB）、身份改变、未决交接或创建围栏仍可阻止写入。Mogu 不使用跨进程写者标记：`mogud` 崩溃后，重启的 daemon 无法检测上次启动、可能仍在运行的 Pi 或 Codex 进程。重新发送前请先确认这些进程已经退出。旧版本留在 `~/.config/mogu/locks` 的文件会被忽略，既不阻止写入，也无需清理。

已绑定的会话在后台查询旧回执；是否可写看 daemon 当前状态和本次提交应答，不以本地旧回执为准。重新订阅会替换待决列表。已暂停的队列须显式继续或撤销；若可写且队列为空，可直接发新消息。TUI 按已选路由发送纯文本不依赖本地模型列表。

对于路由发送，登记前的明确拒绝（如 `history_checkpoint_unverified`）、派发前撤销或明确未写入的失败回执（如 `source_tail_unverified`），均可让客户端归还正文和仍在内存中的附件。两端都不自动重发。浏览器遇到修订号缺口且重订阅失败时，点击**重新同步**。

TUI 只在明确未写入时才自动把输入放回编辑框。回执为 `unknown`、发送后在确认接受前断线、提交被 `reconciliation_required` 拒绝，或失败原因无法识别时，正文与附件按 ID 单独保留在当前标签的内存中，不并入正在编辑的草稿。用 `/recover-input [ID]` 取回，不会发送。**再次发送前先核对是否已送达。**

### Pi 会话过大或历史显示不全

`mogud` 支持 256 MiB 的 Pi 会话文件，这不是文件总大小的硬上限。严格读取时，每条 JSONL 记录最多 256 MiB。列表和活动统计可能跳过超过 64 MiB 的行。

Pi 的 stdout 每行最多 272 MiB。遇到超限行，`mogud` 会丢弃该行，读到换行后继续处理后续消息。若能识别出超限的是 `get_entries` 响应，已有显示和后续实时事件仍会保留，但历史可能不完整。当前 Pi 进程不再为刷新显示反复请求完整历史；下次启动 Pi 时重试。

分叉和恢复写入仍需要完整证据。**结果不明时不要重发。** 若磁盘上的单条记录超限，请保留原文件，另开会话并手动带入必要摘要，不要截断 JSONL。

### 停写、备份与恢复

索引保存会话归属、名称、路径和操作收据，对话正文由 Pi 和 Codex 保存。**备份时要确保两者对应同一时间点。**

1. 停止发送新消息，等待现有任务结束，记下仍未决的操作 ID。停止 daemon，确认写入进程已退出。备份期间不要让其他客户端或原生 CLI 写入。
2. 将**整个状态目录**复制到私有位置，保留原有权限。一起保存 `sessions/index.sqlite`、配套日志文件、配置和设备状态。另行备份 Pi 与 Codex 原生历史。所有备份都应像凭据一样妥善保管。
3. 恢复时保留原目录，另建私有目录（`0700`），在其中恢复完整的停机备份。如果使用升级前的独立快照，将其复制为 `sessions/index.sqlite`（`0600`），不要混入其他数据库的日志文件。不要用临时文件 `.backup-v*` 恢复，也不要单独复制运行中的数据库主文件。
4. 用兼容的 daemon 和配套的原生历史在隔离环境中核对会话 ID、对话记录和操作收据，确认无误后再开放写入。

- 仅停用某个后端：保留当前二进制和索引，将该实例设为 `enabled:false`，改选启用的 `defaultBackend` 或省略该项，重启。旧版混合会话中的分段即使不可用，仍属于原会话；不得把其 Pi 成员当成独立历史重新开放。Mogu 不对单独运行的 `pi`、`codex` 加会话锁。
- 只更改实例 ID 时，经核验的单成员会话仍可能按原会话 ID 只读打开；发送前重新选路由，原选择不迁移。
- 索引使用 schema 8。升级受支持的旧库前，daemon 会保存一致快照 `sessions/backup-v<version>-*.sqlite`。回退时需另行恢复兼容的升级前备份。若索引缺失但备份、临时快照或日志文件仍在，daemon 会拒绝新建空库。
- 索引损坏、格式不明或版本超前：保留现场，不删除、不原地降级、更不能用空库替换。另建私有目录恢复备份。索引丢失后即使能重新扫描原生历史，也恢复不了原会话 ID、分段顺序、覆盖范围、别名、收据和防重围栏。
- 旧 Pi-only 二进制拒绝新字段，也无法保护混合归属。恢复已知旧配置、另建独立状态目录后，只准访问经核验的**纯 Pi 副本**；即便只是浏览也不要把混合成员所在 agent 目录交给旧版。恢复新版时先停旧副本，放回兼容二进制，再恢复配套状态、配置与可信原生路径。**先只读核验**会话 ID、缺段、有序历史和操作收据，之后才开放写入。见[离线回滚演练脚本](../tests/multi-backend/rollback.sh)。

## 协议概览

每条连接都先检查 `daemon.info.features`，按支持情况协商 `logicalSessionsV1` 和 `modelRoutesV1`。daemon 声明 `nativeHandoff` 时可在标签内暂存路由。下一轮选择、当前写者、排队输入和操作回执的区别见[路由提交](protocol.zh-CN.md#路由提交)。

跨实例发送时，Mogu 仅在复制的历史中自动遮住常见凭据值。例如，“请检查密码输入框”保持原样，`密码：示例值` 变成 `密码：[redacted]`。若已识别出凭据格式却无法安全分离其值，可能遮住整条历史消息。脱敏不会阻止发送或弹出提示。源会话和本次输入保持原样。规则无法识别所有秘密，请只向可信的后端发送。

[协议指南](protocol.zh-CN.md)说明版本 1 的使用流程。字段以源码中的[核心定义](../internal/proto/proto.go)、[路由和收据](../internal/proto/routes.go)与[展示数据](../internal/view/)为准。

- 每个客户端一条 WebSocket：`GET /ws`，每帧一条 JSON 消息，TCP 上装在加密的二进制记录中，私有 socket 上为文本帧；认证见上文（配对见 [internal/proto/pairing.go](../internal/proto/pairing.go)）。
- 帧：请求 `{"id":N,"method":"...","params":{...}}`；响应 `{"id":N,"result":...}` 或 `{"id":N,"error":{"code":"...","message":"..."}}`；事件 `{"event":"...","data":...}`。每个请求恰好一个响应；接收方忽略未知字段与未知事件。
- 订阅会话（`session.subscribe`）得到 `Snapshot`（默认完整；请求字节预算且 daemon 支持时只返回最近条目），之后是 `Revision` 连续的 `session.patch`。发给同一连接的帧全序，快照响应先于其后的补丁。客户端用 `proto.Snapshot.Apply` 应用补丁；返回 `ErrResync`（修订号缺口或条目不符）时重新订阅。处理不过来的慢连接会被断开，重连后重新订阅即可。
- [错误码](protocol.zh-CN.md#错误)包括 `bad_request`、`conflict`、`unknown_method`、`not_found`、`busy`、`read_only`、`backend`、`unknown`、`internal`、`shutting_down` 和 `unavailable`。句柄被回收时，协商后按 `logicalId` 重开，仅兼容的纯 Pi 会话可回退到 `file`。**遇到 `unknown` 绝不自动重发。**

| 类别 | 方法 |
| --- | --- |
| daemon | `daemon.info`、`daemon.shutdown` |
| 会话列表（`sessions.list` 可按 `logicalIds` 批量查标题） | `sessions.live`（运行中的会话）、`sessions.list`、`sessions.dirs`、`sessions.rename`、`sessions.delete` |
| 项目 | `projects.list`、`projects.add`、`projects.use`、`projects.rename`、`projects.pin`、`projects.delete` |
| 无需 Pi | `models.preview`、`fs.dirs`、`fs.files`（`fuzzy:true` 启用子序列匹配）、`fs.git`（`withLines:true` 额外返回工作区行数） |
| 原生 Codex 速度 | `routes[].speeds`、`session.submit.speed` |
| [Codex 审批](protocol.zh-CN.md#5-回答对话框) | `session.dialog` 仅在对话框声明 `trustDirectory` 路径时可选择 `trustDirectory:true` |
| Pi Fastmode | `fast.get`、`fast.set`（daemon 期望档位；会话实际档位见 `SessionMeta.fast`） |
| Dashboard | `dashboard.subscribe`（立即返回当前完整统计快照；`passive:true` 接收相同快照及插件卡片，但不触发历史扫描）、`dashboard.unsubscribe`；每条连接独立，与会话无关，可重复调用 |
| Lua 插件（`pluginsV1`） | `daemon.info.pluginCommands`、`plugins.run`（结果只返回发起者）、`Dashboard.pluginCards`、`daemon.info.pluginSidebar`、`daemon.info.planPlacement` |
| 重载 | `daemon.reload`（无参数；daemon 重读自己的 `mogud.json` 和插件，返回当前运行的插件和逐项错误） |
| 套餐额度 | `usage.plans`（daemon 主机的额度列表，无需会话） |
| 原生历史（需协商） | `client.enableFeatures`、`sessions.list`、`sessions.dirs`、`session.open`、`sessions.rename`、`sessions.delete`、`sessions.hide`、`sessions.restore`。见[按 ID 重开](protocol.zh-CN.md#能力协商)和[跨实例发送](protocol.zh-CN.md#交接摘要)。 |
| 路由输入与恢复（需协商） | `session.selectRoute`、`session.submit`、`session.cancelPending`、`session.resumePending`、`operations.get`、`operations.acknowledge`，另见[排队输入预览](protocol.zh-CN.md#路由提交) |
| 历史分页与延迟加载 | `session.history`、`session.itemChunk`。在 `session.subscribe` 中指定字节预算，可加 `lazyToolDetails`，展开工具时再读取原文。见[历史分页](protocol.zh-CN.md#3-订阅并跟随) |
| 会话句柄 | `session.new`、`session.open`、`session.close`、`session.subscribe`、`session.unsubscribe` |
| 会话操作 | `session.prompt`、`session.abort`、`session.dequeue`、`session.compact`、`session.models`、`session.setModel`、`session.thinkingLevels`、`session.setThinking`、`session.commands`、`session.dialog`、`session.workerTranscript`、[`session.fork`（Pi 和 Codex）](#从此轮分叉) |

协商 routes 后，TUI 在 `session.abort` 中带上已显示的写者代次（若有）和正在运行的操作 ID（若能唯一确定）。强制 `session.close` 也可指定代次。若不再匹配，不停止任何内容；TUI 仅提示，不重试，也不改动队列或草稿。

| 事件 | 发送对象 | 说明 |
| --- | --- | --- |
| `sessions.live` | 所有连接 | 运行中会话列表（整体替换），进行中的运行带可选的 `workingStartedAt` |
| `sessions.changed` | 所有连接 | 磁盘上的历史有变化，重新 `sessions.list` |
| `projects.changed` | 所有连接 | 项目列表（整体替换） |
| `fast.changed` | 所有连接 | Pi Fastmode 期望档位及可选值 |
| `dashboard.changed` | Dashboard 订阅者 | 完整替换快照，不是增量。订阅响应先于后续事件。`revision` 只在同一 daemon 生命周期内比较；重连后应重新订阅 |
| `usage.changed` | 所有连接 | 套餐额度列表（整体替换） |
| `plugins.commandsChanged` | 所有连接 | 重载后的插件命令名（整体替换） |
| `plugins.sidebarChanged` | 所有连接，无需订阅 | 插件侧栏条目（整体替换；`[]` 表示清空） |
| `plugins.planChanged` | 所有连接，无需订阅 | 插件设置的计划位置（启用计划；`""` 表示不显示计划） |
| `session.operationChanged` | 已协商的会话订阅者 | 操作状态更新 |
| `session.patch` | 订阅者 | 会话增量 |
| `session.notify` | 订阅者 | 扩展通知；已知事实附带可选的 `code`/`params` |
| `session.editor` | 订阅者 | 扩展设置输入框文本 |
| `session.closed` | 订阅者 | 句柄已不存在（会话被删除，或无对话的会话已停止） |

## 开发与测试

完整的 Go 和 Web 检查、模拟 Pi 与 Codex 进程及可运行的 PTY 示例见[贡献指南](../CONTRIBUTING.zh-CN.md#隔离测试)。测试前在独立的 Bash 中加载 [tests/e2e-env.sh](../tests/e2e-env.sh)，确认 `HOME`、`MOGU_STATE_DIR`、`PI_CODING_AGENT_DIR` 和 `CODEX_HOME` 均指向沙箱。不要使用个人会话和凭据。

## 已知限制

- 生产驱动为 Pi 和 Codex App Server。Linux 测试使用模拟原生进程；真实 Codex CLI 只验证离线初始化，未验证模型推理。
- 尚未实现：内嵌终端、TUI 点击查看大图、插件工具卡片、状态栏插槽、可点击的插件侧栏条目。Lua 插件仍在试用，API 可能变化。
- 没有内置 TLS。WebSocket 已加密，但用明文 `http://` 提供 WebUI 依赖[可信网络](#私网直连明文-ws)；否则请使用 SSH 隧道或 HTTPS/WSS 反向代理。传输加密未经独立审计。
- 套餐额度依赖非公开接口，可能失效。

## 许可与来源

MIT 许可，见 [LICENSE](../LICENSE)（保留原版权声明）。部分代码改编自同为 MIT 许可的 pi-goui，其版权声明保留在 `LICENSE` 中，对应源文件注释注明了出处。
