# 0.7.95 发布记录

2026-12-02 合批发布稳定性补丁，源代码提交为 `12ebfa7`。发布基线取生产提交 `0d359c5`，发布分支为 `codex/stability-0.7.95`。改动细节和后续工程项见 [稳定性改进](stability-0.7.95.md)。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core 与 Worker | `0.7.95 / 20261202-stability-01` | `c504ca0df41ee229935b5153767f9afac3f5e4a3bb62e4b01e9920ae9e7a5753` |
| Android 正式签名 APK | `0.7.95 / versionCode 133 / android-20261202-03` | `3a668ad08e4cef5623ae2e6e04b9abe97dd5a326c20f796940a569fd930049a9` |

Windows 和 Linux 构建及 vet 通过，Linux 上回合台账、运行日志、本地 Agent、Probe、工作区与 API 测试通过。现网 Core 和 Worker 正常，`NRestarts=0`，health、鉴权版本及 Worker 控制接口检查通过。APK 保留旧包名与签名证书，通过更新接口的完整下载校验。真机安装未验收。

## 回退

停机备份位于 `/root/backup-20261202-stability-01`，包含 Core、Worker 数据和配置。回退可切回原服务和 APK 版本，保留发布后产生的新会话数据。

```sh
set -eu
backup=/root/backup-20261202-stability-01
systemctl stop chat-agent.service chat-agent-shell-worker.service
install -m 0644 "$backup/chat-agent.service" /etc/systemd/system/chat-agent.service
if [ -f "$backup/40-shell-cgroup.conf" ]; then
    install -m 0644 "$backup/40-shell-cgroup.conf" /etc/systemd/system/chat-agent.service.d/40-shell-cgroup.conf
fi
rm -f /etc/systemd/system/chat-agent-shell-worker.service.d/60-graceful-stop.conf
ln -sfn /opt/chat-agent/releases/20261202-execplane-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-02 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl daemon-reload
systemctl start chat-agent-shell-worker.service chat-agent.service
curl --fail --silent --max-time 3 http://127.0.0.1:9991/healthz
```
