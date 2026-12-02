# 可持续使用的服务器 shell 工作环境

## 已接通的执行链

LLM → workspace_env / workspace_shell → 独立 Worker → bubblewrap → 原操作回执 → workspace_share → 同会话认证下载。

工作区文件、每会话 `/home/agent`、Python venv、npm 用户安装和 Go 缓存可跨调用保留。只读调用看到同一用户目录，但不能写入。普通结束（包括非零退出码）保存工作区内的 cwd。每次 shell 是新进程；需持续的变量或激活脚本可写入 `~/.config/chat-agent/env.sh`。

建议流程：

1. `workspace_env` 取得实际程序、后端、配额及依赖代理域名。
2. `workspace_shell` 在工作区创建项目；Python 使用项目 venv，npm 使用项目安装或 HOME 下的用户安装。
3. 超过短等待窗口的命令返回 `operation_id`，通过 status/input/cancel 继续；不得把“暂未返回”当作可重发。
4. 文件保存到工作区后调用 `workspace_share`；下载要求当前会话授权和精确 SHA-256。

## 权限与持久化边界

- 挂载、PID、网络、IPC、UTS 与用户命名空间隔离；宿主配置、聊天数据和宿主 socket 不挂入命令。
- 系统工具链只读，不提供宿主 sudo 或系统包安装。依赖装入工作区或 HOME。
- 回环服务只在同一活跃操作内可见；不会将端口暴露到宿主或公网。
- 依赖代理仅允许配置的精确域名的 HTTPS CONNECT，校验 TLS SNI 与公开目标 IP，保留连接数量、传输量和时长上限。
- `/tmp` 和命令进程不跨操作保留；Worker 重启后原运行操作按未知结果处理，查询原操作后决定后续动作。
- 工作区沿用实例共享资源边界，HOME 按会话隔离；不应把它误称为每会话独立磁盘 VM。

## 宿主配置

参考 `deploy/shell-worker.env.example`。在限制 unprivileged userns 的 Ubuntu 上，可由管理员将系统 bwrap 复制为 root 管理的 `/opt/chat-agent/bin/ca-bwrap`，并安装 `deploy/chat-agent-bwrap.apparmor`。该 profile 使用 unconfined 标志并允许 userns，须明确批准后安装；不修改全局 sysctl。bwrap 本身仍按固定参数构造隔离环境并丢弃能力，模型不能控制启动器或挂载配置。更新系统 bwrap 后需同步更新专属副本。

本次目标机器实测为约 1.6 GiB RAM、两核、无 KVM，使用单任务 512 MiB、128 pids，Worker 总额 640 MiB、160 tasks。不同宿主应重新测量余量。配置预算不是磁盘配额，当前仍需监控工作区与缓存磁盘用量。

命名空间 Worker 需要 `ProtectKernelTunables=no`：systemd 为该选项创建的受锁定 `/proc` 子挂载会阻止非特权 bwrap 挂载私有 proc。保留 `User=chat-agent`、空 `CapabilityBoundingSet`、`NoNewPrivileges`、只读系统和生产目录隔离；命令中的 proc 属于私有 PID 命名空间，未获得宿主 sysctl 写权限。这项调整仅应用于命名空间 Worker，不应用于 Core。

## 验证与后续边界

`deploy/verify-shell-worker.py` 只允许对独立测试 Worker/工作区运行：验证宿主隔离、实际 pip 安装、跨调用 cwd/env、只读依赖复用、回环与取消。另使用空历史的隔离 Core 发起了一轮真实模型任务，走通环境发现、安装依赖、文件生成、分享及认证下载，并核对内容哈希。

`internal/vmruntime.Manager` 和受管理 `VMTarget` 已有实例复用、失联检查、清理保留容量等基础。Rootless OCI 仍未接到生产启动入口；不能将当前发布描述为可写系统根、完整 VM、快照回滚或 Hypercall 宿主写审批已上线。
