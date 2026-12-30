# 配置、安全与运维

[English](configuration.md) · [文档导航](../README.zh-CN.md#文档) · [使用指南](guide.zh-CN.md) · [Lua 插件](plugins.zh-CN.md) · [协议](protocol.zh-CN.md)

本文汇总后端配置、daemon 与客户端启动参数、`mogud.json`、配对与远程访问、状态目录与安全边界、套餐额度、`systemd`、备份恢复、故障排查与兼容性要求。

## 选择后端

- **自动发现。** 当 `mogud.json` 省略 `backends` 时，`--auto-backends=true`（默认）启用 Pi，并在启动时从 daemon 的 `PATH` 查找 `codex` 和 `agy`。两者分别判断：可执行文件须解析为绝对路径，且存储目录已存在并通过归属检查。Codex 使用 `CODEX_HOME`（默认 `~/.codex`），Antigravity CLI 使用 `~/.gemini/antigravity-cli`。`mogud` 会扫描已启用实例的历史供已配对客户端浏览。自动发现不创建目录、不写配置、不代为登录。配置好 CLI 后需重启 `mogud`。传 `--auto-backends=false` 可关闭。
- **显式实例。** 先在 daemon 主机上配置各原生 CLI（Pi 用 `PI_CODING_AGENT_DIR`；Codex 用已有的私有 `CODEX_HOME` 或 `~/.codex`；Antigravity CLI 先完成 `agy login` 或配置 `GEMINI_API_KEY`，默认数据目录为 `~/.gemini/antigravity-cli`）。Antigravity CLI（`driver: "agy"`）仅支持 CLI 存储（将 `root` 指向桌面版目录 `~/.gemini/antigravity` 会被拒绝）。Mogu 不复制凭据、不代为登录，也不修改原生沙箱。显式配置 `backends` 会关闭自动发现，空数组 `[]` 禁用全部实例。可用 [`mogud init --dry-run`](#mogud-init) 预览配置，先备份 `<state-dir>/mogud.json` 再合并并重启 `mogud`。实例可选的 `root`（绝对目录）与 `bin`（命令名或可信绝对路径）用于覆盖默认位置；不要让项目文件或网页决定这些设置，不要将凭据写入 JSON，也不要让不同实例指向同一原生库。
- **新草稿选模。** 自动发现只启用实例，不指定草稿的实例或模型。TUI 与 Web 各自按 daemon 记住上次明确选择的模型。新草稿尚未选模时，若原实例上的同一模型仍可用，就预选它；否则按目录顺序预选首个可用模型。交接草稿只在目标实例内应用此规则。已有选模和会话绑定不变。
- **显式跨实例交接与隐私。** 逻辑会话永久归属单一后端实例。已有会话中的 `/model` 仅在所属实例内调整模型和思考档位且只在当前标签生效（新建草稿在首次发送前仍可任选就绪实例，目标不可用时绝不静默改投）。需要换到其他后端实例继续时，运行 `/handoff`（Web 亦可用顶栏菜单「交接到其他后端…」）：`mogud` 读取一致的历史快照，在客户端「新会话」草稿中填入受 `handoff.maxBytes`（默认 32 KiB，优先保留原任务、约束条件与近期对话）约束的 Markdown 节选（若已有未发送草稿会提醒选择取消或覆盖），期间不启动目标写者也不改动源会话（用户显式提交后，`Pi A → Codex B → Pi C` 留下三个独立会话，重开 A 仍可继续原任务）。[交接摘要](protocol.zh-CN.md#交接摘要)会自动遮盖复制历史中的常见凭据（替换值，或在无法安全分离时以 `[redacted]` 遮盖整条历史消息），不改动源历史；但规则无法识别所有秘密，提交前请审阅草稿并确认目标允许接收代码与敏感数据。历史图片、推理过程、工具调用与结果不会复制，后续交接会展开已有交接文本而不读取原会话，删除任一侧均不影响另一侧。
- **归档与永久删除。** 归档保留原生历史（浏览器中仍按会话 ID 保留未发送草稿）；永久删除会不可逆地清除原生历史（同时清除草稿和内存附件）。历史文件已丢失的 Pi 会话仍可照常删除，无需重建文件。Codex 会话的一次确认涵盖所有原生成员及 Codex 派生的子线程（若旧版不支持删除或仍有分支/附属线程引用历史，可另行确认归档）。删除不会强停忙碌写者，请先停止再重试。Web「已归档」中的**清空**会永久删除所有项目中支持批量删除的归档会话，包括筛选范围外的条目。
- **Codex 上下文缓存。** `mogud` 正常退出时将最多 512 个近期 Codex 线程的上下文用量缓存到 `<state-dir>/context-v1.json`（仅含身份/历史指纹哈希与用量数值），仅当线程身份与历史版本均匹配时才恢复显示。

### Antigravity CLI 工具开关

在「设置 → 后端工具」中选择实例，无需先安装 Hook 即可保存禁用项。建议列表包括 `read_file`、`write_file`、`edit_file`、`run_command`、`manage_task`、`search_web` 和原生 `ask_question`（不是 Mogu 的 MCP 工具），并非实时工具清单。其他工具可按 `PreToolUse` 收到的 `toolCall.name` 输入完整名称，区分大小写，不支持通配符。

**待生效**表示 Mogu 已保存偏好，但还不能应用。普通工具开关不会改写原生配置，也不需要安装插件。

1. 确认 `mogud` 的 `PATH` 能通过绝对路径找到可信的 `python3`。可先审阅[原生 Hook 模板](../internal/daemon/backend/agy/hooks.json)。
2. 在 TUI 或 Web 选择「安装 Hook」，核对 daemon 主机和完整文件路径，再确认（默认取消）。默认路径为该主机的 `~/.gemini/config/hooks.json`；自定义 `root` 时，文件位于其父目录下的 `config/hooks.json`。**使用同一文件的实例共享 Hook**，但禁用列表仍按实例独立保存。
3. Mogu 只添加顶层 `mogu-tools` 条目。「卸载 Hook」须另行确认，只删除与模板匹配的条目，保留禁用列表并恢复为待生效。两种操作都会立即刷新设置，无需重启 `mogud`。新建或恢复的写者进程通过 `MOGU_AGY_DISABLED_TOOLS` 接收该实例的禁用列表快照，不改变运行中的写者。未设置该变量时，Hook 会放行调用。

替换已有文件前，Mogu 会在同目录按原样备份为 `hooks.json.mogu-*.bak`，备份和新文件的权限均为 `0600`。其他条目保留不变。遇到同名冲突、不可信路径、符号链接、非常规文件、格式错误或含重复键的 JSON，或文件超过 1 MiB 时，Mogu 拒绝修改。请避免同时编辑该文件。若要手动管理，先备份，只合并或删除模板条目，再刷新设置。

模型仍能看到工具，`PreToolUse` 在调用时按精确名称拒绝执行。Mogu 无法验证名称是否存在、工具是否触发 Hook。Hook 未运行、失败或超时时可能放行，不能替代权限设置或沙箱。

## mogud init

可选的 daemon 主机命令，用于为整个 daemon 生成 `mogud.json`（所有项目与客户端共享启用的实例，选模仍归各标签）。可在子命令后传 `--state-dir DIR`，覆盖 `MOGU_STATE_DIR` 和 `~/.config/mogu`。

```sh
bin/mogud init --backend codex,pi --dry-run
```

- **预览或非交互创建。** `--dry-run` 只打印 JSON，不提问也不写文件（省略 `--backend` 时默认预览 Pi）。去掉 `--dry-run` 并传 `--backend`（`pi`、`codex`、`agy` 或逗号分隔组合如 `pi,codex,agy`）可非交互写入。
- **交互模式。** 不带参数时会提示选择后端并输入 `y` 确认。拒绝写入会以 `0` 退出；确认前输入中断、参数无效或写入失败则以 `1` 退出。
- **绝不覆盖。** 新建状态目录权限为 `0700`（须归当前用户所有且非符号链接），`mogud.json` 权限为 `0600`，通过硬链接发布；文件系统不支持硬链接或目标已存在（含悬空符号链接）时会失败。已有配置请直接编辑 [`mogud.json`](#mogudjson)。`mogud init` 不安装软件、不代为登录，也不启动 `mogud`。

## mogud doctor

```sh
bin/mogud doctor --json
```

去掉 `--json` 输出纯文本。请以 daemon 用户身份、在相同的环境与状态目录下离线只读运行（`--state-dir DIR` 放在 `doctor` 后）。检查依据当前 shell 与 [`mogud.json`](#mogudjson)，不读取运行中 daemon 的启动参数或环境。

- **检查范围。** 核查状态目录权限与归属、`mogud.json` 及监听地址语法、已启用后端、可执行文件和原生存储路径（首次使用时允许状态目录、Pi 目录或显式配置的 Antigravity CLI 目录尚不存在；将 Antigravity CLI 指向桌面版存储会报错；Codex 目录缺失会阻止自动发现，并在显式启用 Codex 时报错）。对已启用的 Lua 插件检查源码、权限、私有配置与已存状态——**仅编译 Lua 语法**，不求值顶层代码、不读取元数据，也不运行钩子。
- **退出码与边界。** 全部通过返回 `0`，任一检查失败返回 `1`（含未启用任何后端、实例不可用或插件异常；JSON 仍包含 `ok`、`backends` 与 `problem`）。不写文件、不打开索引、不执行后端、不连接运行中的 daemon，也不验证登录、模型访问或推理；实时连接请另用 `mogu --check`。

## mogud 参数

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `--listen` | `mogud.json` 的 `listen`，否则 `127.0.0.1:8765` 及可用时的 `[::1]:8765` | 完整覆盖监听列表，不自动补回环。逗号分隔的 TCP 监听地址（最多显式指定 8 个，自动去重），如 `127.0.0.1:8765,192.168.31.141:8765`。主机须为回环地址（`127.0.0.1`、`::1`、`localhost`）或私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`）；拒绝通配地址（`0.0.0.0`、`::`）、公网 IP 和主机名，任一显式配置的地址绑定失败即中止启动。端口 `0` 表示随机端口。 |
| `--token` | 空 | 本机客户端在 `daemon.sock` 上使用的私有 token（TCP 不接受）。优先于 `MOGU_TOKEN`（建议用环境变量避免暴露于进程列表）；均未设置时读取或生成 `<state-dir>/token`。 |
| `--backend-bin ID=VALUE` | 实例 `bin`；Pi 回退到 `$PI_BIN`，再找 `PATH` 中的 `pi`；Codex 回退到 `PATH` 中的 `codex`；Antigravity CLI 回退到 `PATH` 中的 `agy` | 覆盖已启用实例的可执行文件（可重复）。 |
| `--backend-root ID=VALUE` | 实例 `root`；Pi 回退到 `$PI_CODING_AGENT_DIR`，再取 Pi 默认目录；Codex 回退到 `$CODEX_HOME`，再取 `~/.codex`；Antigravity CLI 默认 `~/.gemini/antigravity-cli` | 覆盖已启用实例的绝对存储根目录（可重复）。 |
| `--backend-arg ID=VALUE` | 无 | 每次追加一个白名单启动参数（可重复；支持 Pi 与 Antigravity CLI）。 |
| `--auto-backends` | `true` | 当 `mogud.json` 省略 `backends` 时自动发现本机 Codex 和 Antigravity CLI 并扫描历史。 |
| `--cwd` | daemon 启动目录 | 默认项目目录（`daemon.info` 中的 `defaultCwd`）。 |
| `--idle-timeout` | `2h` | 覆盖 `mogud.json` 的 `idleTimeout`；`0` 同时禁用超时回收与超额回收。 |
| `--no-plan-usage` | `false` | 禁止所有套餐额度轮询（含直订 `usage.plans` 触发的轮询），不读额度凭据与缓存，daemon 额度设置变为只读；账号元数据不受影响。 |
| `--state-dir` | `$MOGU_STATE_DIR`，否则 `~/.config/mogu` | 私有状态目录。 |
| `--version` | | 打印项目版本与可用的构建修订号。 |
| `--pair` | | 为**正在运行**的 daemon 配对设备（可配 `--url`）；见[配对与远程访问](#配对与远程访问)。 |

非交互主机配对控制可使用 `mogud pair` 加 `open`、`status`、`approve CODE`、`cancel`、`list` 或 `revoke ID`（`--state-dir DIR` 放在子命令后、位置参数前，如 `mogud pair revoke --state-dir DIR ID`）。`--pair` 与 `mogud pair` 均仅经 `daemon.sock` 通信。

可重复的 `--backend-*` 参数须填写已启用的实例 `id`（非驱动名），不会启用或发现实例。Pi 仅接受启动配置类选项（`--provider`、`--model`、`--thinking`、`--extension`/`-e`、`--skill`、`--no-extensions`、`--offline`；完整列表见 [`internal/daemon/backend/pi/args.go`](../internal/daemon/backend/pi/args.go)），Antigravity CLI 仅接受 `--disable-telemetry` 与 `--sandbox`（见 [`internal/daemon/backend/agy/args.go`](../internal/daemon/backend/agy/args.go)）；两者均拒绝模式/会话/跳过权限选项与位置参数：

```sh
bin/mogud --backend-arg pi=--no-extensions --backend-arg pi=--thinking --backend-arg pi=high
```

`make build` 或 `make mogud` 将 Web 界面内嵌到**每个** TCP 监听地址的 `/`，与 `/ws`、`/pair` 和 `/healthz` 共用端口。直接打开打印的 Web 地址即可。纯 Go `go install` 构建不包含网页，仍可独立托管 `web/dist`（见 [Web 指南](../web/README.md)）。

### mogud.json

`mogud` 启动时读取可选的 `<state-dir>/mogud.json`（命令行参数优先）。须为 daemon 用户所有的普通文件（建议 `0600`），不能是符号链接、组或其他用户不可写且 ≤64 KiB。格式错误、重复键或 `null` 值都会阻止启动；未定义的键（例如旧版已废弃的 `defaultBackend`）会被忽略。

```json
{
  "listen": ["192.168.31.141:8765", "10.147.83.2:8765"],
  "trustAll": false,
  "idleTimeout": "2h",
  "maxIdleInstances": 20,
  "minIdleDuration": "1h",
  "trustedDirectories": [],
  "backendTrust": {
    "codex": {
      "trustAll": false,
      "trustedDirectories": []
    },
    "agy": {
      "trustAll": false,
      "trustedDirectories": []
    }
  }
}
```

- `listen`：数组或单个逗号分隔字符串。只写私网地址时，`mogud` 还会监听 `127.0.0.1:8765` 及可用时的 `[::1]:8765`。写了任一回环地址就不再补这两个默认值。命令行 `--listen` 完整覆盖列表。
- `localWebAutoConnect`（默认 `true`）：**回环**上的内嵌 Web 默认免配对，包括其他本机账号和端口转发使用者。设为 `false` 并重启即可要求回环访问也配对。
- 私网地址前加 `trust@`，只允许**该监听地址**的内嵌 Web 免配对。其他私网监听仍需配对。同一地址不能同时写带前缀和不带前缀两种形式。启用前请读[私网直连](#私网直连)。
- `backends`：原生实例列表，含唯一 `id`、`driver`（`pi`、`codex` 或 `agy`）、`"enabled": true` 表示启用（省略即停用），以及可选 `name`、`short`、`root`、`bin`。`short` 用于覆盖该实例在终端中的紧凑标识（默认 Pi 为 `π`、Codex 为 `⌘`、Antigravity 为 `△`；省略或留空时继承驱动默认值，自动发现的后端同样获得驱动默认标识）。合法的 `short` 须为单行可打印 UTF-8，占 1–3 个终端显示列且 ≤16 字节，禁止空白、控制字符、ANSI 序列、变体选择符及不可见格式字符（已启用和已停用条目均会校验，且在 `mogud.json` 写回时保留）。不提供用户可配置的 `logo` 字段；修改 `short` 绝不改变 Web 品牌 SVG、后端身份、原生存储、模型路由、权限或额度 `item` 键。Antigravity CLI 支持文本与图片多轮对话、流式输出、基础工具展示、选模与思考档位、原生 ACP `elicitation/create` 表单问卷、一次性权限审批（接入全局 `trustAll`/`trustedDirectories`、后端级 `backendTrust.agy` 分级自动放行及内存级会话信任，自动放行时仍仅回传原生一次性 `allow_once`）、主动中止、运行中直接发送、冷态 SQLite 历史重开、只读交接与内置[套餐额度](#套餐额度与账号)（仅限默认存储目录）；`fork`、`compact`、永久删除与 Mogu MCP `ask_question` 明确关闭。
- `idleTimeout`（默认 `"2h"`，`"0"` 禁用全部自动回收）、`maxIdleInstances`（默认 `20`，`0` 仅关闭数量上限）、`minIdleDuration`（默认 `"1h"`，保护近期空闲写者免受超额回收但不延后 `idleTimeout`）：分别使用非负 Go 时长字符串与非负整数。回收前均复查原生空闲状态（Codex 还会检查已跟踪命令与已加载线程；Antigravity CLI 还会检查原生 SQLite `not_fully_idle` 状态；原生协议不可见的脱离后台任务仍可能被中断）。
- `handoff.maxBytes`：显式 `session.handoff` 草稿复制历史的字节上限（默认 32 KiB；整数 `1`–`16777216`；受传输帧上限进一步约束）。
- `planUsage`：布尔值，控制 daemon 级[套餐额度](#套餐额度与账号)跟踪（默认 `false`）。
- `plugins`：最多 16 个区分大小写且不重复的 Lua 插件 ID，匹配 `[a-z][a-zA-Z0-9_-]{0,31}`（无效时拒绝启动；见 [Lua 插件](plugins.zh-CN.md)）。Telegram 通知由 `tgNotify` 插件经 `plugins/config.json` 配置（见[通知](notifications.zh-CN.md)）；`mogud.json` 不含 `notify` 键。
- `pluginHttpProxy`：可选代理地址（`http`、`https`、`socks5` 或 `socks5h`，须带主机与端口，不支持凭据、路径或查询；无效值阻止启动）。默认不设置——插件的 `mogu.http.post` 直连并忽略环境代理变量。**设置后地址检查保证会改变：**`mogud` 只连代理（可位于回环或私网），由代理解析主机名并拨号目的地，因此 `mogud` 不再校验解析/拨号 IP 是否为公网。不变的是：URL 仍须为 `https://`，仍拒绝字面 `localhost` 或非公网 IP，仍校验目的主机 TLS 证书，主机名须为 ASCII（国际化域名写 `xn--`），超时、队列及不重试/不重定向限制照旧。仅转发隧道的代理可见主机与端口；使用本机信任 CA 解密 TLS 的代理可读取路径与正文。请只填可信代理并按需在代理侧限制目的地。仅作用于插件 HTTP（套餐额度仍直连）；修改需重启，设置期间启动会打印提示。
- `trustAll`（默认 `false`）：**全局最高优先级开关**。设为 `true` 时**自动批准所有目录、所有支持审批信任的后端（Codex 与 Antigravity CLI）、所有客户端的受支持请求**，优先于各后端的 `backendTrust.<kind>.trustAll: false` 与空目录列表。绝不自动回答普通提问、Codex MCP `ask_question`、多 `allow_once` 歧义请求，也不作用于 Pi。
- `trustedDirectories`（默认 `[]`）：**全局**精确规范绝对路径列表（不含子目录或符号链接别名），在 `mogud.json` 中手动配置。在全局 `trustAll` 之后求值，对所有支持审批信任的后端（Codex 与 Antigravity CLI）中工作目录完全匹配的会话生效。
- `backendTrust`：可选的按后端类型配置映射（例如 `backendTrust.codex`、`backendTrust.agy`），每个作用域各自包含独立的 `trustAll`（默认 `false`）与 `trustedDirectories`（默认 `[]`）。当全局层未命中时按后端类型求值，**仅**作用于该后端类型（其他后端类型互不继承）。在同一后端作用域内，`trustAll: true` 优先于空的 `trustedDirectories` 列表。所有审批信任设置覆盖受支持的命令、联网、文件修改和权限请求（始终仅发送一次性原生批准，不持久化原生 `allow_always` 规则），目录仅筛选匹配的会话，**不限制操作影响范围**。均不自动回答普通提问或歧义权限请求。**升级影响：** 原有顶层 `trustAll` / `trustedDirectories` 现同时覆盖 Codex 与 Antigravity CLI；若仅希望自动信任 Codex，请将相关配置迁入 `backendTrust.codex`。

**热重载、重启与文件锁。** `/reload`（或 `SIGHUP`）可热应用 `planUsage`、`plugins`（含 `plugins/config.json`）和 `handoff.maxBytes`（见[重载](plugins.zh-CN.md#重载)）。`trustedDirectories`、`trustAll` 与 `backendTrust` 在每次新的受支持审批时重新读取（立即对活跃写者生效且无需重启 `mogud`；要恢复某目录的手动审批，须确认全局顶层 `trustAll`/`trustedDirectories` 以及该后端的 `backendTrust.<kind>` 均未命中；撤销配置不收回已提交答复、原生授权或已生效的内存级会话信任）。手动修改其余键（`delegates`、`listen`、`backends`、空闲回收参数、`pluginHttpProxy`）须重启 `mogud`。手动编辑时在状态目录执行 `flock mogud.json.lock vi mogud.json` 与 daemon 协调写锁。

#### 多实例短标识与 SVG 资源归属

同一驱动的不同实例可配置各自的 `short` 值，同时保持相同的 Web 品牌 SVG 图标。每个已启用的原生实例都必须使用各自独立的原生存储目录（`root`）：若多个 Codex 实例都省略 `root`，它们会解析到同一个 `CODEX_HOME`（默认 `~/.codex`），`mogud` 启动时会拒绝重复的原生存储目录：

```json
{
  "backends": [
    {"id": "pi", "driver": "pi", "enabled": true},
    {"id": "codex-work", "driver": "codex", "short": "C1", "root": "/home/alice/.codex-work", "enabled": true},
    {"id": "codex-home", "driver": "codex", "short": "C2", "root": "/home/alice/.codex-home", "enabled": true},
    {"id": "agy", "driver": "agy", "enabled": true}
  ]
}
```

- **Logo 与 Short 独立：** Web 客户端渲染本地内置的单色品牌 SVG 图标（无远端请求，也不用文本或 Emoji 冒充图标），TUI 渲染纯 Unicode 符号（`π`、`⌘`、`△`、`✦`、`✳`，无需 Nerd Fonts 或 Emoji 变体选择符）或自定义 `short`；两者互不推导。
- **额度优先级：** 套餐额度默认按实际额度来源展示（`⌘`/OpenAI、`✳`/Claude、`✦`/Gemini、`△`/Antigravity 第三方共享或未知分组）。显式配置的 `backends[].short` 会覆盖该实例在终端额度栏中的 `short`，同时保留各额度来源对应的 Web `logo`；驱动默认 `short`（如 Pi 的 `π`）不会覆盖额度来源自带符号。
- **SVG 资源来源与许可声明：** Web 品牌 SVG 静态内嵌于 `web/src/ui/brandMarks.ts`：Pi 图标取自 `pi.dev/favicon.svg`（`earendil-works/pi`，MIT 许可），OpenAI、Antigravity、Gemini 与 Claude 单色图标取自 `@lobehub/icons-static-svg`（`lobehub/lobe-icons`，MIT 许可；各品牌商标归各自权利人所有）。完整的第三方 MIT 版权与许可声明随源码置于 [`web/public/THIRD_PARTY_NOTICES.txt`](../web/public/THIRD_PARTY_NOTICES.txt)（构建时随静态资源复制到 `web/dist/THIRD_PARTY_NOTICES.txt`）。

### 子会话配置

推荐从 Web 或 TUI 的[设置 → 子会话](guide.zh-CN.md#子会话)（`/setting delegates`）管理。配置默认留空。保存时 daemon 校验当前目录下可用的模型和思考档位，只改写 `mogud.json` 中的 `delegates`。所有客户端共享配置；无需重启 `mogud`，已启动的会话进程继续使用原配置。

如需手动配置，将以下顶层字段合并到 `mogud.json`，按上例使用已启用的实例 ID，替换成实例实际提供的模型和思考档位。手动更改 `delegates` 后须重启 `mogud`；在此之前，设置页拒绝覆盖这些更改。

```json
{
  "delegates": {
    "review": {"backend": "pi", "model": "anthropic/claude-sonnet-4-5", "description": "Review changes for regressions"},
    "implement": {"backend": "codex-work", "model": "gpt-5.4", "thinking": "high", "description": "Implement and test a focused change"}
  }
}
```

配置名限 1–128 个英文字母、数字和 `._-`，以字母或数字开头，不能仅以大小写区分。每个 `delegates` 条目必须指定 `backend`（实例 ID）、`model`（实例内唯一的模型 ID 或 `provider/model`）与 `description`，可选 `thinking`。父会话从 `create_subagent` 的 `profile` 参数枚举及说明中看到按名称排序的配置，无需额外查询工具。派发时按目标目录重新解析模型路由。未配置时不提供创建工具，但仍可列出已有子会话、发送消息和中断当前派发。

## mogu 参数

| 参数 | 说明 |
| --- | --- |
| `--url` | daemon WebSocket 地址：`wss://`（可信 TLS 代理），或指向回环（SSH 隧道）或私网 IPv4 字面地址（[私网直连](#私网直连)）的 `ws://`。覆盖 `MOGU_URL`；均未设置时 TUI 恢复上次成功连接（首次使用走本机发现）。 |
| `--token` | 显式地址使用的已配对设备凭据（`mogu_dev_…`）；覆盖 `MOGU_TOKEN`（推荐环境变量）。均未设置时使用为该地址精确保存的凭据；本机私有 token 绝不发往显式地址。 |
| `--cwd` | daemon 主机上的项目目录；指定时唯一决定启动项目。默认：本机发现取当前目录；远程/显式地址取 daemon 默认目录，若已登记项目包含客户端当前目录则优先选它（见[侧栏](guide.zh-CN.md#侧栏)）。 |
| `--session` | 按 daemon 主机文件路径打开 Pi 会话，重开用 `logicalId`；其他原生会话用 `/resume` 浏览。 |
| `--continue`、`-c` | 打开`cwd` 与当前项目路径完全匹配的最近会话（不可与 `--session` 同用）。 |
| `--check` | 仅检查连接后退出，不进入界面。 |
| `--version` | 打印项目版本、可选构建修订号与协议版本。 |

在 `/setting connection` 可核对客户端与 `mogud` 版本。Git 构建可能附带短修订号与 `-dirty`；兼容性取决于协议版本。

## 配对与远程访问

使用本机发现的 TUI 经 `daemon.sock` 连接，无需配对。回环和显式信任的监听地址可让内嵌 Web 免配对。其他连接（包括独立 Web 和指定地址的 TUI）按以下步骤配对：

1. 选择设备可达地址：跨不可信网络用可信 HTTPS/WSS 反向代理或 [SSH 隧道](#ssh-隧道)；可信[私网直连](#私网直连)可用私网 IPv4 `ws://`。
2. 在运行 `mogud` 的主机上开启配对窗口：

   ```sh
   bin/mogud --pair --url https://mogu.example.com/
   ```

   一次性邀请码（`PIN:`）为 43 个字符，区分大小写，有效 2 分钟，所有设备共用 5 次尝试，回应握手前即扣次，断线不退还。`mogud --pair` 默认选首个私网监听地址，否则用回环地址（仅本机可达）。内嵌 Web 版本显示形如 `http://192.168.31.141:8765/#pin=…` 的链接与内容相同、本地生成的二维码。未内嵌 Web 时默认使用 `ws(s)://…/ws#pin=…` 原生链接。

   `--url` 只影响本次链接和二维码，不改变监听或配置。传 HTTP(S) 根地址会分享网页并推导同源的 `/ws`；传 WS(S) 地址会分享原生链接并保留代理路径。明文 HTTP/WS 仅限回环或私网 IPv4 字面地址。地址不得含凭据、查询参数或片段。独立 Web 仍可使用显式 `#daemon=…&pin=…` 链接。浏览器不向服务器发送片段。
3. 打开内嵌网页链接或扫码发起配对。也可以在 Web 或 TUI 的「+ 添加 daemon」中粘贴链接，或输入地址并粘贴 PIN，核对目标后提交。
4. 核对两端 6 位校验码。仅在一致时在主机按 `y` 批准，按 `n` 拒绝，按 `Esc` 或 `Ctrl+C` 取消窗口（daemon 继续运行）。重定向输入或输出时，`Link:` 为脚本保留原生 WebSocket 链接，二维码目标不同时另列为 `WebUI:`；批准仍需输入匹配的校验码并换行。PIN 本身不授予访问权限。校验码用于防止他人凭 PIN 抢先配对，无法防御同样知道 PIN 的中间人。

**凭据保存与撤销。** 只配对可信设备（`--token` 与 `MOGU_TOKEN` 仅对本次生效且不落盘）。TUI 按精确 URL 将凭据写入 `daemon-tokens.json`（`0600`）；恢复远程失败时提示并回退本机发现而不覆盖记住的目标，但带 `--session` 或 `--continue` 时直接报错以免误开另一台机器的会话。Web 写入来源的 `localStorage`（不可用时提示并降级为仅当前标签页的 `sessionStorage`）。不再信任设备时在主机立即撤销并从客户端删除地址：

```sh
bin/mogud pair list
bin/mogud pair revoke DEVICE_ID
```

### 启动时关注

按 daemon 单独开启（TUI 与 [Web](../web/README.md#会话与交互) 偏好独立）：在侧栏 daemon 菜单对主机选 `⋯` 或 `→` →「启动时关注」（标记 `★`）。远端主机需有已保存配对（仅凭 `--token`/`MOGU_TOKEN` 不可开启）；本机始终走 `daemon.sock`。后台连接只跟踪会话列表、不订阅对话，在菜单显示运行中（`▶`）和待答（`?`）计数，并在侧栏汇总活跃或待答会话。各连接独立重试（配对被拒后停止重试但不删凭据）；取消关注立即断开仅由关注建立的连接。TUI 将关注列表存在 `tui.json`（`daemonFollowAtStartup`）。`mogu --check` 从不启动关注连接。

### 私网直连

在可信局域网或加密覆盖网络（如 EasyTier）中，`mogud` 可直接监听私网 IPv4 的 `ws://`，通信仍由 [Noise 传输加密](protocol.zh-CN.md#传输加密)保护。内嵌 Web 无需额外端口：

```sh
# 终端 1：启动 daemon
bin/mogud --listen 127.0.0.1:8765,192.168.31.141:8765

# 终端 2：分享首个私网监听地址
bin/mogud --pair
```

要让指定的私网地址免配对，在 `mogud.json` 中这样设置并重启：

```json
{"listen": ["trust@192.168.10.20:8765"]}
```

**任何能访问该监听地址的人都能以 daemon 用户身份操作**，包括局域网直连和 TCP 转发。如果 `10.20.30.40:8765` 转发到 `192.168.10.20:8765`，浏览器访问这两个私网地址都免配对。授权看实际接收连接的监听地址，不看客户端 IP 或转发头。请用防火墙或组网规则限制访问。若只信任组网设备，不要给共用的局域网监听地址加此前缀。

内嵌页面使用仅存于内存的凭据，不使用私有 token，也不登记配对设备。该设置不改变工具审批、独立 Web 或 TUI 的认证方式。

| 客户端 | 允许的连接 |
| --- | --- |
| Go 客户端与 TUI | 任意主机的 `wss://`；`ws://` 仅限回环或私网 IPv4 字面地址（`10/8`、`172.16/12`、`192.168/16`）。私网直连不走代理、拒绝重定向并核对对端 IP。 |
| HTTPS 页面 | `wss://`（浏览器仅允许回环的 `ws://`，其余 `ws://` 作为混合内容被拦截）。 |
| HTTP 页面 | 任意主机的 `ws://` 或 `wss://`；非回环 `ws://` 会提示连接已加密但网页本身不受保护。 |

Noise 保护 PIN、设备凭据和会话正文（地址、时间与包大小仍可见）。**HTTP 页面可能在传输中被篡改以窃取输入和显示内容**——仅在可信网络使用 HTTP，切勿将端口暴露到公网，其他网络请用 HTTPS/`wss://` 或 SSH 隧道。页内扫码需安全上下文及 `BarcodeDetector`。

### 手机：EasyTier 无 TUN 模式

使用内嵌 Web 时，手机只需一条 TCP 转发。手机端只绑定 `127.0.0.1:8765`，转发到主机私网监听地址 `10.147.83.2:8765`。配对时，在主机分享手机侧的地址：

```sh
bin/mogud --pair --url http://127.0.0.1:8765/
```

### SSH 隧道

让 `mogud` 仅监听远程回环，并在本地转发端口：

```sh
ssh -N -L 127.0.0.1:18765:127.0.0.1:8765 user@host
```

使用内嵌 Web 时可打开 `http://127.0.0.1:18765/`。自动连接要求浏览器端口与监听端口一致，本例转发端口不同，仍需配对。在远程主机运行 `bin/mogud --pair --url ws://127.0.0.1:18765/ws`，于本地 TUI 配对保存凭据，保持隧道开启后校验连接：

```sh
bin/mogu --url ws://127.0.0.1:18765/ws --check
```

## 环境变量

| 变量 | 作用于 | 说明 |
| --- | --- | --- |
| `MOGU_STATE_DIR` | 两者 | 状态目录（默认 `~/.config/mogu`）。 |
| `MOGU_TOKEN` | 两者 | `mogud`：本机 socket 私有 token；`mogu`：`--url` 或 `MOGU_URL` 对应的已配对设备凭据。 |
| `MOGU_URL` | `mogu` | 显式 daemon 地址（覆盖本机发现）。 |
| `PI_BIN` | `mogud` | `PATH` 中的 Pi 可执行文件名或可信绝对路径（拒绝 `PI_BIN=./bin/pi` 等相对路径）。 |
| `PI_CODING_AGENT_DIR` | `mogud` | Pi agent 目录。 |
| `CODEX_HOME` | `mogud` | Codex 默认原生存储目录。 |
| `GEMINI_API_KEY` | `mogud` | 可选非交互 API Key，仅在 Antigravity CLI 要求 `gemini-api-key` 认证时使用（绝不触发交互登录）。 |

TUI 客户端还会读取 `EDITOR`/`VISUAL`（外部编辑器打开文件/链接）以及 `LC_ALL`/`LC_MESSAGES`/`LANG`（`tui.json` 未设 `language` 时的界面语言回退）。

## 状态目录与安全

状态目录（默认 `~/.config/mogu`）须为 `0700`、归 daemon 用户所有且不能是符号链接。浏览器偏好、草稿与凭据存在浏览器存储中；磁盘文件按 daemon 主机与客户端主机区分：

| 文件 | 所在主机 | 说明 |
| --- | --- | --- |
| `daemon.json` | Daemon | `0600`；发现记录（PID、监听 URL、socket 路径、本机 token、agent 目录、启动时间），正常退出时删除。 |
| `mogud.json` | Daemon | 可选 daemon 配置（建议 `0600`，≤64 KiB）；见 [`mogud.json`](#mogudjson)。 |
| `mogud.json.lock` | Daemon | 写锁，协调 daemon 更新（`trustedDirectories`、`plugins`、`planUsage`）与手动 `flock` 编辑。 |
| `token` | Daemon | `0600`；未设 `--token` 与 `MOGU_TOKEN` 时生成的持久本机 socket token。 |
| `daemon.sock` | Daemon | `0600`；私有 Unix socket，供本机客户端与主机端配对控制使用。 |
| `daemon.lock` | Daemon | 单实例锁（每个状态目录仅允许一个 `mogud`，不是跨进程会话锁）。 |
| `paired-devices.json` | Daemon | `0600`，≤1 MiB；设备 ID、名称、批准时间及**保密**凭据哈希（不含 PIN、校验码和明文凭据）。 |
| `sessions/index.sqlite` | Daemon | `0600`，位于 `sessions/`（`0700`）；会话身份、元数据与操作回执，以及 `-wal`、`-shm`、`-journal` 和 `backup-v*` 文件。 |
| `projects.json`（+ `projects.json.lock`） | Daemon | `0600`，≤4 MiB；唯一项目名与路径列表，持锁后原子替换。 |
| `backend-tools.json` | Daemon | 按实例 ID 与后端类型保存的禁用工具列表。 |
| `plugin-usage.json` | Daemon | 禁用的套餐额度来源及最近上报目录（不含额度值与账号信息）。 |
| `plugins/` | Daemon | `0700`；Lua 插件源码（`<id>.lua` 或 `<id>/init.lua`，`0600`）。 |
| `plugins/config.json` | Daemon | `0600`，≤64 KiB；位于 `plugins/` 旁的共享插件私有配置。 |
| `plugin-data/<id>.json` | Daemon | `0600`，位于 `plugin-data/`（`0700`）；daemon 管理的单插件状态（备份须保密）。 |
| `context-v1.json` | Daemon | 正常停机时写入的 Codex 上下文占用缓存（最多 512 个线程）。 |
| `cache/quota-v1/`、`cache/claude-quota-v1/` | Daemon | Pi 按账号的 24 小时套餐额度回退缓存（可自动重建）。 |
| `tui.json`、`tui.json.lock` | 客户端 | TUI 偏好及保护偏好与凭据更新的共享锁。 |
| `daemon-tokens.json` | 客户端 | `0600`；TUI 配对保存的设备凭据，按 daemon URL 索引。 |

- **Mogu 不是沙箱。** 已认证客户端能以 daemon 用户权限运行已启用 agent 及其工具（读写文件、执行命令）。只配对可信设备，遗失及时撤销。
- **按私钥保护凭据哈希。** `paired-devices.json` 中的哈希也用于向设备证明 `mogud` 身份，泄露后攻击者可冒充 daemon 窃取设备凭据。token 与凭据绝不进入日志、报错或 `--help`。
- **无跨进程会话锁。** `daemon.lock` 只防两个 daemon 共用同一状态目录；切勿用其他 daemon 或独立原生 CLI 并发写同一会话。
- **网络接口。** `mogud` 无内置 TLS，跨不可信网络请用 HTTPS/WSS 反向代理或 SSH 隧道。TCP [传输加密](protocol.zh-CN.md#传输加密)：`GET /ws` 须按序仅提供 `mogu.noise.v1, mogu.rpc.v16`，`GET /pair` 仅提供 `mogu.noise.v1`，两者均选中 `mogu.noise.v1`。在 `Authorization`、子协议或查询参数中携带凭据会被拒（HTTP 401）。`/ws` 在加密通道内验证已配对设备或满足条件的内嵌 Web 客户端（不接受本机 token）；未知设备收到未经认证的关闭码 `4401`，绝不可据此删除凭据。`GET /healthz` 无需认证，返回 `{"ok":true,"protocol":16,"auth":3}`。

## 套餐额度与账号

套餐额度为内置功能且**默认关闭**。在 TUI（`/setting quota` 或 `Ctrl+S` → **额度**）或 Web（**设置 → 套餐额度**）开启总开关会写入 `mogud.json` 的 `planUsage` 并立即对所有客户端生效；来源开关同样作用于整个 daemon。

- **轮询与 `--no-plan-usage`。** 仅打开设置不会触发轮询。开启跟踪后，即使无客户端连接，`mogud` 也会按 `(instanceId, provider)` 分组每分钟轮询约一次（目录未知、为空或至少一项启用时）。直接订阅 `usage.plans` 的客户端会在总开关关闭时也轮询全部组；轮询共享，直订者离开后恢复按内置开关轮询。启动 `mogud --no-plan-usage` 可禁用两条路径、不读额度凭据与缓存，并使 daemon 额度设置变为只读。
- **数据来源。** **Pi** 读取该实例 agent 目录中已配置的官方 OAuth 登录，经直连 HTTPS 查询 `chatgpt.com`（Codex）与 `api.anthropic.com`（Claude）（不走代理、不重定向、不刷新令牌；非公开接口随时可能失效），失败时回退至 24 小时缓存（`cache/quota-v1/`、`cache/claude-quota-v1/`）。**原生 Codex** 通过该实例 `CODEX_HOME` 的短命只读 App Server 调用 `account/rateLimits/read`（不启写者、不登录、不刷新令牌；由 Codex 访问 OpenAI；Mogu 不落盘缓存）。**Antigravity CLI** 使用该实例配置的可执行文件运行 `agy usage --json`（不启 ACP 写者、不进交互会话、不登录、不显式刷新令牌、不透传 ACP 启动参数，Mogu 也不落盘缓存），映射各模型分组中已启用的额度桶（`5h` 映射为 300 分钟，`weekly` 映射为 10,080 分钟；未知窗口保持时长 `0`；跳过已禁用或缺少有效剩余比例的桶，且绝不将 `remaining_amount` 误报为 AI 积分余额）。该查询依赖已有的 Antigravity CLI 账号登录（使用 `GEMINI_API_KEY` 认证或无分模型额度条的账号不可用）。由于 `agy usage` 不支持 `--gemini-dir` 或 `--app-data-dir`，且依赖宿主共享凭据存储（如系统钥匙串）且 JSON 输出不含账号身份，任何未解析到 daemon 默认目录 `~/.gemini/antigravity-cli` 的自定义 `root` 实例均会失败封闭而不执行 `agy`。命令失败、畸形或超限（>1 MiB）输出、存储归属校验失败及自定义根目录拒绝均会失败封闭，不暴露原始 stdout/stderr、凭据、账号身份或路径；因 Mogu 不落盘缓存，轮询失败时仅清空实时数值并保留已保存的来源开关，直至下次查询成功。来源按 `(instanceId, provider, item)` 区分（窗口长度以已知 `windowMinutes` 为准），上报不含凭据、用户名或账号 ID。
- **账号元数据（`accounts.list`）。** 不受 `--no-plan-usage` 影响，仅在有订阅时读取。Pi 离线读取 `auth.json` 中的显式条目（提供方、`oauth`/`api_key` 及存有的用户名/邮箱，不解析令牌）；原生 Codex 调用 `account/read` 且不刷新令牌；Antigravity CLI 不上报账号元数据。用户名与邮箱对所有已认证客户端可见；密钥、令牌、账号 ID 与路径从不发送。

## systemd

Linux 下可选用用户服务 [`examples/systemd/mogud.service`](../examples/systemd/mogud.service)，以拥有后端数据的普通用户运行。示例固定 `--listen 127.0.0.1:8765`（覆盖 `mogud.json` 监听配置），不托管 Web 文件，也不代为登录。先停止前台 daemon；从已构建仓库执行**全新安装**：

```sh
mkdir -p "$HOME/.local/bin" "$HOME/.config/systemd/user"
install -m 0755 bin/mogu bin/mogud "$HOME/.local/bin/"
install -m 0644 examples/systemd/mogud.service "$HOME/.config/systemd/user/"
```

启动前核对服务文件：`%h` 为用户主目录（默认 `WorkingDirectory`）。systemd 用户管理器不加载交互式 shell，请按需在单元中配置 `PATH`（含 Node、按需使用的 `agy` 与 `python3` 目录）、`PI_CODING_AGENT_DIR` 与 `CODEX_HOME`，或在 [`mogud.json`](#mogudjson) 中指定绝对 `bin`/`root`，勿将凭据写入服务文件。

```sh
systemctl --user daemon-reload
systemctl --user start mogud.service
systemctl --user status mogud.service
"$HOME/.local/bin/mogu" --check
```

需要随登录自启执行 `systemctl --user enable mogud.service`，停用并移除自启执行 `systemctl --user disable --now mogud.service`。本机用 `journalctl --user -u mogud.service` 查看日志，分享片段前务必脱敏路径、项目数据、配对信息与秘密。

## 停写、备份与恢复

索引保存会话身份、元数据与回执，Pi、Codex 与 Antigravity CLI 保存对话正文。**两者须在同一时间点备份：**

1. **停写。** 暂停输入，等待活动任务完成，记录未决操作 ID，停止 `mogud`，确认后端写者全部退出，并避免独立 CLI 写入。
2. **离线备份。** 保留权限复制**整个状态目录**——确保 `sessions/index.sqlite` 与同目录的 `index.sqlite-wal`、`index.sqlite-shm`（如存在）一起备份（正常停机会将 WAL 并入 `index.sqlite`；崩溃后最新写入可能只在 WAL 中）——并分别备份所有原生存储目录（`PI_CODING_AGENT_DIR`、`CODEX_HOME`、`~/.gemini/antigravity-cli` 或配置的 `root`）。按凭据标准保管备份。
3. **在独立目录恢复。** 保留原目录不动，新建私有目录（`0700`）恢复完整离线快照。若恢复升级前独立快照，复制为 `sessions/index.sqlite`（`0600`）且不要混入其他库的 `-wal`、`-shm` 或 `-journal`；勿用临时 `.backup-v*` 文件或运行中数据库的主文件单独恢复。
4. **先只读核验。** 用匹配版本的 daemon 与对应原生历史核对会话 ID、对话正文与操作回执，无误后再开放写入。

- **WAL 与 schema 14 自动重建。** `sessions/index.sqlite` 采用 WAL 模式，读不阻塞写且每次确认改动均落盘；切勿删除 `-wal`/`-shm` 或单独复制主文件。启动时遇到可读的旧版 schema（v1–v13）索引，`mogud` 会先将含已提交 WAL 的一致快照备份到 `sessions/backup-v<ver>-*.sqlite`，再重建空 schema 14 索引（备份失败则中止启动、保留原库）。重新发现仅从原生历史填充会话，不导入旧逻辑 ID、仅存于索引的名称、归档状态、选模/思考偏好、父子关系、回执与去重账本（仅留在备份中）。
- **拒绝启动与调整后端。** 遇到损坏、无版本号、非 Mogu、未来 schema 索引，或索引缺失但残留备份、临时快照或日志时，`mogud` 会拒绝启动。切勿删库或原地降级；可用 [`tests/multi-backend/rollback.sh`](../tests/multi-backend/rollback.sh) 演练离线回退。仅需停用某后端时保留现有二进制与索引，设 `"enabled": false` 并重启。
- **更改实例 ID 不会转移会话。** 驱动和存储根目录不变时，核验通过的历史仍可[只读打开](protocol.zh-CN.md#2-获取会话句柄)，但不能发送或交接。重新选择路由无效。要继续原会话，请恢复原实例 ID 和存储配置并重启 `mogud`。

## 升级、回退与卸载

1. **固定版本。** 在独立干净的仓库副本中记录当前版本，并保留旧二进制与 Web 构建产物：

   ```sh
   git switch --detach "${REV:?Set REV to a verified tag or commit}"
   make build
   bin/mogud --version
   bin/mogu --version
   ```

2. **升级。** 先阅读变更说明，[离线停写并备份](#停写备份与恢复)，同时替换 `mogud` 与 `mogu`，从同一修订重新构建部署 [Web](../web/README.md)，运行 `mogud doctor` 后仅启动一个 daemon，再通过 `mogu --check` 核对历史与未决操作后恢复写入。
3. **回退。** 停止新版 daemon，另存当前数据，将程序与 Web 文件成套退回旧版，并在独立目录离线恢复匹配的升级前状态与原生快照（快照不含之后的工作）。
4. **卸载。** 先撤销弃用设备配对，停止 `mogud`；若启用了用户服务，禁用并移除 `mogud.service` 后执行 `systemctl --user daemon-reload`；再移除已安装二进制与托管的 Web 文件。保留私有备份，卸载 Mogu 无需删除 Pi、Codex 或 Antigravity CLI 原生历史或丢弃索引。

## 故障恢复

- **写入受阻与投递不确定。** **结果不明时绝不重发，也不要换新 ID 重试。** ACK 不等于任务完成，待决提示消失也不代表已安全可写。
  - 按会话 ID 重开，核对原生历史后再决定是否重发。TUI 的 `Alt+R` 仅供查看，Web 和 TUI 均不提供人工确认操作。
  - **[发送失败](protocol.zh-CN.md#路由提交)。** 恢复输入不等于重发。使用不同 ID 的新提交无需等待旧回执明确，但仍须通过写者安全与创建检查。
  - **冷对账与崩溃后核查。** 写者退出后，`mogud` 在会话空闲时重读原生历史：Pi 核对派发顺序对应的独立用户记录和活动分支末轮执行；Codex 核对已记录 turn ID，且分页历史须两次完整读取一致；不具备原生对账能力的后端（如 Antigravity CLI）会保留尾部围栏（`reconciliation_required`）。历史不可读（恢复校验时 Pi 文件超 512 MiB 或单条 JSONL 记录超 256 MiB）时无法对账。身份变化、未决交接或创建围栏仍可能阻止发送。**`mogud` 崩溃后，再次发送前须确认上次的 Pi、Codex 与 Antigravity CLI 进程已退出**（PID 可能被复用，`mogud` 无法检测遗留写者）。
- **Pi 会话过大或历史不完整。** Pi 会话文件可超过 256 MiB，严格读取限制的是**单条 JSONL 记录**（256 MiB），列表与活动扫描可能跳过超 64 MiB 的行。Pi stdout 单行上限 272 MiB，`mogud` 会跳过超限或畸形行继续读取下一行（`invalid Pi stdout frame` 指向运行中 Pi 的输出，不代表磁盘文件损坏或进程退出；丢 ACK 时先查操作状态）。识别出超限的 `get_entries` 响应时，`mogud` 保留当前视图与后续实时事件（历史可能不全），当前 Pi 进程不再请求全量刷新直至重启。不能向不完整的 Pi 会话文件追加内容。分叉与解锁写入仍需完整证据；磁盘单条记录超 256 MiB 时请保留原文件（**切勿截断 JSONL**），另开会话并手动带入摘要。

## 故障速查

主机排查在运行 `mogud` 的机器执行；远程客户端有独立设置与凭据。

| 现象 | 下一步 |
| --- | --- |
| `mogud init` 拒绝写入 | 核查实际[状态目录](#状态目录与安全)归属与权限；已有 `mogud.json` 请直接编辑，勿替换整个目录。 |
| TUI 连的不是 `--check` 测试的 daemon | 检查 [`--url` 与 `MOGU_URL`](#mogu-参数)；都未设时仅 TUI 记住上次连接，请在[侧栏](guide.zh-CN.md#侧栏)顶部切换 daemon。 |
| 重建索引后历史缺失 | 核对 daemon、项目与[后端存储访问](#选择后端)。重新扫描不能恢复仅存索引的元数据与回执；见[停写、备份与恢复](#停写备份与恢复)，勿自动重发。 |
| `mogu --check` 无法连接 | 确认 `mogud` 已启动并比对 `--url`/`MOGU_URL`；本机发现要求同一账号与状态目录。 |
| 已连接但部分或全部模型缺失 | [`mogud doctor`](#mogud-doctor) 只检查本地可用性，不验证模型权限。核查服务的 `PATH`、原生存储目录与登录状态。对于 Antigravity CLI，请确认在 daemon 环境下 `agy models` 能列出模型。新会话草稿最多等待该目录 6 秒，查询失败或超时则不显示其模型。重新打开 `/model` 可刷新。 |
| 只想启用 Codex 或 Antigravity CLI | 用 [`mogud init --backend codex --dry-run`](#mogud-init)（或 `--backend agy`）预览并合并到 `mogud.json` 后重启。 |
| 找不到历史 | 检查主机项目路径、[后端目录](#选择后端)、归档筛选与 [Pi 历史限制](#故障恢复)；切勿删索引重扫。 |
| 浏览器连接或配对失败 | 检查打印的 Web 地址与监听端口、HTTPS/WSS 规则及[配对](#配对与远程访问)窗口；PIN 过期请重开窗口。 |
| 配置修改未生效 | 核对[热重载与重启范围](#mogudjson)（改监听、后端或 `pluginHttpProxy` 须重启）；[插件](plugins.zh-CN.md#安装并启用)另查 ID、路径、权限与启用列表。 |
| Telegram 通知未送达 | 按[通知排障](notifications.zh-CN.md#排障)查 daemon 日志；未设 `pluginHttpProxy` 时 `mogud` 默认直连。 |
| 投递不确定或写入受阻 | 先[查原操作回执](#故障恢复)再处理，切勿自动重发。 |
| 启动报索引错误 | 立即停写并保留索引与备份，切勿删库；按[停写、备份与恢复](#停写备份与恢复)处理。 |

## 兼容性

| 组件 | 验证范围与要求 |
| --- | --- |
| 主机 | Linux（macOS 与 Windows 未验证）。 |
| 构建 | Go 1.26+ 与 `make`；[Web 构建与测试](testing.zh-CN.md#web-测试与-e2e)另需 Node.js（`^22.22.2 \|\| ^24.15.0 \|\| >=26.0.0`）与 npm。 |
| 后端（Pi / Codex / Antigravity CLI） | [后端集成检查](testing.zh-CN.md#pty-与多后端集成检查)使用模拟原生进程；离线检查覆盖 CLI 初始化（`get_state` / App Server init / `agy acp` initialize），不验证登录或真实推理，不承诺固定 CLI 版本范围。 |
| 浏览器 | CI 使用 Chrome，本地套件使用 Chromium（见 [Web 测试与 E2E](testing.zh-CN.md#web-测试与-e2e)）；不保证其他浏览器。 |
| 客户端 | 匹配**协议 `16`**（见[协议兼容性](protocol.zh-CN.md#兼容性)）；升级时从相同修订重新构建部署静态 Web 文件。旧的 7 位 PIN 不再可用，已配对设备升级后无需重新配对。 |
| 插件 | 试用阶段 [Lua API](plugins.zh-CN.md)；升级前请用目标版本测试插件。 |

## 已知限制

- 模拟与离线后端检查（见[兼容性](#兼容性)）不保证真实模型服务可用。
- 状态栏插件插槽尚未实现；Lua 插件 API 处于试用阶段，可能变更。
- `mogud` 无内置 TLS，Noise 传输加密未经独立审计；经 `http://` 托管 WebUI 依赖[可信私网](#私网直连)（否则请用 SSH 隧道或 HTTPS/WSS 反向代理）。
- Pi 套餐额度查询依赖非公开接口，随时可能失效。
