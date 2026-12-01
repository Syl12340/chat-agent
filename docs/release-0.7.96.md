# 0.7.96 发布记录

2026-12-02 双端发布。源码提交 `1b1a7fc`，发布基线是线上 0.7.95（`12ebfa7`）。
本轮把两条线合到一起：0.7.95 的稳定性修复，以及仿生聊天与执行面边界收尾。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core 与 Worker | `0.7.96 / 20261202-bionic-01` | `51c5ea28b3e26a68d969ae323c751afae336711f2b07af75103a1454bc875f85` |
| Android 正式签名 APK | `0.7.96 / versionCode 134 / android-20261202-04` | `be7cac20162e031d8b4d2601401f92d0c0b986e1c502d7bbbc60ae9de925e5ff` |

APK 包名 `dev.chatagent.ai.debug`，908991 字节，签名证书 SHA-256
`4905b966d06c53d22da462b9ef3e36ff27b54994829950a610f92a6bab68b24a`。

## 合并

master 之前停在 0.7.94，而线上跑的是 `codex/stability-0.7.95` 分支。两条线在
`0d359c5` 分叉：仿生聊天 11 个提交、稳定性 2 个提交。合并零冲突，唯一同文件改动
是 `internal/api/server.go` 的两处不同位置（版本号与 `runState` 字段）。

## 本轮内容

**仿生聊天。** 一条回复切成 1–3 条气泡并按字数排打字延迟，显式 `[split]` 决定
断点；IM 渠道的连发聚合窗口加宽到 1.8s 防抖 / 5s 上限，网页保持 650ms/1.8s；
气泡之间若对方再次开口，剩余气泡取消并结算为 unknown。OneBot 入站不再只认文本，
图片、表情、语音都成为可读内容；群聊按白名单读取，未被 @ 时交给注意力门禁
（轻量模型判定 + 20 秒冷却）决定要不要接话。表情包按标签从角色自己的本地图库
取，语音只做 HTTPS 边界，不内置模型。

**执行面边界。** 需要 root 或内核能力的事情移出 Core，交给 `ca-guestd` 与
`ca-hypercall` 两个独立进程；Core 只通过 vmlocal 通路请求。workspace 侧同步收紧
cgroup 兜底、namespace 处理与包代理回环端口。

**界面。** `/` 现在直接加载 React 应用，旧静态页面连同它那串样式表从
`index.html` 摘掉。顶栏模型与会话菜单、手机底部导航、可调宽度详情抽屉、命令面板
与上下文面板就位，输入框里重复的模型控件移除，删除与重置改为原地二次确认。
Service Worker 缓存换版。

## 验证

Windows 与 Linux amd64 的 `go build` 与 `go vet` 通过；`go test ./...` 31 个包
全绿。前端 `build.mjs --check` 输出与干净构建一致，`tsc --noEmit` 通过，4 个
单元测试通过。合并后登记 `NRestarts=0`，`/healthz` 200，`/api/status` 报告
0.7.96，首页与 `/dist/app.js`、`/dist/app.css`、`/sw.js` 均可取；无头浏览器渲染
新首页得到设备鉴权卡片，无脚本错误。APK 经 `aapt2` 与更新接口校验，版本号自增，
签名证书与上一版一致。

真机安装与升级、Android 键盘与返回键、浅色主题未在本次验收。

## 回退

停机备份位于 `/root/backup-20261202-bionic-01`，含 Core、Worker 数据、配置与
当前 release 树。回退服务端：

```sh
ln -sfn /opt/chat-agent/releases/20261202-stability-01 /opt/chat-agent/current
systemctl restart chat-agent
systemctl restart chat-agent-shell-worker
```

回退 Android：

```sh
ln -sfn /opt/chat-agent/android/releases/android-20261202-03 /opt/chat-agent/android/current
```

回退保留发布后产生的会话与记忆数据；旧二进制可直接读它们。
