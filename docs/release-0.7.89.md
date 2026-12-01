# 0.7.89 UI 专项修复与 shell 机制研究

## 本次交付

- 阅读位置从整条消息细化到可见段落或工具行。观察消息列和视口尺寸变化，延迟布局后恢复相对位置；触摸阅读与选中文本期间避免自动追底。修复选择文字后延迟 scroll 事件又开启追底的竞态。
- 工具、思考摘要统一尾部展开方向与最小触达高度，保持标题、正文和工具详情的左边界一致。用量详情展开后独占一行，补齐键盘焦点环。
- 设置内区分普通工作区能力和宿主运维开关。修正“关闭运维就不能使用沙箱”的错误说明；自动准入实例也能看到说明。
- Android 加密网关补齐 React bundle、来源模块、阅读位置模块等静态资源的完整响应校验与重试清单。此机制不缓存会话或凭据。
- [shell 权限研究](shell-permissions-study-2026-12-01.md)记录源码实际机制，以及用户权限上限、工具环境、独立 worker 和网页任务协作的后续设计。本次未修改沙箱授权或内核隔离策略。

## 验证与边界

- Windows 与 Linux amd64 的 Go build/vet 通过；发布 API 定向回归通过。Windows 沙箱虚拟临时目录阻止原子替换和文件锁，移至工作区并使用正常文件系统权限后回归通过。
- 前端构建产物一致性检查、正式签名 Android release 构建通过；Android 网关覆盖全部 Service Worker 静态资源。
- 实际页面配合模拟 API 在 360px 和 1280px 回放。阅读段落上方增加 280px 后，该段落纵坐标保持不变；工具/思考/详情左边界一致，无横向溢出；选择文字后停止追底；权限说明显示正确。
- 没有调用付费模型，没有执行真实 QQ 投递。Android 真机键盘、触摸和升级后体验仍待验收；本轮研究没有重新执行生产隔离边界测试。

## 双端发布

| 产物 | 标识 | SHA256 |
| --- | --- | --- |
| 服务器 | `0.7.89` / `20261201-ui-shell-01` | `5364aed5312886ea9cb590a68847aef5b9279fe2d63a238905098a0caf8fc27d` |
| Android | `0.7.89` / versionCode `127` / `android-20261201-11` | `21d247e0e954d94cba1e77c74cc85648de8d19cb27aee8cc9d73e0cd2e3e2194` |

双端已发布。服务 active、health 正常、NRestarts=0，鉴权版本查询与 APK 下载摘要均验证通过。备份 `/root/backup-20261201-ui-shell-01`。

回退到上一版的命令如下。服务端和 APK 发布指针都回退；已安装新版 APK 的手机不会因指针变化自动降级。

```sh
ln -sfn /opt/chat-agent/releases/20261201-continuity-01 /opt/chat-agent/current
systemctl restart chat-agent
ln -sfn /opt/chat-agent/android/releases/android-20261201-10 /opt/chat-agent/android/current
```
