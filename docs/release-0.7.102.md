# 0.7.102 发布记录

2026-12-02 发布，功能提交 `85d80a0`。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core / Worker | `20261202-agent-03` | `8394075b4ba1686ff07d95d1a87acbf13a36af6d017be967dd0036f915283c14` |
| Android 正式签名 APK | `android-20261202-10`，versionCode `140` | `ebd7bdcbdf99269aea9e6724633c0d1c725d02a01275b2620c2ed11e9f0ae9b1` |

活跃作业的独立状态查询保留其他工具的失败计数。连续失败造成的工具屏蔽在 12 个后续工作批次后到期。重复周期在派发前确认时，整批未执行调用各自得到回执，随后进入只回复阶段。

Web 请求将取消信号透传至 fetch，认证续期期间取消会停止该请求的后续重试和错误处理。服务器正式构建入口 `deploy/build-server-release.mjs` 在 Go 编译前做前端产物逐字节一致性检查。

Windows 和 Linux amd64 构建、vet、受影响 Go 包测试、前端类型检查与测试、APK 签名校验均通过。临时移走前端 bundle 后，构建入口按预期终止。线上后台作业查询与取消、会话清理、健康和认证 APK 下载均通过，Core 和 Worker 重启数为 0。Android 真机安装未验收。

停机备份位于 `/root/backup-20261202-agent-03`。回退到 0.7.101：

```sh
systemctl stop chat-agent chat-agent-shell-worker
ln -sfn /opt/chat-agent/releases/20261202-agent-02 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-09 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl start chat-agent-shell-worker chat-agent
```
