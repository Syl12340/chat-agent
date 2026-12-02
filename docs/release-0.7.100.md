# 0.7.100 发布记录

2026-12-02 发布，功能提交 `9124c0f`。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core / Worker | `20261202-agent-01` | `fbeb8a3bcbf7a44a810f9fb18e28b14c965019eee0751f642be80c5f2718fcd0` |
| Android 正式签名 APK | `android-20261202-08`，versionCode `138` | `3d89ebb9aa77275e9cd7c8b74d4d6f9bd15e8453997e6e91fd3a2ef236d0d022` |

Agent 在最近 12 个工具批次中检测重复出现的调用与结果，拦住交替空转。连续四个批次返回同一失败时也会收尾。对既有 Shell、网页脚本、本地作业和图像作业的状态查询重新读取回执，同一作业的连续查询逐步延长间隔。

工具 panic 在服务日志中记录类型、阶段、操作 ID 和有限的符号调用栈。参数和 panic 原文留在日志之外。执行上下文超时或取消时记录原因和耗时。进程内 handler 仍需配合取消，Worker 负责终止独立任务。

通过 probe/API 测试、Windows 和 Linux amd64 构建及 vet、前端产物一致性检查和 APK 正式签名校验。线上通过健康和认证版本检查、后台 Shell 查询与取消、测试会话清理和认证 APK 下载。Core 与 Worker 重启数为 0。Android 真机安装未验收。

停机备份位于 `/root/backup-20261202-agent-01`。在服务器执行以下命令回退到 0.7.99：

```sh
systemctl stop chat-agent chat-agent-shell-worker
ln -sfn /opt/chat-agent/releases/20261202-reliability-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-07 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl start chat-agent-shell-worker chat-agent
```
