# 0.8.0

Phase 4 收口：RootlessOCI 配额与 Worker 内存预算、MCP Apps 宿主沙箱、分支清理。Android 版本号 156（versionName `0.8.0`）。
Phase 3 内容见 [0.8.0-alpha](build-0.8.0-alpha.md)（零 CGO SQLite、BM25+RRF 混合检索、RunCoordinator）。

## RootlessOCI 配额

- `NewRootlessOCI` 不再在 `CPUMilli == 0` 时隐式取 `min(2, GOMAXPROCS)` 个核：**CPU 配额必须显式配置**，否则
  `ErrUnavailable: OCI CPU quota (CPUMilli) must be set explicitly`。显式配额继续生成 `--cpus`，并在启动后由
  `limitsApplied` 对照 cgroup `memory.max/memory.swap.max/pids.max/cpu.max` 校验。

## Worker 内存预算与并发闸门

- `WorkerMemoryBudget(ceiling, taskMemory, concurrency)`：要求 `ceiling ≥ taskMemory × concurrency + 128 MiB` 预留；
  无 cgroup 上限（开发机）跳过；并发限制 1–16。
- `worker_linux.go` 启动时沿 `/proc/self/cgroup` 向上读取第一个数值 `memory.max` 并校验预算，不足即拒绝启动。
- 新增 `shellGate` 信号量：`POST /v1/shell` 同时最多 `CHAT_SHELL_CONCURRENCY` 个调用（默认 **1**，满了排队，
  ctx 取消返回 503），与启动校验的并发数一致。
- `deploy/shell-worker.env.example` 增加 `CHAT_SHELL_CONCURRENCY=1` 与预算说明。
- 线上配置核对：worker `MemoryMax=640MiB`、单任务 `512MiB` → `512+128=640` 恰好通过；仓库 unit 默认
  `1GiB` / 768MiB → `768+128=896 ≤ 1024` 通过。

## MCP Apps 宿主沙箱

- Go 侧 `internal/mcpapps`：`Sandbox="allow-scripts"`（不含 `allow-same-origin`）、默认拒绝 CSP、postMessage
  JSON-RPC 2.0 白名单（`ui/initialize`、`ui/notifications/*`、`ui/message`、`ui/open-link`、
  `ui/request-display-mode`、`ui/update-model-context`、`tools/call`、`ping`）、256 KiB 上限、请求/通知 id 语义、
  `SafeLink` 仅 https 无凭据。
- 前端镜像：`frontend/src/components/mcpAppBridge.ts`（同一白名单、`isTrustedMcpAppSource` 要求
  `source===contentWindow && origin==='null'`、CSP meta 注入）与 `McpAppFrame.tsx`
  （`sandbox="allow-scripts"`、`referrerPolicy="no-referrer"`、仅接受本 frame 的白名单消息）。
- 说明：尚未接入 MCP 资源来源/聊天界面，组件已就绪但未挂载。

## 收口

- 删除已合并的 `codex/stability-0.7.95`（本地 + 远端）与 `codex/sandbox-reliability`（含 `.cache/sandbox-reliability` worktree），
  本地/远端只剩 `master`。
- 未完成项（记录）：RootlessOCI 按 instanceID 隔离锁（现 `MaxInstances` 钳为 1，单 GraphRoot 独占 flock）、
  OCI 快照回滚、MCP Apps 资源来源接线。

## 本轮验证

- 前端 typecheck / **61** 测试 / build / check；Go 指定包集测试；Windows 与 Linux amd64（CGO_ENABLED=0）build+vet；
  AstrBot Python 桥接测试。
- 本机 Windows `go test -race` 因 MinGW 运行时（0xc0000139）不可用，沿用环境限制说明。
