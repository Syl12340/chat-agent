# 0.7.86 课件与文件查看

课件原文分页、引用导出和原件入口使用统一详情面板；列表保留原位。修复查看器快速关闭重开的异步清理竞态，限制手机文件选择器宽度。

验证：Go build/vet、Linux amd64 构建、授权续跑与 Android 更新接口回归通过；真实页面 mock API 回放 360px/1280px 分页、返回、文本不执行通过。Android 生产签名构建成功。真机返回、下载未验收；PDF/PPTX 提供下载。

发布标识：服务器 `20261201-reader-01`，Android `android-20261201-08`，0.7.86 / versionCode 124。

SHA256：
- 服务端：`62f49a9d6de8665adc771cc52ce51d774e47512bc1145e3c51b76ff7c72982c3`
- APK：`4ca4598e66675def32a05e0058cf418859ba8893e8030fe5b3a94378ba20054a`

备份目录：`/root/backup-20261201-reader-01`。

回退：
```sh
ln -sfn /opt/chat-agent/releases/20261201-process-01 /opt/chat-agent/current
systemctl restart chat-agent
ln -sfn /opt/chat-agent/android/releases/android-20261201-07 /opt/chat-agent/android/current
```
