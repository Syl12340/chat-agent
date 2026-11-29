# 对话版式对齐 DSH（0.7.68）

这一轮把会话页和输入区重排成 DeepSeek Harness 的版式。依据不是截图猜测，而是
`.cache/dsh-src`（commit `fcc0ad46`）里对应组件的实测度量。改动的文件：
`web/index.html`、`web/app.js`、`web/chat-input.js`、`web/host-tools.js`、
`web/channels.js`、`web/dsh-parts.css`、`web/sw.js`，以及
`internal/api/chat_options.go`、`internal/api/server.go`、`cmd/server/main.go`。

## 七项改动与依据

| 改动 | DSH 依据 | CA 落点 |
| --- | --- | --- |
| 工具调用、操作、思考穿插在输出流中，不再统一收进折叠组 | `ui-tool/.../ToolRow.module.css`（24px 单行、13px、「标题 · 次要说明」左对齐）；`ui-chat/.../ReasoningRow.tsx`（思考是一行可展开的 process row，折叠时显示最新段落首行） | 卡片内 `.tool-logs` + `.message-body` 两段合并为一个 `.message-flow`；`showReasoning` 改为 prepend 到该列的思考行；`groupToolLog` 删除，第 2 条起不再折叠成「N 个工具调用」 |
| 回合尾部的 token 用量与产物 | `ui-chat/.../TurnTailNodeView.tsx`：产物 slot 在前、`MessageIconActions`（含用量）在后 | 产物、`.turn-stats`、`.message-actions` 按此顺序插在消息末尾；助手生成的图片从正文前移到回合尾部 |
| 模型选择紧挨思考强度 | `ui-model-selection/src/client/slots.ts`：模型座承载 `provider/model/reasoning selection` | `#model-picker` 从标题栏移入 `.composer-bottom`，与 `#thinking-picker` 相邻成一个控件组 |
| 沙箱权限在输入框左边 | `ui-conversation/.../InputBar.tsx` 的 `conversation.input.permission` 插在 `+` 之后；`ui-permission-presets/.../PermissionSelect.tsx` 的触发器形态 | 会话级服务器运维授权从设置对话框移成 `.composer-bottom` 最左的下拉（`仅对话` / `可运维服务器`），开高风险档位前要求确认 |
| 轮/步/速率、上下文已用百分比在窗体底部 | `ui-chat/.../StatsPills.tsx`（activity 与 usage 两枚胶囊）与 `ui-conversation/.../ContextMeter.tsx`（环 + 百分比） | 新增 `#composer-dock`：`N 轮 · M 步 · 速度`、`总量 token · 缓存命中`、`上下文 X%` |
| 去掉「并入当前任务」复选框 | — | `#supplement-toggle` 删除；`chatInput.selection()` 不再回传 `supplement`。服务端能力保留（`TurnSubmission.Supplement`），但界面不再提供 |
| 上下文百分比只在有真实上限时显示 | `ContextMeter` 在拿不到 pressure/capacity 时返回 `null` | 新增可选配置 `CHAT_CONTEXT_WINDOW`（token 数，0 = 未声明）。未配置时 dock 只显示 `上下文 ~N token`，不编造百分比 |

## 数据口径

- **轮/步**：turn store 里每一轮 `stats.steps` 之和，轮数为有统计的 turn 数。
- **速率**：Σ`output_tokens` ÷ Σ`decode_ms`。分母只算实际生成时间，不含等首字
  的延迟，所以它描述的是写出速度而不是响应速度。
- **token 总量**：提示侧三个计费桶（未缓存输入 + 缓存读 + 缓存写）加输出。
- **缓存命中**：缓存读 ÷ 提示侧计费总量。只算提示侧，否则回复越长命中率越假地下降。
- **上下文已用**：最近一次请求的提示侧 token 数，也就是下一次请求真正要携带的量。
  分母是 `CHAT_CONTEXT_WINDOW`，没有配置就不给百分比。

每轮那行（`6 步 · 12.4K token · 缓存命中 87% · 38 tok/s`）沿用原有口径，位置
移到回合尾部、产物之后。

## 上下文窗口配置

ecnu 平台没有公开 ecnu-max / ecnu-plus 的提示容量，所以默认不配置：

```
# 在 /etc/chat-agent/chat-agent.env 里加一行，填模型真实的提示容量
CHAT_CONTEXT_WINDOW=131072
```

配错比不配更糟：dock 上的数字会和实测 token 数并排显示，读者无法分辨哪个是
测出来的、哪个是推算的。没配置时只显示已用 token 绝对量。

## 验证

用真实页面（`app.js` 原样加载）打 mock API 跑通渲染路径，检查
`edge` 的 headless 截图与 DOM 回读：

- `flowChildren` 为 `["reasoning-log", "tool-log", "reply-bubble"]`，顺序与消息顺序一致；
- dock 输出 `2 轮 · 3 步 · 44 tok/s` / `132.7K token · 缓存 20%` / `上下文 92%`；
- 1280 / 1024 / 390 / 360 四档 `scrollWidth === innerWidth`，无横向溢出；
- 控制台与 `pageerror` 均为空。

同时修掉两个被这次重排暴露的既有问题：

1. assistant 消息只带工具调用时，`setText('')` 会产出一个空气泡。它原先作为
   body 的唯一子元素被 CSS 隐藏，搬到流里后会变成工具行上方的空边框。
2. `channels.js` 把渠道面板插在 `#host-tools` 之前，而该节点已随权限控件一起
   移出设置对话框；锚点改为 `#model-configs`。
