# Mogu 协议：编写你自己的客户端

[English](protocol.md) · [返回 README](../README.zh-CN.md) · [使用手册](guide.zh-CN.md) · [路线图](roadmap.zh-CN.md)

Mogu 是**协议优先**的。daemon `mogud` 的全部能力都通过一份公开的协议提供：WebSocket 上的 JSON 消息。任何会说这份协议的程序都是完整的 Mogu 客户端：终端界面、网页、手机应用、编辑器插件、脚本、聊天机器人，或者任何你想到的形式。

官方终端客户端 `mogu` 只是其中一个实现。它与 daemon 之间没有私有通道：用的就是本文描述的方法和事件，引用的也是任何 Go 客户端都能照抄的 [`internal/proto`](../internal/proto/proto.go) 定义。你不需要 Go、SDK 或本仓库的任何代码，一个 WebSocket 库加一个 JSON 解析器就够了。

> **现状**：协议版本为 **1**。项目处于早期，协议还会继续增长，但只以向后兼容的方式增长（见[兼容性](#兼容性)）。目前还没有 SDK 或其他语言的绑定。

**以源码为准**。本文解释协议是什么、怎么用。完整字段列表在源码里：[internal/proto/proto.go](../internal/proto/proto.go)（方法、事件、参数、结果、错误码）、[internal/proto/apply.go](../internal/proto/apply.go)（补丁应用的参考实现）、[internal/view/view.go](../internal/view/view.go) 与 [internal/view/dashboard.go](../internal/view/dashboard.go)（展示数据）。这些文件中的 JSON 字段名就是线上字段名。全部方法和事件的总表见[使用手册](guide.zh-CN.md#协议概览)。

## 完整示例

[examples/minimal-client/main.go](../examples/minimal-client/main.go) 是一个可运行的客户端，约一百行。它不引用本模块的任何包，只用 Go 标准库和一个 WebSocket 库。它连接 daemon、检查协议版本并列出运行中的会话：

```sh
# 终端 1
bin/mogud
# 终端 2：先为本客户端配对（见“配对”），再使用其设备凭据
export MOGU_URL=ws://127.0.0.1:8765/ws
export MOGU_TOKEN=mogu_dev_...   # 已配对设备凭据；不要留在命令历史里
go run ./examples/minimal-client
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
| `GET /ws` | 设备凭据 | 协议本身。每个客户端连接一个 WebSocket |
| `GET /pair` | 首帧中的 PIN | 配对：获取设备凭据 |
| `GET /healthz` | 不需要 | 存活检查：`{"ok":true,"protocol":1,"auth":1}` |

daemon 监听回环地址，默认 `127.0.0.1:8765`，也可以再监听私网 IPv4 字面地址（`mogud --listen`，逗号分隔）。从其他机器连接时，请通过可信 TLS 反向代理使用 `wss://`，或通过 SSH 隧道以 `ws://` 连接回环地址；仅在可信私网中，也可以用明文 `ws://` 直连 daemon 的私网 IPv4 地址（不加密：PIN、凭据和全部流量在该网络上可被读取或篡改）。不要通过指向公网地址或主机名的明文 `ws://` 发送 PIN 或凭据，也不要跟随重定向。在 WebSocket 升级时用已配对设备凭据（`mogu_dev_…`）认证，任选其一：

- `Authorization: Bearer <凭据>` 请求头（推荐）；
- 浏览器无法设置请求头时，使用 WebSocket 子协议列表 `mogu.v1, mogu.auth.<凭据>`；daemon 只选择 `mogu.v1`，不会回显凭据。

不接受 URL 查询参数中的 token，也不接受 daemon 的私有 token。凭据缺失、错误或已撤销时返回 HTTP `401`；撤销设备也会关闭它已打开的连接。没有其他握手步骤：WebSocket 建立后即可发送请求。

**配对**。主机打开配对窗口（`mogud --pair` 或 `mogud pair open`），显示一个 7 位、一次性、最长有效 2 分钟的 PIN。客户端打开 `GET /pair`（与 `/ws` 前缀相同，最后一段路径为 `pair`），发送一个文本帧 `{"version":1,"invite":"<PIN>","label":"<设备名称>"}`。PIN 正确时 daemon 回复 `{"version":1,"state":"pending","check":"123456","expiresAt":<毫秒>}`；把校验码展示给用户，由用户与主机核对并在主机上批准。之后同一连接会收到 `{"version":1,"state":"approved","credential":"mogu_dev_…","deviceId":"…"}`。其他结果（PIN 错误、累计输错 5 次、主机取消、过期、断开）均为 `{"state":"failed"}` 或直接关闭连接，不说明原因。只在同一连接先收到 `pending` 后才接受 `approved`。权威定义见 [internal/proto/pairing.go](../internal/proto/pairing.go)。

**地址和凭据从哪里来。**

- 其他机器上的客户端（以及任何浏览器）通过配对获得凭据，地址由用户提供。官方客户端读取 `MOGU_URL` 和 `MOGU_TOKEN`（设备凭据），你的客户端沿用同样的约定会更顺手。见[配对](guide.zh-CN.md#配对)。
- 官方 TUI 的本机客户端不需要配对：它通过私有 Unix socket `<状态目录>/daemon.sock`（权限 `0600`）和 daemon 的私有 token 连接，两者都记录在发现记录 `<状态目录>/daemon.json` 中（权限 `0600`，字段 `pid`、`url`（第一个回环监听地址）、`urls`（全部监听地址；旧版 daemon 的记录没有此字段）、`socket`、`token`、`agentDir`、`startedAt`，见 [proto.go](../internal/proto/proto.go) 中的 `Endpoint`）。私有 token 只在该 socket 上有效，不会经过 TCP。daemon 正常退出时删除该文件。

**消息大小**。长会话的快照可能有好几 MB，请调高 WebSocket 库的读取上限（官方客户端为 128 MiB）。daemon 接收的单条消息上限为 16 MiB。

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

与 daemon 的一次真实交互（路径已缩短）：

```json
{"id":1,"method":"daemon.info","params":{}}
{"id":1,"result":{"version":"0.1.0","protocol":1,"pid":3093901,"hostname":"devbox","home":"/home/me","agentDir":"/home/me/.pi/agent","defaultCwd":"/home/me/project","startedAt":1796824176357,"now":1796824176946}}

{"id":2,"method":"no.such","params":{}}
{"id":2,"error":{"code":"unknown_method","message":"unknown method"}}
```

### 顺序

发往同一连接的消息严格有序，并与 daemon 的状态一致：携带快照的响应先于该快照之后产生的任何补丁发出，同一会话的补丁版本号连续。落后太多的客户端会被断开；重新连接并重新订阅总是安全的。

## 版本检查

先调用 `daemon.info`，把 `protocol` 与你实现的版本（目前为 `1`）比较。只有不兼容变更才会改变版本号；同一版本内，daemon 随时可能新增方法、事件和字段。`now` 是 daemon 的时钟（Unix 毫秒），客户端与 daemon 时钟不一致时可用于倒计时。`/healthz` 无需认证也会返回协议版本。

## 客户端的典型流程

### 1. 发现

- `sessions.live`：daemon 上当前正在运行的会话（有 agent 进程）。
- `sessions.list` `{"cwd":"...","limit":N}`：磁盘上的会话历史，最新的在前；两个字段都可省略。
- `projects.list`：命名的项目目录。置顶项目在前，其余按最近使用排在前（`lastUsed` 降序；相同值保持存储顺序）。所有 `projects.*` 回复和 `projects.changed` 都用这个顺序；它只是发送列表的顺序，不改变存储文件中的顺序。`sessions.dirs`：最近使用的目录。

全局事件会让这些列表保持最新，无需轮询：`sessions.live`（整体替换）、`sessions.changed`（历史有变化，重新调用 `sessions.list`）和 `projects.changed`（整体替换）。

### 2. 获取会话句柄

会话通过**句柄**（`SessionInfo.session`）寻址。句柄是 daemon 生成的字符串，在该 daemon 的生命周期内有效。

- `session.new` `{"cwd":"/abs/dir"}` 新建会话（可选 `provider`、`modelId`、`thinking`）。客户端通常先把新会话当作本地草稿，用户发出第一条消息时才调用。
- `session.open` `{"file":"/abs/path.jsonl"}` 从历史打开会话；同一文件打开两次返回同一个句柄。

两者都返回 `{"session":{...SessionInfo...}}`。从历史打开的会话起初只是文件的只读视图（阶段 `cold`），第一次写类请求才会启动 agent。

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

`meta` 是 `SessionMeta`（状态、模型、排队消息、待答对话框、计划、Git 状态等）；`items` 是以展示条目（`view.Item`）表示的对话记录。之后 daemon 发送 `session.patch` 事件，每个补丁把快照从 `revision - 1` 推进到 `revision`。按以下顺序应用补丁：

1. 若 `revision` 不等于你当前版本 + 1，停止应用并**重新订阅**。
2. 若有 `meta`，整体替换本地 meta。
3. 若有 `items`，替换对话记录的尾部：`items[start:] = items.items`（空列表表示截断）。
4. `deltas` 把流式文本追加到已有条目：`items[index].text += text`、`items[index].thinking += thinking`。若 `index` 处条目的 `id` 与给定 `id` 不符，**重新订阅**。

流式回复期间收到的补丁（来自真实 daemon，句柄已缩短）：

```json
{"event":"session.patch","data":{"session":"X5ND…","revision":7,"deltas":[{"index":8,"id":"live-2/0","text":"prompt "}]}}
{"event":"session.patch","data":{"session":"X5ND…","revision":9,"items":{"start":8,"items":[{"id":"live-2/0","role":"assistant","text":"Fixture prompt completed","messageIndex":8}]}}}
```

[`Snapshot.Apply`](../internal/proto/apply.go) 是参考实现，约 40 行，可以移植到任何语言。重新订阅永远是正确的：它会返回一份新的快照。

**历史分页。** 不传 `maxBytes` 仍返回完整快照。若只需最近的条目，可发送 `{"session":"X","maxBytes":65536}`。预算针对编码后的对话条目，不包括元数据，也不是整条 WebSocket 消息的大小上限。快照的 `itemBase` 是首个返回条目的绝对索引，缺省为 0。旧 daemon 可能仍返回完整快照。

- 滚动到已加载历史的顶部时，以当前起点作为右开边界 `before`，调用 `session.history`，参数为 `{session,before,revision,maxBytes}`。结果 `{revision,itemBase,items}` 覆盖紧邻的区间 `[itemBase,before)`。仅当会话、版本和边界仍匹配时才把这一页插到前面；版本过期会产生冲突，应丢弃旧页，不能混合版本。起点为 0 即已到头。
- 单条数据超过页预算时，用带 `deferredBytes` 的占位条目表示。需要查看原文时调用 `session.itemChunk`，传 `{session,index,revision,offset}`（条目绝对索引，字节偏移从 0 开始）。每次响应为 `{revision,data,next,done}`。将每块 `data` 分别按 Base64 解码并拼接字节，以下一个偏移量 `next` 继续；直到 `done` 才把完整字节解析为原条目的 JSON。不能拼接不同版本的分块。
- 补丁索引始终是绝对索引；访问本地已加载条目时需减去当前起点。若收到 `windowReset: true`，不要应用补丁，而应带相同预算重新订阅。同一版本的各客户端可以加载不同长度的历史。

### 4. 操作

| 方法 | 参数 | 作用 |
| --- | --- | --- |
| `session.prompt` | `{"session","text","images"?,"behavior"?}` | 发送消息。会话忙碌时，`behavior` 为 `"steer"`（默认，在下一个边界插话）或 `"followUp"`（等本轮结束） |
| `session.abort` | `{"session"}` | 中止当前运行 |
| `session.dequeue` | `{"session"}` | 取回排队的插话和追加消息 |
| `session.compact` | `{"session","instructions"?}` | 压缩上下文 |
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

### 6. 离开

- `session.unsubscribe` `{"session"}`：本客户端不再关注该会话（关闭了标签）。最后一个订阅者离开时，空闲会话会停止；忙碌会话在后台继续运行，空闲达到 daemon 的空闲时限后再回收。
- `session.close` `{"session","force"?}`：为**所有**客户端停止 agent。忙碌会话需要 `"force":true`。
- 断开连接不等于退订。运行中的会话会等待空闲时限，客户端可以重连，再用文件调用 `session.open` 并订阅。
- `session.closed` 事件表示句柄已失效（例如会话被删除）。之后若请求返回 `not_found`，按文件重新打开会话。

### 7. Worker 任务会话

Worker 工具项（`toolName` 为 `worker`，`details.kind` 为 `worker-ui`）在 `details.tasks` 中列出任务；保存了记录的任务带 `transcript: {"version":1,"id":"<uuid>"}`。`session.workerTranscript` 以普通显示项返回该任务自己的会话，与会话记录相同的 `view.Item`（任务从 fork 继承的历史不包含在内）。可以用记录 id，或用 Worker 工具项的 `toolId` 加任务的 `index` 指定任务：

```json
{"id":10,"method":"session.workerTranscript","params":{"session":"X5ND…","id":"<uuid>"}}
{"id":11,"method":"session.workerTranscript","params":{"session":"X5ND…","toolId":"call_1","task":0,"revision":42}}
```

结果包含 `id`、`revision`、`items`（为空时省略）、`omitted`（为使单次回复不超过约 8 MiB 而省略的开头项数）、`model`（任务模型，如 `provider/id`）、`busy`（任务仍在产生记录）、`ended`（不会再有新记录）、`status`（Worker 报告的记录终止状态），以及 `incomplete`、`reason`、`error`（见下文）。

- **轮询**。`ended` 为 `false` 时，用上次的 `revision` 再次请求（例如每 500 ms）。没有变化时只回复 `{"id","revision","unchanged":true}` 以及当前的 `busy` 与 `ended`。`revision` 在同一次 daemon 运行内唯一。所有客户端共享同一份读取，每条记录每秒最多读约四次；已结束的记录不再重复读取。
- **只限本会话的记录**。daemon 只接受本会话当前记录中某个 Worker 工具项声明过的记录 id，其他 id 返回 `not_found`。客户端不会发送也不会收到任何文件路径：daemon 通过运行中 agent 的扩展桥（可选 Worker 与 pi-ui 扩展提供的 `worker.transcript`）读取记录，从不直接读磁盘。
- **不会启动 agent**。没有运行中的 agent 时请求失败；agent 停止后，之前读取的记录也会被丢弃。
- **不完整的记录**。`incomplete:true` 表示记录结束时没有完整的终止记录、任务结束却没有终止记录，或已有内容后读取失败。只有最后一种情况会设置 `reason`（下表之一）；`error` 是后端未翻译的详情（如有）。

失败时错误码为 `unavailable`，错误对象中带机器可读的 `reason`，例如 `{"code":"unavailable","message":"…","reason":"missing"}`。请根据 `reason` 用自己的语言说明原因；`message` 是未翻译的详情：

| `reason` | 含义 |
| --- | --- |
| `not_live` | 会话没有运行中的 agent，未启动任何进程 |
| `unsupported` | agent 缺少扩展桥或 Worker 读取能力 |
| `not_recorded` | 该任务没有保存记录（仅在用 `toolId` 与 `task` 指定时出现） |
| `missing` | 记录不存在或已被清理 |
| `denied` | agent 无权读取该记录 |
| `invalid` | 描述符、回复或记录格式无效 |
| `failed` | 读取失败或超时；约 2 秒后再请求会重试 |

### 8. 从某一轮分叉

`session.fork` 把会话中截至某一轮结束的对话复制为一个新的会话文件，与 pi-goui 的“从此轮 fork”一致。用该轮的用户消息指定：`entry` 是该消息在转录中的条目 `id`（只给 `/` 之前的部分也可以）。

```json
{"id":12,"method":"session.fork","params":{"session":"X5ND…","entry":"e6/0"}}
```

分叉包含当前分支截至该轮回复与工具结果的全部内容，在下一条用户消息之前结束。新文件写在源文件旁（权限 `0600`，不会覆盖已有文件），头部带 `parentSession`（源文件路径）与 `piGouiFork` 标记，命名为 `[n]<源会话名>`，`n` 在同一项目内递增。源会话不受影响：文件只读不写，除 `get_entries` 外不向它的 agent 发送任何命令，正在运行的一轮照常运行。不会启动 agent，也不返回句柄。结果为 `{"file","nativeId","name","cwd","parentFile","turn"}`（`turn` 从 1 计）；用 `session.open` 打开。所有连接还会收到 `sessions.changed`，`sessions.list` 中该分叉带 `parentFile`。

运行中的会话通过它的 agent 读取，因此后一轮还在流式输出时也能分叉之前的轮次。没有运行中 agent 的会话在短暂的写入租约下读取文件。正被其他进程写入的会话返回 `read_only`。其他失败的错误码为 `unavailable` 并带 `reason`：

| `reason` | 含义 |
| --- | --- |
| `fork_busy_turn` | 该轮仍在运行（会话空闲后可以分叉最后一轮） |
| `fork_incomplete_reply` | 该轮回复没有完成：出错、被中止，或有工具调用没有结果 |
| `fork_changed` | 读取期间对话发生了变化，请重新选择 |
| `fork_no_turn` | `entry` 不是该会话的用户消息 |
| `fork_failed` | 读取源会话或写入新文件失败，详情见 `message` |

## 其他订阅与数据

以下内容不需要会话：

- **Dashboard**。`dashboard.subscribe` 立即返回当前完整统计（`view.Dashboard`）；之后 `dashboard.changed` 事件只向已订阅的连接发送完整替换。`dashboard.unsubscribe` 停止推送。两者均可重复调用，按连接生效。`revision` 只在同一 daemon 生命周期内可比较，重连后请重新订阅。
- **套餐额度**。`usage.plans` 返回 daemon 主机的套餐额度；额度变化时向所有连接发送 `usage.changed`。
- **Codex 快速模式**。`fast.get`、`fast.set` 与 `fast.changed` 事件。
- **daemon 主机辅助功能**。`models.preview`、`fs.dirs`（目录补全）、`fs.files`（`@文件` 补全：按 `session`，或 `session` 为空时按草稿的 `cwd`，不会启动 Pi）、`fs.git`（工作区摘要）。
- **项目与历史**。`projects.add`、`projects.use`、`projects.rename`、`projects.pin`、`projects.delete`、`sessions.rename`、`sessions.delete`。

客户端用不到的可以全部忽略。只想发送消息的脚本完全可以跳过这些。

## 错误

| 错误码 | 含义 | 处理方式 |
| --- | --- | --- |
| `bad_request` | 参数无效 | 修正请求 |
| `unknown_method` | daemon 不认识该方法 | 视为该功能不可用（例如较旧的 daemon） |
| `not_found` | 句柄、对话框或文件不存在 | 若是会话句柄：用文件重新 `session.open` |
| `busy` | 会话正在运行 | 带 `force` 重试，或先中止 |
| `read_only` | 另一个 Mogu daemon 持有该会话的写锁 | 以只读方式展示 |
| `backend` | agent 拒绝了命令或执行失败 | 展示错误信息 |
| `unknown` | **结果未知**（超时、agent 退出） | **绝不自动重试**：操作可能已经生效，交给用户决定 |
| `internal` | daemon 内部错误 | 请报告问题 |
| `shutting_down` | daemon 正在退出 | 稍后重连 |
| `unavailable` | 无法提供请求的数据；错误对象中可选的 `reason` 说明原因（见 [Worker 任务会话](#7-worker-任务会话) 与 [从某一轮分叉](#8-从某一轮分叉)） | 根据 `reason` 说明原因，不要当作操作失败 |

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
- **没有内置 TLS**。daemon 只提供明文 `ws://`，监听回环地址，也可选择监听私网 IPv4 字面地址（仅限可信私网）。其他远程使用请通过可信 TLS 反向代理（此时用 `wss://`）或 SSH 隧道，并为客户端配对。
