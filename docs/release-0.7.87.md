# 0.7.87 回合视图、来源导航与信息对齐

## 交付

- React 管理回合框架、过程开关、来源按钮、用量详情、工具卡片和思考行；稳定身份更新 props，移除时卸载。Markdown/KaTeX/GenUI、授权、文件与图片沿用现有控制器，内容挂载区明确归属。
- 网页来源从工具记录投影，搜索摘要与读取片段分别标明，保留抓取版本、偏移和截断状态。来源按钮、正文链接、课件原文、原件和成果进入统一详情面板，外站另由用户点击打开；界面点击不追加抓取或模型调用。
- 信息区正文、思考标题、工具标题和展开后的状态统一左边界，右侧状态与箭头固定列。长标题截断，详情中的完整参数/结果保留。
- 关闭详情回到阅读位置；Android 返回按弹窗栈优先关闭顶层，支持工作台和侧栏。工具视图不再因耗时变化重建结果与插件面板；图片作业通过 props 更新并在移除时停止轮询。

## 验证边界

TypeScript 检查、前端产物一致性、来源投影两个关键测试、Go build/vet、Linux amd64 构建、授权续跑与 Android 更新接口测试通过。真实 app.js + mock API 在 360px 深色和 1280px 浅色回放：授权弹出/暂不授权/单次确认，来源版本切换，课件嵌套返回，HTML 文本不执行，刷新时工具/回合框架节点、工具和用量展开状态保持。DOM 度量中信息行左边界一致，未发现横向溢出。

生产签名 APK 构建通过。没有 Android 真机验收；系统返回由浏览器调用同一 JS 入口验证，文件保存仍待实机确认。PDF/PPTX 提供下载，并非内嵌原页浏览器；来源是当时工具记录的片段，并非全站快照。

## 发布

- 服务器：`0.7.87` / `20261201-chatviews-01`
- Android：`0.7.87` / versionCode `125` / `android-20261201-09`
- 服务端 SHA256：`c886e2d0f5bb915a8871798c93a1dd1c7556f0d178f0ff75eac1e6352bf48ecc`
- APK SHA256：`b3735eda860f17cdfb964a823991e07f95c04825095121378e8a895bd1b21e46`
- 数据和配置备份：`/root/backup-20261201-chatviews-01`

发布后检查：服务 active、health ok、`NRestarts=0`，鉴权版本和 APK 下载 SHA256 均一致。

回退命令：
```sh
ln -sfn /opt/chat-agent/releases/20261201-reader-01 /opt/chat-agent/current
systemctl restart chat-agent
ln -sfn /opt/chat-agent/android/releases/android-20261201-08 /opt/chat-agent/android/current
```
