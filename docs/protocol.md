# Mogu 协议 / Protocol (v17)

## 简体中文

[English](#english) · [文档](../README.md#文档) · [架构](architecture.md) · [协议索引](#协议索引)

终端（TUI，`mogu`）、Web 与第三方客户端共用同一套公开 WebSocket JSON RPC v17 协议连接后台服务（`mogud`），没有私有通道；只需 WebSocket 库、JSON 解析器及（走 TCP 时）[传输加密](#传输加密)，不依赖 Go 或本仓库代码。

1. [连接并认证](#连接)（TCP `auth: 3` 与 JSON 协议版本独立），随后[检查版本](#版本检查)（协议 17 无需[能力协商](#能力协商)，不兼容直接[拒绝](#兼容性)）。
2. 按[典型流程](#客户端的典型流程)发现、打开并订阅会话；查具体方法与事件直接看[协议索引](#协议索引)，参考实现见[完整示例](#完整示例)。
3. **写操作前先读[路由提交](#路由提交)与[错误](#错误)**：提交应答丢失时用原 `operationId` 查回执，禁止自动重发。

线上类型与补丁算法以 [proto.go](../internal/proto/proto.go)、[routes.go](../internal/proto/routes.go)、[pairing.go](../internal/proto/pairing.go)、[view.go](../internal/view/view.go) 及 [Snapshot.Apply](../internal/proto/apply.go) 为准。

### 连接

| 端点 | 认证 | 用途 |
| --- | --- | --- |
| `GET /ws` | 设备或内嵌 Web 凭据，在加密通道内证明 | 协议本身。每个客户端连接一个 WebSocket |
| `GET /pair` | 用一次性邀请码建立 Noise 连接 | 配对：获取设备凭据 |
| `GET /healthz` | 不需要 | 存活检查：`{"ok":true,"protocol":17,"auth":3}` |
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

- 需要配对的远程客户端（包括独立 Web）通过配对获得凭据，地址由用户提供。官方客户端读取 `MOGU_URL` 和 `MOGU_TOKEN`（设备凭据），你的客户端沿用同样的约定会更顺手。见[配对与远程访问](configuration.md#配对与远程访问)。
- 内嵌 Web 链接为 `http(s)://host[:port]/#pin=…`，根据页面实际来源推导 `ws(s)://host[:port]/ws`，连接前移除片段。显式的 `#daemon=…&pin=…` 优先，地址无效时不得回退。
- 内嵌 Web 可通过 `POST /web/local` 获取凭据（无查询参数，纯文本，`no-store`）。发放和在 `/ws` 上使用时均要求同一监听地址、端口与监听一致、HTTP `Origin` 完全匹配。回环监听（`localWebAutoConnect` 默认开启）要求对端也是回环，主机为对应 IP 或 `localhost`。私网监听必须显式配置 `trust@`，主机须为私网 IPv4 字面地址，允许因 TCP 转发而与监听 IP 不同。不采信转发头。任何能访问已放行监听地址的人都能使用此方式。凭据只存于内存，重连时重新申请，随监听关闭失效，不登记为配对设备。
- 官方 TUI 的本机客户端不需要配对：它通过私有 Unix socket `<状态目录>/daemon.sock`（权限 `0600`）和 daemon 的私有 token 连接，两者都记录在发现记录 `<状态目录>/daemon.json` 中（权限 `0600`，字段 `pid`、`url`（首个回环地址，无回环时取首个监听地址）、`urls`（全部监听地址）、`web`（可选，提供内嵌界面）、`socket`、`token`、`agentDir`、`startedAt`，见 [proto.go](../internal/proto/proto.go) 中的 `Endpoint`）。私有 token 只在该 socket 上有效，不会经过 TCP。daemon 正常退出时删除该文件。

**消息大小**。长会话的快照可能有好几 MB。上限按解密后的单条 JSON 消息计算：daemon 在 `/ws` 上接收至多 16 MiB，在 `/pair` 上至多 1 KiB；官方客户端分别接收至多 128 MiB 和 4 KiB。

#### 传输加密

`/healthz` 报告 TCP 传输版本（`auth: 3`）和 JSON 协议版本（`protocol: 17`）。RPC 版本不符时，`/ws` 在 WebSocket 握手阶段拒绝连接。私有 Unix socket 的 `/ws` 只提供并核对选中 `mogu.rpc.v17`；`Authorization` 中携带私有 token，JSON 文本帧不加密。

TCP 的 `/ws` 必须在同一个 `Sec-WebSocket-Protocol` 头中按序且仅提供 `mogu.noise.v1, mogu.rpc.v17`；`/pair` 只提供 `mogu.noise.v1`。两条路径均须核对 daemon 选中 `mogu.noise.v1`。之后每条消息都是二进制 WebSocket 消息；禁止回退到明文。记法：字符串按 UTF-8 编码，`||` 表示拼接，`HMAC` 指 HMAC-SHA256。两条路径都使用 `Noise_NNpsk0_25519_ChaChaPoly_SHA256`，握手负载为空，所以每条 Noise 握手消息为 48 字节（临时公钥加认证标签）。daemon 给每次握手 10 秒，同时最多处理 16 个 `/ws` 和 4 个 `/pair` 握手（超出返回 HTTP `503`）。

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

### 消息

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
{"id":1,"result":{"version":"0.2.1","protocol":17,"features":[],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

#### 顺序

发往同一连接的消息严格有序，并与 daemon 的状态一致：携带快照的响应先于该快照之后产生的任何补丁发出，同一会话的补丁版本号连续。落后太多的客户端会被断开；重新连接并重新订阅总是安全的。

### 版本检查

先调用 `daemon.info`，把 `protocol` 与你实现的版本（目前为 `17`）比较。只有不兼容变更才会改变版本号；同一版本内，daemon 随时可能新增方法、事件和字段。`now` 是 daemon 的时钟（Unix 毫秒），客户端与 daemon 时钟不一致时可用于倒计时。`/healthz` 无需认证也会返回协议版本。

可选的 `daemon.info.buildRevision` 表示 mogud 构建时的 Git 短修订号，本地有改动时追加 `-dirty`。缺少构建信息时省略此字段。判断兼容性时用 `protocol`。

#### Android Web 更新

`daemon.webBundle` 只通过已认证的 RPC 提供当前 `mogud` 内嵌的 Web 客户端。旧版可能返回 `unknown_method`，无内嵌 Web 时返回 `not_found`，不回退到 HTTP 下载。

1. 用户手动检查时发送 `{}`。结果含内容标识 `id`（与 APK 构建共用）、展示版本 `build`、原生接口版本 `bridge`（当前为 `1`）、ZIP 的小写十六进制 `sha256` 和字节数 `size`，不含 `data`。
2. 核对接口和内容标识，显示来源与版本。代码能访问所有已保存的配对；用户确认信任后才在同一连接发送 `{"sha256":"…"}`。摘要不同返回 `conflict`，匹配则结果另含标准 base64 编码的 `data`。断线或更换来源须重新检查。
3. 安装前核验摘要。ZIP 至多 4 MiB、256 个文件、解压后共 16 MiB；含本地 `index.html`、公共资源与 `assets/` 下的 JS 和 CSS，不含浏览器的同源授权标记。摘要用于固定用户确认的内容，不代表独立的发布者签名。

#### 能力协商

协议 17 已包含现有全部方法和事件。`daemon.info.features` 为 `[]`，可选的 `client.enableFeatures` 请求返回 `{"features":[]}`，无需协商。后端和路由的实际可用性仍有差异。协议版本不匹配时，握手会拒绝连接，不通过能力协商回退。

### 客户端的典型流程

不同标识符各有用途。

| 标识符 | 使用范围 |
| --- | --- |
| 帧的 `id` | 在本连接内匹配一次请求和响应。 |
| `logicalId` | 重连同一 daemon 后重开原会话。 |
| `session` | 临时句柄，用于订阅和操作当前会话。 |
| `operationId` | 丢失响应后查询原提交的回执。 |
| `bindingEpoch` | 保护针对特定写者代次的操作。 |

#### 1. 发现

- `sessions.live`：daemon 上当前正在运行的会话（有 agent 进程）。
- `sessions.list` `{"cwd":"...","limit":N}`：磁盘上的会话历史，最新的在前；两个字段都可省略。可由 daemon 分页和搜索（见[列表与重开](#列表与重开)）。
- `projects.list`：命名的项目目录。置顶项目在前，其余按最近使用排在前（`lastUsed` 降序；相同值保持存储顺序）。所有 `projects.*` 回复和 `projects.changed` 都用这个顺序；它只是发送列表的顺序，不改变存储文件中的顺序。`sessions.dirs`：最近使用的目录。
- 项目引用使用名称和目录的组合。同一目录可用不同名称。新增或改名造成重复、修改时引用有歧义，或写入后列表会超过 4 MiB 时，返回 `bad_request`，保留原列表。

全局事件会让这些列表保持最新，无需轮询：`sessions.live`（整体替换）、`sessions.changed`（历史有变化，重新调用 `sessions.list`）和 `projects.changed`（整体替换）。

##### 列表与重开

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

用 `sessions.list {"delegatedBy":"parent-id"}` 跨项目分页读取已发布的直属子会话，包括已归档的会话。尚在创建中的会话不进入分页结果，也不计入总数。此查询隐含 `indexed`，只允许搭配 `indexed`、`omitArchived`、`limit` 和 `cursor`。子会话可选的 `lastDispatch` 是最近一次派发的已记录结果（`completed`、`failed` 或 `interrupted`），缺省表示没有已知终态。优先显示实时活动和待处理请求，空闲本身不代表成功。

子会话的 `SessionInfo` 和 `SessionSummary` 可带 `delegatedAt`，即索引首次记录父子关系的时间（Unix 毫秒）。终端和 Web 的摘要合并分页结果和实时子任务后，按 `delegatedAt` 升序排列，同毫秒按 `logicalId` 升序排列。后续派发不会更新该时间。

`omitArchived:true` 仅适用于 `delegatedBy`，在计数和分页前排除已归档的子会话，但保留仍有未决操作或投递围栏的条目。这些保留条目不返回 `lastDispatch`，以免将先前结果误作当前状态。投递状态变化可能使归档项重新出现或移出列表，收到 `sessions.changed` 后应刷新。翻页时保持筛选条件不变；成员变化导致 `list_changed` 时从第一页重读。客户端还应合并 `sessions.live` 中正在启动、工作或等待应答的子会话。

可传 `sessions.list {"logicalIds":["id1","id2"]}`，批量读取不同项目中最多 200 个会话的摘要。此参数只能与 `indexed` 组合。只返回可见且未隐藏的会话。客户端按 `logicalId` 匹配，忽略不在请求中的行。读取摘要不打开会话。

##### 改名、删除与隐藏

`sessions.rename` 接受 `logicalId,name`，有公开文件路径的会话也可用 `file,name`。所有后端都只设置 Mogu 索引中的别名，运行中也可改名，不停止写者、不写入原生历史。

自协议 15 起，`SessionInfo` 和 `SessionSummary` 不再返回混合的 `name`。始终返回 `indexName`（索引别名，含子会话的初始 `title`）、`nativeName`（已知的原生名称）和 `title`，缺失时为空字符串。原生改名只更新 `nativeName`，不会覆盖或清除 `indexName`。`mogud` 按 `indexName`、`nativeName`、首条可见且有文字的用户消息的顺序生成 `title`。仅消息回退合并空白并限制为 100 个 Unicode 码点（含省略号）。客户端直接显示 `title`，为空时显示本地化占位文字；历史列表中的 `firstMessage` 是独立的搜索摘要。重连不会补录离线期间的原生改名。

`sessions.delete {logicalId}` 删除任一 Pi 实例上的单一 Pi 原生历史；无 `file` 的行以 `nativeDelete` 提示此能力。此提示表示会话形态，不保证当前可删。无论按 `file` 还是 `logicalId` 删除，`force` 都不能绕过忙碌或未决操作检查；拒绝时不中止运行，可返回 `busy` 或 `unavailable`（例如 `writer_busy`、`native_mutation_unavailable`）。删除须先确认已绑定的写者空闲。按 `logicalId` 或 `file` 删除默认 Pi 实例的单原生会话时，核对的是确切成员、文件身份、未决操作及写者是否空闲。

对于没有打开句柄的 Pi 会话，`sessions.delete` 在确认删除范围后可按冷打开时的规则核验原生历史，结算 `accepted/terminal_unknown` 或解除已 `acknowledged` 的提交围栏。对账不启动写者、不重发输入，也不改写未经确认的 `unknown`。若仍有未决操作，删除会被拒绝，已核实的回执不会回滚。`sessions.deletePreview` 不做对账。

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

##### Git 工作树

`worktrees.list {cwd}` 只检查 daemon 主机上的指定绝对目录，解析符号链接但不向上查找。非 Git 工作树根目录（包括普通子目录、裸仓库）返回 `{"worktrees":[]}`。否则返回 `{worktrees,defaultDir?}`，跳过裸仓库、可清理或失效的记录，以及带有 `mogu: checkout incomplete` 锁的未完成工作树。**指定的工作树排第一**，即使它是链接工作树。每项为 `{cwd,branch?,head?}`：实际绝对路径、短分支名（分离 HEAD 时省略）、提交哈希（首次提交前省略）。`defaultDir` 指向 daemon 状态目录下的 `worktrees/`（通常为 `~/.config/mogu/worktrees`）。列出工作树不会创建该目录。未配置状态目录时省略此字段，创建时必须指定 `path`。最多返回指定工作树和另外 256 个，超限报错，不截断。

`worktrees.create {cwd,name,base?,branch?,path?,overwriteBranchHead?}` 要求同样的工作树根目录，成功直接返回新工作树对象。达到上述上限后不能再创建。

- `name` 必填且不能全为空白，只能是单个目录名，不得为 `.`、`..` 或 `.git`。名称、可选参数均禁用控制字符。
- `base` 默认取指定工作树的 `HEAD`，必须在本地解析为提交。`branch` 默认取 `name`，必须是合法分支名，不得为 `HEAD` 或与已有分支发生层级冲突。两者均不得以 `-` 开头。
- `path` 默认为 `defaultDir/name`，必须是规范的绝对路径，目标不得存在（包括符号链接）。解析已有父目录的符号链接后，不得含 `.git` 路径段，也不得等于或位于本仓库已登记的工作树路径内。

默认仅新建无上游分支。若同名本地分支可重置，`conflict` 错误的 `branchHead` 给出该分支的完整提交 ID。客户端须提示重置到 `base` 可能丢失独有提交；仅在用户明确确认后，才可用相同参数加 `overwriteBranchHead: branchHead` 再次请求。分支已变化、被其他工作树占用（包括 `git rebase --update-refs` 预留的分支）或其他冲突均不得覆盖。

创建会补建父目录、新建目标目录并检出文件，不创建项目或会话。禁用 Git 钩子和远程拉取；无法排除 smudge/process 过滤器时拒绝创建。每个 daemon 最多并发 4 个列表请求（5 秒）、1 个创建请求（60 秒），满载返回 `busy`。目录不存在返回 `not_found`，参数无效或超限为 `bad_request`，分支或路径冲突为 `conflict`，Git 或文件操作失败可返回 `backend`；不透传 Git 输出。

断线不会取消已受理的创建。失败可能留下部分改动；收到 `unknown`、超时或丢失回复时，**不要自动重试或清理**。重新列出工作树并核查分支和路径后再决定。

#### 2. 获取会话句柄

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

#### 3. 订阅并跟随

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

##### 声明式工具视图

在**每次** `session.subscribe` 中请求 `toolDisplay:true`，包括重新订阅；`session.history` 和 `session.itemChunk` 不用传。省略时即使插件已运行也没有 `display`。

快照、替换补丁、历史页及分块重组后的完整工具项可带 daemon 求值后的 [`display`](../internal/view/tool_display.go)。例如，延迟加载的摘要中该字段的值可以是：

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- `plugin` 标识来源：已启用插件的 ID，或保留值 `@host`，表示 [mogud 内置模板](tool-views.md#worker-与内置模板)。不要把 `@host` 当作可列出或可配置的插件。其余字段可选。`expanded` 建议初始展开状态；`title`、`badge` 是文本片段数组；`blocks` 是卡片正文。当前工具卡片设置 `genericDetail:true`，保留宿主原生工具详情；即使是完整项，也不预先生成 `detail` 或命名页面。卡片或列表行可带 `timer:{startedAt,finishedAt?}`，单位为 Unix 毫秒。没有结束时间时由客户端本地计时。
- 每个片段含 `text`，可选 `tone`（`default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`）和布尔值 `bold`、`italic`、`underline`、`strike`、`code`，按顺序拼接。块的 `kind` 为 `line`、`heading`、`text` 或 `field` 时用 `spans`（字段另有纯文本 `label`）；`code`、`output`、`markdown` 用字符串 `text`；`section` 用 `label`、嵌套 `blocks` 和初始折叠状态 `collapsed`；`list` 用 `rows`。`button` 用 `label` 标注按钮。`omitted` 是裁掉的文本行数或省略的匹配行数。
- 列表行可含 `spans`、`meta`（也是片段数组）、可选的 `marker`（片段数组，前置标记或图标；拼接文本精确为 `[loading]`、不含多余空白时，客户端改显示主题色加载动效，不能动画时可静态回退，与工具名或 `markerLabel` 无关；其它位置的该文本按原样显示）、`markerLabel`（纯文本，作为标记的读屏和悬停标签，不额外显示）、`hint`（片段数组，标题后可截短的附加信息，不影响命名视图标题）、`timer` 和嵌套的 `blocks`。`collapsed:true` 让行内块初始折叠。
- 一律按不可信文本处理。仅 `markdown` 支持行内斜体、粗体、删除线和代码；不执行 HTML、链接、终端控制序列或命令。跳过未知类型，保留真实工具名、错误状态和查看原始结果的入口。客户端不需要模板、回调或桥调用指令。缺失或不可用时按原有方式展示。

**分页与替换。** daemon 对原始数据应用[生效的声明](tool-views.md)。原生数据和历史仍是事实来源。卡片编码后限 8 KiB，可截短文本，无效、空或超预算的卡片会被舍弃。展示数据也计入分页预算。页预算不足时可去掉卡片。摘要或占位条目只要带有可操作的卡片，就能读取命名视图；`session.itemChunk` 仍用于读取原条目，不返回命名页面。替换时不能合并旧视图。输出变化可能让追加变成尾部替换，变更或停用插件也可能刷新已加载的项。照常处理 `windowReset` 并使被替换项的完整缓存失效。

**读取单个命名视图。** 本连接订阅时指定了 `toolDisplay:true`，用户才可从工具卡片的行或按钮调用 `session.toolView`。四个字段都必填：已订阅的 `session`、当前 `bindingEpoch`（**即使为 0 也必传**）、`item` = 父项 `view.Item.ID`（线上字段 `id`，不是 `toolId`）、`target` = 该控件的不透明 `action.id`。不能把行号、`key` 或页面名当作目标。以下标识仅作示例：

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]}}}
```

这是只读快照，不是新订阅。加载历史或渲染卡片不会触发命名读取或点击操作。daemon 每次读取都重新核验订阅、历史读取权限和写者代次，从完整原生快照定位唯一父项，重新求值当前卡片。目标绑定注册代次、会话、父项、命名视图和稳定键；写者代次单独校验。读取不调用 Lua 回调，也不启动写者。缺少必填字段返回 `bad_request`；无权访问或目标过期返回 `not_found`。整个结果编码后最多 **64 KiB**，文本可截短；`unavailable` 且原因为 `budget_exceeded` 或 `too_large` 表示无法返回该视图。

- `open` 是 `container:"inspector"` 的只读 [PluginView](#插件命令面板)。
- 页面打开期间合并父项更新，弱网下避免并发重复读取同一目标，丢弃目标或绑定已变化的应答。断线重连后先重新订阅。只有确认是同一 daemon、逻辑会话、插件和父项，且新卡片上有唯一匹配的行或按钮 `key`，才能用**当前**目标和代次重读。身份缺失或歧义、目标过期或读取失败时提示不可用，或显示原生详情。恢复时不按位置猜测，也不重放 `plugins.run`。

**用量不属于展示数据。** 即使客户端省略 `toolDisplay`，Pi [用量声明](tool-views.md#用量投影)也可把实时计数纳入 `meta.working`。请使用 daemon 的统计结果，不要再加上卡片中的数字。内置 `@host` 模板从不计入用量；没有已启用的声明（例如 Pi Worker 示例）时，工具详情中上报的用量不会计入。

##### 原生 Codex 文件变更与未知条目

`fileChange` 工具的完整 `view.Item.arguments` 仍为包含路径和差异的数组。新版 daemon 还保留每项的 `kind`。新增（`add`）和删除（`delete`）的 `diff` 是整份文件内容。修改（`update`）提供统一差异，移动时 `kind.move_path` 给出目标路径，原路径也要保留。旧版条目没有类型时，仍可展示已提供的差异文本。

`details.status` 可区分拒绝、失败和中断。请结合条目的结果与错误标记判断是否成功。审批过程中实时补丁可能被替换。`details.deferred` 为真时等待历史加载大补丁。没有文本输出时，已结束的工具可在 `text` 中提供简短结果并置 `details.summary` 为真，客户端展示结构化结果时可省去重复摘要。惰性工具摘要仍需加载完整条目才能显示差异。

原生历史中每个未知条目单独保留一行 `custom`，文字包含 `[unsupported Codex item]`、可安全展示的简短类型名以及在原轮次内的位置（从 1 开始）。不透传原始载荷。

##### 会话扩展视图

当前 daemon 不从 `tool_result` 或 `extension_state` 填充 `SessionMeta.extensions`。工具卡片不依赖该字段。

`SessionMeta.extensions` 是可选的有序视图数组，只发送给该会话的订阅者。无需额外的 WebSocket 订阅。首次快照可能尚无视图；收到新的 `meta` 时整体替换，省略数组即清空。没有 `meta` 的 Patch 保持原值。示例数组元素：

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` 标识数据流，`renderer` 由本地插件声明，不能由数据指定。跳过未知渲染器和格式错误的视图。官方 Web 和 TUI 不显示任何渲染器（包括 `todos`），该字段和格式保留给兼容和第三方客户端。有效的 `todos` 视图包含 `steps` 数组，每项的 `id` 为唯一非空字符串，`goal` 为非空字符串，`status` 为 `pending`、`in_progress` 或 `completed`；空数组表示没有步骤。所有后端文本都应按不可信纯文本处理。

#### 4. 操作

路由输入使用 [`session.submit`](#路由提交)。只展示最新 `meta.actions` 授权的操作。查询命令、压缩、交接和分叉时，用 `target` 回传当前显示的 `phase`、`bindingEpoch`，以拒绝过期请求。

| 方法 | 参数 | 作用 |
| --- | --- | --- |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | 中止当前运行。即使是纯 Pi 句柄也可指定所显示的写者代次和正在运行的操作 ID。不匹配时不停止任何内容，返回 `unavailable`，原因分别为 `stale_binding` 或 `stale_operation`。两者均省略时，请求作用于当前运行。仅向调用方返回 `{}` 或 `{"draft":string}`。确认中止后，Pi 可返回尚未处理的引导和后续文字（按此顺序，以空行分隔）。将其放在原输入框的现有草稿之前，由用户决定是否重发，不自动提交。投递回执不变。 |
| `session.compact` | `{"session","instructions"?,"target"?}` | 在现有活跃、空闲且已发布的写者上压缩上下文。冷会话与未发布草稿会直接返回 `unavailable`，不会启动写者。Pi 可传 `instructions`；Codex 不支持自定义说明，请省略该字段。每个会话同时最多只允许一个活跃压缩操作，重复或不兼容的并发请求会立即返回 `busy` 而不排队。压缩完成后才返回成功。 |
| `session.models` | `{"session"}` | 列出当前会话所属后端实例的模型 |
| `session.handoff` | `{"session","targetBackend","target"?}` | 为另一个就绪后端实例只读准备脱敏 Markdown 交接草稿（见[交接摘要](#交接摘要)） |
| `session.commands` | `{"session","target"?}` | 当前会话所属 agent 提供的斜杠命令 |

**命令补全**：若选中或默认的可用路由有 `commandPreview: true`，草稿可按需调用 `commands.preview {"backendId","cwd"}`，传入该路由的后端实例 ID 和实际工作目录的绝对路径。它与 `session.commands` 都返回 `{"commands":[{"name","description"?,"source"?}]}`。预览可能启动临时进程并加载项目扩展，但不创建或唤醒会话，也不发送提示词。切换实例、目录、会话绑定或连接后，丢弃旧列表及迟到的响应。预览失败不影响内置和插件命令。

已有会话须有 `meta.actions.commands` 授权。活跃会话用 `session.commands`，回复中也以最新授权为准。冷会话只能在路由与所属实例匹配时用 `commands.preview` 补全；显式执行前用带 `target` 的 `session.commands` 唤醒并重新确认。命令已失效时保留草稿，不自动改发普通消息。

进度通过补丁报告，而不是通过响应。补丁可能先于触发它的请求的响应到达。

##### 路由提交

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

只读恢复示例：[minimal-client](../examples/minimal-client/main.go)。提供已配对连接参数，把 `MOGU_OPERATION_ID` 设为**原操作 ID**。示例查询回执，检查返回的 `operationId` 与查询一致且 `state` 非空。它不提交输入。旧服务端、查询错误或 `not_found` 都不是重试许可。更换服务端版本前参阅[停写、备份与恢复](configuration.md#停写备份与恢复)。

**判断写入为何被阻止**

- 对 `session.submit`，`unavailable/reconciliation_required` 表示派发前已拒绝。若为 `unknown/reconciliation_required`，则登记操作后无法确认回执，原生后端可能已接受。按原操作查询，不自动重发。
- `pendingOperations` 和 `switchState` 仍可能反映不确定状态。旧提交的结果不明或确认后保留的尾部围栏本身不阻止使用不同 `operationId` 的新 `session.submit`。写者安全与创建检查仍然适用，其他操作的限制不变。

恢复时按实际派发的原生会话检查回执，持有空闲证明至提交。

- Pi 须核对成员、文件身份和稳定分支。对 `accepted/terminal_unknown`，已消费的用户记录须在活动分支同一轮运行内按派发顺序分别对应各次提交。不能借用后续独立派发、跳过的分支或归属有歧义的结果。各用户记录时间须有序且不早于对应的派发时间（未保存时取登记时间）；尾部助手消息时间须不早于它们且不在未来。`stop` 或 `length` 记 `completed`，`error` 记 `failed/turn_failed`，`aborted` 记 `failed/interrupted`。分支已核验且空闲但证据不足时也记 `failed/interrupted`，不证明实际未完成或未送达；以原生历史为准。历史不可读（包括分支文件超过 512 MiB 或单条 JSONL 记录超过 256 MiB）时保留围栏。
- Codex 按持久化的轮次 ID 对账，不按线程尾猜测。写者退出且冷读核验成功后，`completed` 记 `completed`，`failed` 记 `failed/turn_failed`，`interrupted` 或仍非终态的轮次记 `failed/interrupted`。找不到该轮，或成功状态与该轮自身的错误矛盾时，不能结算已接受的发送。线程级 `systemError` 既不证明轮次结果，也不证明空闲。

空闲且历史可重读时可以释放已 acknowledge 的 submit 围栏，仅 acknowledge 不解锁。空闲对账不会改写未经人工确认的 `unknown`。已结算的发送不再出现在 `meta.pendingOperations`。已确认回执仍为 `acknowledged`，操作可在解除围栏前就从 `meta.pendingOperations` 消失。核验成功且没有其他屏障时可发送新输入，旧输入不重发。

##### 交接摘要

每个逻辑会话永久归属单一后端实例。向可写会话提交其他实例的路由时，`session.submit` 返回 `unavailable/handoff_required`。更改实例 ID 不会转移写入权，见[只读会话](#2-获取会话句柄)。

当 `meta.actions.handoff` 为 `true` 时，客户端可调用 `session.handoff {"session","targetBackend","target"?}` 显式准备跨后端草稿。daemon 读取源会话经核验一致的历史快照，返回 `{"targetBackend","cwd","projectCwd"?,"text"}`，其中 `text` 为以 `## Current Request` 结尾、受容量上限约束的 Markdown 摘要：

1. `session.handoff` 严格只读：不启动目标写者、不创建会话、不提交 prompt，也不修改源会话。每个会话同时最多执行一个 `session.handoff` 请求（并发请求直接返回 `unavailable/handoff_busy`），受服务端有界并发约束，并在请求方断开或会话退出时及时取消。
2. 客户端须核验返回的 `targetBackend` 与请求一致，并将 `text` 填入可编辑的「新会话」草稿（若已有未发送草稿应先提醒确认取消或覆盖），同时固定 `targetBackend`（及 `cwd` / `projectCwd`），目标不可用时不得回退到其他后端的模型。仅在用户核对并显式提交后，客户端才在目标后端调用 `session.new` 和 `session.submit`（带上 `handoff:true`）；最终发出的首条消息按普通用户消息渲染即可。
3. 复制的历史会静默遮住常见凭据值并保留普通词语；遇到续行或转义导致凭据边界不明确时，将该条历史消息替换为 `[redacted]`。被拒时返回 `unavailable`，可能的原因包括 `handoff_unsupported`、`handoff_target_unavailable`、`handoff_busy`、`handoff_empty`、`handoff_budget`、`handoff_credential_material`、`handoff_unextractable_text`、`handoff_unverified` 或 `cwd_changed`。

#### 5. 回答对话框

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

仅在当前请求一次性批准成功后，daemon 才在当前进程内存中授予该逻辑会话信任（不写入磁盘，也不共享给其他会话）。daemon 对该逻辑会话内待处理及后续受支持审批逐次提交一次性批准，跨客户端且在空闲回收写者重开后仍有效，直至 daemon 重启（或删除会话）。已有人答复、已撤回、已过期的请求、多 `allow_once` 歧义或异常选项请求、非活跃轮次请求、Codex MCP 工具审批及普通提问除外。命令、联网、文件修改和权限请求可能影响工作目录外的资源。持久化的自动审批规则仅能在 daemon 主机的 [mogud.json](configuration.md#服务端配置mogudjson) 中配置，优先级为：顶层全局 `trustAll` / `trustedDirectories`（最高，覆盖所有接入审批信任的后端类型），其次按后端类型的 `backendTrust.<kind>`（`trustAll` / `trustedDirectories`）。

客户端按 `method` 选择对话框。`title` 和 `placeholder` 只用于展示，不承载协议。Codex 原生 `item/tool/requestUserInput` 与 Antigravity CLI 原生 ACP `elicitation/create`（`mode: "form"`）均转换为带 `questionnaire` 快照的通用 `select` 或 `input` 对话框（支持单题与多题）。`input` 的 `options` 为建议项，可选原文或自由输入；`select` 只能选候选项。不支持的请求（如密文/密码字段、URL 表单或复杂嵌套 Schema）会被拒绝；异步助手消息不会打开对话框或触发用户输入。

#### 6. 离开

- `session.unsubscribe` `{"session"}`：本客户端不再订阅该会话。退订和断线都不会停止正在执行的任务，也不会重置写者的空闲计时。
- `session.close` `{"session","force"?}`：为**所有**客户端停止 agent。忙碌会话需要 `"force":true`。即使是纯 Pi 句柄，强制关闭可带所显示的 `bindingEpoch`。写者代次已变化时不停止任何内容，返回 `unavailable/stale_binding`；省略代次则保持原行为。若强制关闭抢先于正在核验空闲的普通 Pi 关闭，后者返回 `unavailable/stale_binding`，不执行停止。控制器释放写者期间或按 `logicalId` 的原生删除尚未完成时，并发关闭返回 `unavailable/binding_closing`。强制关闭后等待原生进程退出时，其他订阅者仍可读历史，但新写入被拒。有序退出（包括空闲回收）期间，发给该会话的请求在进程退出后按顺序应答；最多等待 32 个请求（参数合计 16 MiB），超出的返回 `unavailable/binding_closing`。其他会话的请求不受延迟。某个请求等待 daemon 读取会话索引时，以及会话正忙、尚未处理已收到的请求时，适用同样的上限，发给该会话的超出部分返回 `busy`。写者清理失败返回 `unavailable/cleanup_pending` 并保持写入屏障。未能确认结果的在途发送保留不确定状态，不会自动重发。
- 即使仍有订阅者，daemon 也会尝试回收前台持续空闲的写者。默认空闲满 `2h` 回收；全局空闲写者超过 `20` 个时，优先回收最早空闲且已满 `1h` 的写者。`--idle-timeout=0` 禁用两种自动回收。订阅和读取历史不延长时限。daemon 复查前台运行、待答对话框和未结算操作，无法确认前台空闲时保留写者。普通关闭和自动回收还检查 Codex 原生命令生命周期和已加载线程。命令尚无匹配的完成事件、子线程忙或检查结果不确定时保留写者，不阻塞前台结算。Pi RPC 没有通用后台任务清单。检查不解析工具输出，原生协议不可见的后台任务仍可能被中断。该会话从 `sessions.live` 消失；已保存会话的订阅者保留原句柄，状态转为 `cold`。下次写入时重新启动写者。
- `session.closed` 表示句柄已失效（例如会话被删除，或无对话的会话已停止）。后续请求若返回 `not_found`，丢弃旧句柄。
- `daemon.shutdown` 请求关闭整个 daemon，影响所有客户端。仅在用户明确要求停服时调用。

**恢复界面：** 若会话仍在，按 `logicalId` [重开](#列表与重开)。重新订阅并替换本地快照。按原操作 ID 查询未决回执，不重放输入。

#### 7. 从某一轮分叉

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

### 其他订阅与数据

以下能力不依赖已打开会话，客户端按需实现即可（仅发送消息的脚本可全部跳过）；按方法名查找见[协议索引](#协议索引)。

#### 插件命令与共用块

**读取命令。** `daemon.info.pluginCommands` 列出完整命令名（`pluginId.command`），省略时视为空列表。列表变化时，`plugins.commandsChanged` 向所有连接发送完整的新列表。按顺序应用 `daemon.info` 应答之后收到的事件。`{"commands":[]}` 清空列表。

```json
{"event":"plugins.commandsChanged","data":{"commands":["demo.inspect"]}}
```

**执行命令。** 调用 `plugins.run` 时传入完整 `name` 和可选的纯文本 `args`。只有发起者收到结果。将 `notify` 显示为提示，将 `editor` 作为未发送草稿，不得自动提交或当作命令执行。超时、出错或断线可能导致结果不明，不要自动重发。

**在客户端解析斜杠命令。** 插件 ID 须匹配 `[a-z][a-zA-Z0-9_-]{0,31}`，命令局部名须匹配 `[\p{L}\p{N}_-]{1,32}`，两者均区分大小写（例如 `notes.记录` 合法）。线上始终使用完整名 `id.name`。官方客户端接受短名写法 `/name [args]`，也可用 `/id.name [args]` 指定插件。

- 优先级依次为客户端内置命令、插件命令、Pi 命令。
- 多个插件注册同一短名时，保留草稿，不发送，并提示改用 `/id.name`。
- 重载移除的命令名只在当前连接内继续保留。重连后，未知斜杠命令可能照旧交给 Pi。旧写法 `/plugin:id.name` 必须始终拦截，即使命令未知，也不能将其参数作为提示词发送。

**共用块。** [命令视图](#插件命令面板)、[会话摘要](#会话摘要)与工具卡片共用 [`DisplayBlock` 和 `DisplayRow`](../internal/view/tool_display.go)，不下发模板。文本块用 `spans` 或纯文本 `text`。`section`、`list` 可嵌套块。`meter` 的 `percent` 为 0–100（保留零值），`resetAt` 用 Unix 毫秒。`table` 的同名字段是矩形字符串矩阵。只有容器可用 `tabs`。标签切换和折叠在本地完成；跨快照保留状态用稳定的 `key`，不用位置。

- 列表行上的 `checked` 为只读布尔值：缺少表示不是清单行，`false` 为未勾选；勾选状态与样式均不授予操作权限。
- `action`（`DisplayAction`：`id`、`label`）仅用于声明式工具视图打开命名视图（`session.toolView`）；不存在插件侧栏卡片动作或行次要动作列表。

**可选的行内样式。** 面板和摘要卡片的 `heading`、`text`、`meter` 块可用 `spans` 修饰 `text`；额度底栏详情行只能修饰 `value`。原纯文本始终保留。标题、按钮标签、表格单元格和数值不变；样式不能创建操作或改变 `checked` 的语义。

例如 `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`。只接受 1–64 个非空文本片段，顺序拼接必须恰好等于净化后的原文，否则按原文显示。布尔样式限 `bold`、`italic`、`strike`、`underline`、`code`，可选 `tone` 限 `default`、`muted`、`accent`、`success`、`warning`、`danger`。仅 daemon 解析 Lua 显式提供的行内 `markdown`；客户端将文本视为不可信的字面量，不解析 Markdown、HTML、CSS 或 ANSI 控制序列。样式不新增能力标记或 RPC。

#### 插件命令面板

从已订阅会话发起 `plugins.run` 还可同时传入 `session` 和当前显示的 `bindingEpoch`（即使为零也要传）。在草稿页时省略两者。

```json
{"id":23,"method":"plugins.run","params":{"name":"demo.inspect","session":"s1","bindingEpoch":0}}
```

**一次性结果。** `plugins.run` 只向发起者返回 `proto.PluginRunResult`。可选的 `open` 是 [`view.PluginView`](../internal/view/tool_display.go)，包含 `container`（`modal` 或 `inspector`）、`title` 和 `blocks`。命令返回的视图只读，JSON 编码后最多 256 KiB。容器不注册操作，也不进入会话或订阅状态。

仅在发起调用的视图仍是当前视图时展示结果。浏览、选择、滚动均在本地完成。忽略不支持的视图，保留 `notify` 和 `editor`。使用原生控件，不执行插件渲染代码。切换视图、绑定变化或断线后丢弃迟到的应答；不要为了重新打开视图而再次执行命令。

[可选快照](plugins.md#命令面板与快照)是 Lua 命令的输入，不是客户端字段。客户端不能选择数据提供方或指定其参数。daemon 在提供数据前核对订阅、代次和历史读取权限。快照不可用时，命令仍可返回降级内容。

#### 会话摘要

`daemon.info.pluginSummaries` 列出运行中插件注册的会话摘要（`proto.PluginSummary`），即使暂无可见数据也会列出。每项含完整 `id`（`pluginId.name`）、单行纯文本 `title`（按普通文本净化），以及可选的 `emptyText` 与 `countRows`；不含正文或操作。只要列表非空就提供入口，草稿页也不例外。按 `plugins.changed.summaries` 整体替换注册表。仅在有注册且会话已订阅时请求数据。

按注册顺序和 ID 匹配卡片。草稿页或成功读取后缺少对应卡片时，使用注册标题和可选的纯文本 `emptyText`，未指定则略过该项。请求出错时不展示占位内容。可选的 `countRows:true` 让单列表标题显示总行数（含省略行）而非完成进度，占位时显示零。

`session.summary` 是一次只读请求，不建立新订阅。发送当前的 `{session, bindingEpoch}`（零也必传）。缺参返回 `bad_request`；本连接未订阅该会话、无历史读取权限或绑定过期时返回 `not_found`。结果 `{revision, cards}` 标明实际读取的快照版本，整组替换只读 `view.PluginCard`（`id`、`title`、`blocks`，`text` 可为空）。结果最多 256 KiB。无数据或已无注册时 `cards:[]` 清空旧卡片。

`plugins.summaryChanged` 向所有已认证连接发送 `{}`，仅提示插件状态可能过期，不含会话数据。打开面板时读取，打开期间合并该事件和会话更新后按需重读；切换会话、绑定或注册表后丢弃旧响应。

#### 侧栏额度底栏

**读取和渲染底栏。** `daemon.info.quotaFooter` 是可选的 [`view.QuotaFooter`](../internal/view/plugin_cards.go)，固定在侧栏底部，由 daemon 内置额度模块生成，与插件完全独立。`title` 固定为 `"QUOTA"`，客户端始终使用紧凑展示，支持悬停预览以及点击或点按固定弹层（打开、固定、滚动和关闭均在本地完成，不发起请求）。

- 单项指标为 `view.QuotaMeter`（`{"label","short"?,"logo"?,"percent","tone"?,"resetAt"?}`），底栏最多有 8 项。`percent` 的范围是 0–100，`tone` 为空、`"warning"` 或 `"danger"`。可选的 `logo` 是可信的符号化展示资源引用（`[a-z0-9][a-z0-9-]{0,31}`，绝非原始 SVG 或 URL）；Web 客户端在底栏紧凑指标（中性色图标配下方百分比）与详情浮窗中仅解析本地内置图标（未知或缺失时回退为中性色仪表图标）；TUI 在紧凑模式中将非空 `short` 渲染在百分比之前（极窄宽度下省略 `short`）。
- 底栏随快照携带最多 64 行 `details`（`view.QuotaFooterDetail`），只在自己的弹层中列于指标之后，不在主视图显示，也不从另一处补齐。每行有单行 `label`（≤128 字节）和 `value`（≤64 字节），可选 `spans` 仅修饰 `value`，可选的行级 `tone`、`resetAt` 与指标相同。只有详情时，底栏显示不带百分比的中性入口。
- 指标颜色只看 `tone`。`resetAt` 为 Unix 毫秒，按 daemon 时钟计算重置时间。
- 如果未提供底栏，此处不显示内容。按收到的快照渲染，不回退到 `usage.plans`。

**整体替换底栏。** `usage.footerChanged` 向所有已认证连接发送 `proto.UsageFooter`（`{"footer":...}`）。省略 `footer`（`{}`）清空底栏。daemon 可合并快速发生的中间变化，但总会发送最终状态。在 `daemon.info` 应答之后收到事件，以事件为准。

底栏属于侧栏当前显示的工作区 daemon 主机，而不是当前对话所在的主机。

#### 插件设置

**列出插件。** `plugins.list`（无参数）返回按 `id` 排序的 `proto.PluginList`。列表包含 daemon 的 `plugins/` 目录中有安全源码的插件（每次最多读取 256 个目录项），以及所有已配置或正在运行的插件，即使源码缺失或超出扫描上限。列出插件时可在没有宿主 API 的隔离 VM 中求值受限的 Lua 声明，不执行 `onLoad` 或 `onUnload`，也不订阅额度或触发采集。

每项 `proto.PluginInfo` 包含 `id` 和以下设置及状态：

- 从应答中读取 `name`、`description`、`descriptionZh` 和 `version`。名称缺失时用 ID，简介可为空。简体中文界面优先使用非空的 `descriptionZh`。展示文本一律按不可信内容处理，操作请求仍使用精确的 `id`。
- `enabled` 表示已列入 `mogud.json`，`active` 表示正在运行。`available` 表示源码安全且可读，不保证能成功加载。
- 可选的 `PluginInfo.toolViews` 列出运行中插件声明的 `driver:tool` 键，不含模板，也不保证选中。卡片和用量分别按键取插件 ID 字典序第一名。覆盖卡片不会替换用量声明。

**版本与重载能力。** `proto.PluginInfo` 的可选字段 `version` 和 `activeVersion` 分别表示文件版本和运行版本，缺失表示未知。即使版本号一致，也应通过 `sourceChanged` 和 `configChanged` 判断变化。配置不可读时后者也为真。最近一次加载失败可设置 `loadError` 为 `source`、`config`、`compile`、`setup` 或 `load`。`setup` 仍是初始化（`onLoad`）失败的协议代码。运行中的插件保留加载时的展示信息，直到成功替换。协议不返回指纹、私有配置或原始 Lua 报错。

**重载单个插件。** 用 `plugins.reload` 发送 `{"id":"worker"}`（`proto.PluginReloadParams`）。ID 必须已在 daemon 配置中启用。操作只替换该插件的 VM，对所有客户端生效，不改写启用列表，其他插件继续运行。成功返回 `proto.PluginList`。替换失败时保留已有 VM。失败或收到 `plugins.changed` 后重新读取 `plugins.list`。操作结果未知时禁止自动重试。

**启用或停用插件。** `plugins.setEnabled`（如 `{"id":"worker","enabled":true}`）设置目标状态，不是切换，`enabled` 必填。设置对所有客户端生效，不会安装缺失的源码，也不接受路径、源码或其他配置。daemon 更新自己 `mogud.json` 的 `plugins` 列表；随后只启动或停止该插件，其他 VM 继续运行。应答为更新后的 `PluginList`。

**刷新列表与恢复。** 插件变更或重载后，所有已认证连接都可能收到 `plugins.changed`。额度设置变更使用 `usage.settingsChanged`。若客户端正在显示插件列表，应重新获取 `plugins.list`。事件带有 `summaries` 数组时，用它整份替换 `daemon.info.pluginSummaries`，`[]` 清空注册信息。没有该字段时保持原值。修改结果不明时，重新获取列表，不要自动重发。

#### 后端工具设置

`backend.tools`（无参数）列出已注册后端的实例及保存的禁用项。没有 `pending`、`customNames: false` 且 `tools: []` 的实例为只读，无法通过 Mogu 禁用工具；这时 `disabledTools` 为 `[]`，不删除原有偏好。`backend.setToolDisabled` 只接受 `{"instanceId":"work","tool":"bash","disabled":true}` 这三个字段；传 `false` 可撤销该禁用项。写入按单项幂等设置目标状态。两个方法都返回完整快照，例如：

```json
{"instances":[{"instanceId":"work","label":"Work","tools":["read","bash"],"customNames":true,"disabledTools":["bash"]}]}
```

列表为空也返回数组。以 `instanceId` 标识实例，`label` 仅供展示。工具名区分大小写，须完整匹配 `^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`。`customNames` 为 false 时只接受 `tools` 中的名称，为 true 时该列表仅供参考。参数错误、未知实例、不支持的工具或每实例超过 128 个禁用项返回 `bad_request`。请求队列已满返回 `busy`，设置无法读取或保存返回 `unavailable`。

必需的原生 Hook 尚不可用时，改用可选对象 `pending` 中的 `tools`、`customNames` 和 `disabledTools` 展示和编辑禁用项，并标记为待生效。顶层同名字段分别保持 `[]`、`false` 和 `[]`，让旧客户端只读，避免误报为已禁用。普通工具开关不会修改原生文件。

仅支持管理的实例返回 `hook`：`path` 为 daemon 主机上的完整路径；`installed` 表示条目匹配，不保证实际拦截。未返回 `problem` 时可安装或卸载。`conflict`（同名条目不匹配）、`unavailable`（无法安全修改）或未知问题均禁用两项操作。`runtime_missing` 时只允许卸载已安装的条目。

`backend.setToolHook` 只接受 `{"instanceId":"work","action":"install","confirmPath":"/home/work/.gemini/config/hooks.json"}` 这三个字段，卸载时改用 `"action":"uninstall"`。发送前须展示主机、完整路径、备份方式及共享文件的影响，并要求明确确认（默认取消）。原样回传展示的 `hook.path`，目标和模板由 daemon 决定。不支持的实例、字段错误或路径不匹配返回 `bad_request`；无法安全修改返回 `unavailable`。成功时返回完整的 `BackendTools` 快照。操作幂等，替换前备份已有文件，只增删匹配的内置条目。共用文件的实例共享 Hook 状态，不共享禁用项。

设置在新建或恢复会话进程时生效，不改变运行中的进程。列表不是实时工具清单，也不是权限边界。实际发生变更时，所有已认证连接（包括调用方）都会收到 `{"event":"backend.toolsChanged","data":{}}`。收到通知或写入结果未确认时，用 `backend.tools` 重新读取。

#### 子会话设置

`delegates.list`（无参数）返回当前 daemon 供新写者使用的派发配置，不是会话列表。两个方法都返回按名称排序的完整快照，空列表为 `{"profiles":[]}`。每个[配置](configuration.md#子会话配置)包含字符串字段 `name`、`backend`（已启用的实例 ID）、`model`、`description` 和可选的 `thinking`。

`delegates.update` 修改 `mogud.json` 中的单个配置。只传 `after` 表示新增，同时传 `before` 和 `after` 表示原子编辑或重命名，只传 `before` 表示删除。不使用的字段须省略，不传 `null`。新增示例：

```json
{"after":{"name":"review","backend":"work","model":"provider/model","description":"Review code changes"},"cwd":"/work/project"}
```

从 `models.preview` 返回的可用路由中选择模型。可选的 `cwd` 用于校验 `after`，不写入配置。删除不查询模型。须提交用户开始编辑时的完整原值 `before`，不可替换为新读到的值。原值不匹配、名称冲突或磁盘上的 `delegates` 已被手动修改时返回 `conflict`。运行中的写者仍使用原配置展示和调用工具。

实际变更时，所有已认证客户端（包括调用方）都会收到 `{"event":"delegates.changed","data":{}}`。收到通知或写入结果未确认时，用 `delegates.list` 重新读取，不自动重放写入。

#### 套餐额度设置

这些 RPC 管理整个 daemon 各后端实例的套餐额度，使用 daemon 主机的登录账号，不是会话或插件命令。偏好对所有客户端生效。三个方法都不会订阅或退订本连接的 `usage.changed`。

- `usage.settings`（无参数）读取当前设置，不请求刷新额度。
- `usage.setEnabled` 传 `{"enabled":true}` 开启内置额度采集与展示，传 `{"enabled":false}` 关闭。各来源的偏好保留。
- `usage.setSource` 例如传 `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`，只改这一项，总开关关闭时也能设置。两个写方法都持久化目标状态，而非翻转。

三者均返回完整的 `proto.UsageSettings`：`available` 表示能否修改设置，`enabled` 是已保存的总开关，`sources` 是数组（可为空）。`available:false` 时只读展示已保存的偏好。尤其是 `--no-plan-usage` 会停止所有额度读取（包括直接订阅的轮询），`sources` 和 `usage.plans` 返回的 `plans` 均为空数组，但不重置偏好。状态不安全或不一致也可能导致无法写入。

##### 配置额度来源

每个 `proto.UsageSource` 含 `instanceId`、`provider`、`item`、仅供显示的 `label` 和独立的 `enabled`（默认开启）。原样回传当前列表中的三元组，不按标签匹配或自行构造条目。目录只列实际上报过的项，不按提供方预填。停止轮询时仍可列出此前发现的项。读取失败会清空实时值但保留目录；成功上报会替换该组全部条目，包括用空列表清空。

daemon 按 `(instanceId, provider)` 分组轮询。例如，Pi 与原生 Codex 的 `openai-codex` 分属不同组，同一 Pi 实例的 Claude 和 Fable 则共用 `anthropic` 组。内置采集开启且可用时，若组内尚无已知项就请求该组以发现来源，有已知项时只要任一项开启就继续请求。关闭单项只从内置底栏 过滤该项，不改变上游响应。关闭组内全部已知项后，内置采集不再请求该组。直接订阅 `usage.plans` 会独立请求**所有组**，不受这些过滤条件影响。渲染侧栏不需要直接订阅。

**校验与恢复。** 严格按示例传字段，`enabled` 必须是布尔值。字段缺失、重复、多余、大小写或类型错误，以及未知来源三元组都返回 `bad_request`。`instanceId` 和 `provider` 匹配 `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`，`item` 匹配 `[A-Za-z0-9._-]{1,96}`。daemon 禁用采集时写入可返回 `unavailable`，保存失败返回 `backend`。来源校验在前，未列出的三元组仍返回 `bad_request`。每个连接最多有八个待处理的额度设置请求，超出返回 `busy`。结果不明时重新读取，不重放写请求。

**刷新。** 偏好或来源目录变化时，daemon 向所有已认证连接（含调用方）发送 `{"event":"usage.settingsChanged","data":{}}`，无需订阅。写入相同状态不会触发此事件。若正在展示设置，重新读取 `usage.settings`；事件不含设置或额度读数。不要依赖 `plugins.changed` 感知来源变化。

#### 助手回复中的文件预览

用户点击后才调用 `fs.preview`。传入本连接已订阅的会话、当前显示的 `bindingEpoch`（**即使为 0 也必传**）和路径。daemon 在回复前再次核验权限、订阅、工作目录和绑定。不能指定草稿工作目录，也不会启动写者。

- 可传绝对路径或相对于会话工作目录的路径（最多 4096 字节），允许 `..` 和隐藏路径分量。回复中的 `path` 为规范化的相对路径，以会话工作目录为基准，可能以 `../` 开头。
- 工作目录只用于解析路径，不限制访问范围。已认证并符合订阅要求的客户端可请求 daemon 运行用户能读取的受支持文件，包括其他项目、状态目录和后端存储中的文件。仅允许硬链接数为 1 的普通文件，路径中不能有符号链接。
- 扩展名须与内容相符。PNG、JPEG、GIF、WebP 最多 8 MiB，单边最多 16,384 像素，总计最多 16,777,216 像素。UTF-8 编码的 HTML、SVG 最多 1 MiB。返回的是不可信的 Base64 编码文件内容，不是 URL。客户端不得直接访问 daemon 主机文件系统。Web 仅将 SVG 作为图片显示，在隔离环境中展示净化后的 HTML，不执行脚本、不联网、不加载关联的本地文件。
- 参数格式错误或缺失返回 `bad_request`；文件不存在、路径或权限受限、订阅或绑定失效统一返回 `not_found`。预览并发已满返回 `busy`。`unavailable` 的 `reason` 为 `too_large`（超过字节上限）或 `unsupported`（包括内容或图片尺寸不合要求）。

#### 其他功能与兼容性

- **重载**。`daemon.reload` 不带参数：daemon 重读自己的 `mogud.json` 和已启用插件的源码，只应用 `plugins` 列表（含已启用插件的私有配置，即共享的 `plugins/config.json`）、`planUsage` 与 `handoff.maxBytes`。调用方不能指定路径、源码或配置。结果（`proto.ReloadResult`）列出当前运行的插件 ID（含保留旧版本的插件），并为每个加载失败的插件给出一条脱敏说明。`mogud.json` 无效时返回 `backend` 且不做任何改动；已有重载进行中时返回 `busy`。重载影响所有客户端（插件状态清空，随后照常发送 `plugins.*` 事件），客户端不应自动重试。本机 `SIGHUP` 效果相同。
- **套餐额度**。`usage.plans` 返回所有后端实例的缓存额度（初始可能为空），并以幂等方式订阅本连接；之后的变化以整体替换的 `usage.changed` 只发给订阅者，直到 `usage.unsubscribe`（无参数）或断开连接。直接订阅独立于[套餐额度设置](#套餐额度设置)，不按已保存的开关过滤。没有直接订阅者时，只有内置采集会维持组的轮询。官方客户端不订阅。每条额度（`view.PlanQuota`）标明 `instanceId` 和 `provider`，并可带 `item`：该额度在其 provider 内的稳定键；不含凭据、用户名或账号标识。可选的 `short` 与 `logo` 分别承载终端和 Web 的独立展示元数据。每个上报的窗口和每项点数余额都是独立条目，有各自的 `item`，不合并。可选的 `windowMinutes` 为后端报告的窗口长度（一周为 10080），未知时缺省；`credits` / `unlimitedCredits` 描述点数余额。
- **账号**。`accounts.list`、`accounts.unsubscribe` 与 `accounts.changed` 用法相同。条目是按实例和提供方的公开登录元数据：`driver`、`type`（`oauth` 或 `api_key`）及可选 `username`。用户名或邮箱对所有订阅的客户端可见；密钥、令牌、账号 ID 和文件路径从不发送。
- **daemon 主机辅助功能**还包括 `models.preview` 和 `fs.dirs`（目录补全）。
- **Git 工作区**使用 `fs.git` 按目录查询，不需要会话。默认只返回轻量状态。请求 `withLines:true` 可获得改动文件数和增删行数。同一目录的查询可共享两秒内的缓存。同一文件同时有已暂存和未暂存改动时只计一次。状态列表被截断时（`truncated:true`），改动文件数只是下限。仅当 `linesKnown:true` 时，才可把省略的增删行数按零处理。行数合计已暂存和未暂存的文本差异，排除未跟踪文件和子模块。
- **文件补全**使用 `fs.files`。传入 `session` 使用会话工作目录，草稿将其留空并指定 `cwd`。查询不会启动 Pi。路径相对于搜索根目录，目录名以 `/` 结尾。默认按路径子串匹配，忽略大小写。请求并收到 `fuzzy:true` 时按有序子序列匹配，忽略大小写，文件名优先。未回显时仍按子串匹配处理。
  当前 daemon 最多检查 20,000 个条目。非空模糊查询先排序再截取，空查询保留遍历顺序。`limit` 非正或省略时返回最多 80 项，正数上限为 2,000。结果达到上限时，继续输入应重新查询。工作目录本身可以是符号链接，遍历时不进入其内部的符号链接。同一连接、同一根目录的并发非空模糊查询可共用一次遍历。过载时可能返回 `busy`。客户端只应显示对应标签最新输入的结果。

### 错误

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

### 兼容性

协议是面向第三方客户端的公开契约：

- **只增不改**。新的方法、事件和字段都以向后兼容的方式加入。同一协议版本内，已有的名称和含义不会改变。
- **忽略不认识的内容**。客户端必须忽略未知字段和未知事件。正因如此，daemon 新增功能时不会破坏你的客户端。
- **可选字段可能缺失**。许多字段为空时会被省略，请把缺失的字段当作零值处理。
- **不兼容变更才升版本**。只有那时 `proto.Version`（以及 `daemon.info` 中的 `protocol`）才会改变。

### 客户端负责什么

- **客户端状态与协议边界。** 标签、未发送草稿、滚动位置、布局与主题等展示状态归客户端；其余全部经公开协议向 `mogud` 获取，不直接读主机文件、不启动 agent（详见[架构：传输方式与状态归属](architecture.md#传输方式与状态归属)）。
- **设备凭据即执行权限。** 持有设备凭据即可让 `mogud` 以其系统用户身份运行 agent 与工具。请像密码一样妥善保管，严禁写入日志或可被记录的 URL。
- **公网传输保护。** 所有 TCP WebSocket 均走[传输加密](#传输加密)，但仍须在跨不可信网络时叠加可信 TLS 反向代理（`wss://`）或 SSH 隧道并完成配对。

### 完整示例

[最小客户端](../examples/minimal-client/main.go)仅依赖 Go 标准库、WebSocket 库与 `github.com/flynn/noise`，用于检查版本、列出活动会话（设 `MOGU_OPERATION_ID` 时查询已有回执，不提交输入），并在输出前转义标题、路径与错误中的控制字符。示例不实现 `/pair`，仅接受 `wss://` 或回环 `ws://`；另开终端启动 `bin/mogud` 并按[配对流程](#连接)取得设备凭据（PIN 与 `daemon.json` 私有 token 无效），再在仓库根目录用 Bash 运行：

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
mogud 0.2.1 on myhost (protocol 17)
1 running session(s)
  X5NDXAJYEVRMMM4NLDID6D7MYS  idle     Fix the login bug  (/home/me/project)
```

### 协议索引

协议 `17` 在全部非测试 `internal/proto/*.go` 文件（目前为 [proto.go](../internal/proto/proto.go) 和 [routes.go](../internal/proto/routes.go)）中定义的全部方法、事件与错误码（由 `tests/check-docs.py` 校验）。

| 章节 | 方法 |
| --- | --- |
| [守护进程](#版本检查) | `daemon.info`、`client.enableFeatures`、[`daemon.webBundle`](#android-web-更新)、[`daemon.reload`](#其他功能与兼容性)、[`daemon.shutdown`](#6-离开) |
| [会话列表](#列表与重开) | `sessions.live`、`sessions.list`（`indexName`、`nativeName`、`title`、`projectCwd`、`byLastUser`、`lastUserAt`、`delegatedBy`、`delegatedAt`、`omitArchived`、`lastDispatch`）、`sessions.dirs` |
| [Git 工作树](#git-工作树) | `worktrees.list`、`worktrees.create`（`branchHead`、`overwriteBranchHead`） |
| [历史管理](#改名删除与隐藏) | `sessions.rename`、`sessions.delete`（Pi 冷读对账、`deleteSubagents`、`subagentCount`、`subagentWorktreeCount`、`removeWorktree`、`worktreeRemoved`、`subagentWorktreesIncomplete`）、`sessions.deletePreview`、`sessions.hide`、`sessions.restore` |
| [项目](#1-发现) | `projects.list`、`projects.add`、`projects.use`、`projects.rename`、`projects.pin`、`projects.delete` |
| [主机查询](#其他功能与兼容性) | `models.preview`、[`commands.preview`](#4-操作)、`fs.dirs`、`fs.files`、`fs.git` |
| [文件预览](#助手回复中的文件预览) | `fs.preview` |
| [会话句柄](#2-获取会话句柄) | `session.new`（`projectCwd`）、`session.open` |
| [订阅与历史](#3-订阅并跟随) | `session.subscribe`、`session.history`、`session.itemChunk`（可选 `view.Item.operationId`） |
| [工具视图](#声明式工具视图) | `session.toolView` |
| [路由与恢复](#路由提交) | `session.submit`、[`session.handoff`](#交接摘要)、`operations.get`、`operations.acknowledge` |
| [会话操作](#4-操作) | `session.abort`、`session.compact`、`session.models`、`session.commands` |
| [对话框与问卷](#5-回答对话框) | `session.dialog` |
| [离开](#6-离开) | `session.unsubscribe`、`session.close` |
| [分叉](#7-从某一轮分叉) | `session.fork` |
| [插件命令](#插件命令与共用块) | `plugins.run` |
| [摘要](#会话摘要) | `session.summary` |
| [插件设置](#插件设置) | `plugins.list`、`plugins.reload`、`plugins.setEnabled` |
| [后端工具](#后端工具设置) | `backend.tools`、`backend.setToolDisabled`、`backend.setToolHook`（`pending`、`hook`） |
| [子会话](#子会话设置) | `delegates.list`、`delegates.update` |
| [套餐设置](#套餐额度设置) | `usage.settings`、`usage.setEnabled`、`usage.setSource` |
| [额度与账号](#其他功能与兼容性) | `usage.plans`、`usage.unsubscribe`、`accounts.list`、`accounts.unsubscribe` |

| 接收方 | 事件 |
| --- | --- |
| 所有连接 | [`sessions.live`、`sessions.changed`、`projects.changed`](#1-发现)、[`usage.footerChanged`](#侧栏额度底栏)、[`backend.toolsChanged`](#后端工具设置)、[`delegates.changed`](#子会话设置)、[`usage.settingsChanged`](#套餐额度设置) |
| 所有连接（插件） | [`plugins.commandsChanged`](#插件命令与共用块)、[`plugins.changed`](#插件设置)、[`plugins.summaryChanged`](#会话摘要) |
| 会话订阅者 | [`session.patch`](#3-订阅并跟随)、[`session.operationChanged`](#路由提交)、[`session.notify`、`session.editor`](#5-回答对话框)、[`session.closed`](#6-离开) |
| 额度、账号各自的订阅者 | [`usage.changed`、`accounts.changed`](#其他功能与兼容性) |

[错误码](#错误)：`bad_request`、`conflict`、`unknown_method`、`not_found`、`busy`、`read_only`、`backend`、`unknown`、`internal`、`unavailable`

## English

<a id="the-mogu-protocol-v17"></a>
<a id="the-mogu-protocol-write-your-own-client"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Architecture](architecture.md#english) · [Protocol index](#protocol-index)

The terminal client (`mogu`, TUI), Web, and third-party clients all talk to `mogud` over the same public WebSocket JSON RPC v17 protocol, with no private API; you only need a WebSocket library, a JSON parser, and [transport encryption](#transport-encryption) over TCP, without Go or this repository's code.

1. [Connect and authenticate](#connecting) (TCP `auth: 3` is independent of the JSON protocol version), then [check the version](#version-check) (no [feature negotiation](#feature-negotiation) needed in v17; mismatches are [rejected](#compatibility)).
2. Follow the [typical flow](#typical-client-flow) to discover, open, and subscribe to sessions; look up methods and events in the [protocol index](#protocol-index) and see [A complete example](#a-complete-example) for a runnable client.
3. **Before writing, read [Routed submissions](#routed-submissions) and [Errors](#errors)**: if a reply is lost, look up the original `operationId` and never resend automatically.

Authoritative wire definitions and patch logic live in [proto.go](../internal/proto/proto.go), [routes.go](../internal/proto/routes.go), [pairing.go](../internal/proto/pairing.go), [view.go](../internal/view/view.go), and [Snapshot.Apply](../internal/proto/apply.go).

### Connecting

| Endpoint | Auth | Purpose |
| --- | --- | --- |
| `GET /ws` | device or embedded Web credential, proven inside the encrypted channel | The protocol. One WebSocket per client connection |
| `GET /pair` | Noise with a single-use invite | Pairing: obtain a device credential |
| `GET /healthz` | none | Liveness check: `{"ok":true,"protocol":17,"auth":3}` |
| `GET /` | none | Embedded Web UI, if built in |
| `POST /web/local` | same origin on an eligible listener | Temporary embedded Web credential |

The daemon listens on loopback, `127.0.0.1:8765` and, if available, `[::1]:8765` by default, and optionally on literal private IPv4 addresses (`mogud --listen`, comma separated). From another machine, connect with `wss://` through a trusted TLS reverse proxy, with `ws://` through an SSH tunnel to a loopback address, or, on a private network, with `ws://` to the daemon's private IPv4 address. On TCP, both WebSocket paths always run the [encrypted transport](#transport-encryption), including over plain `ws://`; TLS or SSH add an outer layer. Do not use plain `ws://` to a public address or a host name, and do not follow redirects.

The daemon's private token is never accepted over TCP. Send no credential or PIN in the upgrade: the daemon refuses with HTTP `401` an `Authorization` header, a URL query, or an incorrect subprotocol offer. Revoking a device closes its open connections. JSON requests start after the handshake below.

**Pair a device.** See [pairing.go](../internal/proto/pairing.go) for the wire types.

1. On the host, run `mogud --pair` or `mogud pair open` to display a single-use, 43-character invite (`PIN:`) valid for at most two minutes.
2. Open `GET /pair` (replace the final `ws` path segment with `pair`). Complete the [pairing handshake](#pairing-handshake), then send one encrypted message: `{"version":3,"invite":"<PIN>","label":"<device name>"}`.
3. On `{"version":3,"state":"pending","check":"123456","expiresAt":<ms>}`, display the check code. The user compares it with the host's code and approves on the host.
4. Accept `{"version":3,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}` **only after `pending` on the same connection**. Use the credential to connect to `/ws`.

A wrong PIN, exhausted attempts, host cancellation, expiry or disconnect yields `{"version":3,"state":"failed"}` or a closed connection, without a reason.

**Where the URL and credential come from.**

- A remote client that needs pairing (including standalone Web) gets its credential by pairing; the user supplies the URL. The official client reads `MOGU_URL` and `MOGU_TOKEN` (the device credential); doing the same keeps your client familiar. See [Pairing and remote access](configuration.md#pairing-and-remote-access).
- Embedded Web links use `http(s)://host[:port]/#pin=…`. Derive `ws(s)://host[:port]/ws` from the page origin. Remove the fragment before connecting. An explicit `#daemon=…&pin=…` takes precedence; never fall back on an invalid address.
- Embedded Web can request a credential via `POST /web/local` (no query; plain text, `no-store`). Issuance and use on `/ws` require the same listener, matching port and exact HTTP `Origin`. On loopback (`localWebAutoConnect`, default on), the peer must be loopback and the host must match the listener IP or be `localhost`. Private listeners require explicit `trust@` and a literal private IPv4 host, which may differ from the bind IP for TCP forwarding. Forwarded headers never grant access. Anyone reaching an enabled listener can use it. Keep the credential in memory and request it again on reconnect. It expires with the listener and is not a paired device.
- Local clients of the official TUI do not pair: they use the private Unix socket `<state dir>/daemon.sock` (mode `0600`) with the daemon's private token, both found in the discovery record `<state dir>/daemon.json` (mode `0600`, fields `pid`, `url` (first loopback listener, otherwise the first listener), `urls` (all listen addresses), `web` (optional, embedded UI available), `socket`, `token`, `agentDir`, `startedAt`; see `Endpoint` in [proto.go](../internal/proto/proto.go)). The private token is accepted only on that socket, never over TCP. The file is removed when the daemon exits cleanly.

**Message size.** Snapshots of long sessions can be several megabytes. Limits apply to each decrypted JSON message: the daemon accepts up to 16 MiB on `/ws` and 1 KiB on `/pair`; official clients accept 128 MiB and 4 KiB.

<a id="network-transport"></a>

#### Transport encryption

`/healthz` reports the TCP transport version (`auth: 3`) and JSON protocol version (`protocol: 17`). The `/ws` upgrade rejects a mismatched RPC version. On the private Unix socket, offer only `mogu.rpc.v17` for `/ws` and verify that it is selected. Use the private token in `Authorization` and unencrypted JSON text frames.

Over TCP, offer exactly `mogu.noise.v1, mogu.rpc.v17` in that order in one `Sec-WebSocket-Protocol` header for `/ws`, and only `mogu.noise.v1` for `/pair`. Verify that the daemon selected `mogu.noise.v1` on either path. Every later message is a binary WebSocket message; never fall back to plaintext. Notation: strings are UTF-8, `||` concatenates, `HMAC` is HMAC-SHA256. Both paths use `Noise_NNpsk0_25519_ChaChaPoly_SHA256` with empty handshake payloads, so each Noise handshake message is 48 bytes (ephemeral key and tag). The daemon allows 10 s for a handshake and at most 16 concurrent `/ws` and 4 `/pair` handshakes (more get HTTP `503`).

**`/ws` (paired device or embedded Web).**

1. `V = SHA-256(credential)` over the whole `mogu_dev_…` string. Pick a random 32-byte `nonce`. `tag = HMAC(V, "mogu.noise.v1/lookup" || nonce)`, `psk = HMAC(V, "mogu.noise.v1/key" || nonce)`, `prologue = "mogu.noise.v1/ws" || nonce || tag`.
2. Client → `nonce || tag || msg1` (112 bytes). The daemon matches `tag` against its stored hashes and, for eligible requests, the temporary credential hash; with no match it closes with code `4401`.
3. Daemon → `msg2` (48 bytes). The client sends nothing more until `msg2` authenticates.
4. The first encrypted message from the client is the credential itself (not JSON). The daemon checks `SHA-256(credential) = V` and answers the encrypted text `ok`, then for paired devices rechecks the device against its current list before handling requests (a device revoked meanwhile may see `ok` and then be closed). Only after `ok` send JSON. The stored hash alone does not grant access.

Close code `4401` is unauthenticated. Report it as "credential not accepted", but never delete the credential, try another one or fall back because of it.

<a id="pairing-handshake"></a>**`/pair` (PIN).**

1. The host encodes 32 cryptographically random bytes as 43 unpadded base64url characters. Accept only canonical encodings (including zero unused bits). Use the decoded 32 bytes directly as the Noise `psk`, with `prologue = "mogu.noise.v1/pair"`. Never substitute a short code or a user-chosen password.
2. Client → `msg1` (48 bytes, no prefix). A complete message spends one of the window's 5 attempts, shared by all clients and never refunded, even on authentication failure or disconnect. After verification, daemon → `msg2` (48 bytes).
3. Only after verifying `msg2` does the client send the encrypted pairing JSON above, with the original 43-character string as `invite`. Close on handshake failure; never fall back to the old 7-digit PIN.

**Records.** Each direction uses its Noise transport cipher (counter nonces, empty associated data). A JSON message is split into chunks of at most 65,518 bytes. Each chunk gets one leading flag byte (`1` = more follows, `0` = last) and is encrypted into one binary WebSocket message of at most 65,535 bytes. Non-final chunks must be full. Empty messages, other flags, oversize messages and failed decryption (tampering, replay, reordering, truncation) end the connection; never reuse its keys. Deliver a message only after all of its chunks authenticate.

**Protects** the PIN, credential and every frame from eavesdropping and modification on the network path, with fresh ephemeral keys per connection. **Does not protect:** traffic metadata (addresses, timing, sizes, path) or `/healthz`; a browser page whose code can be altered (for example served over plain `http://`); an already leaked credential (revoke it and pair again). The hashes in `paired-devices.json` authenticate the daemon: whoever holds them can impersonate the daemon to those devices and receive their credentials, so protect that file as a secret. This design has not been independently audited.

### Messages

Each logical message is a JSON object. TCP carries it in one or more [encrypted binary records](#transport-encryption); the private Unix socket carries it in one WebSocket text message. The object has one of three shapes (`Frame` in proto.go):

```text
client -> daemon   request    {"id":N,"method":"...","params":{...}}
daemon -> client   response   {"id":N,"result":...}   or   {"id":N,"error":{"code":"...","message":"..."}}
daemon -> client   event      {"event":"...","data":{...}}
```

- **Requests.** The client picks `id`s: start at 1 and keep them unique on the connection. Send `"params":{}` for methods without parameters.
- **Responses.** Every request gets exactly one response with the same `id`, either `result` or `error`. A method with no result returns `"result":{}`. Responses are not necessarily in request order, and events may arrive between a request and its response, so match responses by `id`.
- **Events.** Pushed by the daemon, never answered. Tell them apart from responses by the `event` field.

Each nonempty line below is a separate JSON frame. The paths are shortened.

```jsonl
{"id":1,"method":"daemon.info","params":{}}
{"id":1,"result":{"version":"0.2.1","protocol":17,"features":[],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

#### Ordering

Frames sent to one connection are totally ordered and consistent with the daemon's state. A response that carries a snapshot is sent before any patch produced after that snapshot, and the patches of one session carry consecutive revision numbers. A client that falls too far behind is disconnected; reconnecting and subscribing again is always safe.

### Version check

Call `daemon.info` first and compare `protocol` with the version you implement (currently `17`). The version only changes for incompatible changes; within a version, the daemon may add methods, events and fields at any time. `now` is the daemon's clock (Unix milliseconds), useful for countdowns when client and daemon clocks differ. `/healthz` also reports the protocol version without authentication.

The optional `daemon.info.buildRevision` identifies the mogud build (short Git revision, with `-dirty` for local changes). Use `protocol` for compatibility decisions. Builds without revision metadata omit the field.

#### Android Web updates

`daemon.webBundle` serves the Web client embedded in the current `mogud` over authenticated RPC only. Older daemons may return `unknown_method`; builds without Web return `not_found`. Never fall back to an HTTP download.

1. Send `{}` on a manual check. The result includes content identifier `id` (shared with APK builds), display version `build`, native interface version `bridge` (currently `1`), lowercase hex ZIP digest `sha256` and ZIP byte count `size`, without `data`.
2. Check the interface and content ID, then show the source and version. This code can access all saved pairings. Only after the user confirms trust, send `{"sha256":"…"}` on the same connection. A mismatch returns `conflict`; a match adds standard base64 `data` to the result. Check again after disconnecting or switching sources.
3. Verify the digest before installation. The ZIP is limited to 4 MiB, 256 files and 16 MiB extracted. It contains a local `index.html`, public files, JS and CSS under `assets/`, without the browser’s same-origin authorization marker. The digest pins the approved content; it is not an independent publisher signature.

#### Feature negotiation

Protocol 17 includes all current methods and events. `daemon.info.features` is `[]`. The optional `client.enableFeatures` request returns `{"features":[]}`; no negotiation is needed. Backend and route availability still vary. The handshake rejects any protocol version mismatch. Feature negotiation cannot downgrade the protocol.

### Typical client flow

Use a distinct ID for each scope.

| ID | Lifetime and use |
| --- | --- |
| Frame `id` | Match one request and response on this connection. |
| `logicalId` | Reopen a session on the same daemon across reconnects. |
| `session` | Address a temporary handle for subscriptions and actions. |
| `operationId` | Look up the original submission after a lost reply. |
| `bindingEpoch` | Guard an action against a change of writer. |

#### 1. Discover

- `sessions.live`: sessions that are running on the daemon now (they have an agent process).
- `sessions.list` `{"cwd":"...","limit":N}`: session history on disk, newest first; both fields optional. Clients can page and search it on the daemon (see [indexed lists](#listing-and-reopening-sessions)).
- `projects.list`: named project directories, pinned projects first, then most recently used first (`lastUsed` descending; equal values keep the stored order). Every `projects.*` reply and `projects.changed` uses this order; it is only the order of the list sent, not of the stored file. `sessions.dirs`: recently used directories.
- A project reference combines its name and directory. Several names may share a directory. An edit that creates a duplicate pair, addresses an ambiguous pair or would exceed the 4 MiB file limit returns `bad_request` and preserves the stored list.

Global events keep these lists fresh without polling: `sessions.live` (full replacement), `sessions.changed` (history changed; call `sessions.list` again) and `projects.changed` (full replacement).

##### Listing and reopening sessions

`logicalId` is the persistent session ID assigned by Mogu. It differs from the backend's native ID and the temporary `session` handle. Each new session maps to a single native session on one backend instance.

- **Read a row.** Look for `logicalId`, optional `parentLogicalId`, instance `source`, `availability` and per-instance `discovery` status. `storage_changed` means another inode replaced the original path, not that the file is `missing`.
- **Page or refresh.** Pass `next` as `cursor` with the same query. If the query or list generation changes (`unavailable/list_changed`), restart at page one. Set `refresh:true` for an asynchronous rescan. On `sessions.changed`, fetch the list again. Directory discovery is independent of pagination.
- **Reopen.** Pass exactly one of `logicalId` and `file` to `session.open`. Use `file` for an explicit initial open and `logicalId` to reopen. Use the returned `session` as a temporary handle.
- **Read without a writer.** Listing, opening and subscribing do not acquire a writer.
- **Delegated sessions.** In `SessionInfo` and `SessionSummary`, optional `delegatedBy` names the delegating session’s `logicalId` on the same daemon. Unlike `parentLogicalId` (a fork), this does not imply shared history. Ordinary lists exclude children before counting and pagination, except when an earlier version permanently deleted the parent but kept the child. Such rows retain `delegatedBy`. Directory suggestions still exclude all children. Explicit `logicalIds` lookups, archives and `sessions.live` retain them. Use live child activity and outstanding requests on the parent row; open a child by its own `logicalId`.
- **Hidden sessions.** Snapshots and `sessions.live` mark hidden sessions with the optional `hidden:true`. A running hidden session stays in `sessions.live`. Omit its ordinary sidebar row. If a hidden child needs approval or an answer, link to the request from the parent row, or show an unnamed action when that row is unavailable. Opening the request does not restore the session. Hide/restore refreshes the list and live row without stopping the writer or changing native history.

- **Indexed lists.** Send `indexed:true` to answer from the daemon's session index and in-memory titles without waiting for native history; the default page is 20. `query` or `source` implies `indexed`. Without `indexed`: 200 rows per page and titles read synchronously. `total` counts every match of the current directory filter, `hidden`, `query` and `source`, including `0`. The search does not cover transcript bodies, and no body text is persisted. Missing native names and search previews are filled in the background on a best-effort basis, even for rows with an indexed alias: `titlesPending:true` means titles are still loading, so a search may find more after the next `sessions.changed`. Very large searches have a bounded background budget, so a title not yet loaded can be missed. The continuation also covers the filters and the matching rows; when they change, restart at page one on `list_changed`.

`sessions.list {"byLastUser":true}` sorts by the last confirmed user send, newest first. It works on plain pages, including `indexed` and either `cwd` or `projectCwd`, but not with `query`, `source` or `logicalIds`. Keep the sort fixed across pages. Rows with known times precede unknown ones, which fall back to `modified` order.

On `byLastUser` pages, `SessionSummary` includes optional `lastUserAt`, also available in `SessionInfo` on `sessions.live`. It is the original dispatch time in Unix milliseconds, omitted when unknown. Assistant output and turn completion do not advance it.

`sessions.list {"projectCwd":"/app"}` matches one project path against either the recorded `projectCwd` or the actual `cwd`. This optional filter excludes both `cwd` and `logicalIds`. A `cwd` filter still matches only the exact working directory. Keep the project, filters and page size fixed across list and search pages.

`SessionInfo` and `SessionSummary` expose optional `projectCwd`; default to `cwd` when absent. Match either path for Recents, current-project history and live updates. A fork created by `session.fork` inherits the original session's project. Removing a worktree does not erase indexed ownership. No ownership is inferred for native sessions in independently managed worktrees.

Use `sessions.list {"delegatedBy":"parent-id"}` to page through published direct children across projects, including archived ones. Pending creations do not enter the page or its total. This implies `indexed` and accepts only `indexed`, `omitArchived`, `limit` and `cursor`. A child's optional `lastDispatch` is the recorded outcome of the latest delegated task (`completed`, `failed` or `interrupted`). Omission means no known final outcome. Prefer live activity or pending requests over that outcome; idle alone does not imply success.

For child sessions, `SessionInfo` and `SessionSummary` may include `delegatedAt`, the time the index first recorded the parent-child relationship (Unix milliseconds). The terminal and Web summary panels merge paged and live subtasks, then sort by `delegatedAt` ascending, breaking ties by `logicalId` ascending. Later dispatches do not update this timestamp.

`omitArchived:true` requires `delegatedBy`. It excludes archived children before counting and paging, except those with pending operations or delivery fences. These retained entries omit `lastDispatch` so that a previous outcome is not mistaken for the current state. Delivery changes can add or remove an archived entry, so refresh on `sessions.changed`. Keep filters unchanged across pages; restart from page one on `list_changed` after membership changes. Clients should also merge children that are starting, working or waiting for input from `sessions.live`.

Use `sessions.list {"logicalIds":["id1","id2"]}` to read summaries for up to 200 sessions across projects without opening them. Combine it only with `indexed`. The result includes only visible, non-hidden sessions. Match by `logicalId` and ignore unrelated rows.

##### Renaming, deleting and hiding sessions

`sessions.rename` takes `logicalId,name` or, for a session with a public file path, `file,name`. On every backend it sets only the alias in the Mogu index, even during a run. It neither stops the writer nor writes native history.

Since protocol 15, `SessionInfo` and `SessionSummary` no longer return a combined `name`. They always include `indexName` (the indexed alias, including a delegated session’s initial `title`), `nativeName` (the known native name), and `title`, with empty strings for missing values. Native renames update `nativeName` without overwriting or clearing `indexName`. `mogud` chooses `title` from `indexName`, then `nativeName`, then the first visible user message with text. Only the message fallback collapses whitespace and is limited to 100 Unicode code points including the ellipsis. Clients display `title` directly or a localized placeholder if empty. In history lists, `firstMessage` is a separate search preview. Reconnecting does not replay offline native renames.

`sessions.delete {logicalId}` deletes a single native Pi history on any Pi instance; `nativeDelete` signals this option on rows without `file`. The hint describes the session type, not readiness. Neither `file` nor `logicalId` deletion can force past a busy run or unresolved operations. Refusal stops nothing: it may return `busy` or `unavailable` (for example `writer_busy` or `native_mutation_unavailable`). Deletion requires confirmation that the attached writer is idle. Deleting the default Pi instance’s single native session by `logicalId` or `file` checks the exact member, file identity, outstanding operations and writer idleness.

For a Pi session with no open handle, `sessions.delete` may verify native history after confirming the deletion scope, using the same rules as a cold open to settle `accepted/terminal_unknown` or lift an `acknowledged` submit fence. Reconciliation never starts a writer, resends input or changes an unacknowledged `unknown`. Remaining unresolved operations block deletion without rolling back verified receipts. `sessions.deletePreview` does not reconcile operations.

`sessions.delete` can permanently remove an entry for a single native Pi session whose `.jsonl` is missing. For a confirmed missing session, the list omits the old path and signals deletion by `logicalId` with `nativeDelete`. Use `archivedId` for a still-archived session. A cached `file` for the default Pi instance can clear a missing entry only if it uniquely identifies an unarchived session. The original instance must verify the original storage root and confirm the file is absent. A list status, an unreachable root, a symlink, a replacement file or a permission error is not proof of absence. A writer or outstanding operation blocks deletion even with `force`. Success records permanent deletion in the index, retaining ownership and receipts without deleting any files.

To delete **only if still archived**, send `sessions.delete {"archivedId":"…"}` for each confirmed row, using its `logicalId` as the value. Omit `file`, `logicalId` and `force`. The daemon checks the archive state again under the same reservation used by `sessions.restore`; a visible row returns `unavailable/delete_changed`. All normal native deletion checks and `deleteAll` confirmation requirements still apply. Never retry with a different address.

For a Codex session with `deleteAll` in its summary or metadata, explicitly confirm permanent deletion of **every native history and all Codex-spawned descendant threads**. Then send `sessions.delete {"logicalId":"…","deleteAll":"…"}` with the exact value from the selected row. Omit `file`. The selected route does not determine the scope. Without confirmation these sessions still return `unavailable/hide_only`. If membership changes, refresh and confirm again after `delete_changed`.

For Antigravity CLI, use the same `deleteAll` confirmation and warn that the CLI may also remove spawned subagents. The daemon passes only the selected full ID to `agy conversations clean --yes`, without a preview or a store-wide idle check. For an existing session, it records deletion only if the command succeeds and the selected database is gone. If an archived session’s database is already missing, the daemon skips the command and clears the archive entry only after confirming that the ID has no summary or upload directory. A failed command may already have removed data. An ambiguous result returns `delete_unknown` and blocks writes and further deletion attempts for that session until `mogud` restarts.

Before deletion the daemon verifies ownership and checks for pending operations. It must confirm that any attached writer for the target is idle and release it normally. With no attached writer, the daemon leaves cleanup to Antigravity CLI without checking a separate native idle flag. An older Codex without deletion support returns `hide_only` if nothing was deleted. `delete_referenced` means Codex refused removal because a fork or attached thread still references this history. In both cases, ask separately before hiding. After `delete_partial`, refresh and confirm again to delete the remaining members. After `delete_unknown`, inspect native history and never retry automatically. A partial or uncertain result can close the old handle with `session.closed` reason `history_changed`. Successfully deleted groups disappear from both regular and hidden lists.

**Direct subagents.** Permanent deletion of a parent always includes all its direct children (`delegatedBy`), including archived sessions and native subthreads, not forks via `parentLogicalId`. Before confirmation, call read-only `sessions.deletePreview` with the same address (`file`, `logicalId` or `archivedId`) and `deleteAll` selector as `sessions.delete`. It returns `{}` when there are no direct children, otherwise `deleteSubagents`, `subagentCount` and optionally `subagentWorktreeCount`.

Show the child and exclusive worktree counts in the single permanent deletion confirmation. Warn about loss of uncommitted and untracked files. After confirmation, preserve the address and `deleteAll` and echo `deleteSubagents` unchanged. It binds the group and verified checkout identities. A missing or mismatched token, including a child added after an empty preview, returns `conflict` (`reason:"subagents_changed"`); refresh and ask again. Never confirm automatically when clearing the archive.

The daemon checks the whole group for busy writers, pending operations and deletion eligibility before deleting children first and the parent last. This is not atomic: stop on `delete_partial` or `delete_unknown` and inspect remaining histories; never retry automatically.

For a single `sessions.delete` (including `archivedId`), optionally set `removeWorktree` to the selected session’s exact `cwd` after explicit confirmation. Never substitute the current tab’s directory or set this field when clearing the archive. **Delete worktree** controls only the parent’s own worktree and starts unchecked. Do not offer this option for individual subagents. Only `deleteSubagents` authorizes removal of verified worktrees created for those subagents, never the shared parent directory.

Only after actual native history removal and complete session deletion does the daemon verify the path and Git membership against the indexed `projectCwd` and `cwd`, exclude the main worktree and run `git worktree remove --force`. It rechecks each child checkout before the parent checkout and skips shared or unverifiable directories. It does not check local changes or delete branches. Without any worktree cleanup the result is `{}`. If `subagentWorktreesIncomplete` is true, some confirmed child worktree removals could not be verified; warn the user. Only interpret `worktreeRemoved` when `removeWorktree` was requested: `{"worktreeRemoved":true}` or `{"worktreeRemoved":false}`. The latter means session deletion succeeded but removal was skipped or failed (including when history was only confirmed missing). Do not retry session deletion.

`sessions.hide` and `sessions.restore` take `logicalId`; query `sessions.list({"hidden":true})` to find hidden rows. Hiding does not delete native files or revoke a pending approval for a current subscriber. Answer with the current dialog ID and binding epoch. For a hidden Pi session, the daemon must verify ownership and delivery state and confirm the writer is idle before stopping it to delete the history. Use the refreshed action grants after restoring a session.

##### Git worktrees

`worktrees.list {cwd}` checks only the given absolute directory on the daemon host, resolving symlinks but never searching parents. Outside a checkout root (including ordinary subdirectories and bare repositories), it returns `{"worktrees":[]}`. Otherwise it returns `{worktrees,defaultDir?}`, skipping bare, prunable and missing entries and unfinished worktrees locked with `mogu: checkout incomplete`. **The selected checkout comes first**, even when linked. Each row is `{cwd,branch?,head?}`: resolved absolute path, short branch name (absent for detached HEAD) and commit hash (absent before the first commit). `defaultDir` points to `worktrees/` in the daemon state directory (normally `~/.config/mogu/worktrees`). Listing does not create it. Without a configured state directory, the daemon omits `defaultDir` and requires an explicit `path` for creation. More than 256 other checkouts is an error, not a truncated list.

`worktrees.create {cwd,name,base?,branch?,path?,overwriteBranchHead?}` requires such a checkout root and returns the new worktree object directly. Creation is rejected at the list limit.

- `name` is required: one nonblank directory component other than `.`, `..` or `.git`. Neither the name nor the optional fields may contain control characters.
- `base` defaults to the selected checkout’s `HEAD` and must resolve locally to a commit. `branch` defaults to `name` and must be a valid branch name without namespace conflicts, not `HEAD`. Neither may start with `-`.
- `path` defaults to `defaultDir/name`. It must be a clean absolute path that does not exist, even as a symlink. After resolving existing parent symlinks, it must contain no `.git` component and must not equal or fall inside any registered checkout of this repository.

By default only a new branch without upstream tracking is allowed. For a local branch eligible for reset, the `conflict` error includes its full commit ID in `branchHead`. Warn that resetting to `base` may lose commits unique to the branch. Only after explicit user confirmation may the client repeat the same parameters with `overwriteBranchHead: branchHead`. A changed tip, another checkout using the branch (including reservations by `git rebase --update-refs`) or any other conflict blocks the reset.

Creation makes missing parents and the destination, then checks out files. It creates no project or session. Git hooks and fetching are disabled; creation fails if smudge/process filters cannot be ruled out. Each daemon allows four concurrent lists (5 s) and one create (60 s); excess requests get `busy`. Missing roots return `not_found`, invalid inputs or excess checkouts `bad_request`, branch or path collisions `conflict`, and Git or filesystem failures can return `backend`. Errors do not expose Git output.

Disconnecting does not cancel an admitted create. Failures can leave partial changes. On `unknown`, timeout or lost reply, **never retry or clean up automatically**. List again and inspect the branch and path before deciding.

#### 2. Get a session handle

A `SessionInfo.session` handle can be reclaimed. Keep the daemon identity and `logicalId` for reopening.

In `meta.working`, `turn` counts model calls in this run, not conversation history. Zero means unknown; omit that metric. When the optional `lineOnly` flag is true, show statistics on the working line only: the request can finish without a corresponding transcript item. For Antigravity CLI, `input` (including cache reads) and `output` are cumulative request snapshots, not deltas or context occupancy. A final snapshot replaces the live one. Usage does not acknowledge delivery.

The optional `SessionInfo.workingStartedAt` is the start of the current active run in Unix milliseconds on the daemon clock. It appears in `sessions.live`, so a client can show elapsed time without subscribing; correct it with the offset from `daemon.info.now`. It is absent when no run is active. The daemon does not push updates just to advance the clock.

The optional `daemon.info.backends` map (`map[string]view.BackendIdentity`, keyed by backend instance ID on that daemon) publishes presentation-only visual identity metadata (`name`, `short`, `logo`) without credentials, storage roots, or raw configuration; always scope lookups to the originating daemon's `daemon.info`. For running sessions before native history publication populates `SessionInfo.source`, optional `SessionInfo.backendId` names the owning backend instance so clients can display its identity without inspecting models or treating the session as saved.

- For a new routed session, keep the draft locally until the first send. Use `models.preview` to choose an available route, then call `session.new` with `cwd` and `routeId` as described in [Routed submissions](#routed-submissions).
- For history, call `session.open` with `{"logicalId":"…"}`.

`session.new` and `session.open` return `{"session":{...SessionInfo...}}`. A cold open does not start a writer. If the handle already owns a writer, reopening joins its live view without rereading native history. A just-finished turn may still arrive in a later `Patch`.

- **No route selected.** This alone does not make an available session `readOnly`. Stage a route locally.
- **`readOnly`.** The writer or session is unavailable. If only the instance ID changed and the driver and storage root stayed the same, verified history remains readable by its original `logicalId`. Even when `source` names the new instance and `availability` is `available`, submitting on its route returns `unavailable/history_unavailable` and `session.handoff` returns `unavailable/handoff_unverified`. Neither starts a writer.
- **`unavailable/binding_changed`.** The native binding changed during the request. If it changes during open and a writer or write barrier prevents the old handle from retiring, the daemon returns this error rather than waiting. Reopen by `logicalId` and subscribe again. This error says nothing about input delivery.

#### 3. Subscribe and follow

The chat projection omits identified internal reports to a parent and successful delegation tool activity. It keeps user input, assistant replies, errors and requests for user action. Subscription snapshots, patches, history pages and item chunks use this same projection. Only visible user messages can be fork targets. Do not filter messages by their text or adjust indices to account for hidden native items.

`session.subscribe` `{"session":"<handle>","maxBytes":65536,"toolDisplay":true}` returns a **Snapshot**: session metadata and a window of recent items at one revision. Abbreviated (`…` marks omitted content):

```text
{"id":4,"result":{
  "revision":3,
  "meta":{"session":"X5ND…","title":"Fix the login bug","cwd":"/home/me/project","phase":"live","status":"idle","busy":false,
          "model":{"id":"fixture-model","provider":"test","contextWindow":200000},"thinking":"medium",
          "stats":{…},"working":{…},"messageCount":7, …},
  "items":[{"id":"e0/0","role":"user","text":"Hello","messageIndex":1}, …]
}}
```

`meta` is the session state (`SessionMeta`: status, model, `pendingOperations`, pending dialogs, Git status and more). `items` is the transcript as display items (`view.Item`).

A `user` item may carry `operationId` (string) when the current writer can associate it with a submission. Replace only the matching local echo once the item is displayed, including after deferred loading. Do not match by text or attachments: the backend may rewrite both. This hint may be absent, including on history reload. It is not a receipt, delivery evidence or a fork cursor.

**Validate each `session.patch` in full before changing local state.** Match it to the subscribed handle. If any check below fails, leave the snapshot unchanged and **resubscribe** to replace it.

1. Require `windowReset` to be absent or false, a nonnegative `itemBase` (default 0) and `revision` exactly one greater than the current revision.
2. If `items` is present, calculate the new tail starting at absolute index `start`. Reject a negative start, a gap after the current end or a replacement that ends before `itemBase`. For a paged snapshot, skip replacement items before the base. An empty replacement truncates the tail.
3. Check `deltas` against the **resulting** items. Reject negative indices. Skip nonnegative indices before `itemBase`. Otherwise `index - itemBase` must locate a loaded item with matching ID, not a placeholder or tool summary.

Then apply in this order: replace `meta` wholesale if present, replace the tail if supplied, append `text` and `thinking` for each applicable delta, and finally advance `revision`.

Example of two successive patches, starting from revision 6 with item `live-2/0` already at index 8.

```jsonl
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":8,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

See [`Snapshot.Apply`](../internal/proto/apply.go) for the reference implementation. On `ErrResync`, resubscribe and replace the local snapshot.

**Paged history.** The `maxBytes` budget defaults to 64 KiB if omitted or zero. It covers encoded transcript items, not metadata or the entire WebSocket message. Snapshot `itemBase` is the absolute index of the first returned item (default 0).

- At the top of the loaded history, call `session.history` with `{session,before,revision,maxBytes}`, using the current base as the exclusive `before`. The result `{revision,itemBase,items}` covers exactly `[itemBase,before)`. Prepend it only if the session, revision and boundary still match. A stale revision conflicts: discard the page rather than mixing revisions. At base 0 there is no earlier page.
- An item too large for a page is represented by a placeholder with `deferredBytes`. When space permits, a placeholder without a card may include a plain `text` preview: the beginning of a user message or the latest assistant or tool output. It is still a placeholder: never append deltas to the preview or splice it into the original. To load the original on demand, call `session.itemChunk` with `{session,index,revision,offset}` (absolute item index; start at byte offset 0). Each reply is `{revision,data,next,done}`. Base64-decode each `data` separately, append the bytes and use `next` as the next offset until `done`. Parse the assembled item JSON only then; never combine chunks from different revisions. `deferredBytes` is the length of exactly those assembled bytes, including any complete `display`. With `toolDisplay`, a placeholder for a tool, including a running tool, can carry a compact `display` without `detail`, evaluated from the original item. It then also carries the item's `toolName` and `toolId` when each fits whole in the page budget; identifiers that do not fit are omitted, never truncated, and the card and item `id` take precedence. Show an available compact card in place of an older cached card while the full item loads. Without a compact card, the placeholder has no tool identity.
- Add `"lazyToolDetails":true` to a paged subscription to receive finished tools, including those with a tool view, as summaries: `toolSummary: true`, an argument hint `toolHint`, a short output preview in `text`, plus identity, status and source fields, without arguments, details, attachments or thinking. Snapshots, history pages and patches budget the summary size, so a large Bash output, file or diff no longer fills a page; summaries are never `deferredBytes` placeholders and advertise no full size. Running tools keep streaming within the page budget. If the whole replacement would exceed the budget, it can include a `deferredBytes` placeholder for a running tool alongside later items, even if the tool would fit by itself. When the tool finishes, a later patch replaces it with a summary. Fetch the original only when the user expands it or opens native details, through the same `session.itemChunk` call using the item's absolute index and the current revision. Clients may cache the full item and show it in place of the summary until a patch replaces that item or the client resubscribes.
- Patch indices remain absolute; for a loaded item subtract the current base before indexing the local array. On `windowReset: true`, resubscribe with the same byte budget instead of applying the patch. Clients may hold different amounts of history at the same revision.

##### Declarative tool views

Request `toolDisplay:true` on **each** `session.subscribe`, including resubscriptions, not on `session.history` or `session.itemChunk`. Without it there is no `display`, even if a plugin is active.

The daemon can attach a resolved [`display`](../internal/view/tool_display.go) to a tool item in snapshots, replacement patches, pages and reassembled full items. For example, the value on a lazy summary might be:

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- `plugin` identifies the source: an enabled plugin ID, or the reserved `@host` for [templates built into mogud](tool-views.md#worker-and-built-in-templates). Do not treat `@host` as a plugin that can be listed or configured. The other fields are optional: `expanded` suggests initial expansion; `title` and `badge` are span arrays; `blocks` is the card body. Current tool cards set `genericDetail:true`: keep the host’s native tool details. They do not preload `detail` or named pages, even on a full item. A card or row may carry `timer:{startedAt,finishedAt?}` in Unix milliseconds. Tick locally until a finish is supplied.
- Each span has `text`, optional `tone` (`default`, `muted`, `dim`, `accent`, `success`, `warning`, `danger`) and optional boolean `bold`, `italic`, `underline`, `strike`, `code`. Concatenate in order. Block `kind` selects `line`, `heading`, `text` or `field` with `spans` (and a plain `label` for fields); `code`, `output` or `markdown` with a `text` string; `section` with `label`, nested `blocks` and initial `collapsed`; `list` with `rows`; or `button` with `label`. `omitted` counts clipped lines or matching rows left out.
- A row may have `spans`, `meta` (also spans), optional `marker` (spans: a leading mark or icon; if their concatenated text is exactly `[loading]`, with no extra whitespace, clients show an accent-colored animated loading indicator instead, or a static fallback if they cannot animate, regardless of tool name or `markerLabel`; elsewhere this text is literal), `markerLabel` (plain text: the marker's screen-reader and hover label, not shown separately), `hint` (spans after the title that may be truncated; it does not change the named view title), `timer` and nested `blocks`. `collapsed:true` initially folds the row’s blocks.
- Treat all content as untrusted text. Only `markdown` allows inline emphasis, bold, strike and code; never execute HTML, links, terminal controls or commands. Skip unknown kinds. Keep the actual tool name, error state and access to the raw result. No template, callbacks or bridge instructions are needed. Missing or unusable views fall back to ordinary rendering.

**Paging and replacement.** The daemon evaluates the [active declaration](tool-views.md#english) against the original item. The native payload and history remain authoritative. The encoded card is limited to 8 KiB. Text can be shortened; invalid, empty or over-budget cards are dropped. Display bytes also count toward page limits. A page can omit a card to fit. A lazy summary or placeholder with an actionable card is enough for a named read; `session.itemChunk` still loads the original item, not the named page. Never merge a previous display into a replacement. An output change can turn an append into a tail replacement, and changing or disabling a plugin can refresh already loaded items. Honor `windowReset` and invalidate cached full items as for any other replacement.

**Read one named view.** With `toolDisplay:true` on this connection’s subscription, a user can open a tool card’s row or button by calling `session.toolView`. Send all four fields: the subscribed `session`, its current `bindingEpoch` **even when zero**, `item` = the parent `view.Item.ID` (wire `id`, not `toolId`) and `target` = that control’s opaque `action.id`. Never send a row position, `key` or page name as the target. For example, with illustrative IDs:

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]}}}
```

This is a read-only snapshot, not a new subscription. Neither loading history nor rendering a card triggers a read or a click. The daemon rechecks the subscription, history access and writer epoch on every read. It locates a unique parent in the full native snapshot and evaluates the current card again. The target binds the registry generation, session, parent, named view and stable key; the epoch is checked separately. This read runs no Lua callback and starts no writer. Missing required fields give `bad_request`; inaccessible or stale targets give `not_found`. The entire encoded result is limited to **64 KiB**. Text may be shortened; `unavailable` with reason `budget_exceeded` or `too_large` means the view could not be returned.

- `open` is a read-only [PluginView](#plugin-command-panels) with `container:"inspector"`.
- While the page is open, coalesce parent updates, avoid parallel reads of the same target on a slow link and discard replies for a superseded target or binding. After reconnecting, resubscribe first. Reread only for the same daemon, logical session, plugin and parent, using the unique matching row or button `key` on the new card and its **current** target and epoch. On missing or ambiguous identity, expiry or failure, show unavailability or native details. Never guess by position or replay `plugins.run` during recovery.

**Usage is not display data.** A Pi [usage declaration](tool-views.md#usage-projection) can contribute live counters to `meta.working` even for clients that omit `toolDisplay`. Use the daemon totals; do not add counters from the card again. Built-in `@host` templates never count usage; without an enabled declaration, such as the Pi Worker example, usage reported inside tool details is not counted.

##### Native Codex file changes and unknown items

For a `fileChange` tool, the full `view.Item.arguments` remains an array of paths and diffs. Newer daemons also project the operation in each entry’s `kind`. For `add` and `delete`, `diff` contains the complete source. For `update`, it contains a unified diff and `kind.move_path` may name the destination. Preserve the original path. Older entries without a kind can still show their supplied patch text.

`details.status` distinguishes a declined, failed or interrupted change. Use the item's result and error flags before claiming success. A live patch may be replaced during approval. When `details.deferred` is true, wait for recorded history to supply the large patch. If there was no textual output, a terminal item can carry a short result in `text` with `details.summary` set. A client showing the structured result can omit that duplicate. Lazy tool summaries still require loading the full item for the diff.

Each unrecognized native history item retains a separate `custom` row. Its text includes `[unsupported Codex item]`, a short type tag when safe, and its one-based position within the original turn. No raw native envelope is exposed.

##### Session extension views

Current daemons do not populate `SessionMeta.extensions` from `tool_result` or `extension_state`. Tool cards do not require this field.

`SessionMeta.extensions` is an optional ordered array sent only to subscribers of this session. No extra WebSocket subscription is needed. The first snapshot can arrive before the views. Replace the whole array with each new `meta` (absent array means empty); a patch without `meta` leaves it untouched. Example element:

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` identifies the stream. The local plugin declaration selects `renderer`, not the payload. Skip unknown renderers and invalid views. Official Web and TUI clients display no renderer, including `todos`; the field and format remain for compatibility and third-party clients. A valid `todos` view has a `steps` array whose entries each have a unique nonempty string `id`, a nonempty string `goal` and a `status` of `pending`, `in_progress` or `completed`; an empty array means no steps. Treat all backend text as untrusted plain text.

#### 4. Act

Use [`session.submit`](#routed-submissions) for routed input. Offer only actions granted by the latest `meta.actions`. For commands, compaction, handoff and fork, echo the displayed `target` (`phase`, `bindingEpoch`) to reject stale requests.

| Method | Params | Effect |
| --- | --- | --- |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | Stop the current run. Even on a pure Pi handle, clients may pin the displayed writer generation and the running operation ID. A mismatch stops nothing and returns `unavailable` with `stale_binding` or `stale_operation`, respectively. Without either guard, the request applies to whatever is running. Returns `{}` or `{"draft":string}` only to the caller. After an acknowledged stop, Pi can return unprocessed steering and follow-up text (in that order, separated by blank lines). Prepend it to the same editor's current draft for manual review; never auto-submit. Delivery receipts do not change. |
| `session.compact` | `{"session","instructions"?,"target"?}` | Compact the context on an existing live, idle, published writer. Cold sessions and unpublished drafts are rejected as `unavailable` without starting a writer. Pi accepts optional `instructions`; Codex does not support custom instructions, so omit the field. At most one compaction may be active per session; repeated or incompatible concurrent requests return `busy` immediately without queuing. Success is returned only after compaction finishes. |
| `session.models` | `{"session"}` | List models on the session's owning backend instance |
| `session.handoff` | `{"session","targetBackend","target"?}` | Prepare a read-only sanitized Markdown handoff draft for another ready backend instance ([Handoff disclosure](#handoff-disclosure)) |
| `session.commands` | `{"session","target"?}` | Slash commands offered by the session's owning agent |

**Command completion:** If the selected or default available route has `commandPreview: true`, a draft can call `commands.preview {"backendId","cwd"}` on demand with the route's backend instance ID and the absolute working directory. Both this method and `session.commands` return `{"commands":[{"name","description"?,"source"?}]}`. A preview may start a temporary process and load project extensions, but does not create or wake a session or send a prompt. Discard old lists and late replies when the instance, directory, binding or connection changes. Preview failures do not affect built-in or plugin commands.

Existing sessions require `meta.actions.commands`. Use `session.commands` on a live session, following the latest grant even during a reply. For cold completion, use `commands.preview` only if the route matches the owner. Before explicit execution, wake and recheck with a targeted `session.commands` request. Keep the draft if the command is no longer available; do not send it as an ordinary message.

Progress is reported through patches, not through the response. Patches can arrive before the response to the request that caused them.

##### Routed submissions

Protocol support does not verify login, model availability or permission to perform a particular handoff.

**Choose a route and create a session**

Use `models.preview` for drafts and `session.models` for existing sessions to get `routes` (`session.models` returns only routes belonging to the session's owning backend instance). Treat `routeId` as opaque. For a new draft without an explicit selection, TUI and Web each look for the last `routeId` the user selected on this daemon among routes with `available: true`. If there is no match, use the first available route in response order without overwriting the saved choice. For handoffs, restrict both steps to `targetBackend`. Never silently substitute a route for an explicit selection.

To create the session, send `session.new {cwd,routeId,thinking?,projectCwd?}`. Creation takes no client operation ID. If creation fails or the reply is lost, keep the original project, worktree, text and images for the user to retry. Never replay `session.new` automatically or submit input without a session identity.

For a linked [Git worktree](#git-worktrees), pass the selected project's absolute checkout root as `projectCwd` and the other checkout's canonical path from `worktrees.list` as `cwd`. For ordinary sessions omit `projectCwd` or set it equal to `cwd`. Clients need not rediscover worktrees on first send. Before starting a new writer the daemon verifies that `cwd` is still a distinct checkout registered to that project; a mismatch returns `bad_request` without creating a session. This check does not lock out concurrent filesystem or Git changes.

- Keep model, thinking and speed preferences on the client. Pass an available `routeId` directly on every `session.submit`. Choose optional `thinking` from `routes[].thinking` and attach images only if `routes[].images` is true. Selections do not require version coordination.
- When checking a selected instance, `unavailable/model_catalog_timeout` and `unavailable/model_catalog_unavailable` mean the model directory could not be verified. Unlike `route_unavailable`, these are not evidence that the model disappeared. No fallback or automatic resend is performed.
- Optional `routes[].speeds` lists supported speed overrides. Only a submission starting a new turn may set `session.submit.speed` to a value from that list. Omission inherits the backend setting. `normal` requests standard speed. The writer checks support again before sending. Live `SessionMeta.model` and `SessionMeta.thinking` describe backend state, not client preferences. `SessionMeta.speed` appears only for verified live speed.

**Submit an input**

`session.submit {session,operationId,routeId,text,images?,speed?,handoff?,thinking?}` sends directly on the session's owning backend instance. Set `handoff:true` on the explicit submission of a prepared handoff draft so notifications omit `turn.input` without having to parse the editable Markdown. Check two optional hints in the session metadata at the current `revision`:

- `switchState` describes routing (`preparing`, `dispatching`, `blocked` or `unknown`). If absent, do not infer a state or permission to write.
- `activeRoute` and `activeThinking` describe the running request. Match both exactly (including omission) and omit `speed` during a run. The daemon rejects mismatches and busy states that cannot accept input before writing, without changing settings.

An idle session starts a turn. During a run the backend injects input natively, without a general guarantee of targeting a specific turn. The daemon never queues input, even on abort. If a Pi extension command or input hook handles the input (`handled`), the operation immediately becomes `completed` without a history entry. Cross-instance continuation uses explicit [`session.handoff`](#handoff-disclosure) instead of rewriting receipts.

**Send and restore input**

Clear the composer on `Enter` or Send. If a step fails before attempting `session.submit` (e.g. `session.new` fails), restore locally. Restoration replaces any new draft in the same tab with the original text and images without prompting.

For a local submission with unknown delivery, Web and TUI warn once and restore the original text, images and any handoff draft. A missing lookup result alone triggers neither a notice nor restoration. Only a `session.submit` rejection (`Error`) or terminal `failed` or `interrupted_unsent` receipt (`OperationStatus`) with `notDelivered:true` establishes non-delivery. This optional `boolean` cannot be inferred from reason names, transport error text or state alone. On confirmed non-delivery, restore and show the reason once, even after an uncertainty warning. Duplicate receipts must not overwrite later edits. After acceptance, an unknown outcome warrants one warning; neither it nor a turn failure restores input. Neither client acknowledges or retries automatically.

Codex uses `turn/steer` with `expectedTurnId`. Pi uses `streamingBehavior: 'steer'`; its native `queued` acknowledgement means backend acceptance, not a Mogu queue. A mid-run `started` acknowledgement without a turn ID does not inherit the preceding run’s outcome; it can remain `accepted/terminal_unknown`. agy sends a second `session/prompt` in the same session, with an independent result for each RPC. There is no general guarantee of targeting a particular turn.

**Recover a receipt after a disconnect**

`operations.get` and `operations.acknowledge` handle only `session.submit` receipts. Internal creation IDs return `not_found`. After reconnecting, query each outstanding receipt with `operations.get {operationId}` using the **original operation ID**. Reopen sessions by `logicalId`; subscribers may also receive `session.operationChanged`. Identical replays of a submit ID return the existing state; different payloads conflict. Recovery never resends input.

- Distinguish `accepted`, `completed`, `failed`, `interrupted_unsent` and `unknown`. An `accepted` send with reason `terminal_unknown` is not confirmed complete.
- Operation responses, `session.operationChanged` and `meta.pendingOperations` include an optional `seq` (nondecreasing for one operation ID). Ignore a lower sequence; if either value is absent or zero, use the previous status handling.
- `operations.acknowledge {operationId}` records that a person has seen the uncertain outcome. It does not resend input, lift the independent tail fence or authorize another write.

For a read-only recovery example, run [minimal-client](../examples/minimal-client/main.go) with the paired connection settings and `MOGU_OPERATION_ID` set to the **original** ID. It verifies that the reply contains the requested `operationId` and a nonempty `state`. It never submits input. An old server, a lookup error or `not_found` does not grant a retry. See [backup and restore](configuration.md#backup-and-restore) before changing server versions.

**Identify a write barrier**

- For `session.submit`, `unavailable/reconciliation_required` blocks the input before dispatch. With `unknown/reconciliation_required`, the receipt could not be confirmed after registration and the backend may have already accepted the input. Check the original operation; never resend it automatically.
- `pendingOperations` and `switchState` may still reflect uncertainty. Neither an earlier uncertain submit nor its acknowledged tail fence alone blocks a fresh `session.submit` with a distinct `operationId`. Writer safety and creation checks still apply. This exception does not change guards for other operations.

Recovery checks receipts against the actual native destination and holds idle proof through commit.

- For Pi, the stable branch must match the member and file identity. For `accepted/terminal_unknown`, distinct consumed user records must line up with the dispatch order in a single run of the active branch. A later independent dispatch, a skipped branch or an ambiguous assignment cannot supply another submission’s result. User times must be ordered and no earlier than the respective dispatch (registration if missing); the assistant tail must follow or equal them and not be in the future. `stop` or `length` gives `completed`, `error` gives `failed/turn_failed`, and `aborted` gives `failed/interrupted`. A verified idle branch with insufficient evidence also gives `failed/interrupted`, not proof that the input never completed or was not delivered. Native history is authoritative. Unreadable history, including a branch file over 512 MiB or a single JSONL record over 256 MiB, leaves the fence in place.
- For Codex, reconciliation uses the persisted turn ID, not the thread tail. After writer exit and verified cold readback, `completed` gives `completed`, `failed` gives `failed/turn_failed`, and `interrupted` or a still nonterminal turn gives `failed/interrupted`. A missing turn or a success contradicted by the turn’s own error cannot settle an accepted send. A thread-level `systemError` is not proof of either a turn outcome or idle.

Readable idle history can release an acknowledged submit fence; acknowledgement alone cannot. Idle reconciliation does not rewrite an unacknowledged `unknown`. Terminal sends leave `meta.pendingOperations`. An acknowledged receipt stays `acknowledged` and may leave `meta.pendingOperations` before its fence is released. Once verification succeeds and no other barrier remains, new input can proceed; old input is not resent.

##### Handoff disclosure

A logical session permanently belongs to one backend instance. For a writable session, `session.submit` rejects routes from other instances with `unavailable/handoff_required`. Changing the instance ID does not transfer write access; see [read-only sessions](#2-get-a-session-handle).

When `meta.actions.handoff` is `true`, a client may prepare an explicit cross-backend draft by calling `session.handoff {"session","targetBackend","target"?}`. The daemon reads a verified, consistent snapshot of the source history and returns `{"targetBackend","cwd","projectCwd"?,"text"}` containing a bounded Markdown excerpt ending with `## Current Request`:

1. `session.handoff` is strictly read-only: it never starts a destination writer, creates a session, submits a prompt or modifies the source session. At most one `session.handoff` request runs per session at a time (concurrent requests return `unavailable/handoff_busy`), bounded server-wide and cancelled on requester disconnect or session exit.
2. Verify that the returned `targetBackend` matches the request, then populate the editable New session draft with `text` (prompting before overwriting existing unsent input) while pinning `targetBackend` (and `cwd` / `projectCwd`) without falling back to a model on any other backend. Only after explicit user submission does the client call `session.new` and `session.submit` (with `handoff:true`) on the destination backend; render the resulting first message as an ordinary user message.
3. Copied history silently masks common credential values and preserves ordinary terminology. If line continuations or escapes make a credential boundary ambiguous, that historical message is replaced with `[redacted]`. Refusals return `unavailable` with reasons such as `handoff_unsupported`, `handoff_target_unavailable`, `handoff_busy`, `handoff_empty`, `handoff_budget`, `handoff_credential_material`, `handoff_unextractable_text`, `handoff_unverified` or `cwd_changed`.

#### 5. Answer dialogs

Extensions running in the agent can ask the user something. Pending questions appear in `meta.dialogs` (`Dialog`: `id`, `method` = `select` | `confirm` | `input` | `editor`, `title`, `message`, `options`, `timeoutMs`, …). Answer with `session.dialog` using the current subscription’s one-time dialog ID and binding epoch, never the agent’s request ID:

```json
{"id":9,"method":"session.dialog","params":{"session":"X5ND…","dialog":"<dialog id>","bindingEpoch":1,"value":"Option A"}}
```

Use `value` for `select`, `input` and `editor`, `confirmed` (`true`/`false`) for `confirm`, or `"cancelled":true` for any dialog. Any subscribed client may answer; the first answer wins and the dialog disappears from everyone's `meta.dialogs`. `session.notify` and `session.editor` events carry extension notifications and "set the input text" requests. A `session.notify` (`session`, `level` = `info` | `warning` | `error`, `message`) may also carry an optional `code` and `params` holding only the values that code needs, so a client can word it in its own language. `message` is always present and is the fallback for a missing or unknown `code`; values inside `params` (paths, reasons, messages) are shown as they are. The codes are listed in `internal/view/notice.go`; new ones may be added without a protocol version change.

A `select` or `input` form may include a `questionnaire` snapshot. An optional top-level `message` provides shared form context shown across every page; use `questions` for the tabs, prompts, optional option descriptions (`optionDescriptions`), and saved answers. `active` is zero-based; when there are multiple questions, `active` equal to `questions.length` means review, while a single-question form has no review page (`active` stays `0`). Send exactly one action per `session.dialog`: `"page":0` to visit a page without saving, or `"answer":{"choices":["Option A"],"custom":["My answer"]}` to save the active question. Use the exact displayed options for `choices` and literal text for `custom` (omitting `custom` when `noCustom: true`). A single answer requires one entry; `multiSelect` accepts up to 64 distinct entries; an `optional: true` question accepts an empty `"answer":{}` to skip or clear, while required questions reject empty answers. A page change or saved answer is shared and produces a fresh dialog ID. Only the first response to each occurrence wins.

A single-question form submits directly when the question is answered, without a review step; if validation fails, the same question is re-issued with a fresh dialog ID and an inline `problem`. On multi-question review, show every answer and allow edits; an incomplete or invalid batch has no `submit` and shows `problem` when present; only after explicit confirmation send the current review’s `submit` string as `value`, never preselected. Cancelling discards the entire batch. Ordinary dialog methods and `value` remain available for one question at a time.

For native backend requests, subscribe. Send the displayed `bindingEpoch` and opaque dialog ID with your explicit choice; neither is a native RPC ID. After reconnect, use the new subscription snapshot, never replay an answer. A withdrawn, expired or replaced request cannot be approved. For Pi this includes a request whose run already settled while the writer was starting, even if its native ID is later reused. Only a proven unwritten answer to a still-pending request can be offered again, with a fresh ID. An `unknown` answer outcome is not permission to retry. Routed Pi errors expose only a fixed classification, not raw native error text in replies or `session.notify`.

The Codex response deadline also covers waiting for the transport and writing the response. Expiry can send a denial. Never repeat a grant when delivery is uncertain.

Supported native Codex and Antigravity CLI approvals (`confirm` or `select`) may include `"trustSession":true`. Display a non-default **Trust this session** action. Send `"trustSession":true` with the session, dialog and `bindingEpoch`, without `value`, `confirmed` or `cancelled`. The daemon rejects unadvertised or malformed grants. Native choices such as allowing a specific command or host for a session are separate (and Antigravity CLI persistent options such as `allow_always` are never exposed or sent).

Only a successful one-time answer grants in-memory trust for that logical session in the running daemon (never persisted to disk and never shared with other sessions). The daemon automatically submits one-time answers for eligible pending and future approvals on that logical session across clients and idle writer reopens until the daemon restarts (or the session is deleted). Claimed, withdrawn and expired requests, ambiguous multi-`allow_once` or malformed prompts, out-of-turn requests, Codex MCP tool approvals, and ordinary questions are excluded. Commands, network access, file changes and permissions can affect resources outside the working directory. Persistent auto-approval rules are configured only on the daemon host in [mogud.json](configuration.md#mogudjson) with precedence: global top-level `trustAll` / `trustedDirectories` (highest, covering every opted-in backend type), then per-backend `backendTrust.<kind>` (`trustAll` / `trustedDirectories`).

Use `method` to choose the dialog UI. Treat `title` and `placeholder` as display text, not as a protocol. Native Codex `item/tool/requestUserInput` and native Antigravity CLI ACP `elicitation/create` (`mode: "form"`) both emit standard `select` or `input` dialogs carrying a `questionnaire` snapshot (single or multi-question). For `input`, `options` are suggestions: accept a label or free text. For `select`, the answer must match an offered label. Unsupported requests (such as secret/password fields, URL elicitations, or complex nested schemas) are rejected; asynchronous assistant messages do not open dialogs or send user input.

#### 6. Leave

- `session.unsubscribe` `{"session"}`: stop this client's subscription. Unsubscribing or disconnecting neither stops a running task nor resets the writer's idle timer.
- `session.close` `{"session","force"?}`: stop the agent for **every** client. A busy session needs `"force":true`. Even on a pure Pi handle, a forced close may include the displayed `bindingEpoch`. If the writer generation changed, nothing is stopped and the reply is `unavailable/stale_binding`; omitting the epoch preserves the unguarded behavior. If a forced close overtakes an ordinary Pi close during its idle check, the ordinary close returns `unavailable/stale_binding` without stopping anything. A concurrent close returns `unavailable/binding_closing` while the controller releases its writer or a native deletion by `logicalId` is still in progress. While the native process exits after a forced close, other subscribers can still read history but new writes are refused. During an orderly shutdown (including automatic idle release), requests for that session are answered in order once it has exited; up to 32 requests (16 MiB of parameters) wait and further ones get `unavailable/binding_closing`. Requests for other sessions are not delayed. The same bound applies while a request waits for the daemon to read its session index, and to requests that a busy session has not handled yet; requests for that session beyond it get `busy`. Failed writer cleanup returns `unavailable/cleanup_pending` and keeps the write barrier. An in-flight send with no confirmed outcome stays uncertain and is never automatically resent.
- The daemon may release a foreground-idle writer even with subscribers. By default it does so after `2h` of continuous inactivity. When more than `20` writers are idle across the daemon, it first considers those idle the longest, with a minimum of `1h` for early release. `--idle-timeout=0` disables both forms of automatic release. Subscribing or reading history does not extend the interval. The daemon rechecks foreground runs, pending dialogs and unsettled operations and retains the writer if foreground activity is unknown. Ordinary close and automatic release additionally check Codex command lifetimes and loaded threads. A command without a matching completion, a busy child or an inconclusive probe prevents release, not foreground settlement. Pi RPC lacks a general background task list. Checks do not inspect tool output; jobs invisible to the native protocol may be interrupted. The session leaves `sessions.live`; subscribers to a saved session keep the same handle in `cold` phase. The next write starts a new writer.
- `session.closed` invalidates the handle (for example, after deletion or when a session without a conversation stops). Discard a stale handle if a later request returns `not_found`.
- `daemon.shutdown` requests shutdown of the whole daemon and affects every client. Reserve it for an explicit administrative action.

**Restoring the view:** If the session still exists, [reopen it](#listing-and-reopening-sessions) by `logicalId`. Subscribe again and replace the local snapshot. Check outstanding receipts by their original IDs, not by replaying inputs.

#### 7. Fork from a turn

**Codex.** Pass the full user item ID from the transcript, not a turn ID:

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"<user-item-id>"}}
```

The daemon uses `thread/fork` with `lastTurnId` to retain history through the entire completed native turn. This requires backend support for that boundary and verified ownership of a single Codex history. The cold result includes `nativeId`, `name`, `cwd`, `turn`, empty `file` and `parentFile`, and the new `logicalId` and source `parentLogicalId`. Check the parent against the source before calling `session.open` with only the new `logicalId`. History lists group the fork under its parent.

**Pi.** Forking requires a visible, compatible session, the owner's fork grant and verifiable history on the current branch. Name the turn by its user message: `entry` is that message's item `id` from the transcript (the part before `/` is enough).

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

- **Latest user message:** The session must be idle. The daemon copies the entire saved branch, even if the assistant never replied, the reply was aborted or failed, or a tool call has no result.
- **Earlier user message:** The copy stops just before the next user message. The selected turn must have a completed assistant reply and no unresolved tool calls.

The new file is written next to the source file (mode `0600`, never overwriting a file), its header has `parentSession` (the source path) and Mogu’s `moguFork` field, and the session is named `[n]<source name>` with `n` counting up within the project. The source session is not changed: its file is only read, nothing is sent to its agent besides `get_entries`, and a running turn keeps running. No agent is started and no handle is returned. Open the result by `logicalId` when present, otherwise by its returned `file`. Every connection also gets `sessions.changed`.

Pi and Codex can both fork a cold session without a running source writer. Pi reads through the resident writer when present, so earlier completed turns can be forked while a later one streams. Otherwise it reads the file directly. A busy native writer reported by the backend yields `read_only`; writes by other processes are not detected. Common `unavailable` reasons include:

| `reason` | Meaning |
| --- | --- |
| `unsupported_fork` | The session or backend does not support this fork |
| `delivery_unknown` | A fork may have been created. Check history; never retry automatically. |
| `fork_busy_turn` | That turn is still running (the last turn can be forked once the session is idle) |
| `fork_incomplete_reply` | An earlier Pi turn lacks a completed reply or has an unresolved tool call, or the selected Codex turn did not complete successfully |
| `fork_changed` | The conversation changed while reading, or a compaction/writer open is in progress (concurrent `session.fork` is rejected immediately with `unavailable` / `fork_changed` rather than `busy` and never queues); choose the turn again |
| `fork_no_turn` | `entry` is not a user message of this session |
| `fork_failed` | Reading the source or creating the fork failed; `message` has the detail |

### Other subscriptions and data

These capabilities do not require an open session and can be skipped if unused (a script that only sends prompts can omit all of them); look up individual methods in the [protocol index](#protocol-index).

#### Plugin commands and shared blocks

**Read commands.** `daemon.info.pluginCommands` lists qualified names (`pluginId.command`). An omitted field means an empty list. Whenever the list changes, `plugins.commandsChanged` sends the full replacement to every connection. Apply events received after the `daemon.info` reply in order. `{"commands":[]}` clears the list.

```json
{"event":"plugins.commandsChanged","data":{"commands":["demo.inspect"]}}
```

**Run a command.** Call `plugins.run` with the qualified `name` and optional plain-text `args`. Only the requester gets the result. Show `notify` as a notice and offer `editor` as an unsent draft; never submit it or run it as a command. A timeout, error or disconnect can leave the outcome unknown. Do not resend automatically.

**Resolve slash commands in the client.** Plugin IDs match `[a-z][a-zA-Z0-9_-]{0,31}` and local command names match `[\p{L}\p{N}_-]{1,32}`; both are case-sensitive (`notes.记录` is valid). The wire always uses the qualified `id.name`. Official clients accept `/name [args]` for a short name or `/id.name [args]` to select a plugin explicitly.

- Precedence: client built-ins, plugin commands, then Pi commands.
- If several plugins register the same short name, keep the draft, send nothing and ask for `/id.name`.
- Names removed by a reload stay reserved for the current connection only. After reconnecting, an unknown slash command may go to Pi as before. Always intercept the legacy `/plugin:id.name` form, even for unknown commands, so its arguments never become a prompt.

**Shared blocks.** [Command views](#plugin-command-panels), [session summaries](#session-summaries) and tool cards use the same [`DisplayBlock` and `DisplayRow`](../internal/view/tool_display.go) data, not templates. Use `spans` or plain `text` for text blocks. A `section` or `list` can nest blocks. For a `meter`, `percent` runs from 0 to 100 (keep zero); `resetAt` uses Unix milliseconds. A `table` carries a rectangular string matrix in `table`. Only containers can use `tabs`. Keep tab selection and folds local; use stable `key` values, not positions, across replacements.

- On a list row, `checked` is a read-only boolean: a missing field means this is not a checklist row and `false` means unchecked; neither `checked` nor styling grants an action.
- `action` (`DisplayAction`: `id`, `label`) is used only by declarative tool views to open named views (`session.toolView`); there are no plugin sidebar card actions or secondary row action arrays.

**Optional inline styles.** On panel and summary card `heading`, `text` and `meter` blocks, `spans` decorate `text` only. On quota footer detail rows they decorate `value` only. Titles, button labels, table cells and numbers are unchanged; styling never creates an action or changes the meaning of `checked`.

Example: `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`. Accept 1–64 nonempty text fragments only if they concatenate in order to the exact sanitized fallback; otherwise show the fallback alone. Boolean styles are limited to `bold`, `italic`, `strike`, `underline`, `code`; optional `tone` to `default`, `muted`, `accent`, `success`, `warning`, `danger`. Only the daemon parses explicit Lua inline `markdown`; clients treat all text as untrusted literals, never interpreting Markdown, HTML, CSS or ANSI controls. Styles add no feature flag or RPC.

#### Plugin command panels

For `plugins.run` from an existing subscription, you can include `session` and the displayed `bindingEpoch` together (even zero). Omit both on drafts.

```json
{"id":23,"method":"plugins.run","params":{"name":"demo.inspect","session":"s1","bindingEpoch":0}}
```

**One-shot results.** `plugins.run` returns `proto.PluginRunResult` to the caller alone. The optional `open` is a [`view.PluginView`](../internal/view/tool_display.go): `container` (`modal` or `inspector`), `title` and `blocks`. The command view is read-only, up to 256 KiB of encoded JSON. No container registers actions or becomes session or subscription state.

Present the result only in the still-current originating view. Browse, select and scroll locally. Ignore unsupported views without losing `notify` or `editor`. Use native controls, not plugin renderer code. Discard late replies after navigation, a binding change or disconnect; do not rerun a command to reopen its view.

The [optional snapshot](plugins.md#command-panels-and-snapshots) is input to the Lua command, not a client field. Clients cannot select a provider or supply its arguments. The daemon checks the subscription, epoch and history access before sharing data. The command may still return a fallback if the snapshot is unavailable.

#### Session summaries

`daemon.info.pluginSummaries` lists session summaries registered by running plugins (`proto.PluginSummary`), even without visible data. Each entry has a qualified `id` (`pluginId.name`), a single-line plain-text `title` (sanitized as plain text), and optional `emptyText` and `countRows`; it carries no bodies or actions. Offer the panel whenever the list is non-empty, including on drafts. Apply full registry replacements from `plugins.changed.summaries`. Only request data for a subscribed session with a registration.

Merge cards by ID in registry order. On drafts and for cards absent from a successful read, use the optional registration `emptyText` as plain text with the registered title; otherwise omit that section. Do not substitute placeholders for request errors. Optional `countRows:true` shows a single list's row count (including omitted rows) instead of progress, or zero for its placeholder.

`session.summary` is a read, not a new subscription. Send the displayed `{session, bindingEpoch}`, including epoch zero. Missing fields give `bad_request`; no current subscription on this connection, no history access or a stale binding gives `not_found`. The result `{revision, cards}` identifies the snapshot actually read and replaces all read-only `view.PluginCard` entries (`id`, `title`, `blocks`; `text` may be empty). The result is capped at 256 KiB. With no data or no remaining registrations, `cards:[]` clears prior cards.

`plugins.summaryChanged` sends `{}` to all authenticated connections. It only signals possibly stale plugin state and carries no session data. Read on open, then coalesce this event and session updates into on-demand refreshes while open. Discard replies for a previous session, binding or registry.

#### Sidebar quota footer

**Read and render the footer.** The optional `daemon.info.quotaFooter` ([`view.QuotaFooter`](../internal/view/plugin_cards.go)) is fixed below the sidebar body and built by the daemon's quota tracker, completely independent of plugins. `title` is fixed to `"QUOTA"`; clients always use the compact readout with hover preview and click/tap to pin the popover (opening, pinning, scrolling and dismissing are local and never request data).

- Each meter is a `view.QuotaMeter` (`{"label","short"?,"logo"?,"percent","tone"?,"resetAt"?}`). There are at most 8 meters in the footer. `percent` is 0–100 and `tone` is empty, `"warning"` or `"danger"`. Optional `logo` is a trusted symbolic presentation asset reference (`[a-z0-9][a-z0-9-]{0,31}`, never raw SVG or a URL); Web clients resolve only locally bundled artwork on compact footer readouts (neutral logo above percentage) and detail popovers (omitting unknown or absent logos and falling back to a neutral gauge icon), while TUI renders `short` before the percentage in compact mode when present (omitting `short` in ultra-narrow widths).
- The footer carries up to 64 snapshot `details` rows (`view.QuotaFooterDetail`). Show them after the meters in that popover only, never inline or borrowed from another view. Each has a single-line `label` (≤128 bytes) and `value` (≤64 bytes), optional `spans` decorating `value` only, and optional row `tone` and `resetAt` following the meter rules. For a details-only footer, show a neutral trigger without a percentage.
- Color meters only by `tone`. `resetAt` is in Unix milliseconds; calculate reset time using the daemon's clock.
- If the footer is absent, show nothing there. Render each snapshot as supplied; do not fall back to `usage.plans`.

**Replace the footer.** `usage.footerChanged` sends `proto.UsageFooter` (`{"footer":...}`) to every authenticated connection. An omitted `footer` (`{}`) clears the footer. The daemon can coalesce rapid updates but always sends the final state. An event received after the `daemon.info` reply supersedes it.

The footer belongs to the daemon host shown in the sidebar workspace, not to the active conversation's host.

#### Plugin settings

**List plugins.** `plugins.list` (no params) returns a `proto.PluginList` sorted by `id`. It includes plugins with safe sources in the daemon's `plugins/` directory (at most 256 directory entries read per listing), plus all configured or running plugins, even if their source is missing or beyond that limit. Listing can evaluate a restricted Lua declaration in an isolated VM without host APIs. It does not run `onLoad` or `onUnload`, subscribe to usage or trigger a fetch.

Each `proto.PluginInfo` has `id` and the following settings and status:

- Read `name`, `description`, `descriptionZh` and `version` from the response. Display the ID if the name is missing and allow an empty description. Prefer a nonempty `descriptionZh` for Simplified Chinese. Treat display text as untrusted and use the exact `id` for requests.
- `enabled` means listed in `mogud.json`; `active` means running. `available` means the source is safe and readable, not that it will load successfully.
- Optional `PluginInfo.toolViews` lists the running plugin's declared `driver:tool` keys, not templates or a guarantee of selection. The lexically first plugin ID wins each key independently for cards and usage. Overriding a card does not replace its usage declaration.

**Version and reload capability.** The optional fields on `proto.PluginInfo` distinguish the source version (`version`) from the loaded one (`activeVersion`). Missing versions are unknown. Use `sourceChanged` and `configChanged` for drift, even if the version strings match. The latter also covers an unreadable configuration. The last failed load can set `loadError` to `source`, `config`, `compile`, `setup` or `load`. The wire code `setup` still denotes initialization failure (`onLoad`). A running plugin keeps its loaded display metadata until replacement. The daemon never returns fingerprints, private settings or raw Lua diagnostics.

**Reload one plugin.** Send `plugins.reload` with `{"id":"worker"}` (`proto.PluginReloadParams`). The ID must already be enabled in the daemon configuration. This replaces one VM for all clients without editing the enable list or restarting its peers. Success returns `proto.PluginList`. A failed replacement retains the previous VM if present. Re-read `plugins.list` after a failure or `plugins.changed`. Never retry a write of unknown outcome automatically.

**Enable or disable a plugin.** `plugins.setEnabled` (for example `{"id":"worker","enabled":true}`) sets a target state; it is not a toggle and `enabled` is required. It affects every client, never installs missing sources and accepts no paths, sources or other settings. The daemon updates `plugins` in its own `mogud.json`, then starts or stops only that plugin, leaving other VMs running. The reply is the updated `PluginList`.

**Refresh and recover.** Plugin changes and reloads can send `plugins.changed` to every authenticated connection. Quota settings use `usage.settingsChanged`. Refetch `plugins.list` if displaying it. When the event contains a `summaries` array, replace `daemon.info.pluginSummaries` in full. An empty array clears registrations. An omitted field leaves them unchanged. If the outcome of a change is unknown, refetch the list and avoid automatic retries.

#### Backend tool settings

`backend.tools` (no parameters) lists instances of registered backends and their saved exclusions. An instance without `pending` and with `customNames: false` and `tools: []` is read-only: no tools can be disabled through Mogu, and `disabledTools` is `[]` without erasing saved preferences. `backend.setToolDisabled` takes exactly `{"instanceId":"work","tool":"bash","disabled":true}`; use `false` to remove that exclusion. Each write sets one target state idempotently. Both methods return the same snapshot, for example:

```json
{"instances":[{"instanceId":"work","label":"Work","tools":["read","bash"],"customNames":true,"disabledTools":["bash"]}]}
```

All lists are arrays, even when empty. Only `instanceId` identifies a row; `label` is for display. Names are exact, case-sensitive and match `^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`. If `customNames` is false, only names in `tools` are accepted; otherwise these are suggestions. Invalid parameters, unknown instances, unsupported tools or exceeding 128 exclusions per instance give `bad_request`. A full request queue gives `busy`; unreadable or unwritable settings give `unavailable`.

When a required native hook is not ready, the optional `pending` object holds the editable `tools`, `customNames` and `disabledTools` instead. Display these exclusions as pending. The top-level fields stay `[]`, `false` and `[]` respectively so older clients see a read-only instance rather than reporting inactive exclusions as enabled. Ordinary tool switches never change native files.

Only instances supporting management include `hook`: `path` is the full path on the daemon host; `installed` indicates a matching entry, not guaranteed interception. An absent `problem` allows installation or removal. With `conflict` (different entry with the same name), `unavailable` (unsafe to modify), or an unknown problem, disable both actions. With `runtime_missing`, allow only removal of an installed entry.

`backend.setToolHook` takes exactly `{"instanceId":"work","action":"install","confirmPath":"/home/work/.gemini/config/hooks.json"}` or the same fields with `"action":"uninstall"`. Before sending, show the host, full path, backup and shared-file impact; require explicit confirmation (default Cancel). Echo the displayed `hook.path`; the daemon chooses the destination and template. Unsupported instances, invalid fields and path mismatches give `bad_request`; unsafe changes give `unavailable`. A successful request returns the full `BackendTools` snapshot. The operation is idempotent, backs up existing files before replacement, and changes only the matching built-in entry. Instances sharing the file share hook status, not exclusions.

Changes affect future session process starts and resumes, not running processes. The list is not a live inventory or a permission boundary. An actual change sends `{"event":"backend.toolsChanged","data":{}}` to all authenticated clients including the caller. Refresh with `backend.tools` on invalidation or if a write is unconfirmed.

#### Subagent settings

`delegates.list` (no parameters) returns the current daemon's profiles for new writers, not a list of sessions. Both methods return `{"profiles":[]}` when empty, otherwise the complete snapshot sorted by name. Each [profile](configuration.md#subagent-profiles) has string fields `name`, `backend` (enabled instance ID), `model`, `description` and optional `thinking`.

`delegates.update` changes one profile in `mogud.json`. Supply only `after` to create, both `before` and `after` to edit or rename atomically, or only `before` to delete. Omit unused fields; do not send `null`. Example creation:

```json
{"after":{"name":"review","backend":"work","model":"provider/model","description":"Review code changes"},"cwd":"/work/project"}
```

Use available `models.preview` routes. Optional `cwd` scopes validation of `after` and is not saved. Deletion needs no model lookup. Send the complete original `before`, not a newer copy. A stale value, name collision or manual change to `delegates` on disk returns `conflict`. A running writer keeps its original profiles for both discovery and use.

An actual change sends `{"event":"delegates.changed","data":{}}` to all authenticated clients including the caller. After invalidation or an unconfirmed write, refresh with `delegates.list`; never replay the write automatically.

#### Plan usage settings

These are daemon-wide RPCs for plan quotas across backend instances, not session or plugin commands. They use the daemon host's logins. Preferences apply to all clients. None of these calls changes the connection's `usage.changed` subscription.

- `usage.settings` (no parameters) reads the current settings without requesting fresh quotas.
- `usage.setEnabled` takes `{"enabled":true}` to turn on built-in quota tracking and display, or `{"enabled":false}` to turn it off. This preserves individual source preferences.
- `usage.setSource` takes e.g. `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`. It changes just this source, even with the master switch off. Both writes persist a target state, not a toggle.

All three return the full `proto.UsageSettings`: `available` indicates whether settings can be changed, `enabled` is the saved master switch, and `sources` is an array (possibly empty). When `available:false`, show saved preferences read-only. In particular, `--no-plan-usage` stops quota reads even for direct subscribers: `sources` and the `plans` array from `usage.plans` are empty, but preferences are preserved. Unsafe or inconsistent state can also prevent writes.

##### Configure usage sources

Each `proto.UsageSource` has `instanceId`, `provider`, `item`, a display-only `label` and its own `enabled` (on by default). Copy the exact triple from the current list; never match labels or invent items. The directory contains reported items, not provider defaults. It can include previously discovered items while polling is stopped. A failed read clears live values but retains the directory; a successful report replaces that group's items, even with an empty list.

The daemon polls by `(instanceId, provider)`. For example, Pi and native Codex logins for `openai-codex` are separate groups, while Claude and Fable on one Pi instance share an `anthropic` group. When enabled and available, built-in tracking requests a group for discovery when it has no known items, or while any known item is enabled. Disabling one item filters it out of the built-in footer, not the upstream response. Disabling every known item stops demand for that group from tracking. A direct `usage.plans` subscription independently requests **all** groups, without these filters. Sidebar rendering does not require a direct subscription.

**Validation and recovery.** Send exactly the fields shown, with a boolean `enabled`. Missing, duplicate, extra, mis-cased or mistyped fields and unknown source triples give `bad_request`. `instanceId` and `provider` match `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`; `item` matches `[A-Za-z0-9._-]{1,96}`. Writes can return `unavailable` when tracking is disabled by the daemon, or `backend` on a save failure. Source validation comes first: an unlisted triple still gives `bad_request`. At most eight usage settings calls may be pending per connection; excess calls return `busy`. If the outcome is unclear, reread instead of replaying a write.

**Refresh.** On a preference or source directory change, the daemon sends `{"event":"usage.settingsChanged","data":{}}` to every authenticated connection, including the caller. No subscription is required. A no-op write does not invalidate settings. Refetch `usage.settings` if showing it; the event carries neither settings nor readings. Do not rely on `plugins.changed` for source changes.

#### Assistant file previews

Call `fs.preview` only on an explicit click. Send the session subscribed on this connection, its displayed `bindingEpoch` **even when zero**, and the path. The daemon rechecks access, subscription, cwd and binding before replying. It accepts no draft cwd and starts no writer.

- Send an absolute path or one relative to the session cwd (≤ 4096 bytes). `..` and hidden components are allowed. The reply’s `path` is normalized relative to the cwd and may start with `../`.
- The cwd is a base, not an access boundary. Any authenticated client with the required subscription can request supported files the daemon user can read, including those in other projects, the state directory and backend stores. Only regular files with a single hard link qualify. No path component may be a symlink.
- Extension and content must match. PNG, JPEG, GIF and WebP: ≤ 8 MiB, ≤ 16,384 pixels per side and ≤ 16,777,216 pixels total. UTF-8 HTML and SVG: ≤ 1 MiB. Treat the returned base64 bytes as untrusted, not a URL. Never access the daemon host filesystem directly. Web renders SVG only as an image and isolates sanitized HTML without scripts, network access or related local files.
- Malformed or incomplete parameters give `bad_request`; missing files, denied paths or access, and stale subscriptions or bindings all give `not_found`. Capacity limits give `busy`. For `unavailable`, check `reason`: `too_large` (byte limit) or `unsupported` (including invalid content or dimensions).

#### Other features and compatibility

- **Reload.** `daemon.reload` takes no parameters: the daemon rereads its own `mogud.json` and enabled plugin sources, then applies only the `plugins` list (including private configuration of enabled plugins, the shared `plugins/config.json`), `planUsage` and `handoff.maxBytes`. Callers cannot supply paths, sources or settings. The result (`proto.ReloadResult`) lists the active plugin IDs, including ones kept at their previous version, and one safe diagnostic per failed plugin. An invalid `mogud.json` returns `backend` and changes nothing; a reload already in progress returns `busy`. It affects every client (plugin state resets, and the usual `plugins.*` events follow) and is not retried automatically. Local `SIGHUP` does the same.
- **Plan usage.** `usage.plans` returns the cached plan quotas of every backend instance (possibly empty at first) and idempotently subscribes the connection; later changes arrive as full `usage.changed` replacements, only to subscribers, until `usage.unsubscribe` (no params) or disconnect. This direct feed is independent of [plan usage settings](#plan-usage-settings) and unfiltered by the saved switches. Without direct subscribers, only built-in tracking can keep a group polling. The official clients do not subscribe. Each quota (`view.PlanQuota`) names its `instanceId` and `provider` plus an optional `item`, a stable key for that quota within its provider, and carries no credentials, usernames or account identifiers. Optional `short` and `logo` carry independent presentation metadata for compact terminal and Web displays. Every reported window and every credit balance is a separate quota with its own `item`; nothing is merged. The optional `windowMinutes` is the window length the backend reported (10080 for a week), absent when unknown; `credits` / `unlimitedCredits` describe a credit balance.
- **Accounts.** `accounts.list` and `accounts.unsubscribe` follow the same pattern with `accounts.changed`. Items are public login metadata per instance and provider: `driver`, `type` (`oauth` or `api_key`) and an optional `username`. Usernames or emails are visible to every subscribed client; keys, tokens, account IDs and file paths are never sent.
- **Daemon host helpers** also include `models.preview` and `fs.dirs` (directory completion).
- **Git worktree** queries use `fs.git` for a directory without requiring a session. The default returns lightweight status. Request `withLines:true` for changed-file and line counts. Queries for the same directory can share a two-second cache. Each changed file counts once even if it has both staged and unstaged edits. A truncated status listing (`truncated:true`) gives a lower bound on changed files. Treat omitted added or deleted line counts as zero only when `linesKnown:true`. Line totals sum staged and unstaged text diffs, excluding untracked files and submodules.
- **File completion** uses `fs.files`. Specify `session` for its working directory or leave it empty and pass `cwd` for a draft. The query never starts Pi. Paths are relative to the search root and directories end in `/`. Matching defaults to case-insensitive path substrings. When the daemon echoes a request for `fuzzy:true`, it matches case-insensitive subsequences in order, ranking file names ahead of paths. Without that echo, treat the results as substring matches.
  The current daemon checks up to 20,000 entries. It ranks nonempty fuzzy queries before limiting results and preserves traversal order for empty queries. An omitted or nonpositive `limit` defaults to 80 results. Positive limits are capped at 2,000. Query again when extending the input after a full page. The search follows a symlink naming the root but does not descend through links inside it. Concurrent nonempty fuzzy queries on the same connection and root can share a traversal. Overload can return `busy`. Display only the latest result for the requesting tab.

### Errors

| Code | Meaning | What to do |
| --- | --- | --- |
| `bad_request` | Invalid parameters | Fix the request |
| `conflict` | Stale history revision or conflicting reuse of an operation ID | Discard stale pages and resync. For an operation, query the original ID before taking further action |
| `unknown_method` | The daemon does not know the method | Treat the feature as unavailable |
| `not_found` | Unknown handle, dialog or file | For a session handle: reopen by `logicalId` |
| `busy` | Session or operation is busy | Wait for idle. Only use `force` on methods that support it and with explicit confirmation. It cannot bypass safety checks when deleting by `logicalId` |
| `read_only` | No usable writer right now (native writer unavailable or busy). Writes by other processes are not detected | Show the session read-only |
| `backend` | The agent rejected the command or failed | Show the message |
| `unknown` | **The outcome is unknown** (timeout, agent exited) | **Never retry automatically**: the action may already have happened. Let the user decide |
| `internal` | Daemon bug | Report it |
| `unavailable` | The requested data cannot be provided; the error's optional `reason` says why (see [Fork from a turn](#7-fork-from-a-turn)) | Explain `reason`; do not treat it as a failed action |

### Compatibility

The protocol is a public contract for third-party clients:

- **It only grows.** New methods, events and fields are added in backward-compatible ways. Existing names and meanings do not change within a protocol version.
- **Ignore what you do not know.** Clients must ignore unknown fields and unknown events. That is what lets the daemon add features without breaking your client.
- **Optional fields may be missing.** Many fields are omitted when empty; treat a missing field as its zero value.
- **Incompatible changes bump the version.** Only then does `proto.Version` (and `protocol` in `daemon.info`) change.

### What belongs to the client

- **Client state and protocol boundary.** Presentation state (open tabs, unsent drafts, scroll positions, layout, theme, preferences) stays on the client; everything else comes from `mogud` over the public protocol — never read daemon host files or start agents directly (see [Architecture: Transports and state ownership](architecture.md#transports-and-state-ownership)).
- **Device credentials grant execution access.** Anyone holding a credential can run agents and tools as the daemon user. Store it like a password and never log it or place it in logged URLs.
- **Public network protection.** Every TCP WebSocket uses [transport encryption](#transport-encryption), but across untrusted networks always add a trusted TLS reverse proxy (`wss://`) or SSH tunnel and pair the client.

### A complete example

[minimal-client](../examples/minimal-client/main.go) uses only the Go standard library, a WebSocket library, and `github.com/flynn/noise` to check the protocol version, list live sessions (or look up an existing receipt when `MOGU_OPERATION_ID` is set, without submitting prompts), and escape control characters in server titles, paths, and diagnostics. It does not implement `/pair` and accepts only `wss://` or loopback `ws://`: start `bin/mogud` in another terminal, obtain an approved device credential via [pairing](#connecting) (neither the PIN nor the private token in `daemon.json` works), and run in Bash from the repository root:

```bash
(
  read -rs -p 'Device credential: ' MOGU_TOKEN || exit 1
  printf '\n'
  export MOGU_TOKEN MOGU_URL=ws://127.0.0.1:8765/ws
  go run ./examples/minimal-client
)
```

Example output:

```text
mogud 0.2.1 on myhost (protocol 17)
1 running session(s)
  X5NDXAJYEVRMMM4NLDID6D7MYS  idle     Fix the login bug  (/home/me/project)
```

### Protocol index

All methods, events and error codes defined across non-test `internal/proto/*.go` files (currently [proto.go](../internal/proto/proto.go) and [routes.go](../internal/proto/routes.go)) for protocol `17` (validated by `tests/check-docs.py`).

| Section | Methods |
| --- | --- |
| [Daemon](#version-check) | `daemon.info`, `client.enableFeatures`, [`daemon.webBundle`](#android-web-updates), [`daemon.reload`](#other-features-and-compatibility), [`daemon.shutdown`](#6-leave) |
| [Session lists](#listing-and-reopening-sessions) | `sessions.live`, `sessions.list` (`indexName`, `nativeName`, `title`, `projectCwd`, `byLastUser`, `lastUserAt`, `delegatedBy`, `delegatedAt`, `omitArchived`, `lastDispatch`), `sessions.dirs` |
| [Git worktrees](#git-worktrees) | `worktrees.list`, `worktrees.create` (`branchHead`, `overwriteBranchHead`) |
| [History management](#renaming-deleting-and-hiding-sessions) | `sessions.rename`, `sessions.delete` (Pi cold reconciliation, `deleteSubagents`, `subagentCount`, `subagentWorktreeCount`, `removeWorktree`, `worktreeRemoved`, `subagentWorktreesIncomplete`), `sessions.deletePreview`, `sessions.hide`, `sessions.restore` |
| [Projects](#1-discover) | `projects.list`, `projects.add`, `projects.use`, `projects.rename`, `projects.pin`, `projects.delete` |
| [Host queries](#other-features-and-compatibility) | `models.preview`, [`commands.preview`](#4-act), `fs.dirs`, `fs.files`, `fs.git` |
| [File preview](#assistant-file-previews) | `fs.preview` |
| [Session handles](#2-get-a-session-handle) | `session.new` (`projectCwd`), `session.open` |
| [Subscription & history](#3-subscribe-and-follow) | `session.subscribe`, `session.history`, `session.itemChunk` (optional `view.Item.operationId`) |
| [Tool views](#declarative-tool-views) | `session.toolView` |
| [Routing & recovery](#routed-submissions) | `session.submit`, [`session.handoff`](#handoff-disclosure), `operations.get`, `operations.acknowledge` |
| [Session actions](#4-act) | `session.abort`, `session.compact`, `session.models`, `session.commands` |
| [Dialogs & questionnaires](#5-answer-dialogs) | `session.dialog` |
| [Leave](#6-leave) | `session.unsubscribe`, `session.close` |
| [Fork](#7-fork-from-a-turn) | `session.fork` |
| [Plugin commands](#plugin-commands-and-shared-blocks) | `plugins.run` |
| [Summaries](#session-summaries) | `session.summary` |
| [Plugin settings](#plugin-settings) | `plugins.list`, `plugins.reload`, `plugins.setEnabled` |
| [Backend tools](#backend-tool-settings) | `backend.tools`, `backend.setToolDisabled`, `backend.setToolHook` (`pending`, `hook`) |
| [Subagents](#subagent-settings) | `delegates.list`, `delegates.update` |
| [Plan usage settings](#plan-usage-settings) | `usage.settings`, `usage.setEnabled`, `usage.setSource` |
| [Plan usage & accounts](#other-features-and-compatibility) | `usage.plans`, `usage.unsubscribe`, `accounts.list`, `accounts.unsubscribe` |

| Audience | Events |
| --- | --- |
| All connections | [`sessions.live`, `sessions.changed`, `projects.changed`](#1-discover), [`usage.footerChanged`](#sidebar-quota-footer), [`backend.toolsChanged`](#backend-tool-settings), [`delegates.changed`](#subagent-settings), [`usage.settingsChanged`](#plan-usage-settings) |
| All connections (plugins) | [`plugins.commandsChanged`](#plugin-commands-and-shared-blocks), [`plugins.changed`](#plugin-settings), [`plugins.summaryChanged`](#session-summaries) |
| Session subscribers | [`session.patch`](#3-subscribe-and-follow), [`session.operationChanged`](#routed-submissions), [`session.notify`, `session.editor`](#5-answer-dialogs), [`session.closed`](#6-leave) |
| Usage / account subscribers | [`usage.changed`, `accounts.changed`](#other-features-and-compatibility) |

[Error codes](#errors): `bad_request`, `conflict`, `unknown_method`, `not_found`, `busy`, `read_only`, `backend`, `unknown`, `internal`, `unavailable`
