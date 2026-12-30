# 通知（Telegram）

[文档](../README.md#文档) · [Lua 插件](plugins.zh-CN.md) · [English](notifications.md)

当 Pi、Codex 或 Antigravity CLI 结束一轮，或在等待你回答、审批时，[`tgNotify.lua`](../examples/plugins/tgNotify.lua) 插件会由后台服务（`mogud`）异步发送 Telegram 通知，即使终端（TUI）与 Web 均未连接也能收到。

> **隐私。** 通知可能包含会话输入、最终回复、问题和审批摘要，并经 Telegram 传输。`mogud` 会遮盖常见格式的凭据，但无法识别正文里的所有秘密。请使用自己控制的私聊、私有群组或私有频道。

## 配置

1. **准备机器人和接收方。** 在 Telegram 向 [@BotFather](https://t.me/BotFather) 发送 `/newbot`。
   - 私聊先给机器人发 `/start`。群组先拉机器人进群，再发一条它能收到的消息，如发给它的命令。
   - 用私密客户端查询 `https://api.telegram.org/bot<TOKEN>/getUpdates`，取 `result[].message.chat.id`。**URL 含 Token**，不要留在浏览历史、日志、截图或仓库中。
   - 公开频道可用 `@channelusername`，机器人须是有发帖权限的管理员。切勿向公开频道发送私密内容。
2. **安装脚本，先不启用。** 在服务主机审阅 [`tgNotify.lua`](../examples/plugins/tgNotify.lua)，按[安装说明](plugins.zh-CN.md#安装并启用)的前两步操作，把示例第一行改为 `id=tgNotify`。

3. **填写凭据。** 编辑 `<状态目录>/plugins/config.json`（权限 `0600`、归后台服务用户所有），添加 `tgNotify` 分组并保留其他分组：

   ```json
   {
     "tgNotify": {
       "tg_token": "123456:EXAMPLE-BOT_TOKEN",
       "tg_chat": "-1001234567890"
     }
   }
   ```

   | 字段 | 可用值 |
   | --- | --- |
   | `tg_token` | Bot Token（≤256 字节）：冒号前为数字，冒号后为字母、数字、`_` 或 `-`；插件会将其拼入 Telegram 请求 URL。 |
   | `tg_chat` | 非零数字 Chat ID 或 `@channelusername`（≤128 字节）。数字 ID 建议写成字符串；若用 JSON 数字，须为绝对值不超过 2⁵³−1 的整数。 |

4. **启用并验证。** 在终端（TUI）运行 `/setting plugins` 或在 Web 打开「设置 → 插件」启用 `tgNotify`（或在 [`mogud.json`](configuration.zh-CN.md#mogudjson) 的 `plugins` 中加入 `"tgNotify"` 并[重载](plugins.zh-CN.md#重载)）。新发起一轮对话验证通知送达；修改凭据或脚本后再次重载，停用即可停止通知。

**配置隔离与错误处理。** `tgNotify` 通过 `mogu.config` 只读取自身分组，插件设置面板不能查看或修改 Token 和 Chat ID。两个字段同时缺失或均为空字符串时，插件不订阅也不发送。字段无效或存在多余键仅导致此插件初始化失败，且不回显配置值；共享 `config.json` 出现 JSON、结构或权限错误会阻止重载并停止通知投递（替换失败可能保留旧插件，但配置变化或不可读时旧版不再投递）。

## 投递

- **尽力异步投递。** 每个插件拥有有界事件队列，以及由 2 个协程处理、容量 64 的发送队列。队列满时丢弃新事件或请求（发送队列满时 `mogu.http.post` 返回 `false`）；不保证到达顺序。
- **不重试、不重定向、不持久化。** 单次请求超时 10 秒、请求体上限 256 KiB。`mogud` 将 HTTP `2xx` 视为成功（不解析 Telegram 响应正文）；其余状态码、超时或网络失败记录一行不含 URL 与正文的简短错误。待发请求不持久化，重启或断线恢复后不补发。
- **变更只对后续轮次生效。** 修改插件源码、配置分组或启停状态会停用旧发送队列并取消在途请求（已送达消息无法撤回）。变更前开始的轮次不会投递到新订阅，修改单个插件也不影响其他插件队列。

## 排障

没有收到通知时，按以下顺序排查：

1. **查看 `mogud` 日志。** 前台运行看标准错误输出，[systemd 用户服务](configuration.zh-CN.md#systemd)运行 `journalctl --user -u mogud.service`。投递成功不写日志；每次失败记录一行 `mogud: notify: POST not delivered: <原因>`（不含 URL 与正文）。
2. **按错误原因处理：**

   | 原因 | 含义与处理 |
   | --- | --- |
   | `destination not allowed` | 主机名解析到了回环、私网或保留地址，`mogud` 拒绝连接。透明代理或 TUN 的 fake-IP DNS（如 `198.18.0.0/15`）会触发此项。请改用返回真实公网地址的 DNS，或按[经代理访问 Telegram](#经代理访问-telegram) 配置显式代理。 |
   | `request timed out`、`request failed` | 请求超过 10 秒或遇到网络错误（DNS 失败、连接重置、TLS 握手失败）。常见原因是主机需经代理访问 Telegram，见[经代理访问 Telegram](#经代理访问-telegram)。 |
   | `HTTP status <状态码>` | 请求已达 Telegram 但被拒绝。核对 `tg_token` 与 `tg_chat`，确认机器人已收到 `/start` 或已加入目标群组。 |

3. **无 `mogud: notify:` 日志时的核查。** 无日志仅表示没有请求失败（`2xx` 和未发送事件均不记日志）。逐项确认：插件已启用且 `/setting plugins` 状态正常、`tg_token` 与 `tg_chat` 指向正在查看的聊天、编辑配置后已重载，且测试的是**生效后新开始的轮次**。

### 经代理访问 Telegram

`mogud` 默认直连 Telegram，**不读取 `HTTPS_PROXY`、`ALL_PROXY` 等环境变量**（由代理代为解析与拨号时，`mogud` 无法确认目标为公网地址，因此不会自动使用）。主机无法直连 Telegram 时，按网络条件三选一：

- **显式代理（最常用）。** 在 [`mogud.json`](configuration.zh-CN.md#mogudjson) 添加 `"pluginHttpProxy": "http://127.0.0.1:7890"`（支持 `http`、`https`、`socks5`、`socks5h`，不支持用户名密码），然后**重启 `mogud`**（热重载不生效）。此后所有插件 HTTP 请求均经该代理发出，`mogud` 不再核对目标 IP 是否为回环或私网。URL 仍须为 `https://` 且校验 Telegram TLS 证书：普通隧道代理看不到 Token 与正文，但使用本机信任 CA 解密 TLS 的代理两者都能看到，请只配置可信代理。
- **透明代理或 TUN。** 无需修改配置，但 DNS 必须返回真实公网地址；fake-IP 模式会因 `destination not allowed` 被拒绝。
- **更换主机。** 在可直连 Telegram 的主机上运行 `mogud`。

<a id="自定义消息"></a>

## 自定义消息与插件开发

以下面向需要定制通知模板或编写自有通知插件的开发者。

修改已安装的 `tgNotify.lua` 并重载即可定制。例如只接收完成通知，可替换原有 `EVENTS` 声明：

```lua
local EVENTS = { "turn.completed" }
```

- **模板与字段。** 编辑 `message(e)` 调整措辞，或在 `send` 回调中过滤。默认 HTML 模板展示状态、项目与耗时，省略与输入重复的标题，并将输入放在可展开引用块中。用模板内置的 `add` 插入动态文本，它会在 UTF-8 边界截断并转义 `<`、`>`、`&`。如需纯文本，同步改模板并去掉 `parse_mode`。Telegram 限制 `text` ≤4096 字符，示例在转义前采用更小的字节预算。
- **Telegram 请求与副本。** 插件组装 [`sendMessage`](https://core.telegram.org/bots/api#sendmessage) 请求体，可加 `link_preview_options`、`disable_notification` 等字段。保留示例的凭据校验，切勿将 Token 写入日志或发往 Telegram 以外的目的地。如需运行多份通知插件，把文件名、返回的 `id` 与 `plugins/config.json` 分组名改成同一个新 ID。
- **插件接口约束。** `mogu.on(name, fn, { payload = true })` 订阅带 v1 [事件数据](#事件格式)（`e.payload`）的事件；回调内最多调用一次 `mogu.http.post(url, { json = table })`（仅返回是否入队，不返回 HTTP 响应）。作用域、公网 HTTPS 与安全边界见[执行、HTTP 与安全限制](plugins.zh-CN.md#执行http-与安全限制)。

## 事件格式

`e.payload` 是 v1 事件对象，Go 类型与大小限制见 [event.go](../internal/daemon/plugin/notify/event.go)。

```json
{
  "version": 1, "id": "3c5c3a401de90b04267d183f964a2b85", "event": "turn.completed",
  "timestamp": 1797058800000, "source": { "name": "home-server" }, "backend": "pi",
  "session": {
    "logicalId": "session-id", "title": "优化行情服务",
    "project": "mogu", "cwd": "/home/yao/code/mogu"
  },
  "model": { "provider": "openai-codex", "id": "gpt-6.2-astra", "thinking": "high" },
  "turn": {
    "input": "检查行情服务内存占用问题",
    "output": "已完成优化，相关测试通过。", "durationMs": 126000
  }
}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `version` | number | 格式版本，当前为 `1`。 |
| `id` | string | 事件唯一 ID。 |
| `event` | string | 事件类型，见[事件类型](#事件类型)。 |
| `timestamp` | number | 产生时间，Unix 毫秒时间戳。 |
| `source.name` | string | `mogud` 所在主机名，用于区分机器。 |
| `backend` | string | Agent 后端，如 `pi`、`codex` 或 `agy`。 |
| `session.logicalId` | string | 实际执行会话的 Mogu 会话 ID（如有；跨后端交接可能创建新会话）。 |
| `session.title` | string | 会话标题（已知时）。 |
| `session.project` | string | 项目名（已知时）。 |
| `session.cwd` | string | 会话工作目录。 |
| `model.provider`、`model.id`、`model.thinking` | string | 模型提供方、模型 ID 和思考等级（后端提供时）。 |
| `turn.input` | string | 本轮用户输入。 |
| `turn.output` | string | Agent 最终回复（仅 `turn.completed`）。 |
| `turn.durationMs` | number | 本轮耗时（毫秒）。 |
| `questions[]` | array | 仅 `input.required`：`question`（string）、`options`（string 数组）、`multiSelect`（boolean）。 |
| `approval` | object | 仅 `approval.required`：`type`、`title`、`description`（string）。 |
| `error` | object | 仅 `turn.failed`：`type`、`message`（string）。 |

- **缺失与截断。** Lua 中缺失可选字段为 `nil`；省略 `multiSelect` 表示 false；自由输入题无 `options`。`mogud` 会截断长文本并加省略号（单字段 ≤32 KiB，整条事件 ≤256 KiB；事件过大时可能省略末尾问题或选项）。
- **隐私边界。** 事件不含推理过程、完整工具参数和结果、配置凭据或系统提示词。显式交接（`session.submit` 带 `handoff:true`，即使草稿改过）、自动派发和自动唤醒父会话时省略 `turn.input`。普通消息即使含有交接标题也不省略。**最终回复仍可能引用敏感内容。** Codex 确认框可能含后端理由；带选项的审批不附带描述，以免泄露命令或主机名。
- **前向兼容。** 请忽略未知字段和事件类型（可在不升 `version` 下新增）；`error.type` 与 `approval.type` 仅作描述，非固定枚举。

## 事件类型

| 事件 | 触发时机 |
| --- | --- |
| `turn.completed` | 本轮完成且结果已确认（成功的自动派发子会话轮次除外）。 |
| <a id="turnfailed"></a>`turn.failed` | 后端确认本轮失败，包括自动派发的子会话。 |
| <a id="turncancelled"></a>`turn.cancelled` | 后端确认本轮已中断。 |
| <a id="inputrequired"></a>`input.required` | Agent 等待用户输入文本或选择选项。 |
| <a id="approvalrequired"></a>`approval.required` | Agent 等待用户审批操作或权限。 |

触发规则：

- 每轮仅在整轮结算后触发一次轮次事件；单次工具调用、模型内部多步、自动重试、运行中注入输入及 Worker 子任务均不单独通知。
- 子会话派发成功时向父会话自动回报，不另发 `turn.completed`；但审批、问卷、失败、取消，以及你在子会话直接发起的轮次仍按常规通知。
- 无法确认结果时（如后端异常退出），不触发轮次结束事件。
- `input.required` 与 `approval.required` 对每个需人工回答的请求只触发一次。[目录或全局信任](protocol.zh-CN.md#5-回答对话框)自动处理的审批、设置对话框、内部 UI 交互、多客户端订阅、断线重连和重开会话均不触发或重复触发。

### 各事件特有字段示例

公共顶层结构同上方 `turn.completed` 示例（`turn.cancelled` 仅省略 `turn.output`），其余事件的附加字段如下：

```json
{
  "turn.failed": { "error": { "type": "turn_failed", "message": "The backend reported a failed turn." } },
  "input.required": { "questions": [{ "question": "要更新哪个环境？", "options": ["staging", "production"] }] },
  "approval.required": { "approval": { "type": "commandExecution", "title": "Run command once", "description": "重新构建前移除旧的构建产物" } }
}
```
