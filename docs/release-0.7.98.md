# 0.7.98 发布记录

2026-12-02 发布。功能提交 `a78c91f`，生产启动诊断与配置修复 `12df522`。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core / Worker | `20261202-sandbox-04` | `9a0f034d70a01493f31a46b287bad4b45270d55b4c70644edbadb522cc1c837c` |
| Android 正式签名 APK | `android-20261202-06`，versionCode `136`，包名 `dev.chatagent.ai.debug` | `f74fe7cb5fa0a67ad8b3266abb57e7676810ac1e8ac39cf408fa7d74753fb393` |

## 已发布能力

生产 Worker 从 Landlock 切换为 bubblewrap；命令运行在私有用户、挂载、PID、网络、IPC、UTS 命名空间。工作区、会话 HOME、依赖缓存和工作目录保留；环境脚本可跨调用加载。支持 Python venv、npm 项目/用户安装、Go 缓存、操作查询/终端输入/取消以及工作区文件认证分享。脚本上限为 32 KiB。

任务内存 512 MiB / 128 pids，Worker 总额 640 MiB / 160 tasks。仅开放六个依赖域名的 HTTPS 代理：pypi.org、files.pythonhosted.org、registry.npmjs.org、proxy.golang.org、sum.golang.org、storage.googleapis.com。全局 AppArmor userns sysctl 保持开启，CA 使用用户明确批准的专属启动器 profile。

`ProtectKernelTunables=no` 仅用于命名空间 Worker，以避免 systemd 的锁定 proc 子挂载阻止私有 proc；其他服务加固保留。完整行为及未交付的 OCI/VM/快照边界见 [Shell 工作环境](shell-workspace-0.7.98.md)。

## 验证

- Windows 构建、vet，workspace/API 与 vmruntime/execplane/hypercall 相关测试通过。应用沙箱内曾因文件系统重定向导致硬链接/原子重命名失败，改为正常用户环境运行后通过，未为此修改存储逻辑。
- Linux amd64 构建和 vet 通过；服务器独立 Worker 在完整生产加固配置下实测安装依赖、连续调用、只读复用、回环、取消及宿主数据隔离。
- 空历史隔离 Core 中的一轮真实模型任务实际使用环境、shell 与分享工具，生成 JSON 文件并通过会话认证下载核对 SHA-256；未发送真实聊天历史。
- React 构建、产物一致性与类型检查通过；正式 APK 构建与签名校验通过。未做 Android 真机安装。
- 上线后 Core/Worker 均 active、NRestarts=0；health、认证版本、会话沙箱状态、真实生产只读 shell、APK 认证下载和哈希校验通过。

模型反馈已与调用日志核对：两次 status 查询误携带 run 专用的 `timeout_seconds` 而被拒绝；随后仅传 workspace/action/operation_id 的查询成功，偏移量并非必填。查询已有操作时不要复制启动参数。此项属于参数提示仍可优化的交互摩擦，不能误报为偏移量校验缺陷。

前期发布清单 CRLF、依赖域名数和 proc 挂载冲突均触发回退；最终发布使用独立标识 `20261202-sandbox-04`。

## 备份与回退

最终停机备份：`/root/backup-20261202-sandbox-04`，包含数据、Core/Worker 配置和旧 Worker 环境文件。AppArmor 配置变更前的备份另存于 `/root/backup-20261202-sandbox-env`。

在服务器执行以下命令恢复 0.7.97 及 Landlock Worker；正常回退不覆盖会话数据：

```sh
systemctl stop chat-agent chat-agent-shell-worker
cp -a /root/backup-20261202-sandbox-04/worker.env /etc/chat-agent-shell/worker.env
rm -f /etc/systemd/system/chat-agent-shell-worker.service.d/70-namespace.conf
ln -sfn /opt/chat-agent/releases/20261202-sandbox-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-05 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl daemon-reload
systemctl reset-failed chat-agent chat-agent-shell-worker
systemctl start chat-agent-shell-worker chat-agent
```

若同时撤销本轮专属 userns 授权，确认没有 CA 命名空间任务后运行 `apparmor_parser -R /etc/apparmor.d/chat-agent-bwrap`，再移除该 profile 和 `/opt/chat-agent/bin/ca-bwrap`。Python venv 为系统包，常规版本回退无需卸载。
