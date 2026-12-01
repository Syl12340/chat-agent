# 0.7.91 沙箱重构首批

2026-12-01 统一发布服务器和正式签名 APK。工作区 shell 采用先登记再运行的作业流程。有任务 cgroup 时，长命令在等待约 2 秒后保留在后台，按原 ID 读取运行中输出或取消。执行期限默认 60 秒，最多 300 秒。

工作区执行优先选择 Bash，支持点文件。新增的 `CHAT_WORKSPACE_MODE` 可启用工作区内预授权编辑或为整个工作区设只读上限。生产继续使用现有配置，未设置该变量的实例仍按原流程批准独立文件编辑。现有任务资源上限和网络出站机制仍适用。

Windows 和 Linux amd64 的 build/vet、工作区与 API 测试均通过。目标服务器的临时低权限服务实测 Landlock、任务 cgroup、等待超时转后台、流式输出查询、工作区 cwd 和作业取消。APK 签名和生产更新下载均已校验。

| 交付 | 版本 | SHA-256 |
| --- | --- | --- |
| 服务器 | `0.7.91` / `20261201-shell-jobs-01` | `3c5d3d73377674315369eccffc07fb82d620d4834484caa2631757418fd4e7b6` |
| Android | `0.7.91` / versionCode `129` / `android-20261201-13` | `a29df02a176c90a80a8f8a11623e5b4670ca7c58e9ab217c64a14e6f7d8789a6` |

服务 active，health 正常，`NRestarts=0`。数据和配置备份在 `/root/backup-20261201-shell-jobs-01/`。

```sh
ln -sfn /opt/chat-agent/releases/20261201-agy-shell-01 /opt/chat-agent/current
systemctl restart chat-agent.service
ln -sfn /opt/chat-agent/android/releases/android-20261201-12 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
```
