# 前端

Chat-Agent 的浏览器、PWA 与 Android WebView 共用 React 和 TypeScript 入口 `src/entries/app.tsx`。Go 服务提供 `web/index.html`、打包产物、KaTeX 与离线外壳。录入、会话、设备鉴权和模型偏好由 React 状态及 `src/store/` 管理。

```sh
npm ci
npm run typecheck
npm run build
npm run check
npm test
```

esbuild 输出到 `web/dist/`，生成结果与源码一起提交。服务端发布脚本与 Android 正式构建在打包前都校验产物一致性。客户端版本取自 Go 服务版本。

- `src/components/sections/` 存放设置内页及资料与任务抽屉中的业务面板。
- `src/styles/` 定义色彩、文字、间距与视口共享变量。组件专属布局保留在各自的 CSS Module 中。
- `src/model-thinking/` 负责模型与思考选项。`src/dsh/` 保留经过适配的上游组件，来源见 `THIRD_PARTY_NOTICES.md`。
- `src/components/PresentationView.tsx` 渲染 Go 校验后的声明式卡片。卡片可以填草稿、提供本地试算或在明确点击时提交练习。发送消息仍由输入框执行。
- Service Worker 只缓存公开静态资源。新版本等待用户刷新，运行中的任务与本地草稿会暂时禁用刷新操作。
