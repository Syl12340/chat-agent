# chat-agent 0.7.68 发布记录

2026-11-30 发布服务端和 Android。手机端包含资料菜单、紧凑会话顶栏和回合过程折叠。网页计划与受限 shell 支持下载、离线加工、成果交付和后台操作查询。

| 端 | 版本和发布目录 | SHA-256 |
| --- | --- | --- |
| 服务端 | 0.7.68 / `20261130-shell-01` | `10563eced378da9d03b359474ae01ca2d44590e4080d029a4ac305b4f134cf58` |
| Android | 0.7.68-debug / code 106 / `android-20261130-01` | `5b4ff8ef9fa4d73a583dbdb9956af4c521c1503afd963ddf2893b6fcd253d5f8` |

Windows 和 Linux/amd64 构建、vet、受影响 Go 测试通过。生产同款临时 systemd 单元验证了只读约束、真实下载和文件交付、后台任务启动与取消。保留 `RestrictNamespaces=yes`，可信启动器在 Landlock 和 seccomp 生效前进入专用任务组。主服务仍有 256 MiB 限额，多个 shell 共用 128 MiB、48 进程的子组上限，单操作另有 32 进程上限。

APK 签名与 0.7.67-debug 一致，现网受鉴权下载的内容与发布哈希一致。服务 `active`，`NRestarts=0`，`/healthz` 正常。界面通过 Edge 窄屏检查，Android 真机文件选择和键盘仍待验收。

第一次发布的验证请求缺少鉴权，收到 401 后脚本自动恢复旧版。第二次切换前后都完成了鉴权下载与哈希核验。最终停服备份保存在 `/root/backup-20261130-shell-01-resume`，包括 `data.tar.gz`、`etc.tar.gz`、原 systemd 服务和前一版路径。

当前网页执行为静态计划和下载后离线处理。动态浏览器、脚本里的受控联网和统一页面引用仓库仍待交付。

需要回退时用 root 执行以下命令。该流程恢复程序、服务配置和 APK 下载链接，现有业务数据继续保留。

```sh
systemctl stop chat-agent.service
install -m 0644 /root/backup-20261130-shell-01-resume/chat-agent.service /etc/systemd/system/chat-agent.service
rm -f /etc/systemd/system/chat-agent.service.d/40-shell-cgroup.conf
ln -sfn /opt/chat-agent/releases/20261129-durable-02 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261129-15 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl daemon-reload
systemctl restart chat-agent.service
curl -fsS http://127.0.0.1:9991/healthz
```

Android 下载链接回退只影响后续下载。已安装 code 106 的用户如需回用旧代码，应将旧代码以更高的 versionCode 重新签名发布。
