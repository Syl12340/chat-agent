# 设计系统

更新：2026-12-01，源码 `ec3ddd7` / 0.7.78。本文区分当前实现与后续组件约束；页面和迁移计划见 [UI 交互规划](ui-interaction-design-0.7.58.md)。

## 1. 为什么要有这一层

`web/` 的样式经历多轮叠加，除了 `style.css`、`chat-ui.css`、`desktop-workspace.css`、`dsh-look.css`，还有任务、表面、侧栏与 DSH 分部等文件。颜色 token 收拢以后，布局和控件规则仍可能互相覆盖，不能把“已有 token”当成页面完成。

当前 `dsw-tokens.css` 提供 DSH 语义变量，`tokens.css` 将 CA 表面、文字、尺度映射到这些变量，并定义聊天所需的 `--chat-*` 色阶。`theme.js` 管理现有主题强调色。新业务规则复用这些入口，不再创建平行调色板。

0.7.78 将 `.app-shell`、`.main-panel`、`.topbar`、`.conversation`、`.composer-area`、`.composer`、`.scroll-latest` 的主要骨架收拢到 `dsh-parts.css`，并调整了聊天表面颜色。其它组件仍需逐步清理。React 组件局部样式使用 CSS Modules，共享同一套 token。

## 2. Token

| 组 | 变量 | 说明 |
| --- | --- | --- |
| 强调色 | `--primary` `--on-primary` `--primary-container` `--on-primary-container` | 明色下 `theme.js` 会按用户选的主题重算这一组 |
| 次级/第三 | `--secondary*` `--tertiary-container` `--on-tertiary-container` | |
| 状态 | `--error*` `--warning-container` `--on-warning-container` | |
| 表面 | `--surface` `--surface-low` `--surface-container` `--surface-high` `--surface-highest` | 从页面到最上层控件 |
| 聊天表面 | `--chat-page` `--chat-bubble` `--chat-panel` `--chat-control` | 页面、用户气泡、输入/面板、局部控件；暗色分别为 `#101114`、`#202126`、`#1b1d22`、`#272a31` |
| 文字 | `--on-surface` `--on-surface-variant` | |
| 描边 | `--outline` `--outline-variant` | |
| 其它 | `--sidebar` `--scrim` `--shadow` | |
| 字体 | `--font-ui` `--font-mono` `--text-2xs`…`--text-2xl` | 2xs=10px 到 2xl=26px |
| 间距 | `--space-1`…`--space-6` | 4/8/12/16/24/32 |
| 圆角 | `--radius-xs`…`--radius-panel` `--radius-pill` | 4/8/12/16/20/28，与 DSH 的尺度一致 |
| 控件高度 | `--control-sm` `--control-md` `--control-lg` | 32/40/48；手机主要操作目标 44–48，较小视觉图标可扩展命中区域 |
| 焦点 | `--focus-width` `--focus-offset` | 焦点必须是可见的环，不能只改颜色 |
| 动效 | `--easing` | `cubic-bezier(.4,0,.2,1)`，与 DSH 曲线一致 |

CA 的暗色赋值位于 `@media (prefers-color-scheme: dark)`。新增颜色 token 同时定义或明确继承深浅主题值；尺度 token 可共享。不要仅修改根背景而留下白色弹层、原生选择器或输入边框。

## 3. 组件约束

### 不写字面值

新建和迁移组件不重复写颜色、圆角尺度和字体栈。需要新值时先检查现有 token，确有需求再加入对应入口。现有 CSS 尚有字面值，这是一条改造约束，不能据此宣称全站已经符合。

### 整圆必须声明 `corner-shape: round`

`style.css` 给根元素设了 `corner-shape: superellipse(1.5)`——卡片、对话气泡的柔和感来自它。但同一个属性会把 `border-radius: 50%` 变成"圆角方块"，头像、发送键、圆点全都不圆了。

所以每个 50% 圆角的选择器要配对声明 `corner-shape: round`。现有共享列表在 `tokens.css`；新增原生圆形控件纳入列表，CSS Modules 组件在自己的圆形规则中配对声明。

不支持 `corner-shape` 的浏览器忽略该属性并按普通圆角绘制。0.7.78 停止加载 DSH 的全局 `corner-shape.css`、`focus.css`、`scrollbar.css`，但 CA 原有形状规则还在；这不等于移除了所有圆角与焦点样式。

### 一块界面一个样式所有者

| 范围 | 当前入口 | 后续约定 |
| --- | --- | --- |
| 语义颜色与尺度 | `dsw-tokens.css`、`tokens.css` | 组件引用语义变量，按明暗两套表面检查 |
| 聊天骨架 | `dsh-parts.css` | 顶栏、消息与输入占据独立空间；迁移时同步删除旧定义 |
| React 组件 | `frontend/src/**/*.module.css` | 只控制所属区域；旧 JS/CSS 不再接管同一内部 DOM |
| 富文本与数学 | `richtext.css`、已有渲染器 | 长代码/表格局部横向滚动，正文不撑宽页面 |
| 详情与 GenUI | `desktop-workspace.css`、`web/ui/ui.css` | 统一查看与返回规则后再归并，避免跨区覆盖 |

手机顶层面板优先沿用现有原生 dialog 方案，统一关闭、焦点返回与内部滚动规则。正文、菜单和弹层不靠不断增加 z-index 遮住彼此。布局值与安全区由各自容器负责，不把所有数字都塞进全局 token。

## 4. 还没做

- **hover 与焦点还未全站收口。** 逐组件把 hover 效果限制到支持悬停的设备，键盘焦点与选中态留在外面；复用 DSH 控件时检查移除全局焦点表之后的实际可见焦点。
- **样式归属只完成一部分。** `dsh-look.css` 等仍有覆盖规则，迁移一个组件就移除其旧定义；先处理设置、侧栏、工具详情和输入区，避免新增全站换肤层。
- **字体放大与真机行为尚有缺口。** 浏览器窄屏结果不能代替 Android 键盘、系统栏、返回和文件选择验收。
- **状态样式需统一。** 加载、空、禁用、失败、等待授权和完成应有一致密度与操作位置，错误与审批在收起过程时仍可发现。
- **缓存与多入口资源要跟组件扩展同步。** 目前固定名称产物配合 SW 版本，增加 React 区域时规划共享运行时及统一资源清单。

## 5. 参考

- DSH `fcc0ad46` 的 `packages/client/ui-theme` 和 `ui-primitives`，按文件复用范围及许可证见 [THIRD_PARTY_NOTICES](../THIRD_PARTY_NOTICES.md)。当前已经引入 React、CSS Modules 与 `clsx`，模型/思考面板是实际消费者。
- 用户提供的 GPT/Gemini 手机截图用于视觉层级与交互参考；不复制其品牌素材，也不据截图推断内部实现。
