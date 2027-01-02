# Mogu 协议 / Protocol (v17)

## 简体中文

[English](#english) · [文档](../README.md#文档) · [架构](architecture.md) · [协议索引](#协议索引)

`mogu`（TUI）、Web 与第三方客户端共用同一公开 WebSocket JSON RPC v17 协议连接 `mogud`，无私有通道。实现客户端只需 WebSocket 库、JSON 解析器及（走 TCP 时）[传输加密](#传输加密)，不依赖 Go 或本仓库代码。

**阅读顺序：**

1. **接入：** [连接](#连接)与[传输加密](#传输加密)（TCP `auth: 3` 独立于协议版本）→ [消息](#消息) → [版本检查](#版本检查)（v17 无需[能力协商](#能力协商)，版本不符在握手拒绝）。
2. **主流程：** [1. 发现](#1-发现) → [2. 获取会话句柄](#2-获取会话句柄) → [3. 订阅并跟随](#3-订阅并跟随) → [4. 操作](#4-操作) / [路由提交](#路由提交) → [5. 回答对话框](#5-回答对话框) → [6. 离开](#6-离开) / [7. 从某一轮分叉](#7-从某一轮分叉)。
3. **写前必读：** [路由提交](#路由提交)与[错误](#错误)——任何写操作结果不明时都**严禁自动重发**；提交丢失应答须按原 `operationId` 查回执。
4. **按需查阅：** 扩展能力见[其他订阅与数据](#其他订阅与数据)，方法/事件/错误码查[协议索引](#协议索引)，可运行代码见[完整示例](#完整示例)。

权威线缆类型与补丁算法见 [proto.go](../internal/proto/proto.go)、[routes.go](../internal/proto/routes.go)、[pairing.go](../internal/proto/pairing.go)、[view.go](../internal/view/view.go) 及 [Snapshot.Apply](../internal/proto/apply.go)。

### 连接

| 端点 | 认证 | 用途 |
| --- | --- | --- |
| `GET /ws` | 在加密通道内证明设备或内嵌 Web 凭据 | 协议主通道（每客户端一条连接） |
| `GET /pair` | 用一次性邀请码建立 Noise 通道 | 配对获取设备凭据 |
| `GET /healthz` | 无 | 存活与版本检查：`{"ok":true,"protocol":17,"auth":3}` |
| `GET /` | 无 | 内嵌 Web 界面（构建时可选） |
| `POST /web/local` | 允许免配对监听地址上的同源请求 | 获取内嵌 Web 临时凭据 |

**监听与接入约束：**

- daemon 默认监听 `127.0.0.1:8765` 及可用时的 `[::1]:8765`，可通过 `mogud --listen`（逗号分隔）额外监听私网 IPv4 字面地址。跨机连接使用可信 TLS 反向代理（`wss://`）、SSH 隧道连回环 `ws://`，或在私网直连私网 IPv4 `ws://`。
- TCP 的 `/ws` 与 `/pair` 始终走[传输加密](#传输加密)（明文 `ws://` 也不例外；TLS 或 SSH 仅作外层）。禁止对公网地址或主机名用明文 `ws://`，禁止跟随重定向。
- TCP 从不接受私有 token。升级请求带 `Authorization` 头、URL 查询参数或错误子协议一律返回 HTTP `401`。撤销设备会关闭其现有连接。握手完成后才发送 JSON。

**设备配对**（类型见 [pairing.go](../internal/proto/pairing.go)）：

1. 在主机运行 `mogud --pair` 或 `mogud pair open`，生成 43 字符一次性邀请码（`PIN:`），最长有效 2 分钟。
2. 打开 `GET /pair`（将路径末段 `ws` 改为 `pair`），完成[配对握手](#配对握手)后发送加密消息：`{"version":3,"invite":"<PIN>","label":"<设备名称>"}`。
3. 收到 `{"version":3,"state":"pending","check":"123456","expiresAt":<毫秒>}` 后显示校验码，与主机核对一致后在主机批准。
4. **仅在同一连接先收到 `pending` 后**，才接受 `{"version":3,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}`，并凭此凭据连接 `/ws`。

PIN 错误、尝试耗尽、取消、过期或断线均返回 `{"version":3,"state":"failed"}` 或直接关闭，不附原因。

**地址与凭据来源：**

| 客户端类型 | 地址与凭据规则 |
| --- | --- |
| 远程 / 独立 Web | 配对获取凭据、用户提供地址；建议沿用官方环境变量 `MOGU_URL` 和 `MOGU_TOKEN`（见[配对与远程访问](configuration.md#配对与远程访问)）。 |
| 内嵌 Web 链接 | `http(s)://host[:port]/#pin=…` 按页面来源推导 `ws(s)://host[:port]/ws`，连接前移除片段；显式 `#daemon=…&pin=…` 优先，无效地址不得回退。 |
| 内嵌 Web 免配对 | `POST /web/local`（无查询参数，纯文本，`no-store`）。发放与 `/ws` 须同监听、同端口且精确匹配 HTTP `Origin`：回环（`localWebAutoConnect` 默认开启）要求回环对端及监听 IP 或 `localhost`；私网须显式配置 `trust@` 且主机为私网 IPv4 字面地址（TCP 转发时可与监听 IP 不同）。不采信转发头；任何能到达放行监听地址者均可使用。凭据仅存内存，重连重申，随监听关闭失效，不记为配对设备。 |
| 本机 TUI | 无需配对，连私有 Unix socket `<状态目录>/daemon.sock`（`0600`）并用 `<状态目录>/daemon.json`（`0600`）中的私有 token。发现记录含 `pid`、`url`（首个回环，否则首个监听）、`urls`（全部监听）、可选 `web`、`socket`、`token`、`agentDir`、`startedAt`（[proto.go](../internal/proto/proto.go) `Endpoint`）。私有 token 仅在该 socket 有效，正常退出时删除文件。 |

**消息大小上限**（解密后单条 JSON）：daemon 接收 `/ws` ≤ 16 MiB、`/pair` ≤ 1 KiB；官方客户端接收 128 MiB / 4 KiB。

#### 传输加密

`/healthz` 返回 `auth: 3` 与 `protocol: 17`；RPC 版本不符在 `/ws` 握手即拒绝。

| 路径 | `Sec-WebSocket-Protocol` 提供 | daemon 选中 | 帧与认证 |
| --- | --- | --- | --- |
| Unix socket `/ws` | `mogu.rpc.v17` | `mogu.rpc.v17` | `Authorization` 带私有 token；未加密 JSON 文本帧 |
| TCP `/ws` | `mogu.noise.v1, mogu.rpc.v17`（须此顺序） | `mogu.noise.v1` | Noise 加密二进制帧，**禁止回退明文** |
| TCP `/pair` | `mogu.noise.v1` | `mogu.noise.v1` | Noise 加密二进制帧，**禁止回退明文** |

记法：UTF-8 编码，`||` 拼接，`HMAC` 指 HMAC-SHA256。TCP 两条路径均用 `Noise_NNpsk0_25519_ChaChaPoly_SHA256`、空握手负载（每条握手消息 48 字节：临时公钥 + 认证标签）。握手超时 10 秒，并发上限 16 个 `/ws` 和 4 个 `/pair`（超出返回 HTTP `503`）。

**`/ws`（已配对设备或内嵌 Web）：**

1. `V = SHA-256(凭据)`（完整 `mogu_dev_…` 字符串），随机生成 32 字节 `nonce`；`tag = HMAC(V, "mogu.noise.v1/lookup" || nonce)`，`psk = HMAC(V, "mogu.noise.v1/key" || nonce)`，`prologue = "mogu.noise.v1/ws" || nonce || tag`。
2. 客户端 → `nonce || tag || msg1`（112 字节）。daemon 用 `tag` 匹配已存哈希及符合条件的临时凭据哈希；无匹配以 `4401` 关闭。
3. daemon → `msg2`（48 字节）。`msg2` 认证通过前，客户端不再发送任何内容。
4. 客户端首条加密消息为原始凭据（非 JSON）。daemon 校验 `SHA-256(凭据) = V` 后回复加密文本 `ok`，对已配对设备在处理请求前按当前设备列表复核（期间被撤销的设备可能先收到 `ok` 再被关闭）。收到 `ok` 后才发送 JSON。仅持已存哈希无法获权。

关闭码 `4401` 未经认证：可提示“凭据未被接受”，**不得**据此删除凭据、换用其他凭据或回退。

<a id="配对握手"></a>**`/pair`（PIN）：**

1. 主机将 32 字节安全随机数编码为 43 字符无填充 base64url。客户端只接受规范编码（末尾未使用位必须为 0），解码的 32 字节直接作 `psk`，`prologue = "mogu.noise.v1/pair"`。禁止使用短码或自选口令。
2. 客户端 → `msg1`（48 字节，无前缀）。收满即消耗本窗口所有客户端共享的 5 次机会之一（失败或断线不退还）。验证通过后 daemon → `msg2`（48 字节）。
3. 认证 `msg2` 后才发送配对 JSON，`invite` 为原始 43 字符。失败直接断开，不回退旧 7 位 PIN。

**记录格式：** 双向各用独立 Noise 传输密钥（计数器 nonce，空关联数据）。单条 JSON 切为 ≤ 65,518 字节分片，前加 1 字节标志（`1` 后续还有，`0` 末片），加密为 ≤ 65,535 字节二进制帧；非末片必须满长。空消息、非法标志、超限或解密失败（篡改、重放、乱序、截断）立即断开并废弃密钥；全部分片认证通过才交付。

**安全边界：** 保护网络路径上的 PIN、凭据与每帧不被窃听篡改（每连接新临时密钥）。**不保护**：流量元数据（地址、时间、大小、路径）、`/healthz`、可篡改网页（如明文 `http://`）、已泄露凭据（应撤销并重新配对）。`paired-devices.json` 中的哈希用于认证 daemon，持有人可冒充 daemon 套取设备凭据，须当机密保管。本设计未经独立审计。

### 消息

每条逻辑消息是 JSON 对象（`proto.go` `Frame`），TCP 走一条或多条[加密二进制记录](#传输加密)，Unix socket 走一条 WebSocket 文本帧：

```text
客户端 -> daemon   请求    {"id":N,"method":"...","params":{...}}
daemon -> 客户端   响应    {"id":N,"result":...}   或   {"id":N,"error":{"code":"...","message":"..."}}
daemon -> 客户端   事件    {"event":"...","data":{...}}
```

- **请求：** 客户端选 `id`（从 1 起，连接内唯一）；无参数方法发 `"params":{}`。
- **响应：** 每请求恰有一条同 `id` 响应（`result` 或 `error`，无返回值时为 `"result":{}`）；可乱序且与事件交错，须按 `id` 匹配。
- **事件：** daemon 主动推送、无需应答，用 `event` 字段区分。

示例（每非空行一帧，路径已缩短）：

```jsonl
{"id":1,"method":"daemon.info","params":{}}
{"id":1,"result":{"version":"0.2.1","protocol":17,"features":[],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

#### 顺序

同一连接的帧严格有序且与服务端状态一致：快照响应必先于其后补丁，同会话补丁版本号连续。落后过多会被断开；重连并重新订阅总是安全的。

### 版本检查

先调 `daemon.info` 核对 `protocol`（当前 `17`）。仅不兼容变更才升版本号，同版本内可随时新增方法、事件与字段。`now`（Unix 毫秒）用于校正倒计时；`/healthz` 免认证返回版本。可选 `daemon.info.buildRevision` 为构建 Git 短修订号（有本地改动追加 `-dirty`，缺失时省略），不作兼容依据。

#### Android Web 更新

`daemon.webBundle` 仅经已认证 RPC 分发当前 `mogud` 内嵌 Web（旧版返回 `unknown_method`，无内嵌 Web 返回 `not_found`，禁止回退 HTTP）：

1. 手动检查发 `{}`，返回内容标识 `id`（与 APK 共用）、展示版本 `build`、原生接口 `bridge`（当前 `1`）、ZIP 小写十六进制 `sha256` 与字节数 `size`（不含 `data`）。
2. 核对 `bridge` 与 `id` 并展示来源和版本（该代码可访问全部已保存配对）。仅用户确认信任后，在同一连接发 `{"sha256":"…"}`（不符返回 `conflict`，匹配时另含标准 base64 `data`）。断线或换源须重新检查。
3. 安装前核验摘要。ZIP 限 ≤ 4 MiB、≤ 256 文件、解压 ≤ 16 MiB，含本地 `index.html`、公共资源和 `assets/` 下 JS/CSS，不含浏览器同源授权标记。摘要只固定确认内容，非独立发布者签名。

#### 能力协商

协议 17 已含全部现行方法与事件：`daemon.info.features` 为 `[]`，可选 `client.enableFeatures` 返回 `{"features":[]}`，无需协商。后端与路由可用性仍依实际环境变化。版本不符在握手拒绝，不降级。

### 客户端的典型流程

| 标识符 | 作用域与用途 |
| --- | --- |
| 帧 `id` | 本连接内匹配单次请求与响应 |
| `logicalId` | 重连同一 daemon 后重开原会话 |
| `session` | 临时句柄，用于订阅与会话操作 |
| `operationId` | 应答丢失后查询原提交回执 |
| `bindingEpoch` | 防止操作误发到已切换的写者代次 |

#### 1. 发现

- `sessions.live`：运行中的会话（有 agent 进程）。
- `sessions.list` `{"cwd"?,"limit"?}`：磁盘历史（最新在前），支持服务端分页与搜索（见[列表与重开](#列表与重开)）。
- `projects.list`：命名项目目录，置顶在前、其余按 `lastUsed` 降序（同值保留存储顺序）；所有 `projects.*` 应答与 `projects.changed` 均用此顺序（不改存储顺序）。项目以 `(名称, 目录)` 引用，同目录可多命名；重复、歧义或写入超 4 MiB 返回 `bad_request` 并保留原列表。`sessions.dirs` 返回最近目录。
- **全局推送（免轮询）：** `sessions.live`（整表替换）、`sessions.changed`（重调 `sessions.list`）、`projects.changed`（整表替换）。

##### 列表与重开

`logicalId` 为 Mogu 持久会话 ID（不同于原生 ID 与临时句柄 `session`），每个新会话对应单一后端实例的单一原生会话。列表、打开与订阅均不启动写者。

- **基础与重开：** 关注 `logicalId`、可选 `parentLogicalId`、`source`、`availability` 及各实例 `discovery`（`storage_changed` 指路径被另一 inode 替换，不是 `missing`）。翻页沿用查询条件并以 `next` 作为 `cursor`；遇 `unavailable/list_changed` 从第一页重取。`refresh:true` 异步重扫，收到 `sessions.changed` 后重取；目录发现不依赖分页。`session.open` 在 `logicalId`（重开）与 `file`（首次显式打开）中二选一。
- **隐藏会话（`hidden:true`）：** 标记在快照与 `sessions.live`。运行中的隐藏会话留在 `sessions.live`，不在侧栏单独列出；隐藏子会话有待审批或待答请求时优先从父行进入，无父行时仅显示无标题应答入口。打开请求不取消归档；隐藏或恢复不停止写者、不改原生历史。

`sessions.list` 查询模式：

| 参数 | 行为与互斥规则 |
| --- | --- |
| `indexed:true` / `query` / `source` | 仅读索引与内存标题，默认 20 条/页（传 `query` 或 `source` 自动启用；否则 200 条/页并同步读标题）。`total` 为当前目录/`hidden`/`query`/`source` 条件下的全部命中数（含 `0`）。不搜也不存正文；缺失原生名与摘要在后台尽力补齐（已有别名也会补），`titlesPending:true` 表示仍在加载，下次 `sessions.changed` 后可能命中更多（超大搜索有预算上限）。游标绑定筛选与结果，变化返回 `list_changed`。 |
| `byLastUser:true` | 按最近已确认用户发送时间倒序（已知时间在前，未知按 `modified` 倒序）。仅用于普通列表，可搭配 `indexed` 及 `cwd` 或 `projectCwd`，不能与 `query`/`source`/`logicalIds` 同用；翻页保持排序不变。`byLastUser` 页 `SessionSummary` 与 `sessions.live` 的 `SessionInfo` 可带 `lastUserAt`（Unix 毫秒，原始派发时间，未知时省略，助手输出和回合结束不更新）。 |
| `projectCwd` | 匹配已记录 `projectCwd` 或实际 `cwd`，不能与 `cwd`/`logicalIds` 同用（单传 `cwd` 只精确匹配实际目录；翻页保持条件与页大小不变）。`SessionInfo`/`SessionSummary` 缺省 `projectCwd` 按 `cwd` 处理，最近会话、当前项目历史和实时列表匹配任一路径。`session.fork` 继承归属；删工作树不清除；不为独立原生工作树推断归属。 |
| `delegatedBy` / `omitArchived` | 跨项目分页读已发布直属子会话（含归档，不含创建中会话及 `total`）；隐含 `indexed`，只能搭配 `indexed`、`omitArchived`、`limit`、`cursor`。`omitArchived:true` 仅配 `delegatedBy`，排除已归档子会话，但保留有未决操作或投递围栏的条目（省略 `lastDispatch`）；收到 `sessions.changed` 后刷新，遇 `list_changed` 从第一页重读，并合并 `sessions.live` 中启动、运行或等待中的子会话。 |
| `logicalIds` | 跨项目批量读最多 200 条可见且未隐藏摘要（只能搭配 `indexed`），不打开会话；按 `logicalId` 匹配，忽略不在请求中的行。 |

**子会话展示：**

- `SessionInfo`/`SessionSummary` 可选 `delegatedBy` 指向同 daemon 上父会话的 `logicalId`（不同于分叉 `parentLogicalId`，不继承历史）。普通列表在计数分页前排除子会话（旧版永久删父后残留者除外，仍带 `delegatedBy`），目录建议排除全部子会话；`logicalIds`、归档和 `sessions.live` 保留。
- 实时活动与待处理请求汇总在父行，打开子会话用其自身 `logicalId`。可选 `lastDispatch` 为最近派发终态（`completed`/`failed`/`interrupted`，缺省表示未知；优先显示实时活动与待处理请求，空闲不等于成功）；可选 `delegatedAt`（Unix 毫秒，首次建链时间，后续不更新）用于合并分页与实时子任务后升序排列（同毫秒按 `logicalId` 升序）。

##### 改名、删除与隐藏

**改名与标题（`sessions.rename`）：**

- 传 `logicalId,name`（有公开路径也可 `file,name`）。所有后端只改 Mogu 索引别名，运行中可改，不停止写者、不写原生历史。
- 协议 15 起 `SessionInfo`/`SessionSummary` 移除混合 `name`，始终返回 `indexName`（含子会话初始 `title`）、`nativeName`、`title`（缺失为空串）。原生改名只更新 `nativeName` 不覆盖 `indexName`；`mogud` 按 `indexName` → `nativeName` → 首条可见有字用户消息（仅此回退合并空白并限 100 Unicode 码点含省略号）生成 `title`。客户端直接显示 `title`（空则用本地化占位）；`firstMessage` 为独立搜索摘要；重连不补录离线原生改名。

**删除前校验（`sessions.delete`）：** daemon 核验归属、未决操作并确认已绑定写者空闲且正常释放。无论 `file` 或 `logicalId`，`force` 都不能绕过忙碌或未决操作检查，拒绝时不中止运行（`busy` 或 `unavailable`，如 `writer_busy`、`native_mutation_unavailable`）。

- **仅在仍归档时删除：** 逐条发送 `sessions.delete {"archivedId":"…"}`（值取 `logicalId`），禁止同时传 `file`/`logicalId`/`force`。在与 `sessions.restore` 相同的互斥预留内复核归档状态，已可见则返回 `unavailable/delete_changed`。其余原生校验与 `deleteAll` 照常，**严禁改用其他寻址重试**。

| 错误 / 原因 | 含义与处理 |
| --- | --- |
| `unavailable` / `hide_only` | 旧 Codex 不支持删除（或缺少 `deleteAll`），未删任何成员；可另问是否隐藏 |
| `unavailable` / `delete_referenced` | Codex 分支或附属线程仍引用历史；可另问是否隐藏 |
| `unavailable` / `delete_changed` | 成员或归档状态已变；刷新并重新确认 |
| `unavailable` / `delete_partial` | 部分删除（可能发 `session.closed` / `history_changed`）；已删成员不再删，刷新重确认删剩余 |
| `unavailable` / `delete_unknown` | 结果不明（可能发 `session.closed` / `history_changed`）；人工核查原生历史，**绝不自动重试**（Antigravity CLI 同时阻止写入与再删直到重启 `mogud`） |
| `conflict` / `subagents_changed` | 直属子会话或工作树变化；刷新预览并重新确认 |

全部删除成功后会话同时移出普通与隐藏列表。

**按后端的原生删除：**

- **Pi：** `sessions.delete {logicalId}` 删除任一 Pi 实例的单一原生历史（无 `file` 行以 `nativeDelete` 提示形态，不保证当前可删）；默认 Pi 核对确切成员、文件身份、未决操作与写者空闲。
  - *冷读对账：* 无打开句柄的 Pi 会话确认范围后可按冷开规则核验原生历史，结算 `accepted/terminal_unknown` 或解除已 `acknowledged` 提交围栏（不启动写者、不重发、不改未确认 `unknown`；仍有未决操作则拒绝且不回滚已核实回执；`sessions.deletePreview` 不对账）。
  - *缺失 `.jsonl`：* 原实例核实原存储根目录并确认缺失后可永久清除索引（确认缺失行不再提供旧路径，以 `nativeDelete` 提示按 `logicalId` 删，归档用 `archivedId`；缓存的默认 Pi `file` 须唯一命中未归档记录）。列表状态、根目录不可达、符号链接、替换文件或权限错均非缺失证据；有写者或未决操作即使 `force` 也拒绝。成功仅在索引标记永久删除，保留归属和回执，不删文件。
- **Codex：** 带 `deleteAll` 的行或元数据须先明确确认永久删除**全部原生历史及 Codex 派生的所有子线程**，再原样回传 `{"logicalId":"…","deleteAll":"…"}`（不传 `file`，不从当前路由推断）。
- **Antigravity CLI：** 同用 `deleteAll` 确认并提示原生命令可能一并删除派生子代理。只把完整 ID 传给 `agy conversations clean --yes`（不预览、不要求全库空闲；无驻留写者时不另查原生空闲标记）。现存会话须命令成功且目标数据库已消失才记删除；已归档且库已缺失时不运行命令，确认该 ID 摘要和上传目录均不存在后清除归档项；命令失败仍可能已移除部分数据。

**直属子会话与工作树清理：**

1. 永久删父会话必删全部直属子会话（按 `delegatedBy`，含已归档与原生子线程，不含 `parentLogicalId` 分叉）。确认前以相同寻址（`file`/`logicalId`/`archivedId`）与 `deleteAll` 调只读 `sessions.deletePreview`：无子返回 `{}`，否则返回 `deleteSubagents`、`subagentCount` 及可选 `subagentWorktreeCount`。
2. 在同一次确认中说明子会话与独占工作树数量，警告未提交修改和未跟踪文件会丢失；确认后保持寻址与 `deleteAll` 不变并原样回传 `deleteSubagents`（绑定成员集合与工作树身份，空预览后新增子会话也会触发 `subagents_changed`）。批量清空归档不得自动代为确认。
3. daemon 先检查整组写者、未决操作与可删性，再先删子、后删父（非原子操作：遇 `delete_partial`/`delete_unknown` 立即停止并核对）。
4. 单条 `sessions.delete`（含 `archivedId`）可传 `removeWorktree`（确认后原样回传所选会话 `cwd`，默认不勾选，禁止用当前标签目录或用于批量清空），仅控制父会话自身工作树；单删子会话不提供此选项。仅 `deleteSubagents` 授权移除经核实的子会话独占工作树（不含与父共享目录）。
5. 仅在原生历史确实删除且会话完整删完后，才按索引 `projectCwd`/`cwd` 核验路径与 Git 关联、排除主工作树，依次复核子、父工作树并执行 `git worktree remove --force`（跳过共享或无法核实目录，不查本地改动、不删分支）。未涉及清理返回 `{}`；`subagentWorktreesIncomplete:true` 提示部分子工作树无法确认移除；仅请求了 `removeWorktree` 时读取 `worktreeRemoved`（`true`/`false`，后者表示会话已删但工作树跳过或失败，含仅确认历史缺失，不要重试删会话）。

**隐藏与恢复（`sessions.hide` / `sessions.restore`）：** 传 `logicalId`，隐藏项经 `sessions.list({"hidden":true})` 查找。隐藏不删原生文件，不撤销当前订阅者尚可回答的审批（带当前对话框 ID 与 `bindingEpoch` 答复）。已隐藏 Pi 会话须核验归属、投递状态并确认写者空闲才能停机删除。恢复后按刷新后的授权操作。

##### Git 工作树

`worktrees.list {cwd}` 只查 daemon 主机指定绝对目录（解析符号链接，不向上查找）。非工作树根目录（子目录、裸仓库）返回 `{"worktrees":[]}`；否则返回 `{worktrees,defaultDir?}`，跳过裸仓库、可清理/失效项及带 `mogu: checkout incomplete` 锁的未完成工作树。**指定工作树排第一**（即使为链接工作树）。每项 `{cwd,branch?,head?}` 为实际绝对路径、短分支名（分离 HEAD 时省略）和提交哈希（首次提交前省略）。`defaultDir` 指向状态目录下 `worktrees/`（通常 `~/.config/mogu/worktrees`），列出不创建该目录；未配置状态目录时省略，创建须传 `path`。上限为指定工作树加 256 个，超限报错不截断。

`worktrees.create {cwd,name,base?,branch?,path?,overwriteBranchHead?}` 需同条件根目录，达上限拒绝，成功直接返回新工作树对象：

- `name` 必填非空白单目录名，不得为 `.`、`..`、`.git`；所有参数禁用控制字符。
- `base` 默认指定工作树 `HEAD` 且须在本地解析为提交；`branch` 默认 `name`，须为合法分支名、非 `HEAD` 且无层级冲突；两者不得以 `-` 开头。
- `path` 默认 `defaultDir/name`，规范绝对路径且目标不存在（含符号链接）；解析已有父目录符号链接后不得含 `.git` 段，也不得等于或落在本仓库已登记工作树内。
- **重置已有分支：** 默认仅新建无上游分支。可重置的同名本地分支返回 `conflict` 及完整提交 ID `branchHead`；提示重置到 `base` 可能丢失独有提交并获明确确认后，才以相同参数加 `overwriteBranchHead: branchHead` 重发。分支变化、被其他工作树占用（含 `git rebase --update-refs` 预留）或其他冲突均禁止覆盖。

创建会补建父目录和目标目录并检出文件（不建项目或会话），禁用 Git 钩子与远程拉取，无法排除 smudge/process 过滤器时拒绝。每个 daemon 限 4 并发列表（5 秒）、1 并发创建（60 秒），满载返回 `busy`；目录不存在 `not_found`，参数错误或超限 `bad_request`，冲突 `conflict`，Git 或文件系统失败 `backend`（不透传 Git 输出）。断线不取消已受理创建，失败可能留下部分改动；遇 `unknown`、超时或丢回复，**严禁自动重试或清理**，先重列核查分支与路径。

#### 2. 获取会话句柄

`SessionInfo.session` 可被回收，保留 daemon 标识与 `logicalId` 供重开。

- **新建或打开：** 新路由会话本地保存草稿，首次发送前经 `models.preview` 选可用路由，按[路由提交](#路由提交)调 `session.new {cwd,routeId,…}`；历史会话调 `session.open {"logicalId":"…"}`。两者都返回 `{"session":{...SessionInfo...}}`。冷开不启动写者；已有句柄持有写者时重开直接加入实时视图，不重读历史（刚结束一轮可能随后经 `Patch` 到达）。
- **状态与标识：**
  - `meta.working`：`turn` 为本次运行模型调用次数（非历史轮数，0 表示未知应省略）；`lineOnly` 为真时统计仅显示在运行状态行（结束可能无对应消息）。Antigravity CLI 的 `input`（含缓存读取）与 `output` 为本次请求累计快照，非增量或上下文占用，终态覆盖实时值。用量不代表投递确认。
  - `SessionInfo.workingStartedAt`（可选，daemon 时钟 Unix 毫秒）：随 `sessions.live` 下发，免订阅计算时长（用 `daemon.info.now` 校偏），空闲省略，不主动推送计时。
  - `daemon.info.backends`（`map[string]view.BackendIdentity`，按本 daemon 实例 ID 索引）：仅展示用 `{name,short,logo}`（无凭据、存储根目录或原始配置），查询限定于源 daemon。原生历史尚未发布填充 `SessionInfo.source` 时，可选 `SessionInfo.backendId` 标明所属实例（勿按模型猜测或视作已保存）。
- **只读与绑定变更：**
  - **未选路由**本身不令可用会话变 `readOnly`，在标签内暂存路由即可。
  - **`readOnly`** 表示写者或会话不可用。仅改实例 ID（驱动与存储根目录不变）时，已核验历史仍可按原 `logicalId` 冷读（`source` 可为新实例且 `availability` 为 `available`），但用新实例路由提交返回 `unavailable/history_unavailable`，`session.handoff` 返回 `unavailable/handoff_unverified`，均不启动写者。
  - **`unavailable/binding_changed`**：请求期间原生绑定变更（打开时写者或写入屏障阻止旧句柄退役则立即失败不等待）。按 `logicalId` 重开并重新订阅，不据此判断投递。

#### 3. 订阅并跟随

聊天投影省略可确认来源的内部回报与成功派发工具活动，保留用户输入、助手回复、错误及待处理请求；快照、补丁、历史分页与分块共用此投影。仅可见用户消息可分叉；不要按正文过滤或自行偏移索引。

`session.subscribe` `{"session":"<句柄>","maxBytes":65536,"toolDisplay":true}` 返回**快照**（`meta` 为 `SessionMeta`，含状态、模型、`pendingOperations`、待答对话框、Git 状态等；`items` 为 `view.Item` 列表），节选：

```text
{"id":4,"result":{
  "revision":3,
  "meta":{"session":"X5ND…","title":"Fix the login bug","cwd":"/home/me/project","phase":"live","status":"idle","busy":false,
          "model":{"id":"fixture-model","provider":"test","contextWindow":200000},"thinking":"medium",
          "stats":{…},"working":{…},"messageCount":7, …},
  "items":[{"id":"e0/0","role":"user","text":"Hello","messageIndex":1}, …]
}}
```

写者能关联提交时 `user` 条目可带 `operationId`（字符串）：条目显示后（含延迟加载完成）只替换同操作本地回显。不要按正文或附件匹配（后端可能改写）；重读历史时可缺省，它不是回执、投递证据或分叉游标。

**先完整校验 `session.patch` 再改本地状态**（任一失败保留原快照并**重新订阅**）：

1. `windowReset` 缺省或为 false，`itemBase` ≥ 0（默认 0），`revision == 当前 revision + 1`。
2. 若有 `items`，从绝对索引 `start` 计算新尾部：拒绝 `start < 0`、与当前末尾有空洞、或替换后末尾 < `itemBase`。分页快照跳过早于 `itemBase` 的替换项；空列表截断尾部。
3. 按**替换后**条目核验 `deltas`：拒绝负索引；跳过 `< itemBase` 的非负索引；其余按 `index - itemBase` 须命中 ID 匹配的已加载条目，且不是占位条目或工具摘要。

通过后按序应用：替换 `meta` → 替换尾部 → 追加适用增量的 `text` 与 `thinking` → 更新 `revision`。参考实现见 [`Snapshot.Apply`](../internal/proto/apply.go)（返回 `ErrResync` 时重新订阅替换）。

示例（修订号 6、索引 8 已有 `live-2/0`，连收两个补丁）：

```jsonl
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":8,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

**历史分页与延迟加载：**

- **预算与窗口：** `maxBytes` 省略或 0 默认 64 KiB，仅计编码条目（不含 `meta` 或整帧）。`itemBase` 为首条绝对索引（默认 0）；补丁始终使用绝对索引，本地取值减 `itemBase`。遇 `windowReset: true` 不应用补丁，带同预算重新订阅。同版本各客户端可持有不同历史长度。
- **向上翻页（`session.history`）：** 传 `{session,before,revision,maxBytes}`（`before` 取当前 `itemBase`，0 到头），返回紧邻区间 `[itemBase,before)`。仅会话、版本与边界仍匹配时前插；过期冲突丢弃，禁止混合版本。
- **超大占位与紧凑卡片：** 单条超预算时下发带 `deferredBytes` 的占位（无卡片且余量足够时可在 `text` 给用户开头或助手/工具末尾预览，仍为占位，禁止追加增量或拼入原文）。启用 `toolDisplay` 时工具占位（含运行中）可带无 `detail` 的紧凑 `display`，`toolName`/`toolId` 仅整项放得下时附带（绝不截断，卡片与 `id` 优先；加载中以紧凑卡片替代旧缓存；无紧凑卡片则不带工具标识）。
- **按需分块（`session.itemChunk`）：** 传 `{session,index,revision,offset}`（绝对索引，字节偏移从 0 起），按 `{revision,data,next,done}` 逐块 Base64 解码拼字节、跟 `next` 至 `done` 再解析 JSON（禁止混合版本）。`deferredBytes` 正是完整字节长度（含完整 `display`）。
- **惰性工具摘要（`"lazyToolDetails":true`）：** 已结束工具（含带工具视图者）以摘要下发（`toolSummary: true`、`toolHint`、`text` 短预览及标识/状态/来源，不含参数/详情/附件/思考），按摘要计预算，不是 `deferredBytes` 占位也不预告完整大小。运行中工具在预算内流式推送；整次替换超预算时运行中工具也可改用 `deferredBytes` 占位以保留后续项，结束后补丁换为摘要。仅展开或查看原生详情时用同一 `session.itemChunk` 取原文，可缓存至被补丁替换或重新订阅。

##### 声明式工具视图

**每次** `session.subscribe`（含重新订阅）都须传 `toolDisplay:true`（`session.history`/`session.itemChunk` 不传），否则即使插件运行也无 `display`。快照、补丁、历史页及分块重组完整项可带求值后的 [`display`](../internal/view/tool_display.go)，如惰性摘要中：

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- **卡片顶层：** `plugin` 为已启用插件 ID 或保留值 `@host`（[内置模板](tool-views.md#worker-与内置模板)，勿当作可列出或可配置插件）；其余可选：`expanded`、`title`/`badge`（片段数组）、`blocks`、`timer:{startedAt,finishedAt?}`（Unix 毫秒，无结束时间由本地计时）。当前卡片置 `genericDetail:true`，保留原生详情，不预生成 `detail` 或命名页。
- **片段与块：** 片段含 `text`，可选 `tone`（`default`/`muted`/`dim`/`accent`/`success`/`warning`/`danger`）及布尔 `bold`/`italic`/`underline`/`strike`/`code`，顺次拼接。块 `kind`：`line`/`heading`/`text`/`field` 用 `spans`（`field` 另带纯文本 `label`）；`code`/`output`/`markdown` 用 `text`；`section` 用 `label`、嵌套 `blocks`、初始 `collapsed`；`list` 用 `rows`；`button` 用 `label`。`omitted` 记裁掉行数或省略匹配行数。
- **列表行：** 可含 `spans`、`meta`（片段）、`marker`（片段；顺拼精确等于 `[loading]` 且无多余空白时显示主题色加载动效或静态回退，与工具名/`markerLabel` 无关，其他位置按原文）、`markerLabel`（纯文本读屏/悬停标签，不另显）、`hint`（标题后可截短片段，不改命名视图标题）、`timer`、嵌套 `blocks`（`collapsed:true` 初始折叠）。
- **渲染安全：** 一律按不可信文本处理。仅 `markdown` 支持行内斜体/粗体/删除线/代码，禁止 HTML、链接、控制序列或命令。跳过未知类型，保留真实工具名、错误态与原始结果入口；缺失或不可用时回退普通渲染，无需模板、回调或桥指令。

**分页与替换：** daemon 按[生效声明](tool-views.md)对原数据求值（原生数据与历史仍权威）。卡片编码限 8 KiB（可截文本；无效、空或超限舍弃），计入页预算且可因预算省略。带可操作卡片的摘要或占位即可读命名视图；`session.itemChunk` 仍读原条目不返回命名页。替换禁止合并旧视图；输出变化可使追加变尾部替换，变更或停用插件可刷新已加载项；照常处理 `windowReset` 并使完整缓存失效。

**读取命名视图（`session.toolView`）：** 本连接已订 `toolDisplay:true` 且用户操作卡片行或按钮才调用（加载历史或渲染不触发）。必填 4 字段：`session`、`bindingEpoch`（**0 也必传**）、`item` = 父项 `view.Item.ID`（线上 `id`，不是 `toolId`）、`target` = 控件不透明 `action.id`（禁止传行号、`key` 或页面名）。示例：

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]}}}
```

- **服务端规则：** 只读快照（无新订阅、不回调 Lua、不启动写者），每次重验订阅、历史权限与代次，在完整原生快照定位唯一父项重新求值卡片（`target` 绑定注册代次、会话、父项、命名视图与稳定键，写者代次单独校验）。缺参返回 `bad_request`，无权或过期返回 `not_found`；整条结果限 **64 KiB**（可截文本；`unavailable` 原因 `budget_exceeded`/`too_large`）。`open` 为 `container:"inspector"` 只读 [PluginView](#插件命令面板)。
- **客户端刷新与恢复：** 打开期间合并父项更新、弱网避免并发重复读、丢弃过期应答；重连先重新订阅，仅确认同一 daemon、逻辑会话、插件与父项且新卡有唯一匹配 `key` 时用**当前**目标与代次重读；身份缺失/歧义/过期/失败时提示不可用或显示原生详情，禁止按位置猜测或重放 `plugins.run`。

**用量不属于展示数据：** Pi [用量声明](tool-views.md#用量投影)未开 `toolDisplay` 也向 `meta.working` 计实时数，以服务端总数为准勿叠加卡片数字。内置 `@host` 模板不计用量；无已启用声明（如 Pi Worker 示例）时不计工具详情用量。

##### 原生 Codex 文件变更与未知条目

- `fileChange` 完整 `view.Item.arguments` 为路径与差异数组；新版另含 `kind`（`add`/`delete` 的 `diff` 为整文件，`update` 为统一差异，移动带 `kind.move_path` 且保留原路径）；无 `kind` 旧条目照常展示差异。
- `details.status` 区分拒绝、失败和中断，须结合结果与错误标记判成功。审批期实时补丁可能被替换；`details.deferred` 为真等待历史补大补丁；无文本输出时终态项可在 `text` 带短结果并置 `details.summary` 为真（展示结构化结果可省去）。惰性摘要仍须加载完整条目看差异。
- 原生历史未知条目各留一行 `custom`，文字含 `[unsupported Codex item]`、安全短类型名及原轮次内 1 起始位置，不透传原载荷。

##### 会话扩展视图

当前 daemon 不从 `tool_result` 或 `extension_state` 填充 `SessionMeta.extensions`，工具卡片不依赖该字段。该可选有序数组仅发会话订阅者（免额外订阅）：首快照可无，收新 `meta` 整组替换（省略即清空），无 `meta` 补丁保持原值。示例：

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` 标识数据流，`renderer` 由本地插件声明（不可由数据指定）。跳过未知渲染器与错格式视图。官方 Web/TUI 不显任何渲染器（含 `todos`），保留供兼容与第三方客户端。有效 `todos` 含 `steps` 数组（唯一非空 `id`、非空 `goal`、`status` 为 `pending`/`in_progress`/`completed`，空数组表无步骤）。所有文本作不可信纯文本处理。

#### 4. 操作

路由输入走 [`session.submit`](#路由提交)。只展示最新 `meta.actions` 授权操作；命令、压缩、交接和分叉用 `target` 回传当前 `phase` 与 `bindingEpoch` 拒绝过期请求。进度经补丁推送（可先于响应到达）。

| 方法 | 参数 | 作用 |
| --- | --- | --- |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | 中止运行。纯 Pi 句柄也可指定 `bindingEpoch` 与运行中 `operation`（不匹配不停止任何内容，返回 `unavailable` 原因 `stale_binding`/`stale_operation`）；均省略作用于当前运行。仅向调用方返回 `{}` 或 `{"draft":string}`：确认中止后 Pi 可返回未处理引导与后续文字（按此序空行分隔），置原输入框草稿前由用户决定，禁止自动提交；回执不变。 |
| `session.compact` | `{"session","instructions"?,"target"?}` | 在活跃、空闲且已发布写者上压缩上下文（冷会话/未发布草稿返回 `unavailable`，不启动写者）。Pi 支持 `instructions`，Codex 须省略。每会话限 1 并发，重复立即返回 `busy` 不排队；完成后才返回成功。 |
| `session.models` | `{"session"}` | 列出当前会话所属后端实例的模型 |
| `session.handoff` | `{"session","targetBackend","target"?}` | 为另一就绪后端实例只读准备脱敏 Markdown 草稿（见[交接摘要](#交接摘要)） |
| `session.commands` | `{"session","target"?}` | 列出当前会话所属 agent 提供的斜杠命令 |

**命令补全（`commands.preview`）：**

- **草稿补全：** 选中或默认可用路由带 `commandPreview: true` 时，可按需调 `commands.preview {"backendId","cwd"}`（实例 ID 与绝对目录），与 `session.commands` 均返回 `{"commands":[{"name","description"?,"source"?}]}`。可能启动临时进程加载项目扩展，但不创建或唤醒会话、不发提示词；切换实例、目录、绑定或连接后弃旧表与迟到应答，失败不影响内置与插件命令。
- **已有会话：** 须有 `meta.actions.commands` 授权。活跃会话用 `session.commands`（回复中也以最新授权为准）；冷会话仅在路由匹配所属实例时用 `commands.preview`，显式执行前须带 `target` 调 `session.commands` 唤醒复核，命令失效时保留草稿，不改发普通消息。

##### 路由提交

协议支持不保证已登录、模型可用或交接获准。

**选路由与创建会话：**

- 草稿从 `models.preview`、已有会话从 `session.models`（仅所属实例）取 `routes`，把 `routeId` 当不透明标识。新草稿未显选时，TUI/Web 各自在 `available: true` 中找上次在此 daemon 手选的 `routeId`，无匹配取首条可用路由且不覆盖原记录（交接草稿两步均限于 `targetBackend`）；绝不静默替换已显选路由。
- 调 `session.new {cwd,routeId,thinking?,projectCwd?}`（无客户端操作 ID）。失败或丢应答保留原项目、工作树、文字和图片由用户重试，**禁止自动重放 `session.new` 或无会话身份提交**。
- 关联 [Git 工作树](#git-工作树)时，`projectCwd` 传所选项目根绝对路径，`cwd` 传 `worktrees.list` 返回的另一工作树规范路径（普通会话省略 `projectCwd` 或传同值）；启动写者前 daemon 核实 `cwd` 仍是该项目另一登记工作树（不符返回 `bad_request` 不建会话，不锁定外部 Git 或文件系统；首次发送无需重发现）。
- 选模、思考与速度偏好只存客户端（无需跨端协调）：每次 `session.submit` 直传可用 `routeId`，`thinking` 取自 `routes[].thinking`，`routes[].images` 为真才可附图；`session.submit.speed` 取自 `routes[].speeds` 且**仅启动新轮次时可传**（省略继承后端，`normal` 显式标准速度，发前复核）。实时 `SessionMeta.model`/`SessionMeta.thinking` 描述后端态而非偏好；`SessionMeta.speed` 仅核实实时速度后提供。
- `unavailable/model_catalog_timeout` 与 `unavailable/model_catalog_unavailable` 仅指目录未核实（不同于 `route_unavailable`，不证明模型下架），不改投、不自动重发。

**提交输入：**

- `session.submit {session,operationId,routeId,text,images?,speed?,handoff?,thinking?}` 在所属实例直接发送；显式提交交接草稿置 `handoff:true`（通知据此省略 `turn.input` 无需解析 Markdown）。
- 发送前检查当前 `revision` 的提示：`switchState`（`preparing`/`dispatching`/`blocked`/`unknown`，缺省勿推断状态或写权）；`activeRoute` 与 `activeThinking`（运行中发送须完全匹配含缺省且禁止带 `speed`）。不符或忙且不能注入时写入前拒绝，不改设置。
- 空闲启新轮，运行中原生注入（不普遍保证命中特定轮次）；daemon 不存待发队列（中止也不建队列）。Pi 扩展命令或输入钩子处理（`handled`）时操作直接变为 `completed` 且无历史条目。跨实例用显式 [`session.handoff`](#交接摘要)，不改写回执。
- **后端注入：** Codex 用 `turn/steer`（`expectedTurnId`）；Pi 用 `streamingBehavior: 'steer'`（原生 `queued` 表示后端接收而非 Mogu 队列；忙时无轮次 ID 的 `started` 不沿用前轮结果，可留 `accepted/terminal_unknown`）；agy 同会话再发 `session/prompt`（各自返回）。

**发送与恢复输入**（按 `Enter`/点击即清空输入框；两端均不自动确认或重发）：

| 场景 | 客户端行为 |
| --- | --- |
| 尝试 `session.submit` 前失败（如 `session.new`） | 直接本地恢复，覆盖同标签新草稿，不提示冲突 |
| 本地提交送达不明 | Web/TUI 提示一次并恢复原文、图片和交接草稿（仅查不到回执不提示不恢复） |
| 明确未送达（`session.submit` 拒绝 `Error` 或终态 `failed`/`interrupted_unsent` `OperationStatus` 带 `notDelivered:true`） | 恢复并提示原因一次（即使此前已提示不明）；重复回执不得覆盖后续编辑。`notDelivered` 为可选 `boolean`，**禁止凭原因名、传输错误或状态推断** |
| 后端已接受后结果不明或轮次失败 | 结果不明提示一次；两者均不恢复输入 |

**断线查回执与冷读对账：**

- `operations.get` 与 `operations.acknowledge` 只管 `session.submit` 回执（内部创建 ID 返回 `not_found`）。重连后按**原 `operationId`** 查 `operations.get {operationId}`、按 `logicalId` 重开，订阅者另收 `session.operationChanged`。同 ID 同内容返回现态，异内容返回 `conflict`。恢复不重发。
- 状态分 `accepted`、`completed`、`failed`、`interrupted_unsent`、`unknown`（`accepted` 伴 `terminal_unknown` 不证明完成）。应答、`session.operationChanged` 与 `meta.pendingOperations` 可带同 ID 单调不减 `seq`（忽略更小序号；任一方缺省或 0 按原逻辑）。`operations.acknowledge {operationId}` 只记用户知悉不确定态，不重发、不解尾部围栏、不授写权。
- 只读示例见 [minimal-client](../examples/minimal-client/main.go)（配好连接参数并设 `MOGU_OPERATION_ID` 为原 ID，校验 `operationId` 匹配且 `state` 非空，不提交）。旧服务端、查询错或 `not_found` 均非重试许可；换版前见[停写、备份与恢复](configuration.md#停写备份与恢复)。
- **写入屏障：** `unavailable/reconciliation_required` 表示派发前已拒；`unknown/reconciliation_required` 表示登记后未确认回执（后端可能已收），按原 ID 查询，禁止自动重发。`pendingOperations` 与 `switchState` 仍可反映不确定，但旧提交结果不明或已确认尾部围栏本身不阻止**新 `operationId`** 的 `session.submit`（写者安全、创建检查与其他操作限制不变）。
- **冷读对账**（按实际原生会话核回执并持空闲证明至提交）：
  - **Pi：** 核对成员、文件身份与稳定分支。`accepted/terminal_unknown` 须在活动分支同一轮内按派发序一一对应已消费用户记录（禁止借用后续独立派发、跳过分支或歧义归属）；用户时间有序且 ≥ 派发时间（未存取登记时间），尾部助手时间 ≥ 它们且不在未来。`stop`/`length` → `completed`，`error` → `failed/turn_failed`，`aborted` 或已核空闲但证据不足 → `failed/interrupted`（不证明未完成或未送达，以原生历史为准）。历史不可读（含分支文件 > 512 MiB 或单条 JSONL > 256 MiB）保留围栏。
  - **Codex：** 按持久化轮次 ID 对账（不按线程尾猜测）。写者退出且冷读核验后，`completed` → `completed`，`failed` → `failed/turn_failed`，`interrupted` 或仍非终态 → `failed/interrupted`。缺轮或成功与该轮错误矛盾不能结算；线程级 `systemError` 既不证明轮次结果也不证明空闲。
- 空闲且历史可读时释放已 acknowledge 提交围栏（仅 acknowledge 不解锁），不改未经确认的 `unknown`。已结算项离开 `meta.pendingOperations`；已确认回执保持 `acknowledged` 且可在解围栏前先离开。无其他屏障即可发新输入，旧输入不重发。

##### 交接摘要

逻辑会话永久归属单一实例，向可写会话交其他实例路由返回 `unavailable/handoff_required`（改实例 ID 不转写权，见[获取会话句柄](#2-获取会话句柄)）。`meta.actions.handoff` 为 `true` 时调 `session.handoff {"session","targetBackend","target"?}`，读经核验一致的源快照返回 `{"targetBackend","cwd","projectCwd"?,"text"}`（以 `## Current Request` 结尾的有界 Markdown 摘要）：

1. **严格只读：** 不启动目标写者、不建会话、不提交 prompt、不改源会话。每会话限 1 并发（`unavailable/handoff_busy`），受全局有界并发约束，断线或会话退出及时取消。
2. **显式确认提交：** 核验返回 `targetBackend` 与请求一致后将 `text` 填入可编辑新会话草稿（覆盖已有草稿前先确认），固定 `targetBackend` 及 `cwd`/`projectCwd`，目标不可用禁止回退其他后端。仅用户核对并显式提交后在目标后端调 `session.new` + `session.submit`（带 `handoff:true`），首条消息按普通用户消息渲染。
3. **脱敏与拒绝：** 静默遮盖常见凭据值并保留普通词语；续行或转义致边界不明时整条历史消息换为 `[redacted]`。拒因见 `unavailable`：`handoff_unsupported`、`handoff_target_unavailable`、`handoff_busy`、`handoff_empty`、`handoff_budget`、`handoff_credential_material`、`handoff_unextractable_text`、`handoff_unverified`、`cwd_changed`。

#### 5. 回答对话框

**基础对话框与事件：** 待答问题见 `meta.dialogs`（`Dialog`：`id`、`method` 为 `select`/`confirm`/`input`/`editor`、`title`、`message`、`options`、`timeoutMs` 等）。按 `method` 选控件（`title`/`placeholder` 仅展示不载协议）。调 `session.dialog` 回传一次性 `dialog` ID 与 `bindingEpoch`（非原生请求 ID）：

```json
{"id":9,"method":"session.dialog","params":{"session":"X5ND…","dialog":"<dialog id>","bindingEpoch":1,"value":"Option A"}}
```

`select`/`input`/`editor` 传 `value`，`confirm` 传 `confirmed`（`true`/`false`），任意可传 `"cancelled":true`。任一订阅者先答先得，随后从所有客户端 `meta.dialogs` 消失。`session.editor` 设输入框文本；`session.notify`（`session`、`level` = `info`/`warning`/`error`、`message`，可选 `code`/`params`）允许按 `code` 本地化（缺省或未知回退 `message`，`params` 原样显示，代码见 `internal/view/notice.go`，新增不升版本）。

**问卷表单（`questionnaire`）：** `select`/`input` 可带 `questionnaire`（Codex `item/tool/requestUserInput` 与 Antigravity CLI ACP `elicitation/create` `mode: "form"` 均映射于此；`input` `options` 为建议项，`select` 须选候选项；密文/密码、URL 表单或复杂嵌套 Schema 被拒；异步助手消息不开对话框不发输入）：

- 可选顶层 `message` 作跨页说明；`questions` 含分题、可选 `optionDescriptions` 与已存答案；0 起始 `active`（多题时 `active` == `questions.length` 为核对页，单题无核对页固定 `0`）。
- 单次 `session.dialog` 仅一种动作：`"page":0` 切页不保存，或 `"answer":{"choices":["选项 A"],"custom":["自填内容"]}` 保存当前题（`choices` 照传选项，`custom` 传原文且 `noCustom: true` 禁用；单选/文本限 1 项，`multiSelect` ≤ 64 且不重；`optional: true` 可发 `"answer":{}` 跳过或清空，必填不能为空）。每步播发新对话框 ID，先答先得。
- 单题保存即提交（校验不过以新 ID 和 `problem` 重发）。多题核对页展示全答并允许修改，未完或错无 `submit` 并显示 `problem`，须用户显式确认才将 `submit` 字符串作 `value` 发送（勿默认选中）。取消弃整组；普通 `method` 传 `value` 逐题答仍有效。

**原生请求安全边界：** 须先订阅；回传 `bindingEpoch`、不透明 ID 与显式选项；重连依新快照，禁止重放旧答。撤销、超时、换代请求不能批准（含 Pi 写者启动期已结束轮次，即使后续复用原生 ID）。仅能证明未写出且仍待答才以新 ID 重展；`unknown` 禁止重试。路由 Pi 错误只暴露固定分类，应答与 `session.notify` 不含原生错误原文。Codex 截止期含等写锁与写管道，超时可发拒绝，结果不明禁止重批。

**会话级信任（`trustSession`）：** 受支持原生 Codex/Antigravity CLI 审批（`confirm`/`select`）可带 `"trustSession":true`。提供非默认「信任此会话」，发 `{"session","dialog","bindingEpoch","trustSession":true}`（不带 `value`/`confirmed`/`cancelled`；未提供或格式异常拒）。独立于 Codex 原生指定命令/主机授权（Antigravity CLI `allow_always` 等持久化项从不暴露或发送）。

仅当前一次性批准成功后，daemon 才在进程内存授该逻辑会话信任（不落盘、不跨会话），跨客户端及空闲回收重开自动一次性批准后续受支持审批，直至重启 daemon 或删会话。排除：已答/撤回/过期、多 `allow_once` 歧义或异常选项、非活跃轮、Codex MCP 审批及普通提问。命令、联网、改文件与权限可影响工作目录外资源。持久化自动审批仅在主机 [mogud.json](configuration.md#服务端配置mogudjson) 配置，优先级：顶层 `trustAll`/`trustedDirectories`（最高，覆盖所有接入后端）> `backendTrust.<kind>`（`trustAll`/`trustedDirectories`）。

#### 6. 离开

- **`session.unsubscribe` `{"session"}`：** 取消本客户端订阅；退订与断线不停任务、不重置空闲计时。
- **`session.close` `{"session","force"?}`：** 为**所有**客户端停 agent（忙需 `"force":true`）。
  - *代次保护：* 纯 Pi 句柄强关也可带 `bindingEpoch`（不符返回 `unavailable/stale_binding` 不停，省略保持原行为；强关抢先普通 Pi 空闲检查则后者返回 `unavailable/stale_binding`）。
  - *并发与队列：* 释放写者或按 `logicalId` 原生删除期间，并发关闭返回 `unavailable/binding_closing`。强关等进程退出期间其他订阅者可读历史但拒新写。有序退出（含空闲回收）同会话最多排 32 请求（参数合计 16 MiB）退出后按序应答，超限返回 `unavailable/binding_closing`（其他会话不受延迟）；等待读索引或会话忙未处理请求适用同上限，超限返回 `busy`。
  - *清理：* 清理失败返回 `unavailable/cleanup_pending` 并留写屏障；未确认在途发送保持不确定态、不自动重发。
- **自动空闲回收：**
  - *阈值与复查：* 即使有订阅者也回收前台持续空闲写者（默认 `2h`，全局空闲超过 `20` 个时优先回收最早空闲且满 `1h` 者；`--idle-timeout=0` 全禁用；订阅和读历史不延长时限）。回收前复查前台运行、待答对话框与未结算操作，无法确认空闲则保留。
  - *后端检查与冷态：* 普通关与回收另查 Codex 原生命令生命周期与已加载线程（无匹配完成、子线程忙或探测不定则保留，不阻塞前台结算；Pi RPC 无通用后台任务清单且检查不解析工具输出，协议不可见任务仍可能中断）。回收后会话移出 `sessions.live`，已保存会话订阅者留原句柄转为 `cold`，下次写重启写者。
- **`session.closed` / `daemon.shutdown`：** `session.closed` 表示句柄失效（删会话或无对话停止等，遇 `not_found` 弃旧句柄）；`daemon.shutdown` 关闭整个 daemon 影响所有客户端，仅用户明确要求停服时调用。
- **恢复界面：** 按 `logicalId` [重开](#列表与重开) → 重新订阅替换快照 → 按原 `operationId` 查未决回执（禁止重放输入）。

#### 7. 从某一轮分叉

**Codex：** `entry` 传转录中用户消息完整条目 ID（非原生轮次 ID）：

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"<user-item-id>"}}
```

daemon 以 `thread/fork` + `lastTurnId` 保留至所选已完成轮次结束的历史（需后端支持且单一 Codex 历史归属已核实）。结果含 `nativeId`、`name`、`cwd`、`turn`、空串 `file`/`parentFile`、新 `logicalId` 与源 `parentLogicalId`；核对父会话一致后仅凭新 `logicalId` 冷开 `session.open`。历史列表按父子展示分支。

**Pi：** 须会话可见、支持并获实例分叉授权、当前分支历史可核实；`entry` 为该轮用户消息条目 `id`（仅 `/` 前部分亦可）：

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

- **最后一条用户消息：** 会话须空闲，原样复制当前分支全部已保存内容（含无回复、中止/出错或未完工具调用）。
- **更早用户消息：** 仅复制到下一条用户消息前（不含该消息）；所选轮次须有完整助手回复且所有工具调用已有结果。

新文件写于源文件旁（`0600`，不覆盖），头带 `parentSession`（源路径）与 `moguFork`，命名 `[n]<源会话名>`（项目内 `n` 递增）。源会话只读不改（除 `get_entries` 不发命令，运行中轮次照跑），不启动 agent、不返回句柄。有 `logicalId` 按其打开，否则用 `file`；所有连接收 `sessions.changed`。

Pi 与 Codex 均支持冷分叉：Pi 有驻留写者时经其读历史（后轮流式输出期仍可分叉前已完成轮），否则直读文件。后端报写者忙返回 `read_only`（不检测其他进程写入）。常见 `unavailable` 原因：

| `reason` | 含义 |
| --- | --- |
| `unsupported_fork` | 会话或后端不支持该分叉 |
| `delivery_unknown` | 可能已创建分支；查历史列表，禁止自动重试 |
| `fork_busy_turn` | 该轮仍在运行（空闲后可分叉最后一轮） |
| `fork_incomplete_reply` | 较早 Pi 轮缺完整回复或有工具调用无结果，或所选 Codex 轮未成功完成 |
| `fork_changed` | 读取期间对话变化或正压缩/启动写者（并发 `session.fork` 立即返回 `unavailable`/`fork_changed` 而非 `busy` 不排队），请重选 |
| `fork_no_turn` | `entry` 不是该会话的用户消息 |
| `fork_failed` | 读取源会话或创建分支失败，详情见 `message` |

### 其他订阅与数据

以下能力不依赖已打开会话，客户端按需实现（仅发消息脚本可全跳过）；所有设置写操作在结果不明时都应重读快照、禁止自动重放。按方法名查[协议索引](#协议索引)。

#### 插件命令与共用块

- **命令表：** `daemon.info.pluginCommands` 列完整名 `pluginId.command`（省略视为 `[]`）；变化时 `plugins.commandsChanged` 向所有连接整表推送（`{"commands":[]}` 清空），按序应用于 `daemon.info` 之后：

```json
{"event":"plugins.commandsChanged","data":{"commands":["demo.inspect"]}}
```

- **执行（`plugins.run`）：** 传完整 `name` 与可选纯文本 `args`，仅发起者收结果。`notify` 显示提示，`editor` 作未发送草稿（禁止自动提交或当命令执行）；超时、出错或断线结果不明，禁止自动重发。
- **客户端斜杠解析：** 插件 ID `[a-z][a-zA-Z0-9_-]{0,31}`，局部名 `[\p{L}\p{N}_-]{1,32}`，区分大小写（如 `notes.记录`）。线上始终用 `id.name`；官方客户端接受 `/name [args]` 或 `/id.name [args]`。优先级：客户端内置 > 插件 > Pi。短名冲突保留草稿不发送并提示 `/id.name`；重载移除名仅在本连接保留（重连后未知命令可交 Pi）。旧写法 `/plugin:id.name` 始终拦截（即使未知也不当提示词发送）。
- **共用块与行内样式：** [命令视图](#插件命令面板)、[会话摘要](#会话摘要)与工具卡片共用 [`DisplayBlock` 和 `DisplayRow`](../internal/view/tool_display.go)（无模板）。文本块用 `spans` 或 `text`；`section`/`list` 嵌套块；`meter` 的 `percent` 0–100（保留零值）、`resetAt` Unix 毫秒；`table` 的同名字段为矩形字符串矩阵；仅容器可用 `tabs`。切换与折叠留本地，跨快照用稳定 `key` 不用位置。
  - 行 `checked` 为只读布尔（缺失非清单，`false` 未勾选）；勾选态与样式不授操作权。`action`（`DisplayAction`：`id`、`label`）仅用于声明式工具视图调 `session.toolView`，无插件侧栏卡片动作或行次要动作表。
  - 面板/摘要 `heading`/`text`/`meter` 的 `spans` 仅修饰 `text`，额度底栏详情行仅修饰 `value`（保留原纯文本；标题、按钮、表格单元格与数值不变；不建操作不改 `checked`）。例 `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`：仅接受 1–64 非空片段且顺拼恰等于净化原文，否则回退原文。样式限 `bold`/`italic`/`strike`/`underline`/`code`，`tone` 限 `default`/`muted`/`accent`/`success`/`warning`/`danger`。仅 daemon 解析 Lua 显式行内 `markdown`；客户端按不可信字面量渲染（禁止 Markdown/HTML/CSS/ANSI），不增能力标记或 RPC。

#### 插件命令面板

已订阅会话调 `plugins.run` 可同传 `session` 与当前 `bindingEpoch`（0 必传），草稿页两者都省：

```json
{"id":23,"method":"plugins.run","params":{"name":"demo.inspect","session":"s1","bindingEpoch":0}}
```

- 仅向发起者返回 `proto.PluginRunResult`：可选只读 `open` 为 [`view.PluginView`](../internal/view/tool_display.go)（`container` = `modal`/`inspector`、`title`、`blocks`，JSON ≤ 256 KiB），不注册操作、不进入会话或订阅态。
- 仅发起视图仍为当前视图时用原生控件展示（浏览、选择、滚动全本地，不执行插件代码）；忽略不支持视图但保留 `notify`/`editor`；切换视图、绑定变化或断线即弃迟到应答，勿重跑命令重开。
- [可选快照](plugins.md#命令面板与快照)是 Lua 输入而非客户端字段（客户端不能选提供方或传参；daemon 核验订阅、代次与历史权限；不可用时可返回降级内容）。

#### 会话摘要

- `daemon.info.pluginSummaries` 列运行中插件注册的 `proto.PluginSummary`（`id` = `pluginId.name`、单行纯文本 `title`、可选 `emptyText` 与 `countRows`，无正文/操作；暂无数据也列出）。非空即给入口（含草稿），按 `plugins.changed.summaries` 整表替换；仅在有注册且会话已订阅时请求数据。
- 按注册序与 ID 匹配卡片：草稿或成功读取缺卡时用注册 `title` + 可选 `emptyText`（未设略过；出错不展占位）。`countRows:true` 让单列表标题显示总行数（含省略行，占位示 0）而非完成进度。
- `session.summary` `{session, bindingEpoch}`（0 必传，只读不建订阅）：缺参返回 `bad_request`，未订阅、无历史权或绑定过期返回 `not_found`。返回 `{revision, cards}`（≤ 256 KiB）整组替换只读 `view.PluginCard`（`id`/`title`/`blocks`，`text` 可空；无数据或无注册时 `cards:[]` 清旧卡）。
- `plugins.summaryChanged` 向所有已认证连接发 `{}`（仅提示过期，无会话数据）。打开时读，期间合并事件与会话更新按需重读，切换会话、绑定或注册表后弃旧应答。

#### 侧栏额度底栏

- 可选 `daemon.info.quotaFooter`（[`view.QuotaFooter`](../internal/view/plugin_cards.go)）固定在侧栏底部，由 daemon 内置额度模块生成（独立于插件），属于侧栏当前工作区 daemon 主机而非当前对话主机。`title` 固定 `"QUOTA"`；紧凑展示，支持悬停预览与点击固定弹层（全本地无请求）。缺省不显示，不回退 `usage.plans`。
- **指标（≤ 8 项 `view.QuotaMeter`）：** `{"label","short"?,"logo"?,"percent","tone"?,"resetAt"?}`。`percent` 0–100，`tone` 空/`"warning"`/`"danger"`（颜色只看 `tone`），`resetAt` Unix 毫秒（daemon 时钟）。可选 `logo` 为符号资源名 `[a-z0-9][a-z0-9-]{0,31}`（非原始 SVG/URL）：Web 仅解析本地内置图标（紧凑底栏中性图标配下方百分比与详情浮窗，未知/缺失回退中性仪表图标）；TUI 紧凑模式在百分比前显示非空 `short`（极窄省略）。
- **详情（`details`，≤ 64 行 `view.QuotaFooterDetail`）：** 仅列于自身弹层指标后（不入主视图、不跨处补齐），含单行 `label`（≤ 128 字节）、`value`（≤ 64 字节）、仅饰 `value` 的可选 `spans` 及同行 `tone`/`resetAt`。仅详情时底栏显示无百分比中性入口。
- **更新：** `usage.footerChanged` 向所有已认证连接发 `proto.UsageFooter`（`{"footer":...}`，省略 `footer` 即 `{}` 清空），可合并中间态但必发终态；`daemon.info` 之后事件优先。

#### 插件设置

- **`plugins.list`（无参数）：** 返回按 `id` 排序的 `proto.PluginList`，含 `plugins/` 目录安全源码（每次最多读 256 个目录项）及全部已配置或运行中插件（缺源码或超上限也含）。可在无宿主 API 隔离 VM 求值受限声明，不跑 `onLoad`/`onUnload`、不订阅额度或采集。
- **`proto.PluginInfo`（展示与状态）：** 展示文本一律不可信，操作用精确 `id`。含 `name`（缺失时用 `id`）、`description`、`descriptionZh`（简体中文优先非空）、`version`（源码）与 `activeVersion`（运行，缺失表示未知）、`enabled`（在 `mogud.json`）、`active`（运行中）、`available`（源码安全可读不保证加载成功）、`sourceChanged`/`configChanged`（同版本号也据此判变，后者含配置不可读）、`loadError`（`source`/`config`/`compile`/`setup` [仍指 `onLoad` 失败]/`load`）。
- **`PluginInfo.toolViews` 与隐私：** 可选列运行插件 `driver:tool` 键（无模板不保证选中；卡片与用量分别按键取 ID 字典序第一，覆盖卡片不替换用量）。运行中插件保留加载时展示信息直到替换；不返回指纹、私有配置或原始 Lua 报错。
- **`plugins.reload` `{"id":"worker"}`（`proto.PluginReloadParams`）：** ID 须已启用；仅替换该 VM 对所有客户端生效，不改启用表不停止其他插件，返回 `proto.PluginList`；失败保留旧 VM。
- **`plugins.setEnabled` `{"id":"worker","enabled":true}`：** 设目标态（非翻转，`enabled` 必填）对所有客户端生效，不装源码也不收路径/源码/配置；改 `mogud.json` 的 `plugins` 并仅启停该插件，返回 `PluginList`。
- **刷新：** 变更或重载发 `plugins.changed` 给所有已认证连接（额度设置用 `usage.settingsChanged`）。展示列表时重取 `plugins.list`；事件带 `summaries` 数组时整份替换 `daemon.info.pluginSummaries`（`[]` 清空，省略保持原值）。

#### 后端工具设置

`backend.tools`（无参数）与 `backend.setToolDisabled` `{"instanceId":"work","tool":"bash","disabled":true}`（精确 3 字段，`false` 撤销，幂等设目标态）均返回完整快照（列表为空也返回数组）：

```json
{"instances":[{"instanceId":"work","label":"Work","tools":["read","bash"],"customNames":true,"disabledTools":["bash"]}]}
```

- **校验与只读：** `instanceId` 标识实例（`label` 仅展示）。无 `pending` 且 `customNames: false`、`tools: []` 为只读（`disabledTools` 为 `[]`，不删原偏好）。工具名区分大小写，匹配 `^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`；`customNames: false` 只接受 `tools` 内名称，否则仅供参考。参数错误、未知实例、不支持工具或单实例 > 128 禁用返回 `bad_request`，队列已满返回 `busy`，读写失败返回 `unavailable`。
- **待生效（`pending`）：** 必需原生 Hook 未就绪时用可选 `pending` 的 `tools`/`customNames`/`disabledTools` 编辑并标待生效，顶层保持 `[]`/`false`/`[]`（让旧客户端只读）。普通开关不改原生文件。
- **原生 Hook 状态（`hook`）：** 仅支持管理实例带 `hook`：`path` 为主机完整路径，`installed` 表示匹配条目（不保证实际拦截）。无 `problem` 可装/卸；`conflict`/`unavailable`/未知禁用两操作；`runtime_missing` 仅许卸载已装条目。
- **`backend.setToolHook`：** 精确 3 字段 `{"instanceId":"work","action":"install","confirmPath":"/home/work/.gemini/config/hooks.json"}`（卸载 `"action":"uninstall"`）。发前展示主机、完整路径、备份方式与共享文件影响并获明确确认（默认取消），原样回传 `hook.path`（目标与模板由 daemon 定）。不支持、参数错误或路径不符返回 `bad_request`，不安全返回 `unavailable`；成功返回完整 `BackendTools`，幂等、替换前备份、仅改内置匹配条目；共用文件的实例共享 Hook 状态但不共享禁用项。
- **生效与刷新：** 仅用于新建或恢复会话进程（非实时清单或权限边界）。实际变更向所有已认证连接（含调用方）发 `{"event":"backend.toolsChanged","data":{}}`，重查 `backend.tools`。

#### 子会话设置

`delegates.list`（无参数）返回新写者派发配置（非会话列表），按名排序（空为 `{"profiles":[]}`）；各[配置](configuration.md#子会话配置)含 `name`、`backend`（已启用实例 ID）、`model`、`description` 及可选 `thinking`。

`delegates.update` 改 `mogud.json` 中 `delegates` 单条配置：仅 `after` 新增，`before`+`after` 原子编辑/重命名，仅 `before` 删除（未用省略，禁止传 `null`）。新增示例：

```json
{"after":{"name":"review","backend":"work","model":"provider/model","description":"Review code changes"},"cwd":"/work/project"}
```

模型取自 `models.preview` 可用路由；可选 `cwd` 仅校验 `after` 不落盘；删除不查模型。须提交编辑起点完整原值 `before`（不符、重名或磁盘已被手改返回 `conflict`）。运行中写者沿用原配置。实际变更向所有已认证连接（含调用方）发 `{"event":"delegates.changed","data":{}}`，重查 `delegates.list`。

#### 套餐额度设置

daemon 级套餐额度 RPC，用主机登录账号，对所有客户端生效，均不改本连接 `usage.changed` 订阅：

- `usage.settings`（无参数）：读当前设置，不刷额度。
- `usage.setEnabled` `{"enabled":true}` / `{"enabled":false}`：开关内置采集与展示，保留各来源偏好。
- `usage.setSource` `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`：按目标态改单项（总开关关时亦可）。

均返回完整 `proto.UsageSettings`（`available`、`enabled`、`sources`）。`available:false` 只读展示（`--no-plan-usage` 停全部读取含直接订阅，`sources` 与 `usage.plans` 的 `plans` 均为空数组但不重置偏好；状态不安全/不一致也可禁写）。

##### 配置额度来源

- `proto.UsageSource` 含 `instanceId`、`provider`、`item`、仅展示 `label` 及 `enabled`（默认开启）。原样回传三元组（勿按 `label` 匹配或自造）。仅列曾上报项（不按提供方预填），停轮询保留已发现项；读失败清实时值保目录，成功上报整组替换（含空表）。
- **分组轮询：** 按 `(instanceId, provider)` 分组（如 Pi 与 Codex `openai-codex` 分组，同 Pi 下 Claude 与 Fable 共用 `anthropic`）。内置采集开启且可用时，无已知项则轮询发现，有已知项时任一开启即继续；关单项仅过滤内置底栏不改上游，全关停该组内置轮询。直接订阅 `usage.plans` 独立轮询**所有组**不受过滤（侧栏渲染无需直接订阅）。
- **校验与刷新：** 精确字段 + 布尔 `enabled`；缺失、重复、多余、大小写或类型错及未知三元组返回 `bad_request`（`instanceId`/`provider` `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`，`item` `[A-Za-z0-9._-]{1,96}`；来源校验先于禁用时的 `unavailable` 与保存失败 `backend`）。单连接限 8 个待处理请求，超出返回 `busy`。偏好或目录变化向所有已认证连接（含调用方，免订阅）发 `{"event":"usage.settingsChanged","data":{}}`（无变化不发、不含设置或读数）；展示中重查 `usage.settings`，勿依赖 `plugins.changed`。

#### 助手回复中的文件预览

仅用户点击后调 `fs.preview`：传本连接已订阅 `session`、当前 `bindingEpoch`（**0 必传**）与 `path`（不收草稿目录、不启动写者，回复前复验权限、订阅、目录和绑定）。

- `path` 可绝对或相对会话 cwd（≤ 4096 字节，允许 `..` 与隐藏段）；返回规范化相对路径（可 `../` 开头）。`cwd` 仅作解析基准而非访问边界：已认证且合订阅客户端可读 daemon 用户有权访问的受支持文件（含其他项目、状态目录与后端存储）。仅允许硬链接数为 1 的普通文件，路径禁止含符号链接。
- 扩展名须符内容：PNG/JPEG/GIF/WebP ≤ 8 MiB、单边 ≤ 16,384 像素、总计 ≤ 16,777,216 像素；UTF-8 HTML/SVG ≤ 1 MiB。返回不可信 Base64 字节（非 URL），禁止直访主机文件系统。Web 仅将 SVG 作图片显示，隔离展示净化 HTML（禁止脚本、联网与关联本地文件）。
- 参数错误或缺失返回 `bad_request`；不存在、受限或订阅/绑定失效统一返回 `not_found`；并发满返回 `busy`；`unavailable` 原因 `too_large`（超字节）或 `unsupported`（含内容或尺寸不合）。

#### 其他功能与兼容性

- **重载（`daemon.reload`，无参数）：** 重读 `mogud.json` 与已启用插件源码，仅应用 `plugins`（含 `plugins/config.json` 私有配置）、`planUsage` 与 `handoff.maxBytes`（调用方禁止传路径/源码/配置）。返回 `proto.ReloadResult`（运行插件 ID 含保留旧版 + 失败插件脱敏说明）。配置无效返回 `backend` 不改动，并发返回 `busy`。影响所有客户端（清状态再发 `plugins.*`），禁止自动重试；同本机 `SIGHUP`。
- **套餐额度（`usage.plans` / `usage.unsubscribe` / `usage.changed`）：** 返回全实例缓存额度（初可为空）并幂等订阅本连接，后续整表推 `usage.changed` 至 `usage.unsubscribe`（无参数）或断线。独立于[套餐额度设置](#套餐额度设置)且不过滤（无直接订阅者时仅内置采集维持轮询；官方客户端不订阅）。`view.PlanQuota` 含 `instanceId`、`provider`、可选稳定键 `item`（每窗口/点数独立不合并）、展示用 `short`/`logo`、可选 `windowMinutes`（一周 `10080`）、`credits`/`unlimitedCredits`，不含凭据、用户名或账号 ID。
- **账号（`accounts.list` / `accounts.unsubscribe` / `accounts.changed`）：** 同订阅模式；按实例和提供方列公开元数据 `driver`、`type`（`oauth`/`api_key`）、可选 `username`（用户名或邮箱对订阅者可见；密钥、令牌、账号 ID 与路径永不发送）。
- **主机辅助：** `models.preview`、`fs.dirs`（目录补全）。
- **Git 工作区（`fs.git`）：** 按目录查免会话；默认轻量状态，`withLines:true` 附改动文件数与增删行数，同目录共享 2 秒缓存。同文件同时暂存与未暂存计一次；`truncated:true` 时文件数为下限；仅 `linesKnown:true` 时省略行数按 0 计（合计暂存+未暂存文本差异，排除未跟踪文件与子模块）。
- **文件补全（`fs.files`）：** 传 `session` 用其工作目录，草稿留空传 `cwd`（不启动 Pi）。路径相对搜索根、目录以 `/` 结尾。默认忽略大小写子串匹配；请求并回显 `fuzzy:true` 时按有序子序列匹配且文件名优先（未回显按子串）。最多扫 20,000 条（非空模糊先排序后截取，空查询保留遍历序）；`limit` 缺省或 ≤ 0 默认 80，正数上限 2,000（满页继续输入应重查）。根目录可为符号链接，内部不穿行。同连接同根并发非空模糊共享遍历；过载返回 `busy`。仅显示对应标签最新输入结果。

### 错误

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `bad_request` | 参数无效 | 修正请求 |
| `conflict` | 历史修订号过期，或操作 ID 冲突 | 弃过期页并重同步；操作冲突按原 ID 查回执 |
| `unknown_method` | daemon 不认识该方法 | 视为不可用 |
| `not_found` | 句柄、对话框或文件不存在 | 会话句柄按 `logicalId` 重开 |
| `busy` | 会话或操作正忙 | 等待空闲；仅支持且确认时用 `force`（按 `logicalId` 删除不可绕过安全检查） |
| `read_only` | 无可用写者（不可用或忙；不检测其他进程写入） | 只读展示 |
| `backend` | agent 拒绝或执行失败 | 展示错误 |
| `unknown` | **结果未知**（超时、agent 退出） | **绝不自动重试**：可能已生效，交用户决定 |
| `internal` | daemon 内部错误 | 请报告问题 |
| `unavailable` | 无法提供数据，可选 `reason` 说明原因（见[分叉](#7-从某一轮分叉)） | 根据 `reason` 说明，勿当作操作失败 |

### 兼容性

- **只增不改：** 同版本内向后兼容新增方法、事件与字段，既有名称语义不变。
- **忽略未知：** 客户端必须忽略未知字段和未知事件。
- **缺省为零值：** 许多可选字段为空时省略，缺失按零值处理。
- **不兼容升版本：** 仅不兼容变更才提升 `proto.Version`（即 `daemon.info` 的 `protocol`）。

### 客户端负责什么

- **状态与协议边界：** 标签、草稿、滚动位置、布局与主题留客户端；其余经公开协议向 `mogud` 获取，不直读主机文件、不启动 agent（见[架构：传输方式与状态归属](architecture.md#传输方式与状态归属)）。
- **凭据即执行权：** 持设备凭据即可以 daemon 系统用户身份运行 agent 与工具，须像密码保管，严禁写入日志或可记录 URL。
- **公网保护：** TCP 虽全走[传输加密](#传输加密)，跨不可信网络仍须叠加可信 TLS 反向代理（`wss://`）或 SSH 隧道并配对。

### 完整示例

[最小客户端](../examples/minimal-client/main.go)仅依赖 Go 标准库、WebSocket 库与 `github.com/flynn/noise`，用于查版本、列活动会话（设 `MOGU_OPERATION_ID` 时查回执不提交），并转义标题、路径与错误中的控制字符。示例不实现 `/pair`，仅接受 `wss://` 或回环 `ws://`；另开终端启动 `bin/mogud` 按[配对流程](#连接)取设备凭据（PIN 与 `daemon.json` 私有 token 无效），在仓库根目录用 Bash 运行：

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

协议 `17` 在非测试 `internal/proto/*.go`（现为 [proto.go](../internal/proto/proto.go) 与 [routes.go](../internal/proto/routes.go)）中定义的全部方法、事件与错误码（由 `tests/check-docs.py` 校验）。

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
| 额度、账号各自订阅者 | [`usage.changed`、`accounts.changed`](#其他功能与兼容性) |

[错误码](#错误)：`bad_request`、`conflict`、`unknown_method`、`not_found`、`busy`、`read_only`、`backend`、`unknown`、`internal`、`unavailable`

## English

<a id="the-mogu-protocol-v17"></a>
<a id="the-mogu-protocol-write-your-own-client"></a>
[简体中文](#简体中文) · [Documentation](../README.en.md#documentation) · [Architecture](architecture.md#english) · [Protocol index](#protocol-index)

`mogu` (TUI), Web, and third-party clients all talk to `mogud` over the same public WebSocket JSON RPC v17 protocol, with no private API. Implementing a client requires only a WebSocket library, a JSON parser, and [transport encryption](#transport-encryption) over TCP — no Go or repository code.

**Reading order:**

1. **Connect:** [Connecting](#connecting) and [Transport encryption](#transport-encryption) (TCP `auth: 3` is independent of the JSON protocol version) → [Messages](#messages) → [Version check](#version-check) (no [feature negotiation](#feature-negotiation) needed in v17; version mismatches fail at handshake).
2. **Main flow:** [1. Discover](#1-discover) → [2. Get a session handle](#2-get-a-session-handle) → [3. Subscribe and follow](#3-subscribe-and-follow) → [4. Act](#4-act) / [Routed submissions](#routed-submissions) → [5. Answer dialogs](#5-answer-dialogs) → [6. Leave](#6-leave) / [7. Fork from a turn](#7-fork-from-a-turn).
3. **Read before writing:** [Routed submissions](#routed-submissions) and [Errors](#errors) — **never auto-retry** any write with an unknown outcome; on a lost submission reply, query the original `operationId`.
4. **Optional lookups:** extra features in [Other subscriptions and data](#other-subscriptions-and-data), methods/events/errors in the [Protocol index](#protocol-index), and a runnable client in [A complete example](#a-complete-example).

Authoritative wire types and patch logic live in [proto.go](../internal/proto/proto.go), [routes.go](../internal/proto/routes.go), [pairing.go](../internal/proto/pairing.go), [view.go](../internal/view/view.go), and [Snapshot.Apply](../internal/proto/apply.go).

### Connecting

| Endpoint | Auth | Purpose |
| --- | --- | --- |
| `GET /ws` | Device or embedded Web credential, proven inside the encrypted channel | Main protocol channel (one WebSocket per client) |
| `GET /pair` | Noise channel with a single-use invite | Pairing to obtain a device credential |
| `GET /healthz` | None | Liveness and version check: `{"ok":true,"protocol":17,"auth":3}` |
| `GET /` | None | Embedded Web UI (optional at build time) |
| `POST /web/local` | Same-origin request on an eligible listener | Temporary embedded Web credential |

**Listeners and transport rules:**

- Default listeners: `127.0.0.1:8765` and, if available, `[::1]:8765`, plus optional literal private IPv4 addresses via `mogud --listen` (comma-separated). Remotely, connect via `wss://` behind a trusted TLS reverse proxy, `ws://` through an SSH tunnel to loopback, or `ws://` directly to a private IPv4 listener on a private network.
- On TCP, `/ws` and `/pair` always run [transport encryption](#transport-encryption) (even over `ws://`; TLS or SSH is an outer layer). Never use plain `ws://` to a public address or hostname, and never follow redirects.
- The daemon's private token is never accepted over TCP. Upgrade requests with an `Authorization` header, URL query, or wrong subprotocol receive HTTP `401`. Revoking a device closes its open connections. JSON starts only after the handshake.

**Pair a device** (wire types in [pairing.go](../internal/proto/pairing.go)):

1. Run `mogud --pair` or `mogud pair open` on the host to print a single-use 43-character invite (`PIN:`), valid for at most 2 minutes.
2. Open `GET /pair` (replace trailing `ws` with `pair`), finish the [pairing handshake](#pairing-handshake), and send encrypted `{"version":3,"invite":"<PIN>","label":"<device name>"}`.
3. On `{"version":3,"state":"pending","check":"123456","expiresAt":<ms>}`, display the check code; after verifying it against the host, approve on the host.
4. Accept `{"version":3,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}` **only after `pending` on the same connection**, then connect to `/ws` with that credential.

Wrong PIN, exhausted attempts, cancel, expiry, or disconnect returns `{"version":3,"state":"failed"}` or closes without a reason.

**Where URLs and credentials come from:**

| Client | URL and credential rules |
| --- | --- |
| Remote / standalone Web | Pair for a credential; user supplies URL. Follow official `MOGU_URL` and `MOGU_TOKEN` environment variables ([Pairing and remote access](configuration.md#pairing-and-remote-access)). |
| Embedded Web links | `http(s)://host[:port]/#pin=…` derives `ws(s)://host[:port]/ws` from page origin; strip fragment before connecting. Explicit `#daemon=…&pin=…` wins; never fall back on invalid URLs. |
| Embedded Web local auth | `POST /web/local` (no query, plain text, `no-store`). Issuance and `/ws` require the same listener, port, and exact HTTP `Origin`: loopback (`localWebAutoConnect`, default on) requires loopback peer and listener IP or `localhost`; private listeners require explicit `trust@` and a literal private IPv4 host (may differ from bind IP under TCP forwarding). Never trust forwarded headers; anyone reaching an enabled listener can use it. Keep in memory, re-request on reconnect; expires with the listener, not a paired device. |
| Local TUI | No pairing; uses private Unix socket `<state dir>/daemon.sock` (`0600`) and private token from `<state dir>/daemon.json` (`0600`; fields `pid`, `url` [first loopback else first listener], `urls` [all listeners], optional `web`, `socket`, `token`, `agentDir`, `startedAt` — `Endpoint` in [proto.go](../internal/proto/proto.go)). Token is valid on that socket only; file is removed on clean daemon exit. |

**Message size limits** (per decrypted JSON message): daemon accepts `/ws` ≤ 16 MiB, `/pair` ≤ 1 KiB; official clients accept 128 MiB / 4 KiB.

<a id="network-transport"></a>

#### Transport encryption

`/healthz` reports `auth: 3` and `protocol: 17`; `/ws` rejects mismatched RPC versions at upgrade.

| Path | `Sec-WebSocket-Protocol` offer | Daemon selects | Framing and auth |
| --- | --- | --- | --- |
| Unix socket `/ws` | `mogu.rpc.v17` | `mogu.rpc.v17` | Private token in `Authorization`; unencrypted JSON text frames |
| TCP `/ws` | `mogu.noise.v1, mogu.rpc.v17` (exact order) | `mogu.noise.v1` | Noise-encrypted binary frames; **never fall back to plaintext** |
| TCP `/pair` | `mogu.noise.v1` | `mogu.noise.v1` | Noise-encrypted binary frames; **never fall back to plaintext** |

Notation: UTF-8 strings, `||` concatenates, `HMAC` is HMAC-SHA256. Both TCP paths use `Noise_NNpsk0_25519_ChaChaPoly_SHA256` with empty handshake payloads (48 bytes per handshake message: ephemeral key + tag). Timeout is 10 s; concurrency caps at 16 `/ws` and 4 `/pair` handshakes (excess gets HTTP `503`).

**`/ws` (paired device or embedded Web):**

1. `V = SHA-256(credential)` over the full `mogu_dev_…` string; pick random 32-byte `nonce`. Compute `tag = HMAC(V, "mogu.noise.v1/lookup" || nonce)`, `psk = HMAC(V, "mogu.noise.v1/key" || nonce)`, `prologue = "mogu.noise.v1/ws" || nonce || tag`.
2. Client → `nonce || tag || msg1` (112 bytes). Daemon matches `tag` against stored hashes and eligible temporary credential hashes; miss closes with `4401`.
3. Daemon → `msg2` (48 bytes). Client sends nothing more until `msg2` authenticates.
4. Client's first encrypted message is the raw credential (not JSON). Daemon checks `SHA-256(credential) = V`, replies encrypted `ok`, and for paired devices rechecks the current device list before requests (a device revoked mid-handshake may see `ok` then close). Send JSON only after `ok`. Stored hashes alone grant no access.

Close code `4401` is unauthenticated: show "credential not accepted", but **never** delete the credential, try another, or fall back.

<a id="pairing-handshake"></a>**`/pair` (PIN):**

1. Host encodes 32 cryptographically random bytes as 43 unpadded base64url characters. Accept canonical encoding only (trailing unused bits must be 0); decoded 32 bytes are `psk`, `prologue = "mogu.noise.v1/pair"`. Never use short codes or user passwords.
2. Client → `msg1` (48 bytes, no prefix). A complete message spends 1 of 5 shared window attempts (never refunded on failure or disconnect). Once verified, daemon → `msg2` (48 bytes).
3. After verifying `msg2`, send encrypted pairing JSON with the original 43-character `invite`. Close on failure; never fall back to the legacy 7-digit PIN.

**Records:** Independent Noise transport cipher per direction (counter nonces, empty associated data). Split JSON into ≤ 65,518-byte chunks, prepend 1 flag byte (`1` = more, `0` = last), and encrypt into ≤ 65,535-byte binary WebSocket messages; non-final chunks must be full. Empty messages, invalid flags, oversize messages, or decryption failure (tampering, replay, reordering, truncation) end the connection and discard its keys. Deliver only after every chunk authenticates.

**Security scope:** Protects PIN, credential, and every frame on the network path from eavesdropping and modification (fresh ephemeral keys per connection). **Does not protect:** traffic metadata (addresses, timing, sizes, path), `/healthz`, alterable browser pages (such as plain `http://`), or leaked credentials (revoke and re-pair). Hashes in `paired-devices.json` authenticate the daemon — holders can impersonate it to capture device credentials, so keep the file secret. Not independently audited.

### Messages

Every logical message is a JSON object (`Frame` in `proto.go`), carried in one or more [encrypted binary records](#transport-encryption) over TCP or one text frame on the Unix socket:

```text
client -> daemon   request    {"id":N,"method":"...","params":{...}}
daemon -> client   response   {"id":N,"result":...}   or   {"id":N,"error":{"code":"...","message":"..."}}
daemon -> client   event      {"event":"...","data":{...}}
```

- **Requests:** Client picks `id` starting at 1, unique per connection; send `"params":{}` when parameterless.
- **Responses:** One response per request with matching `id` (`result` or `error`; `"result":{}` when empty). May arrive out of order and interleaved with events; match by `id`.
- **Events:** Daemon-pushed without a reply; identified by `event`.

Example (one JSON frame per nonempty line; paths shortened):

```jsonl
{"id":1,"method":"daemon.info","params":{}}
{"id":1,"result":{"version":"0.2.1","protocol":17,"features":[],"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

#### Ordering

Frames on one connection are strictly ordered and state-consistent: snapshot replies precede later patches, and patches for one session carry consecutive revisions. Slow clients are disconnected; reconnecting and resubscribing is always safe.

### Version check

Call `daemon.info` first and compare `protocol` (`17`). Only incompatible changes bump it; within a version, methods, events, and fields may be added anytime. `now` (Unix milliseconds) corrects countdowns for clock skew; `/healthz` reports `protocol` unauthenticated. Optional `daemon.info.buildRevision` (short Git revision, `-dirty` if modified, omitted if absent) is informational — use `protocol` for compatibility.

#### Android Web updates

`daemon.webBundle` serves the embedded Web client over authenticated RPC only (older daemons return `unknown_method`, builds without Web return `not_found`, never fall back to HTTP):

1. Manual check sends `{}` → returns content ID `id` (shared with APK), display version `build`, native bridge `bridge` (currently `1`), lowercase hex ZIP `sha256`, and byte `size` (no `data`).
2. Verify `bridge` and `id`, show source and version (this code can access all saved pairings). Only after explicit trust confirmation, send `{"sha256":"…"}` on the same connection (`conflict` on mismatch; match adds standard base64 `data`). Re-check after disconnect or source switch.
3. Verify digest before install. Limits: ZIP ≤ 4 MiB, ≤ 256 files, ≤ 16 MiB extracted; contains local `index.html`, public files, and `assets/` JS/CSS, with no same-origin auth marker. The digest pins approved content, not an independent publisher signature.

#### Feature negotiation

Protocol 17 includes all current methods and events: `daemon.info.features` is `[]`, and optional `client.enableFeatures` returns `{"features":[]}` (no negotiation needed). Backend and route availability still vary. Handshake rejects version mismatches without downgrade.

### Typical client flow

| ID | Scope and use |
| --- | --- |
| Frame `id` | Match one request and response on this connection |
| `logicalId` | Reopen a session on the same daemon across reconnects |
| `session` | Temporary handle for subscriptions and actions |
| `operationId` | Look up the original submission receipt after a lost reply |
| `bindingEpoch` | Guard an action against a writer generation change |

#### 1. Discover

- `sessions.live`: running sessions (with an agent process).
- `sessions.list` `{"cwd"?,"limit"?}`: disk history, newest first; supports server-side paging and search ([Listing and reopening sessions](#listing-and-reopening-sessions)).
- `projects.list`: named project directories — pinned first, then `lastUsed` descending (ties keep stored order); all `projects.*` replies and `projects.changed` use this wire order without altering file order. References are `(name, dir)` (multiple names may share a directory); duplicates, ambiguity, or > 4 MiB writes return `bad_request` and preserve the list. `sessions.dirs` returns recently used directories.
- **Global push events (no polling):** `sessions.live` (full replace), `sessions.changed` (refetch `sessions.list`), `projects.changed` (full replace).

##### Listing and reopening sessions

`logicalId` is Mogu's persistent session ID (distinct from native IDs and temporary `session` handles); each new session maps to one native session on one backend instance. Listing, opening, and subscribing never start a writer.

- **Basics and reopening:** Read `logicalId`, optional `parentLogicalId`, `source`, `availability`, and per-instance `discovery` (`storage_changed` means another inode replaced the path, not `missing`). Page with `next` as `cursor` keeping the query unchanged; restart at page 1 on `unavailable/list_changed`. `refresh:true` rescans asynchronously (refetch on `sessions.changed`); directory discovery is independent of paging. `session.open` takes **either** `logicalId` (reopen) or `file` (explicit initial open).
- **Hidden sessions (`hidden:true`):** Marked on snapshots and `sessions.live`. Running hidden sessions stay in `sessions.live` without a normal sidebar row; if a hidden child needs approval or an answer, enter from the parent row or show an unnamed action if unavailable. Opening a request does not unarchive; hide/restore neither stops writers nor edits native history.

`sessions.list` query modes:

| Parameter | Behavior and constraints |
| --- | --- |
| `indexed:true` / `query` / `source` | Reads index and in-memory titles only, default 20/page (`query` or `source` implies `indexed`; otherwise 200/page with synchronous title reads). `total` counts all matches under directory filter, `hidden`, `query`, and `source` (including `0`). Never searches or persists transcript bodies; missing native names and previews backfill best-effort (even with an index alias): `titlesPending:true` means more hits may follow `sessions.changed` (bounded background budget on huge searches). Cursor binds filters and matches (`list_changed` restarts page 1). |
| `byLastUser:true` | Sorts by last confirmed user send descending (known first; unknown fall back to `modified` descending). Plain lists only (allowed with `indexed` and `cwd` or `projectCwd`; excludes `query`, `source`, `logicalIds`); keep sort fixed across pages. `byLastUser` `SessionSummary` and `sessions.live` `SessionInfo` may carry `lastUserAt` (Unix milliseconds, original dispatch time; omitted if unknown; unaffected by assistant output or turn completion). |
| `projectCwd` | Matches recorded `projectCwd` or actual `cwd`; excludes `cwd` and `logicalIds` (plain `cwd` matches exact working directory only; keep filters and page size fixed). Absent `projectCwd` on `SessionInfo`/`SessionSummary` defaults to `cwd` for Recents, current-project history, and live lists. `session.fork` inherits project; deleting a worktree keeps it; no ownership is inferred for independent native worktrees. |
| `delegatedBy` / `omitArchived` | Pages published direct children across projects including archived (pending creations excluded from pages and `total`); implies `indexed`, allows only `indexed`, `omitArchived`, `limit`, `cursor`. `omitArchived:true` requires `delegatedBy` and omits archived children except those with pending operations or delivery fences (which omit `lastDispatch`). Refresh on `sessions.changed`, restart page 1 on `list_changed`, and merge active or waiting children from `sessions.live`. |
| `logicalIds` | Batch-reads up to 200 visible, non-hidden summaries across projects without opening (combinable only with `indexed`); match by `logicalId`, ignore unrelated rows. |

**Delegated session display:**

- Optional `delegatedBy` on `SessionInfo`/`SessionSummary` names the parent's `logicalId` on the same daemon (unlike fork `parentLogicalId`, no shared history). Ordinary lists exclude direct children before counting and paging (except legacy children whose parent was permanently deleted, still carrying `delegatedBy`), and directory suggestions exclude all children; `logicalIds`, archives, and `sessions.live` retain them.
- Show live child activity and pending requests on the parent row; open a child by its own `logicalId`. Optional `lastDispatch` is the latest outcome (`completed`/`failed`/`interrupted`; omitted if unknown — prefer live activity and pending requests, as idle does not imply success). Optional `delegatedAt` (Unix milliseconds, first recorded link; never updated later) sorts merged paged and live subtasks ascending, breaking ties by `logicalId` ascending.

##### Renaming, deleting and hiding sessions

**Renaming and titles (`sessions.rename`):**

- Takes `logicalId,name` (or `file,name` if a public path exists). Sets only the Mogu index alias on every backend, even mid-run; never stops writers or mutates native history.
- Since protocol 15, `SessionInfo`/`SessionSummary` omit combined `name` and always return `indexName` (including a child's initial `title`), `nativeName`, and `title` (`""` if absent). Native renames update `nativeName` without touching `indexName`; `mogud` derives `title` from `indexName` → `nativeName` → first visible user text (only this fallback collapses whitespace and caps at 100 Unicode code points including ellipsis). Display `title` directly (localized placeholder if empty); `firstMessage` is a separate search preview; reconnect does not replay offline native renames.

**Pre-delete checks (`sessions.delete`):** Verifies ownership, pending operations, and confirms any attached writer is idle and released normally. Neither `file` nor `logicalId` deletion can use `force` to bypass busy runs or unresolved operations; refusal stops nothing (`busy` or `unavailable`, such as `writer_busy`, `native_mutation_unavailable`).

- **Delete only if still archived:** Send `sessions.delete {"archivedId":"…"}` (`logicalId` value) per confirmed row, omitting `file`, `logicalId`, and `force`. Rechecks archive state under the `sessions.restore` reservation; visible rows return `unavailable/delete_changed`. Normal native checks and `deleteAll` apply; **never retry with another addressing mode**.

| Error / reason | Meaning and action |
| --- | --- |
| `unavailable` / `hide_only` | Older Codex lacks delete support (or `deleteAll` missing), nothing deleted; ask separately to hide |
| `unavailable` / `delete_referenced` | Codex fork or attached thread still references history; ask separately to hide |
| `unavailable` / `delete_changed` | Membership or archive state changed; refresh and reconfirm |
| `unavailable` / `delete_partial` | Partial deletion (may emit `session.closed` / `history_changed`); deleted members are skipped — refresh and reconfirm for the rest |
| `unavailable` / `delete_unknown` | Uncertain outcome (may emit `session.closed` / `history_changed`); inspect native history, **never auto-retry** (Antigravity CLI also blocks writes and deletes until `mogud` restarts) |
| `conflict` / `subagents_changed` | Direct children or worktrees changed; refresh preview and reconfirm |

Full deletion removes the session from both regular and hidden lists.

**Per-backend native deletion:**

- **Pi:** `sessions.delete {logicalId}` deletes a single native Pi history on any Pi instance (`nativeDelete` signals session shape on rows without `file`, not readiness). Default Pi checks exact member, file identity, pending operations, and writer idleness.
  - *Cold reconciliation:* Without an open handle, after confirming scope `sessions.delete` may verify native history (cold-open rules) to settle `accepted/terminal_unknown` or lift an `acknowledged` submit fence — never starts a writer, resends input, or rewrites unacknowledged `unknown`; remaining unresolved operations still block deletion without rolling back verified receipts (`sessions.deletePreview` never reconciles).
  - *Missing `.jsonl`:* Original instance must verify the original storage root and confirm absence before permanent index removal (confirmed missing rows omit old path and signal `logicalId` via `nativeDelete`, or `archivedId` if archived; cached default Pi `file` works only when uniquely matching an unarchived row). List status, unreachable root, symlink, replacement file, or permission error is not proof; writers or pending operations block even with `force`. Success marks permanent deletion in the index, keeping ownership and receipts without deleting files.
- **Codex:** Rows/metadata with `deleteAll` require explicit confirmation to permanently delete **every native history and all Codex-spawned descendant threads**, then echo `{"logicalId":"…","deleteAll":"…"}` unchanged (omit `file`; do not infer scope from route).
- **Antigravity CLI:** Same `deleteAll` confirmation, warning the CLI may also remove spawned subagents. Passes only the selected full ID to `agy conversations clean --yes` (no preview, no store-wide idle check; with no attached writer, no separate native idle check). Existing sessions record deletion only if the command succeeds and the database is gone; archived sessions whose database is already missing skip the command and clear the entry only when no summary or upload directory exists for that ID. Failed commands may have partially removed data.

**Direct subagents and worktree cleanup:**

1. Permanent parent deletion always includes all direct children (`delegatedBy`, including archived sessions and native subthreads, not `parentLogicalId` forks). Call read-only `sessions.deletePreview` first with the same address (`file`/`logicalId`/`archivedId`) and `deleteAll`: returns `{}` if none, else `deleteSubagents`, `subagentCount`, and optional `subagentWorktreeCount`.
2. Show child and exclusive worktree counts in one permanent deletion confirmation and warn about loss of uncommitted and untracked files. Echo `deleteSubagents` unchanged with the same address and `deleteAll` (binds group and verified checkouts; a child added after an empty preview also triggers `subagents_changed`). Never auto-confirm when clearing the archive.
3. Daemon checks the whole group for busy writers, pending operations, and eligibility, then deletes children first and parent last (non-atomic: stop on `delete_partial`/`delete_unknown` and inspect).
4. A single `sessions.delete` (including `archivedId`) may set `removeWorktree` to the selected session's exact `cwd` after explicit confirmation (starts unchecked; never use the current tab's directory or archive-clear; controls parent's own worktree only; omit for individual subagents). Only `deleteSubagents` authorizes removing verified exclusive child worktrees (never shared parent directory).
5. Only after actual native history removal and complete session deletion does the daemon verify paths and Git membership against indexed `projectCwd`/`cwd`, exclude the main worktree, recheck child checkouts before parent, and run `git worktree remove --force` (skips shared or unverifiable directories; does not check local changes or delete branches). Returns `{}` without worktree cleanup; warn if `subagentWorktreesIncomplete:true` (some confirmed child removals unverified); read `worktreeRemoved` (`true`/`false`) only when `removeWorktree` was sent (`false` means session deleted, worktree skipped or failed including missing-history cases — do not retry session deletion).

**Hiding and restoring (`sessions.hide` / `sessions.restore`):** Take `logicalId`; find hidden rows via `sessions.list({"hidden":true})`. Hiding neither deletes native files nor revokes pending approvals for current subscribers (reply with current dialog ID and `bindingEpoch`). Deleting a hidden Pi session still verifies ownership, delivery state, and idle writer before stopping. After restoring, follow refreshed action grants.

##### Git worktrees

`worktrees.list {cwd}` checks only the given absolute directory on the daemon host (resolves symlinks, never walks up). Outside a checkout root (subdirectories, bare repositories) returns `{"worktrees":[]}`; else `{worktrees,defaultDir?}`, skipping bare, prunable, missing entries and unfinished checkouts locked with `mogu: checkout incomplete`. **Selected checkout comes first** (even if linked). Rows `{cwd,branch?,head?}` give resolved absolute path, short branch name (absent on detached HEAD), and commit hash (absent before first commit). `defaultDir` is `<state dir>/worktrees/` (normally `~/.config/mogu/worktrees`), not created by listing; omitted without a state directory (creation requires `path`). More than 256 other checkouts errors without truncating.

`worktrees.create {cwd,name,base?,branch?,path?,overwriteBranchHead?}` requires a checkout root, rejects at the limit, and returns the new worktree object directly:

- `name`: required nonblank single directory component, not `.`, `..`, or `.git`; no control characters in any parameter.
- `base`: defaults to selected `HEAD`, must resolve locally to a commit; `branch`: defaults to `name`, valid branch name, not `HEAD`, no namespace conflicts. Neither may start with `-`.
- `path`: defaults to `defaultDir/name`; clean absolute path that does not exist (even as symlink); after resolving existing parent symlinks, no `.git` segment and neither equal to nor inside any registered checkout of this repository.
- **Resetting an existing branch:** Default allows a new branch without upstream only. An eligible local branch returns `conflict` with full commit ID `branchHead`; warn resetting to `base` may lose unique commits, and only after explicit confirmation repeat identical parameters with `overwriteBranchHead: branchHead`. Changed tip, checkout in use (including `git rebase --update-refs`), or other conflicts block reset.

Creation makes missing parents and destination and checks out files (creates no project or session), disables Git hooks and fetching, and rejects if smudge/process filters cannot be ruled out. Daemon caps: 4 concurrent lists (5 s), 1 create (60 s); excess gets `busy`. Missing root `not_found`, invalid or over-limit `bad_request`, collisions `conflict`, Git or filesystem failures `backend` (no Git output leaked). Disconnect does not cancel an admitted create; failures may leave partial changes. On `unknown`, timeout, or lost reply, **never auto-retry or clean up** — re-list and inspect first.

#### 2. Get a session handle

`SessionInfo.session` can be reclaimed; persist daemon identity and `logicalId` to reopen.

- **Create or open:** Keep new routed drafts locally; pick an available route via `models.preview` and call `session.new {cwd,routeId,…}` ([Routed submissions](#routed-submissions)). For history, call `session.open {"logicalId":"…"}`. Both return `{"session":{...SessionInfo...}}`. Cold open starts no writer; reopening an active writer handle joins its live view without rereading history (a just-finished turn may arrive via later `Patch`).
- **Status and identity:**
  - `meta.working`: `turn` counts model calls in this run (not history turns; `0` = unknown, omit); when `lineOnly` is true, show stats on the working line only (request may end without a transcript item). For Antigravity CLI, `input` (including cache reads) and `output` are cumulative request snapshots, not deltas or context occupancy; final snapshot replaces live value. Usage never acknowledges delivery.
  - `SessionInfo.workingStartedAt` (optional, Unix milliseconds on daemon clock): in `sessions.live` for elapsed time without subscribing (adjust via `daemon.info.now`); absent when idle; daemon pushes no clock ticks.
  - `daemon.info.backends` (`map[string]view.BackendIdentity`, keyed by backend instance ID on that daemon): display-only `{name,short,logo}` (no credentials, storage roots, or raw config); scope to originating daemon. Before native history populates `SessionInfo.source`, optional `SessionInfo.backendId` names the owning instance (avoid inferring from models or treating as saved).
- **Read-only and binding changes:**
  - **No route selected** does not make an available session `readOnly`; stage a route locally.
  - **`readOnly`** means writer or session unavailable. If only the instance ID changed (same driver and storage root), verified history stays cold-readable by original `logicalId` (`source` may show the new instance and `availability` = `available`), but submitting on its route returns `unavailable/history_unavailable` and `session.handoff` returns `unavailable/handoff_unverified`; neither starts a writer.
  - **`unavailable/binding_changed`**: native binding changed during the request (during open, fails immediately if a writer or barrier prevents old-handle retirement). Reopen by `logicalId` and resubscribe; says nothing about delivery.

#### 3. Subscribe and follow

The chat projection omits identified internal parent reports and successful delegation tool activity, keeping user input, assistant replies, errors, and action requests; snapshots, patches, history pages, and chunks share it. Only visible user messages can be fork targets; never filter by text or shift indices for hidden native items.

`session.subscribe` `{"session":"<handle>","maxBytes":65536,"toolDisplay":true}` returns a **Snapshot** (`meta` = `SessionMeta`: status, model, `pendingOperations`, pending dialogs, Git status, etc.; `items` = `view.Item` list). Abbreviated:

```text
{"id":4,"result":{
  "revision":3,
  "meta":{"session":"X5ND…","title":"Fix the login bug","cwd":"/home/me/project","phase":"live","status":"idle","busy":false,
          "model":{"id":"fixture-model","provider":"test","contextWindow":200000},"thinking":"medium",
          "stats":{…},"working":{…},"messageCount":7, …},
  "items":[{"id":"e0/0","role":"user","text":"Hello","messageIndex":1}, …]
}}
```

A `user` item may carry `operationId` (string) when the current writer matches a submission: replace only the matching local echo once displayed (including after deferred loading). Never match by text or attachments (the backend may rewrite both); may be absent on reload; not a receipt, delivery proof, or fork cursor.

**Validate each `session.patch` in full before mutating local state** (on any failure, keep snapshot unchanged and **resubscribe**):

1. `windowReset` absent or false, `itemBase` ≥ 0 (default 0), `revision` == current revision + 1.
2. If `items` present, compute new tail from absolute `start`: reject `start < 0`, a gap after current end, or replacement ending before `itemBase`. Paged snapshots skip replacement items before `itemBase`; empty list truncates tail.
3. Validate `deltas` against **resulting** items: reject negative indices; skip nonnegative indices `< itemBase`; otherwise `index - itemBase` must locate a loaded item with matching ID, not a placeholder or tool summary.

Apply in order: replace `meta` wholesale → replace tail → append `text` and `thinking` for applicable deltas → advance `revision`. Reference: [`Snapshot.Apply`](../internal/proto/apply.go) (resubscribe on `ErrResync`).

Example (from revision 6 with `live-2/0` at index 8):

```jsonl
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":8,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

**Paged history and deferred loading:**

- **Budget and window:** `maxBytes` defaults to 64 KiB if omitted/0 and covers encoded items only (not `meta` or full frames). `itemBase` is the first item's absolute index (default 0); patch indices are always absolute (subtract `itemBase` locally). On `windowReset: true`, resubscribe with the same budget instead of applying. Clients at the same revision may hold different history lengths.
- **Earlier pages (`session.history`):** Call `{session,before,revision,maxBytes}` (`before` = `itemBase`, stop at `0`) → `{revision,itemBase,items}` for `[itemBase,before)`. Prepend only if session, revision, and boundary match; discard stale conflicting pages, never mix revisions.
- **Oversize placeholders and compact cards:** Oversize items arrive as `deferredBytes` placeholders (if cardless and space permits, optional plain `text` preview shows user start or assistant/tool tail; still a placeholder — never append deltas or splice into original). With `toolDisplay`, tool placeholders (including running tools) may carry compact `display` (no `detail`) plus `toolName`/`toolId` only when each fits whole (never truncated; card and `id` take priority; show compact card over older cached card while loading; without compact card, no tool identity).
- **On-demand chunks (`session.itemChunk`):** Pass `{session,index,revision,offset}` (absolute index, byte offset 0) → `{revision,data,next,done}`: base64-decode each `data`, concatenate bytes, follow `next` until `done`, then parse JSON (never mix revisions). `deferredBytes` is that exact assembled byte length including complete `display`.
- **Lazy tool summaries (`"lazyToolDetails":true`):** Finished tools (including tool-view ones) arrive as summaries (`toolSummary: true`, `toolHint`, short `text` preview, identity/status/source; no arguments, details, attachments, or thinking), budgeted by summary size (never `deferredBytes` placeholders; no full size advertised). Running tools stream within budget (if full replacement exceeds budget, a running tool may become a `deferredBytes` placeholder alongside later items, replaced by a summary when finished). Fetch originals on expand or raw details via the same `session.itemChunk`; cache until replaced by patch or resubscribe.

##### Declarative tool views

Pass `toolDisplay:true` on **every** `session.subscribe` (including resubscriptions), never on `session.history`/`session.itemChunk`; omitting yields no `display` even with active plugins. Snapshots, patches, pages, and reassembled full items may carry evaluated [`display`](../internal/view/tool_display.go), e.g. on a lazy summary:

```json
{"plugin":"review","genericDetail":true,"title":[{"text":"Review · "},{"text":"src/parser.go","code":true}],"badge":[{"text":"Approved","tone":"success"}],"blocks":[{"kind":"output","text":"No issues."}]}
```

- **Card top level:** `plugin` is an enabled plugin ID or reserved `@host` ([built-in templates](tool-views.md#worker-and-built-in-templates); never list or configure `@host`). Optional `expanded`, `title`/`badge` (span arrays), `blocks`, `timer:{startedAt,finishedAt?}` (Unix milliseconds; tick locally until `finishedAt`). Current cards set `genericDetail:true` (keep native details; never preload `detail` or named pages even on full items).
- **Spans and blocks:** Spans have `text`, optional `tone` (`default`/`muted`/`dim`/`accent`/`success`/`warning`/`danger`), and booleans `bold`/`italic`/`underline`/`strike`/`code`, concatenated in order. Block `kind`: `line`/`heading`/`text`/`field` use `spans` (`field` adds plain `label`); `code`/`output`/`markdown` use `text`; `section` uses `label`, nested `blocks`, initial `collapsed`; `list` uses `rows`; `button` uses `label`. `omitted` counts clipped lines or omitted matching rows.
- **Rows:** May include `spans`, `meta` (spans), optional `marker` (spans; if concatenated text is exact `[loading]` with no extra whitespace, render accent animated loader or static fallback regardless of tool name or `markerLabel`; literal elsewhere), `markerLabel` (plain screen-reader/hover label, not shown separately), `hint` (truncatable spans after title; does not change named view title), `timer`, and nested `blocks` (`collapsed:true` folds initially).
- **Rendering safety:** Treat all text as untrusted. Only `markdown` allows inline emphasis, bold, strike, and code; never execute HTML, links, terminal controls, or commands. Skip unknown kinds; keep real tool name, error state, and raw result access; fall back to ordinary rendering when missing or unusable; no client templates, callbacks, or bridge instructions.

**Paging and replacement:** Daemon evaluates the [active declaration](tool-views.md#english) on raw data (native payload and history remain authoritative). Encoded cards cap at 8 KiB (text truncatable; invalid/empty/over-budget dropped), count toward page budgets, and may be dropped to fit. Any summary or placeholder with an actionable card supports named reads; `session.itemChunk` still fetches the raw item, not the named page. Never merge prior displays; output changes can turn appends into tail replacements, and plugin edits/disables can refresh loaded items; honor `windowReset` and invalidate full caches as usual.

**Read one named view (`session.toolView`):** Requires `toolDisplay:true` on this connection's subscription and user action on a card row or button (never on history load or render). All 4 fields required: `session`, current `bindingEpoch` (**even zero**), `item` = parent `view.Item.ID` (wire `id`, not `toolId`), `target` = opaque `action.id` (never row index, `key`, or page name). Example:

```jsonl
{"id":31,"method":"session.toolView","params":{"session":"X","bindingEpoch":0,"item":"item-7","target":"opaque-target"}}
{"id":31,"result":{"open":{"container":"inspector","title":"Task 0","blocks":[{"kind":"text","spans":[{"text":"Tests passed"}]}]}}}
```

- **Server rules:** Read-only snapshot (no new subscription, no Lua callback, no writer start); rechecks subscription, history access, and epoch on every read, locates unique parent in full native snapshot, and re-evaluates card (`target` binds registry generation, session, parent, named view, stable key; epoch checked separately). Missing fields return `bad_request`; inaccessible/stale return `not_found`; total encoded result caps at **64 KiB** (text truncatable; `unavailable` with `budget_exceeded`/`too_large`). `open` is a read-only `container:"inspector"` [PluginView](#plugin-command-panels).
- **Client refresh and recovery:** While open, coalesce parent updates, avoid duplicate concurrent reads on slow links, and discard superseded target/binding replies. After reconnect, resubscribe first and reread only for the same daemon, logical session, plugin, and parent with a unique matching row/button `key` using the **current** target and epoch; on missing/ambiguous identity, expiry, or failure show unavailable or native details; never guess by position or replay `plugins.run`.

**Usage is not display data:** A Pi [usage declaration](tool-views.md#usage-projection) feeds `meta.working` even without `toolDisplay`; use daemon totals without double-counting card numbers. Built-in `@host` templates never count usage; without an enabled declaration (e.g. Pi Worker example), tool-detail usage is not counted.

##### Native Codex file changes and unknown items

- Full `fileChange` `view.Item.arguments` is an array of paths and diffs; newer daemons add `kind` (`add`/`delete` put full source in `diff`; `update` gives unified diff plus optional `kind.move_path`, preserving original path). Older entries without `kind` still display supplied patch text.
- `details.status` distinguishes declined, failed, or interrupted changes (check item result and error flags before claiming success). Live patches may be replaced during approval; when `details.deferred` is true, wait for history to supply large patches. Terminal items with no text output may carry short `text` with `details.summary` set (omittable when showing structured results). Lazy summaries still require loading full items for diffs.
- Each unrecognized native history item keeps one `custom` row with `[unsupported Codex item]`, a safe short type tag, and its 1-based turn position; no raw payload is exposed.

##### Session extension views

Current daemons do not populate `SessionMeta.extensions` from `tool_result` or `extension_state`; tool cards do not rely on it. This optional ordered array goes only to session subscribers (no extra subscription): first snapshot may omit it; new `meta` replaces wholesale (absent = clear); patches without `meta` keep it. Example:

```json
{"key":"demo.progress","renderer":"todos","revision":2,"data":{"steps":[{"id":"a","goal":"Check fixtures","status":"in_progress"}]}}
```

`key` identifies the stream; local plugin declarations pick `renderer` (never payload). Skip unknown renderers and invalid views. Official Web/TUI display none (including `todos`); retained for compatibility and third-party clients. Valid `todos` has a `steps` array with unique nonempty `id`, nonempty `goal`, and `status` in `pending`/`in_progress`/`completed` (`[]` = no steps). Treat all text as untrusted plain text.

#### 4. Act

Use [`session.submit`](#routed-submissions) for routed input. Offer only actions granted by latest `meta.actions`; echo displayed `target` (`phase`, `bindingEpoch`) on commands, compaction, handoff, and fork to reject stale requests. Progress arrives via patches (which may precede the RPC response).

| Method | Params | Effect |
| --- | --- | --- |
| `session.abort` | `{"session","bindingEpoch"?,"operation"?}` | Stop the current run. Even pure Pi handles may pin `bindingEpoch` and running `operation` (mismatches stop nothing, returning `unavailable` with `stale_binding`/`stale_operation`; omitting both targets the current run). Returns `{}` or `{"draft":string}` to caller only: after an acknowledged stop, Pi may return unprocessed steering and follow-up text (in that order, separated by blank lines) — prepend before the same editor's draft for manual review, never auto-submit; receipts stay unchanged. |
| `session.compact` | `{"session","instructions"?,"target"?}` | Compact context on an active, idle, published writer (cold sessions and unpublished drafts return `unavailable` without starting a writer). Pi accepts optional `instructions`; omit for Codex. Max 1 active per session; concurrent requests return `busy` immediately without queuing; succeeds only after completion. |
| `session.models` | `{"session"}` | List models on the session's owning backend instance |
| `session.handoff` | `{"session","targetBackend","target"?}` | Prepare a read-only redacted Markdown handoff draft for another ready backend instance ([Handoff disclosure](#handoff-disclosure)) |
| `session.commands` | `{"session","target"?}` | List slash commands offered by the session's owning agent |

**Command completion (`commands.preview`):**

- **Drafts:** When the selected or default available route has `commandPreview: true`, call `commands.preview {"backendId","cwd"}` (instance ID and absolute directory); both it and `session.commands` return `{"commands":[{"name","description"?,"source"?}]}`. May start a temporary process and load project extensions, but never creates or wakes sessions or sends prompts; discard stale lists and late replies on instance, directory, binding, or connection changes; failures never affect built-in or plugin commands.
- **Existing sessions:** Require `meta.actions.commands`. Live sessions use `session.commands` (following latest grant even mid-reply); cold sessions may use `commands.preview` only when route matches owner, then wake and recheck with targeted `session.commands` before explicit execution (keep draft if unavailable, never send as plain message).

##### Routed submissions

Protocol support does not verify login, model availability, or handoff permission.

**Choose a route and create a session:**

- Read `routes` from `models.preview` for drafts and `session.models` for existing sessions (owning instance only); treat `routeId` as opaque. For a new draft without explicit selection, TUI and Web each look for the user's last manually selected `routeId` on this daemon among `available: true` routes, else pick the first available in response order without overwriting the saved choice (handoff drafts restrict both to `targetBackend`). Never silently replace an explicit selection.
- Create via `session.new {cwd,routeId,thinking?,projectCwd?}` (no client operation ID). On failure or lost reply, preserve project, worktree, text, and images for manual retry — **never auto-replay `session.new` or submit without a session identity**.
- For a linked [Git worktree](#git-worktrees), set `projectCwd` to the selected project checkout root (absolute) and `cwd` to the other checkout's canonical path from `worktrees.list` (ordinary sessions omit `projectCwd` or set equal to `cwd`). Before starting a writer the daemon verifies `cwd` is still a distinct registered worktree for that project (`bad_request`, no session created; does not lock external Git or filesystem; no rediscovery needed on first send).
- Store model, thinking, and speed preferences on the client (no cross-client coordination). Send an available `routeId` on every `session.submit`; `thinking` from `routes[].thinking`; attach images only if `routes[].images` is true; `session.submit.speed` from `routes[].speeds` **only when starting a new turn** (omission inherits backend; `normal` requests standard speed; writer rechecks before sending). Live `SessionMeta.model`/`SessionMeta.thinking` reflect backend state, not preferences; `SessionMeta.speed` appears only when verified live.
- `unavailable/model_catalog_timeout` and `unavailable/model_catalog_unavailable` mean the catalog could not be checked (unlike `route_unavailable`, not proof the model disappeared); no fallback or auto-resend.

**Submit an input:**

- `session.submit {session,operationId,routeId,text,images?,speed?,handoff?,thinking?}` sends directly on the owning instance. Set `handoff:true` when submitting a prepared handoff draft so notifications omit `turn.input` without parsing Markdown.
- Check hints published at current `revision`: `switchState` (`preparing`/`dispatching`/`blocked`/`unknown`; if absent, infer neither state nor write permission); `activeRoute` and `activeThinking` (mid-run sends must match both exactly including omission, and omit `speed`). Mismatches or non-injectable busy states reject before writing without changing settings.
- Idle starts a turn; running injects natively (no general guarantee of hitting a specific turn). Daemon never queues input, even on abort. If a Pi extension command or input hook handles input (`handled`), the operation becomes `completed` immediately with no history entry. Cross-instance continuation uses explicit [`session.handoff`](#handoff-disclosure) instead of rewriting receipts.
- **Per-backend steering:** Codex uses `turn/steer` (`expectedTurnId`); Pi uses `streamingBehavior: 'steer'` (native `queued` means backend acceptance, not a Mogu queue; mid-run `started` without turn ID does not inherit prior turn outcome and may stay `accepted/terminal_unknown`); agy sends another `session/prompt` in the same session (independent RPC results).

**Send and restore input** (clear composer on `Enter`/Send; neither client auto-acknowledges or auto-retries):

| Case | Client behavior |
| --- | --- |
| Failure before attempting `session.submit` (e.g. `session.new`) | Restore locally, overwriting any new draft in the same tab without prompting |
| Local submission with unknown delivery | Web and TUI warn once and restore original text, images, and handoff draft (missing lookup alone triggers neither warning nor restore) |
| Confirmed non-delivery (`session.submit` rejection `Error` or terminal `failed`/`interrupted_unsent` `OperationStatus` with `notDelivered:true`) | Restore and show reason once (even after an uncertainty warning); duplicate receipts must not overwrite later edits. `notDelivered` is an optional `boolean` — **never infer from reason names, transport error text, or state** |
| Accepted, then unknown outcome or turn failure | Warn once on unknown outcome; neither case restores input |

**Receipt recovery and cold reconciliation:**

- `operations.get` and `operations.acknowledge` cover `session.submit` receipts only (internal creation IDs return `not_found`). After reconnect, query `operations.get {operationId}` with the **original `operationId`**, reopen by `logicalId`, and watch `session.operationChanged`. Identical replays return existing state; different payloads return `conflict`. Recovery never resends input.
- States: `accepted`, `completed`, `failed`, `interrupted_unsent`, `unknown` (`accepted` with `terminal_unknown` does not prove completion). Operation replies, `session.operationChanged`, and `meta.pendingOperations` may include nondecreasing `seq` per operation ID (ignore lower values; if absent/0 on either side, use prior handling). `operations.acknowledge {operationId}` only records user awareness — never resends, lifts the tail fence, or grants another write.
- Read-only recovery example: [minimal-client](../examples/minimal-client/main.go) with paired settings and `MOGU_OPERATION_ID` set to the original ID (verifies matching `operationId` and nonempty `state`; never submits). An old server, lookup error, or `not_found` is not retry permission; see [backup and restore](configuration.md#backup-and-restore) before changing server versions.
- **Write barriers:** `unavailable/reconciliation_required` blocks before dispatch; `unknown/reconciliation_required` means receipt unconfirmed after registration (backend may have accepted) — check original `operationId`, never auto-resend. `pendingOperations` and `switchState` may stay uncertain, but neither an earlier uncertain submit nor its acknowledged tail fence alone blocks a fresh `session.submit` with a distinct `operationId` (writer safety, creation checks, and other-operation guards still apply).
- **Cold reconciliation** (checks receipts against actual native session and holds idle proof through commit):
  - **Pi:** Verify member, file identity, and stable branch. For `accepted/terminal_unknown`, distinct consumed user records must match dispatch order in one run on the active branch (never borrow later independent dispatches, skipped branches, or ambiguous assignments); user timestamps must be ordered and ≥ dispatch time (registration time if missing), and tail assistant time ≥ them and not in the future. `stop`/`length` → `completed`, `error` → `failed/turn_failed`, `aborted` or verified idle with insufficient evidence → `failed/interrupted` (not proof of non-completion or non-delivery; native history is authoritative). Unreadable history (including branch file > 512 MiB or single JSONL record > 256 MiB) keeps the fence.
  - **Codex:** Reconcile by persisted turn ID (never guess from thread tail). After writer exit and verified cold readback: `completed` → `completed`, `failed` → `failed/turn_failed`, `interrupted` or nonterminal → `failed/interrupted`. Missing turn or success contradicted by the turn's error cannot settle; thread-level `systemError` proves neither turn outcome nor idle.
- Readable idle history lifts an acknowledged submit fence (acknowledgement alone cannot) and never rewrites unacknowledged `unknown`. Settled sends leave `meta.pendingOperations`; acknowledged receipts stay `acknowledged` and may leave `meta.pendingOperations` before the fence lifts. Once verified with no other barrier, new input may proceed; old input is never resent.

##### Handoff disclosure

A logical session permanently belongs to one instance; submitting another instance's route to a writable session returns `unavailable/handoff_required` (changing instance ID does not transfer write access; see [Get a session handle](#2-get-a-session-handle)). When `meta.actions.handoff` is `true`, call `session.handoff {"session","targetBackend","target"?}` to read a verified, consistent source snapshot returning `{"targetBackend","cwd","projectCwd"?,"text"}` (bounded Markdown ending with `## Current Request`):

1. **Strictly read-only:** Never starts a destination writer, creates a session, submits a prompt, or modifies the source session. Max 1 concurrent per session (`unavailable/handoff_busy`), bounded server-wide and cancelled on requester disconnect or session exit.
2. **Explicit user submission:** Verify returned `targetBackend` matches request, populate editable New session draft with `text` (prompt before overwriting unsent input), and pin `targetBackend` plus `cwd`/`projectCwd` without falling back to another backend. Only after explicit user submit call `session.new` and `session.submit` (`handoff:true`) on the target backend; render first message as an ordinary user message.
3. **Redaction and refusals:** Silently masks common credential values while keeping ordinary words; if line continuations or escapes make a credential boundary ambiguous, that historical message becomes `[redacted]`. Refusals return `unavailable` with `handoff_unsupported`, `handoff_target_unavailable`, `handoff_busy`, `handoff_empty`, `handoff_budget`, `handoff_credential_material`, `handoff_unextractable_text`, `handoff_unverified`, or `cwd_changed`.

#### 5. Answer dialogs

**Basic dialogs and events:** Pending questions appear in `meta.dialogs` (`Dialog`: `id`, `method` = `select`/`confirm`/`input`/`editor`, `title`, `message`, `options`, `timeoutMs`, …). Pick UI by `method` (`title`/`placeholder` are display-only, not protocol). Answer via `session.dialog` with one-time `dialog` ID and `bindingEpoch` (never native request ID):

```json
{"id":9,"method":"session.dialog","params":{"session":"X5ND…","dialog":"<dialog id>","bindingEpoch":1,"value":"Option A"}}
```

Use `value` (`select`/`input`/`editor`), `confirmed` (`true`/`false` for `confirm`), or `"cancelled":true` (any). First subscriber answer wins and clears it from all clients. `session.editor` sets input text; `session.notify` (`session`, `level` = `info`/`warning`/`error`, `message`, optional `code`/`params`) enables localization (`message` is always fallback; show `params` verbatim; codes in `internal/view/notice.go`, additions do not bump protocol).

**Questionnaires (`questionnaire`):** `select`/`input` may carry `questionnaire` (Codex `item/tool/requestUserInput` and Antigravity CLI ACP `elicitation/create` `mode: "form"` both map here; `input` `options` are suggestions, `select` requires an offered label; unsupported requests like secret/password fields, URL forms, or complex nested schemas are rejected; async assistant messages never open dialogs or send input):

- Optional top-level `message` gives cross-page context; `questions` holds tabs, prompts, optional `optionDescriptions`, and saved answers; 0-based `active` (`active` == `questions.length` is review when > 1 question; single-question forms have no review page and keep `active = 0`).
- One action per `session.dialog`: `"page":0` (switch without saving) or `"answer":{"choices":["Option A"],"custom":["My answer"]}` (save active question: exact options in `choices`, raw text in `custom` — forbidden when `noCustom: true`; single answers = 1 entry, `multiSelect` ≤ 64 distinct entries; `optional: true` accepts `"answer":{}` to skip/clear, required rejects empty). Each step broadcasts a fresh dialog ID (first answer wins).
- Single-question forms submit directly on save (validation failures re-issue with fresh ID and `problem`). Multi-question review shows all answers and allows edits; incomplete/invalid omits `submit` and shows `problem`; send review's `submit` string as `value` only after explicit confirmation (never preselected). Cancel discards batch; plain `value` per question remains valid.

**Native request safety:** Subscribe first; send displayed `bindingEpoch`, opaque dialog ID, and explicit choice; after reconnect use the fresh snapshot and never replay old answers. Withdrawn, expired, or replaced requests cannot be approved (including Pi runs already settled during writer startup, even if a native ID is reused). Re-offer with a fresh ID only when proven unwritten and still pending; `unknown` never permits retry. Routed Pi errors expose fixed classifications only (no raw native text in replies or `session.notify`). Codex deadlines cover lock wait and pipe write; timeout may send denial; never repeat a grant when delivery is uncertain.

**Session trust (`trustSession`):** Supported native Codex and Antigravity CLI approvals (`confirm`/`select`) may carry `"trustSession":true`. Offer non-default **Trust this session**, sending `{"session","dialog","bindingEpoch","trustSession":true}` without `value`/`confirmed`/`cancelled` (unadvertised or malformed grants are rejected). Separate from Codex's native per-command/host choices (Antigravity CLI persistent options like `allow_always` are never exposed or sent).

Only after the current one-time approval succeeds does the daemon grant in-memory trust for that logical session (never persisted or shared across sessions), auto-submitting one-time approvals for eligible pending and future approvals across clients and idle writer reopens until daemon restart or session deletion. Excluded: claimed/withdrawn/expired requests, ambiguous multi-`allow_once` or malformed prompts, out-of-turn requests, Codex MCP tool approvals, ordinary questions. Commands, network access, file edits, and permissions can affect resources outside the working directory. Persistent rules live only on the daemon host in [mogud.json](configuration.md#mogudjson), precedence: top-level `trustAll`/`trustedDirectories` (highest, all opted-in backends) > `backendTrust.<kind>` (`trustAll`/`trustedDirectories`).

#### 6. Leave

- **`session.unsubscribe` `{"session"}`:** Drops this client's subscription; neither unsubscribing nor disconnecting stops tasks or resets idle timers.
- **`session.close` `{"session","force"?}`:** Stops the agent for **every** client (busy requires `"force":true`).
  - *Epoch guard:* Even pure Pi handles may pass `bindingEpoch` on forced close (mismatch returns `unavailable/stale_binding` without stopping; omitting keeps unguarded behavior; a forced close overtaking an ordinary Pi idle check makes the ordinary close return `unavailable/stale_binding`).
  - *Concurrency and queues:* Concurrent closes during writer release or `logicalId` native deletion return `unavailable/binding_closing`. While a forced close awaits process exit, other subscribers can read history but writes are refused. During orderly shutdown (including idle release), up to 32 requests (16 MiB parameters) for that session wait and answer in order after exit; excess gets `unavailable/binding_closing` (other sessions unaffected). The same 32 / 16 MiB cap applies while waiting on index reads or unhandled requests on a busy session (excess gets `busy`).
  - *Cleanup:* Cleanup failure returns `unavailable/cleanup_pending` and keeps the write barrier; unconfirmed in-flight sends remain uncertain and are never auto-resent.
- **Automatic idle release:**
  - *Thresholds and rechecks:* Reaps foreground-idle writers even with subscribers (default `2h` idle; when > `20` writers are idle daemon-wide, prefers longest-idle ≥ `1h`; `--idle-timeout=0` disables both; subscribing or reading history does not extend the timer). Rechecks foreground runs, pending dialogs, and unsettled operations, retaining the writer if uncertain.
  - *Backend checks and cold phase:* Ordinary close and auto-release also check Codex command lifetimes and loaded threads (uncompleted commands, busy children, or inconclusive probes retain the writer without blocking foreground settlement; Pi RPC lacks a general background task list and checks do not parse tool output, so protocol-invisible jobs may be interrupted). Session leaves `sessions.live`; saved-session subscribers keep the handle in `cold` phase until the next write starts a new writer.
- **`session.closed` / `daemon.shutdown`:** `session.closed` invalidates the handle (e.g. deleted or empty session stopped; discard stale handles on `not_found`); `daemon.shutdown` stops the whole daemon for all clients (explicit administrative action only).
- **Restoring the view:** [Reopen](#listing-and-reopening-sessions) by `logicalId` → resubscribe and replace snapshot → query pending receipts by original `operationId` (never replay inputs).

#### 7. Fork from a turn

**Codex:** Pass the full user item ID from the transcript (not a native turn ID):

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"<user-item-id>"}}
```

Uses `thread/fork` + `lastTurnId` to retain history through the completed native turn (requires backend support and verified single Codex history ownership). Cold result returns `nativeId`, `name`, `cwd`, `turn`, empty `file`/`parentFile`, new `logicalId`, and source `parentLogicalId`; verify parent match and cold-open via `session.open` with only `logicalId`. History lists group forks under parents.

**Pi:** Requires visible, compatible session, owner fork grant, and verifiable current branch history; `entry` is the turn's user item `id` (the part before `/` suffices):

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

- **Latest user message:** Session must be idle; copies the entire saved branch even without a reply, after abort/error, or with unresolved tool calls.
- **Earlier user message:** Stops before the next user message; requires a completed assistant reply and no unresolved tool calls.

Writes a sibling file (`0600`, never overwrites) with `parentSession` (source path) and `moguFork` in its header, named `[n]<source name>` (`n` increments per project). Source session stays untouched (read-only; only `get_entries` sent; running turns continue); starts no agent and returns no handle. Open by `logicalId` if present, else `file`; every connection receives `sessions.changed`.

Both Pi and Codex support cold forking: Pi reads through a resident writer when present (letting earlier completed turns fork while a later one streams), else reads the file directly. A busy native writer reported by the backend returns `read_only` (other processes' writes are not detected). Common `unavailable` reasons:

| `reason` | Meaning |
| --- | --- |
| `unsupported_fork` | Session or backend does not support this fork |
| `delivery_unknown` | Fork may have been created; check history, never auto-retry |
| `fork_busy_turn` | Turn is still running (latest turn can fork once idle) |
| `fork_incomplete_reply` | Earlier Pi turn lacks a complete reply or has unresolved tool calls, or selected Codex turn did not succeed |
| `fork_changed` | Conversation changed while reading, or compaction/writer open is active (concurrent `session.fork` immediately returns `unavailable`/`fork_changed` rather than `busy` without queuing); reselect |
| `fork_no_turn` | `entry` is not a user message of this session |
| `fork_failed` | Reading source or creating fork failed; see `message` |

### Other subscriptions and data

Optional capabilities that do not require an open session (prompt-only scripts can skip all of them); on any settings write with an unknown outcome, refetch the snapshot and never auto-replay. Look up methods in the [Protocol index](#protocol-index).

#### Plugin commands and shared blocks

- **Command list:** `daemon.info.pluginCommands` lists qualified `pluginId.command` names (omitted = `[]`). Changes push full replacements via `plugins.commandsChanged` to all connections (`{"commands":[]}` clears); apply events after `daemon.info` in order:

```json
{"event":"plugins.commandsChanged","data":{"commands":["demo.inspect"]}}
```

- **Run (`plugins.run`):** Pass qualified `name` and optional plain-text `args`; result goes to caller only. Show `notify` as a notice and `editor` as an unsent draft (never auto-submit or run as a command); timeout, error, or disconnect leaves outcome unknown — never auto-resend.
- **Client slash resolution:** Plugin IDs match `[a-z][a-zA-Z0-9_-]{0,31}`, local names `[\p{L}\p{N}_-]{1,32}`, case-sensitive (e.g. `notes.记录`). Wire uses `id.name`; official clients accept `/name [args]` or `/id.name [args]`. Precedence: client built-ins > plugin > Pi. Ambiguous short names keep draft unsent and prompt `/id.name`; reload-removed names stay reserved on the current connection only (after reconnect, unknown slash commands may go to Pi). Always intercept legacy `/plugin:id.name` even if unknown so its arguments never become a prompt.
- **Shared blocks and inline styles:** [Command views](#plugin-command-panels), [session summaries](#session-summaries), and tool cards share [`DisplayBlock` and `DisplayRow`](../internal/view/tool_display.go) (no templates). Text blocks use `spans` or `text`; `section`/`list` nest blocks; `meter` has `percent` 0–100 (keep 0) and Unix milliseconds `resetAt`; `table` holds a rectangular string matrix in `table`; only containers use `tabs`. Keep tab selection and folds local using stable `key` values, not positions.
  - Row `checked` is a read-only boolean (absent = not a checklist row, `false` = unchecked); neither `checked` nor styling grants actions. `action` (`DisplayAction`: `id`, `label`) is used only by declarative tool views (`session.toolView`); no plugin sidebar card actions or secondary row action arrays exist.
  - On panel/summary `heading`/`text`/`meter` blocks, `spans` decorate `text` only; on quota footer detail rows they decorate `value` only (plain fallback always kept; titles, buttons, table cells, and numbers unchanged; never creates actions or alters `checked`). Example `{"text":"OK","spans":[{"text":"OK","bold":true,"tone":"success"}]}`: accept 1–64 nonempty fragments only when their concatenation equals the exact sanitized fallback, else show fallback. Styles: `bold`/`italic`/`strike`/`underline`/`code`; `tone`: `default`/`muted`/`accent`/`success`/`warning`/`danger`. Only the daemon parses explicit Lua inline `markdown`; clients render untrusted literals (no Markdown, HTML, CSS, or ANSI). Adds no feature flag or RPC.

#### Plugin command panels

From a subscribed session, `plugins.run` may include `session` and displayed `bindingEpoch` together (even zero); omit both on drafts:

```json
{"id":23,"method":"plugins.run","params":{"name":"demo.inspect","session":"s1","bindingEpoch":0}}
```

- Returns `proto.PluginRunResult` to caller only: optional read-only `open` is a [`view.PluginView`](../internal/view/tool_display.go) (`container` = `modal`/`inspector`, `title`, `blocks`, ≤ 256 KiB JSON); registers no actions or session/subscription state.
- Display only while the originating view is still active using native controls (local browse/select/scroll, no plugin code); ignore unsupported views without losing `notify`/`editor`; discard late replies after navigation, binding change, or disconnect; never rerun a command to reopen.
- The [optional snapshot](plugins.md#command-panels-and-snapshots) is Lua input, not a client field (clients cannot select a provider or supply arguments; daemon checks subscription, epoch, and history access; command may return a fallback if unavailable).

#### Session summaries

- `daemon.info.pluginSummaries` lists registered `proto.PluginSummary` entries (`id` = `pluginId.name`, single-line plain `title`, optional `emptyText`, `countRows`; no bodies/actions; listed even without data). Offer panel whenever non-empty (including drafts); replace wholesale on `plugins.changed.summaries`; fetch data only when registered and session is subscribed.
- Merge cards by ID in registry order. On drafts or missing cards after a successful read, show registered `title` + optional `emptyText` (omit section if unset; never show placeholders on request error). `countRows:true` shows a single list's total row count (including omitted; zero on placeholder) instead of progress.
- `session.summary` `{session, bindingEpoch}` (zero required; read-only, no new subscription): missing fields return `bad_request`; unsubscribed, no history access, or stale binding returns `not_found`. Returns `{revision, cards}` (≤ 256 KiB), replacing all read-only `view.PluginCard` entries (`id`/`title`/`blocks`, `text` may be empty; `cards:[]` clears).
- `plugins.summaryChanged` sends `{}` to all authenticated connections (stale hint only, no session data). Read on open, coalesce with session updates while open, discard replies for a prior session, binding, or registry.

#### Sidebar quota footer

- Optional `daemon.info.quotaFooter` ([`view.QuotaFooter`](../internal/view/plugin_cards.go)) is fixed below the sidebar by the daemon's built-in quota tracker (independent of plugins) and belongs to the sidebar workspace's daemon host, not the active conversation's host. `title` is fixed `"QUOTA"`; compact readout with hover preview and click/tap pinned popover (all local, no RPC). Omit when absent; never fall back to `usage.plans`.
- **Meters (≤ 8 `view.QuotaMeter`):** `{"label","short"?,"logo"?,"percent","tone"?,"resetAt"?}`. `percent` 0–100, `tone` empty/`"warning"`/`"danger"` (color only by `tone`), `resetAt` Unix milliseconds (daemon clock). Optional `logo` is a trusted symbolic asset ID `[a-z0-9][a-z0-9-]{0,31}` (never raw SVG or URL): Web resolves locally bundled artwork only (neutral logo above percentage on compact footer and detail popover; unknown/absent falls back to neutral gauge icon), while TUI renders nonempty `short` before the percentage (omitting in ultra-narrow widths).
- **Details (`details`, ≤ 64 `view.QuotaFooterDetail`):** Shown only after meters in that popover (never inline or borrowed). Single-line `label` (≤ 128 bytes), `value` (≤ 64 bytes), optional `spans` on `value` only, and optional row `tone`/`resetAt`. Details-only footers show a neutral trigger without a percentage.
- **Updates:** `usage.footerChanged` pushes `proto.UsageFooter` (`{"footer":...}`; omitting `footer` as `{}` clears) to every authenticated connection; rapid updates may coalesce while always sending final state; events after `daemon.info` supersede it.

#### Plugin settings

- **`plugins.list` (no parameters):** Returns `proto.PluginList` sorted by `id`, covering safe sources in daemon `plugins/` (≤ 256 directory entries) plus all configured or running plugins (even if source is missing or past cap). May evaluate restricted Lua declarations in an isolated VM without host APIs (no `onLoad`/`onUnload`, no usage subscription or fetch).
- **`proto.PluginInfo` (display and status):** Treat display text as untrusted and send exact `id` on requests. Fields: `name` (fallback `id`), `description`, `descriptionZh` (prefer nonempty for Simplified Chinese), `version` (source) and `activeVersion` (running; missing = unknown), `enabled` (in `mogud.json`), `active` (running), `available` (safe/readable, not load guarantee), `sourceChanged`/`configChanged` (check drift even if versions match; `configChanged` covers unreadable config), `loadError` (`source`/`config`/`compile`/`setup` [still `onLoad` failure]/`load`).
- **`PluginInfo.toolViews` and privacy:** Optionally lists running plugin's `driver:tool` keys (no templates or selection guarantee; lexically first plugin ID wins per key independently for cards and usage; overriding a card does not replace usage). Running plugins keep loaded display metadata until replaced; fingerprints, private settings, and raw Lua errors are never returned.
- **`plugins.reload` `{"id":"worker"}` (`proto.PluginReloadParams`):** ID must be enabled; replaces only that VM for all clients without editing the enable list or restarting peers; returns `proto.PluginList`; failure retains prior VM.
- **`plugins.setEnabled` `{"id":"worker","enabled":true}`:** Sets target state (not a toggle; `enabled` required) for all clients; never installs sources or accepts paths/sources/settings; updates `plugins` in `mogud.json`, starts/stops only that plugin, returns `PluginList`.
- **Refresh:** Changes/reloads send `plugins.changed` to all authenticated connections (quota settings use `usage.settingsChanged`). Refetch `plugins.list` when displayed; if `summaries` array is present, replace `daemon.info.pluginSummaries` (`[]` clears; omitted keeps current).

#### Backend tool settings

`backend.tools` (no parameters) and `backend.setToolDisabled` `{"instanceId":"work","tool":"bash","disabled":true}` (exact 3 fields; `false` removes; idempotent target state) both return the full snapshot (all lists stay arrays even when empty):

```json
{"instances":[{"instanceId":"work","label":"Work","tools":["read","bash"],"customNames":true,"disabledTools":["bash"]}]}
```

- **Validation and read-only:** `instanceId` identifies a row (`label` display-only). Instances without `pending` and with `customNames: false` and `tools: []` are read-only (`disabledTools: []`, without erasing saved preferences). Tool names are case-sensitive `^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,127}$`; when `customNames: false`, only names in `tools` are accepted (else suggestions). Invalid parameters, unknown instances, unsupported tools, or > 128 exclusions give `bad_request`; full queue `busy`; unreadable/unwritable `unavailable`.
- **Pending exclusions (`pending`):** When a required native hook is not ready, optional `pending` holds editable `tools`/`customNames`/`disabledTools` (show as pending), while top-level fields stay `[]`/`false`/`[]` so older clients remain read-only. Ordinary switches never touch native files.
- **Native hook status (`hook`):** Supported instances carry `hook`: host `path`, `installed` (matching entry, not guaranteed interception), optional `problem` (absent allows install/uninstall; `conflict`/`unavailable`/unknown disables both; `runtime_missing` allows uninstall of an installed entry only).
- **`backend.setToolHook`:** Exact 3 fields `{"instanceId":"work","action":"install","confirmPath":"/home/work/.gemini/config/hooks.json"}` (or `"action":"uninstall"`). Show host, full path, backup, and shared-file impact and require explicit confirmation (default Cancel), echoing `hook.path` verbatim (daemon picks destination and template). Unsupported, invalid, or mismatch → `bad_request`; unsafe → `unavailable`. Returns full `BackendTools`; idempotent; backs up existing files before replacing; edits only matching built-in entry; instances sharing a file share hook status, not exclusions.
- **Effect and refresh:** Applies to future session starts/resumes (not running processes; not a live inventory or permission boundary). Actual changes send `{"event":"backend.toolsChanged","data":{}}` to all authenticated clients including caller; refetch via `backend.tools`.

#### Subagent settings

`delegates.list` (no parameters) returns daemon profiles for new writers (not sessions), sorted by name (`{"profiles":[]}` when empty); each [profile](configuration.md#subagent-profiles) has `name`, `backend` (enabled instance ID), `model`, `description`, and optional `thinking`.

`delegates.update` edits one profile under `delegates` in `mogud.json`: `after` only creates, `before`+`after` edits/renames atomically, `before` only deletes (omit unused; never send `null`). Example creation:

```json
{"after":{"name":"review","backend":"work","model":"provider/model","description":"Review code changes"},"cwd":"/work/project"}
```

Pick models from `models.preview`; optional `cwd` validates `after` without saving; deletion skips model lookup. Submit full original `before` from when editing began (stale value, name clash, or manual disk edit returns `conflict`). Running writers keep original profiles. Actual changes send `{"event":"delegates.changed","data":{}}` to all authenticated clients including caller; refetch via `delegates.list`.

#### Plan usage settings

Daemon-wide RPCs using host logins, applied to all clients without altering the connection's `usage.changed` subscription:

- `usage.settings` (no parameters): reads settings without fetching fresh quotas.
- `usage.setEnabled` `{"enabled":true}` / `{"enabled":false}`: toggles built-in tracking and display while preserving per-source preferences.
- `usage.setSource` `{"instanceId":"pi","provider":"anthropic","item":"claude","enabled":false}`: sets target state for one source (works even with master switch off).

All return full `proto.UsageSettings` (`available`, `enabled`, `sources`). `available:false` is read-only (`--no-plan-usage` stops all quota reads including direct subscribers, leaving `sources` and `usage.plans` `plans` empty while preserving preferences; unsafe/inconsistent state also blocks writes).

##### Configure usage sources

- `proto.UsageSource` has `instanceId`, `provider`, `item`, display-only `label`, and `enabled` (default on). Echo exact triple (never match `label` or invent). Lists reported items only (no provider defaults), keeping previously discovered items when polling stops; failed reads clear live values and keep directory; successful reports replace that group's items (even `[]`).
- **Group polling:** Polls by `(instanceId, provider)` (e.g. Pi and native Codex `openai-codex` are separate groups; Claude and Fable on one Pi share `anthropic`). When enabled and available, built-in tracking polls a group for discovery if it has no known items, or while any known item is enabled; disabling one filters the built-in footer only (not upstream); disabling all stops built-in demand. Direct `usage.plans` independently requests **all** groups unfiltered (not needed for sidebar rendering).
- **Validation and refresh:** Exact fields + boolean `enabled`; missing/duplicate/extra/mis-cased/mistyped fields or unknown triples give `bad_request` (`instanceId`/`provider` `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`, `item` `[A-Za-z0-9._-]{1,96}`; source check runs before disabled `unavailable` or save-error `backend`). Max 8 pending calls per connection (`busy` above). Preference or directory changes send `{"event":"usage.settingsChanged","data":{}}` to all authenticated connections including caller (no-op silent; no subscription needed; carries neither settings nor readings); refetch `usage.settings` when shown and do not rely on `plugins.changed`.

#### Assistant file previews

Call `fs.preview` only on explicit click: pass this connection's subscribed `session`, current `bindingEpoch` (**even zero**), and `path` (no draft cwd, no writer start; rechecks access, subscription, cwd, and binding).

- `path` may be absolute or relative to session cwd (≤ 4096 bytes; `..` and hidden segments allowed); reply `path` is normalized relative to cwd (may start with `../`). `cwd` is a resolution base, not an access boundary: authenticated subscribed clients can fetch any supported file readable by the daemon user (including other projects, state directory, and backend stores). Regular files with hard link count = 1 only; no symlinks in path.
- Extension must match content: PNG/JPEG/GIF/WebP ≤ 8 MiB, ≤ 16,384 pixels per side, ≤ 16,777,216 total pixels; UTF-8 HTML/SVG ≤ 1 MiB. Returns untrusted base64 bytes (not a URL); never access the host filesystem directly. Web renders SVG as an image only and isolates sanitized HTML without scripts, network access, or related local files.
- Malformed or missing parameters → `bad_request`; missing files, denied paths/access, stale subscriptions/bindings → `not_found`; capacity → `busy`; `unavailable` reasons: `too_large` (byte limit) or `unsupported` (including invalid content or dimensions).

#### Other features and compatibility

- **Reload (`daemon.reload`, no parameters):** Rereads `mogud.json` and enabled plugin sources, applying only `plugins` (including private config in shared `plugins/config.json`), `planUsage`, and `handoff.maxBytes` (callers pass nothing). Returns `proto.ReloadResult` (active plugin IDs including kept old versions + safe diagnostic per failed plugin). Invalid `mogud.json` returns `backend` with no changes; concurrent reload returns `busy`. Affects all clients (resets plugin state and emits `plugins.*`), never auto-retry; matches local `SIGHUP`.
- **Plan usage (`usage.plans` / `usage.unsubscribe` / `usage.changed`):** Returns cached quotas across instances (may start empty) and idempotently subscribes to full-replace `usage.changed` until `usage.unsubscribe` (no parameters) or disconnect. Independent of [plan usage settings](#plan-usage-settings) and unfiltered (without direct subscribers, only built-in tracking polls; official clients do not subscribe). `view.PlanQuota` has `instanceId`, `provider`, optional stable key `item` (every window and credit balance stays separate, never merged), display `short`/`logo`, optional `windowMinutes` (`10080` for a week), `credits`/`unlimitedCredits`; never credentials, usernames, or account IDs.
- **Accounts (`accounts.list` / `accounts.unsubscribe` / `accounts.changed`):** Same subscription pattern; public per-instance/provider login metadata: `driver`, `type` (`oauth`/`api_key`), optional `username` (usernames/emails visible to subscribers; keys, tokens, account IDs, and paths never sent).
- **Host helpers:** `models.preview` and `fs.dirs` (directory completion).
- **Git status (`fs.git`):** Directory-scoped, no session needed; lightweight by default, `withLines:true` adds changed-file and line counts (2 s cache per directory). Files with both staged and unstaged edits count once; `truncated:true` makes changed-file count a lower bound; treat omitted line counts as 0 only when `linesKnown:true` (sums staged + unstaged text diffs, excluding untracked files and submodules).
- **File completion (`fs.files`):** Pass `session` for its working directory or leave empty with `cwd` for a draft (never starts Pi). Paths are relative to root; directories end with `/`. Defaults to case-insensitive path substrings; when `fuzzy:true` is requested and echoed, matches case-insensitive ordered subsequences ranking filenames ahead of paths (without echo, treat as substring). Scans ≤ 20,000 entries (nonempty fuzzy ranks before limiting; empty keeps traversal order); omitted/nonpositive `limit` defaults to 80, capped at 2,000 (requery when typing past a full page). Follows root symlink, never internal symlinks. Concurrent nonempty fuzzy queries on the same connection and root share traversal; overload returns `busy`. Display only the latest result per tab.

### Errors

| Code | Meaning | What to do |
| --- | --- | --- |
| `bad_request` | Invalid parameters | Fix the request |
| `conflict` | Stale history revision or operation ID conflict | Discard stale pages and resync; on operation conflict, query original ID first |
| `unknown_method` | Daemon does not know the method | Treat feature as unavailable |
| `not_found` | Unknown handle, dialog, or file | For a session handle, reopen by `logicalId` |
| `busy` | Session or operation is busy | Wait for idle; use `force` only where supported and confirmed (never bypasses `logicalId` deletion checks) |
| `read_only` | No usable writer right now (unavailable or busy; other processes' writes not detected) | Show read-only |
| `backend` | Agent rejected command or failed | Show error |
| `unknown` | **Outcome unknown** (timeout, agent exited) | **Never retry automatically**: action may have occurred; let the user decide |
| `internal` | Daemon bug | Report it |
| `unavailable` | Requested data cannot be provided; optional `reason` explains why ([Fork from a turn](#7-fork-from-a-turn)) | Explain `reason`; do not treat as a failed action |

### Compatibility

- **Additive only:** New methods, events, and fields are added backward-compatibly; existing names and meanings stay fixed within a protocol version.
- **Ignore unknown items:** Clients must ignore unknown fields and events.
- **Omitted means zero:** Many optional fields are omitted when empty; treat missing fields as zero values.
- **Version bumps on breaks only:** Only incompatible changes bump `proto.Version` (`protocol` in `daemon.info`).

### What belongs to the client

- **Client state and protocol boundary:** Presentation state (tabs, unsent drafts, scroll positions, layout, theme, preferences) stays on the client; everything else comes from `mogud` over the public protocol — never read daemon host files or start agents directly ([Architecture: Transports and state ownership](architecture.md#transports-and-state-ownership)).
- **Credentials grant execution access:** Holding a device credential lets you run agents and tools as the daemon user. Store it like a password and never log it or place it in logged URLs.
- **Public network protection:** Every TCP WebSocket uses [transport encryption](#transport-encryption), but across untrusted networks always add a trusted TLS reverse proxy (`wss://`) or SSH tunnel and pair the client.

### A complete example

[minimal-client](../examples/minimal-client/main.go) uses only the Go standard library, a WebSocket library, and `github.com/flynn/noise` to check the version, list live sessions (or look up an existing receipt when `MOGU_OPERATION_ID` is set, without submitting), and escape control characters in server titles, paths, and diagnostics. It does not implement `/pair` and accepts only `wss://` or loopback `ws://`: start `bin/mogud` in another terminal, obtain a device credential via [pairing](#connecting) (neither PIN nor `daemon.json` private token works), and run in Bash from the repository root:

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

All methods, events, and error codes defined across non-test `internal/proto/*.go` files (currently [proto.go](../internal/proto/proto.go) and [routes.go](../internal/proto/routes.go)) for protocol `17` (validated by `tests/check-docs.py`).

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
