# 0.7.94 双端执行流

2026-12-02，主实例与正式签名 APK 已统一发布。现有 0.7.93 界面改动一并保留。主实例增加本机 Agent 流式入口，旧客户端仍支持 HTTP claim。

Windows 与 Linux amd64 构建、vet、受影响 Go 包测试、前端类型及产物一致性检查均通过。发布时验证了生产回环的流式入口鉴权和 hello ACK。主服务健康，独立 Landlock worker 正常，正式 APK 签名与鉴权下载校验通过。

| 交付 | 版本 | SHA-256 |
| --- | --- | --- |
| 服务器 | `0.7.94` / `20261202-execplane-01` | `bd0a9954e094cccc88d0ae53aedd4bc9f800a6cfeb2a6628b521e7b02fcbd6c6` |
| Android | `0.7.94` / versionCode `132` / `android-20261202-02` | `3e15d0bf1c3144b4979d5d0870530ae6dab04f748dbca69dda75d636c8e80c8b` |
| Windows 本机 Agent 构建 | `local-agent-0.7.94-windows-amd64.exe` | `278c49c978e547d8f10db07f53f99da8042852ba1b3caa11f1a6411f026b6f6f` |

本机 Agent 的现有进程和配对策略沿用原配置。需要使用流模式的设备可更新本机 Agent，继续使用已配置的 HTTPS 或回环入口。浏览器端到端时延、审批跨进程续跑和统一产物协议见 [执行面记录](execplane-stream-checkpoints.md)。

数据和配置备份在 `/root/backup-20261202-execplane-01/`。以下命令可回退至发布前的服务器与 APK。

```sh
systemctl stop chat-agent.service
ln -sfn /opt/chat-agent/releases/20261202-ui-spa-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-01 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl start chat-agent.service
```
