# 0.8.0-alpha

Phase 3：零 CGO SQLite 存储引擎、BM25+向量混合检索与 RunCoordinator。Android 版本号为 155（versionName `0.8.0-alpha`）。

## 零 CGO SQLite（`internal/sqlstore`）

- 依赖 `modernc.org/sqlite`（纯 Go），`CGO_ENABLED=0` 的 Linux amd64 交叉构建照常通过。
- `Open`：自动建目录、单连接、`busy_timeout=5000`、`journal_mode=WAL`、`synchronous=NORMAL`、外键。
- **编号迁移**：`schema_migrations` 记录版本，每个迁移独立事务、只跑一次；v1 建 `kv`+`receipts`，v2 变更 receipts 结构。
- **防重放 receipts**：`RecordReceipt(key, kind, payload)` 首写胜出；重放返回原 receipt（`created=false`）；同 key 换 kind 报 `ErrReceiptKindDrift`；`PruneReceipts` 清理旧收据。
- `kv`：`Put/Get/Delete/List`（按 kind 分区）。
- **运行时接线**：`Server` 启动时打开 `<data>/store/state.db`，关闭时释放。
- **复习评级幂等**：`POST /api/reviews/{id}/grade` 支持可选 `Idempotency-Key` —— 同 key 同 body 重放返回当前卡片且 `Idempotent-Replayed: true`，不重复计 Reps/Stability；同 key 不同 body 返回 409。

## 混合检索（BM25 + RRF k=60）

- `internal/retrieval/bm25.go`：BM25（k1=1.2, b=0.75）替代原未归一化 TF-IDF 作为 `Rank` 打分；保留空查询按时间列出的旧契约、短语加分与确定性排序。
- `RRFK = 60`，`FuseRRF` 倒数排名融合（重复项去重、并列按 index）；`SemanticRank` 把余弦相似度转排名。
- `RankHybrid(query, docs, semantic, limit)`：BM25 + 语义排名 RRF；语义缺失回退 BM25。
- **接线**：`Server.hybridRank` 在 embedder 可用时对 recall 候选（≤32 篇）批量 embed 并以 `embedding.Cosine` 融合；embedding 未配置、超限或失败时静默回退 BM25。用于 `relatedActivities` 活动召回。

## RunCoordinator

- `internal/api/run_coordinator.go`：活跃槽计数（parked 不占）、`canStartLocked`（12 resident / 4 active）、`wakeReadyLocked`（按唤醒顺序优先续跑）、`parkReceipt`（挂起让槽、重新入队、可取消）。既有 `run_continuity_test.go` 覆盖关键不变量。

## 本轮验证

- 前端 typecheck / 57 测试 / build / check；Go 指定包集测试；Windows 与 Linux amd64（CGO_ENABLED=0）build+vet；AstrBot Python 桥接测试。
