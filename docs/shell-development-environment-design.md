# 沙箱 shell 开发环境重设计

2026-12-01，核对 CA 基线 `f66d98e` / 0.7.90，依据 DSH `fcc0ad462172522aaf5c93a7b2e01f6b9f0b0159` 实现修订。本文接替旧权限研究中的后续设计。

0.7.91 开始落地。首批包含现有工作区的部署级读写上限、按配置预授权编辑、Bash 与隐藏路径、工作区任务等待和后台移交、运行中输出分页。沿用 Landlock、现有任务 cgroup 和受控下载。后续仍需实现独立 worker、按用户/项目保存策略、完整终端与 HTTPS 代理。

后续实现增加了可选独立 worker、会话 HOME、PTY、作业内回环和包仓库 HTTPS 代理。启动配置与实现边界见 [独立工作区执行器](../deploy/README.md#独立工作区执行器)。这版的用户隔离以独立工作区实例配置为单位，端口和文件系统硬配额由部署提供。终端多次输入共享同一作业网络，单独提交的新作业单独隔离；App 预览网关及账户级动态创建环境仍需单独接入。

## 决策

将默认工作区建设为可持续使用的开发环境。用户授予工作区后，Agent 可以自主编排 shell、修改项目、安装用户级依赖、运行编译和测试、启动环境内服务、查询长任务并交付文件。授权围绕资源范围，执行隔离围绕环境边界，不用命令白名单或逐步确认模拟安全。

这需要同时调整权限、运行环境、网络、资源和作业协议。只取消弹窗、提高超时，或者开放某个 socket，都不能得到完整能力。

主要选择：

- Go Core 保留身份、会话、授权、任务结算；执行器迁入独立低权限 worker。
- 默认文件权限为工作区可写；联网单独配置。已授权范围内的文件工具和 shell 采用同一策略。
- 完整环境采用成熟的 namespace 执行后端，优先适配 bubblewrap；Landlock 作为附加限制和旧环境兼容后端。
- 环境内允许正常 IPC、进程控制和本地 HTTP。公网依赖下载使用标准 HTTPS 代理，不要求模型逐个文件调用下载工具。
- 长任务采用提交、增量读取、输入、取消协议；等待工具返回的时间与进程最大运行时间分开。
- 同一用户的信任设备共享策略、环境和作业。另一个用户看不到这些资源；同一用户的不同项目可以拥有独立环境。

## 一 现有约束如何影响使用

以下是源码事实与其直接影响。程序是否实际报某一种错误，还取决于安装版本和任务规模。

| 当前实现 | 影响 | 设计处理 |
| --- | --- | --- |
| `deploy/chat-agent.service` 的 `MemoryMax=256M`；`deploy/start.sh` 的 shell 总预算 128 MiB；每任务仍为 128 MiB / 32 tasks | 编译器和 Node 等与聊天核心共用很小的祖先预算；提高任务内存不能突破祖先限制 | 独立 worker slice，单独给环境和任务分配资源 |
| `plugin.go` 前台最多 10 秒，后台最多 300 秒 | 普通依赖安装/构建需要模型先知道后台模式；长编译仍可能被强制终止 | 自动返回 operation，默认无需选择前后台 |
| `network_linux_amd64.go` 拒绝全部 socket/socketpair | pip/npm/curl、localhost 服务、Unix IPC 均受阻 | 在网络/PID/挂载隔离成立后恢复环境内正常系统调用 |
| 同一过滤器拒绝 tgkill、setsid、setpgid 等 | 会影响部分运行时、信号处理和 PTY；具体程序需实际启动确认 | 通过 PID namespace 和 cgroup 管理自己的进程树 |
| `exec_linux.go` 仅开放若干工具链目录与 `/dev/null` | 证书、设备、进程信息等依赖不完整，“发现二进制”不等于能运行 | 提供经过验证的最小用户空间视图 |
| 每次 HOME 临时创建，只有部分缓存和成功执行后的 cwd 留下 | 登录配置、venv 激活和 export 无连续终端语义 | 环境级 HOME/cache；明确区分普通命令与持久终端 |
| `allowedPath` 拒绝所有以点开头的路径段 | shell 能生成 `.venv` / `.git`，文件工具却不能操作，保存 cwd 也受影响 | 用真实路径边界和资源授权控制访问，取消隐藏文件一刀切 |
| `workspace_write` 固定强制审核；普通 L2 shell 可直接写 | 相同操作换一种工具就得到不同授权体验 | 工具共用 WorkspacePolicy；保留文件版本冲突校验 |
| `allowed_domains` 是单次确切域名下载批准 | 不能直接支持包管理器的索引、元数据、CDN 和多次请求 | 环境级网络授权与标准代理 |
| `shell.go` 全插件只有一个活动任务，运行全程占用 `writeMu` | 一个开发服务可以阻塞其它命令及文件工具 | 环境内允许受配额约束的并发；按写入事务缩小锁范围 |
| 只保留输出头 64 KiB 与尾部，退出后才保存摘要日志 | 长构建缺少中段诊断，不能作为完整日志 | 增量有界落盘、游标读取、明确保留范围 |

目前默认 shell 已是 workspace-write。因此问题不能归结为“把只读改成可写”。上轮 0.7.90 的 cwd/缓存/下载补丁提供了局部能力，尚不足以称为开发环境。

## 二 权限围绕工作区和环境

### 统一契约

引入 `WorkspacePolicy`，由服务端按 `owner_id + workspace_id` 保存，另有 `environment_id` 标识执行环境。会话引用资源，设备不重复拥有一套权限。

| 维度 | 建议值与语义 |
| --- | --- |
| filesystem | `read-only` 或默认 `workspace-write`；工作区外只开放用户显式选定的挂载 |
| network | `offline`、`public-https`、`restricted-https`；与文件权限独立 |
| processes | 允许环境内子进程、信号、管道、Unix socket、PTY 和本地服务 |
| resources | 环境总额、单任务额度、并发额度、磁盘/日志额度 |
| lifetime | 普通命令最大时长、服务租期、环境闲置回收规则 |
| approvals | 临时或持久的资源增量授权、有效期、策略修订号 |

有效范围由部署上限、用户已授权范围和会话收窄约束共同决定。模型不能通过传 `mode`、`env` 或换工具改变上限。策略解析产生不可变 `ExecutionSpec`，worker 只接收 Core 验证后的规格。

用户在 App/Web 中一次启用“开发环境”，即授权该工作区内的普通代码执行、文件操作和所选联网范围。以后不逐条询问 `mkdir`、`pip install`、`npm test`。已有离线工作区升级时保留原授权，首次扩展联网时解释影响并提供记住选择；不能把版本升级本身当成公网授权。

`public-https` 表示环境可以向公开 HTTPS 目的地发送数据，也可能上传环境中可读的文件；不能将它标为“只读下载”。需要严格限定的项目使用 `restricted-https`。公网目标仍执行现有 HTTPS、地址校验及固定解析 IP 策略。包管理器的 HTTPS CONNECT 限制见网络章节。

工作区 `.git`、`.venv`、`.npmrc` 等可正常操作。CA 生产凭据应从挂载视图中消失。用户主动放进项目的 `.env` 属于用户项目授权范围，界面可提示敏感性，但不得声称能在允许任意 shell 读取的同时靠工具名隐藏它。指定私密挂载必须同时对 shell 和文件 API 生效。

### 何时批准

| 行为 | 默认处理 |
| --- | --- |
| 当前工作区读写、删除生成物、Git 本地操作、用户级安装、编译测试 | 自动执行 |
| 已获公网授权的 HTTPS 包安装或资料读取 | 自动执行；不再逐个域名弹窗 |
| 启动环境内本地服务并由已鉴权用户预览 | 自动执行；不监听宿主公网 |
| 增加宿主目录挂载、增加私网资源、注入某项凭据 | 展示具体资源增量，一次或限定期限批准 |
| 超出已授予的资源配额 | 返回所需资源或请求扩容；不伪装成“命令危险” |
| 修改宿主服务、系统包或部署配置 | 使用独立宿主管理授权，不借普通工作区身份获得 root |

“自动执行”仍受用户任务约束。推送远端、发送消息、删除用户原有成果等操作的用户意图由 Harness 管理；shell 层不尝试用正则识别所有破坏性命令。任意代码获得工作区写权限后，就不能承诺逐文件拦截所有删除；需要恢复能力的项目使用有保留期限的快照或备份。

批准绑定 owner、资源、策略版本和确切操作/增量。等待批准时不得已经启动命令。相同用户的另一个信任设备可以批准和查看结果。公共群消息不能通过复用 owner 身份自行扩大授权。撤销策略时关闭相应代理连接、停止依赖该授权的活动作业，再报告撤销完成。

## 三 执行架构

```text
App / Web / 获准渠道
        │ 同一 owner 的身份与工作区策略
        ▼
Go Core：会话、策略解析、授权、Operation/Artifact 结算
        │ 私有 IPC；版本化规格；请求去重
        ▼
独立 worker 服务与 cgroup slice
        ├─ 环境 A：独立 rootfs / HOME / cache / tmp / 进程与网络视图
        │     ├─ 命令与 PTY
        │     ├─ 环境内测试服务
        │     └─ localhost HTTPS 代理桥 → 专用 Unix socket → 出站代理
        └─ 环境 B：独立资源和相同协议
```

Core 的 `ProtectSystem`、`RestrictNamespaces` 和内存限制继续保护聊天服务。worker 使用独立 unit 和账号；不要把 shell 放在 Core cgroup 下后再修改子组预算。每用户使用独立系统身份或经验证的 UID 映射，结合私有挂载视图；环境内不能看到 worker 控制 socket、其它环境目录、宿主 `/proc`、CA 数据库或凭据。

### Linux 后端选择

优先采用 bubblewrap 构造 mount/PID/IPC/UTS/user/network namespaces，配合 systemd cgroup 和可用的 Landlock。它负责成熟的隔离装配，CA 负责决定挂载、身份、资源和网络；不自行维护一套完整 namespace 启动器。bubblewrap 官方也明确：实际安全边界取决于调用参数，安装二进制本身不等于正确隔离。[上游说明](https://github.com/containers/bubblewrap)

这里的 CA profile 需要单独实现。DSH 当前 bwrap profile 是只读绑定整个 `/`，再开放工作区写入；Landlock profile 也允许读取 `/`。二者的“full enforcement”只表示其文件效果契约得到执行，不能解释为宿主机密、网络与其他用户已隔离。CA 复用后端装配机制，采用独立用户空间视图，不能直接拿上游 argv 当云端环境模板。

既有记录显示这台服务器曾被 AppArmor/user namespace 限制阻止。实施前只需探测实际内核、systemd、bwrap、AppArmor 拒绝事件和当前 worker 身份。优先为执行器提供窄范围的服务配置/AppArmor profile，保持主服务策略不变；不全局关闭 AppArmor 或放开所有非特权进程。

若宿主确实不能提供该后端，采用管理员预配置的 OCI runtime 环境作为显式后端备选。只允许受控启动服务生成固定模板，模型及 Core 不能提交任意 mount、OCI spec 或 systemd unit。准备阶段可由受限特权控制器完成，任务进程降为普通身份；不把任意 shell 命令交给 root 执行。无需强制安装 Docker daemon。

保留现有 Landlock 后端为 `offline-limited` 能力等级。完整后端不可用时，已支持的离线处理仍能使用；需要网络/本地服务的请求返回具体缺项。不得悄悄去除隔离重试，也不得继续把离线兼容等级描述为完整开发环境。

允许本地服务的前提是真正独立的网络视图。仅删除 seccomp 的 socket 拒绝而保留宿主网络，会把服务器内网与宿主 localhost 一并暴露。Landlock 的网络规则以端口为对象，不能替代 IP/地址隔离。[Linux Landlock 文档](https://docs.kernel.org/userspace-api/landlock.html)

### 用户空间与依赖

- 只读、固定版本的运行环境提供 sh/bash、证书、基础文本/归档工具及实际需要的语言运行时。先支持现有项目需要的 Python、Node、Go，不宣称所有语言均已可用。
- `/proc` 只呈现环境进程；设备提供必要的 null/zero/random/urandom、PTY 等，禁止映射宿主设备全集。`/etc` 是精简生成的配置和证书视图。
- HOME、包缓存和虚拟环境按 owner/environment 持久化；tmp 与进程随环境生命周期回收。缓存不跨不同用户共用可写目录。
- pip/venv、npm 本地目录、Go modules 等直接在环境中运行；安装脚本视作工作区内普通代码。需要系统包时更新版本化基础环境或显式采用可写环境镜像，不向宿主运行 sudo apt。
- 文件工具取消点文件拒绝，依旧校验 `..`、绝对路径、符号链接越界和特殊文件。通过同一受限根解析器/worker 文件服务访问；禁止绕过环境直接读取宿主对应路径。
- 不自动 `git stash` 用户改动。快照在环境权限内执行，保留用户原有工作树和未跟踪文件；Git hook/项目脚本不得在宿主无隔离执行。

命令默认使用环境中真实存在的 bash（提供 pipefail 等开发脚本所需语义），否则明确返回 sh 方言及不支持项。沿用 DSH 的非交互环境思路，默认关闭 pager、颜色与交互式安装提示；PTY 则保留终端能力。环境变量从明确的环境模板与用户工作区配置构造，不继承 Core 的模型密钥、数据库配置或 SSH agent socket。受信任的运行事实最后注入，模型传入的 env 不得覆盖 owner、policy revision 或控制通道。

## 四 网络让现有程序直接工作

完整环境的 network namespace 只有自身 loopback，不提供任意宿主路由。环境内的代理桥把本地 TCP 代理请求转发至该环境专用 Unix socket；宿主代理验证环境身份、当前授权和目标地址，再连接公网。只暴露代理数据 socket，不暴露管理 socket。

这样可同时支持 `python -m http.server`、`curl http://127.0.0.1:端口`、测试框架、进程 IPC，以及通过 `HTTPS_PROXY` 使用 pip/npm/Go/Git HTTPS。不遵守代理的程序只能访问本环境网络，不会旁路出站策略。HTTP_PROXY 如有设置也不意味着允许公网明文 HTTP；出口按 HTTPS 规则拒绝不支持的请求。

代理承担域名解析、拒绝私有/保留地址、固定已校验 IP、连接时长和总字节限额。CONNECT 默认只接受获准 HTTPS 端口；restricted 策略对每条连接的目标核验。不能仅给进程设置代理环境变量就声称出口强制生效。

CONNECT 是加密隧道，代理无法直接查看其中的 URL、方法或重定向。新目的地建立连接时再次验证；若要强制“仅 HTTPS 协议”而不只是获准 TCP:443 出站，需要校验 TLS 握手与目标一致性，并明确其对客户端的兼容限制。不能声称能对加密隧道做逐响应网页体积审查。CA 的 `web_search/web_read` 仍走已有应用层抓取策略，不受这种表述混淆影响。

`public-https` 不设置逐域名批准；因此常见包仓库的 CDN 能正常使用。`restricted-https` 允许部署维护可信仓库域名集，未知跳转明确报出缺失目的地，只对新增范围批准一次，不自动信任下载内容提供的域名。安装依赖具有独立流量/缓存预算，不能沿用网页正文的 8 MiB 等限制。新连接始终核验 DNS 结果。

私网和服务器服务访问作为具名资源单独绑定，例如用户指定的数据库或本地 ComfyUI。授权绑定服务与端口，不把整个 RFC1918 或云元数据地址作为公网例外打开。

测试服务通过鉴权预览网关访问：绑定 owner/environment/port，有闲置到期和撤销；不发布裸宿主端口。网页预览与主 App 分离 origin，并采用受控 cookie/token 转换，避免运行用户代码的页面继承 CA 主应用权限。

## 五 资源与连续执行

### 从实际工作负载定预算

建议开发 profile 的初始配置为环境内存 1 GiB、可配置到 2 GiB，256 tasks、最多 2 个 CPU 核的配额，2 个同时运行的命令。它们是候选配置，部署时先计算主服务/系统保留量与 worker 总预算；当前服务器是否容得下这些值本轮未重新测量。机器不足时降低并发或切换本机执行端，不宣称 128 MiB 足以支撑通用开发。

memory/pids/cpu 以 cgroup 为主。在新后端中取消妨碍运行时虚拟内存预留的低 `RLIMIT_AS` 和按宿主 UID 共享的 `RLIMIT_NPROC`；保留合理 FD、文件体积与 core dump 策略。单任务 OOM 应终止该任务的进程组，不终止聊天 Core。所有任务合计仍受 worker slice 限额。[cgroup 层级规则](https://docs.kernel.org/admin-guide/cgroup-v2.html)

工作区、依赖缓存、日志和 tmp 均需独立空间预算与回收策略。不能把单文件 `RLIMIT_FSIZE` 描述为总磁盘配额；需要文件系统配额或独立有容量上限的卷。不能实现硬配额时必须报告实际保障等级，并保留磁盘水位拒绝新任务的措施。

### 作业接口

沿用 `workspace_shell`，扩充 action，避免新增大量顶层工具：

| 动作 | 语义 |
| --- | --- |
| run | 接受 command、cwd、受控 env、yield_ms、可选 tty；快速结束即返回结果，否则返回 operation_id |
| status/read | 按 operation_id 和 offset 获取状态及输出；读取不消费其它设备的游标 |
| input | 向同一作业写 stdin；PTY 可发送中断；关闭输入与取消作业分开 |
| cancel | 请求停止，并在进程树确认清理后标记 canceled |

`yield_ms` 建议 1000 ms，调用等待上限 10 秒；它不杀进程。普通任务执行期限建议默认 15 分钟、策略内最多 60 分钟。开发服务使用显式 service lease，例如 2 小时，可由用户活动或明确续期延长；不能因不输出日志就认定服务卡死。

同一个终端串行接收输入；不同任务按资源额度并发。每个任务独立 cgroup，环境另有聚合 cgroup。对共享工作树的并发修改做调度提示，文件替换保留 expected hash；shell 能自行写入时应用层互斥锁不可能覆盖一切，不能承诺全工作区事务隔离。

普通命令使用明确 cwd/env 和持久 HOME；`export` 不暗中变成全局环境。确实需要 `source .venv/bin/activate`、交互 REPL、前台服务的持续状态时使用持久 PTY。PTY 会话有独立 ID，进程退出和一次等待返回是两件事；不能根据输出里出现一个结束标记就认定命令成功。

stdout/stderr 增量写入 worker 私有日志，默认回复只带摘要与首尾片段，按字节游标翻页。建议每任务保留上限 32 MiB，超额轮转并返回保留范围和 dropped_bytes；不继续称为完整日志。工作区程序不能修改控制记录，成果通过 Artifact API 显式导出。

operation 状态记录于 worker：准备、运行、等待输入、停止中、成功/失败/超时/取消/未知。Core 重启后重新查询，不重复启动；worker 重启后依据存活环境和执行证据恢复，无法判断就 unknown。提交键绑定 owner/environment/请求摘要；对同键不同命令拒绝。进程启动到落盘之间的崩溃窗口用启动握手与可查运行标识缩小，不能宣称任意副作用 exactly-once。

## 六 Harness 和 UI 的实际体验

模型先读取真实 `workspace_env`：环境 ID、已验证程序、工作目录、持久目录、网络策略、本地服务能力、可用预算和作业协议。不把进程失败统一包装为权限拒绝：分别返回 `POLICY_DENIED`、`RESOURCE_EXHAUSTED`、`DEPENDENCY_MISSING`、`EXECUTOR_UNAVAILABLE` 与普通退出码，并提供相应可行下一步。

预授权范围内可以自行尝试、查看日志、修改、重跑；命令失败本身不自动暂停整个对话队列。权限扩展才进入等待批准，网络/服务暂不可用则给出明确反馈。用户停止 Agent loop 和取消后台服务是不同操作，UI 应说明哪些作业仍在运行。

输入区只显示一个可展开的环境标识，例如“服务器工作区”。展开后查看可写范围、联网和活动任务；取消 L1/L2/L3 混用造成的理解成本，不增加聊天模式。授权弹窗用具体变化描述，例如“允许这个项目访问公开 HTTPS，后续安装依赖无需逐次确认”。运维权限保持独立。

`web_search/web_read` 保持检索与证据能力；`web_exec/web_script` 复用环境、Operation、Artifact 和资源结算。静态网页解析无需启动完整环境；需要 shell/浏览器时才分配执行资源。旧无网 web_exec 仍可工作。Chromium 可选，不影响基本 shell；不使用关闭 Chromium sandbox 作为正常后端的默认解决方法。

本机执行端也返回同一规格和能力事实，但 Windows、Linux 采用各自实际可用后端。服务器权限不能自动授予本机磁盘；同用户等势表示可使用已授予的资源，不表示资源边界消失。

## 七 DSH 借鉴范围

### 已核对的实现及适配结论

本轮进一步读取本地 DSH 检出 `fcc0ad462172522aaf5c93a7b2e01f6b9f0b0159` 的实际策略、profile、工具执行与输出处理源码，超出上一版仅查看类型和子系统说明的范围。以下路径均相对于该固定版本；它们是后续移植入口，不代表已经将代码复制进 CA。

| 上游实现 | 核对到的行为 | CA 适配决定 |
| --- | --- | --- |
| `packages/sandbox/sandbox-policy/src/index.ts`、`session-mode.ts` | fs/bash/terminal 共用 resolver；部署默认 read-only；会话覆盖写入事件日志；批准后的单次 mode 优先；实际执行端解释路径 | 移植统一 resolver 和可回放变更；CA 默认 workspace-write 是本项目产品选择。持久策略归 owner/workspace，会话只能在其内收窄；单次批准仍受部署上限约束 |
| `packages/sandbox/sandbox-local/src/profiles.ts` | bwrap 将 `/` 整体只读挂载，建立 PID/proc/dev；L2 提供私有 `/tmp` 和额外可写根。Landlock 则读 `/`、L2 写 `/tmp` 和指定根；没有网络隔离配置 | 复用参数装配方法和文件权限分层，替换根目录视图、临时目录与网络策略；不照搬宿主根可读及宿主 tmp 授权 |
| `packages/sandbox/sandbox-local/src/index.ts` | Linux 按 bwrap → Landlock 进行有时限的功能探测并缓存选择；每次 wrap 携带 enforcement 和诊断规则 | 移植“真正运行 profile”探测；将文件、网络、进程、资源能力分别报告。只有满足本次所需能力的后端才可被选中 |
| `packages/shell/bash-sandbox/src/index.ts`、`helpers.ts` | 执行前 confine；区分 runner 启动失败与命令文件访问拒绝；`danger-full-access` 直接走未隔离执行器 | 移植诊断分层与 argv 包装；普通云工作区不提供未隔离后门。stderr 匹配仅作提示，不能产生授权或自动重跑 |
| `packages/shell/tool-bash/src/index.ts` | 有 jobs 时先登记再启动；默认支持前台等待超时转后台；准备阶段超时和用户 abort 则停止；批准发生在启动之前 | 复用先登记、再启动、移交所有权的流程。CA 分离 yield/deadline，后台保留明确期限/服务租期；无作业能力时明确限制，不承诺能转后台 |
| `packages/shell/tool-bash/src/background.ts` | 注册表读取独立输出源；命令非零退出仍是已完成任务、退出码非零；取消覆盖准备和进程结算 | 分开 lifecycle/outcome，普通编译失败可继续修复；执行器故障、权限等待才走相应系统分支 |
| `packages/subprocess/subprocess-local/src/output.ts` | 内存保留尾部，溢出到私有文件；写入失败或超过完整日志上限则丢弃不完整 spill，只报告尾部 | 移植尾部、字节计数和完整性标记；CA 为运行中分页保留有界日志段，并显式声明缺段，不能把轮转文件称为 DSH 式完整 spill |
| `packages/subprocess/subprocess-local/src/linux-scope-selector.ts` | 缓存 systemd scope 功能探测；管理器或 launcher 身份变化会重探，准备失败使缓存失效 | 复用探测失效机制，避免只查二进制存在。scope 进程管理能力与文件沙箱选择是两条独立链 |
| `packages/terminal/terminal/src/types.ts` | PTY 等待原因、终端存活与取消信号分开；终端操作有归属检查 | 保留终端 ID 与作业 ID 的区别；CA 增加同 owner 信任设备访问，并保留项目/渠道授权限制 |
| `packages/sandbox/sandbox-local/tests/extra-roots.ts` | 验证额外可写根、只读模式拒绝写入，以及被 symlink 替换的根在后续调用被拒绝 | 移植这些关键边界用例的意图；不要只测字符串路径前缀，也不搬完整上游测试矩阵 |

可复查的上游入口：[策略解析](https://github.com/deepseek-ai/deepseek-harness/blob/fcc0ad462172522aaf5c93a7b2e01f6b9f0b0159/packages/sandbox/sandbox-policy/src/index.ts)、[Linux profile](https://github.com/deepseek-ai/deepseek-harness/blob/fcc0ad462172522aaf5c93a7b2e01f6b9f0b0159/packages/sandbox/sandbox-local/src/profiles.ts)、[bash 工具执行](https://github.com/deepseek-ai/deepseek-harness/blob/fcc0ad462172522aaf5c93a7b2e01f6b9f0b0159/packages/shell/tool-bash/src/index.ts)、[输出收集](https://github.com/deepseek-ai/deepseek-harness/blob/fcc0ad462172522aaf5c93a7b2e01f6b9f0b0159/packages/subprocess/subprocess-local/src/output.ts)。本轮证据来自本地固定检出，不以浮动主分支内容替代。

### 明确不等同于上游的部分

1. **工作区默认可写**是 CA 的选择。DSH 策略服务的安全默认值是 read-only，不能把 CA 的调整说成原样采用 DSH 默认值。
2. **标准 HTTPS 代理、宿主机密隐藏和多用户隔离**是 CA 的云端要求。上述 DSH file profile 没有提供这些能力；不能把它们算作“复制即可获得”的工作量。
3. **后台进程没有期限**是 DSH 显式后台路径的行为。CA 采用资源配额和可续租服务，避免把所有任务恢复为 10 秒，也避免云端任务永久无人管理。
4. **策略持久化不等于进程持久化**。DSH 会话事件可回放，不证明活跃 PTY 能跨进程重启恢复。CA 的独立 worker、启动握手和恢复查询必须单独实现。
5. **未隔离执行与缺少后端**必须分别表达。DSH 的 danger-full-access 确实绕过沙箱；CA 不把“后端不可用”自动转为这个模式，也不把批准一个域名叫作 L3。

### 修订后的统一执行流程

1. Core 从 owner/workspace 持久策略、会话约束和已批准增量解析 `ExecutionPolicy`。工作区边界与命令 cwd 分开：`cd` 不能扩大或意外缩小授权根；额外挂载在执行端重新验证真实身份。
2. 将同一策略快照投影给模型、文件工具、shell 和 PTY，记录 policy revision。提示词只描述已生效能力，不能继续一边允许 shell 写入、一边说所有文件写入必须确认。
3. 检查本次请求是否超范围。只有新增权限进入批准；申请与当前权限相同不制造弹窗。临时批准只覆盖绑定的命令/资源，持久授权通过独立用户操作写入策略日志。
4. 选择能够满足请求的执行后端并解析完整 Spec：实际 cwd、shell 方言、环境、挂载、预算、yield、deadline。探测结果须带 profile 版本、执行账号和运行器身份；配置变化或执行器准备失败后失效。
5. 登记 operation 并验证配额，再启动。启动前失败返回 `started=false`；记录的未知结果不能被解释为“肯定没执行”。仅在明确未启动且替代后端仍满足同一权限契约时才允许替代准备。
6. 准备阶段设置独立期限。准备超时则取消准备并清理，不能给用户一个永远 running 的伪后台任务。进程启动后才进入执行期限；等待超时将已运行任务交给作业管理器。
7. 区分用户停止与等待到期：前台仍持有作业时用户停止应取消并收尾；移交完成后刷新/断线不杀作业。任务停止按钮明确取消指定作业，服务继续运行的事实应可见。
8. 工具结果分别携带 lifecycle、exit_code/signal、执行器错误和权限诊断。非零退出是命令失败，可留在 Agent loop 中分析修复；不是会话基础设施故障，不自动永久暂停队列。
9. 输出分页保留独立 stdout/stderr 字节游标，跨端读取互不推进对方游标。日志存储故障降级为尾部并告知完整性；不能让记录错误掩盖真实命令退出状态。

建议 `workspace_env` 把实际能力表示为文件写入、受限读取、进程隔离、本地服务、公网代理、任务回收、持久终端等独立字段，并带可理解的缺项原因。一个 `full=true` 无法表达这些差别。

### 代码复用与许可边界

已核对 DSH 根 `LICENSE` 的 MIT 文本和 sandbox-local 包的 MIT 声明。Go 层适合移植纯策略、状态机、输出收集和诊断逻辑；bubblewrap 采用独立组件，CA 负责 profile；已有 TS 工具展示逻辑如适合可按文件直接复用。不把 Cordis、Node FFI 或 DSH 整个会话层变成 Go shell 的前置依赖。

真正复制或改写实现时，为每项记录上游 commit、源文件、目标文件及适配差异，保留相应版权和许可证。`node-addon-system/landlock-run` 属于另外的组件，需要另核对实际引入文件和许可证；不能由 DSH 根许可证推定所有依赖均可同样分发。当前 `THIRD_PARTY_NOTICES.md` 的旧 revision 继续描述历史引入，新增条目记录新来源，不覆盖历史事实。本轮没有复制实现，无需冒充已经完成第三方代码引入。

## 八 实施落点与验收

以下是依赖顺序，不要求拆分多次发布。

1. **策略统一**：以 DSH `sandbox-policy` 为移植入口，使 `workspace/plugin.go`、`internal/api/host_tools.go`、`internal/probe/decision_gate.go` 接入同一 resolver。取消隐藏路径拒绝和固定工具审核差异；额外挂载、联网、凭据成为明确授权增量。先覆盖现有行为再迁移。
2. **执行环境**：以 DSH `sandbox-local` 的探测/装配和 `linux-scope-selector` 的失效机制为参考，新增独立 worker 协议与 Linux backend；改 `exec_linux.go`、`internal/sandbox/`、`cgroup_linux.go` 和 `deploy/`，从 Core 移出执行资源。CA profile 单独构造；按上文接入 namespace、标准代理、HOME/cache 与工具链。
3. **持续作业**：移植 DSH `tool-bash` 的先登记后启动、等待到期转后台和取消所有权交接；改 `shell.go`、`shell_state.go` 的全局活动锁、输出保存和截止时间，接入增量 read/input/cancel、PTY、服务租期及重连恢复；保留旧 operation 查询适配。
4. **共用能力与界面**：web 工具、文件分享和本机执行端对齐资源引用；环境标签和授权界面展示真实生效范围。旧环境按原权限运行，新环境通过明确迁移启用。

只做一组紧贴需求的集中验收：

- 在新工作区创建 `.venv`，通过代理安装一个固定版本小依赖，运行程序并交付生成文件；再用部署实际安装的 Go 或 Node 做一次构建，验证缓存复用。无需所有语言重复矩阵。
- 启动环境内 HTTP 服务，第二条命令访问成功，手机通过鉴权预览打开；尝试访问宿主 localhost、其它用户环境与 CA 凭据应失败。
- 一条超过 10 秒的命令可读增量输出；Core 重启后查到原 operation；取消后没有遗留子进程。PTY 另确认一次 cd/export 连续性。
- 相同工作区用 shell 与文件工具修改同一路径，不重复弹窗；同用户另一信任设备看到相同授权；授权撤销终止对应网络使用。
- 在临时受限任务中触发一次明确的资源超限，确认任务正确报告而聊天服务仍存活；无须对生产执行压力测试。

实施发布仍按仓库约定集中完成 Windows/目标 Linux 构建、vet 和受影响测试，再统一部署服务器与 APK。本设计修改无需构建、打包或变更线上服务。

完成标准是一个普通开发任务可以连续走完“准备环境 → 获取依赖 → 编辑 → 编译/测试 → 启动预览 → 修复 → 交付”，过程中只有实际扩大用户资源授权才需要确认。
