# 交接报告 · chat-agent 0.7.68（对话版式对齐 DSH）

给外部模型参考用。读完这一份应当能独立判断下面每个问题，不需要再翻对话记录。

后续实施和验证见 [0.7.68 沙箱执行与网页交接](shell-runtime-0.7.68.md)。下方保留原始工作树交接记录。

0.7.73 接手状态：会话过程按提供商返回的步骤显示思考，输入区统计支持展开查看用量，`web_script` 可将浏览器视口截图交付为工作区 PNG。Q3 过程折叠、Q6 运行中补充、Q8 跨轮网页发现与多来源配置已有实现。Q1 采用按模型配置，ECNU Max 和 Plus 的默认值可对照 [ECNU 模型文档](https://developer.ecnu.edu.cn/vitepress/llm/model.html)。权限档位和按上下文水位压缩属于独立策略决策。

## 1. 项目与硬约束

- **chat-agent（CA）**：Go 1.26 单体服务 + 嵌入式 PWA（`web/`，原生 JS，无框架）+ Android WebView 外壳（APK 内只多一个 `assets/export-bridge.js`）。
- **部署约定**（`AGENTS.md`）：「部署」= 服务器推送 + APK 打包发布两件事，两侧都要报版本标识与 SHA-256，都要备份与回退命令；某一侧没变也要明说。**有子代理持有工作树时不部署**，由主代理统一推。
- **不造假**是硬要求：界面上的数字必须来自真实测量；拿不到分母就不显示百分比；模型的提示词只描述实际注册的能力。
- **可复用 DSH 源码**（MIT）。已在上游 `fcc0ad46` 上记录引用文件（`THIRD_PARTY_NOTICES.md`）。
- 参考检出：`.cache/dsh-src`（DSH `0.2.2-rc.1`，monorepo）。
- 线上：`/opt/chat-agent/releases/<release>` + `current` 软链，systemd `chat-agent`，`127.0.0.1:9991`；上一版 **server 0.7.67 / APK 0.7.67-debug (code 105)**。

## 2. 本轮目标

把会话页与输入区重排成 DSH 的版式。用户列了 7 项：

1. 单对话底部的 token 用量信息；
2. 产物信息；
3. 工具调用/操作**穿插在输出中**，不再被「工具调用」统一收纳进抽屉；
4. 思考（CoT）穿插其中；
5. 模型选择放在思考强度旁边；
6. 沙箱权限放在输入窗体左边；
7. 轮/步数/速率、上下文已用百分比显示在窗体底部；
8. 没有「合并任务」复选框。

## 3. 已经做完的（工作树未提交）

### 3.1 消息流：过程行与正文合并成一列

- `web/app.js:483` 起，卡片内原来的 `.tool-logs`（过程）+ `.message-body`（正文）两个容器合并为 **一个** `.message-flow`；`appendSegment` 与 `toolLog` 都往它追加，所以顺序就是事件顺序。
- `web/app.js:584` `placeToolRow` 取代了原来的 `groupToolLog`：**取消「第 2 条起折叠成 N 个工具调用」**。
- `web/app.js:737` `showReasoning` 改为把思考行 **prepend** 到该列（思考发生在回答之前），折叠时是一行「思考 · 摘要」，摘要取最新完成段落的首行（运行中会随段落推进），`web/app.js:725`。
- 样式在 `web/dsh-parts.css`（新增约 275 行）：过程行 = 24px 单行、13px 字、`[标记] 标题 · 次要说明 …… ›`，展开后正文缩进 22px。度量取自 `ui-tool/.../ToolRow.module.css` 与 `ui-chat/.../ReasoningRow.tsx`。
- 顺带修掉两个被重排暴露的既有 bug：
  - assistant 消息只带 tool_calls、`content` 为空时，`setText('')` 会产生一个空气泡。它原本是 body 的唯一子元素被 CSS 隐藏，进了共享列就变成工具行上方的空边框（`web/app.js` `setText` 加 `else if (value)`）。
  - `web/channels.js` 把渠道面板插在 `#host-tools` 之前，而该节点已随权限控件移出设置对话框；锚点改为 `#model-configs`。

### 3.2 回合尾部：产物 → 用量 → 操作

- 产物（`.task-artifacts`）、用量行（`.turn-stats`）、操作（`.message-actions`）按此顺序插在消息末尾；助手生成的图片（`.message-attachments`）从正文**之前**移到回合尾部。
- 依据：`ui-chat/.../TurnTailNodeView.tsx` 的 turn tail = 产物 slot + 图标动作（含每轮用量）。

### 3.3 输入区

- `#model-picker` 从**标题栏**移入 `.composer-bottom`，与 `#thinking-picker` 相邻（`ui-model-selection/src/client/slots.ts` 里模型座本身承载 provider/model/reasoning）。
- 权限档位在输入框最左（`+` 之后），下拉两档 `仅对话` / `可运维服务器`，高风险档位切换前 `confirm()` 确认。实现见 `web/host-tools.js`，复用既有 `/api/host-tools` 与 `/api/host-tools/sessions`（设备管理员限定，服务端本来就是这个粒度）。
- **删掉** `#supplement-toggle`（「并入当前任务」）与其 CSS/回传字段。
- 新增 `#composer-dock`：`N 轮 · M 步 · 速率`、`总 token · 缓存命中`、`上下文 X%`（`web/app.js:842` `summarizeDock`、`:904` `updateDock`、`:878` `contextReading`）。

### 3.4 服务端：可选的上下文窗口

- `ChatModel.ContextWindow`（`internal/api/chat_options.go:23`）+ `api.Config.ContextWindow`（`internal/api/server.go`）+ 环境变量 `CHAT_CONTEXT_WINDOW`（`cmd/server/main.go`），默认 **0 = 未声明**；0 时 dock 只显示 `上下文 ~N token`，**不显示百分比**。
- 已写入 `deploy/chat-agent.env.example`（注释形式）。

### 3.5 文档与合规

- `docs/ui-layout-align-dsh-0.7.68.md`：七项改动与 DSH 依据的对照表、各项数字口径、配置说明、验证记录。
- `THIRD_PARTY_NOTICES.md`：补充本次引用到的 7 个 DSH 客户端文件（度量与顺序，未拷贝运行时）。

### 3.6 版本号

- 服务端 `0.7.67 → 0.7.68`；Android `versionCode 105 → 106`、`versionName 0.7.67 → 0.7.68`。

## 4. 验证证据

用**真实页面**（`app.js` 原样加载，不裁剪）打 mock API 跑通渲染路径，再用 headless Edge 158 截图 + DOM 回读。四档视口 1280 / 1024 / 390 / 360：

- `scrollWidth === innerWidth`（无横向溢出）；
- 单回合 `.message-flow` 子节点顺序 = `["reasoning-log", "tool-log", "reply-bubble"]`；
- dock 回读 = `2 轮 · 3 步 · 44 tok/s` / `132.7K token · 缓存 20%` / `上下文 92%`；
- 每轮用量行 = `2 步 · 12.5K token · 缓存命中 33% · 43 tok/s`；
- `pageerror` 与 `console.error` 均为空。

`go build ./...`、`go vet ./...`、`go test ./internal/api/`（本次受影响包）通过。

**没有验证的**：真实 Android WebView、真机软键盘弹出时的 composer 高度、真实模型输出下的思考行表现。

## 5. 待决策问题（重点）

### Q1 上下文百分比的分母从哪来（阻塞体验）

`CHAT_CONTEXT_WINDOW` 默认 0，因此线上 dock 会显示 `上下文 ~132.7K token` 而没有百分比 —— 用户明确要的是百分比。

不知道 ecnu-max / ecnu-plus 的真实提示容量，也没有公开文档。**猜一个数会让「实测 token 数」和「推算百分比」并排显示且无法区分，属于造假**，所以没有配。

可选项：
- (a) 运维确认模型容量后写一行 `CHAT_CONTEXT_WINDOW=...`（最小改动，全局一档）；
- (b) 改成**按模型**的容量（`CHAT_CHAT_MODELS` JSON 里每项已有 `context_window` 字段，`validChatModels` 已校验），运维按模型填；
- (c) 向 provider 查询容量（现在没有任何接口给这个信息）。

我的倾向：先 (a) 拿到一个真实数字，长期走 (b)。

### Q2 「沙箱权限」在 CA 里只有两档，不是 DSH 的四档

DSH 的权限预设是 read-only / workspace-write / danger-full-access / auto-review，每档决定**工具可用集**。CA 服务端只有会话级「是否开放服务器运维」（`/api/host-tools/sessions`，设备管理员限定），而且维护动作**始终**要逐次人工批准（`/api/approvals`）。

所以 UI 现在诚实地只有两档。要不要把服务端授权模型扩成多档（只读运维 / 可写运维 / 全权）是**产品决策**，UI 补不出来。

### Q3 工具行全展开后，长回合会很长

一个 20 次调用的回合 = 20 行 × 24px ≈ 480px。DSH 也一样（process row 全在流里），但 DSH 有一个 **回合级「过程折叠」总开关**（`ui-chat/.../TurnProcessNodeView.tsx` 的 `turnProcess.foldable/open`），能一键收起整段过程。

CA 现在缺这个总开关。建议加：回合首部一个「过程」按钮，一键收起/展开该回合所有过程行。这是我认为**最值得马上补**的一项。

### Q4 思考行是「回合级聚合」，不是逐步穿插

`renderHistory` 在有 turn 记录时用的是 `root.reasoning_content`（整轮聚合），所以一个回合只有**一行**思考，即使模型在中间步骤也思考过。历史里 `messages[]` 每条 assistant 都带自己的 `reasoning_content`，理论可以按消息逐个渲染成多行。

需要决策：
- (a) 保持一行聚合（现状，信息密度高、篇幅稳定）；
- (b) 改成每条 assistant 一行思考（更接近 DSH 的真实穿插，但一回合可能出现 3–8 行思考）。

风险：调 provider 拿到的 `reasoning_content` 是否每步都有，我没在真实会话里核对过。

### Q5 部署被并行子代理阻塞

`web-script` 子代理仍在改 `internal/webscript/**` 与 `plugins/builtin/workspace/plugin.go`（工作树里已有 `web_script_test.go`、`web_script_live_test.go`）。按约定，子代理持有工作树时不部署。它完成后由主代理统一构建、测试、推送服务器并打包 APK。

### Q6 服务端 `supplement` 能力与 UI 脱节

UI 复选框删了，但服务端 `TurnSubmission.Supplement`、`Store.MarkSupplement/UnmarkSupplement`、`Agent.AddSupplement/takeSupplements/FlushSupplements` 及其测试都还在。保留的理由是「将来可以由指令触发并入」，删除的理由是「没有入口的死代码」。

### Q7 dock 没有详情面板

DSH 的两枚胶囊点击会打开详情（时间分解、token 分桶）。CA 现在是 `<span>` + 原生 `title`，**故意做成不可点**，避免假 affordance。如果要可点，需要新写一个浮层（CA 没有通用 popover 组件）。

### Q8 上一轮搜索子代理遗留

`search-layer` 已完成（`internal/webtools/**`、`plugins/builtin/search/**`、`assets/role-skills/web-research/SKILL.md`），但它报告了两件超出其所有权的事：

- 「跨轮的能力发现」需要在 `pluginapi.TurnFacts`（`internal/pluginapi/plugin.go:86`）加**会话级**「已上网」事实，并在 `internal/probe/assembly.go:163` 与 `internal/api/plugin_tools.go:99` 透传。现在的事实是**按轮**的，用户下一轮说「打开第二条」时读取工具会消失。
- 多来源搜索（`Config.SearchURL` 已支持最多 3 个来源）缺一个环境变量入口（`cmd/server/main.go:132 searchEngine()`）。

### Q9 压缩策略与上下文窗口

CA 的上下文压缩按**回合数**（`KeepRecentTurns`，默认 4），不是按占用量。有了真实 `CHAT_CONTEXT_WINDOW` 之后，是否要改成「占用超过阈值才压缩」是另一个改动面（当前默认配置下不会触发）。

## 6. 小问题（不影响交付）

- 390px 宽时模型名截断成 `ECNU ...`（`<select>` 到 min-content 后无法再显示；title 里有全名）。
- 「思考 · 高」开启时用主色边框，模型胶囊是中性边框，二者并排时视觉效果不对称。
- `AI 的回答可能存在偏差` 那行与 dock 挨得较紧。
- `web/dsh-parts.css` 已是第 6 个叠加样式表（`style.css` → `chat-ui.css` → `dsh-look.css` → `dsh-parts.css`），覆盖链越来越长，长期该合并。

## 7. 关键文件

| 文件 | 作用 |
| --- | --- |
| `web/app.js` | `card()`（483）、`placeToolRow`（584）、`reasoningHeadline`（725）、`showReasoning`（737）、`summarizeDock`（842）、`contextReading`（878）、`updateDock`（904） |
| `web/index.html` | composer 重排、`#permission-control`、`#composer-dock` |
| `web/host-tools.js` | 会话级权限档位（两档 + 确认） |
| `web/chat-input.js` | `selection()` 去掉 supplement；新增 `contextWindow()` |
| `web/dsh-parts.css` | 过程行、composer 工具栏、dock、回合尾部全部新样式 |
| `internal/api/chat_options.go` | `ChatModel.ContextWindow` 与 `chatModels()` 填充 |
| `internal/api/server.go` | `api.Config.ContextWindow` 与启动校验 |
| `cmd/server/main.go` | `CHAT_CONTEXT_WINDOW` 解析 |
| `docs/ui-layout-align-dsh-0.7.68.md` | 本轮设计说明与依据 |

## 8. 复现验证的方法

`.cache/shotkit/` 里是可复用的验证工具（不随产品发布）：

- `serve.mjs`：本地静态服务（Python `http.server` 在 Windows 上会给 `.js` 回 `text/plain`，模块脚本会被拒，所以用 Node 起）；
- `live.mjs`：拦截 `/api/*` 返回 mock、加载真实 `app.js`、回读 DOM 并截图（1280/390 两档）；
- `node live.mjs` 需要先起 `serve.mjs`，并设 `PREVIEW_BASE=http://127.0.0.1:8792`。
