# H1 controller journal 设计

## 范围

本轮完成 H1 的 controller journal 接入、fake 故障注入和 L3 金样本骨架。H2 的 Unknown/preimage/SSA/envtest 与 H3 的 actor/Stop/心跳不在本轮。

## 权威与持久化

- CR spec/status 和实际集群是恢复权威；journal 仅用于审计、回放和取证，不能作为重放依据。
- 复用 `internal/harness.Journal` 的 append/fsync/checksum/Verify，不创建第二种事件格式。
- controller 保持单副本，使用本地 RWO PVC 和 `Recreate` 更新策略。`--enable-writes` 必须配置有效 journal，损坏或不可写时拒绝启动/执行。
- PVC 备份和轮转是后续生产加固项，不自动截断或删除 journal。

## 写入顺序

初始化先记录观察到的 Input；状态迁移前先持久化 Intent，status 成功后记录 OpTransition。审批记录只来自已校验 UID 的 ApprovalDecision。操作核对记录 Checkpoint，终态记录 Result。

真实执行前必须完成：

1. `Executing` 意图 journal 追加并 fsync；
2. `Executing` status 成功写入；
3. `Executing` 已持久化事件追加并 fsync。

任一步失败都不得调用 Executor。操作后的 journal 失败不能继续下一操作，必须走现有逆序回滚，不能假报 Committed。恢复仅根据 CR 与实际目标 Verify，不读 journal 决定执行。

## 数据契约

`Reconciler` 依赖窄 `Append(harness.Event) error` 接口，测试可注入失败；nil 只允许只读或显式测试场景，Executor 非空时缺失 journal 必须拒绝执行。事件时间来自可注入 clock；requestID 是 idempotencyKey 的 SHA-256。payload 只含 UID、generation、操作序号/工具名、审批决定等有限摘要，不保存原始 args、intent、note 或错误全文。所有外部文本经 redact/sanitize 并限长。

## 验证

真实临时文件 journal + dynamic fake + fake Executor 覆盖 R1/R2、失败顺序、回滚和恢复。固定 clock/UID/requestID，规范化后的 journal 与 `testdata/harness/` 金样本文节一致，保留并验证 seq/checksum。测试不得自动更新 golden。

kind/envtest、Unknown/SSA、kill-recovery 和完整 L3/L4 不是本轮通过项。
