# 0.7.101 发布记录

2026-12-02 发布，功能提交 `7de707c`。

| 交付物 | 发布标识 | SHA-256 |
| --- | --- | --- |
| Linux amd64 Core / Worker | `20261202-agent-02` | `ede79a162740e3e710dcdf1efc8f8bfad5b91b138736f13964ac52d537aa95bc` |
| Android 正式签名 APK | `android-20261202-09`，versionCode `139` | `b96e2dc910b07d8bacabe93d83d7d0095da2d096277b1cb3a6ad54c71668b9fd` |

角色面板按角色隔离页面状态，通过 AbortController 撤销上一页面的读取。角色文档根据当前选中的文件呈现，未保存草稿按角色与文件分别保留。无头浏览器验收覆盖延迟响应反序返回和文档加载期间切换文件。

连续工具批次按普通调用子集检测周期。活跃作业的查询继续读取原操作状态和退避。工具连续四个批次返回相同失败时停用该工具至当前回合结束，其他有效调用仍可推进。查询能力由服务端工具登记声明。回归测试覆盖混合周期、部分失败、只读轮询和持续进展。

Windows 和 Linux amd64 构建、vet、受影响 Go 包测试、前端类型检查与测试、APK 签名校验均通过。线上验证后台作业列表与取消、健康、会话清理和认证 APK 下载。Core 和 Worker 重启数为 0。Android 真机安装未验收。

停机备份位于 `/root/backup-20261202-agent-02`。回退到 0.7.100：

```sh
systemctl stop chat-agent chat-agent-shell-worker
ln -sfn /opt/chat-agent/releases/20261202-agent-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261202-08 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl start chat-agent-shell-worker chat-agent
```
