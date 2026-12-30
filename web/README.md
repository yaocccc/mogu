# Mogu Web

## 简体中文

[文档](../README.md#文档) · [会话与交互](#会话与交互) · [Android](#构建-android-apk) · [开发与验证](#开发与验证) · [English](#english)

### 启动与配对

**用浏览器继续电脑上的任务，不用再装后端。** 保持电脑上的 `mogud` 运行。连接后用 `/resume` 找到原会话，或用 `/new` 和 `/model` 开始新任务。[观看演示](../README.md#demo)

| 从哪里打开 | 怎么连 |
| --- | --- |
| 同一台电脑 | 按[快速开始](../README.md#构建与运行)构建并启动服务，打开终端显示的 Web 地址。纯 Go 的 `go install` 版本不含网页 |
| 手机或另一台电脑 | 先在电脑上[设置可达的地址](../docs/configuration.zh-CN.md#配对与远程访问)，再[配对浏览器](#配对浏览器)。手机上的 `127.0.0.1` 不是电脑 |
| 独立网页 | [单独构建或启动开发服务器](#开发与验证)，即使在本机也要配对 |

**共享机器请注意：** 内嵌网页默认对回环地址免配对，其他本机用户或端口转发使用者也可能操作。要强制配对，设置 `"localWebAutoConnect": false` 并重启服务。配对设备可以用服务账号的权限运行工具。

#### 配对浏览器

1. 在服务主机运行 `bin/mogud --pair`。使用内嵌 Web 时，可以直接用手机相机扫二维码打开链接。
2. 独立网页或手动添加时，选「添加 daemon」，扫码或粘贴链接，也可填写地址、43 位 PIN 和设备名。**提交前核对目标地址。**
3. 确认两端 6 位校验码相同后，才在主机按 `y`。网页里的「移除」只忘记本机记录。丢失设备请在[主机上撤销](../docs/configuration.zh-CN.md#私网直连)。

页内扫码需要 HTTPS 或回环页面、相机权限和浏览器 `BarcodeDetector`。识别只在本机进行，读码或关闭即停摄像头。没有此选项时改用系统相机或粘贴链接。

<details>
<summary>网页来源、凭据与连接失败</summary>

- [Noise 加密](../docs/protocol.zh-CN.md#传输加密)不保护 HTTP 下发的网页。跨不可信网络用可信的 HTTPS 页面和 `wss://` 代理。HTTPS 页面只对 `localhost` 和回环 IP 允许 `ws://`（如 [SSH 隧道](../docs/configuration.zh-CN.md#ssh-隧道)）。仅在可信局域网或本机隧道中使用 HTTP。
- 网页在连接前移除配对查询参数和片段，不接收主 token。凭据按服务地址保存在同源 `localStorage`，受阻时提示并退回当前标签页的 `sessionStorage`。改地址要重新配对。
- 连接失败不会删除凭据。`4401` 只提示被拒，未认证的 `/healthz` 只检查 HTTP 可达性。页面 CSP 禁止内联脚本、远程图片和远程字体。

</details>

#### 构建 Android APK

试验性 Android 应用只包含 Web 客户端，不含 `mogud`，需要 Android 8 及以上系统和更新版 Android System WebView。也可以跳过安装，直接用手机浏览器。

<details>
<summary>构建与安装 APK</summary>

准备 [Web 工具链](../docs/testing.zh-CN.md#web-测试与-e2e)、JDK 21（`JAVA_HOME`）和 Android SDK（`ANDROID_HOME`，含 Platform 35 与 Build Tools 35.0.0），在仓库根目录执行：

```sh
make apk
adb install -r bin/mogu-android.apk
```

首次构建会下载 Gradle 和依赖。Vite 直接输出到 `web/android/app/src/main/assets/public/`，不改动 `web/dist/`；Gradle 直接打包 Capacitor，无需额外 CLI 或 `cap sync`。Web 更新后重新打包。应用禁用系统备份（`allowBackup="false"`）和 WebView 调试。APK 不可调试，以本机 Android 调试密钥签名，仅供个人侧载，保留密钥用于覆盖升级。

</details>

- **连接电脑：** 按上方步骤[配对](#配对浏览器)，在 App 内选「扫码配对」（需相机权限，本机离线解码）、粘贴链接或输入地址和 PIN。凭据按服务保存在手机上。仅回环或私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`）可用 `ws://`，仍经 Noise 加密。
- **切换应用：** 系统返回键先关菜单、弹窗、侧栏或面板，否则最小化应用，不中止任务。支持全面屏和软键盘避让。回到前台会检查连接，不提供后台保活或系统推送。

### 会话与交互

**手机上左右滑动可以开合侧栏，轻触顶栏会话标题打开菜单。** 长按会话、项目或待办条目可打开操作菜单，电脑上用右键或 `Shift+F10`。通用操作见[使用指南](../docs/guide.zh-CN.md)。

| 想做什么 | 在哪里操作 |
| --- | --- |
| 换主机 | 侧栏左上角、顶栏「切换服务…」或 `/daemon [name]`。刷新后重连上次成功且凭据有效的服务 |
| 换项目或工作树 | 用侧栏分组按钮按状态或项目查看。在「新会话」点路径下的「主工作区」或工作树名，搜索或[新建工作树](../docs/guide.zh-CN.md#新会话的工作树) |
| 换模型或交接 | 点模型名或按 `Ctrl+L` 打开[模型面板](../docs/guide.zh-CN.md#模型面板)。`Space` 应用，`Enter` 应用并关闭，`Esc` 关闭。跨后端用顶栏的「交接到其他后端…」或 `/handoff` |
| 添加文件和图片 | 输入 `@` 补全项目文件。粘贴、拖放或附加 PNG/JPEG/GIF/WebP 图片，合计最多 8 MiB，仅存内存 |
| 浏览历史 | 上滚加载旧消息，点「最新」回到底部。订阅失败点「重新同步」。工具预览截断时点开详情，代码块可直接复制 |
| 回答问题 | 在对话底部处理[审批和问卷](../docs/guide.zh-CN.md#问卷与对话框)。在侧栏点「应答子任务」或「子任务待应答」直达子会话 |
| 查看进度 | 顶栏显示上下文用量、Git 分支和增删行数。点摘要按钮查看子任务和插件摘要。侧栏可打开[共享待办](../docs/plugins.zh-CN.md#共享待办-todo)。点 [Worker](../docs/tool-views.zh-CN.md#worker-与内置模板) 卡片看详情，`Esc` 或「返回」退出 |
| 恢复归档 | `/resume` →「已归档」，点会话恢复并打开，或用 **⋯** 只恢复 |
| 调整布局 | 宽屏拖动侧栏和详情面板边缘，或聚焦分隔线按 `←`/`→`。双击或按 `Enter` 重置 |

**「清空」会永久删除所有项目中支持批量删除的归档会话，包括筛选范围外的条目。** 单独删除父会话还会删除直属子会话和确认框列出的独占工作树。父会话自己的「删除工作树」默认不勾选。工作树中的未提交修改和未跟踪文件无法恢复。[删除前核对范围](../docs/guide.zh-CN.md#归档和删除)

`/setting` 的「外观」「侧栏」和插件卡片显隐只影响当前浏览器。「连接」显示版本、协议和连接状态。套餐额度、后端工具、子会话配置与插件开关由[所有客户端共享](../docs/configuration.zh-CN.md#改哪里何时生效)。

<details>
<summary>后台任务与多台主机</summary>

在编辑服务时开启[启动时关注活跃会话](../docs/configuration.zh-CN.md#启动时关注)，即可按主机查看进度。默认关闭，需持久配对，和终端偏好独立。浏览器最多自动订阅 8 个后台任务，其他任务先显示实时摘要，选中时再订阅。普通空闲订阅在 5 分钟后或名额紧张时自动释放，不会停止任务。单纯查看历史不启动会话进程。服务重启后网页会退避重连，按 `logicalId` 重开当前对话。

</details>

#### Web 命令

输入 `/` 补全。内置命令优先于插件，插件优先于后端原生命令。重名时用 `/<id>.<cmd>`，也可以用 `/plugin:<id>.<cmd>` 直接指定插件。

| 分组 | 命令 |
| --- | --- |
| 会话 | `/new`、`/resume`、`/name [name]`、`/fork`、`/handoff`、`/archive`、`/delete` |
| 运行与模型 | `/model`（`Ctrl+L`）、`/compact [instructions]`、`/abort` |
| 工作区与服务 | `/project`、`/daemon [name]`、`/reload` |
| 客户端 | `/setting`、`/setting delegates`、`/help` |

#### 预览助手回复中的文件

在当前已订阅、就绪且非只读的会话中，助手回复里的 Markdown 链接、图片引用、行内代码路径与简单纯文本路径会自动显示预览按钮（用户消息、思考、工具输出与代码块除外；外链行为不变）。

点击后 Web 才经 `fs.preview` 向 `mogud` 请求，浏览器不直接读取宿主文件。支持绝对路径或相对会话工作目录的路径（含 `../` 和隐藏目录）。已认证且订阅了会话的客户端可预览**任意目录**中 `mogud` 运行用户可读的受支持文件（包括其他项目）。不支持符号链接或有多个硬链接的文件。

上限：PNG/JPEG/GIF/WebP **8 MiB**；SVG（仅按图片解码）与 HTML（`.htm`/`.html`，经净化并在无脚本、无联网、无邻近文件的沙箱中静态预览，建议内联样式并嵌入图片）**1 MiB**。详见[协议限制与错误](../docs/protocol.zh-CN.md#助手回复中的文件预览)。

#### 与终端客户端的差异

| 操作 | Web 行为 |
| --- | --- |
| 发送或换行 | 在「设置 → 外观 → 回车行为」设定（默认电脑发送，触屏手机含横屏换行；不影响「发送」按钮）。`Shift+Enter` 或 `Ctrl+J` 换行，输入法组字不提交。 |
| 发送与恢复 | 点击「发送」清空输入框；[恢复草稿](../docs/guide.zh-CN.md#发送消息)可能覆盖原标签页中的新输入。送达不明时先[核对回执与原生历史](../docs/configuration.zh-CN.md#故障恢复)，不要直接重发。 |
| 停止与回溯 | `Esc` 优先关闭浮层、补全、抽屉或详情面板，在输入框无浮层时停止运行；空输入框 `↑`/`↓` 回溯本会话已发消息（编辑后恢复光标移动）。浏览器保留部分 `Ctrl` 快捷键，因此以界面按钮与斜杠命令替代终端键位（`/help` 查看全部按键）。 |
| 切换视图 | 选择侧栏会话或「新会话」；切换保留草稿且不停止运行中的任务。 |
| 复制与链接 | 使用浏览器原生选区、剪贴板与滚动条；外链新标签打开，受支持文件[页内预览](#预览助手回复中的文件)。不支持 OSC 52 或 `$EDITOR`。 |

### 开发与验证

Web 用 Vue 3、Tailwind CSS v4、TypeScript 和 Vite 构建。它只通过[公开协议](../docs/protocol.zh-CN.md)访问已运行的 `mogud`，不直接读主机文件或启动后端。

**独立运行：** 安装 [Node.js 和 npm](../docs/testing.zh-CN.md#web-测试与-e2e)，在 `web/` 执行：

```sh
npm ci
npm run dev
```

打开 Vite 打印的地址（默认 `http://127.0.0.1:5174/`），按上方步骤[配对](#配对浏览器)。静态部署运行 `npm run build`，只托管 `dist/`（本机可用 `npm run preview` 预览）。无需在构建时填写服务地址，可与 `mogud` 分端口或分机部署。升级服务时同步重建网页。

**验证：** 在 `web/` 按需运行：

```sh
npm test                           # Vitest 单元测试
npm run typecheck                  # 仅类型检查（跑 build 时可跳过）
npm run build                      # 类型检查并构建
npm run e2e                        # 全部浏览器 E2E
MOGU_E2E_SHOTS=0 npm run e2e       # 关闭 PNG 截图
npm run e2e -- e2e/smoke.spec.mjs  # 运行指定用例
MOGU_E2E_JOBS=1 npm run e2e        # 全套串行
bash scripts/e2e.sh --routes       # 仅双后端路由用例
```

- **内嵌资源与缓存：** 在仓库根目录运行 `make web && go test -tags web ./web` 验证内嵌响应。`mogud` 只内嵌带内容哈希 JS 和 CSS 的 `.gz` 版本，向支持 gzip 的浏览器直发压缩字节，其余客户端按需首次解压后复用；哈希资源可缓存一年（`immutable`），首页返回 `no-cache` 以发现新文件名，并附加 `X-Frame-Options: DENY` 与 `X-Content-Type-Options: nosniff`。独立部署的 `dist/` 保留原文件，压缩和缓存策略由静态服务器控制。
- **E2E：** 日常用仓库根目录的 `make test` 或指定用例。浏览器测试由 [e2e.sh](scripts/e2e.sh) 与 [e2e-schedule.sh](scripts/e2e-schedule.sh) 在隔离沙箱中调度，只用假后端。浏览器路径、并发与失败日志见 [Web 测试与 E2E](../docs/testing.zh-CN.md#web-测试与-e2e)。
- **边界与协议同步：** 保持各功能目录独立，复用公共 UI 与翻译工具，渲染前净化 agent 输出。协议改动按[协议同步流程](../CONTRIBUTING.zh-CN.md#架构与边界)运行 `go generate ./internal/proto` 并更新 [RPC 与事件映射](src/protocol/types.ts)。契约与边界守卫见 [Web 测试与 E2E](../docs/testing.zh-CN.md#web-测试与-e2e)。

#### 设计令牌

使用 [`src/styles/theme.css`](src/styles/theme.css) 的 Tailwind 语义工具类而非硬编码颜色：`bg-bg`（页底）、`bg-panel`/`bg-surface`/`bg-elevated`（层级）、`border-line`/`text-fg`/`text-muted`（边线与文字）、`text-accent`/`bg-accent` + `text-on-accent`（链接与主按钮）、`bg-user`（用户消息）、`bg-selected` + `text-selected-fg`（选中行）、`text-danger`/`text-warning`/`text-success`（状态）、`text-task-check`（已完成待办绿勾）以及 `bg-code` + `font-mono`（代码）。[`src/styles/palettes.ts`](src/styles/palettes.ts) 提供各主题色值：`data-theme` 存用户偏好，`data-palette` 决定实际生效色板（含单个预览）。

---

## English

[Documentation](../README.en.md#documentation) · [Sessions](#sessions-and-controls) · [Android](#android-apk) · [Develop](#develop) · [简体中文](#简体中文)

### Use

**Pick up a task in your browser without installing another backend.** Leave `mogud` running on the computer. Once connected, use `/resume` to find your session or `/new` and `/model` to start a task. [Watch the demo](../README.en.md#demo)

| Open from | How to connect |
| --- | --- |
| Same computer | [Build and start the service](../README.en.md#build-and-run), then open the printed Web address. A Go-only `go install` build doesn't include Web |
| Phone or another computer | First [configure a reachable address](../docs/configuration.md#pairing-and-remote-access) on the host, then [pair the browser](#pair-a-browser). Your phone's `127.0.0.1` isn't your computer |
| Standalone page | [Build separately or start the dev server](#develop). Pairing is required even locally |

**Shared machine?** Embedded Web skips pairing on loopback by default. Other local users and people using port forwarding may also have access. To require pairing, set `"localWebAutoConnect": false` and restart the service. Paired devices can run tools with the service user's permissions.

#### Pair a browser

1. On the service host, run `bin/mogud --pair`. With embedded Web, scanning the QR code with your phone's camera opens the link.
2. For a standalone page or manual setup, choose **Add daemon**, then scan or paste the link, or enter the address, 43-character PIN, and device name. **Check the target address before submitting.**
3. Press `y` on the host only if both six-digit check codes match. **Remove** forgets only the local record. For a lost device, [revoke access on the host](../docs/configuration.md#private-network).

In-page scanning requires HTTPS or loopback, camera permission, and browser `BarcodeDetector` support. Decoding stays on the device. Scanning stops when the code is read or the scanner closes. If unavailable, use the system camera or paste a link.

<details>
<summary>Page origin, credentials, and failed connections</summary>

- [Noise encryption](../docs/protocol.md#transport-encryption) doesn't protect a page delivered over HTTP. On untrusted networks, use a trusted HTTPS page and `wss://` proxy. HTTPS pages allow `ws://` only for `localhost` or loopback IPs (e.g. an [SSH tunnel](../docs/configuration.md#ssh-tunnel)). Use HTTP only on trusted LANs or local tunnels.
- The page strips pairing parameters and fragments before connecting and doesn't accept the master token. Credentials are stored by service address in same-origin `localStorage`, with a warning and tab-only `sessionStorage` fallback if blocked. Pair again for a different address.
- Failed connections don't clear credentials. `4401` only reports rejection. Unauthenticated `/healthz` only tests HTTP reachability. The page CSP blocks inline scripts, remote images, and remote fonts.

</details>

#### Android APK

The experimental Android app contains the Web client only, not `mogud`. It requires Android 8 or later and an up-to-date Android System WebView. You can also skip installation and use your phone's browser.

<details>
<summary>Build and install the APK</summary>

Install the [Web toolchain](../docs/testing.md#web-tests-and-e2e), JDK 21 (`JAVA_HOME`), and Android SDK (`ANDROID_HOME` with Platform 35 and Build Tools 35.0.0). Run from the repository root:

```sh
make apk
adb install -r bin/mogu-android.apk
```

The first build downloads Gradle and dependencies. Vite writes to `web/android/app/src/main/assets/public/` without touching `web/dist/`. Gradle bundles Capacitor directly. No extra CLI or `cap sync` is needed. Rebuild when Web changes. System backup (`allowBackup="false"`) and WebView debugging are disabled. The non-debuggable APK is signed with your local Android debug key for personal sideloading only. Keep the key for upgrades.

</details>

- **Connect to the computer:** Follow the [pairing steps](#pair-a-browser) above. In the app, choose **Scan QR code** (camera permission, offline decoding), paste a link, or enter the address and PIN. Credentials stay on the phone per service. Only loopback and literal private IPv4 addresses (`10/8`, `172.16/12`, `192.168/16`) can use `ws://`, still encrypted with Noise.
- **Switch apps:** System Back closes menus, dialogs, the sidebar, or panels before minimizing the app. It doesn't interrupt tasks. The app handles screen insets and the soft keyboard and checks connectivity on return. No background keep-alive or system push.

### Sessions and controls

**On a phone, swipe sideways to toggle the sidebar and tap the session title for its menu.** Long-press a session, project, or Todo item for actions. On desktop, right-click or press `Shift+F10`. For shared actions see the [user guide](../docs/guide.md).

| Task | Controls |
| --- | --- |
| Switch hosts | Use the top-left switcher, **Switch daemon…** in the header, or `/daemon [name]`. Reloading reconnects to the last successful service with a valid credential |
| Change project or worktree | Group by status or project in the sidebar. In **New session**, click **Main workspace** or the worktree name under the path to search or [create a worktree](../docs/guide.md#worktrees-for-new-sessions) |
| Change model or hand off | Click the model name or press `Ctrl+L` for the [model picker](../docs/guide.md#model-picker). `Space` applies, `Enter` applies and closes, `Esc` closes. To switch backends, use **Handoff to backend…** in the header or `/handoff` |
| Add files and images | Type `@` for project files. Paste, drop, or attach PNG/JPEG/GIF/WebP images (8 MiB total, memory only) |
| Read history | Scroll up for older messages or choose **Latest** to jump to the bottom. Choose **Retry sync** if subscription fails. Open tool details for truncated previews. Copy code directly from blocks |
| Answer questions | Handle [approvals and questionnaires](../docs/guide.md#questionnaires-and-dialogs) below the chat. Use **Answer subtask** or **Subtask waiting** in the sidebar to reach a child |
| Check progress | The header shows context usage, Git branch, and line changes. Open summaries for subtasks and plugins. Open [Todo](../docs/plugins.md#shared-todo-list) in the sidebar. Select a [Worker](../docs/tool-views.md#worker-and-built-in-templates) card for details; `Esc` or **Back** exits |
| Restore an archive | In `/resume` → **Archived**, select a session to restore and open it, or use **⋯** to restore only |
| Resize panels | On wide screens, drag the sidebar or details pane edge, or focus the separator and use `←`/`→`. Double-click or press `Enter` to reset |

**Clear permanently deletes eligible archived sessions across all projects, even outside your filter.** Deleting a parent individually also removes direct children and exclusive worktrees listed in the confirmation. **Delete worktree** for the parent itself defaults to off. Uncommitted changes and untracked files in removed worktrees are lost. [Check scope before deleting](../docs/guide.md#archiving-and-deletion)

In `/setting`, **Appearance**, **Sidebar**, and plugin card visibility affect only this browser. **Connection** shows version, protocol, and connection status. Plan quota, backend tools, subagent profiles, and plugin switches are [shared across clients](../docs/configuration.md#where-and-when-settings-apply).

<details>
<summary>Background tasks and multiple hosts</summary>

When editing a service, enable [Follow active sessions on startup](../docs/configuration.md#follow-on-startup) to see progress by host. This is off by default, needs persistent pairing, and is independent of terminal preferences. The browser automatically subscribes to up to 8 background tasks. Others show live summaries until selected. Ordinary idle subscriptions expire after 5 minutes or sooner under pressure, without stopping tasks. Reading history alone doesn't start a session process. After a service restart, Web reconnects with backoff and reopens the current chat by `logicalId`.

</details>

#### Web commands

Type `/` for completion. Built-in commands take precedence over plugins, which take precedence over native backend commands. Use `/<id>.<cmd>` for conflicts or `/plugin:<id>.<cmd>` to target a plugin directly.

| Category | Commands |
| --- | --- |
| Session | `/new`, `/resume`, `/name [name]`, `/fork`, `/handoff`, `/archive`, `/delete` |
| Run & model | `/model` (`Ctrl+L`), `/compact [instructions]`, `/abort` |
| Workspace & service | `/project`, `/daemon [name]`, `/reload` |
| Client | `/setting`, `/setting delegates`, `/help` |

#### Preview files in assistant replies

Assistant replies in active, subscribed, ready, non-read-only sessions add preview buttons to Markdown links, image references, inline-code paths, and simple bare paths (user messages, thinking, tool output, and code blocks do not; external links behave normally).

Web calls `fs.preview` only on click and never reads the host directly. Use an absolute path or a path relative to the session working directory, including `../` and hidden directories. Authenticated clients with a session subscription can preview supported files the `mogud` user can read in **any directory**, including other projects. Symlinks and files with multiple hard links are not supported.

Limits: **8 MiB** for PNG/JPEG/GIF/WebP; **1 MiB** for SVG (decoded only as an image) and HTML (`.htm`/`.html`, sanitized static sandboxed preview with no scripts, network, or sibling files — inline styles and embed images). See [protocol limits and errors](../docs/protocol.md#assistant-file-previews).

#### Differences from the terminal client

| Task | Web behavior |
| --- | --- |
| Send or new line | Configured in **Settings → Appearance → Enter key** (defaults: Send on desktop, New line on touch phones including landscape; **Send** button unaffected). `Shift+Enter` or `Ctrl+J` adds a line; IME composition never submits. |
| Sending & recovery | **Send** clears the composer; [draft restoration](../docs/guide.md#sending-messages) can overwrite new input in the original tab. If delivery is uncertain, [check the receipt and native history](../docs/configuration.md#recovery) before resending. |
| Stop or recall | `Esc` closes an open layer, completion, drawer, or details pane first, or stops a run when in the composer. In an empty composer, `↑`/`↓` recalls sent session messages (editing resumes normal caret movement). Browsers reserve several `Ctrl` shortcuts, so UI buttons and slash commands replace terminal bindings (`/help` lists all keys). |
| Switch views | Select a sidebar row or **New session**; switching preserves drafts and does not stop running tasks. |
| Copy & links | Native browser selection, clipboard, and scrollbars; external links open in a new tab and supported files [open in preview](#preview-files-in-assistant-replies). No OSC 52 or `$EDITOR`. |

### Develop

Web uses Vue 3, Tailwind CSS v4, TypeScript, and Vite. It connects to a running `mogud` over the [public protocol](../docs/protocol.md). It never reads host files directly or starts backend processes.

**Run standalone:** Install [Node.js and npm](../docs/testing.md#web-tests-and-e2e), then run in `web/`:

```sh
npm ci
npm run dev
```

Open the URL Vite prints (normally `http://127.0.0.1:5174/`) and [pair the browser](#pair-a-browser). For static hosting, run `npm run build` and serve only `dist/` (locally, use `npm run preview`). No build-time service address is needed. The page and `mogud` can run on separate ports or machines. Rebuild Web when upgrading the service.

**Verify:** Run as needed in `web/`:

```sh
npm test                           # Vitest unit tests
npm run typecheck                  # Types only (skip if running build)
npm run build                      # Type check and build
npm run e2e                        # All browser E2E specs
MOGU_E2E_SHOTS=0 npm run e2e       # Same tests, no PNG screenshots
npm run e2e -- e2e/smoke.spec.mjs  # Selected spec file
MOGU_E2E_JOBS=1 npm run e2e        # All specs, serially
bash scripts/e2e.sh --routes       # Multi-backend routing spec only
```

- **Embedded assets and caching:** From the repository root, run `make web && go test -tags web ./web` to verify embedded responses. `mogud` embeds only the `.gz` files of content-hashed JS and CSS, streaming gzip directly to browsers that accept it and inflating once on demand for other clients. Hashed assets are cached for a year (`immutable`), `/` revalidates (`no-cache`) to pick up new filenames, and responses set `X-Frame-Options: DENY` and `X-Content-Type-Options: nosniff`. Standalone `dist/` retains the uncompressed originals so the static server controls compression and caching.
- **E2E:** For daily changes, run `make test` at the repository root or select a spec. [e2e.sh](scripts/e2e.sh) and [e2e-schedule.sh](scripts/e2e-schedule.sh) run browser tests in isolated sandboxes using fake backends only. See [Web tests and E2E](../docs/testing.md#web-tests-and-e2e) for browser paths, concurrency, and failure logs.
- **Boundaries and protocol sync:** Keep feature directories independent, reuse shared UI/i18n helpers, and sanitize agent output before rendering. Follow the [protocol update workflow](../CONTRIBUTING.md#architecture-and-boundaries) to run `go generate ./internal/proto` and update the [RPC and event maps](src/protocol/types.ts). See [Web tests and E2E](../docs/testing.md#web-tests-and-e2e) for contract and boundary guards.

#### Design tokens

Use the Tailwind semantic utilities in [`src/styles/theme.css`](src/styles/theme.css) instead of hard-coded colors: `bg-bg` (page), `bg-panel`/`bg-surface`/`bg-elevated` (layers), `border-line`/`text-fg`/`text-muted` (borders & text), `text-accent`/`bg-accent` + `text-on-accent` (links & primary actions), `bg-user` (user bubbles), `bg-selected` + `text-selected-fg` (selected rows), `text-danger`/`text-warning`/`text-success` (status), `text-task-check` (completed task checkbox), and `bg-code` + `font-mono` (code). [`src/styles/palettes.ts`](src/styles/palettes.ts) supplies per-theme values: `data-theme` stores the preference, and `data-palette` selects effective colors (including individual previews).
