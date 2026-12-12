# P3：实例配置、模型路由与 Pi 输入

`mogud` 从既有的受信 `<state-dir>/mogud.json` 解析配置，不从项目文件、客户端或历史读取启动参数。例如：

```json
{
  "backends": [
    {"id":"work","name":"Work Pi","driver":"pi","enabled":true,"root":"/srv/mogu/work-agent","bin":"pi"},
    {"id":"cx","driver":"codex","enabled":true,"bin":"codex"}
  ],
  "defaultBackend":"work",
  "handoff":{"maxBytes":32768}
}
```

- 省略 `backends` 时以 Pi 为默认后端，启动时自动发现本机 Codex（可用 `--auto-backends=false` 关闭）。`[]` 表示无实例，不回退为 Pi。显式条目只有 `enabled:true` 才组装。未指定默认实例时取首个启用项。`root` 是绝对原生目录（Pi agent directory 或 CODEX_HOME），不是会话文件或项目目录。显式 `--pi` / `--agent-dir` 优先于实例配置，其次才是环境和旧默认。`--` 后原有参数校验不变，仅交给 Pi。相同根目录（含现有软链别名）、重复或非法 ID、未知驱动和未启用的默认实例均拒绝。预算为正，且不超过协议 16 MiB 帧上限；这不是模型上下文容量。
- 两个实例可提供同一原生模型；路由键为原生类型、实例、存储作用域及 provider/model 元组的摘要。名称不参与身份，也不把私有路径塞进 routeId。配置的顺序决定默认实例，默认不等于替代失效的已选模型。
- `Server.routeCatalog` 只预览。`liveRouteCatalog` 接受已拥有的 `driver.LiveCatalog`，用真实目录**替换**该实例预览；不为获取目录创建 session。可选 `driver.RouteCatalog` 提供档位和图片能力，缺失的能力不推定为真。Pi 的作用域按用户、项目设置覆盖顺序处理。原 `models.preview` 的 Current/Scoped/Available 不在这里替换。
- `driver.Input` 传原生 provider/model/档位、intent 和图片。Pi 在写 Prompt 之前认证 live 身份并重新检查原生目录、活动和档位。模型/档位已相同则不发送 setter；setter 返回仍需核验最终 `get_state`。`next` 不带原生 busy 行为，也不降级为 steer；`steer` 和 `followUp` 保留原生语义。前置设置失败不表示 setter 一定未生效，但不会发送该次 Prompt；Prompt 已写而回执未知仍不重试。
- Codex 在本阶段只占据配置的不可用实例。`codexAdapter` 是 P5 组装位置，不会运行 Codex、Fake 或替代 Pi。仅 Codex 配置不初始化 Pi 使用量查询，不通过旧 Dashboard 扫 Pi，旧私有发现记录不报告 Pi 目录。

## 验证边界

测试从仓库根目录 `. tests/e2e-env.sh`，检查 `[[ $HOME == /tmp/mogu-e2e.* ]]`，设 `GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local`。`TestMultiBackendNativeRoutePreflight` 和 `TestMultiBackendFakeRoutedWrites` 实际匹配并各通过 race ×10。受控 Python 子进程记录的 setter 与三次输入顺序可区分不实 ACK、重复 setter、忙时错发、图片和不同的 streamingBehavior。另运行 `go test -race -count=5 ./internal/daemon/{driver/...,execution,backend/pi}`、相关包的 `go vet`、架构测试。没有启动真实模型或接触原生账号。

当前独立检查 `go test -count=1 ./cmd/mogud ./internal/daemon` 在共享契约 `proto.ModelRoute` 尚未加入时编译失败；不在这里另造 wire 类型。`TestMultiBackendConfigStrict`、`TestMultiBackendCLIOnlyCodex`、`TestMultiBackendCLIOverridesInstance`、`TestMultiBackendRouteCatalogInstances`、`TestMultiBackendConfiguration` 已编写，须在协议类型合入后运行，不算已通过。WebSocket 协商、操作账本、逻辑队列和实际调用 `liveRouteCatalog` 由 wire 集成验收，不以 driver 子进程测试代替。
