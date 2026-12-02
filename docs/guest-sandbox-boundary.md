# Guest 沙箱执行面

当前代码提供供隔离环境验证的 rootless OCI 后端、宿主调用代理和执行目标适配器。生产执行端仍使用独立的 Landlock Worker。Core 启动和工具路由没有注册 Guest 执行目标。

0.7.97 的 `workspace_env` 从实际 Worker 获取工具清单和会话工作目录。“上下文与权限”面板通过会话接口查询 Worker 在线状态、后端、文件模式与网络能力。Shell 省略 `cwd` 时沿用执行端上次保存的目录。Worker 不可用时仍可通过原作业编号核对状态，恢复连接后再决定是否重试。

## Guest 进程和工作区

- 由独立于 CA Core 和生产数据属主的专用非 root 账号运行本地 Podman。启动前检查 rootless、systemd cgroup v2、OverlayFS、私有 socket 目录以及专用的 ext4 或 XFS 挂载。挂载总容量计入镜像和写层；驱动校验容量上限，并锁定存储以限制单个并发实例。
- 启动使用本地固定镜像 ID，禁用运行时拉取、出站网络、镜像匿名卷与日志文件。容器 root 映射到调用 Podman 的专用低权限账号。工作目录是容器中的 `/workspace`，只挂载该实例的 Broker socket 目录。
- 普通 shell 支持 Bash、独立 stdout/stderr、退出码和运行超时。取消运行中的任务会销毁整个实例及其可写层。清理失败会保留实例句柄并占用容量，供宿主查询和重试清理。进程异常退出后，启动时一旦发现存储中已有容器，会要求宿主先完成对账。
- 镜像构建使用 `deploy/vm-image/build-rootfs.sh`，在实验环境选择固定摘要的 Debian 和 Go 镜像以及专用挂载，输出供驱动使用的本地镜像 ID。运行 CA 自身的 Go 测试需要选择 Go 1.26 或更高版本的工具链，并提前准备依赖缓存。Guest 运行时的 apt 下载需要另行接入托管出口。

## 宿主调用

- 启动器建立独立的 Broker 与 socket，绑定实例、会话、角色。协议限制帧长、并发连接、每分钟请求数和读取时长。Guest 无法通过协议指定另一个身份、目录、SQL 或宿主命令。
- `ca-hypercall status` 可读宿主负载、内存与指定服务状态。 `ca-hypercall logs --unit chat-agent.service --lines 15` 只返回宿主任命单元的日志元数据。 `query` 只能读取启动器显式注册的投影视图。当前尚未配置生产视图。
- 固定动作先返回 `awaiting_approval`。可信宿主必须按实例、会话、角色、动作、请求 ID 与请求摘要验证并消费人工票据，随后才会调用注册的动作回调。审计同步写入独立文件。若上次记录停在 `executing` 或回执为 `OUTCOME_UNKNOWN`，须先检查实际结果再决定是否重新申请。当前尚未将该等待态接入 Core 的 DecisionGate 和 App 授权卡。
- ArtifactSync、动态出站、端口预览、Firecracker、快照和 PTY 仍需实现。新环境应先验证资源上限、合成文件隔离、Guest 回环、退出后清理与审计，再开放给会话工具路由。

## 当前服务器条件

服务器无 `/dev/kvm`，未安装 Podman，服务账号无有效的 subuid/subgid 配置。独立 Landlock worker 的聚合内存限额为 512 MiB，单任务 384 MiB。服务器可用内存约 1.1 GiB，现有执行额度保留。
