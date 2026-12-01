# 0.7.92 独立沙箱 worker

2026-12-01，主实例服务器与正式签名 APK 一次发布。普通工作区 shell 由独立 systemd 服务运行。其聚合内存上限为 512 MiB，单任务上限为 384 MiB 和 96 个任务，聊天服务的内存上限仍为 256 MiB。worker 的挂载视图只有获准工作区可见，Core 的配置和其余数据由服务边界隐藏。

部署前安装发行版的 Bubblewrap 0.9.0，并以普通服务账号探测。回环初始化返回 `RTM_NEWADDR: Operation not permitted`，所以生产选择 Landlock。Bubblewrap、PTY、回环和标准包代理未启用。原有工作区读写与受控下载政策继续适用。

Windows 与 Linux amd64 构建、vet，工作区、API 和网页工具的测试均通过。发布后实测独立 worker 能执行受限命令并返回任务 cgroup 回执。主服务和 worker 均为 active，重启计数为 0，健康检查和鉴权 APK 下载均通过。

| 交付 | 版本 | SHA-256 |
| --- | --- | --- |
| 服务器 | `0.7.92` / `20261201-shell-worker-01` | `eed67925ff12aca215d1634cf5f27e96641d1a964f456fbc6d466a09d5cb0e2b` |
| Android | `0.7.92` / versionCode `130` / `android-20261201-14` | `b44a9c32cd87a7dd2965b569d6a297f12e56d3370274b41e0342df34ef965466` |

数据及配置备份在 `/root/backup-20261201-shell-worker-01/`。双端回退步骤如下。

```sh
systemctl stop chat-agent.service
systemctl disable --now chat-agent-shell-worker.service
tar -xzf /root/backup-20261201-shell-worker-01/etc.tar.gz -C / etc/chat-agent/chat-agent.env
ln -sfn /opt/chat-agent/releases/20261201-shell-jobs-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261201-13 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl start chat-agent.service
```
