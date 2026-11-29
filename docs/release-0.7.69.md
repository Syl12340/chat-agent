# chat-agent 0.7.69 发布记录

2026-11-30 合批上线。网页读取工具和 `web_script` 共用一个按会话隔离的观测仓库，每个会话最多保留 8 个页面，单实例最多保留 200 个。重新打开相同地址更新 revision，较早的引用返回 `STALE_REF`。进程重启或缓存淘汰后需要重新打开页面。

网页计划可以用 `page.open` 选择前面搜索步骤的结果，也可以用 `workspace.download` 把原件存入授权的工作区。下载继续通过宿主 HTTPS 出站策略，单个文件最多 4 MiB，支持源文件 SHA-256 校验，并原子创建新文件。搜索摘要与实际读取的页面正文有独立证据标记。

| 端 | 版本和发布目录 | SHA-256 |
| --- | --- | --- |
| 服务端 | 0.7.69 / `20261130-web-01` | `75e95251865b81c964c5f8edbd0c2cdde300b0435c31c8b9bb624e1db9ab55bb` |
| Android | 0.7.69-debug / code 107 / `android-20261130-02` | `a2708f9f8c73bad5b940b606bb75b3c52203e146eca5bfd9365bec260a28912d` |

Windows 和 Linux/amd64 build、vet 以及受影响 Go 测试通过。在服务器以运行账户访问 IANA 公开页面，经真实注册工具验证跨工具续读、其他会话无法读取该快照、重新打开后拒绝旧引用、下载原件并核对哈希、表格导出。线上服务 `active`、`NRestarts=0`、`/healthz` 正常。APK 签名与上一版一致，已通过现网鉴权下载和完整哈希验证。

当前网页计划仍采用公开 HTTPS 和静态解析。动态浏览器及在任意 shell 或 JavaScript 程序内部发起受控网页调用还待实现。服务器只读预检确认 Chromium 未安装，主服务保留 namespace 限制。

停服备份位于 `/root/backup-20261130-web-01`。通过以下命令回退程序和 APK 下载通道，同时保留实际业务数据。

```sh
systemctl stop chat-agent.service
install -m 0644 /root/backup-20261130-web-01/chat-agent.service /etc/systemd/system/chat-agent.service
install -m 0644 /root/backup-20261130-web-01/40-shell-cgroup.conf /etc/systemd/system/chat-agent.service.d/40-shell-cgroup.conf
ln -sfn /opt/chat-agent/releases/20261130-shell-01 /opt/chat-agent/current
ln -sfn /opt/chat-agent/android/releases/android-20261130-01 /opt/chat-agent/android/current
chown -h chat-agent:chat-agent-updates /opt/chat-agent/android/current
systemctl daemon-reload
systemctl restart chat-agent.service
curl -fsS http://127.0.0.1:9991/healthz
```

回退 APK 下载链接只改变更新源。已安装 code 107 的用户若要恢复旧代码，需要用更高的 versionCode 和同一签名另行发布。
