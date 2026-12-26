# 0.7.115

Phase 1：Gen UI 双向交互协议、ResultEditor 活文档与宽屏双态工作台。Android 正式包版本号为 153。

## Gen UI 双向动作（类 A2UI 1.0）

- 新增 `POST /api/sessions/{id}/surfaces/{surface}/action`：`surface_id / revision / action / payload / trigger_turn`。
  动作白名单 `apply_params | select_option | submit_form | next_step`，payload 结构、深度与长度受限。
- 卡片按当前会话与角色范围查询；**版本落后返回 409 并附最新 surface 快照**，前端自动刷新后重试。
- `trigger_turn: true` 把校验后的动作封成结构化用户消息，注入下一轮 turn，模型据此继续推演。
- 服务端只读绑定：卡片可写 `{{host.summary}}`、`{{job.<id>.status}}`、`{{job.<id>.kind}}`，显示时由宿主解析（未知显示 `—`）。
- `present_card` 组装时先归一化再校验：第一次失败返回字段级问题清单，同一 turn 允许一次自动重试；再次失败不落坏数据，降级为纯文本摘要卡。
- 前端：计算器「按当前参数继续推演」（网格归一化后的参数）、`compare_cards`「采用此方案」、`form_compact`「提交答案」；提交态防重复点击。

## ResultEditor 活文档

- 划词工具条：精简 / 扩写 / 改语气 / 解释 / 自定义指令；后端 `POST /api/sessions/{id}/documents/rewrite` 只收选区、前后各 3 行上下文与指令，独立无工具的一次性模型调用，只返回替换片段。
- 行级红绿 Hunk Diff：逐块接受 / 拒绝，全部接受 / 全部放弃，撤销到上一版本；20 步内存版本栈。
- 导出 `.md`、`.html`（基础阅读排版）、浏览器打印 PDF；保存仍走「另存为课件」。
- 作业详情中的文本 / 代码产物与输出可「在编辑器中打开」直达编辑器。

## 宽屏双态工作台与状态

- 桌面 ≥1200px 可把 ResultEditor、跨会话作业板与大尺寸卡片「固定到右侧」：460–540px 可拖拽 / 可折叠侧栏（左聊右改、左聊右看日志）；移动端保持原底部抽屉与图标菜单。
- 四组语义状态色与克制微动效（thinking / running / awaiting_approval / reconnecting），尊重 `prefers-reduced-motion`；输入区上方态势胶囊可点击跳转作业或审批。
- 语音入口：Android 桥优先，其次 Web Speech API，不支持自动隐藏；识别文本写入当前会话草稿。

## 本轮验证

- 前端 `typecheck`、52 个测试、`build`、`check` 通过。
- Windows `go build ./...`、`go vet ./...` 与 Linux amd64 交叉 build/vet 通过；Phase 1 指定包集 11 包测试通过。
- 本机 Windows 的 `go test -race` 因 MinGW 运行时 0xc0000139 无法启动（环境限制，非测试失败）。
