# 电脑本地 Agent

从 0.7.19 起，电脑端与 DSH Web 的使用方式一致：启动一个本机程序，浏览器直接进入本机 CA；会话、模型凭据、角色、工具状态和工作区访问均由这台电脑上的 Go Core 管理。它不是云端服务的“已绑定执行器”。

2026-11-21 复核：本地运行方式已实现，但默认目录回退、异常退出恢复、模型配置的后台用途及读取/写入版本信息仍有待补齐的链路，详见[当前项目评估](project-assessment-2026-11-21.md)。使用远程模型仍需网络连接。

## 打开即用

Windows 构建产物名为 `chat-agent-desktop.exe`。文件名会自动启用桌面模式；也可用普通服务程序显式传 `-desktop`。

```powershell
.\chat-agent-desktop.exe
```

程序默认只监听 `127.0.0.1:8765`，生成并持久保存本机访问令牌，然后打开默认浏览器。令牌只放在 URL fragment 中交给页面，页面取走后立刻清除地址栏；不会输出到终端，也不会发送给云端。

- 数据目录：系统用户配置目录下的 `chat-agent/desktop`。
- 默认工作区：用户的 `Documents`；不存在时使用用户目录。可用 `-workspace` 指定其他目录。
- 模型：没有环境配置时仍能打开界面；在设置中添加兼容 OpenAI 的 API 后即可真实对话。API Key 只保存在本机数据目录。
- Agent loop：与服务器版共用 CA Harness，默认持续到模型给出最终回复、用户取消或超时，不使用短轮次上限伪装循环。

## 本机工具边界

本机工作区无需按会话绑定或手动打开。模型可以列目录、读取、搜索和请求分享文件；写文件使用读后 hash 校验和同目录原子替换，并且每次仍需用户批准。

Windows 默认保留本机文件工作流。不会将宿主 PowerShell 或 cmd 用作命令沙箱。需要隔离命令时，可显式选用专用 WSL 发行版中的 Linux Worker。

### 可选的 WSL 执行端

适用于已经具备独立 Linux Worker 的 WSL2 发行版。建议单独创建用于 CA 的发行版，禁用 Windows 可执行文件互操作和宿主盘自动挂载。Linux 侧需要 Python 3、systemd、cgroup v2 任务委派及通过启动自检的 Bubblewrap 后端。以 `chat-agent` 用户运行同版本 Worker，工作区设置为 `/srv/chat-agent/workspace`，控制套接字使用 `/run/chat-agent-shell/control.sock`。Worker 和 WSL 默认用户须有受控工作区的访问权限，运行记录、用户目录和套接字必须放在工作区外。Windows 使用这个目录的 UNC 路径。

```powershell
$env:CHAT_SHELL_WORKER_SOCKET = 'wsl:CA-Work'
.\chat-agent-desktop.exe -workspace '\\wsl.localhost\CA-Work\srv\chat-agent\workspace'
```

将示例中的 CA-Work 改为专用发行版的实际名称。Core 仅在桌面模式且发行版名和固定根目录匹配时启用这条路径。通过 WSL 标准输入传递一次工作区请求，连接既有 Unix 套接字，无须额外开放 TCP 端口。启动检查核对 Bubblewrap、私有回环、会话 HOME 和资源配额。Worker 未就绪时保留可用的文件工具，修复后重启桌面端再探测。要回到本机目录，关闭桌面端，在未设置上述变量的新终端正常启动。

本次验证了路径约束、Windows 交叉构建和独立 Linux Worker。尚未用装有该 Worker 的专用 WSL 发行版验收 Windows 到 Linux 的完整调用。

## 与云端的关系

电脑本地端和云端是两个完整运行时：

- 本地端：电脑工作区、开发/学习任务、本机模型凭据与本机会话。
- 云端：手机随时访问、主动陪伴、提醒、QQ 等 IM 和服务器侧能力。
- `local-agent`：仅在用户需要云端额外调用某台电脑时启用，不是使用电脑端的前置步骤。

0.7.19 不会暗中同步两端历史。后续跨端接续应建立显式的会话/产物同步契约，保留来源、受众、operation 和授权信息；“共享获准长期记忆”也不等于自动复制全部聊天或文件。
