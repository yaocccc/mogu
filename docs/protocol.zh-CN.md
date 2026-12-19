# Mogu 协议：编写你自己的客户端

[English](protocol.md) · [返回 README](../README.zh-CN.md) · [使用手册](guide.zh-CN.md) · [路线图](../README.zh-CN.md#路线图) · [文档导航](../README.zh-CN.md#文档)

终端、网页、手机应用、编辑器插件、脚本和机器人都能用同一套 WebSocket JSON 协议连接 `mogud`。官方终端客户端 `mogu` 使用公开的 [`internal/proto`](../internal/proto/proto.go) 定义，没有私有通道。实现客户端只需要 WebSocket 库和 JSON 解析器，走 TCP 时还要实现[传输加密](#传输加密)。不要求使用 Go 或本仓库的代码，目前也没有 SDK 或其他语言的绑定。

**首次接入（协议 1）：**

1. [连接并认证](#连接)。TCP 的传输认证版本（`auth: 2`）与 JSON 协议版本相互独立。
2. 每次连接都要[检查版本](#版本检查)并[协商能力](#能力协商)。协议 1 内的变更保持向后兼容，详见[兼容性](#兼容性)。
3. [发现、打开并订阅会话](#客户端的典型流程)。实现写操作前，先看[路由提交](#路由提交)和[错误处理](#错误)。**应答丢失时，查询原操作，不要自动重发。**

查方法与事件请用[手册索引](guide.zh-CN.md#协议概览)。线上字段名和类型以 [proto.go](../internal/proto/proto.go)、[routes.go](../internal/proto/routes.go)、[pairing.go](../internal/proto/pairing.go) 及展示模型 [view.go](../internal/view/view.go)、[dashboard.go](../internal/view/dashboard.go) 为准。补丁应用见 [Snapshot.Apply](../internal/proto/apply.go)。

## 完整示例

[最小客户端](../examples/minimal-client/main.go)只用 Go 标准库、一个 WebSocket 库和用于加密 TCP 传输的 `github.com/flynn/noise`。它检查协议版本、协商可用能力并列出活动会话。设置 `MOGU_OPERATION_ID` 还可查询已有回执。示例不会发送消息。输出到终端前，示例会转义服务端返回的标题、路径和错误信息中的控制字符。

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
mogud 0.1.0 on myhost (protocol 1)
1 running session(s)
  X5NDXAJYEVRMMM4NLDID6D7MYS  idle     Fix the login bug  (/home/me/project)
```

## 连接

| 端点 | 认证 | 用途 |
| --- | --- | --- |
| `GET /ws` | 设备凭据，在加密通道内证明 | 协议本身。每个客户端连接一个 WebSocket |
| `GET /pair` | 用 PIN 做 CPace，之后加密 | 配对：获取设备凭据 |
| `GET /healthz` | 不需要 | 存活检查：`{"ok":true,"protocol":1,"auth":2}` |

daemon 监听回环地址，默认 `127.0.0.1:8765`，也可以再监听私网 IPv4 字面地址（`mogud --listen`，逗号分隔）。从其他机器连接时，请通过可信 TLS 反向代理使用 `wss://`，或通过 SSH 隧道以 `ws://` 连接回环地址；在私网中也可以用 `ws://` 直连 daemon 的私网 IPv4 地址。TCP 上的两个 WebSocket 路径始终使用[加密传输](#传输加密)，明文 `ws://` 也不例外；TLS 或 SSH 只是在外面再加一层。不要对公网地址或主机名使用明文 `ws://`，也不要跟随重定向。

TCP 上从不接受 daemon 的私有 token。升级请求中不要携带凭据或 PIN：带 `Authorization` 请求头、URL 查询参数，或子协议不是恰好 `mogu.noise.v1`（包括旧的 `mogu.v1`/`mogu.auth.…`）时，daemon 返回 HTTP `401`。撤销设备会关闭它已打开的连接。完成下述握手后才开始发送 JSON 请求。

**设备配对。** 消息类型见 [pairing.go](../internal/proto/pairing.go)。

1. 在主机上运行 `mogud --pair` 或 `mogud pair open`，显示一次性的 7 位 PIN，最长有效 2 分钟。
2. 客户端打开 `GET /pair`（把路径末段 `ws` 换成 `pair`），完成[配对握手](#配对握手)后发送一条加密消息：`{"version":2,"invite":"<PIN>","label":"<设备名称>"}`。
3. 收到 `{"version":2,"state":"pending","check":"123456","expiresAt":<毫秒>}` 后显示校验码。用户与主机上的校验码核对一致后，在主机上批准。
4. **只有在同一连接先收到 `pending` 后**，才接受 `{"version":2,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}`。用返回的设备凭据连接 `/ws`。

PIN 错误、尝试次数用完、主机取消、过期或断线时，客户端会收到 `{"version":2,"state":"failed"}` 或连接直接关闭，不附原因。

**地址和凭据从哪里来。**

- 其他机器上的客户端（以及任何浏览器）通过配对获得凭据，地址由用户提供。官方客户端读取 `MOGU_URL` 和 `MOGU_TOKEN`（设备凭据），你的客户端沿用同样的约定会更顺手。见[配对](guide.zh-CN.md#配对)。
- 官方 TUI 的本机客户端不需要配对：它通过私有 Unix socket `<状态目录>/daemon.sock`（权限 `0600`）和 daemon 的私有 token 连接，两者都记录在发现记录 `<状态目录>/daemon.json` 中（权限 `0600`，字段 `pid`、`url`（首个回环地址，无回环时取首个监听地址）、`urls`（全部监听地址；旧版 daemon 的记录没有此字段）、`socket`、`token`、`agentDir`、`startedAt`，见 [proto.go](../internal/proto/proto.go) 中的 `Endpoint`）。私有 token 只在该 socket 上有效，不会经过 TCP。daemon 正常退出时删除该文件。

**消息大小**。长会话的快照可能有好几 MB。上限按解密后的单条 JSON 消息计算：daemon 在 `/ws` 上接收至多 16 MiB，在 `/pair` 上至多 1 KiB；官方客户端分别接收至多 128 MiB 和 4 KiB。

### 传输加密

`/healthz` 中的 `auth` 是 TCP 传输的版本（现为 2）；`protocol`（1）是 JSON 帧的版本，保持不变。本机 Unix socket 不变：`Authorization` 中携带私有 token，JSON 文本帧，不加密。

只提供子协议 `mogu.noise.v1`，并核对 daemon 选中的正是它。之后每条消息都是二进制 WebSocket 消息；禁止回退到明文。记法：字符串按 UTF-8 编码，`||` 表示拼接，`HMAC` 指 HMAC-SHA256。两条路径都使用 `Noise_NNpsk0_25519_ChaChaPoly_SHA256`，握手负载为空，所以每条 Noise 握手消息为 48 字节（临时公钥加认证标签）。daemon 给每次握手 10 秒，同时最多处理 16 个 `/ws` 和 4 个 `/pair` 握手（超出返回 HTTP `503`）。

**`/ws`（已配对设备）**

1. `V = SHA-256(凭据)`，对完整的 `mogu_dev_…` 字符串计算。随机生成 32 字节 `nonce`。`tag = HMAC(V, "mogu.noise.v1/lookup" || nonce)`，`psk = HMAC(V, "mogu.noise.v1/key" || nonce)`，`prologue = "mogu.noise.v1/ws" || nonce || tag`。
2. 客户端 → `nonce || tag || msg1`（112 字节）。daemon 用 `tag` 匹配已保存的哈希；无匹配时以关闭码 `4401` 关闭。
3. daemon → `msg2`（48 字节）。`msg2` 认证通过前，客户端不再发送任何内容。
4. 客户端发出的第一条加密消息是凭据本身（不是 JSON）。daemon 核对 `SHA-256(凭据) = V` 后回复加密文本 `ok`，并在处理请求前按当前设备列表重新检查（期间被撤销的设备可能先收到 `ok` 再被关闭）。收到 `ok` 后才能发送 JSON。只持有已保存的哈希无法获得访问权限。

关闭码 `4401` 未经认证。可以显示为“凭据未被接受”，但不得据此删除凭据、改用其他凭据或回退。

<a id="配对握手"></a>**`/pair`（PIN）**

1. 使用 [filippo.io/cpace](https://pkg.go.dev/filippo.io/cpace) 实现的基于 ristretto255 的 CPace，口令为 `SHA-256(PIN)` 的原始 32 字节，`idA = "client"`，`idB = "daemon"`，`ad = "mogu.noise.v1/pair"`。
2. 客户端 → `A`（48 字节）。收到完整的 `A` 后，daemon 消耗本窗口 5 次尝试中的一次（所有客户端共享，即使客户端随后断开也不退还），再回复 `B`（32 字节）。
3. CPace 输出的 32 字节作为 Noise 的 `psk`，`prologue = "mogu.noise.v1/pair" || A || B`。客户端 → `msg1`（48 字节，无前缀），daemon → `msg2`（48 字节）。PIN 错误时握手失败、连接关闭；握手记录无法用于离线猜测 PIN。
4. 随后进行上文的加密配对 JSON 交换。

**记录格式**。每个方向使用各自的 Noise 传输密钥（计数器 nonce，关联数据为空）。一条 JSON 消息被拆成每片最多 65,518 字节的片段，每片前加一个标志字节（`1` 表示后面还有，`0` 表示最后一片），加密后成为一条最多 65,535 字节的二进制 WebSocket 消息。非最后片段必须是满长。空消息、其他标志值、超出上限以及解密失败（篡改、重放、乱序、截断）都会结束连接，其密钥不得再用。所有片段认证通过后才交付整条消息。

**能保护**：PIN、凭据和每一帧在网络路径上不被窃听或篡改，每个连接使用新的临时密钥。**不能保护**：流量元数据（地址、时间、大小、路径）和 `/healthz`；代码可能被篡改的浏览器页面（例如通过明文 `http://` 加载）；已经泄露的凭据，例如旧版本通过明文 `ws://` 发送过的凭据（请撤销后重新配对）。`paired-devices.json` 中的哈希用于认证 daemon：持有它们的人可以对这些设备冒充 daemon 并拿到其凭据，因此该文件须作为秘密保管。本设计未经独立审计。

**兼容与升级**。auth 1 与 auth 2 双向都不互通，客户端也不会回退。请同时升级 `mogud`、远程 TUI、WebUI 静态文件和自定义客户端。已有配对继续有效：凭据和 `paired-devices.json` 不变；WebUI 在同一页面来源和同一 daemon 地址下沿用已保存的凭据，无需重新配对。

## 消息

每条消息是一个 JSON 文本帧，形状只有三种（proto.go 中的 `Frame`）：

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
{"id":1,"result":{"version":"0.1.0","protocol":1,"features":["logicalSessionsV1","modelRoutesV1","nativeHandoff"],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

### 顺序

发往同一连接的消息严格有序，并与 daemon 的状态一致：携带快照的响应先于该快照之后产生的任何补丁发出，同一会话的补丁版本号连续。落后太多的客户端会被断开；重新连接并重新订阅总是安全的。

## 版本检查

先调用 `daemon.info`，把 `protocol` 与你实现的版本（目前为 `1`）比较。只有不兼容变更才会改变版本号；同一版本内，daemon 随时可能新增方法、事件和字段。`now` 是 daemon 的时钟（Unix 毫秒），客户端与 daemon 时钟不一致时可用于倒计时。`/healthz` 无需认证也会返回协议版本。

可选的 `daemon.info.buildRevision` 表示 mogud 构建时的 Git 短修订号，本地有改动时追加 `-dirty`。缺少构建信息时省略此字段。判断兼容性时用 `protocol` 和 `features`。

<a id="协商逻辑会话"></a>
### 能力协商

**每次连接**都要读 `daemon.info.features`。未协商时 daemon 提供旧 Pi 视图。要列出和重开原生会话，请请求 `logicalSessionsV1`。需要路由发送且 daemon 已声明支持时，一并请求 `modelRoutesV1`。两者均可用时，可在 `daemon.info` 之后发送以下请求。

```json
{"id":2,"method":"client.enableFeatures","params":{"features":["logicalSessionsV1","modelRoutesV1"]}}
```

等待应答。以下两项能力**以应答实际确认的名称为准**：

- `logicalSessionsV1`：启用后刷新 `sessions.live`、`sessions.list` 和 `sessions.dirs`。
- `modelRoutesV1`：只有应答同时确认**这两项能力**，才能使用路由。

`filePreviewV1`、`nativeHandoff`、`pluginsV1`、`pluginActionsV1`、`pluginSettingsV1`、`pluginReloadV1`、[usageSettingsV1](#套餐额度设置)、[toolDisplayV1 和 toolViewsV1](#声明式工具视图)、[pluginBlocksV1 和旧版 pluginPanelsV1](#插件命令面板) 直接看 `daemon.info.features`。它们只做声明，不需要协商，也不在协商应答中。

#### 列表与重开

`logicalId` 是 Mogu 分配的持久会话 ID，不同于后端的原生 ID 和临时句柄 `session`。每个新会话只对应一个后端实例上的一个原生会话。旧版混合会话保留原 ID 和成员。

- **读列表。** 关注 `logicalId`、可选的 `parentLogicalId`、实例 `source`、`availability` 和各实例的 `discovery` 进度。混合会话行合并各段的运行状态，历史标题取自首段。`storage_changed` 表示原路径已被另一 inode 替换，不是 `missing`。
- **翻页或刷新。** 沿用查询条件，把 `next` 作为下一页的 `cursor`。列表代次或查询条件变化时（`unavailable/list_changed`），从第一页重取。`refresh:true` 发起异步重扫；收到 `sessions.changed` 后重新获取列表。目录发现不依赖会话分页。
- **重开。** 调用 `session.open` 时，`logicalId` 和 `file` 二选一。重连后重新协商 `logicalSessionsV1`，优先按 `logicalId` 重开。只有兼容的纯 Pi 文件会话才能回退到 `file`，没有文件名时不能拿原生 ID 代替。返回的 `session` 只是临时句柄。
- **只读历史。** 列表、打开和订阅均不获取写者。若混合历史的分段边界无法核验，返回 `segments_unavailable`，不拼出误导性的对话。
- **隐藏会话。** 协商 `logicalSessionsV1` 后，快照及 `sessions.live` 用可选的 `hidden:true` 标记已隐藏会话。运行中的隐藏会话仍在 `sessions.live` 中，客户端只在隐藏列表展示；隐藏或恢复会话会更新历史列表和运行中会话行，不停止写者、不改原生历史。

- **索引列表。** 协商后传 `indexed:true`，daemon 只查会话索引和内存中的标题，不等待原生历史，默认每页 20 条；传 `query` 或 `source` 即启用。不传 `indexed` 时保持旧行为：每页 200 条，同步读取标题。`total` 是当前 `cwd`、`hidden`、`query`、`source` 下的全部匹配数，`0` 也返回。搜索不含对话正文，也不持久化正文。未命名会话的标题由后台尽力补齐：`titlesPending:true` 表示仍在加载，下次 `sessions.changed` 后搜索可能命中更多。超大搜索的后台预算有上限，尚未加载标题的会话可能漏匹配。续页游标同时绑定筛选条件和匹配结果，变化时返回 `list_changed`，从第一页重取。

协商后可传 `sessions.list {"logicalIds":["id1","id2"]}`，批量读取不同项目中最多 200 个会话的摘要。此参数只能与 `indexed` 组合。只返回可见且未隐藏的会话。客户端按 `logicalId` 匹配，忽略不在请求中的行，以兼容忽略新参数的旧服务端。读取摘要不打开会话。

#### 旧版分段历史

仅旧版混合历史适用以下分段规则。有顺序分段记录时，协商连接通过 `session.subscribe` 得到同一条时间线。块的可选 `source` 标识实例，`segmentId` 变化表示段边界，不是额外的用户轮。块和工具 ID 在段内映射，请视为不透明值。`role:"history_gap"` 的 `historyGap` 为 `history_unavailable`、`handoff_unverified` 或 `native_tail_advanced`，不计入消息数；不返回未经核验的交接包装。`native_tail_advanced` 表示已封段的原生历史在固定边界之后被外部追加：时间线保持原边界，不显示追加的内容，也不因此切回该后端。交接正在尝试发送或结果未知时，源段只显示到已保存的源尾，不展示后续追加。完整订阅过大时返回 `unavailable/history_too_large`；已完整订阅的读者若遇到超限的重载则收到同原因的 `session.closed`。请带 `maxBytes` 订阅，按该 revision 用 `session.history`、`session.itemChunk` 读取，不要把单页当成全文。

#### 改名、删除与隐藏

`sessions.rename` 接受 `logicalId,name`；任何 Pi 实例上的单原生纯 Pi 会话都会写入原生名称；非 Pi 或混合会话仅更新 Mogu 别名。`sessions.delete {logicalId}` 删除该单一 Pi 原生历史；无 `file` 的行以 `nativeDelete` 提示此能力。此提示表示会话形态，不保证当前可删。按 `logicalId` 删除时，`force` 不能绕过忙碌（含运行中的旧式 prompt）或未决操作检查；拒绝时不中止运行，可返回 `busy` 或 `unavailable`（例如 `writer_busy`、`native_mutation_unavailable`）。按 `logicalId` 删除须先确认已绑定的写者空闲。已协商 `logicalSessionsV1` 的客户端按 `logicalId` 或 `file` 改名、删除默认 Pi 实例的单原生会话时，核对的是确切成员、文件身份、未决操作及写者是否空闲，而非旧协议兼容性。单是 `session.selectRoute` 不会使客户端失去此权限；未协商客户端仍受旧协议限制。只有按 `file` 删除才能强停旧式 prompt，不能绕过未结清的路由操作。

协商 `logicalSessionsV1` 后，若单原生 Pi 会话的 `.jsonl` 已丢失，仍可用 `sessions.delete` 永久删除该条目。列表中已确认缺失的条目不再提供旧路径，而以 `nativeDelete` 提示按 `logicalId` 删除；归档条目用 `archivedId`。缓存的默认 Pi `file` 必须唯一匹配一条未归档记录才能用于清理缺失条目。原实例须在核实原存储根目录后确认文件缺失。仅凭列表状态、根目录不可用、符号链接、文件替换或权限错误不能判定缺失。若仍有写者或未决操作，即使 `force` 也会拒绝。成功后仅在索引中标记永久删除，保留归属和收据，不删除任何文件。

若要**仅在会话仍归档时删除**，协商 `logicalSessionsV1` 后，对每个已确认的会话分别发送 `sessions.delete {"archivedId":"…"}`，值取该行的 `logicalId`。不要同时传 `file`、`logicalId` 或 `force`。daemon 会在取得与 `sessions.restore` 相同的互斥预留后复核归档状态；若会话已可见，返回 `unavailable/delete_changed`。原生删除限制与 `deleteAll` 确认要求不变。旧 daemon 会忽略 `archivedId`，因缺少目标而拒绝请求。禁止改用其他寻址方式重试。

对于纯 Codex 或混合会话，若所选行或会话元数据带有 `deleteAll`，应先告知用户将永久删除**所有原生会话及 Codex 派生的所有子线程**。用户确认后发送 `sessions.delete {"logicalId":"…","deleteAll":"…"}`，原样回传该行的值。不要传 `file`，也不要从当前路由推断删除范围。缺少确认值时，这类会话仍返回 `unavailable/hide_only`。成员变化后旧值失效（`delete_changed`），需刷新再确认。

daemon 在删除前核对归属、空闲状态和未决操作，然后再删除。每个原生会话只删除一次，即使它出现在多段中。跨后端删除无法回滚。旧 Codex 不支持删除且尚未删除任何成员时返回 `hide_only`；若 Codex 因分支或附属线程仍引用历史而拒绝删除，则返回 `delete_referenced`。两种情况下客户端均可另行询问是否隐藏。若收到 `delete_partial`，已确认删除的成员不会再删，刷新并重新确认后可删除剩余成员。若收到 `delete_unknown`，需核查原生历史，切勿自动重试。部分删除或结果未知时，原句柄可收到 `session.closed`（`history_changed`）。全部删除成功后，会话不再出现在普通或已隐藏列表中。

`sessions.hide`、`sessions.restore` 接受 `logicalId`，通过 `sessions.list({"hidden":true})` 查找隐藏项。隐藏不会删除原生文件。旧端已知的 Pi 文件和句柄不能用来操作混合成员。

#### 交接摘要

当 `daemon.info.features` 包含 `nativeHandoff` 时，在每条连接上按原流程协商 `logicalSessionsV1` 和 `modelRoutesV1` 即可。选模只修改标签本地状态。发送时在 `session.submit` 带上 `localRoute:true`、`routeId`、可选 `thinking` 和当前 `expectedSelectionVersion`。本地路由不与共享选择做版本比较。未指定 `localRoute` 的请求仍校验 `session.selectRoute` 的共享选择。没有能力标记时按旧协议操作。

同实例发送沿用当前句柄。跨实例 `next` 创建独立的原生会话。首条用户消息包含 Markdown 格式的公开历史和本次请求，按普通消息显示即可。

1. 查原 `operationId` 的回执。`logicalId` 指向源会话，`targetLogicalId` 指向目标。**只有发起操作的标签**用 `session.open` 和 `session.subscribe` 跟随目标。
2. 首轮审批可能早于提交应答。收到带目标的 `send_attempting` 事件时，先临时订阅目标。审批和停止操作发给实际目标句柄。确认未送达时，回到源会话。
3. 断线后按原操作 ID 查回执，禁止自动重发。

#### 旧版交接元数据

以下字段仅用于旧版混合会话。目标段起始的 `user` 或 `history_gap` 块可带 `details.handoff`。已核验示例：`{"status":"excerpted","target":"reused","included":{"records":2,"ranges":[[1,1],[4,4]]},"omitted":{"records":2,"ranges":[[2,3]]}}`。`target` 表示该原生身份在此旧版混合会话中是首次使用（`first`）还是复用（`reused`），不证明模型记忆。`complete` 仅表示**本次交接增量**无省略，不表示已发送全部转录。区间为从 1 开始、含两端的逻辑记录序号，不是轮次或条目 ID。每组最多列前三个区间，可选 `more` 是其余区间数，`records` 是本组的记录总数。不能推断未列序号的覆盖情况；摘要不含正文、原生身份、回执或散列值。

旧版分段交接中，只有 ACK 而无可信回读、原输入被改写或目标不可读时，只给 `{"status":"unverified"}`。导出时会脱敏 curl 的 `-u VALUE`、`-uVALUE`、`--user VALUE`、`--user=VALUE` （也包括 `curl -su user:pass` 等组合短选项）和 URL 的 `user:pass@` 中可明确识别的明文凭据；凭据边界不明确时，非必要助手回复整条计入 `omitted`，必要记录则以 `handoff_credential_material` 拒绝交接。`-u` 规则只针对 curl，不适用于 `git push -u` 或 `sort -u`。不要把工具详情当交接摘要。旧 daemon、首段或从段中间开始的窗口可以没有该字段，不代表完整或缺失。旧端可忽略新增字段。`operations.acknowledge` 是人工结束等待，不是原生回执。浏览器要求二次确认，不会解锁原生历史尾部、发送输入或排空队列。

<a id="路由提交p3-集成"></a>

### 路由提交

启动时至少有一个就绪的后端，daemon 才会声明 `modelRoutesV1`。先[协商](#能力协商)成功，再调用带路由的 `session.new`。协商成功不保证已登录、模型可用或本次交接获准。

**选路由并创建会话**

从 `models.preview` 或 `session.models` 读取 `routes`。把 `routeId` 当作不透明标识。新草稿未选模型时，`models.preview` 可通过 `defaultRoute` 提示默认路由。它来自 `defaultBackend`（未配置时取首个启用实例），对应路由不可用时省略。

用 `session.new {creationId,cwd,routeId,thinking?}` 创建会话。结果不明时，查询 `operations.get {operationId: creationId}`。**不要换 ID 重建。**

- 支持 `nativeHandoff` 时，[在标签内选路由](#交接摘要)。使用共享选择时，`session.selectRoute {session,routeId,thinking?,expectedSelectionVersion}` 只改**下一轮**的选择。会话元数据分别记录选择版本和实际活动路由。遇到 `unavailable/selection_conflict`，保留草稿并刷新选择，不自动改投。
- 校验已选实例时，`unavailable/model_catalog_timeout` 和 `unavailable/model_catalog_unavailable` 表示未能核实模型目录，与 `route_unavailable` 不同，不能据此认定模型已下架。不会改投其他路由或自动重发。
- 可选的 `routes[].speeds` 列出模型支持的速度档位。只有 `intent=next` 可指定 `session.submit.speed`，其值必须来自该路由的列表。省略时继承后端设置，`normal` 显式请求标准速度。队列保留提交时的选择，发送前重新核验模型能力。此字段与 Pi 的 `fast.set` 独立。

**提交输入**

`session.submit {session,operationId,routeId,expectedSelectionVersion,intent,text,images?,speed?,localRoute?,thinking?}` 支持 `next`、`steer` 和 `followUp`。提交前先看随会话修订号 `revision` 一起发布的两项可选提示：

- `switchState` 描述路由状态（`waiting`、`preparing`、`transferring`、`dispatching`、`blocked` 或 `unknown`）。缺省时不要推断状态或写入许可。
- `intents` 列出当前普通输入可用的意图。旧 daemon 缺省此字段时，可用意图未知。普通输入默认用 `next`，但满足原有转向条件的忙碌、未分段 Pi 文件会话保留 `steer` 默认值。

交接期间，路由选择与 `next` 输入可以排队。`steer` 和 `followUp` 需要匹配当前活动配置，交接时会被拒绝。若 Pi 扩展命令或输入钩子已处理输入（`handled`），操作直接变为 `completed`，不产生历史条目。

- 登记时固定路由、思考档位、速度及附件。跨实例输入等到队首才读取源原生分支。同一连接连续排给同目标实例的消息在首条接受后排入该目标，只有第一条含交接。其他连接保留原队列。
- 如果后续整批输入会使目标队列超过单会话上限（8 条或编码后共 16 MiB），这批输入全部留在源会话，源队列暂停。用户可在那里撤销或显式继续。已接受的第一条消息仍属于目标会话。
- 原生交接仅在复制的历史中静默遮住常见凭据值，保留普通词语。遇到续行或转义导致凭据边界不明确时，将该条历史消息整体替换为 `[redacted]`。识别到凭据时不产生失败回执或通知。历史无法核实、模型容量未知、空间不足仍可分别导致 `handoff_unverified`、`handoff_model_window_unconfirmed`、`handoff_budget`。本次输入及附件按目标的普通规则发送。
- 目标已创建但明确拒绝首次输入时，保留其会话身份和失败回执。可单独打开已持久化的目标。原提交 ID 不会再触发创建或发送。

**处理队列**

daemon 只在内存中保存队列正文。**确认原生后端接受前，保留本地副本。** 如果无法确认预检重新入队或发送许可是否写入 SQLite，daemon 会暂停并重试读取。确认仍为排队状态的输入回到队首。回读到发送许可也不会触发发送。失败、中止或结果未知后，先核对原操作回执和最新订阅状态。

| 当前状态 | 客户端处理 |
| --- | --- |
| `queued` 且 `queuePaused` | 等用户选择。用 `session.cancelPending {session,operationId}` 撤销未派发的单条输入，或用 `session.resumePending {session}` 继续整个队列。新 `next` 追加到队尾。 |
| 未收到撤销应答 | 查询原操作 ID。回执为 `cancelled` 才能确认撤销，不能凭预览消失判断是否送达。 |
| `failed`，原因为 `dispatch_fenced` | 尚未向原生后端发送。可将保存的输入归还草稿，不自动重发。 |
| 空闲、可写且队列为空 | 新 `next` 可直接派发，无需先继续队列。 |

订阅者可能收到 `meta.queuedPreviews`，提供仍在内存中的 `next` 输入预览。只显示 `pendingOperations` 中对应操作 ID 仍为 `queued` 的预览。每条预览含最多 256 个字符的正文节选（超出时追加省略号）及图片数量，不含图片数据，不进操作回执。不要用预览恢复草稿或重发。

**断线后查回执**

重连并重新协商后，按**原操作 ID** 调用 `operations.get {operationId}` 查询未决回执。用 `logicalId` 重开会话；订阅者还可收到 `session.operationChanged`。相同提交 ID 和相同请求返回已有状态；同 ID 不同内容会冲突。恢复不重发输入。

- 区分 `queued`、`accepted`、`completed`、`failed`、`cancelled`、`interrupted_unsent` 和 `unknown`。`accepted` 且原因为 `terminal_unknown`，不能证明已完成。
- 操作应答、`session.operationChanged` 与 `meta.pendingOperations` 可带同一操作 ID 单调不减的 `seq`。忽略较小序号；任一方缺省或为零时按原逻辑处理。
- `operations.acknowledge {operationId}` 只记录用户已知悉不确定结果，不重发输入，也不解除独立的尾部围栏或授予下一次写入许可。

只读恢复示例：[minimal-client](../examples/minimal-client/main.go)。提供已配对连接参数，把 `MOGU_OPERATION_ID` 设为**原操作 ID**。示例在新连接上确认两项能力均已协商成功，再查询回执，检查返回的 `operationId` 与查询一致且 `state` 非空。它不提交输入。旧服务端、查询错误或 `not_found` 都不是重试许可。更换服务端版本前参阅[停写、备份与恢复](guide.zh-CN.md#停写备份与恢复)。

**判断写入为何被阻止**

- `unavailable/reconciliation_required`：原生已接受但状态未能入库，或缺少必要原生证据。`session.submit` 和 `session.resumePending` 都不会重发输入。
- `meta.error` 中的 `history_checkpoint_unverified`：分段轮次结束后无法核验检查点。派发前 daemon 在同一写者及 `bindingEpoch` 下重读并提交检查点；失败则提交或继续队列返回 `unavailable/history_checkpoint_unverified`，本次输入不发送。该屏障独立于 `queuePaused`。
- 上述登记前检查点拒绝和登记后的 `failed/source_tail_unverified` 回执都证明未写入，可把正文和仍在内存中的附件归还草稿，不要重发。

恢复时按实际派发的原生会话检查回执，持有空闲证明至提交。旧版混合历史还要检查活动段和已保存的交接前缀。

- Pi 须核对成员、文件身份和稳定分支。对 `accepted/terminal_unknown`，活动分支上距叶最近的用户消息时间须不早于派发时间（未保存派发时间时取登记时间）。分支尾的助手消息时间须不早于该用户消息且不在未来：`stop` 或 `length` 记 `completed`，`error` 或 `aborted` 记 `failed/turn_failed`。分支已核验且空闲但缺少上述证据（包括缺少可用原生时间）时记为 `failed/interrupted`，不证明实际未完成；以原生历史为准。历史不可读（包括分支文件超过 512 MiB 或单条 JSONL 记录超过 256 MiB）时保留围栏。
- Codex 按持久化的 turn ID 对账，不按线程尾猜测。写者退出且空闲历史可重读后，原生终态可补 `completed` 或 `failed/turn_failed`，写者退出时存在但仍非终态的轮次可补 `failed/interrupted`。空闲且历史可重读时可以释放已 acknowledge 的 submit 围栏，仅 acknowledge 不解锁。找不到该轮不能结算已接受的发送。空闲对账不会改写未经人工确认的 `unknown`。已结算的发送不再出现在 `meta.pendingOperations`。已确认回执仍为 `acknowledged`，操作可在解除围栏前就从 `meta.pendingOperations` 消失。核验成功且没有其他屏障时可发送新输入，旧输入不重发。

## 客户端的典型流程

不同标识符各有用途。

| 标识符 | 使用范围 |
| --- | --- |
| 帧的 `id` | 在本连接内匹配一次请求和响应。 |
| `logicalId` | 重连同一 daemon 后重开原会话。 |
| `session` | 临时句柄，用于订阅和操作当前会话。 |
| `creationId` 或 `operationId` | 丢失响应后查询原创建或提交的回执。 |
| `bindingEpoch` | 保护针对特定写者代次的操作。 |

### 1. 发现

- `sessions.live`：daemon 上当前正在运行的会话（有 agent 进程）。
- `sessions.list` `{"cwd":"...","limit":N}`：磁盘上的会话历史，最新的在前；两个字段都可省略。协商后可由 daemon 分页和搜索（见上文索引列表）。
- `projects.list`：命名的项目目录。置顶项目在前，其余按最近使用排在前（`lastUsed` 降序；相同值保持存储顺序）。所有 `projects.*` 回复和 `projects.changed` 都用这个顺序；它只是发送列表的顺序，不改变存储文件中的顺序。`sessions.dirs`：最近使用的目录。
- 项目引用使用名称和目录的组合。同一目录可用不同名称。新增或改名造成重复、修改时引用有歧义，或写入后列表会超过 4 MiB 时，返回 `bad_request`，保留原列表。

全局事件会让这些列表保持最新，无需轮询：`sessions.live`（整体替换）、`sessions.changed`（历史有变化，重新调用 `sessions.list`）和 `projects.changed`（整体替换）。

### 2. 获取会话句柄

`SessionInfo.session` 是可能被回收的临时句柄。请保留 daemon 标识和 `logicalId` 供重开使用。

可选的 `SessionInfo.workingStartedAt` 是当前这轮运行的开始时间（daemon 时钟的 Unix 毫秒）。它随 `sessions.live` 下发，客户端不订阅会话也能显示运行时长；请用 `daemon.info.now` 得到的时钟偏差校正。没有进行中的运行或 daemon 较旧时不出现。daemon 不会为了推进时间而推送更新。

- 新建路由会话时，先把草稿保存在本地。首次发送时通过 `models.preview` 选择可用路由，按[路由提交](#路由提交)用 `creationId`、`cwd` 和 `routeId` 调用 `session.new`。
- 打开历史时，协商后用 `{"logicalId":"…"}` 调用 `session.open`。
- 旧 Pi 客户端用 `cwd` 和可选的 `provider`、`modelId`、`thinking` 调用 `session.new`，或用 `{"file":"/abs/path.jsonl"}` 调用 `session.open` 打开兼容文件。

`session.new` 和 `session.open` 都返回 `{"session":{...SessionInfo...}}`。冷开不启动写者。如果现有句柄已持有写者，重开时直接加入该句柄的实时视图，不重读原生历史。刚结束的一轮可能随后通过 `Patch` 到达。

- **未选路由。** 可用会话不会仅因此变为 `readOnly`。支持 `nativeHandoff` 时在标签内选路由，旧版路由服务用 `session.selectRoute`。按 `logicalId` 重开健康的旧版多段会话时，`readOnly=false`，可沿用原选择直接调用 `session.submit`。
- **`readOnly`。** 除只读别名外，它表示写者冲突、历史缺口或不可用。如果仅实例 ID 改变而 driver 和根目录不变，核验通过的单成员历史可以只读冷开。发送选择不会迁移，发送前须重新选路由。
- **`unavailable/binding_changed`。** 请求期间成员或绑定发生变化。若打开时成员变化，而写者或写入屏障使旧句柄暂不能退役，daemon 直接返回此错误，不等待。可按 `logicalId` 重开并重新订阅，不据此判断输入是否送达。

### 3. 订阅并跟随

`session.subscribe` `{"session":"<句柄>"}` 返回**快照**（Snapshot）：某个版本的完整状态。以下为节选（`…` 表示省略的内容）：

```text
{"id":4,"result":{
  "revision":3,
  "meta":{"session":"X5ND…","title":"Fix the login bug","cwd":"/home/me/project","phase":"live","status":"idle","busy":false,
          "model":{"id":"fixture-model","provider":"test","contextWindow":200000},"thinking":"medium",
          "stats":{…},"working":{…},"messageCount":7, …},
  "items":[{"id":"e0/0","role":"user","text":"Hello","messageIndex":1}, …]
}}
```

`meta` 是会话状态（`SessionMeta`：状态、模型、队列、待答对话框、计划、Git 状态等），`items` 是以展示条目（`view.Item`）表示的对话记录。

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

参考实现见 [`Snapshot.Apply`](../internal/proto/apply.go)。重新订阅时用新快照替换本地状态。

**历史分页。** 不传 `maxBytes` 仍返回完整快照。若只需最近的条目，可发送 `{"session":"X","maxBytes":65536}`。预算针对编码后的对话条目，不包括元数据，也不是整条 WebSocket 消息的大小上限。快照的 `itemBase` 是首个返回条目的绝对索引，缺省为 0。旧 daemon 可能仍返回完整快照。

- 滚动到已加载历史的顶部时，以当前起点作为右开边界 `before`，调用 `session.history`，参数为 `{session,before,revision,maxBytes}`。结果 `{revision,itemBase,items}` 覆盖紧邻的区间 `[itemBase,before)`。仅当会话、版本和边界仍匹配时才把这一页插到前面；版本过期会产生冲突，应丢弃旧页，不能混合版本。起点为 0 即已到头。
- 单条数据超过页预算时，用带 `deferredBytes` 的占位条目表示。需要查看原文时调用 `session.itemChunk`，传 `{session,index,revision,offset}`（条目绝对索引，字节偏移从 0 开始）。每次响应为 `{revision,data,next,done}`。将每块 `data` 分别按 Base64 解码并拼接字节，以下一个偏移量 `next` 继续；直到 `done` 才把完整字节解析为原条目的 JSON。不能拼接不同版本的分块。`deferredBytes` 正是这些拼接字节的长度，包含其中完整的 `display`。启用 `toolDisplay` 时，工具的占位条目（包括运行中工具）可带由原条目求出的紧凑 `display`，不含 `detail`。此时，条目的 `toolName` 和 `toolId` 能完整放入页预算时也会一并下发；放不下的标识直接省略，绝不截断，并优先保留卡片和条目 `id`。完整条目加载期间，有紧凑卡片时应以它替代已缓存的旧卡片。按任务读取记录时只能使用占位条目或完整条目自身的 `toolId`，不得从展示文本反推 ID 或工具名。没有紧凑卡片时，占位条目不带工具标识。
- 分页订阅可再加 `"lazyToolDetails":true`（未传 `maxBytes` 时忽略），已结束的工具（包括有工具视图的工具）以摘要下发：`toolSummary: true`、参数摘要 `toolHint`、`text` 中的短输出预览，以及标识、状态和来源字段；不含参数、详情、附件和思考内容。快照、历史页和补丁都按摘要大小计入预算，大段 Bash 输出、文件内容或 Diff 不再占满一页。摘要不是 `deferredBytes` 占位，也不预告完整大小。运行中的工具在分页预算内实时推送。单个工具条目过大时，替换补丁可同时包含其 `deferredBytes` 占位条目和后续条目。工具结束后，后续补丁会将其替换为摘要。仅在用户展开或查看原生详情时，以条目绝对索引和当前版本调用同一个 `session.itemChunk` 读取原文。客户端可缓存完整条目并代替摘要显示，直到补丁替换该条目或重新订阅。未传此字段的旧客户端仍收到完整条目。
- 补丁索引始终是绝对索引；访问本地已加载条目时需减去当前起点。若收到 `windowReset: true`，不要应用补丁，而应带相同预算重新订阅。同一版本的各客户端可以加载不同长度的历史。

#### 声明式工具视图

若 `daemon.info.features` 包含 `toolDisplayV1`，在**每次** `session.subscribe` 中显式请求，例如 `{"session":"X","toolDisplay":true}`。分页与全量订阅均可。重新订阅时要再次携带该标记，`session.history` 和 `session.itemChunk` 不用传。省略时即使插件已运行也没有 `display`。此选项独立于 `pluginsV1` 和 daemon 的用量统计。

快照、替换补丁、历史页及分块重组后的完整工具项可带 daemon 求值后的 [`display`](../internal/view/tool_display.go)。例如，延迟加载的摘要中该字段的值可以是：

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- `plugin` 标识来源：已启用插件的 ID，或保留值 `@host`，表示 [mogud 内置模板](tool-views.zh-CN.md#内置模板与优先级)。不要把 `@host` 当作可列出或可配置的插件。其余字段可选。`expanded` 建议初始展开状态；`title`、`badge` 是文本片段数组；`blocks` 是卡片正文。当前工具卡片设置 `genericDetail:true`，保留宿主原生工具详情；即使是完整项，也不预先生成 `detail` 或命名页面。卡片或列表行可带 `timer:{startedAt,finishedAt?}`，单位为 Unix 毫秒。没有结束时间时由客户端本地计时。
- 每个片段含 `text`，可选 `tone`（`default`、`muted`、`dim`、`accent`、`success`、`warning`、`danger`）和布尔值 `bold`、`italic`、`underline`、`strike`、`code`，按顺序拼接。块的 `kind` 为 `line`、`heading`、`text` 或 `field` 时用 `spans`（字段另有纯文本 `label`）；`code`、`output`、`markdown` 用字符串 `text`；`section` 用 `label`、嵌套 `blocks` 和初始折叠状态 `collapsed`；`list` 用 `rows`。`button` 用 `label` 标注按钮。`omitted` 是裁掉的文本行数或省略的匹配行数。
- 列表行可含 `spans`、`meta`（也是片段数组）、可选的 `marker`（片段数组，前置标记或图标；拼接文本精确为 `[loading]`、不含多余空白时，客户端改显示主题色加载动效，不能动画时可静态回退，与工具名或 `markerLabel` 无关；其它位置的该文本按原样显示）、`markerLabel`（纯文本，作为标记的读屏和悬停标签，不额外显示）、`hint`（片段数组，标题后可截短的附加信息，不影响子会话标题）、`timer` 和嵌套的 `blocks`。`collapsed:true` 让行内块初始折叠。旧客户端可忽略 `marker`、`markerLabel` 和 `hint`，协议版本不变。
- 一律按不可信文本处理。仅 `markdown` 支持行内斜体、粗体、删除线和代码；不执行 HTML、链接、终端控制序列或命令。跳过未知类型，保留真实工具名、错误状态和查看原始结果的入口。客户端不需要模板、回调或桥调用指令。缺失或不可用时按原有方式展示。

**分页与替换。** daemon 根据工具项所在分段的驱动，对原始数据应用[生效的声明](tool-views.zh-CN.md)。原生数据和历史仍是事实来源。卡片编码后限 8 KiB，可截短文本，无效、空或超预算的卡片会被舍弃。展示数据也计入分页预算和完整分段历史的大小限制（`history_too_large` 时改用分页）。页预算不足时可去掉卡片。摘要或占位条目只要带有可操作的卡片，就能读取命名视图；`session.itemChunk` 仍用于读取原条目，不返回命名页面。替换时不能合并旧视图。输出变化可能让追加变成尾部替换，变更或停用插件也可能刷新已加载的项。照常处理 `windowReset` 并使被替换项的完整缓存失效。

**读取单个命名视图。** daemon 声明 `toolViewsV1` 且本连接订阅时指定了 `toolDisplay:true`，用户才可从工具卡片的行或按钮调用 `session.toolView`。四个字段都必填：已订阅的 `session`、当前 `bindingEpoch`（**即使为 0 也必传**）、`item` = 父项 `view.Item.ID`（线上字段 `id`，不是 `toolId`）、`target` = 该控件的不透明 `action.id`。不能把行号、`key` 或页面名当作目标。以下标识仅作示例：

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]},"transcript":{"kind":"subsession","task":0}}}
```

这是只读快照，不是新订阅。加载历史或渲染卡片不会触发命名读取或点击操作。daemon 每次读取都重新核验订阅、历史读取权限和写者代次，从完整原生快照定位唯一父项，重新求值当前卡片。目标绑定注册代次、会话、父项、命名视图和稳定键；写者代次单独校验。读取不调用 Lua 回调、不启动写者，也不读取记录。缺少必填字段返回 `bad_request`；无权访问或目标过期返回 `not_found`。整个结果编码后最多 **64 KiB**，文本可截短；`unavailable` 且原因为 `budget_exceeded` 或 `too_large` 表示无法返回该视图。

- `open` 是 `container:"inspector"` 的只读 [PluginView](#插件命令面板)。可选的 `transcript`（`view.DisplayOpen`）只提供独立的记录入口，不含消息或原生引用，也不代表授权。必须等用户再次主动点击，才用父项的 `toolId` 和 `transcript.task` 调用 [`session.workerTranscript`](#7-子会话记录)。没有记录时仍可查看命名视图。
- 页面打开期间合并父项更新，弱网下避免并发重复读取同一目标，丢弃目标或绑定已变化的应答。断线重连后先重新订阅。只有确认是同一 daemon、逻辑会话、插件和父项，且新卡片上有唯一匹配的行或按钮 `key`，才能用**当前**目标和代次重读。身份缺失或歧义、目标过期或读取失败时提示不可用，或显示原生详情。恢复时不按位置猜测，不发起新的记录读取，也不重放 `plugins.run` 或 `plugins.act`。
- **旧视图的线协议。** 以下字段供仍实现旧版入口的客户端使用。当前 TUI 和 Web 不再执行旧入口；没有 `toolViewsV1` 时显示可读内容，保留宿主原始工具详情。旧版完整项可在 `detail` 提供详情块（最多 64 KiB，可截短或省略；没有则用 `blocks`）；`genericDetail:true` 仍表示显示原生详情。旧版 `row.open` 如 `{"kind":"subsession","task":0}`，由用户主动用 `open.task` 打开记录，不经过命名视图。旧版 `collapsed:true` 行展示嵌套块，不提供 `open`。优先按任务号查找完整详情行：卡片和详情指向同一任务时，只有详情行可能携带由 `subsession.header` 和 `subsession.intro` 投影的 `open.header` 和 `open.intro`。即使记录不可用，也可展示这两组只读块（`[]DisplayBlock`）和行正文。两种记录入口都在滚动页顶部、介绍之前只显示一次页首，即便已有用户消息而省略介绍也保留页首。旧入口的 `open.collapseTools:true` 或新入口的 `transcript.collapseTools:true` 让记录中的工具调用和结果初始折叠。

**用量不属于展示数据。** 即使客户端省略 `toolDisplay`，Pi [用量声明](tool-views.zh-CN.md#用量投影)也可把实时计数纳入 `meta.working`，把已结算的活动纳入首页统计。请使用 daemon 的统计结果，不要再加上卡片或子会话中的数字。内置 `@host` 模板从不计入用量；没有已启用的声明（例如 Pi Worker 示例）时，工具详情中上报的用量不会计入。

#### 原生 Codex 文件变更与未知条目

`fileChange` 工具的完整 `view.Item.arguments` 仍为包含路径和差异的数组。新版 daemon 还保留每项的 `kind`。新增（`add`）和删除（`delete`）的 `diff` 是整份文件内容。修改（`update`）提供统一差异，移动时 `kind.move_path` 给出目标路径，原路径也要保留。旧版条目没有类型时，仍可展示已提供的差异文本。

`details.status` 可区分拒绝、失败和中断。请结合条目的结果与错误标记判断是否成功。审批过程中实时补丁可能被替换。`details.deferred` 为真时等待历史加载大补丁。没有文本输出时，已结束的工具可在 `text` 中提供简短结果并置 `details.summary` 为真，客户端展示结构化结果时可省去重复摘要。惰性工具摘要仍需加载完整条目才能显示差异。

原生历史中每个未知条目单独保留一行 `custom`，文字包含 `[unsupported Codex item]`、可安全展示的简短类型名以及在原轮次内的位置（从 1 开始）。不透传原始载荷。

#### 会话扩展视图

**旧版兼容。** 当前 daemon 不再从 `tool_result` 或 `extension_state` 填充 `SessionMeta.extensions`。以下格式说明旧版数据来源；工具卡片和记录无需订阅这些视图。

`SessionMeta.extensions` 是可选的有序视图数组，只发送给该会话的订阅者。无需额外的 WebSocket 订阅。首次快照可能尚无视图；收到新的 `meta` 时整体替换，省略数组即清空。没有 `meta` 的 Patch 保持原值。示例数组元素：

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` 标识数据流，`renderer` 由本地插件声明，不能由数据指定。跳过未知渲染器和格式错误的视图。官方 Web 和 TUI 不显示任何渲染器（包括 `todos`），该字段和格式保留给兼容和第三方客户端。有效的 `todos` 视图包含 `steps` 数组，每项的 `id` 为唯一非空字符串，`goal` 为非空字符串，`status` 为 `pending`、`in_progress` 或 `completed`；空数组表示没有步骤。与旧的 `planPlacement` 无关。所有后端文本都应按不可信纯文本处理。

**工具结果来源。** 显式声明 `source = "tool_result"` 后，daemon 从当前 Pi 分段中最近一次成功的顶层工具结果映射指定的 `details` 字段，按视图流生成修订号。可从已有历史恢复，不受客户端分页影响。不调用 Pi 桥，不增加 WebSocket 方法。数据大小和嵌套深度限制与下述来源相同。

**Pi 提供方约定（可选，并非 Mogu 的 WebSocket 方法）。** 仅在有订阅者的 live Pi 上，daemon 为每个 `extension_state` 键异步读取一次快照，再接收完整替换推送。冷会话不会因此启动。提供方负责保存和恢复状态，且只可提供允许本会话所有订阅者查看的公开数据；内容不经 Lua，daemon 不从工具或历史记录推断 RPC 状态。以下三行依次为通过 `get_commands` 发现扩展命令后的请求、关联响应和独立推送。后两行均为 Pi `extension_ui_request`（`method: "notify"`）的 `message` 字符串：

```text
/pi-ui-rpc {"id":"goui-ext-42","method":"extension.state.get","params":{"key":"demo.progress"}}
pi-ui:rpc:v1:{"id":"goui-ext-42","result":{"key":"demo.progress","revision":1,"data":{"steps":[]}}}
pi-goui:event:v1:{"name":"extension.state.changed","data":{"key":"demo.progress","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}}
```

响应的 `key` 必须匹配请求；`revision` 为 1 至 2^53−1 的整数，在同一活跃 Pi 的同一键上严格递增，与会话 Patch 版本无关。允许跳号，重复和迟到值丢弃。重置或删除时以更高版本发送 `data: null`；该视图会从数组移除。其余 `data` 必须为不超过 16 KiB、嵌套不超过 32 层的 JSON 对象；含键和版本的状态对象最多 17 KiB。新 Pi 实例可重新计数。无需支持该桥；没有扩展命令就不会发送斜杠请求。

### 4. 操作

路由输入使用 [`session.submit`](#路由提交)。下表的 `session.prompt` 和模型设置方法适用于旧 Pi 流程。展示操作前请先检查后端能力。

| 方法 | 参数 | 作用 |
| --- | --- | --- |
| `session.prompt` | `{"session","text","images"?,"behavior"?}` | 发送消息。会话忙碌时，`behavior` 为 `"steer"`（默认，在下一个边界插话）或 `"followUp"`（等本轮结束） |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | 中止当前运行。即使是纯 Pi 句柄也可指定所显示的写者代次和正在运行的操作 ID。不匹配时不停止任何内容，返回 `unavailable`，原因分别为 `stale_binding` 或 `stale_operation`。两者均省略时，请求作用于当前运行。 |
| `session.dequeue` | `{"session"}` | 取回 Pi 原生队列的插话和追加消息，不启动写者。已协商路由的客户端在当前轮运行期间也能对未隐藏的纯 Pi 别名执行此操作。匹配的提交以 `failed` / `dequeued` 终结；只恢复响应返回的正文，不要再按收据恢复一次。 |
| `session.compact` | `{"session","instructions"?}` | 压缩上下文。Pi 可传 `instructions`；Codex 不支持自定义说明，请省略该字段。压缩完成后才返回成功。 |
| `session.models` / `session.setModel` | `{"session"}` / `{"session","provider","id"}` | 列出 / 选择模型 |
| `session.thinkingLevels` / `session.setThinking` | `{"session"}` / `{"session","level"}` | 列出 / 选择思考强度 |
| `session.commands` | `{"session"}` | agent 提供的斜杠命令 |

进度通过补丁报告，而不是通过响应。补丁可能先于触发它的请求的响应到达。

### 5. 回答对话框

agent 中运行的扩展可以向用户提问。待回答的问题出现在 `meta.dialogs` 中（`Dialog`：`id`、`method` 为 `select` | `confirm` | `input` | `editor`、`title`、`message`、`options`、`timeoutMs` 等）。用 `session.dialog` 回答：

```json
{"id":9,"method":"session.dialog","params":{"session":"X5ND…","dialog":"<dialog id>","value":"Option A"}}
```

`select`、`input`、`editor` 用 `value`，`confirm` 用 `confirmed`（`true`/`false`），任何对话框都可以发送 `"cancelled":true`。任一已订阅的客户端都可以回答，先答先得，答完后该对话框从所有客户端的 `meta.dialogs` 中消失。`session.notify` 和 `session.editor` 事件分别携带扩展通知和“设置输入框文本”的请求。`session.notify`（`session`、`level` = `info` | `warning` | `error`、`message`）若对应已知的扩展事实，还可能带可选的 `code` 和 `params`，`params` 只含该 `code` 所需的值（例如 `{"code":"filter.redacted","params":{"path":"…"}}`），客户端可据此用自己的语言显示。`message` 始终存在（目前为中文），在没有 `code` 或 `code` 未知时作为回退；`params` 中的值（名称、路径、原因、错误信息）原样显示。所有 `code` 见 `internal/view/notice.go`；新增 `code` 不改变协议版本。

原生后端请求须先协商 `logicalSessionsV1` 与 `modelRoutesV1` 并订阅会话。回答须显式给出选项，同时回传所见的 `bindingEpoch` 和不透明对话框 ID；它们不是原生 RPC ID。仅订阅历史的客户端不会收到原生动作、权限范围或答复令牌。断线重连后以新订阅的快照为准，不重放旧答案。撤销、超时或换代后的请求不能批准。如果 Pi 在写者启动期间就已结束该轮，对应请求在启动事件回放时也不能答复，即使后续轮次复用了原生 ID。仅当能证明答复未写出且请求仍待答时，才用新 ID 再次展示。收到 `unknown` 不得重试。路由 Pi 的错误只暴露固定分类，应答及 `session.notify` 不含原生错误原文。

Codex 答复的截止时间也覆盖等待写锁和写入管道的过程。超时仍可发送拒绝。若送达结果不明，不得重复批准。

受支持的原生 Codex 审批（`confirm` 或 `select`）可能带 `"trustDirectory":"/home/me/work/mogu"`。客户端显示完整路径，并提供非默认的「信任(mogu)」。发送 `"trustDirectory":true` 及会话、对话框和 `bindingEpoch`，不带 `value`、`confirmed` 或 `cancelled`。客户端不能指定路径。daemon 拒绝未提供该操作的授权和旧版 `trustSession:true`。Codex 原生的会话内指定命令或主机授权独立保留。

仅在当前请求一次性批准成功后，daemon 才将绑定的工作目录写入 [mogud.json](guide.zh-CN.md#mogudjson)。若保存失败，当前批准可能已生效。daemon 对工作目录完全相同的所有 Codex 会话中待处理及后续受支持审批逐次批准，跨客户端和重启有效。已有人答复、已撤回、已过期的请求和普通提问除外。命令、联网、文件修改和权限请求可能影响目录外的资源。全局 `trustAll` 仅能在 daemon 主机上配置。

Codex 的异步问题以 `input` 对话框展示，标题为 `pi-goui:ask-question:v1`。`placeholder` 包含 JSON 编码的 `questions`，每题含 `question` 和可选的 `options`。用 `session.dialog` 回传答案，例如 `value` 为 JSON 字符串 `{"answers":[{"completed":true,"answers":["A"]}],"cancelled":false}`。按原顺序每题提交一个答案。取消用 `cancelled:true`。异步助手消息的显式回答会成为用户输入，当前轮运行时转向该轮，已结束时开启下一轮。取消不会发送输入。

### 6. 离开

- `session.unsubscribe` `{"session"}`：本客户端不再关注该会话（关闭了标签）。最后一个订阅者离开时，空闲会话会停止；忙碌会话在后台继续运行，空闲达到 daemon 的空闲时限后再回收。
- `session.close` `{"session","force"?}`：为**所有**客户端停止 agent。忙碌会话需要 `"force":true`。即使是纯 Pi 句柄，强制关闭可带所显示的 `bindingEpoch`。写者代次已变化时不停止任何内容，返回 `unavailable/stale_binding`；省略代次则保持原行为。若强制关闭抢先于正在核验空闲的普通 Pi 关闭，后者返回 `unavailable/stale_binding`，不执行停止。控制器释放写者期间或按 `logicalId` 的原生改名、删除尚未完成时，并发关闭返回 `unavailable/binding_closing`。强制关闭后等待原生进程退出时，其他订阅者仍可读历史，但新写入被拒。因其他原因（普通关闭、空闲回收、删除、故障）等待进程退出时，发给该会话的请求在进程退出后按顺序应答；最多等待 32 个请求（参数合计 16 MiB），超出的返回 `unavailable/binding_closing`。其他会话的请求不受延迟。某个请求等待 daemon 读取会话索引时，以及会话正忙、尚未处理已收到的请求时，适用同样的上限，发给该会话的超出部分返回 `busy`。写者清理失败返回 `unavailable/cleanup_pending` 并保持写入屏障。未能确认结果的在途发送保留不确定状态，不会自动重发。
- 断线**不等于退订**。运行中的会话会等待空闲时限。重连后[重新协商能力](#能力协商)。
- `session.closed` 表示句柄已失效（例如会话被删除）。后续请求若返回 `not_found`，丢弃旧句柄。
- `daemon.shutdown` 请求关闭整个 daemon，影响所有客户端。仅在用户明确要求停服时调用。

**恢复界面：** 若会话仍在，协商成功且有 `logicalId` 时按该 ID [重开](#列表与重开)。只有兼容的纯 Pi 文件会话才回退到 `file`。重新订阅并替换本地快照。按原操作 ID 查询未决回执，不重放输入。

<a id="7-worker-任务会话"></a>

### 7. 子会话记录

`session.workerTranscript` 保留历史名称，但已是通用方法：只读取已启用插件为 Pi 工具[声明为子会话](tool-views.zh-CN.md#只读子会话)的行。Mogu 没有为任何工具内置读取器。没有这类声明时（例如 [Worker 示例](tool-views.zh-CN.md#试用-workerlua)未启用），Pi `worker` 任务无法读取，请求返回 `not_found`。内置 `@host` 模板和 Codex 的行都不提供记录入口。此方法不要求打开视图开关。

使用父工具项的 `toolId` 加 `transcript.task`（旧版用 `row.open.task`；不要用列表位置或从展示文本解析 ID），或使用记录 `id`（UUID）。两者只能选一种，混用返回 `bad_request`。任务、编号和记录描述符（`{"version":1,"id":"<uuid>"}`）在 `details` 中的位置由声明决定，而非本协议；Pi Worker 的这些字段由其扩展定义，并由 [worker.lua](../examples/plugins/worker.lua) 读取。`session.workerTranscript` 以普通显示项返回该任务自己的会话，与会话记录相同的 `view.Item`（任务从 fork 继承的历史不包含在内）。路由客户端须已订阅当前纯 Pi 写者，并回传快照的 `bindingEpoch`（仅首代可省略）。首轮中，已保留逻辑 ID 的 Pi 草稿在发布前仅允许创建连接读取；daemon 还要核对启动时的文件身份和本代实时授权。其他连接此时收到 `unavailable` / `identity_pending`。读取本身不会发布草稿。选择下轮模型不改变读取目标；混合历史、过期代次及未经本代活动工具上报的记录不能借其他桥读取：

```jsonl
{"id":10,"method":"session.workerTranscript","params":{"session":"X5ND…","id":"<uuid>"}}
{"id":11,"method":"session.workerTranscript","params":{"session":"X5ND…","toolId":"call_1","task":0,"revision":42}}
```

结果包含 `id`、`revision`、`items`（为空时省略）、`omitted`（为使单次回复不超过约 8 MiB 而省略的开头项数）、`model`（任务模型，如 `provider/id`）、`busy`（任务仍在产生记录）、`ended`（不会再有新记录）、`status`（提供方报告的记录终止状态），以及 `incomplete`、`reason`、`error`（见下文）。

- **消息布局。** 记录中的 `user` 和 `assistant` 项可带有已启用插件生成的 `item.display.detail` 块。展示时保留可展开的原始 `item.text`；没有布局或不支持时直接显示原文。布局不替换原文。
- **轮询**。`ended` 为 `false` 时，用上次的 `revision` 再次请求（例如每 500 ms）。没有变化时只回复 `{"id","revision","unchanged":true}` 以及当前的 `busy` 与 `ended`。`revision` 在同一次 daemon 运行内唯一。所有客户端共享同一份读取，每条记录每秒最多读约四次；已结束的记录不再重复读取。
- **临时读取失败。** 收到 `incomplete:true`、`reason:"failed"` 且 `ended:false` 时，保留已有内容并继续轮询。daemon 约两秒后从上次验证成功的位置重试。若客户端本地等待超时，可在相同绑定下重试这次只读请求。
- **只限本会话的记录**。daemon 从当前顶层 Pi 工具项及其生效的声明解析任务与记录，不接受客户端指定方法或路径。每次读取都要求运行中的 Pi 曾在实时更新中为该工具和该声明上报这条记录，仅凭历史不能授权。授权与声明的方法和工具名绑定，换成其他读取器或复用工具 ID 都不能沿用；重载声明会使游标从头开始。未知或未声明的记录返回 `not_found`。daemon 通过运行中 Pi 的[扩展桥](#子会话桥-v1)以声明的方法读取，不直接读磁盘。
- **不会启动 agent**。没有运行中的 agent 时请求失败；agent 停止后，之前读取的记录也会被丢弃。
- **不完整的记录**。`incomplete:true` 表示记录结束时没有完整的终止记录、任务结束却没有终止记录，或已有内容后读取失败。只有最后一种情况会设置 `reason`（下表之一）；`error` 是后端未翻译的详情（如有）。

失败时错误码为 `unavailable`，错误对象中带机器可读的 `reason`，例如 `{"code":"unavailable","message":"…","reason":"missing"}`。请根据 `reason` 用自己的语言说明原因；`message` 是未翻译的详情：

| `reason` | 含义 |
| --- | --- |
| `not_live` | 会话没有运行中的 agent，未启动任何进程 |
| `unsupported` | agent 缺少扩展桥或所请求的记录读取能力 |
| `not_recorded` | 该任务没有保存记录（仅在用 `toolId` 与 `task` 指定时出现） |
| `missing` | 记录不存在或已被清理 |
| `denied` | agent 无权读取该记录 |
| `invalid` | 描述符、回复或记录格式无效 |
| `failed` | 读取失败或超时；约 2 秒后再请求会重试 |

#### 子会话桥 v1

供 Pi 扩展作者使用，**不是**新的 WebSocket 方法。[Lua 声明](tool-views.zh-CN.md#只读子会话)指定固定方法，须匹配 `^[a-z][a-z0-9_]*\.transcript$`（最多 128 字节）。只有运行中的 Pi 能提供服务。沿用 [Pi 扩展命令和按 ID 关联的 notify 应答](#会话扩展视图)，例如：

```text
/pi-ui-rpc {"id":"goui-ext-43","method":"audit.transcript","params":{"descriptor":{"version":1,"id":"457fa3eb-c96e-4a15-897b-23f68c0951cc"}}}
pi-ui:rpc:v1:{"id":"goui-ext-43","result":{"cursor":"793dc569-1969-46e3-b586-c727fddcf316","reset":true,"records":[{"type":"worker_transcript_header","cwd":"/repo","entries":[]}],"more":false,"partial":false}}
```

- daemon 从符合条件的父工具行提取 `params.descriptor`：`version:1`、UUID 格式的 `id`、可选布尔值 `incomplete` 和字符串 `error`，不转发额外字段。提供方也应校验记录归属。首次不传 `params.cursor`，后续传上次结果中的不透明游标 `cursor`（UUID 格式，即使空批次也须返回）。ID 和游标都不是路径或偏移量。切换读取器、父调用、写者或替换声明时不能复用游标。
- 按序返回 `records`，每项有非空 `type`。以 `worker_transcript_header` 开头（`cwd` 和作为继承上下文的 Pi 历史 `entries`），随后是普通 Pi 事件，最后是 `{"type":"worker_transcript_end","status":"completed","complete":true}`（可带 `error`）。`worker_` 前缀是 v1 的历史名称，适用于所有声明的读取器。`reset:true` 表示替换回放，替换后的首个非空批次必须以头记录开始。`more:true` 表示已有下一批可读，`partial:true` 表示末尾有一条未写完的记录，不发送记录片段。停止时有残缺尾部、描述符标记不完整、结束记录报错或不完整、任务不再活跃且宽限期后仍无结束记录，都可能显示为不完整会话。
- 出错时用 `error:{"code":"transcript-not-found","message":"…"}` 代替 `result`。桥错误码 `unavailable`、`transcript-not-found`、`transcript-permission`、`invalid-transcript` 分别映射为 `unsupported`、`missing`、`denied`、`invalid`，其他读取失败映射为 `failed`。失败批次不推进已验证的游标。当前 daemon 单次读取超时 15 秒，任务结束宽限期 3 秒，每会话最多缓存 16 份记录（空闲 5 分钟清理）。

### 8. 从某一轮分叉

**Codex**：须协商启用 `logicalSessionsV1` 和 `modelRoutesV1`，并显式传入 `allowLogical: true` 表示接受以 `logicalId` 标识的结果。`entry` 传转录中用户消息的完整条目 ID，不是原生轮次 ID：

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"<user-item-id>","allowLogical":true}}
```

daemon 使用 `thread/fork` 和 `lastTurnId` 保留截至所选已完成原生轮次结束的全部历史。需要支持指定轮次的 Codex 版本，仅支持归属已核实的单一 Codex 历史，不支持混合历史。结果包含 `nativeId`、`name`、`cwd`、`turn`，`file`、`parentFile` 为空字符串，另有新会话的 `logicalId` 和源会话的 `parentLogicalId`。核对父会话与请求来源一致后，以新的 `logicalId` 调用 `session.open` 冷打开，不传文件路径。历史列表按父子关系展示分支。

**Pi**：分叉需要首个 Pi 实例上的兼容文件会话。`session.fork` 把会话中截至某一轮结束的对话复制为一个新的会话文件，与 pi-goui 的“从此轮 fork”一致。用该轮的用户消息指定：`entry` 是该消息在转录中的条目 `id`（只给 `/` 之前的部分也可以）。

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

分叉包含当前分支截至该轮回复与工具结果的全部内容，在下一条用户消息之前结束。新文件写在源文件旁（权限 `0600`，不会覆盖已有文件），头部带 `parentSession`（源文件路径）与 `piGouiFork` 标记，命名为 `[n]<源会话名>`，`n` 在同一项目内递增。源会话不受影响：文件只读不写，除 `get_entries` 外不向它的 agent 发送任何命令，正在运行的一轮照常运行。不会启动 agent，也不返回句柄。结果为 `{"file","nativeId","name","cwd","parentFile","turn"}`（`turn` 从 1 计）；用 `session.open` 打开。所有连接还会收到 `sessions.changed`，`sessions.list` 中该分叉带 `parentFile`。

运行中的会话通过它的 agent 读取，因此后一轮还在流式输出时也能分叉之前的轮次。没有运行中 agent 的会话直接读取文件。没有可用原生写者的会话返回 `read_only`；不检测其他进程的写入。其他失败的错误码为 `unavailable` 并带 `reason`：

| `reason` | 含义 |
| --- | --- |
| `unsupported_fork` | 当前会话、客户端或后端不支持该分叉 |
| `delivery_unknown` | 可能已创建分支；请查看历史列表，不要自动重试 |
| `fork_busy_turn` | 该轮仍在运行（会话空闲后可以分叉最后一轮） |
| `fork_incomplete_reply` | 该轮回复没有完成：出错、被中止，或有工具调用没有结果 |
| `fork_changed` | 读取期间对话发生了变化，请重新选择 |
| `fork_no_turn` | `entry` 不是该会话的用户消息 |
| `fork_failed` | 读取源会话或创建分支失败，详情见 `message` |

## 其他订阅与数据

以下内容不需要会话：

- **Dashboard**。`dashboard.subscribe` 立即返回当前完整统计（`view.Dashboard`）；之后 `dashboard.changed` 事件只向已订阅的连接发送完整替换。`dashboard.unsubscribe` 停止推送。两者均可重复调用，按连接生效。`revision` 只在同一 daemon 生命周期内可比较，重连后请重新订阅。若 daemon 声明 `pluginsV1`，可用 `{"passive":true}` 被动订阅：不会发起或维持历史扫描，但收到同样的快照与事件（含 `pluginCards` 和 `pluginMeters`）。不显示历史组件，或普通订阅返回 `unavailable/no_pi_history` 时使用；没有历史来源时被动订阅仍成功，并置 `failed`。再次订阅即切换模式。不带参数（或无 `pluginsV1`）时行为不变。不要向旧 daemon 发送 `passive`：它们会忽略该参数并照常扫描。
  活动热力图覆盖含本周在内的最近 36 周。`window.counts` 包含 252 个每日计数，起点 `window.start` 是 daemon 本地日期的周一，`todayIndex` 是今天在该数组中的下标。显示最近 N 周时，若有 `window.stats.byWeeks[N-1]`，直接取该项的去重会话数与项目数，不要累加。

### 插件命令与 Dashboard 卡片（`pluginsV1`）

daemon 在 `daemon.info.features` 中声明 `pluginsV1`，无需调用 `client.enableFeatures`。

**读取命令和宿主绑定。** `daemon.info.pluginCommands` 列出完整命令名（`pluginId.command`）。声明 `pluginBlocksV1` 时，`daemon.info.pluginBindings` 将宿主语义 ID 映射到 `proto.PluginBinding`。字段省略即为空。任一项变化，哪怕只是更换不透明 ID，`plugins.commandsChanged` 都向所有连接发送**两者的完整替换**。按顺序应用 `daemon.info` 应答之后收到的事件。用 `plugins.commandsChanged.bindings` 整体替换映射，省略 `bindings` 即清空；`{"commands":[]}` 清空两者。事件数据不是裸数组。

```json
{"event":"plugins.commandsChanged","data":{"commands":["context.context"],"bindings":{"header.ctx_stat":{"command":"context.context","id":"opaque-generation"}}}}
```

**执行命令。** 斜杠命令要省略 `binding`，不能传 `null` 或 `""`。调用 `plugins.run` 时传入完整 `name` 和可选的纯文本 `args`。只有发起者收到结果。将 `notify` 显示为提示，将 `editor` 作为未发送草稿，不得自动提交或当作命令执行。超时、出错或断线可能导致结果不明，不要自动重发。

**在客户端解析斜杠命令。** 插件 ID 须匹配 `[a-z][a-zA-Z0-9_-]{0,31}`，命令局部名须匹配 `[\p{L}\p{N}_-]{1,32}`，两者均区分大小写（例如 `notes.记录` 合法）。线上始终使用完整名 `id.name`。官方客户端接受短名写法 `/name [args]`，也可用 `/id.name [args]` 指定插件。

- 优先级依次为客户端内置命令、插件命令、Pi 命令。
- 多个插件注册同一短名时，保留草稿，不发送，并提示改用 `/id.name`。
- 重载移除的命令名只在当前连接内继续保留。重连后，未知斜杠命令可能照旧交给 Pi。旧写法 `/plugin:id.name` 必须始终拦截，即使命令未知或 daemon 较旧，也不能将其参数作为提示词发送。

**发现组件。** `daemon.info.pluginWidgets` 列出运行中插件注册的组件，以及采集可用且开启时的内置 `quota` 仪表，即使暂无可见数据也会列出。类型见 `proto.PluginWidget`。用 `(kind, id)` 标识每一项。首页卡片 `card` 和侧栏项 `sidebar` 都使用 `插件ID.名称`，首页仪表 `meter` 使用 `quota`（旧 daemon 也可使用插件 ID）。忽略未知类型，标题按普通文本净化。此列表仅含注册信息，不含卡片内容、指标或操作。旧 daemon 省略此字段时，可从当前快照发现有内容的组件。

**渲染 Dashboard 卡片。** 两类卡片的内容都只经 Dashboard 订阅下发。客户端可分别保存每张卡片的顺序和显隐偏好。

- `view.Dashboard.pluginCards` 和侧栏条目共用 [`view.PluginCard`](../internal/view/dashboard.go)，都带有 `id`、`title` 和兼容文本 `text`。声明 `pluginBlocksV1` 时，用有效的 `blocks` **替代**兼容文本。不支持或校验失败时只显示纯文本，不提供操作。块卡片不再填充旧版顶层 `actions`。内容为空时，该卡片从快照中消失。
- `view.Dashboard.pluginMeters` 是独立于历史的仪表卡，省略即不显示。宿主仍在此发布原生 `quota` 卡，旧 daemon 可在其后按 `id` 排序追加插件仪表。新插件在普通卡片中使用 `meter` 块。每张卡最多 64 项指标；`variant` 默认 `bars`，也可用不画进度条的 `compact`；`popover` 默认 `none`。指标与可选的 `details` 格式见下文侧栏底栏，数据不共用。空指标列表隐藏整张卡，即使有详情。

**共用块。** 卡片和[命令视图](#插件命令面板)与工具卡片共用 [`DisplayBlock` 和 `DisplayRow`](../internal/view/tool_display.go)，不下发模板。文本块用 `spans` 或纯文本 `text`。`section`、`list` 可嵌套块。`meter` 的 `percent` 为 0–100（保留零值），`resetAt` 用 Unix 毫秒。`table` 的同名字段是矩形字符串矩阵，侧栏不使用表格。只有容器可用 `tabs`。标签切换和折叠在本地完成；跨快照保留状态用稳定的 `key`，不用位置。

**可选的行内样式。** 旧版卡片（含侧栏正文）、操作行和面板的 `heading`、`text`、`meter` 块可用 `spans` 修饰 `text`；两处仪表的详情行只能修饰 `value`。原纯文本始终保留，旧客户端可忽略样式。标题、按钮标签、表格单元格和数值不变；样式不能创建操作或改变 `checked` 的语义。

例如 `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`。只接受 1–64 个非空文本片段，顺序拼接必须恰好等于净化后的原文，否则按原文显示。布尔样式限 `bold`、`italic`、`strike`、`underline`、`code`，可选 `tone` 限 `default`、`muted`、`accent`、`success`、`warning`、`danger`。仅 daemon 解析 Lua 显式提供的行内 `markdown`；客户端将文本视为不可信的字面量，不解析 Markdown、HTML、CSS 或 ANSI 控制序列。样式和仪表展示选项不新增能力标记或 RPC。

### 插件命令面板

daemon 声明 `pluginBlocksV1` 时，能显示原生视图的客户端在每次 `plugins.run` 或 `plugins.act` 中传 `blocks:true`。声明 `pluginBlocksV1` 或旧版 `pluginPanelsV1` 时，从已订阅会话发起 `plugins.run` 还可同时传入 `session` 和当前显示的 `bindingEpoch`（即使为零也要传）。在草稿页或两项能力均未声明时省略两者。`plugins.act` 不传这两个字段。

**宿主入口。** 用户点击 `header.ctx_stat` 时，核对当前绑定仍指向已公布的命令。将 `command` 原样用作 `name`，把不透明的 `id` 作为 `binding` 传回，不带参数。不要写死插件名。daemon 在读取快照前和执行前分别核对归属。`binding` 为空字符串或 `null` 返回 `bad_request`，ID 过期或命令不匹配返回 `backend`。绑定缺失、变化或被拒绝时保留原生上下文展示，不得去掉绑定重试或悄悄改用新的提供方。以上面的事件为例：

```json
{"id":23,"method":"plugins.run","params":{"name":"context.context","binding":"opaque-generation","blocks":true,"session":"s1","bindingEpoch":0}}
```

**一次性结果。** 两个方法都只向发起者返回 `proto.PluginRunResult`。传 `blocks:true` 时，可选的 `open` 是 [`view.PluginView`](../internal/view/tool_display.go)，包含 `container`（`modal` 或 `inspector`）、`title` 和 `blocks`。命令或操作返回的视图只读，JSON 编码后最多 256 KiB。不传该标记则由 daemon 将纯文本展示内容追加到 `notify`。容器不注册操作，也不进入会话或订阅状态。

仅在发起调用的视图仍是当前视图时展示结果。浏览、选择、滚动均在本地完成。忽略不支持的视图，保留 `notify` 和 `editor`。使用原生控件，不执行插件渲染代码。切换视图、绑定变化或断线后丢弃迟到的应答；不要为了重新打开视图而再次执行命令。

**旧版面板格式**（JSON 编码后最多 256 KiB）。daemon 仍声明 `pluginPanelsV1` 以保持兼容。只有这项旧版视图能力时，省略 `blocks` 和 `binding`；仅 `plugins.run` 可返回只读 `panel`，`plugins.act` 不返回。沿用上述本地导航和有效期规则：

- 面板有 `title` 和 1–8 个 `tabs`。每页有 `title`，可含摘要 `blocks`、列表 `items` 或两者，摘要在前。每页最多 200 个条目，每项有 `title`、可选的尾部标签 `value` 和详情块 `detail`。
- 每份摘要或详情最多 64 个块。字段由 `kind` 决定：`heading` 和 `text` 使用 `text`；`meter` 使用标签 `text` 和 0 到 1 的数值 `value`（默认 0）；`table` 使用每行列数相同的字符串二维数组 `rows`，1–64 行（含首行表头）、1–6 列。
- 按 UTF-8 计，每个标题或标签（含 `heading`）最多 256 字节，每段正文最多 8192 字节，每个单元格最多 1024 字节。

[可选快照](guide.zh-CN.md#命令面板与快照)是 Lua 命令的输入，不是客户端字段。客户端不能选择数据提供方或指定其参数。daemon 在提供数据前核对订阅、代次和历史读取权限。快照不可用时，命令仍可返回降级内容。

### 插件卡片操作（`pluginActionsV1`）

启用 `plugins.act` 前检查 `daemon.info.features` 中的 `pluginActionsV1`，无需协商。Dashboard 或侧栏块卡片的 `action` 是块或行的主操作，行上的 `actions` 是独立的次操作。即使只显示 `icon`，也用 `label` 作为无障碍名称。缺少 `checked` 表示不是清单行；`false` 才是未勾选。勾选状态和样式都不授予操作权限。不要把文本当作命令，或把工具卡片的目标发给 `plugins.act`。

**没有块的旧版卡片。** `actions` 非空且有效时，按顺序显示操作行，每行使用自己的净化文本及可选的 `spans`。其他情况使用原有 `text`。客户端不要执行脚本或把行内容当作斜杠命令。

`view.PluginAction` 未提供 `checked` 时显示独立按钮。值为 `false` 时显示未勾选的复选框，整行可点。值为 `true` 时保留任务原位，显示绿色勾号，任务文字变暗并加删除线。已完成行的复选框默认只读。可选的布尔字段 `canUncheck` 仅适用于复选框行。该字段为 `true` 时，点击已完成行可请求插件将任务恢复为未完成。侧栏只有一份清单时可以省略可见标题。

复选框行还可提供 `deleteActionId`，用于单独删除该行。仅在提供此不透明标识时显示独立的行尾删除按钮。该操作与 `canUncheck` 相互独立。用户点击删除按钮时，将 `deleteActionId` 作为 `plugins.act` 的 `actionId` 发送。点击复选框仍使用该行的 `id`。同一行的操作等待应答时，两个按钮都应禁用。旧客户端可忽略新增字段。

可选的 `view.PluginCard.checklist` 用于标识清单，包括空清单。为 `true` 时每个操作都必须提供布尔值 `checked`。首页标题前显示静态勾选图标，右侧显示已完成数和总数。没有操作行时显示 `0/0` 和兼容文本。仅统计当前快照中校验通过的清单。操作行不合法时只显示兼容文本，不显示操作或计数。旧客户端可忽略该字段。

**触发已发布的操作。** 只有用户明确点击时，才在提供卡片的连接上发送 `proto.PluginActParams`。侧栏工作区和对话可能位于不同主机。传入当前 `cardId`，将所选控件的不透明 ID 作为 `actionId`。仅在声明 `pluginBlocksV1` 时请求 `blocks`。本次调用不传 `binding`、命令名或参数。

```json
{"id":24,"method":"plugins.act","params":{"cardId":"todo.tasks","actionId":"opaque-action","blocks":true}}
```

daemon 在执行时根据已发布的快照解析命令或专用回调及其参数，对过期、不匹配或只读的目标返回 `backend`。回调名和参数不离开 daemon。未变化的控件可保留 ID；每次更新仍要整体替换卡片。条目消失、重载或重启后，不按行号、标签或旧 ID 恢复点击。等待应答期间防止重复触发，收到新快照后再更新勾选状态或计数。

返回 `proto.PluginRunResult`，仅对操作发起者生效。填入 `editor` 前须确认仍在原主机、原标签，输入框为空且未被编辑。禁止自动发送。断线、超时或失败时不要自动重试。共享变化仍通过 `dashboard.changed` 和 `plugins.sidebarChanged` 的原有范围分发，插件存储文件不通过协议暴露。

### 插件侧栏与底栏（`pluginsV1`）

**读取和渲染侧栏条目。** `daemon.info.pluginSidebar` 列出当前侧栏正文条目，复用 `view.PluginCard`（含 `blocks` 和兼容文本 `text`），按完整 `id`（`pluginId.name`）排序。省略即无条目。未声明卡片操作能力时条目只读。按其他后端文本一样净化，不渲染 HTML、Markdown 或终端控制符。条目名称不与 `pluginCards` 冲突，也无需 `dashboard.subscribe`。

**读取和渲染底栏。** `daemon.info.pluginFooter` 是可选的 `view.PluginFooter`，固定在侧栏底部，不是正文卡片。`variant` 默认 `compact`，`minimal` 只概括首项百分比和其余项数；`popover` 默认 `hover`。

- 单项指标为 `{"label","short"?,"percent","tone"?,"resetAt"?}`，底栏最多有 8 项。`percent` 的范围是 0–100，`tone` 为空、`"warning"` 或 `"danger"`。
- 底栏和每张 Dashboard 仪表卡各自随快照携带最多 64 行 `details`（`view.PluginFooterDetail`），只在自己的弹层中列于指标之后，不在主视图显示，也不从另一处补齐。每行有单行 `label`（≤128 字节）和 `value`（≤64 字节），可选的行级 `tone`、`resetAt` 与指标相同。只有详情时，若 `popover` 不是 `none`，底栏显示不带百分比的中性入口。
- 两处均支持 `popover`：`hover` 悬停预览，也可点击或点按固定；`click` 只在点击或点按时打开；`none` 无弹层。打开、固定、滚动和关闭均在本地完成，不调用插件或请求数据。
- 中文界面优先使用 `titleZh`。指标颜色只看 `tone`；缺少 `short` 时由 `label` 派生。`resetAt` 为 Unix 毫秒，按 daemon 时钟计算重置时间。
- 如果未提供底栏，此处不显示内容。daemon 内置的额度底栏与插件侧栏条目相互独立，不从插件中选择底栏。只有详情的底栏可以没有对应的 Dashboard `quota` 卡。两处各按收到的快照渲染，不回退到 `usage.plans`。

**整体替换条目和底栏。** `plugins.sidebarChanged` 向所有已认证连接发送完整状态，包括 `{"items":[...]}` 和可选的 `footer`。`{"items":[]}` 清空列表（不是裸数组），省略 `footer` 清空底栏。daemon 可合并快速发生的中间变化，但总会发送最终状态。在 `daemon.info` 应答之后收到事件，以事件为准，即使事件是在 `client.enableFeatures` 协商期间到达的。

两处内容均属于侧栏当前显示的工作区 daemon 主机，而不是当前对话所在的主机。旧客户端忽略插件侧栏相关字段和事件，旧 daemon 不发送它们。

### 插件设置（`pluginSettingsV1`）

daemon 在 `daemon.info.features` 中声明 `pluginSettingsV1`。无需调用 `client.enableFeatures`，也不改变 `pluginsV1`。

**列出插件。** `plugins.list`（无参数）返回按 `id` 排序的 `proto.PluginList`。列表包含 daemon 的 `plugins/` 目录中有安全源码的插件（每次最多读取 256 个目录项），以及所有已配置或正在运行的插件，即使源码缺失或超出扫描上限。旧插件 ID `quota`、`planUsage` 仅供迁移，不列出、不加载 Lua，`plugins.setEnabled` 也不接受（返回 `bad_request`）。列出插件时可在没有宿主 API 的隔离 VM 中求值受限的 Lua 声明，不执行 `onLoad` 或 `onUnload`，也不订阅额度或触发采集。

每项 `proto.PluginInfo` 包含 `id` 和以下设置及状态：

- 从应答中读取 `name`、`description`、`descriptionZh` 和 `version`。当前 daemon 使用插件返回的元数据，不读取旧版 `-- @name`、`-- @description`、`-- @descriptionZh` 或 `-- @version` 注释。名称缺失时用 ID，简介可为空。简体中文界面优先使用非空的 `descriptionZh`。展示文本一律按不可信内容处理，操作请求仍使用精确的 `id`。
- `enabled` 表示已列入 `mogud.json`，`active` 表示正在运行。`available` 表示源码安全且可读，不保证能成功加载。
- 可选的 `PluginInfo.toolViews` 列出运行中插件声明的 `driver:tool` 键，不含模板，也不保证选中。卡片、用量和记录分别按键取插件 ID 字典序第一名。覆盖卡片不会替换用量或记录声明。可选的 `PluginInfo.toolViewRPCs` 列出这些声明中去重后的子会话方法名，仅用于设置页展示，客户端不能指定调用方法。

**版本与重载能力。** 声明 `pluginReloadV1` 时，`proto.PluginInfo` 的可选字段 `version` 和 `activeVersion` 分别表示文件版本和运行版本，缺失表示未知。即使版本号一致，也应通过 `sourceChanged` 和 `configChanged` 判断变化。配置不可读时后者也为真。最近一次加载失败可设置 `loadError` 为 `source`、`config`、`compile`、`setup` 或 `load`。`setup` 仍是初始化（`onLoad`）失败的协议代码。运行中的插件保留加载时的展示信息，直到成功替换。协议不返回指纹、私有配置或原始 Lua 报错。

**重载单个插件。** 仅当声明 `pluginReloadV1` 时，才可用 `plugins.reload` 发送 `{"id":"todo"}`（`proto.PluginReloadParams`）。ID 必须已在 daemon 配置中启用。操作只替换该插件的 VM，对所有客户端生效，不改写启用列表，其他插件继续运行。成功返回 `proto.PluginList`。替换失败时保留已有 VM。失败或收到 `plugins.changed` 后重新读取 `plugins.list`。操作结果未知时禁止自动重试。连接旧版 daemon 时隐藏单独重载入口。

**启用或停用插件。** `plugins.setEnabled`（如 `{"id":"todo","enabled":true}`）设置目标状态，不是切换，`enabled` 必填。设置对所有客户端生效，不会安装缺失的源码，也不接受路径、源码或其他配置。daemon 更新自己 `mogud.json` 的 `plugins` 列表（也可能将旧额度偏好迁移到 `planUsage`）；随后只启动或停止该插件，其他 VM 继续运行。应答为更新后的 `PluginList`。

**刷新列表与恢复。** 插件变更、重载或内置额度总开关改变后，所有已认证连接都可能收到 `plugins.changed`。若客户端正在显示插件列表，应重新获取 `plugins.list`。事件带有 `widgets` 数组时，用它整份替换 `daemon.info.pluginWidgets`，`[]` 清空注册信息。没有该字段（包括旧版 `{}`）时保持原值。修改结果不明时，重新获取列表，不要自动重发。

### 套餐额度设置

每次连接都从 `daemon.info.features` 检查 `usageSettingsV1`，不要把它发给 `client.enableFeatures`。这些 RPC 管理整个 daemon 各后端实例的套餐额度，使用 daemon 主机的登录账号，不是会话或插件命令。偏好对所有客户端生效。三个方法都不会订阅或退订本连接的 `usage.changed`。

- `usage.settings`（无参数）读取当前设置，不请求刷新额度。
- `usage.setEnabled` 传 `{"enabled":true}` 开启内置额度采集与展示，传 `{"enabled":false}` 关闭。各来源的偏好保留。
- `usage.setSource` 例如传 `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`，只改这一项，总开关关闭时也能设置。两个写方法都持久化目标状态，而非翻转。

三者均返回完整的 `proto.UsageSettings`：`available` 表示能否修改设置，`enabled` 是已保存的总开关，`sources` 是数组（可为空）。声明能力不保证可用或已有最新数据。`available:false` 时只读展示已保存的偏好。尤其是 `--no-plan-usage` 会停止所有额度读取（包括直接订阅的轮询），`sources` 和 `usage.plans` 返回的 `plans` 均为空数组，但不重置偏好。状态不安全或不一致也可能导致无法写入。

#### 配置额度来源

每个 `proto.UsageSource` 含 `instanceId`、`provider`、`item`、仅供显示的 `label` 和独立的 `enabled`（默认开启）。原样回传当前列表中的三元组，不按标签匹配或自行构造条目。目录只列实际上报过的项，不按提供方预填。停止轮询时仍可列出此前发现的项。读取失败会清空实时值但保留目录；成功上报会替换该组全部条目，包括用空列表清空。

daemon 按 `(instanceId, provider)` 分组轮询。例如，Pi 与原生 Codex 的 `openai-codex` 分属不同组，同一 Pi 实例的 Claude 和 Fable 则共用 `anthropic` 组。内置采集开启且可用时，若组内尚无已知项就请求该组以发现来源，有已知项时只要任一项开启就继续请求。关闭单项只从内置底栏和 Dashboard 过滤该项，不改变上游响应。关闭组内全部已知项后，内置采集不再请求该组。直接订阅 `usage.plans` 会独立请求**所有组**，不受这些过滤条件影响。渲染 Dashboard 和侧栏均不需要直接订阅。

**校验与恢复。** 严格按示例传字段，`enabled` 必须是布尔值。字段缺失、重复、多余、大小写或类型错误，以及未知来源三元组都返回 `bad_request`。`instanceId` 和 `provider` 匹配 `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`，`item` 匹配 `[A-Za-z0-9._-]{1,96}`。daemon 禁用采集时写入可返回 `unavailable`，保存失败返回 `backend`。来源校验在前，未列出的三元组仍返回 `bad_request`。每个连接最多有八个待处理的额度设置请求，超出返回 `busy`。结果不明时重新读取，不重放写请求。

**刷新。** 偏好或来源目录变化时，daemon 向所有已认证连接（含调用方）发送 `{"event":"usage.settingsChanged","data":{}}`，无需订阅。写入相同状态不会触发此事件。若正在展示设置，重新读取 `usage.settings`；事件不含设置或额度读数。不要依赖 `plugins.changed` 感知来源变化。

**兼容。** 旧 daemon 可能通过 `pluginSettingsV1` 提供 `PluginInfo.usage` 和 `PluginList.usageSources`，当前 `plugins.list` 均省略。旧方法 `plugins.setUsageSource` 在 `usage.setSource` 的参数上**必须额外传入** `"id":"quota"`（其他 ID 返回 `bad_request`）。它修改同一偏好，但返回 `PluginList` 而非 `UsageSettings`，其中可选的 `usageSources` 在每个来源上增加 `id:"quota"`。若已声明新能力，优先使用新方法。

### 助手回复中的文件预览（`filePreviewV1`）

仅当 `daemon.info.features` 声明 `filePreviewV1`（Unix）时才显示预览入口，用户点击后才调用 `fs.preview`。此能力无需 `client.enableFeatures`。传入本连接已订阅的会话、当前显示的 `bindingEpoch`（**即使为 0 也必传**）和路径。daemon 在回复前再次核验权限、订阅、工作目录和绑定。不能指定草稿工作目录，也不会启动写者。

- 可用相对于会话工作目录的路径或其内的绝对路径（最多 4096 字节）。只允许属于 daemon 运行用户且硬链接数为 1 的普通文件。整条路径（含工作目录）不得含 `..`、隐藏路径分量或符号链接；排除状态目录、agent 目录和已启用的后端根目录。
- 扩展名须与内容相符。PNG、JPEG、GIF、WebP 最多 8 MiB，单边最多 16,384 像素，总计最多 16,777,216 像素。UTF-8 编码的 HTML、SVG 最多 1 MiB。返回的是不可信的 Base64 编码文件内容，不是 URL。客户端不得直接访问 daemon 主机文件系统。Web 仅将 SVG 作为图片显示，在隔离环境中展示净化后的 HTML，不执行脚本、不联网、不加载关联的本地文件。
- 参数格式错误或缺失返回 `bad_request`；文件不存在、路径或权限受限、订阅或绑定失效统一返回 `not_found`。预览并发已满返回 `busy`。`unavailable` 的 `reason` 为 `too_large`（超过字节上限）或 `unsupported`（包括内容或图片尺寸不合要求）。

### 其他功能与兼容性

- **旧版计划位置（`pluginsV1`）**。`daemon.info.planPlacement` 与面向所有连接的 `plugins.planChanged`（`{"placement":"..."}`，整体替换）只适用于旧版 `SessionMeta.plan`。仍显示该字段的客户端把 `"floating"` 和 `"sidebar"` 都视为启用，其他值或缺失视为隐藏；官方客户端已不再显示。当前 daemon 不发布插件计划位置，也不从历史生成 `plan`，旧客户端会忽略[会话扩展视图](#会话扩展视图)。
- **重载**。`daemon.reload` 不带参数：daemon 重读自己的 `mogud.json` 和已启用插件的源码，只应用 `plugins` 列表（含已启用插件的私有配置，即共享的 `plugins/config.json`）、`planUsage` 与 `handoff.maxBytes`。调用方不能指定路径、源码或配置。结果（`proto.ReloadResult`）列出当前运行的插件 ID（含保留旧版本的插件），并为每个加载失败的插件给出一条脱敏说明。`mogud.json` 无效时返回 `backend` 且不做任何改动；已有重载进行中时返回 `busy`；旧 daemon 返回 `unknown_method`。重载影响所有客户端（插件状态清空，随后照常发送 `plugins.*` 事件），客户端不应自动重试。本机 `SIGHUP` 效果相同。
- **套餐额度**。`usage.plans` 返回所有后端实例的缓存额度（初始可能为空），并以幂等方式订阅本连接；之后的变化以整体替换的 `usage.changed` 只发给订阅者，直到 `usage.unsubscribe`（无参数）或断开连接。直接订阅独立于[套餐额度设置](#套餐额度设置)，不按已保存的开关过滤。没有直接订阅者时，只有内置采集会维持组的轮询。官方客户端不订阅。每条额度（`view.PlanQuota`）标明 `instanceId` 和 `provider`，并可带 `item`：该额度在其 provider 内的稳定键；不含凭据、用户名或账号标识。每个上报的窗口和每项点数余额都是独立条目，有各自的 `item`，不合并。可选的 `windowMinutes` 为后端报告的窗口长度（一周为 10080），未知时缺省；`credits` / `unlimitedCredits` 描述点数余额。
- **账号**。`accounts.list`、`accounts.unsubscribe` 与 `accounts.changed` 用法相同。条目是按实例和提供方的公开登录元数据：`driver`、`type`（`oauth` 或 `api_key`）及可选 `username`。用户名或邮箱对所有订阅的客户端可见；密钥、令牌、账号 ID 和文件路径从不发送。
- **Pi Fastmode** 使用 `fast.get`、`fast.set` 和 `fast.changed`。原生 Codex 的[速度选项](#路由提交)随本轮提交。
- **daemon 主机辅助功能**还包括 `models.preview` 和 `fs.dirs`（目录补全）。
- **Git 工作区**使用 `fs.git` 按目录查询，不需要会话。默认只返回轻量状态。请求 `withLines:true` 可获得 Dashboard 统计，同一目录的查询可共享两秒内的缓存。状态列表被截断时（`truncated:true`），改动文件数只是下限。仅当 `linesKnown:true` 时，才可把省略的增删行数按零处理。行数合计已暂存和未暂存的文本差异，排除未跟踪文件和子模块。
- **文件补全**使用 `fs.files`。传入 `session` 使用会话工作目录，草稿将其留空并指定 `cwd`。查询不会启动 Pi。路径相对于搜索根目录，目录名以 `/` 结尾。默认按路径子串匹配，忽略大小写。请求并收到 `fuzzy:true` 时按有序子序列匹配，忽略大小写，文件名优先。未回显时仍按子串匹配处理。
  当前 daemon 最多检查 20,000 个条目。非空模糊查询先排序再截取，空查询保留遍历顺序。`limit` 非正或省略时返回最多 80 项，正数上限为 2,000。结果达到上限时，继续输入应重新查询。工作目录本身可以是符号链接，遍历时不进入其内部的符号链接。同一连接、同一根目录的并发非空模糊查询可共用一次遍历。过载时可能返回 `busy`。客户端只应显示对应标签最新输入的结果。
- **项目与历史**。`projects.add`、`projects.use`、`projects.rename`、`projects.pin`、`projects.delete`、`sessions.rename`、`sessions.delete`。

客户端用不到的可以全部忽略。只想发送消息的脚本完全可以跳过这些。

## 错误

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `bad_request` | 参数无效 | 修正请求 |
| `conflict` | 历史修订号已过期，或操作 ID 与既有请求冲突 | 丢弃过期页并重新同步。操作冲突时先按原 ID 查询回执 |
| `unknown_method` | daemon 不认识该方法 | 视为该功能不可用（例如较旧的 daemon） |
| `not_found` | 句柄、对话框或文件不存在 | 若是会话句柄：协商成功且有 `logicalId` 时按该 ID 重开；只有兼容的纯 Pi 文件会话才回退到 `file` |
| `busy` | 会话或操作正忙 | 等待空闲。只有方法支持且用户确认时才可用 `force`，按 `logicalId` 删除时不能用它绕过安全检查 |
| `read_only` | 当前没有可用写者（原生写者不可用或忙碌、历史缺口）。不检测其他进程的写入 | 以只读方式展示 |
| `backend` | agent 拒绝了命令或执行失败 | 展示错误信息 |
| `unknown` | **结果未知**（超时、agent 退出） | **绝不自动重试**：操作可能已经生效，交给用户决定 |
| `internal` | daemon 内部错误 | 请报告问题 |
| `shutting_down` | daemon 正在退出 | 稍后重连 |
| `unavailable` | 无法提供请求的数据；错误对象中可选的 `reason` 说明原因（见 [子会话记录](#7-子会话记录) 与 [从某一轮分叉](#8-从某一轮分叉)） | 根据 `reason` 说明原因，不要当作操作失败 |

## 兼容性

协议是面向第三方客户端的公开契约：

- **只增不改**。新的方法、事件和字段都以向后兼容的方式加入。同一协议版本内，已有的名称和含义不会改变。
- **忽略不认识的内容**。客户端必须忽略未知字段和未知事件。正因如此，daemon 新增功能时不会破坏你的客户端。
- **可选字段可能缺失**。许多字段为空时会被省略，请把缺失的字段当作零值处理。
- **不兼容变更才升版本**。只有那时 `proto.Version`（以及 `daemon.info` 中的 `protocol`）才会改变。

## 客户端负责什么

- **展示状态归你**：打开了哪些会话标签、尚未发送的草稿、滚动位置、布局、主题等偏好。daemon 不记录这些。
- **其余一切都通过协议从 daemon 获取**。客户端不读 daemon 主机上的文件，也不启动 agent。它可以运行在另一台机器上，官方客户端也是这样工作的。
- **设备凭据权限很大**。持有凭据的人可以让 daemon 以 daemon 用户的身份运行 agent 及其工具（读写文件、执行命令）。请像保管密码一样保管它，不要写进日志，也不要放进会被记录的 URL。Dashboard 订阅者还能看到 daemon 主机上所有项目的聚合统计。
- **没有内置 TLS，但 WebSocket 已加密**。daemon 监听回环地址，也可选择监听私网 IPv4 字面地址；所有 TCP WebSocket 都使用[加密传输](#传输加密)。跨公网时请使用可信 TLS 反向代理（`wss://`）或 SSH 隧道，并为客户端配对。
