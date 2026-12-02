# 0.7.97 发布记录

2026-12-02 发布，源码提交 `5d6c954`。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core 与 Worker | `20261202-sandbox-01` | `e594f4aeffba15524fc92cced60037d43b4124523f5afdcea7578014403b3af6` |
| Android 正式签名 APK | `android-20261202-05`，versionCode `135` | `7751abbf3793c854d61ef9401c49a9089a85f0174194041c33de0a515b2a54ea` |

独立 Worker 报告自己的程序清单、隔离后端和会话工作目录。省略 `cwd` 时，Shell 从 Worker 保存的目录继续执行。App 的“上下文与权限”显示当前会话的执行端状态，与宿主运维授权分开展示。

Windows 与 Linux amd64 构建、vet、受影响的 Go 包测试、前端类型检查和现有测试通过。上线后确认 Core 和 Worker active、`NRestarts=0`、健康接口成功、会话状态返回 `worker_ready`，并通过已认证下载核对 APK 摘要。未做 Android 真机安装。生产使用 Landlock Worker。

停机备份位于 `/root/backup-20261202-sandbox-01`。需要回退时，在服务器上执行：

```sh
systemctl stop chat-agent chat-agent-shell-worker
ln -sfn /opt/chat-agent/releases/20261202-bionic-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-04 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl start chat-agent-shell-worker chat-agent
```
