# 0.7.116

Phase 2：陪伴节律控制台与 EduWork 学习闭环。Android 正式包版本号为 154。

## 渠道半途打断上下文回喂

- 渠道多段回复被打断（`unknown/interrupted`，`confirmed_bubbles < planned_bubbles`）后，下一轮回合的提示词会带上
  「上一条回复已发出 N/M 段」的注记，附**真实已发前缀**的文本摘要，并明确未发部分不可假设已被看到。
- `confirmed_bubbles == 0` 的明确失败不会伪造「已发出」前提；每条打断只注入一次，不会跨会话泄漏。
- 只从真正的回合启动路径注入（compact / 后台任务不消费该注记）。

## 陪伴节律控制台

- `GET/PUT/DELETE /api/sessions/{id}/rhythm`：每会话覆盖：主动消息开关、静默时段、最大气泡段数（1–3）、表情包、语音；revision 乐观并发，409 冲突；返回 `unanswered_count`。
- 生效点：`replyBubbles` 按会话上限合并不丢字；`proactiveSession` 跳过被关闭或在静默窗口内的会话；OneBot `features()` 用会话覆盖 Stickers/Voice。
- **未回退避**：连续未回计数（遇已答停止），倍率 1x → 2x → 4x，到阈值自动暂停到用户再开口；`unanswered_count` 进入主动关怀提示数据。
- 关怀队列：`PATCH /api/care/{id}` 支持 `defer_minutes`（延后，不改状态）与 `status: canceled`（取消）。
- 前端「陪伴偏好」新增会话节律控制台：会话选择、三态覆盖、未回计数、即将到期关怀队列（ETA、延后 1 小时、取消）。

## 富媒体节律

- `[sticker:…]` 已可按气泡序列发送；新增 `[voice:…]` 短语音节点：复用网关 TTS（`/audio/speech`）合成 mp3 → OneBot `record` 段（`SendVoiceFile`）。
- 语音节点就是 `PlanPace` 序列中的一个气泡，沿用既有打断检查、`confirmed/planned` 计数与 ACK 结算；未配置 TTS 时跳过，合成失败按部分送达处理。

## EduWork：FSRS 与学情

- 新增 `internal/courseware/fsrs.go`：FSRS-4.5 默认权重、初始 S/D、可提取性衰减、回忆/遗忘稳定性、难度均值回归、90% 目标间隔、评级预览与掌握度。
- 新增 `ReviewStore`（`reviews.json`）：`Grade` 按 FSRS 更新卡片，跨 revision 保持同一张卡；`Summary` 给出到期、今日待复习、已掌握数、掌握度与到期卡片列表。
- `gradeStudyReview` 现在把答对记 Good、答错记 Again 并返回 `next_due`；新增 `GET /api/reviews`、`POST /api/reviews/{id}/grade`。
- 前端课件页新增「今日复习」区块（今日待复习 · 到期 · 掌握度 · 4 档评级）与**学情图表**预设（掌握度分布 bar、未来 7 天到期 line）。
- 新增 `guided_step` 呈现节点（2–8 个有序步骤，上一步/下一步本地步进，v1 卡片不支持）；`present_card` 工具说明已同步。

## 本轮验证

- 前端 `typecheck`、**57** 测试、`build`、`check` 通过。
- Go 指定包集测试、Windows/Linux 交叉 build+vet；本机 Windows `-race` 因 MinGW 运行时不可用（环境限制）。
