# 沙箱 shell 权限与机制研究

> 历史研究：下文记录 0.7.89 时的实现。0.7.90 已调整 cwd、缓存和后台期限；最新重新设计见 [沙箱 shell 开发环境重设计](shell-development-environment-design.md)，后续实施以新方案为准。

2026-12-01，源码基线 bb5e355，随 0.7.89 修正 UI 说明。本报告来自仓库实现与 Linux 官方文档。本轮没有修改生产沙箱策略、放宽权限或声称重新完成隔离实测。

## 结论

CA 已有可自由编排管道、脚本和文件处理的 `/bin/sh -c`。下一步应优先统一权限语义、稳定执行环境与作业回执，不应把它改成服务器 root shell，也不需要靠增加大量专用工具提升灵活性。

目前最影响理解的两个事实是：**运维开关不控制普通 App 会话的 workspace_shell；shell 的 mode 由模型选择，尚不是用户设定的权限上限。** UI 已修正前一个误导，后一个必须作为后续权限契约设计处理，不能悄悄宣称“所有写入都需批准”。

## 三层权限链

| 层次 | 当前事实 | 代码入口 |
| --- | --- | --- |
| 工具是否出现 | 部署配置根目录、插件 grant、执行平台和 Landlock 决定基础能力；普通应用回合放行工作区工具，公共渠道和后台来源有额外限制 | internal/api/host_tools.go，plugins/builtin/workspace/plugin.go |
| 是否询问用户 | workspace_write 强制票据；shell 显式升级 sandbox_permissions 或开启 web_access 需要票据。直接选择 workspace-write 并不因该 mode 本身要求批准 | internal/probe/decision_gate.go，workspace/plugin.go 的 shellApprovalReason |
| 系统是否允许 | 非 root、Landlock 文件访问、seccomp、rlimit、可选任务 cgroup；单次批准不能取消这些限制 | workspace/exec_linux.go，internal/sandbox/ |

身份鉴权只回答谁在操作。会话准入决定工具目录；授权票据批准某次调用；内核隔离限制实际副作用。可信设备身份不等于任意宿主执行权。同一用户的设备应读取同一份服务端策略，不能通过换设备得到另一套 shell 权限。

运维开关控制宿主巡检和预配置动作。workspace_exec 是固定 argv 的宿主动作，只具备进程级约束，不能与 workspace_shell 的隔离承诺混用。当前个人实例与本机模式还存在自动准入分支，页面不应将隐藏的开关解释为“没有工具”。

## 执行环境的真实边界

| 项目 | 当前机制与限制 |
| --- | --- |
| 可用条件 | Linux amd64、非 root、Landlock ABI ≥ 4；实际安装规则失败仍拒绝运行 |
| 文件读取 | 工作区及实际存在的 /usr、/bin、/sbin、/lib、/lib64。未开放整个 /etc、/proc 或用户主目录 |
| 文件写入 | read-only 仅私有临时目录和 /dev/null；workspace-write 另开放工作区 |
| 网络 | seccomp 拒绝创建 socket/socketpair，Landlock 同时限制 TCP；普通 curl 不能直接联网 |
| 联网通路 | 经批准的 web_access 通过宿主 broker 请求公开网页，二进制文件走 workspace_download。继续复用 URL/IP/重定向/体积/超时策略 |
| 环境状态 | 每次启动新 shell，HOME 与 TMPDIR 为本次临时目录。cwd、export、交互状态不跨调用保留；脚本和成果可写入工作区 |
| 时限 | 前台默认及最高 10 秒；后台默认 60、最高 120 秒，必须具有可用任务 cgroup |
| 资源 | rlimit 限 CPU 15 秒、地址空间 512 MiB、单文件 32 MiB、FD 64、用户进程数 64。任务 cgroup 配置内存 128 MiB、无 swap、32 进程、一个 CPU 配额 |
| 输出 | stdout/stderr 各捕获 64 KiB，读取每页 4096 字节；不是无限日志 |
| 作业 | 单插件实例一次仅一个 shell 作业；回执落盘，同一会话按 operation_id 查询；运行进程不跨服务重启，恢复时可为 outcome_unknown |
| 回收 | 超时和取消杀进程组；有任务 cgroup 时杀整个组。取消请求不意味着文件回滚 |

环境发现列出“文件存在且可执行”的程序，不保证其依赖在沙箱内齐全。特别是 Node/V8、Java 等运行时可能因虚拟地址空间限制启动失败；不能把存在 node 二进制写成 Node 工作流已验证可用。rlimit 的 NPROC 按真实 UID 计数，不是每个作业独占的预算。

