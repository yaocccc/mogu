# P7 验收补项：目录消失与扫描中途认证失效

本次只增加 `internal/daemon/discovery_edges_wire_test.go` 中两个 Linux 回归测试，未改变生产逻辑。测试以两条独立 WebSocket 连接访问同一 daemon，经生产 Codex 适配器与独立 stdio 夹具通信。目录和 SQLite 索引是真实的；线程、历史和认证故障为合成数据。未登录、未联网调用模型，也未对真实账号状态作判断。

| 项目 | 触发条件 | 验证结果 |
|---|---|---|
| A03：目录分组与手工置顶 | 在临时空仓库执行 `git worktree add --orphan -b linked …/linked/project`，确认已注册。主工作区与关联工作区都叫 `project`，另有指向主工作区的符号链接。两个真实项目手工命名，其中一个置顶；Codex 发现六条记录：主目录两条、关联工作区两条、软链接一条、无 CWD 一条。 | 两连接的 `sessions.dirs` 顺序相同，只有四个组；`sessions.list` 全量和按目录过滤的原生 ID、逻辑 ID、CWD 对应，不按 basename、Git 根或链接目标合并。工作区移除并完成显式重扫后，原逻辑 ID 不变。两次读取的 `projects.json` 字节、inode、mtime 一致，两客户端读出的别名、置顶、顺序、LastUsed 未变。 |
| A03：实际删除目录与未定位 | 在工作区存在时选定有效模型，然后 `git worktree remove`；确认目录已不存在，再用原选择版本提交。另一个客户端首次冷开该目录的另一条历史。单独打开原生 `cwd:null` 的行并尝试选择、提交。 | 原先有效的提交返回 `unavailable/unlocated_cwd`，另一条历史仍返回指定的助手正文。未定位会话返回空 CWD 和只读状态，不接受选择或提交；原生侧对所有请求记账，`thread/start`、`thread/resume`、`turn/start`、`turn/steer` 均为零。没有借用 daemon 的默认目录。 |
| A19：扫描中的认证失败与恢复 | 两个独立实例先完整扫描。在下一轮把两者都扣在原生 `thread/list` 第二页，仅释放健康实例，让其第二页新增一条。再让另一实例第二页返回受控认证错误（模拟 JSON-RPC `-32001`）。原先位于失败实例第二页的会话在该轮未再观察到。 | 失败实例仍在等待时，健康实例已发布新行并标记完整。失败响应后，两连接都能列出全部四个不同的 ID；旧行仍属于原逻辑会话，未被标 missing，并通过 `source` 对应到 `discovery` 中的 `incomplete / complete:false`。取消故障并重扫后，该实例恢复 `available / complete:true`，四个 ID 不变、无 writer。这是**实例扫描不完整**的错误标记，而非针对线程的不存在证明或经验证的登录状态。 |

## 复现

Linux、Python 3、支持 `worktree add --orphan` 的 Git（实测 2.56.1）。Git 操作只在测试创建的临时仓库执行，不需要提交或访问宿主 Git 配置。以下命令在仓库根目录执行：

```bash
. tests/e2e-env.sh
[[ $HOME == /tmp/mogu-e2e.*/home && $CODEX_HOME == "$MOGU_E2E/"* ]] || exit 1
export TMPDIR="$MOGU_E2E/tmp" GOPROXY=off GOSUMDB=off GOTOOLCHAIN=local GORACE=atexit_sleep_ms=0
mkdir -p "$TMPDIR"
go vet ./internal/daemon ./internal/daemon/catalog
go test -count=1 -v -run '^Test(MultiBackend(Discovery(Worktrees|AuthLoss)Wire|IsolatedModelListWire|ScannerEvidence|StorePageBeforeDirectorySummary)|DashboardSharedScan|ProjectsInStateDir)$' ./internal/daemon ./internal/daemon/catalog
go test -race -count=10 -v -run '^TestMultiBackendDiscovery(Worktrees|AuthLoss)Wire$' ./internal/daemon
go test -count=1 ./internal/daemon/catalog ./internal/daemon
go test -race -count=1 ./internal/daemon/catalog ./internal/daemon -timeout=600s
```

以上命令退出码均为 0。定向命令实跑七项，两个新增用例各通过十轮 race；日志为 `/tmp/mogu-e2e.G2erlF/{vet,regression,race}.log`。两包全量普通与 race 日志为 `/tmp/mogu-e2e.X7Ijl9/{all,all-race}.log`。A19 的规模、游标循环和 Dashboard 共享扫描仍见 [规模验收](p7-scale.md) 和 `TestMultiBackendScannerEvidence`、`TestDashboardSharedScan`。本次没有重跑全仓或客户端矩阵。
