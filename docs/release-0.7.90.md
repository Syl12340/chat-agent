# 0.7.90 接续 AGY 的 UI 与工作区 shell

## 界面

- 正式聊天入口继续提供会话、GenUI、课件与 Android 桥接，使用更新后的 React 模型选择组件。AGY 整页迁移可在同一站点的 `/preview.html` 打开，预览与正式入口共用 API。
- 预览审批只提供与服务端实际票据匹配的单次批准。原草稿中的“本会话允许”会同时打开宿主运维，因此移除了该操作。
- 正式页面的 Service Worker 缓存更换版本，预览资源独立加载。Android 网关对两套静态资源做完整响应检查。

## 工作区 shell

| 能力 | 当前行为 |
| --- | --- |
| L1 只读 | 工作区只读，命令可用私有临时目录 |
| L2 工作区写入 | 默认模式。可编排管道与脚本，写入工作区，复用该工作区的工具缓存 |
| L3 获准下载 | 提交 `allowed_domains` 和理由。通过一次性票据后，用 `"$TMPDIR/ca-web" get URL` 下载。返回 JSON 和临时文件路径，每个文件上限 8 MiB，最多六次请求。逐跳校验域名、HTTPS 和部署既有出站策略 |
| 任务 | 前台最长 10 秒，后台默认 60 秒、最长 300 秒。后台强制使用任务 cgroup |
| 资源 | 有任务 cgroup 时去掉虚拟地址、UID 进程数和 CPU rlimit，继续使用墙钟、cgroup CPU/内存/PID 上限及文件限制。现有服务器任务内存仍受 128 MiB 和上级配额约束 |
| 上下文 | 成功命令后的物理 cwd 按会话持久化，失效路径回退到工作区根。环境变量继续用工作区脚本管理 |
| 输出 | 长 stdout/stderr 提供前页和实际尾部。L2 尝试生成可用 `workspace_share` 交付的有上限日志，回执标记捕获截断 |

当前无网络命名空间，Landlock ABI 4 的 TCP 规则按端口判断。直接开放 AF_INET/AF_INET6 无法兑现“只访问回环”的承诺，故 L3 使用受控文件下载。直接 TCP/UDP、通用 CONNECT、会话级长期域名批准、环境变量跨次继承以及自动 Git 快照仍未交付。工作区隔离并非单独虚拟机，工作区本身只应存放允许助手读取的文件。参考 [Landlock 内核文档](https://docs.kernel.org/userspace-api/landlock.html#network-flags) 与 [cgroup v2 内核文档](https://docs.kernel.org/admin-guide/cgroup-v2.html)。

## 验证

- Windows 与 Linux amd64 的 Go 构建和 vet，以及工作区、联网边界、授权和 Android 更新接口回归通过。Go、Node、Rust 完整项目的沙箱内构建仍待实测。
- 独立临时 Linux systemd 单元使用非 root 用户、`RestrictNamespaces=yes` 和本次专用 cgroup，真实验证只读边界、工作目录持久化和隔离、后台取消与作业回执。
- 正式入口和 React 预览通过 360px、1280px 浏览器回放。前端类型检查与正式签名 APK 构建通过，真机输入和安装升级仍待验收。

| 产物 | 标识 | SHA256 |
| --- | --- | --- |
| 服务器 | `0.7.90` / `20261201-agy-shell-01` | `009cca91ef812de7ff354a111690fa01f91d9423ed2d15473a996cf9ee7d1abb` |
| Android | `0.7.90` / versionCode `128` / `android-20261201-12` | `351bfe07916140406bf0297b06f019433323d0183fb134410e3e1c658e0a4177` |

线上服务正常，`NRestarts=0`，鉴权后的版本查询与 APK 下载校验通过。备份位于 `/root/backup-20261201-agy-shell-01`。上一版回退指针如下。

```sh
ln -sfn /opt/chat-agent/releases/20261201-ui-shell-01 /opt/chat-agent/current
systemctl restart chat-agent
ln -sfn /opt/chat-agent/android/releases/android-20261201-11 /opt/chat-agent/android/current
```
