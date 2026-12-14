# H2a Unknown 设计

## 状态语义

Unknown 表示执行结果尚未被权威读回确认，不是终态，也不是自动回滚证明。Execute 或 Verify 返回错误时，controller 进入/保持 Unknown，记录脱敏条件并返回错误；不再把通用 Verify 错误直接转成 RolledBack。

## 恢复

`RecoveryAction(Unknown)` 为 `ActionReconcile`。恢复仅调用 Executor.Verify 核对 CR 中的期望态，全部符合后 Committed；不得调用 Execute，不读取 journal 作为恢复依据。持续失败保持 Unknown，不重复追加同一 OpTransition。已经成功 Execute+Verify 后的 journal checkpoint 失败仍按 H1 走逆序回滚。

`markUnknown` 集中处理状态、条件与错误传递；未知状态下重复核对只更新条件和真实错误，不伪造新的相位迁移。`JournalRecorded` 继续为终态结果去重。

## 契约与兼容性

- Go 与 CRD enum 增加 Unknown，既有对象无需迁移。
- 普通 Verify 失败的旧语义从 RolledBack 改成 Unknown，这是有意的 fail-closed 修复，不通过保留旧断言掩盖。
- controller 镜像升 0.1.3，与接受 Unknown 的 CRD 配套。
- preimage/SSA/envtest 和基于真实 preimage 的回滚出口留给后续 H2b，不虚构 before 状态。

## 验证

普通执行失败、验证失败、重复 Unknown、无 Executor、Unknown 实际核对成功、checkpoint 回滚均有测试。新增 `unknown-recovered` golden，证明无 Execute 恢复。完整 L0/L3/L5 与 CRD server dry-run 通过后，仍需真实人审和后续 envtest/kill-recovery。
