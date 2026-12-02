# 0.7.99 发布记录

2026-12-02 发布，功能提交 `79d6888`。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core / Worker | `20261202-reliability-01` | `0f99d7895497dd1d4bbfa22998338ae71582c1fc7bab0e784ccf29e1e889eb1a` |
| Android 正式签名 APK | `android-20261202-07`，versionCode `137` | `2bb516b19b00c6ba8b747e766032bac9d5d2220fa448df692d5b672173f11298` |

工作区、Worker HOME 和 shell 临时目录迁入预分配的 2 GiB ext4 卷，共享该卷的容量与 inode 上限。Core 会话数据、作业回执和共享产物存在卷外，启动依赖持久挂载。沙箱状态返回卷剩余空间。

回执保留窗口为 7 天，最多 8192 条。Worker 保留最近 128 条回执的完整输出，更旧的大输出可压缩为仅保留结果和执行标识的记录。已运行但未结算的作业按结果未知处理。工作区作业面板按会话查询、查看输出和发送取消请求，删除会话前等待关联的 shell 和网页脚本作业停止。

新分享保存不可变副本，每文件上限 32 MiB，每实例保存预算 256 MiB。原有下载链接兼容，响应基于同一份已校验字节。会话删除一并清理新式分享副本。

Windows 和 Linux amd64 构建、vet，受影响 Go 包测试、前端构建、类型检查、现有前端测试和正式签名校验通过。生产复核了挂载、作业列表、真实后台 shell 取消、测试会话清理和 APK 认证下载。Core 和 Worker 均 active、NRestarts=0。未安装 Android 真机，未重启服务器复测启动挂载。

停机备份在 `/root/backup-20261202-reliability-01`，包含数据、配置和变更前的 fstab。回退二进制时保留限额卷，继续看到上线后的工作区文件：

```sh
systemctl stop chat-agent chat-agent-shell-worker
ln -sfn /opt/chat-agent/releases/20261202-sandbox-04 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-06 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl daemon-reload
systemctl start chat-agent-shell-worker chat-agent
```

如需撤销持久挂载，应在停机后先迁回限额卷中的最新数据，再恢复挂载配置。
