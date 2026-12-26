# CA 0.7.114 → 0.8.0 演进收口

四个 Phase 全部落地并发布三次：0.7.115、0.7.116、0.8.0-alpha、0.8.0。

| Phase | 范围 | 代表提交 | 发布 |
|---|---|---|---|
| 1 | Gen UI 双向动作协议、ResultEditor 活文档、宽屏双态工作台 | `feab64e` `cb39d1e` `7f5b16f` `72c0051` `045312d` | **0.7.115** / 153 |
| 2 | 陪伴节律控制台、渠道打断回喂、富媒体 pacing、EduWork（FSRS / 复习 / 学情图表 / guided_step） | `dc719ff` `718cac7` `71485e1` `df12bd8` `901d260` `b6f03cb` `f7ab163` | **0.7.116** / 154 |
| 3 | 零 CGO SQLite + receipts 幂等、BM25 + RRF k=60 混合检索、RunCoordinator | `1466d59` `8e8794b` `cb7fb80` `5a669c6` `619c718` | **0.8.0-alpha** / 155 |
| 4 | RootlessOCI CPU 配额、worker 内存预算 + 并发闸门、MCP Apps 宿主沙箱、分支清理 | `99d6f10` `6de0add` `e1a3f41` `8d65b94` `c53ae34` | **0.8.0** / 156 |

## Phase 1 — 0.7.115
- `POST /api/sessions/{id}/surfaces/{surface}/action`：action/payload/revision/trigger_turn；409 带 latest；结构化 `TurnText()` 注入；`present_card` 校验→自修→降级。
- ResultEditor 活文档：`documents/rewrite`（60s/1600 tokens）、hunk diff/apply、20 步历史、md/html/print 导出。
- 语义状态胶囊（审批 > 重连 > 思考 > 任务）、Web Speech 语音入口、宽屏 pinned workbench（460–540 可调/可折叠，<1200 隐藏）。

## Phase 2 — 0.7.116
- 渠道 `unknown/interrupted` 半途打断：下一轮注入「已发 N/M 段 + 已发前缀」，每条只消费一次。
- 节律控制台 `GET/PUT/DELETE /api/sessions/{id}/rhythm`：主动开关、静默时段、最大气泡（1–3）、表情包、语音；revision 乐观并发。
- 未回退避：1x→2x→4x→暂停；关怀 `defer_minutes`；`[voice:…]` TTS 节点经 OneBot `record` 发送。
- FSRS-4.5 + `ReviewStore` + `GET /api/reviews` / `POST /api/reviews/{id}/grade`；学情图表预设（bar/line）；`guided_step` 呈现节点。

## Phase 3 — 0.8.0-alpha
- `internal/sqlstore`：modernc SQLite（零 CGO）、WAL、编号迁移（schema_migrations）、KV、receipts（首写胜出 / kind drift / prune）。
- Server 启动打开 `store/state.db`；复习评级 `Idempotency-Key`（重放不重复计 Reps，冲突 409）。
- `internal/retrieval`：BM25（k1 1.2 / b 0.75）替换 TF-IDF；`FuseRRF`（k=60）；`RankHybrid`；`Server.hybridRank` 接 embedder（失败回退 BM25）。
- RunCoordinator（`internal/api/run_coordinator.go`）：活跃槽 / resident 上限 / ready 队列 / parkReceipt。

## Phase 4 — 0.8.0
- `NewRootlessOCI` 去掉隐式 CPU 默认（必须显式 `CPUMilli`）。
- Worker 内存预算：`ceiling ≥ task × concurrency + 128MiB`；启动读 cgroup `memory.max` 校验；`shellGate` 并发闸门（`CHAT_SHELL_CONCURRENCY` 默认 1）。
- MCP Apps 宿主：`internal/mcpapps`（sandbox `allow-scripts`、默认拒绝 CSP、JSON-RPC 白名单、SafeLink）+ 前端 `mcpAppBridge.ts` / `McpAppFrame.tsx`。
- 删除已合并 `codex/stability-0.7.95`、`codex/sandbox-reliability` 分支及 worktree。

## 发布证据
| 版本 | 服务端 release | server SHA-256 | APK release | APK SHA-256 |
|---|---|---|---|---|
| 0.7.115 | 20261226-phase1-115-01 | 6f9c02257861…62f | android-20261226-02 | 8f9d8ee2982b…117 |
| 0.7.116 | 20261226-phase2-116-01 | 1249a991a9fd…5fe | android-20261226-03 | 34e7b0399e06…053 |
| 0.8.0-alpha | 20261226-phase3-080-alpha-01 | fb52e8c095da…b6b | android-20261226-04 | fca56fd970d5…d45 |
| 0.8.0 | 20261226-phase4-080-01 | acbd17df1f1b…098 | android-20261226-05 | 786b99a4ba4f…87b |

每次发布：`verify-live-readonly.py` exit 0、`NRestarts=0`、备份 `/root/backup-<release>/` 且 `rollback.sh --check` exit 0。

## 验收基线（0.8.0）
- 前端 typecheck / 61 测试 / build / check。
- Go 指定包集 14 包：presentation、probe、api、companion、channel、storage、retrieval、sqlstore、mcpapps、vmruntime、hypercall、workspace、web。
- Windows `go build/vet ./...`；Linux amd64 `CGO_ENABLED=0` `go build/vet ./...`。
- AstrBot 桥接 Python 8 测试。
- 环境限制：Windows 本机 `go test -race` 无法启动（MinGW 0xc0000139）；RootlessOCI linux-only 测试仅做 `GOOS=linux` 类型检查/编译，未在真机执行。

## 已知遗留
- RootlessOCI 按 instanceID 隔离锁（仍单 GraphRoot 独占 flock、`MaxInstances` 钳为 1）。
- OCI 快照回滚未实现。
- MCP Apps 资源来源/聊天界面接线未做（策略与组件已就绪）。
- `start.sh` 进程内 shell cgroup 128MiB 与默认单任务 384MiB 不一致（线上走独立 worker，不触发）。
