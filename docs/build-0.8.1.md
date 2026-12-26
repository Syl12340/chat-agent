# 0.8.1

0.8.0 收口补丁（Android 0.8.1 / versionCode 157）：质量、一致性与安全加固，无新增大功能，未挂载 McpAppFrame，未改变既有外部 API 契约。

## sqlstore 与幂等

- **PRAGMA 写入 DSN**：`Open` 统一构造 `file://` DSN，带 `_pragma=busy_timeout(5000)`、`journal_mode(WAL)`、`synchronous(NORMAL)`、`foreign_keys(ON)`；保留 `SetMaxOpenConns(1)`，连接重建或放宽连接数也不会丢 PRAGMA。
- **receipt note / 删除**：`RecordReceipt` 支持可选 note 参数并真实写入 v2 的 `note` 列，重放返回原 note；新增 `GetReceipt`、`DeleteReceipt(kind, key)`（按 kind 精确删除）。
- **gradeReview 补偿回滚**：占键成功后 `reviews.Grade` 失败 → 立即 `DeleteReceipt` 回滚刚占的 Idempotency-Key（回滚失败记 log），返回 500；同 key 重试可正常评分，不再误命中 `Idempotent-Replayed: true`。
- 测试：`TestSQLStoreDeleteReceiptAndNoteRoundTrip`、`TestGradeReviewRollsBackReceiptOnStoreError`。

## 宿主能力代理回执与去重持久化

- `hypercall.ReceiptStore`（`HasConsumed` / `MarkConsumed`）可选接口 + `Options.Receipts`：
  - `handle()` 内存无记录时查持久账本，已消费 → `denied / ACTION_ALREADY_CONSUMED`；
  - `Approve()` 放行前再次查账本，审批验证通过后立刻 `MarkConsumed`（note=动作名），单次使用；
  - 未注入时保持原有内存 15 分钟 TTL 行为。
- `internal/api`：`sqlReceiptStore` 适配器（kind `hypercall_approval`）+ `Server.hypercallOptions` 挂接。
- **渠道打断去重**：`channelInterruptionNote` 用 sqlite receipts（kind `channel_interruption_note`，key=deliveryID）判重；仅 `s.sqlite == nil` 或存储失败时回退内存 map；注记文本构建成功后才占键。
- **surfaceRepaired FIFO**：新增 `surfaceRepairedOrder`，上限 512 条，逐条淘汰最旧，不再整表清空；最新活跃回合的自修计数保留。
- 测试：`TestHypercallBrokerRejectsReplayAfterRestartWithSQLStore`、`TestChannelInterruptionNotePersistsAcrossRestart`、`TestSurfaceRepairedEvictsOldestInsteadOfClearingAll`。

## MCP Apps 前端沙箱加固

- `sandboxedMcpAppDocument`：先用等长空格屏蔽 HTML 注释（含未闭合），再做标签扫描；剥离不可信 `<meta http-equiv="Content-Security-Policy">` 与 `<base>`；若存在真实 `<head>` 且在任何 `<script>` 之前则在其后插入，否则在文档最前（doctype 之后）建 `<head>` 注入 —— CSP meta 永远不在注释内且先于任何脚本。
- `parseMcpAppMessage`：`TextEncoder` 的 UTF-8 字节长度 > 256 KiB 直接拒绝（对象先 `JSON.stringify`，序列化异常返回 null）。
- 测试：注释绕过、script 先于 head、剥离 CSP/base、多字节超限等。

## 内存配额对齐与 503 提示

- **start.sh**：进程内 shell cgroup `memory.max` 128 MiB → **512 MiB**；导出默认 `CHAT_SHELL_TASK_MEMORY_BYTES=402653184`（384 MiB）→ 384 + 128 预留 = 512 ✓。
- **chat-agent.service**：`MemoryMax` 256M → **768M**（主进程 GOMEMLIMIT 160MiB + 512MiB shell 预算）。
- **cgroup_linux.go**：创建任务组前读 `$CHAT_SHELL_CGROUP_ROOT/memory.max`，校验 `task + 128 MiB 预留 ≤ ceiling`（`max`/缺失跳过）→ 不足即报错。
- **503 提示**：worker 的 `503 shell worker is busy` 现作为 `workerRejection(503)` 上抛（不再落入 outcome_unknown）；前端 `shellErrorText` 映射为「沙箱正在执行其他命令，请稍候重试」，用于作业详情/列表错误与沙箱重置提示。
- **RootlessOCI CPUMilli 核对**：全仓无 RootlessOCI 配置模板/部署脚本；唯一构造点 `NewRootlessOCI` 已要求显式 `CPUMilli`，测试均显式给值，无需再补配置。
- 测试：`TestCheckTaskMemoryCeiling`、`TestWorkerBusy503IsRejectedNotOutcomeUnknown`、`frontend/tests/shellErrors.test.mjs`。

## 验证

- 前端 typecheck / **65** 测试 / build / check（SW `chat-shell-0.8.1.f8e9217dae06e981`）。
- Go 指定包集（sqlstore、hypercall、api、presentation、courseware、mcpapps、probe、vmruntime、workspace）全过（api 80.5s）。
- Windows `go build ./...` / `go vet ./...` 通过；Linux amd64 `CGO_ENABLED=0` `go build ./...` / `go vet ./...` 通过。
- **Linux 真机 `-race`（服务器 Ubuntu 24.04，Go 1.26.2，gcc 13.3）**：
  `go test -race -count=1 ./internal/sqlstore/... ./internal/hypercall/... ./internal/vmruntime/... ./plugins/builtin/workspace/... ./internal/api/...`
  → 全部 ok（sqlstore 1.256s、hypercall 1.103s、vmruntime 1.071s、workspace 1.841s、api 58.657s），`EXIT=0`；
  linux-only 单测（vmruntime `rootless_oci_linux_test.go`、workspace `*_linux_test.go`）随包在 Linux 上真正执行。

## 备注

- 仓库内没有 `hypercall.Broker` 的生产构造点（仅测试与外部 launcher 使用 `hypercall.New`）；`internal/api` 以
  `Server.hypercallOptions(...)` + `sqlReceiptStore`（kind `hypercall_approval`）向 launcher 提供挂接口。
- 0.8.1 发布：server `20261226-081-01`（SHA-256 `001865949ef5d86916073d86389e6041a73cb09184c08af4b56604befbc16acc`，
  19,394,722 B），APK `android-20261226-06`（SHA-256 `63db46676999d4fa21636ba7ff79083da55062bf86a1e13c3eee251a191b71c5`，
  907,831 B），备份 `/root/backup-20261226-081-01/`。
- 部署后实测：chat-agent `MemoryMax=768MiB`、shell cgroup `memory.max=512MiB`、worker `MemoryMax=640MiB`；
  两服务 active、`NRestarts=0`、`verify-live-readonly.py` exit 0、`rollback.sh --check` exit 0。