Landlock 是进程访问控制，不提供完整虚拟机隔离。当前 seccomp 是针对套接字与部分进程控制的拒绝列表，不能描述为完整 syscall allowlist。官方对 ABI、特殊文件系统和未处理操作有明确限制，见 [Landlock 文档](https://docs.kernel.org/userspace-api/landlock.html)。任务 cgroup 仍受祖先资源上限约束，子任务 128 MiB 不能解释为主服务另有独立的 256 MiB 保障，见 [cgroup v2 文档](https://docs.kernel.org/admin-guide/cgroup-v2.html)。

## 优先改进设计

### 1. 用户策略上限与模型请求分离

引入服务端 `WorkspacePolicy`，按用户/工作区保存，所有可信设备读取同一版本。最低包含允许的文件范围、默认写入权限、网络 broker 权限、后台任务权限和资源配置。会话可收窄，模型只能请求本次所需权限。

有效权限取部署上限、用户策略、会话约束的交集。请求越界时产生一次性票据，审批绑定用户、会话、操作 ID、参数摘要和策略版本；拒绝后不换 mode 重试绕过。若用户明确预授权工作区写入，模型在该范围内直接工作，以免每条 shell 都弹窗。

迁移必须保留当前已授权工作区的有效策略并明示默认值。不要把现在模型可直接选 workspace-write 的行为称为已有“只读会话”。删除 widerModes 中不可执行的 danger-full-access 遗留值时，一并对齐 schema、文档与错误文案。宿主维护继续走独立固定动作。

### 2. 形成可重复的工具环境

沿用 workspace_env，返回真实执行端、策略版本、有效权限、当前可用程序和限制。把“已配置”和“已验证可启动”区分开。先保证 sh/Python/文本处理/归档这组有实际需求的程序，不一次安装全套开发环境。

用户自己的 `.venv` 与脚本保存在工作区，调用时显式使用相对路径和 cwd。包下载经宿主受控出口获取，环境构建在工作区完成；不要让 pip/npm 隐式获得宿主网络或凭据。需要 Node 等更大虚拟地址空间的任务，应设计单独资源 profile，在独立 worker cgroup 中测量后启用，避免全局放宽限制。

### 3. 作业生命周期和主服务解耦

先解决可观测性，持久化 cwd、命令摘要、有效策略、创建/结束时间、退出码和取消原因；运行中可读增量输出。当前回执主要保存最终输出，不应承诺实时终端。保持 operation_id 幂等与先查再重试。

再将执行器迁入独立低权限 worker 服务和独立 cgroup，由 Go Core 通过本地鉴权通道下发已授权任务。主服务重启后查询 worker，无法确认则 outcome_unknown，绝不自动重复执行有副作用命令。每用户独立工作区与资源配额先落地，再考虑并行度；不要把一个共享目录当成多用户沙箱。

### 4. shell 与网页共用任务机制

保留 shell 的自由编排和 web_script 的版本化页面对象。共同使用 Operation、Artifact 和权限策略，web broker 负责网络，shell 负责计算和文件。Chromium 是可选读取执行器，失败时返回降级能力，不拖垮静态读取或 shell。

典型流程为发现环境、抓取资料、在工作区处理、保存文件、workspace_share 交付、按原 operation 查询。网页内容属于不可信数据，不能据此授予写入或宿主维护权限。

## UI 专项与最小验证

0.7.89 修复信息流阅读锚点到段落/工具行层级，延迟布局变化保持位置；选择正文时停止自动追底。统一工具与思考的尾部展开箭头和触达高度，用量详情展开独占一行。设置内明确工作区与运维权限区别，自动准入实例仍能读到说明。

后续权限 UI 只显示当前工作区能力与必要批准，不增加多个聊天模式。批准弹窗应列出执行端、目标工作区、本次写入或联网范围；展开后查看原命令。后台作业显示原 ID、最后确认状态与查询/取消入口。

本轮 UI 用浏览器模拟 API 回放，不能替代 Android 真机键盘验证。下次实施权限契约时仅需一组关键边界验证：预授权写入不重复询问、未授权写入不能通过改变 mode 绕过、不能读凭据目录、未经 broker 不能联网、取消清理子任务、重启查询不重复执行。隔离验证放在临时工作区，不跑资源耗尽实验影响生产。
