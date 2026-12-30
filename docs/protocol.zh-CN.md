# Mogu 协议（v16）

[文档](../README.md#文档) · [架构](architecture.zh-CN.md) · [协议索引](#协议索引) · [English](protocol.md)

终端（TUI，`mogu`）、Web 和第三方客户端通过同一套公开 WebSocket JSON RPC v16 协议访问 `mogud`。官方客户端没有专用 API。你需要 WebSocket 库、JSON 解析器，以及走 TCP 时的[传输加密](#传输加密)，不需要 Go 或本仓库代码。

1. [连接并认证](#连接)。TCP 的 `auth: 3` 与 JSON 协议版本相互独立。
2. [检查协议版本](#版本检查)。协议 16 无需[能力协商](#能力协商)，不兼容时[拒绝连接](#兼容性)。
3. 按[典型流程](#客户端的典型流程)发现、订阅和操作会话。也可以先读[最小 Go 客户端](../examples/minimal-client/main.go)。

**写操作前先读[路由提交](#路由提交)和[错误处理](#错误)。** 如果提交应答丢失，用原 `operationId` 查回执，禁止自动重发。

线上定义以 [proto.go](../internal/proto/proto.go)、[routes.go](../internal/proto/routes.go)、[pairing.go](../internal/proto/pairing.go)、[view.go](../internal/view/view.go) 及补丁算法 [Snapshot.Apply](../internal/proto/apply.go) 为准。

| 按任务查找 | 章节 | 关键端点 / 方法 / 事件 |
| --- | --- | --- |
| 连接、设备配对与 Noise 加密 | [连接](#连接) · [传输加密](#传输加密) | `/ws`、`/pair`、`/healthz`、`/web/local` |
| 帧格式、顺序与版本检查 | [消息](#消息) · [版本检查](#版本检查) | `daemon.info`、`client.enableFeatures` |
| 发现、会话列表、删除与工作树 | [1. 发现](#1-发现) · [列表与重开](#列表与重开) · [改名、删除与隐藏](#改名删除与隐藏) · [Git 工作树](#git-工作树) | `sessions.live`、`sessions.list`、`sessions.delete`、`projects.list`、`worktrees.list` |
| 打开句柄、订阅快照、补丁与分页 | [2. 获取会话句柄](#2-获取会话句柄) · [3. 订阅并跟随](#3-订阅并跟随) | `session.new`、`session.open`、`session.subscribe`、`session.patch`、`session.history`、`session.itemChunk` |
| 工具视图、Codex 变更与扩展视图 | [声明式工具视图](#声明式工具视图) · [原生 Codex 文件变更与未知条目](#原生-codex-文件变更与未知条目) · [会话扩展视图](#会话扩展视图) | `session.toolView` |
| 路由提交、回执恢复、交接与控制 | [4. 操作](#4-操作) · [路由提交](#路由提交) · [交接摘要](#交接摘要) | `session.submit`、`session.handoff`、`operations.get`、`operations.acknowledge`、`session.abort`、`session.compact` |
| 对话框问卷、关闭回收与分叉 | [5. 回答对话框](#5-回答对话框) · [6. 离开](#6-离开) · [7. 从某一轮分叉](#7-从某一轮分叉) | `session.dialog`、`session.close`、`session.fork`、`session.closed` |
| 插件、设置、额度、主机查询与预览 | [其他订阅与数据](#其他订阅与数据) | `plugins.run`、`plugins.act`、`session.summary`、`backend.tools`、`delegates.list`、`usage.settings`、`fs.preview`、`daemon.reload` |
| 错误码、兼容性、边界与示例 | [错误](#错误) · [兼容性](#兼容性) · [客户端负责什么](#客户端负责什么) · [完整示例](#完整示例) · [协议索引](#协议索引) | 全量方法 / 事件 / 错误码索引 |

## 连接

| 端点 | 认证 | 用途 |
| --- | --- | --- |
| `GET /ws` | 设备或内嵌 Web 凭据，在加密通道内证明 | 协议本身。每个客户端连接一个 WebSocket |
| `GET /pair` | 用一次性邀请码建立 Noise 连接 | 配对：获取设备凭据 |
| `GET /healthz` | 不需要 | 存活检查：`{"ok":true,"protocol":16,"auth":3}` |
| `GET /` | 不需要 | 内嵌 Web 界面（构建时可选） |
| `POST /web/local` | 允许免配对的监听地址上同源访问 | 内嵌 Web 临时凭据 |

daemon 监听回环地址，默认 `127.0.0.1:8765` 及可用时的 `[::1]:8765`，也可以再监听私网 IPv4 字面地址（`mogud --listen`，逗号分隔）。从其他机器连接时，请通过可信 TLS 反向代理使用 `wss://`，或通过 SSH 隧道以 `ws://` 连接回环地址；在私网中也可以用 `ws://` 直连 daemon 的私网 IPv4 地址。TCP 上的两个 WebSocket 路径始终使用[加密传输](#传输加密)，明文 `ws://` 也不例外；TLS 或 SSH 只是在外面再加一层。不要对公网地址或主机名使用明文 `ws://`，也不要跟随重定向。

TCP 上从不接受 daemon 的私有 token。升级请求中不要携带凭据或 PIN：带 `Authorization` 请求头、URL 查询参数，或子协议不符合下述要求时，daemon 返回 HTTP `401`。撤销设备会关闭它已打开的连接。完成下述握手后才开始发送 JSON 请求。

**设备配对。** 消息类型见 [pairing.go](../internal/proto/pairing.go)。

1. 在主机上运行 `mogud --pair` 或 `mogud pair open`，显示一次性邀请码（`PIN:`），共 43 个字符，最长有效 2 分钟。
2. 客户端打开 `GET /pair`（把路径末段 `ws` 换成 `pair`），完成[配对握手](#配对握手)后发送一条加密消息：`{"version":3,"invite":"<PIN>","label":"<设备名称>"}`。
3. 收到 `{"version":3,"state":"pending","check":"123456","expiresAt":<毫秒>}` 后显示校验码。用户与主机上的校验码核对一致后，在主机上批准。
4. **只有在同一连接先收到 `pending` 后**，才接受 `{"version":3,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}`。用返回的设备凭据连接 `/ws`。

PIN 错误、尝试次数用完、主机取消、过期或断线时，客户端会收到 `{"version":3,"state":"failed"}` 或连接直接关闭，不附原因。

**地址和凭据从哪里来。**

- 需要配对的远程客户端（包括独立 Web）通过配对获得凭据，地址由用户提供。官方客户端读取 `MOGU_URL` 和 `MOGU_TOKEN`（设备凭据），你的客户端沿用同样的约定会更顺手。见[配对与远程访问](configuration.zh-CN.md#配对与远程访问)。
- 内嵌 Web 链接为 `http(s)://host[:port]/#pin=…`，根据页面实际来源推导 `ws(s)://host[:port]/ws`，连接前移除片段。显式的 `#daemon=…&pin=…` 优先，地址无效时不得回退。
- 内嵌 Web 可通过 `POST /web/local` 获取凭据（无查询参数，纯文本，`no-store`）。发放和在 `/ws` 上使用时均要求同一监听地址、端口与监听一致、HTTP `Origin` 完全匹配。回环监听（`localWebAutoConnect` 默认开启）要求对端也是回环，主机为对应 IP 或 `localhost`。私网监听必须显式配置 `trust@`，主机须为私网 IPv4 字面地址，允许因 TCP 转发而与监听 IP 不同。不采信转发头。任何能访问已放行监听地址的人都能使用此方式。凭据只存于内存，重连时重新申请，随监听关闭失效，不登记为配对设备。
- 官方 TUI 的本机客户端不需要配对：它通过私有 Unix socket `<状态目录>/daemon.sock`（权限 `0600`）和 daemon 的私有 token 连接，两者都记录在发现记录 `<状态目录>/daemon.json` 中（权限 `0600`，字段 `pid`、`url`（首个回环地址，无回环时取首个监听地址）、`urls`（全部监听地址）、`web`（可选，提供内嵌界面）、`socket`、`token`、`agentDir`、`startedAt`，见 [proto.go](../internal/proto/proto.go) 中的 `Endpoint`）。私有 token 只在该 socket 上有效，不会经过 TCP。daemon 正常退出时删除该文件。

**消息大小**。长会话的快照可能有好几 MB。上限按解密后的单条 JSON 消息计算：daemon 在 `/ws` 上接收至多 16 MiB，在 `/pair` 上至多 1 KiB；官方客户端分别接收至多 128 MiB 和 4 KiB。

### 传输加密

`/healthz` 报告 TCP 传输版本（`auth: 3`）和 JSON 协议版本（`protocol: 16`）。RPC 版本不符时，`/ws` 在 WebSocket 握手阶段拒绝连接。私有 Unix socket 的 `/ws` 只提供并核对选中 `mogu.rpc.v16`；`Authorization` 中携带私有 token，JSON 文本帧不加密。

TCP 的 `/ws` 必须在同一个 `Sec-WebSocket-Protocol` 头中按序且仅提供 `mogu.noise.v1, mogu.rpc.v16`；`/pair` 只提供 `mogu.noise.v1`。两条路径均须核对 daemon 选中 `mogu.noise.v1`。之后每条消息都是二进制 WebSocket 消息；禁止回退到明文。记法：字符串按 UTF-8 编码，`||` 表示拼接，`HMAC` 指 HMAC-SHA256。两条路径都使用 `Noise_NNpsk0_25519_ChaChaPoly_SHA256`，握手负载为空，所以每条 Noise 握手消息为 48 字节（临时公钥加认证标签）。daemon 给每次握手 10 秒，同时最多处理 16 个 `/ws` 和 4 个 `/pair` 握手（超出返回 HTTP `503`）。

**`/ws`（已配对设备或内嵌 Web）**

1. `V = SHA-256(凭据)`，对完整的 `mogu_dev_…` 字符串计算。随机生成 32 字节 `nonce`。`tag = HMAC(V, "mogu.noise.v1/lookup" || nonce)`，`psk = HMAC(V, "mogu.noise.v1/key" || nonce)`，`prologue = "mogu.noise.v1/ws" || nonce || tag`。
2. 客户端 → `nonce || tag || msg1`（112 字节）。daemon 用 `tag` 匹配已保存的哈希，符合条件的请求还会匹配临时凭据哈希；无匹配时以关闭码 `4401` 关闭。
3. daemon → `msg2`（48 字节）。`msg2` 认证通过前，客户端不再发送任何内容。
4. 客户端发出的第一条加密消息是凭据本身（不是 JSON）。daemon 核对 `SHA-256(凭据) = V` 后回复加密文本 `ok`，对已配对设备还会在处理请求前按当前设备列表重新检查（期间被撤销的设备可能先收到 `ok` 再被关闭）。收到 `ok` 后才能发送 JSON。只持有已保存的哈希无法获得访问权限。

关闭码 `4401` 未经认证。可以显示为“凭据未被接受”，但不得据此删除凭据、改用其他凭据或回退。

<a id="配对握手"></a>**`/pair`（PIN）**

1. 主机用安全随机源生成 32 字节，用不带填充的 base64url 编码为 43 个字符。客户端只接受规范编码（包括末尾未使用的位必须为零），直接用解码后的 32 字节作为 Noise 的 `psk`，`prologue = "mogu.noise.v1/pair"`。不要使用短码或自选口令。
2. 客户端 → `msg1`（48 字节，无前缀）。收到完整消息即消耗本窗口 5 次尝试中的一次，所有客户端共享，认证失败或断线也不退还。验证通过后 daemon → `msg2`（48 字节）。
3. 客户端验证 `msg2` 后才发送上文的加密配对 JSON，`invite` 为原始 43 字符字符串。握手失败则关闭连接，不回退到旧的 7 位 PIN。

**记录格式**。每个方向使用各自的 Noise 传输密钥（计数器 nonce，关联数据为空）。一条 JSON 消息被拆成每片最多 65,518 字节的片段，每片前加一个标志字节（`1` 表示后面还有，`0` 表示最后一片），加密后成为一条最多 65,535 字节的二进制 WebSocket 消息。非最后片段必须是满长。空消息、其他标志值、超出上限以及解密失败（篡改、重放、乱序、截断）都会结束连接，其密钥不得再用。所有片段认证通过后才交付整条消息。

**能保护**：PIN、凭据和每一帧在网络路径上不被窃听或篡改，每个连接使用新的临时密钥。**不能保护**：流量元数据（地址、时间、大小、路径）和 `/healthz`；代码可能被篡改的浏览器页面（例如通过明文 `http://` 加载）；已经泄露的凭据（请撤销后重新配对）。`paired-devices.json` 中的哈希用于认证 daemon：持有它们的人可以对这些设备冒充 daemon 并拿到其凭据，因此该文件须作为秘密保管。本设计未经独立审计。

## 消息

每条逻辑消息是一个 JSON 对象。TCP 连接用一条或多条[加密二进制记录](#传输加密)承载一条消息，私有 Unix 套接字则用一条 WebSocket 文本消息。消息有三种形式（proto.go 中的 `Frame`）：

```text
客户端 -> daemon   请求    {"id":N,"method":"...","params":{...}}
daemon -> 客户端   响应    {"id":N,"result":...}   或   {"id":N,"error":{"code":"...","message":"..."}}
daemon -> 客户端   事件    {"event":"...","data":{...}}
```

- **请求**。`id` 由客户端选择：从 1 开始，在同一连接内保持唯一。没有参数的方法发送 `"params":{}`。
- **响应**。每个请求恰好得到一个 `id` 相同的响应，内容是 `result` 或 `error`。没有返回值的方法返回 `"result":{}`。响应不一定按请求顺序到达，请求与响应之间也可能夹着事件，因此要按 `id` 匹配响应。
- **事件**。由 daemon 主动推送，不需要应答。用 `event` 字段区分事件和响应。

以下每个非空行是一帧 JSON，路径已缩短。

```jsonl
{"id":1,"method":"daemon.info","params":{}}
{"id":1,"result":{"version":"0.2.1","protocol":16,"features":[],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

### 顺序

发往同一连接的消息严格有序，并与 daemon 的状态一致：携带快照的响应先于该快照之后产生的任何补丁发出，同一会话的补丁版本号连续。落后太多的客户端会被断开；重新连接并重新订阅总是安全的。

## 版本检查

先调用 `daemon.info`，把 `protocol` 与你实现的版本（目前为 `16`）比较。只有不兼容变更才会改变版本号；同一版本内，daemon 随时可能新增方法、事件和字段。`now` 是 daemon 的时钟（Unix 毫秒），客户端与 daemon 时钟不一致时可用于倒计时。`/healthz` 无需认证也会返回协议版本。

可选的 `daemon.info.buildRevision` 表示 mogud 构建时的 Git 短修订号，本地有改动时追加 `-dirty`。缺少构建信息时省略此字段。判断兼容性时用 `protocol`。

### 能力协商

协议 16 已包含现有全部方法和事件。`daemon.info.features` 为 `[]`，可选的 `client.enableFeatures` 请求返回 `{"features":[]}`，无需协商。后端和路由的实际可用性仍有差异。协议版本不匹配时，握手会拒绝连接，不通过能力协商回退。

## 客户端的典型流程

不同标识符各有用途。

| 标识符 | 使用范围 |
| --- | --- |
| 帧的 `id` | 在本连接内匹配一次请求和响应。 |
| `logicalId` | 重连同一 daemon 后重开原会话。 |
| `session` | 临时句柄，用于订阅和操作当前会话。 |
| `operationId` | 丢失响应后查询原提交的回执。 |
| `bindingEpoch` | 保护针对特定写者代次的操作。 |

### 1. 发现

- `sessions.live`：daemon 上当前正在运行的会话（有 agent 进程）。
- `sessions.list` `{"cwd":"...","limit":N}`：磁盘上的会话历史，最新的在前；两个字段都可省略。可由 daemon 分页和搜索（见[列表与重开](#列表与重开)）。
- `projects.list`：命名的项目目录。置顶项目在前，其余按最近使用排在前（`lastUsed` 降序；相同值保持存储顺序）。所有 `projects.*` 回复和 `projects.changed` 都用这个顺序；它只是发送列表的顺序，不改变存储文件中的顺序。`sessions.dirs`：最近使用的目录。
- 项目引用使用名称和目录的组合。同一目录可用不同名称。新增或改名造成重复、修改时引用有歧义，或写入后列表会超过 4 MiB 时，返回 `bad_request`，保留原列表。

全局事件会让这些列表保持最新，无需轮询：`sessions.live`（整体替换）、`sessions.changed`（历史有变化，重新调用 `sessions.list`）和 `projects.changed`（整体替换）。

#### 列表与重开

`logicalId` 是 Mogu 分配的持久会话 ID，不同于后端的原生 ID 和临时句柄 `session`。每个新会话只对应一个后端实例上的一个原生会话。

- **读列表。** 关注 `logicalId`、可选的 `parentLogicalId`、实例 `source`、`availability` 和各实例的 `discovery` 进度。`storage_changed` 表示原路径已被另一 inode 替换，不是 `missing`。
- **翻页或刷新。** 沿用查询条件，把 `next` 作为下一页的 `cursor`。列表代次或查询条件变化时（`unavailable/list_changed`），从第一页重取。`refresh:true` 发起异步重扫；收到 `sessions.changed` 后重新获取列表。目录发现不依赖会话分页。
- **重开。** 调用 `session.open` 时，`logicalId` 和 `file` 二选一。首次显式打开文件可用 `file`，重开用 `logicalId`。返回的 `session` 只是临时句柄。
- **只读历史。** 列表、打开和订阅均不获取写者。
- **子会话。** `SessionInfo` 和 `SessionSummary` 中可选的 `delegatedBy` 指向同一 daemon 上派发任务的父会话的 `logicalId`。它不同于分支关系 `parentLogicalId`，不表示继承历史。普通列表在计数和分页前排除子会话，旧版永久删除父会话时保留的子会话除外。这些行仍带 `delegatedBy`。目录建议仍排除所有子会话。按 `logicalIds` 定位、归档和 `sessions.live` 仍可查到子会话。将实时子任务的运行和待处理状态显示在父行，打开子会话时使用它自己的 `logicalId`。
- **隐藏会话。** 快照及 `sessions.live` 用可选的 `hidden:true` 标记已隐藏会话。运行中的隐藏会话仍在 `sessions.live` 中，但不在侧栏单独列出。隐藏的子会话有待审批或待回答的请求时，优先从父行进入；父行不可用时只显示不带会话标题的应答入口。打开请求不会取消归档。隐藏或恢复会话会更新历史列表和运行中会话行，不停止写者、不改原生历史。

- **索引列表。** 传 `indexed:true`，daemon 只查会话索引和内存中的标题，不等待原生历史，默认每页 20 条；传 `query` 或 `source` 即启用。不传 `indexed` 时，每页 200 条，同步读取标题。`total` 是当前目录筛选条件、`hidden`、`query`、`source` 下的全部匹配数，`0` 也返回。搜索不含对话正文，也不持久化正文。即使已有索引别名，后台也会尽力补齐缺失的原生名称和搜索摘要：`titlesPending:true` 表示仍在加载，下次 `sessions.changed` 后搜索可能命中更多。超大搜索的后台预算有上限，尚未加载标题的会话可能漏匹配。续页游标同时绑定筛选条件和匹配结果，变化时返回 `list_changed`，从第一页重取。

`sessions.list {"byLastUser":true}` 按最近一条已确认送达的用户消息的发送时间倒序排列。仅适用于普通列表，可搭配 `indexed` 及 `cwd` 或 `projectCwd`，不能与 `query`、`source` 或 `logicalIds` 同用。翻页时保持排序方式不变。发送时间已知的会话排在前面，未知的排在后面，按 `modified` 倒序排列。

`byLastUser` 分页的 `SessionSummary` 和 `sessions.live` 的 `SessionInfo` 均可返回 `lastUserAt`，表示原始派发时间（Unix 毫秒），未知时省略。助手输出和回合结束不会更新该时间。

`sessions.list {"projectCwd":"/app"}` 按单个项目路径匹配已记录的 `projectCwd` 或实际 `cwd`。可选的 `projectCwd` 不能与 `cwd` 或 `logicalIds` 同用。单传 `cwd` 仍只精确匹配实际目录。列表和搜索翻页时保持项目、筛选条件和页大小不变。

`SessionInfo` 和 `SessionSummary` 的 `projectCwd` 可省略，缺省按 `cwd` 处理。最近会话、当前项目历史和实时列表都按上述任一路径匹配。通过 `session.fork` 创建的分叉继承原会话的项目归属。删除工作树不会清除索引中的归属；不为独立管理的原生工作树会话推断归属。

用 `sessions.list {"delegatedBy":"parent-id"}` 跨项目分页读取已发布的直属子会话，包括已归档的会话。尚在创建中的会话不进入分页结果，也不计入总数。此查询隐含 `indexed`，只允许搭配 `indexed`、`limit` 和 `cursor`。子会话可选的 `lastDispatch` 是最近一次派发的已记录结果（`completed`、`failed` 或 `interrupted`），缺省表示没有已知终态。优先显示实时活动和待处理请求，空闲本身不代表成功。

可传 `sessions.list {"logicalIds":["id1","id2"]}`，批量读取不同项目中最多 200 个会话的摘要。此参数只能与 `indexed` 组合。只返回可见且未隐藏的会话。客户端按 `logicalId` 匹配，忽略不在请求中的行。读取摘要不打开会话。

#### 改名、删除与隐藏

`sessions.rename` 接受 `logicalId,name`，有公开文件路径的会话也可用 `file,name`。所有后端都只设置 Mogu 索引中的别名，运行中也可改名，不停止写者、不写入原生历史。

自协议 15 起，`SessionInfo` 和 `SessionSummary` 不再返回混合的 `name`。始终返回 `indexName`（索引别名，含子会话的初始 `title`）、`nativeName`（已知的原生名称）和 `title`，缺失时为空字符串。原生改名只更新 `nativeName`，不会覆盖或清除 `indexName`。`mogud` 按 `indexName`、`nativeName`、首条可见且有文字的用户消息的顺序生成 `title`。仅消息回退合并空白并限制为 100 个 Unicode 码点（含省略号）。客户端直接显示 `title`，为空时显示本地化占位文字；历史列表中的 `firstMessage` 是独立的搜索摘要。重连不会补录离线期间的原生改名。

`sessions.delete {logicalId}` 删除任一 Pi 实例上的单一 Pi 原生历史；无 `file` 的行以 `nativeDelete` 提示此能力。此提示表示会话形态，不保证当前可删。无论按 `file` 还是 `logicalId` 删除，`force` 都不能绕过忙碌或未决操作检查；拒绝时不中止运行，可返回 `busy` 或 `unavailable`（例如 `writer_busy`、`native_mutation_unavailable`）。删除须先确认已绑定的写者空闲。按 `logicalId` 或 `file` 删除默认 Pi 实例的单原生会话时，核对的是确切成员、文件身份、未决操作及写者是否空闲。

若单原生 Pi 会话的 `.jsonl` 已丢失，仍可用 `sessions.delete` 永久删除该条目。列表中已确认缺失的条目不再提供旧路径，而以 `nativeDelete` 提示按 `logicalId` 删除；归档条目用 `archivedId`。缓存的默认 Pi `file` 必须唯一匹配一条未归档记录才能用于清理缺失条目。原实例须在核实原存储根目录后确认文件缺失。仅凭列表状态、根目录不可用、符号链接、文件替换或权限错误不能判定缺失。若仍有写者或未决操作，即使 `force` 也会拒绝。成功后仅在索引中标记永久删除，保留归属和回执，不删除任何文件。

若要**仅在会话仍归档时删除**，对每个已确认的会话分别发送 `sessions.delete {"archivedId":"…"}`，值取该行的 `logicalId`。不要同时传 `file`、`logicalId` 或 `force`。daemon 会在取得与 `sessions.restore` 相同的互斥预留后复核归档状态；若会话已可见，返回 `unavailable/delete_changed`。原生删除限制与 `deleteAll` 确认要求不变。禁止改用其他寻址方式重试。

对于 Codex 会话，若所选行或会话元数据带有 `deleteAll`，应先告知用户将永久删除**所有原生会话及 Codex 派生的所有子线程**。用户确认后发送 `sessions.delete {"logicalId":"…","deleteAll":"…"}`，原样回传该行的值。不要传 `file`，也不要从当前路由推断删除范围。缺少确认值时，这类会话仍返回 `unavailable/hide_only`。成员变化后旧值失效（`delete_changed`），需刷新再确认。

Antigravity CLI 也使用上述 `deleteAll` 确认，须提示原生命令可能一并删除派生的子代理会话。daemon 只把所选会话的完整 ID 传给 `agy conversations clean --yes`，不预览，也不要求整个存储空闲。对已存在的会话，只有命令成功且目标数据库已不存在才记录删除。若已归档会话的数据库已缺失，daemon 不执行命令，仅在确认该 ID 的摘要和上传目录也不存在时清除归档项。命令失败时仍可能已移除部分数据。结果无法确认时返回 `delete_unknown`，并阻止该会话写入或再次删除，直到重启 `mogud`。

删除前，daemon 核对会话归属和未决操作。若持有目标会话的写者，必须先确认其空闲并正常释放。没有驻留写者时，Antigravity CLI 由原生命令决定能否清理，daemon 不另查原生空闲标记。旧 Codex 不支持删除且尚未删除任何成员时返回 `hide_only`；若 Codex 因分支或附属线程仍引用历史而拒绝删除，则返回 `delete_referenced`。两种情况下客户端均可另行询问是否隐藏。若收到 `delete_partial`，已确认删除的成员不会再删，刷新并重新确认后可删除剩余成员。若收到 `delete_unknown`，需核查原生历史，切勿自动重试。部分删除或结果未知时，原句柄可收到 `session.closed`（`history_changed`）。全部删除成功后，会话不再出现在普通或已隐藏列表中。

**直属子会话。** 永久删除父会话时必定删除全部直属子会话（按 `delegatedBy`，包括已归档的会话和原生子线程，不含 `parentLogicalId` 分叉）。确认前用与 `sessions.delete` 相同的寻址参数（`file`、`logicalId` 或 `archivedId`）和 `deleteAll` 调用只读的 `sessions.deletePreview`。无子会话时返回 `{}`，否则返回 `deleteSubagents`、`subagentCount` 和可选的 `subagentWorktreeCount`。

在一次永久删除确认中说明子会话和独占工作树数量，警告未提交的修改和未跟踪的文件会丢失。确认后保持寻址方式和 `deleteAll` 不变，原样回传 `deleteSubagents`。它绑定成员集合与已核实的工作树身份。缺失或不匹配（含空预览后新增子会话）时返回 `conflict`（`reason:"subagents_changed"`），须刷新并重新确认。批量清空归档不得自动代为确认。

daemon 先检查整组会话的写者是否忙碌、是否有未决操作、是否允许删除，再先删子会话，最后删父会话。这不是原子操作：遇到 `delete_partial` 或 `delete_unknown` 要停止并核对剩余历史，不得自动重试。

单条 `sessions.delete`（含 `archivedId`）可选传 `removeWorktree`：仅在用户明确确认后，原样回传所选会话的 `cwd`，不得使用当前标签页的目录或用于批量清空。「删除工作树」只控制父会话自己的工作树，默认不勾选。单独删除子会话时不提供此选项。只有 `deleteSubagents` 才授权移除经核实为派发创建的独占工作树，不包括与父会话共享的目录。

仅当原生历史确实删除且会话删除完整成功后，daemon 才按索引中的 `projectCwd` 和 `cwd` 核验路径与 Git 关联，排除主工作树，并执行 `git worktree remove --force`。先复核子工作树，再复核父工作树；跳过共享或无法核实的目录。不检查本地改动，不删除分支。未涉及任何工作树清理时成功返回 `{}`。若 `subagentWorktreesIncomplete` 为真，需提示用户部分已确认的子工作树无法确认移除结果。仅在请求了 `removeWorktree` 时读取 `worktreeRemoved`，结果为 `{"worktreeRemoved":true}` 或 `{"worktreeRemoved":false}`。后者表示会话已删除，但工作树移除跳过或失败（包括仅确认历史缺失），不要重试删除会话。

`sessions.hide`、`sessions.restore` 接受 `logicalId`，通过 `sessions.list({"hidden":true})` 查找隐藏项。隐藏不会删除原生文件，也不会撤销当前订阅者尚可回答的审批。答复须带当前对话框 ID 和绑定代次。对已隐藏的 Pi 会话，daemon 必须先核验归属和投递状态、确认写者空闲，才能停机删除。恢复会话后以刷新的操作授权为准。

#### Git 工作树

`worktrees.list {cwd}` 只检查 daemon 主机上的指定绝对目录，解析符号链接但不向上查找。非 Git 工作树根目录（包括普通子目录、裸仓库）返回 `{"worktrees":[]}`。否则返回 `{worktrees,defaultDir?}`，跳过裸仓库、可清理或失效的记录。**指定的工作树排第一**，即使它是链接工作树。每项为 `{cwd,branch?,head?}`：实际绝对路径、短分支名（分离 HEAD 时省略）、提交哈希（首次提交前省略）。`defaultDir` 指向 daemon 状态目录下的 `worktrees/`（通常为 `~/.config/mogu/worktrees`）。列出工作树不会创建该目录。未配置状态目录时省略此字段，创建时必须指定 `path`。最多返回指定工作树和另外 256 个，超限报错，不截断。

`worktrees.create {cwd,name,base?,branch?,path?}` 要求同样的工作树根目录，成功直接返回新工作树对象。达到上述上限后不能再创建。

- `name` 必填且不能全为空白，只能是单个目录名，不得为 `.`、`..` 或 `.git`。名称、可选参数均禁用控制字符。
- `base` 默认取指定工作树的 `HEAD`，必须在本地解析为提交。`branch` 默认取 `name`，必须是新的合法分支名，不得为 `HEAD` 或与已有分支发生层级冲突。两者均不得以 `-` 开头。
- `path` 默认为 `defaultDir/name`，必须是规范的绝对路径，目标不得存在（包括符号链接）。解析已有父目录的符号链接后，不得含 `.git` 路径段，也不得等于或位于本仓库已登记的工作树路径内。

创建会补建父目录、新建目标目录和无上游分支并检出文件，不创建项目或会话。禁用 Git 钩子和远程拉取；无法排除 smudge/process 过滤器时拒绝创建。每个 daemon 最多并发 4 个列表请求（5 秒）、1 个创建请求（60 秒），满载返回 `busy`。目录不存在返回 `not_found`，参数无效或超限为 `bad_request`，分支或路径冲突为 `conflict`，Git 或文件操作失败可返回 `backend`；不透传 Git 输出。

断线不会取消已受理的创建。失败可能留下部分改动；收到 `unknown`、超时或丢失回复时，**不要自动重试或清理**。重新列出工作树并核查分支和路径后再决定。

### 2. 获取会话句柄

`SessionInfo.session` 是可能被回收的临时句柄。请保留 daemon 标识和 `logicalId` 供重开使用。

在 `meta.working` 中，`turn` 是本次运行的模型调用次数，不是会话历史轮数。零表示未知，客户端应省略该项。可选字段 `lineOnly` 为真时，统计只显示在运行状态行，不附到最近的回复上，因为请求结束时可能没有对应的消息。Antigravity CLI 的 `input`（含缓存读取）和 `output` 是本次请求的累计快照，不是增量或上下文占用量。终态快照替换实时值。用量不代表投递确认。

可选的 `SessionInfo.workingStartedAt` 是当前这轮运行的开始时间（daemon 时钟的 Unix 毫秒）。它随 `sessions.live` 下发，客户端不订阅会话也能显示运行时长；请用 `daemon.info.now` 得到的时钟偏差校正。没有进行中的运行时不出现。daemon 不会为了推进时间而推送更新。

可选的 `daemon.info.backends` 映射（`map[string]view.BackendIdentity`，按该 daemon 上的后端实例 ID 索引）发布仅供展示的视觉标识元数据（`name`、`short`、`logo`），不含凭据、存储根目录或原始配置；查找时务必限定在对应源 daemon 的 `daemon.info` 内。在原生历史尚未发布、尚未填充 `SessionInfo.source` 的运行中会话上，可选的 `SessionInfo.backendId` 标明所属后端实例，以便客户端无需按模型推断也不会误将其视为已保存会话。

- 新建路由会话时，先把草稿保存在本地。首次发送时通过 `models.preview` 选择可用路由，按[路由提交](#路由提交)用 `cwd` 和 `routeId` 调用 `session.new`。
- 打开历史时，用 `{"logicalId":"…"}` 调用 `session.open`。

`session.new` 和 `session.open` 都返回 `{"session":{...SessionInfo...}}`。冷开不启动写者。如果现有句柄已持有写者，重开时直接加入该句柄的实时视图，不重读原生历史。刚结束的一轮可能随后通过 `Patch` 到达。

- **未选路由。** 可用会话不会仅因此变为 `readOnly`。在标签内选路由。
- **`readOnly`。** 表示写者或会话不可用。仅更改实例 ID、驱动和存储根目录不变时，核验通过的历史仍可按原 `logicalId` 冷读。此时 `source` 可为新实例且 `availability` 为 `available`，但用新实例的路由提交会返回 `unavailable/history_unavailable`，`session.handoff` 返回 `unavailable/handoff_unverified`。两者都不会启动写者。
- **`unavailable/binding_changed`。** 请求期间原生绑定发生变化。如果写者或写入屏障阻止旧句柄退役，打开请求立即失败，不等待。可按 `logicalId` 重开并重新订阅，不据此判断输入是否送达。

### 3. 订阅并跟随

聊天投影省略可确认来源的内部回报和成功的派发工具活动，保留用户输入、助手回复、错误及需要用户处理的请求。订阅快照、补丁、历史分页和条目分块使用同一投影。只有可见的用户消息可以作为分叉目标。客户端不要按正文过滤消息，也不要因隐藏了原生条目而自行调整索引。

`session.subscribe` `{"session":"<句柄>","maxBytes":65536,"toolDisplay":true}` 返回**快照**（Snapshot）：某个版本的会话元数据和最近的条目窗口。以下为节选（`…` 表示省略的内容）：

```text
{"id":4,"result":{
  "revision":3,
  "meta":{"session":"X5ND…","title":"Fix the login bug","cwd":"/home/me/project","phase":"live","status":"idle","busy":false,
          "model":{"id":"fixture-model","provider":"test","contextWindow":200000},"thinking":"medium",
          "stats":{…},"working":{…},"messageCount":7, …},
  "items":[{"id":"e0/0","role":"user","text":"Hello","messageIndex":1}, …]
}}
```

`meta` 是会话状态（`SessionMeta`：状态、模型、`pendingOperations`、待答对话框、Git 状态等），`items` 是以展示条目（`view.Item`）表示的对话记录。

当前写者能将 `user` 条目关联到一次提交时，可在条目上附带 `operationId`（字符串）。客户端在条目实际显示后（包括延后加载完成后）只替换同一操作的本地回显。不要按正文或附件匹配，后端可能同时改写两者。此提示可能缺失，例如重读历史时；它不是回执、投递证据或分叉游标。

**先完整校验 `session.patch`，再改本地状态。** 按订阅句柄找到对应的快照。以下任一检查失败，保留快照原样，**重新订阅**以获取新快照。

1. `windowReset` 必须缺省或为 false，`itemBase` 非负（默认 0），`revision` 恰好等于当前修订号加一。
2. 若有 `items`，从绝对索引 `start` 起计算替换后的尾部。起点为负、起点与当前末尾之间有空洞，或替换后末尾落在 `itemBase` 之前，均为无效补丁。分页快照跳过替换内容中早于窗口起点的条目。空列表表示截断尾部。
3. 按**替换后**的条目检查 `deltas`。负索引无效，早于 `itemBase` 的非负索引跳过。其余索引按 `index - itemBase` 定位，必须命中 ID 匹配的已加载条目，且不能是占位条目或工具摘要。

通过后按顺序应用：若有 `meta` 则整体替换，若有尾部则替换尾部，再依次为适用的增量追加 `text` 和 `thinking`，最后更新 `revision`。

以下示例从修订号 6 开始，索引 8 已有条目 `live-2/0`，接下来连续收到两个补丁。

```jsonl
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":8,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

参考实现见 [`Snapshot.Apply`](../internal/proto/apply.go)。若返回 `ErrResync`，重新订阅并用新快照替换本地状态。

**历史分页。** 若省略 `maxBytes` 或传 0，默认预算为 64 KiB。预算针对编码后的对话条目，不包括元数据，也不是整条 WebSocket 消息的大小上限。快照的 `itemBase` 是首个返回条目的绝对索引，缺省为 0。

- 滚动到已加载历史的顶部时，以当前起点作为右开边界 `before`，调用 `session.history`，参数为 `{session,before,revision,maxBytes}`。结果 `{revision,itemBase,items}` 覆盖紧邻的区间 `[itemBase,before)`。仅当会话、版本和边界仍匹配时才把这一页插到前面；版本过期会产生冲突，应丢弃旧页，不能混合版本。起点为 0 即已到头。
- 单条数据超过页预算时，用带 `deferredBytes` 的占位条目表示。若预算有余，不带卡片的占位条目可在 `text` 中预览用户消息的开头或助手、工具输出的末尾。它仍是占位条目，不能在预览上追加增量，也不能将预览拼入原文。需要查看原文时调用 `session.itemChunk`，传 `{session,index,revision,offset}`（条目绝对索引，字节偏移从 0 开始）。每次响应为 `{revision,data,next,done}`。将每块 `data` 分别按 Base64 解码并拼接字节，以下一个偏移量 `next` 继续；直到 `done` 才把完整字节解析为原条目的 JSON。不能拼接不同版本的分块。`deferredBytes` 正是这些拼接字节的长度，包含其中完整的 `display`。启用 `toolDisplay` 时，工具的占位条目（包括运行中工具）可带由原条目求出的紧凑 `display`，不含 `detail`。此时，条目的 `toolName` 和 `toolId` 能完整放入页预算时也会一并下发；放不下的标识直接省略，绝不截断，并优先保留卡片和条目 `id`。完整条目加载期间，有紧凑卡片时应以它替代已缓存的旧卡片。没有紧凑卡片时，占位条目不带工具标识。
- 分页订阅可再加 `"lazyToolDetails":true`，已结束的工具（包括有工具视图的工具）以摘要下发：`toolSummary: true`、参数摘要 `toolHint`、`text` 中的短输出预览，以及标识、状态和来源字段；不含参数、详情、附件和思考内容。快照、历史页和补丁都按摘要大小计入预算，大段 Bash 输出、文件内容或 Diff 不再占满一页。摘要不是 `deferredBytes` 占位，也不预告完整大小。运行中的工具在分页预算内实时推送。若整个替换补丁超出预算，即使运行中的工具单独放得下，也可用 `deferredBytes` 占位条目表示它，保留后续条目。工具结束后，后续补丁会将其替换为摘要。仅在用户展开或查看原生详情时，以条目绝对索引和当前版本调用同一个 `session.itemChunk` 读取原文。客户端可缓存完整条目并代替摘要显示，直到补丁替换该条目或重新订阅。
- 补丁索引始终是绝对索引；访问本地已加载条目时需减去当前起点。若收到 `windowReset: true`，不要应用补丁，而应带相同预算重新订阅。同一版本的各客户端可以加载不同长度的历史。

#### 声明式工具视图

在**每次** `session.subscribe` 中请求 `toolDisplay:true`，包括重新订阅；`session.history` 和 `session.itemChunk` 不用传。省略时即使插件已运行也没有 `display`。

快照、替换补丁、历史页及分块重组后的完整工具项可带 daemon 求值后的 [`display`](../internal/view/tool_display.go)。例如，延迟加载的摘要中该字段的值可以是：

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- `plugin` 标识来源：已启用插件的 ID，或保留值 `@host`，表示 [mogud 内置模板](tool-views.zh-CN.md#worker-与内置模板)。不要把 `@host` 当作可列出或可配置的插件。其余字段可选。`expanded` 建议初始展开状态；`title`、`badge` 是文本片段数组；`blocks` 是卡片正文。当前工具卡片设置 `genericDetail:true`，保留宿主原生工具详情；即使是完整项，也不预先生成 `detail` 或命名页面。卡片或列表行可带 `timer:{startedAt,finishedAt?}`，单位为 Unix 毫秒。没有结束时间时由客户端本地计时。
- 每个片段含 `text`，可选 `tone`（`default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`）和布尔值 `bold`、`italic`、`underline`、`strike`、`code`，按顺序拼接。块的 `kind` 为 `line`、`heading`、`text` 或 `field` 时用 `spans`（字段另有纯文本 `label`）；`code`、`output`、`markdown` 用字符串 `text`；`section` 用 `label`、嵌套 `blocks` 和初始折叠状态 `collapsed`；`list` 用 `rows`。`button` 用 `label` 标注按钮。`omitted` 是裁掉的文本行数或省略的匹配行数。
- 列表行可含 `spans`、`meta`（也是片段数组）、可选的 `marker`（片段数组，前置标记或图标；拼接文本精确为 `[loading]`、不含多余空白时，客户端改显示主题色加载动效，不能动画时可静态回退，与工具名或 `markerLabel` 无关；其它位置的该文本按原样显示）、`markerLabel`（纯文本，作为标记的读屏和悬停标签，不额外显示）、`hint`（片段数组，标题后可截短的附加信息，不影响命名视图标题）、`timer` 和嵌套的 `blocks`。`collapsed:true` 让行内块初始折叠。
- 一律按不可信文本处理。仅 `markdown` 支持行内斜体、粗体、删除线和代码；不执行 HTML、链接、终端控制序列或命令。跳过未知类型，保留真实工具名、错误状态和查看原始结果的入口。客户端不需要模板、回调或桥调用指令。缺失或不可用时按原有方式展示。

**分页与替换。** daemon 对原始数据应用[生效的声明](tool-views.zh-CN.md)。原生数据和历史仍是事实来源。卡片编码后限 8 KiB，可截短文本，无效、空或超预算的卡片会被舍弃。展示数据也计入分页预算。页预算不足时可去掉卡片。摘要或占位条目只要带有可操作的卡片，就能读取命名视图；`session.itemChunk` 仍用于读取原条目，不返回命名页面。替换时不能合并旧视图。输出变化可能让追加变成尾部替换，变更或停用插件也可能刷新已加载的项。照常处理 `windowReset` 并使被替换项的完整缓存失效。

**读取单个命名视图。** 本连接订阅时指定了 `toolDisplay:true`，用户才可从工具卡片的行或按钮调用 `session.toolView`。四个字段都必填：已订阅的 `session`、当前 `bindingEpoch`（**即使为 0 也必传**）、`item` = 父项 `view.Item.ID`（线上字段 `id`，不是 `toolId`）、`target` = 该控件的不透明 `action.id`。不能把行号、`key` 或页面名当作目标。以下标识仅作示例：

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]}}}
```

这是只读快照，不是新订阅。加载历史或渲染卡片不会触发命名读取或点击操作。daemon 每次读取都重新核验订阅、历史读取权限和写者代次，从完整原生快照定位唯一父项，重新求值当前卡片。目标绑定注册代次、会话、父项、命名视图和稳定键；写者代次单独校验。读取不调用 Lua 回调，也不启动写者。缺少必填字段返回 `bad_request`；无权访问或目标过期返回 `not_found`。整个结果编码后最多 **64 KiB**，文本可截短；`unavailable` 且原因为 `budget_exceeded` 或 `too_large` 表示无法返回该视图。

- `open` 是 `container:"inspector"` 的只读 [PluginView](#插件命令面板)。
- 页面打开期间合并父项更新，弱网下避免并发重复读取同一目标，丢弃目标或绑定已变化的应答。断线重连后先重新订阅。只有确认是同一 daemon、逻辑会话、插件和父项，且新卡片上有唯一匹配的行或按钮 `key`，才能用**当前**目标和代次重读。身份缺失或歧义、目标过期或读取失败时提示不可用，或显示原生详情。恢复时不按位置猜测，也不重放 `plugins.run` 或 `plugins.act`。

**用量不属于展示数据。** 即使客户端省略 `toolDisplay`，Pi [用量声明](tool-views.zh-CN.md#用量投影)也可把实时计数纳入 `meta.working`。请使用 daemon 的统计结果，不要再加上卡片中的数字。内置 `@host` 模板从不计入用量；没有已启用的声明（例如 Pi Worker 示例）时，工具详情中上报的用量不会计入。

#### 原生 Codex 文件变更与未知条目

`fileChange` 工具的完整 `view.Item.arguments` 仍为包含路径和差异的数组。新版 daemon 还保留每项的 `kind`。新增（`add`）和删除（`delete`）的 `diff` 是整份文件内容。修改（`update`）提供统一差异，移动时 `kind.move_path` 给出目标路径，原路径也要保留。旧版条目没有类型时，仍可展示已提供的差异文本。

`details.status` 可区分拒绝、失败和中断。请结合条目的结果与错误标记判断是否成功。审批过程中实时补丁可能被替换。`details.deferred` 为真时等待历史加载大补丁。没有文本输出时，已结束的工具可在 `text` 中提供简短结果并置 `details.summary` 为真，客户端展示结构化结果时可省去重复摘要。惰性工具摘要仍需加载完整条目才能显示差异。

原生历史中每个未知条目单独保留一行 `custom`，文字包含 `[unsupported Codex item]`、可安全展示的简短类型名以及在原轮次内的位置（从 1 开始）。不透传原始载荷。

#### 会话扩展视图

当前 daemon 不从 `tool_result` 或 `extension_state` 填充 `SessionMeta.extensions`。工具卡片不依赖该字段。

`SessionMeta.extensions` 是可选的有序视图数组，只发送给该会话的订阅者。无需额外的 WebSocket 订阅。首次快照可能尚无视图；收到新的 `meta` 时整体替换，省略数组即清空。没有 `meta` 的 Patch 保持原值。示例数组元素：

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` 标识数据流，`renderer` 由本地插件声明，不能由数据指定。跳过未知渲染器和格式错误的视图。官方 Web 和 TUI 不显示任何渲染器（包括 `todos`），该字段和格式保留给兼容和第三方客户端。有效的 `todos` 视图包含 `steps` 数组，每项的 `id` 为唯一非空字符串，`goal` 为非空字符串，`status` 为 `pending`、`in_progress` 或 `completed`；空数组表示没有步骤。所有后端文本都应按不可信纯文本处理。

### 4. 操作

路由输入使用 [`session.submit`](#路由提交)。只展示最新 `meta.actions` 授权的操作。查询命令、压缩、交接和分叉时，用 `target` 回传当前显示的 `phase`、`bindingEpoch`，以拒绝过期请求。

| 方法 | 参数 | 作用 |
| --- | --- | --- |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | 中止当前运行。即使是纯 Pi 句柄也可指定所显示的写者代次和正在运行的操作 ID。不匹配时不停止任何内容，返回 `unavailable`，原因分别为 `stale_binding` 或 `stale_operation`。两者均省略时，请求作用于当前运行。仅向调用方返回 `{}` 或 `{"draft":string}`。确认中止后，Pi 可返回尚未处理的引导和后续文字（按此顺序，以空行分隔）。将其放在原输入框的现有草稿之前，由用户决定是否重发，不自动提交。投递回执不变。 |
| `session.compact` | `{"session","instructions"?,"target"?}` | 在现有活跃、空闲且已发布的写者上压缩上下文。冷会话与未发布草稿会直接返回 `unavailable`，不会启动写者。Pi 可传 `instructions`；Codex 不支持自定义说明，请省略该字段。每个会话同时最多只允许一个活跃压缩操作，重复或不兼容的并发请求会立即返回 `busy` 而不排队。压缩完成后才返回成功。 |
| `session.models` | `{"session"}` | 列出当前会话所属后端实例的模型 |
| `session.handoff` | `{"session","targetBackend","target"?}` | 为另一个就绪后端实例只读准备脱敏 Markdown 交接草稿（见[交接摘要](#交接摘要)） |
| `session.commands` | `{"session","target"?}` | agent 提供的斜杠命令 |

进度通过补丁报告，而不是通过响应。补丁可能先于触发它的请求的响应到达。

#### 路由提交

协议支持不保证已登录、模型可用或本次交接获准。

**选路由并创建会话**

草稿从 `models.preview` 读取 `routes`，已有会话从 `session.models` 读取（`session.models` 仅返回当前会话所属后端实例的路由）。把 `routeId` 当作不透明标识。新草稿未明确选模时，TUI 和 Web 各自在 `available: true` 的路由中查找用户在此 daemon 上次手动选中的 `routeId`。没有匹配项时，按返回顺序选第一条可用路由，不覆盖原记录。交接草稿的这两步都限于 `targetBackend`。不得静默替换用户已明确选定的路由。

用 `session.new {cwd,routeId,thinking?,projectCwd?}` 创建会话，无需客户端操作 ID。创建失败或未收到应答时，保留原项目、工作树、文字和图片，等用户决定是否重试。不要自动重放 `session.new`，也不要在缺少会话身份时提交输入。

使用关联的 [Git 工作树](#git-工作树)时，`projectCwd` 传所选项目工作树根目录的绝对路径，`cwd` 传 `worktrees.list` 返回的另一棵工作树的规范路径。普通会话可省略 `projectCwd` 或传与 `cwd` 相同的值。客户端首次发送时无需重新发现工作树。启动新写者前，daemon 会核实 `cwd` 仍是该项目登记的另一棵工作树；不匹配时返回 `bad_request`，不创建会话。此检查不会锁定外部 Git 或文件系统操作。

- 模型、思考档位和速度偏好只保存在客户端。每次 `session.submit` 直接指定可用的 `routeId`；可选的 `thinking` 必须来自 `routes[].thinking`，仅当 `routes[].images` 为真时才可附图。客户端之间无需协调选择版本。
- 校验已选实例时，`unavailable/model_catalog_timeout` 和 `unavailable/model_catalog_unavailable` 表示未能核实模型目录，与 `route_unavailable` 不同，不能据此认定模型已下架。不会改投其他路由或自动重发。
- 可选的 `routes[].speeds` 列出模型支持的速度档位。只有启动新轮次时可指定 `session.submit.speed`，其值必须来自该路由的列表。省略时继承后端设置，`normal` 显式请求标准速度。发送前重新核验模型能力。实时的 `SessionMeta.model` 与 `SessionMeta.thinking` 描述后端状态，而非客户端偏好。`SessionMeta.speed` 仅在核实实时速度后提供。

**提交输入**

`session.submit {session,operationId,routeId,text,images?,speed?,handoff?,thinking?}` 在当前会话所属后端实例上直接发送。显式提交交接草稿时设置 `handoff:true`，通知据此省略 `turn.input`，无需解析可编辑的 Markdown 正文。提交前先看随会话修订号 `revision` 一起发布的两项可选提示：

- `switchState` 描述路由状态（`preparing`、`dispatching`、`blocked` 或 `unknown`）。缺省时不要推断状态或写入许可。
- `activeRoute`、`activeThinking` 表示运行中请求的路由和思考档位。运行中发送必须完全匹配（包括未指定档位），不得带 `speed`。路由或档位不符、忙且不能注入时，daemon 在写入前拒绝，不更改设置。

空闲时启动新轮次；运行中由后端原生注入，不保证命中特定轮次。daemon 不保存等待发送的输入，中止也不会建立队列。若 Pi 扩展命令或输入钩子已处理输入（`handled`），操作直接变为 `completed`，不产生历史条目。跨实例延续工作使用显式 [`session.handoff`](#交接摘要)，不再改写操作回执。

**发送与恢复输入**

按 `Enter` 或点击发送后清空输入框。若在尝试 `session.submit` 前失败（如 `session.new` 失败），直接在本地恢复输入。恢复时用原文和图片覆盖原标签页中的新草稿，不提示冲突。

本地提交送达情况不明时，Web 和 TUI 提示一次并恢复原文、图片和交接草稿。仅查不到回执时不提示也不恢复。只有 `session.submit` 拒绝时的 `Error` 或终态为 `failed`、`interrupted_unsent` 的 `OperationStatus` 明确带有 `notDelivered:true`，才能判定未送达。该字段为可选的 `boolean`，不能凭原因名、传输错误文本或状态推断。明确未送达时，即使此前已提示过送达情况不明，也要恢复输入并提示一次原因。重复回执不得覆盖后续编辑。后端已接受后，结果不明时提示一次；无论结果不明还是轮次失败，都不恢复输入。两端均不自动确认或重发。

Codex 通过 `turn/steer` 携带 `expectedTurnId`；Pi 使用 `streamingBehavior: 'steer'`，原生 `queued` 应答表示后端接收，不是 Mogu 队列。忙时追加若收到无轮次 ID 的 `started` 应答，不沿用前一轮的结果，可能保留为 `accepted/terminal_unknown`。agy 在同一会话再发 `session/prompt`，两次 RPC 分别返回结果。不能普遍保证输入命中特定轮次。

**断线后查回执**

`operations.get` 和 `operations.acknowledge` 只处理 `session.submit` 回执，传入内部创建记录的 ID 时返回 `not_found`。重连后，按**原操作 ID** 调用 `operations.get {operationId}` 查询未决回执。用 `logicalId` 重开会话；订阅者还可收到 `session.operationChanged`。相同提交 ID 和相同请求返回已有状态；同 ID 不同内容会冲突。恢复不重发输入。

- 区分 `accepted`、`completed`、`failed`、`interrupted_unsent` 和 `unknown`。`accepted` 且原因为 `terminal_unknown`，不能证明已完成。
- 操作应答、`session.operationChanged` 与 `meta.pendingOperations` 可带同一操作 ID 单调不减的 `seq`。忽略较小序号；任一方缺省或为零时按原逻辑处理。
- `operations.acknowledge {operationId}` 只记录用户已知悉不确定结果，不重发输入，也不解除独立的尾部围栏或授予下一次写入许可。

只读恢复示例：[minimal-client](../examples/minimal-client/main.go)。提供已配对连接参数，把 `MOGU_OPERATION_ID` 设为**原操作 ID**。示例查询回执，检查返回的 `operationId` 与查询一致且 `state` 非空。它不提交输入。旧服务端、查询错误或 `not_found` 都不是重试许可。更换服务端版本前参阅[停写、备份与恢复](configuration.zh-CN.md#停写备份与恢复)。

**判断写入为何被阻止**

- 对 `session.submit`，`unavailable/reconciliation_required` 表示派发前已拒绝。若为 `unknown/reconciliation_required`，则登记操作后无法确认回执，原生后端可能已接受。按原操作查询，不自动重发。
- `pendingOperations` 和 `switchState` 仍可能反映不确定状态。旧提交的结果不明或确认后保留的尾部围栏本身不阻止使用不同 `operationId` 的新 `session.submit`。写者安全与创建检查仍然适用，其他操作的限制不变。

恢复时按实际派发的原生会话检查回执，持有空闲证明至提交。

- Pi 须核对成员、文件身份和稳定分支。对 `accepted/terminal_unknown`，已消费的用户记录须在活动分支同一轮运行内按派发顺序分别对应各次提交。不能借用后续独立派发、跳过的分支或归属有歧义的结果。各用户记录时间须有序且不早于对应的派发时间（未保存时取登记时间）；尾部助手消息时间须不早于它们且不在未来。`stop` 或 `length` 记 `completed`，`error` 记 `failed/turn_failed`，`aborted` 记 `failed/interrupted`。分支已核验且空闲但证据不足时也记 `failed/interrupted`，不证明实际未完成或未送达；以原生历史为准。历史不可读（包括分支文件超过 512 MiB 或单条 JSONL 记录超过 256 MiB）时保留围栏。
- Codex 按持久化的轮次 ID 对账，不按线程尾猜测。写者退出且冷读核验成功后，`completed` 记 `completed`，`failed` 记 `failed/turn_failed`，`interrupted` 或仍非终态的轮次记 `failed/interrupted`。找不到该轮，或成功状态与该轮自身的错误矛盾时，不能结算已接受的发送。线程级 `systemError` 既不证明轮次结果，也不证明空闲。

空闲且历史可重读时可以释放已 acknowledge 的 submit 围栏，仅 acknowledge 不解锁。空闲对账不会改写未经人工确认的 `unknown`。已结算的发送不再出现在 `meta.pendingOperations`。已确认回执仍为 `acknowledged`，操作可在解除围栏前就从 `meta.pendingOperations` 消失。核验成功且没有其他屏障时可发送新输入，旧输入不重发。

#### 交接摘要

每个逻辑会话永久归属单一后端实例。向可写会话提交其他实例的路由时，`session.submit` 返回 `unavailable/handoff_required`。更改实例 ID 不会转移写入权，见[只读会话](#2-获取会话句柄)。

当 `meta.actions.handoff` 为 `true` 时，客户端可调用 `session.handoff {"session","targetBackend","target"?}` 显式准备跨后端草稿。daemon 读取源会话经核验一致的历史快照，返回 `{"targetBackend","cwd","projectCwd"?,"text"}`，其中 `text` 为以 `## Current Request` 结尾、受容量上限约束的 Markdown 摘要：

1. `session.handoff` 严格只读：不启动目标写者、不创建会话、不提交 prompt，也不修改源会话。每个会话同时最多执行一个 `session.handoff` 请求（并发请求直接返回 `unavailable/handoff_busy`），受服务端有界并发约束，并在请求方断开或会话退出时及时取消。
2. 客户端须核验返回的 `targetBackend` 与请求一致，并将 `text` 填入可编辑的「新会话」草稿（若已有未发送草稿应先提醒确认取消或覆盖），同时固定 `targetBackend`（及 `cwd` / `projectCwd`），目标不可用时不得回退到其他后端的模型。仅在用户核对并显式提交后，客户端才在目标后端调用 `session.new` 和 `session.submit`（带上 `handoff:true`）；最终发出的首条消息按普通用户消息渲染即可。
3. 复制的历史会静默遮住常见凭据值并保留普通词语；遇到续行或转义导致凭据边界不明确时，将该条历史消息替换为 `[redacted]`。被拒时返回 `unavailable`，可能的原因包括 `handoff_unsupported`、`handoff_target_unavailable`、`handoff_busy`、`handoff_empty`、`handoff_budget`、`handoff_credential_material`、`handoff_unextractable_text`、`handoff_unverified` 或 `cwd_changed`。

### 5. 回答对话框

agent 中运行的扩展可以向用户提问。待回答的问题出现在 `meta.dialogs` 中（`Dialog`：`id`、`method` 为 `select` | `confirm` | `input` | `editor`、`title`、`message`、`options`、`timeoutMs` 等）。用 `session.dialog` 回答，回传当前订阅的一次性对话框 ID 和绑定代次，不能用原生请求 ID：

```json
{"id":9,"method":"session.dialog","params":{"session":"X5ND…","dialog":"<dialog id>","bindingEpoch":1,"value":"Option A"}}
```

`select`、`input`、`editor` 用 `value`，`confirm` 用 `confirmed`（`true`/`false`），任何对话框都可以发送 `"cancelled":true`。任一已订阅的客户端都可以回答，先答先得，答完后该对话框从所有客户端的 `meta.dialogs` 中消失。`session.notify` 和 `session.editor` 事件分别携带扩展通知和“设置输入框文本”的请求。`session.notify`（`session`、`level` = `info` | `warning` | `error`、`message`）可能带可选的 `code` 和 `params`，`params` 只含该 `code` 所需的值，客户端可据此用自己的语言显示。`message` 始终存在，在没有 `code` 或 `code` 未知时作为回退；`params` 中的值（路径、原因、错误信息）原样显示。所有 `code` 见 `internal/view/notice.go`；新增 `code` 不改变协议版本。

`select` 或 `input` 表单可带 `questionnaire` 快照。可选的顶层 `message` 提供跨页展示的整体说明；按 `questions` 展示分题标签、题目、可选说明（`optionDescriptions`）和已保存答案。`active` 从 0 开始；当题数大于 1 且 `active` 等于 `questions.length` 时表示核对页，仅有一题时无核对页（`active` 固定为 `0`）。每次 `session.dialog` 只传一种动作：用 `"page":0` 切页（不保存），或用 `"answer":{"choices":["选项 A"],"custom":["自填内容"]}` 保存当前题。`choices` 必须照传该题所给选项，`custom` 传用户输入的原文（若题目带 `noCustom: true` 则不可提交 `custom`）。单选或文本题只答一项；`multiSelect` 可答多项，最多 64 项且不能重复；若题目带 `optional: true`，可发送空答案 `"answer":{}` 跳过或清空，否则不能为空。切页或保存后，所有订阅者都会收到新对话框 ID，每一步先答先得。

单题问卷保存当前题后会直接提交给后端，无需核对页；若校验不通过，会以新对话框 ID 原地重发该题并在 `problem` 给出提示。多题问卷的核对页应展示全部答案并允许逐题修改；未答完或校验不通过时没有 `submit`，如有 `problem` 应显示提示；须等用户显式确认后才把当前核对页的 `submit` 字符串作为 `value` 发送，不要默认选中。取消会丢弃整组答案。也可按普通对话框的 `method` 用 `value` 逐题回答。

原生后端请求须先订阅会话。回答须显式给出选项，同时回传所见的 `bindingEpoch` 和不透明对话框 ID；它们不是原生 RPC ID。断线重连后以新订阅的快照为准，不重放旧答案。撤销、超时或换代后的请求不能批准。如果 Pi 在写者启动期间就已结束该轮，对应请求在启动事件回放时也不能答复，即使后续轮次复用了原生 ID。仅当能证明答复未写出且请求仍待答时，才用新 ID 再次展示。收到 `unknown` 不得重试。路由 Pi 的错误只暴露固定分类，应答及 `session.notify` 不含原生错误原文。

Codex 答复的截止时间也覆盖等待写锁和写入管道的过程。超时仍可发送拒绝。若送达结果不明，不得重复批准。

受支持的原生 Codex 与 Antigravity CLI 审批（`confirm` 或 `select`）可能带 `"trustSession":true`。客户端提供非默认的「信任此会话」。发送 `"trustSession":true` 及会话、对话框和 `bindingEpoch`，不带 `value`、`confirmed` 或 `cancelled`。daemon 拒绝未提供该操作或格式异常的授权。Codex 原生的会话内指定命令或主机授权独立保留（Antigravity CLI 的 `allow_always` 等持久化选项从不暴露或发送）。

仅在当前请求一次性批准成功后，daemon 才在当前进程内存中授予该逻辑会话信任（不写入磁盘，也不共享给其他会话）。daemon 对该逻辑会话内待处理及后续受支持审批逐次提交一次性批准，跨客户端且在空闲回收写者重开后仍有效，直至 daemon 重启（或删除会话）。已有人答复、已撤回、已过期的请求、多 `allow_once` 歧义或异常选项请求、非活跃轮次请求及普通提问除外。命令、联网、文件修改和权限请求可能影响工作目录外的资源。持久化的自动审批规则仅能在 daemon 主机的 [mogud.json](configuration.zh-CN.md#mogudjson) 中配置，优先级为：顶层全局 `trustAll` / `trustedDirectories`（最高，覆盖所有接入审批信任的后端类型），其次按后端类型的 `backendTrust.<kind>`（`trustAll` / `trustedDirectories`）。

客户端按 `method` 选择对话框。`title` 和 `placeholder` 只用于展示，不承载协议。Codex 原生 `item/tool/requestUserInput` 与 Antigravity CLI 原生 ACP `elicitation/create`（`mode: "form"`）均转换为带 `questionnaire` 快照的通用 `select` 或 `input` 对话框（支持单题与多题）。`input` 的 `options` 为建议项，可选原文或自由输入；`select` 只能选候选项。不支持的请求（如密文/密码字段、URL 表单或复杂嵌套 Schema）会被拒绝；异步助手消息不会打开对话框或触发用户输入。

### 6. 离开

- `session.unsubscribe` `{"session"}`：本客户端不再订阅该会话。退订和断线都不会停止正在执行的任务，也不会重置写者的空闲计时。
- `session.close` `{"session","force"?}`：为**所有**客户端停止 agent。忙碌会话需要 `"force":true`。即使是纯 Pi 句柄，强制关闭可带所显示的 `bindingEpoch`。写者代次已变化时不停止任何内容，返回 `unavailable/stale_binding`；省略代次则保持原行为。若强制关闭抢先于正在核验空闲的普通 Pi 关闭，后者返回 `unavailable/stale_binding`，不执行停止。控制器释放写者期间或按 `logicalId` 的原生删除尚未完成时，并发关闭返回 `unavailable/binding_closing`。强制关闭后等待原生进程退出时，其他订阅者仍可读历史，但新写入被拒。有序退出（包括空闲回收）期间，发给该会话的请求在进程退出后按顺序应答；最多等待 32 个请求（参数合计 16 MiB），超出的返回 `unavailable/binding_closing`。其他会话的请求不受延迟。某个请求等待 daemon 读取会话索引时，以及会话正忙、尚未处理已收到的请求时，适用同样的上限，发给该会话的超出部分返回 `busy`。写者清理失败返回 `unavailable/cleanup_pending` 并保持写入屏障。未能确认结果的在途发送保留不确定状态，不会自动重发。
- 即使仍有订阅者，daemon 也会尝试回收前台持续空闲的写者。默认空闲满 `2h` 回收；全局空闲写者超过 `20` 个时，优先回收最早空闲且已满 `1h` 的写者。`--idle-timeout=0` 禁用两种自动回收。订阅和读取历史不延长时限。daemon 复查前台运行、待答对话框和未结算操作，无法确认前台空闲时保留写者。普通关闭和自动回收还检查 Codex 原生命令生命周期和已加载线程。命令尚无匹配的完成事件、子线程忙或检查结果不确定时保留写者，不阻塞前台结算。Pi RPC 没有通用后台任务清单。检查不解析工具输出，原生协议不可见的后台任务仍可能被中断。该会话从 `sessions.live` 消失；已保存会话的订阅者保留原句柄，状态转为 `cold`。下次写入时重新启动写者。
- `session.closed` 表示句柄已失效（例如会话被删除，或无对话的会话已停止）。后续请求若返回 `not_found`，丢弃旧句柄。
- `daemon.shutdown` 请求关闭整个 daemon，影响所有客户端。仅在用户明确要求停服时调用。

**恢复界面：** 若会话仍在，按 `logicalId` [重开](#列表与重开)。重新订阅并替换本地快照。按原操作 ID 查询未决回执，不重放输入。

### 7. 从某一轮分叉

**Codex**：`entry` 传转录中用户消息的完整条目 ID，不是原生轮次 ID：

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"<user-item-id>"}}
```

daemon 使用 `thread/fork` 和 `lastTurnId` 保留截至所选已完成原生轮次结束的全部历史。需要支持指定轮次的 Codex 版本，仅支持归属已核实的单一 Codex 历史。结果包含 `nativeId`、`name`、`cwd`、`turn`，`file`、`parentFile` 为空字符串，另有新会话的 `logicalId` 和源会话的 `parentLogicalId`。核对父会话与请求来源一致后，以新的 `logicalId` 调用 `session.open` 冷打开，不传文件路径。历史列表按父子关系展示分支。

**Pi**：会话必须可见、支持分叉，且归属实例已授权分叉，当前分支的历史可核实。用该轮的用户消息指定：`entry` 是该消息在转录中的条目 `id`（只给 `/` 之前的部分也可以）。

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

- **最后一条用户消息**：会话必须空闲。即使助手没有回复、回复被中止或出错，或有工具调用尚无结果，daemon 也会原样复制当前分支的全部已保存内容。
- **更早的用户消息**：只复制到下一条用户消息之前，不含该消息。所选轮次必须有完整的助手回复，且所有工具调用都已有结果。

新文件写在源文件旁（权限 `0600`，不会覆盖已有文件），头部带 `parentSession`（源文件路径）与 Mogu 自己的 `moguFork` 字段，新会话命名为 `[n]<源会话名>`，`n` 在同一项目内递增。源会话不受影响：文件只读不写，除 `get_entries` 外不向它的 agent 发送任何命令，正在运行的一轮照常运行。不会启动 agent，也不返回句柄。返回 `logicalId` 时按此 ID 打开，否则用返回的 `file`。所有连接还会收到 `sessions.changed`。

Pi 和 Codex 都支持冷分叉，不要求源会话已有运行中的写者。Pi 有驻留写者时通过它读取历史，后一轮流式输出期间也可分叉之前已完成的轮次；否则直接读文件。原生后端报告写者忙时返回 `read_only`，不检测其他进程的写入。常见的 `unavailable` 原因如下：

| `reason` | 含义 |
| --- | --- |
| `unsupported_fork` | 当前会话或后端不支持该分叉 |
| `delivery_unknown` | 可能已创建分支；请查看历史列表，不要自动重试 |
| `fork_busy_turn` | 该轮仍在运行（会话空闲后可以分叉最后一轮） |
| `fork_incomplete_reply` | 较早的 Pi 轮次缺少完整回复或有工具调用尚无结果，或所选 Codex 轮次未成功完成 |
| `fork_changed` | 读取期间对话发生了变化，或当前正在执行压缩/打开写者（并发 `session.fork` 立即返回 `unavailable` / `fork_changed` 而非 `busy` 且不排队），请重新选择 |
| `fork_no_turn` | `entry` 不是该会话的用户消息 |
| `fork_failed` | 读取源会话或创建分支失败，详情见 `message` |

## 其他订阅与数据

以下功能不要求先打开会话，按需实现即可（仅发消息的脚本可全部跳过）：[插件命令与侧栏卡片](#插件命令与侧栏卡片) · [命令面板](#插件命令面板) · [卡片操作](#插件卡片操作) · [会话摘要](#会话摘要) · [侧栏与底栏](#插件侧栏与底栏) · [插件设置](#插件设置) · [后端工具设置](#后端工具设置) · [子会话设置](#子会话设置) · [套餐额度设置](#套餐额度设置) · [文件预览](#助手回复中的文件预览) · [重载、额度、账号与主机查询](#其他功能与兼容性)。

### 插件命令与侧栏卡片

**读取命令。** `daemon.info.pluginCommands` 列出完整命令名（`pluginId.command`），省略时视为空列表。列表变化时，`plugins.commandsChanged` 向所有连接发送完整的新列表。按顺序应用 `daemon.info` 应答之后收到的事件。`{"commands":[]}` 清空列表。

```json
{"event":"plugins.commandsChanged","data":{"commands":["demo.inspect"]}}
```

**执行命令。** 调用 `plugins.run` 时传入完整 `name` 和可选的纯文本 `args`。只有发起者收到结果。将 `notify` 显示为提示，将 `editor` 作为未发送草稿，不得自动提交或当作命令执行。超时、出错或断线可能导致结果不明，不要自动重发。

**在客户端解析斜杠命令。** 插件 ID 须匹配 `[a-z][a-zA-Z0-9_-]{0,31}`，命令局部名须匹配 `[\p{L}\p{N}_-]{1,32}`，两者均区分大小写（例如 `notes.记录` 合法）。线上始终使用完整名 `id.name`。官方客户端接受短名写法 `/name [args]`，也可用 `/id.name [args]` 指定插件。

- 优先级依次为客户端内置命令、插件命令、Pi 命令。
- 多个插件注册同一短名时，保留草稿，不发送，并提示改用 `/id.name`。
- 重载移除的命令名只在当前连接内继续保留。重连后，未知斜杠命令可能照旧交给 Pi。旧写法 `/plugin:id.name` 必须始终拦截，即使命令未知，也不能将其参数作为提示词发送。

**发现组件。** `daemon.info.pluginWidgets` 列出运行中插件注册的侧栏条目（`sidebar`）和会话摘要（`summary`），即使暂无可见数据也会列出。见 `proto.PluginWidget`。用 `(kind, id)` 标识每一项，完整 ID 为 `pluginId.name`。忽略未知类型，标题按普通文本净化。此列表不含正文或操作。

**渲染侧栏卡片。** 侧栏条目使用 [`view.PluginCard`](../internal/view/plugin_cards.go)，都带有 `id`、`title` 和兼容文本 `text`。用有效的 `blocks` **替代**兼容文本。不支持或校验失败时只显示纯文本，不提供操作。内容为空时，该卡片从快照中消失。

**共用块。** 卡片和[命令视图](#插件命令面板)与工具卡片共用 [`DisplayBlock` 和 `DisplayRow`](../internal/view/tool_display.go)，不下发模板。文本块用 `spans` 或纯文本 `text`。`section`、`list` 可嵌套块。`meter` 的 `percent` 为 0–100（保留零值），`resetAt` 用 Unix 毫秒。`table` 的同名字段是矩形字符串矩阵，侧栏不使用表格。只有容器可用 `tabs`。标签切换和折叠在本地完成；跨快照保留状态用稳定的 `key`，不用位置。

**可选的行内样式。** 卡片和面板的 `heading`、`text`、`meter` 块可用 `spans` 修饰 `text`；底栏详情行只能修饰 `value`。原纯文本始终保留。标题、按钮标签、表格单元格和数值不变；样式不能创建操作或改变 `checked` 的语义。

例如 `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`。只接受 1–64 个非空文本片段，顺序拼接必须恰好等于净化后的原文，否则按原文显示。布尔样式限 `bold`、`italic`、`strike`、`underline`、`code`，可选 `tone` 限 `default`、`muted`、`accent`、`success`、`warning`、`danger`。仅 daemon 解析 Lua 显式提供的行内 `markdown`；客户端将文本视为不可信的字面量，不解析 Markdown、HTML、CSS 或 ANSI 控制序列。样式和底栏展示选项不新增能力标记或 RPC。

### 插件命令面板

从已订阅会话发起 `plugins.run` 还可同时传入 `session` 和当前显示的 `bindingEpoch`（即使为零也要传）。在草稿页时省略两者。`plugins.act` 不传这两个字段。

```json
{"id":23,"method":"plugins.run","params":{"name":"demo.inspect","session":"s1","bindingEpoch":0}}
```

**一次性结果。** 两个方法都只向发起者返回 `proto.PluginRunResult`。可选的 `open` 是 [`view.PluginView`](../internal/view/tool_display.go)，包含 `container`（`modal` 或 `inspector`）、`title` 和 `blocks`。命令或操作返回的视图只读，JSON 编码后最多 256 KiB。容器不注册操作，也不进入会话或订阅状态。

仅在发起调用的视图仍是当前视图时展示结果。浏览、选择、滚动均在本地完成。忽略不支持的视图，保留 `notify` 和 `editor`。使用原生控件，不执行插件渲染代码。切换视图、绑定变化或断线后丢弃迟到的应答；不要为了重新打开视图而再次执行命令。

[可选快照](plugins.zh-CN.md#命令面板与快照)是 Lua 命令的输入，不是客户端字段。客户端不能选择数据提供方或指定其参数。daemon 在提供数据前核对订阅、代次和历史读取权限。快照不可用时，命令仍可返回降级内容。

### 插件卡片操作

侧栏块卡片的 `action` 是块或行的主操作，行上的 `actions` 是独立的次操作。即使只显示 `icon`，也用 `label` 作为无障碍名称。缺少 `checked` 表示不是清单行；`false` 才是未勾选。勾选状态和样式都不授予操作权限。不要把文本当作命令，或把工具卡片的目标发给 `plugins.act`。

**触发已发布的操作。** 只有用户明确点击时，才在提供卡片的连接上发送 `proto.PluginActParams`。侧栏工作区和对话可能位于不同主机。传入当前 `cardId`，将所选控件的不透明 ID 作为 `actionId`。本次调用不传命令名或参数。

```json
{"id":24,"method":"plugins.act","params":{"cardId":"todo.tasks","actionId":"opaque-action"}}
```

daemon 在执行时根据已发布的快照解析命令或专用回调及其参数，对过期、不匹配或只读的目标返回 `backend`。回调名和参数不离开 daemon。未变化的控件可保留 ID；每次更新仍要整体替换卡片。条目消失、重载或重启后，不按行号、标签或旧 ID 恢复点击。等待应答期间防止重复触发，收到新快照后再更新勾选状态或计数。

返回 `proto.PluginRunResult`，仅对操作发起者生效。填入 `editor` 前须确认仍在原主机、原标签，输入框为空且未被编辑。禁止自动发送。断线、超时或失败时不要自动重试。侧栏变化通过 `plugins.sidebarChanged` 分发，插件存储文件不通过协议暴露。

### 会话摘要

只要 `daemon.info.pluginWidgets` 有 `kind:"summary"` 就提供入口，草稿页也不例外。按 `plugins.changed.widgets` 整体替换注册表。仅在有注册且会话已订阅时请求数据。

按注册顺序和 ID 匹配卡片。草稿页或成功读取后缺少对应卡片时，使用注册标题和可选的纯文本 `emptyText`，未指定则略过该项。请求出错时不展示占位内容。可选的 `countRows:true` 让单列表标题显示总行数（含省略行）而非完成进度，占位时显示零。

`session.summary` 是一次只读请求，不建立新订阅。发送当前的 `{session, bindingEpoch}`（零也必传）。缺参返回 `bad_request`；本连接未订阅该会话、无历史读取权限或绑定过期时返回 `not_found`。结果 `{revision, cards}` 标明实际读取的快照版本，整组替换只读 `PluginCard`（`id`、`title`、`blocks`，`text` 可为空）。结果最多 256 KiB。无数据或已无注册时 `cards:[]` 清空旧卡片。

`plugins.summaryChanged` 向所有已认证连接发送 `{}`，仅提示插件状态可能过期，不含会话数据。打开面板时读取，打开期间合并该事件和会话更新后按需重读；切换会话、绑定或注册表后丢弃旧响应。

### 插件侧栏与底栏

**读取和渲染侧栏条目。** `daemon.info.pluginSidebar` 列出当前侧栏正文条目，复用 `view.PluginCard`（含 `blocks` 和兼容文本 `text`），按完整 `id`（`pluginId.name`）排序。省略即无条目。仅已发布的控件可触发操作。按其他后端文本一样净化，不渲染 HTML、Markdown 或终端控制符。

**读取和渲染底栏。** `daemon.info.pluginFooter` 是可选的 `view.PluginFooter`，固定在侧栏底部，不是正文卡片。`variant` 默认 `compact`，`minimal` 只概括首项百分比和其余项数；`popover` 默认 `hover`。

- 单项指标为 `{"label","short"?,"logo"?,"percent","tone"?,"resetAt"?}`，底栏最多有 8 项。`percent` 的范围是 0–100，`tone` 为空、`"warning"` 或 `"danger"`。可选的 `logo` 是可信的符号化展示资源引用（`[a-z0-9][a-z0-9-]{0,31}`，绝非原始 SVG 或 URL）；Web 客户端在底栏紧凑指标（中性色图标配下方百分比）与详情浮窗中仅解析本地内置图标（未知或缺失时回退为中性色仪表图标）；TUI 在紧凑模式中将非空 `short` 渲染在百分比之前（`minimal` 模式或极窄宽度下省略 `short`）。
- 底栏随快照携带最多 64 行 `details`（`view.PluginFooterDetail`），只在自己的弹层中列于指标之后，不在主视图显示，也不从另一处补齐。每行有单行 `label`（≤128 字节）和 `value`（≤64 字节），可选的行级 `tone`、`resetAt` 与指标相同。只有详情时，若 `popover` 不是 `none`，底栏显示不带百分比的中性入口。
- 底栏支持 `popover`：`hover` 悬停预览，也可点击或点按固定；`click` 只在点击或点按时打开；`none` 无弹层。打开、固定、滚动和关闭均在本地完成，不调用插件或请求数据。
- 中文界面优先使用 `titleZh`。指标颜色只看 `tone`。`resetAt` 为 Unix 毫秒，按 daemon 时钟计算重置时间。
- 如果未提供底栏，此处不显示内容。daemon 内置的额度底栏与插件侧栏条目相互独立，不从插件中选择底栏。按收到的快照渲染，不回退到 `usage.plans`。

**整体替换条目和底栏。** `plugins.sidebarChanged` 向所有已认证连接发送完整状态，包括 `{"items":[...]}` 和可选的 `footer`。`{"items":[]}` 清空列表（不是裸数组），省略 `footer` 清空底栏。daemon 可合并快速发生的中间变化，但总会发送最终状态。在 `daemon.info` 应答之后收到事件，以事件为准。

两处内容均属于侧栏当前显示的工作区 daemon 主机，而不是当前对话所在的主机。

### 插件设置

**列出插件。** `plugins.list`（无参数）返回按 `id` 排序的 `proto.PluginList`。列表包含 daemon 的 `plugins/` 目录中有安全源码的插件（每次最多读取 256 个目录项），以及所有已配置或正在运行的插件，即使源码缺失或超出扫描上限。列出插件时可在没有宿主 API 的隔离 VM 中求值受限的 Lua 声明，不执行 `onLoad` 或 `onUnload`，也不订阅额度或触发采集。

每项 `proto.PluginInfo` 包含 `id` 和以下设置及状态：

- 从应答中读取 `name`、`description`、`descriptionZh` 和 `version`。名称缺失时用 ID，简介可为空。简体中文界面优先使用非空的 `descriptionZh`。展示文本一律按不可信内容处理，操作请求仍使用精确的 `id`。
- `enabled` 表示已列入 `mogud.json`，`active` 表示正在运行。`available` 表示源码安全且可读，不保证能成功加载。
- 可选的 `PluginInfo.toolViews` 列出运行中插件声明的 `driver:tool` 键，不含模板，也不保证选中。卡片和用量分别按键取插件 ID 字典序第一名。覆盖卡片不会替换用量声明。

**版本与重载能力。** `proto.PluginInfo` 的可选字段 `version` 和 `activeVersion` 分别表示文件版本和运行版本，缺失表示未知。即使版本号一致，也应通过 `sourceChanged` 和 `configChanged` 判断变化。配置不可读时后者也为真。最近一次加载失败可设置 `loadError` 为 `source`、`config`、`compile`、`setup` 或 `load`。`setup` 仍是初始化（`onLoad`）失败的协议代码。运行中的插件保留加载时的展示信息，直到成功替换。协议不返回指纹、私有配置或原始 Lua 报错。

**重载单个插件。** 用 `plugins.reload` 发送 `{"id":"todo"}`（`proto.PluginReloadParams`）。ID 必须已在 daemon 配置中启用。操作只替换该插件的 VM，对所有客户端生效，不改写启用列表，其他插件继续运行。成功返回 `proto.PluginList`。替换失败时保留已有 VM。失败或收到 `plugins.changed` 后重新读取 `plugins.list`。操作结果未知时禁止自动重试。

**启用或停用插件。** `plugins.setEnabled`（如 `{"id":"todo","enabled":true}`）设置目标状态，不是切换，`enabled` 必填。设置对所有客户端生效，不会安装缺失的源码，也不接受路径、源码或其他配置。daemon 更新自己 `mogud.json` 的 `plugins` 列表；随后只启动或停止该插件，其他 VM 继续运行。应答为更新后的 `PluginList`。

**刷新列表与恢复。** 插件变更或重载后，所有已认证连接都可能收到 `plugins.changed`。额度设置变更使用 `usage.settingsChanged`。若客户端正在显示插件列表，应重新获取 `plugins.list`。事件带有 `widgets` 数组时，用它整份替换 `daemon.info.pluginWidgets`，`[]` 清空注册信息。没有该字段时保持原值。修改结果不明时，重新获取列表，不要自动重发。

### 后端工具设置

`backend.tools`（无参数）列出已注册后端的实例及保存的禁用项。没有 `pending`、`customNames: false` 且 `tools: []` 的实例为只读，无法通过 Mogu 禁用工具；这时 `disabledTools` 为 `[]`，不删除原有偏好。`backend.setToolDisabled` 只接受 `{"instanceId":"work","tool":"bash","disabled":true}` 这三个字段；传 `false` 可撤销该禁用项。写入按单项幂等设置目标状态。两个方法都返回完整快照，例如：

```json
{"instances":[{"instanceId":"work","label":"Work","tools":["read","bash"],"customNames":true,"disabledTools":["bash"]}]}
```

列表为空也返回数组。以 `instanceId` 标识实例，`label` 仅供展示。工具名区分大小写，须完整匹配 `^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`。`customNames` 为 false 时只接受 `tools` 中的名称，为 true 时该列表仅供参考。参数错误、未知实例、不支持的工具或每实例超过 128 个禁用项返回 `bad_request`。请求队列已满返回 `busy`，设置无法读取或保存返回 `unavailable`。

必需的原生 Hook 尚不可用时，改用可选对象 `pending` 中的 `tools`、`customNames` 和 `disabledTools` 展示和编辑禁用项，并标记为待生效。顶层同名字段分别保持 `[]`、`false` 和 `[]`，让旧客户端只读，避免误报为已禁用。普通工具开关不会修改原生文件。

仅支持管理的实例返回 `hook`：`path` 为 daemon 主机上的完整路径；`installed` 表示条目匹配，不保证实际拦截。未返回 `problem` 时可安装或卸载。`conflict`（同名条目不匹配）、`unavailable`（无法安全修改）或未知问题均禁用两项操作。`runtime_missing` 时只允许卸载已安装的条目。

`backend.setToolHook` 只接受 `{"instanceId":"work","action":"install","confirmPath":"/home/work/.gemini/config/hooks.json"}` 这三个字段，卸载时改用 `"action":"uninstall"`。发送前须展示主机、完整路径、备份方式及共享文件的影响，并要求明确确认（默认取消）。原样回传展示的 `hook.path`，目标和模板由 daemon 决定。不支持的实例、字段错误或路径不匹配返回 `bad_request`；无法安全修改返回 `unavailable`。成功时返回完整的 `BackendTools` 快照。操作幂等，替换前备份已有文件，只增删匹配的内置条目。共用文件的实例共享 Hook 状态，不共享禁用项。

设置在新建或恢复会话进程时生效，不改变运行中的进程。列表不是实时工具清单，也不是权限边界。实际发生变更时，所有已认证连接（包括调用方）都会收到 `{"event":"backend.toolsChanged","data":{}}`。收到通知或写入结果未确认时，用 `backend.tools` 重新读取。

### 子会话设置

`delegates.list`（无参数）返回当前 daemon 供新写者使用的派发配置，不是会话列表。两个方法都返回按名称排序的完整快照，空列表为 `{"profiles":[]}`。每个[配置](configuration.zh-CN.md#子会话配置)包含字符串字段 `name`、`backend`（已启用的实例 ID）、`model`、`description` 和可选的 `thinking`。

`delegates.update` 修改 `mogud.json` 中的单个配置。只传 `after` 表示新增，同时传 `before` 和 `after` 表示原子编辑或重命名，只传 `before` 表示删除。不使用的字段须省略，不传 `null`。新增示例：

```json
{"after":{"name":"review","backend":"work","model":"provider/model","description":"Review code changes"},"cwd":"/work/project"}
```

从 `models.preview` 返回的可用路由中选择模型。可选的 `cwd` 用于校验 `after`，不写入配置。删除不查询模型。须提交用户开始编辑时的完整原值 `before`，不可替换为新读到的值。原值不匹配、名称冲突或磁盘上的 `delegates` 已被手动修改时返回 `conflict`。运行中的写者仍使用原配置展示和调用工具。

实际变更时，所有已认证客户端（包括调用方）都会收到 `{"event":"delegates.changed","data":{}}`。收到通知或写入结果未确认时，用 `delegates.list` 重新读取，不自动重放写入。

### 套餐额度设置

这些 RPC 管理整个 daemon 各后端实例的套餐额度，使用 daemon 主机的登录账号，不是会话或插件命令。偏好对所有客户端生效。三个方法都不会订阅或退订本连接的 `usage.changed`。

- `usage.settings`（无参数）读取当前设置，不请求刷新额度。
- `usage.setEnabled` 传 `{"enabled":true}` 开启内置额度采集与展示，传 `{"enabled":false}` 关闭。各来源的偏好保留。
- `usage.setSource` 例如传 `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`，只改这一项，总开关关闭时也能设置。两个写方法都持久化目标状态，而非翻转。

三者均返回完整的 `proto.UsageSettings`：`available` 表示能否修改设置，`enabled` 是已保存的总开关，`sources` 是数组（可为空）。`available:false` 时只读展示已保存的偏好。尤其是 `--no-plan-usage` 会停止所有额度读取（包括直接订阅的轮询），`sources` 和 `usage.plans` 返回的 `plans` 均为空数组，但不重置偏好。状态不安全或不一致也可能导致无法写入。

#### 配置额度来源

每个 `proto.UsageSource` 含 `instanceId`、`provider`、`item`、仅供显示的 `label` 和独立的 `enabled`（默认开启）。原样回传当前列表中的三元组，不按标签匹配或自行构造条目。目录只列实际上报过的项，不按提供方预填。停止轮询时仍可列出此前发现的项。读取失败会清空实时值但保留目录；成功上报会替换该组全部条目，包括用空列表清空。

daemon 按 `(instanceId, provider)` 分组轮询。例如，Pi 与原生 Codex 的 `openai-codex` 分属不同组，同一 Pi 实例的 Claude 和 Fable 则共用 `anthropic` 组。内置采集开启且可用时，若组内尚无已知项就请求该组以发现来源，有已知项时只要任一项开启就继续请求。关闭单项只从内置底栏 过滤该项，不改变上游响应。关闭组内全部已知项后，内置采集不再请求该组。直接订阅 `usage.plans` 会独立请求**所有组**，不受这些过滤条件影响。渲染侧栏不需要直接订阅。

**校验与恢复。** 严格按示例传字段，`enabled` 必须是布尔值。字段缺失、重复、多余、大小写或类型错误，以及未知来源三元组都返回 `bad_request`。`instanceId` 和 `provider` 匹配 `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`，`item` 匹配 `[A-Za-z0-9._-]{1,96}`。daemon 禁用采集时写入可返回 `unavailable`，保存失败返回 `backend`。来源校验在前，未列出的三元组仍返回 `bad_request`。每个连接最多有八个待处理的额度设置请求，超出返回 `busy`。结果不明时重新读取，不重放写请求。

**刷新。** 偏好或来源目录变化时，daemon 向所有已认证连接（含调用方）发送 `{"event":"usage.settingsChanged","data":{}}`，无需订阅。写入相同状态不会触发此事件。若正在展示设置，重新读取 `usage.settings`；事件不含设置或额度读数。不要依赖 `plugins.changed` 感知来源变化。

### 助手回复中的文件预览

用户点击后才调用 `fs.preview`。传入本连接已订阅的会话、当前显示的 `bindingEpoch`（**即使为 0 也必传**）和路径。daemon 在回复前再次核验权限、订阅、工作目录和绑定。不能指定草稿工作目录，也不会启动写者。

- 可传绝对路径或相对于会话工作目录的路径（最多 4096 字节），允许 `..` 和隐藏路径分量。回复中的 `path` 为规范化的相对路径，以会话工作目录为基准，可能以 `../` 开头。
- 工作目录只用于解析路径，不限制访问范围。已认证并符合订阅要求的客户端可请求 daemon 运行用户能读取的受支持文件，包括其他项目、状态目录和后端存储中的文件。仅允许硬链接数为 1 的普通文件，路径中不能有符号链接。
- 扩展名须与内容相符。PNG、JPEG、GIF、WebP 最多 8 MiB，单边最多 16,384 像素，总计最多 16,777,216 像素。UTF-8 编码的 HTML、SVG 最多 1 MiB。返回的是不可信的 Base64 编码文件内容，不是 URL。客户端不得直接访问 daemon 主机文件系统。Web 仅将 SVG 作为图片显示，在隔离环境中展示净化后的 HTML，不执行脚本、不联网、不加载关联的本地文件。
- 参数格式错误或缺失返回 `bad_request`；文件不存在、路径或权限受限、订阅或绑定失效统一返回 `not_found`。预览并发已满返回 `busy`。`unavailable` 的 `reason` 为 `too_large`（超过字节上限）或 `unsupported`（包括内容或图片尺寸不合要求）。

### 其他功能与兼容性

- **重载**。`daemon.reload` 不带参数：daemon 重读自己的 `mogud.json` 和已启用插件的源码，只应用 `plugins` 列表（含已启用插件的私有配置，即共享的 `plugins/config.json`）、`planUsage` 与 `handoff.maxBytes`。调用方不能指定路径、源码或配置。结果（`proto.ReloadResult`）列出当前运行的插件 ID（含保留旧版本的插件），并为每个加载失败的插件给出一条脱敏说明。`mogud.json` 无效时返回 `backend` 且不做任何改动；已有重载进行中时返回 `busy`。重载影响所有客户端（插件状态清空，随后照常发送 `plugins.*` 事件），客户端不应自动重试。本机 `SIGHUP` 效果相同。
- **套餐额度**。`usage.plans` 返回所有后端实例的缓存额度（初始可能为空），并以幂等方式订阅本连接；之后的变化以整体替换的 `usage.changed` 只发给订阅者，直到 `usage.unsubscribe`（无参数）或断开连接。直接订阅独立于[套餐额度设置](#套餐额度设置)，不按已保存的开关过滤。没有直接订阅者时，只有内置采集会维持组的轮询。官方客户端不订阅。每条额度（`view.PlanQuota`）标明 `instanceId` 和 `provider`，并可带 `item`：该额度在其 provider 内的稳定键；不含凭据、用户名或账号标识。可选的 `short` 与 `logo` 分别承载终端和 Web 的独立展示元数据。每个上报的窗口和每项点数余额都是独立条目，有各自的 `item`，不合并。可选的 `windowMinutes` 为后端报告的窗口长度（一周为 10080），未知时缺省；`credits` / `unlimitedCredits` 描述点数余额。
- **账号**。`accounts.list`、`accounts.unsubscribe` 与 `accounts.changed` 用法相同。条目是按实例和提供方的公开登录元数据：`driver`、`type`（`oauth` 或 `api_key`）及可选 `username`。用户名或邮箱对所有订阅的客户端可见；密钥、令牌、账号 ID 和文件路径从不发送。
- **daemon 主机辅助功能**还包括 `models.preview` 和 `fs.dirs`（目录补全）。
- **Git 工作区**使用 `fs.git` 按目录查询，不需要会话。默认只返回轻量状态。请求 `withLines:true` 可获得改动文件数和增删行数。同一目录的查询可共享两秒内的缓存。同一文件同时有已暂存和未暂存改动时只计一次。状态列表被截断时（`truncated:true`），改动文件数只是下限。仅当 `linesKnown:true` 时，才可把省略的增删行数按零处理。行数合计已暂存和未暂存的文本差异，排除未跟踪文件和子模块。
- **文件补全**使用 `fs.files`。传入 `session` 使用会话工作目录，草稿将其留空并指定 `cwd`。查询不会启动 Pi。路径相对于搜索根目录，目录名以 `/` 结尾。默认按路径子串匹配，忽略大小写。请求并收到 `fuzzy:true` 时按有序子序列匹配，忽略大小写，文件名优先。未回显时仍按子串匹配处理。
  当前 daemon 最多检查 20,000 个条目。非空模糊查询先排序再截取，空查询保留遍历顺序。`limit` 非正或省略时返回最多 80 项，正数上限为 2,000。结果达到上限时，继续输入应重新查询。工作目录本身可以是符号链接，遍历时不进入其内部的符号链接。同一连接、同一根目录的并发非空模糊查询可共用一次遍历。过载时可能返回 `busy`。客户端只应显示对应标签最新输入的结果。

## 错误

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `bad_request` | 参数无效 | 修正请求 |
| `conflict` | 历史修订号已过期，或操作 ID 与既有请求冲突 | 丢弃过期页并重新同步。操作冲突时先按原 ID 查询回执 |
| `unknown_method` | daemon 不认识该方法 | 视为该功能不可用 |
| `not_found` | 句柄、对话框或文件不存在 | 若是会话句柄：按 `logicalId` 重开 |
| `busy` | 会话或操作正忙 | 等待空闲。只有方法支持且用户确认时才可用 `force`，按 `logicalId` 删除时不能用它绕过安全检查 |
| `read_only` | 当前没有可用写者（原生写者不可用或忙碌）。不检测其他进程的写入 | 以只读方式展示 |
| `backend` | agent 拒绝了命令或执行失败 | 展示错误信息 |
| `unknown` | **结果未知**（超时、agent 退出） | **绝不自动重试**：操作可能已经生效，交给用户决定 |
| `internal` | daemon 内部错误 | 请报告问题 |
| `unavailable` | 无法提供请求的数据；错误对象中可选的 `reason` 说明原因（见[从某一轮分叉](#7-从某一轮分叉)） | 根据 `reason` 说明原因，不要当作操作失败 |

## 兼容性

协议是面向第三方客户端的公开契约：

- **只增不改**。新的方法、事件和字段都以向后兼容的方式加入。同一协议版本内，已有的名称和含义不会改变。
- **忽略不认识的内容**。客户端必须忽略未知字段和未知事件。正因如此，daemon 新增功能时不会破坏你的客户端。
- **可选字段可能缺失**。许多字段为空时会被省略，请把缺失的字段当作零值处理。
- **不兼容变更才升版本**。只有那时 `proto.Version`（以及 `daemon.info` 中的 `protocol`）才会改变。

## 客户端负责什么

- **客户端状态与协议边界。** 标签、未发送草稿、滚动位置、布局与主题等展示状态归客户端；其余全部经公开协议向 `mogud` 获取，不直接读主机文件、不启动 agent（详见[架构：传输方式与状态归属](architecture.zh-CN.md#传输方式与状态归属)）。
- **设备凭据即执行权限。** 持有设备凭据即可让 `mogud` 以其系统用户身份运行 agent 与工具。请像密码一样妥善保管，严禁写入日志或可被记录的 URL。
- **公网传输保护。** 所有 TCP WebSocket 均走[传输加密](#传输加密)，但仍须在跨不可信网络时叠加可信 TLS 反向代理（`wss://`）或 SSH 隧道并完成配对。

## 完整示例

[最小客户端](../examples/minimal-client/main.go)只用 Go 标准库、一个 WebSocket 库和用于加密 TCP 传输的 `github.com/flynn/noise`。它检查协议版本并列出活动会话。设置 `MOGU_OPERATION_ID` 还可查询已有回执。示例不会发送消息。输出到终端前，示例会转义服务端返回的标题、路径和错误信息中的控制字符。

另开终端启动 `bin/mogud`。示例本身不实现 `/pair`，需先按[配对流程](#连接)取得批准后返回给该客户端的设备凭据。PIN 和 `daemon.json` 中的私有 token 均不能用于这里的连接。示例仅接受 `wss://` 或回环地址上的 `ws://`。在仓库根目录用 Bash 执行以下命令。

```bash
(
  read -rs -p 'Device credential: ' MOGU_TOKEN || exit 1
  printf '\n'
  export MOGU_TOKEN MOGU_URL=ws://127.0.0.1:8765/ws
  go run ./examples/minimal-client
)
```

示例输出：

```text
mogud 0.2.1 on myhost (protocol 16)
1 running session(s)
  X5NDXAJYEVRMMM4NLDID6D7MYS  idle     Fix the login bug  (/home/me/project)
```

## 协议索引

协议 `16` 在全部非测试 `internal/proto/*.go` 文件（目前为 [proto.go](../internal/proto/proto.go) 和 [routes.go](../internal/proto/routes.go)）中定义的全部方法、事件与错误码（由 `tests/check-docs.py` 校验）。

| 章节 | 方法 |
| --- | --- |
| [守护进程](#版本检查) | `daemon.info`、`client.enableFeatures`、[`daemon.reload`](#其他功能与兼容性)、[`daemon.shutdown`](#6-离开) |
| [会话列表](#列表与重开) | `sessions.live`、`sessions.list`（`indexName`、`nativeName`、`title`、`projectCwd`、`byLastUser`、`lastUserAt`、`delegatedBy`、`lastDispatch`）、`sessions.dirs` |
| [Git 工作树](#git-工作树) | `worktrees.list`、`worktrees.create` |
| [历史管理](#改名删除与隐藏) | `sessions.rename`、`sessions.delete`（`deleteSubagents`、`subagentCount`、`subagentWorktreeCount`、`removeWorktree`、`worktreeRemoved`、`subagentWorktreesIncomplete`）、`sessions.deletePreview`、`sessions.hide`、`sessions.restore` |
| [项目](#1-发现) | `projects.list`、`projects.add`、`projects.use`、`projects.rename`、`projects.pin`、`projects.delete` |
| [主机查询](#其他功能与兼容性) | `models.preview`、`fs.dirs`、`fs.files`、`fs.git` |
| [文件预览](#助手回复中的文件预览) | `fs.preview` |
| [会话句柄](#2-获取会话句柄) | `session.new`（`projectCwd`）、`session.open` |
| [订阅与历史](#3-订阅并跟随) | `session.subscribe`、`session.history`、`session.itemChunk`（可选 `view.Item.operationId`） |
| [工具视图](#声明式工具视图) | `session.toolView` |
| [路由与恢复](#路由提交) | `session.submit`、[`session.handoff`](#交接摘要)、`operations.get`、`operations.acknowledge` |
| [会话操作](#4-操作) | `session.abort`、`session.compact`、`session.models`、`session.commands` |
| [对话框与问卷](#5-回答对话框) | `session.dialog` |
| [离开](#6-离开) | `session.unsubscribe`、`session.close` |
| [分叉](#7-从某一轮分叉) | `session.fork` |
| [插件命令](#插件命令与侧栏卡片) | `plugins.run` |
| [卡片操作](#插件卡片操作) | `plugins.act` |
| [摘要](#会话摘要) | `session.summary` |
| [插件设置](#插件设置) | `plugins.list`、`plugins.setEnabled`、`plugins.reload` |
| [后端工具](#后端工具设置) | `backend.tools`、`backend.setToolDisabled`、`backend.setToolHook`（`pending`、`hook`） |
| [子会话](#子会话设置) | `delegates.list`、`delegates.update` |
| [套餐设置](#套餐额度设置) | `usage.settings`、`usage.setEnabled`、`usage.setSource` |
| [额度与账号](#其他功能与兼容性) | `usage.plans`、`usage.unsubscribe`、`accounts.list`、`accounts.unsubscribe` |

| 接收方 | 事件 |
| --- | --- |
| 所有连接 | [`sessions.live`、`sessions.changed`、`projects.changed`](#1-发现)、[`usage.settingsChanged`](#套餐额度设置)、[`backend.toolsChanged`](#后端工具设置)、[`delegates.changed`](#子会话设置) |
| 所有连接（插件） | [`plugins.commandsChanged`](#插件命令与侧栏卡片)、[`plugins.sidebarChanged`](#插件侧栏与底栏)、[`plugins.summaryChanged`](#会话摘要)、[`plugins.changed`](#插件设置) |
| 会话订阅者 | [`session.patch`](#3-订阅并跟随)、[`session.operationChanged`](#路由提交)、[`session.notify`、`session.editor`](#5-回答对话框)、[`session.closed`](#6-离开) |
| 额度、账号各自的订阅者 | [`usage.changed`、`accounts.changed`](#其他功能与兼容性) |

[错误码](#错误)：`bad_request`、`conflict`、`unknown_method`、`not_found`、`busy`、`read_only`、`backend`、`unknown`、`internal`、`unavailable`
