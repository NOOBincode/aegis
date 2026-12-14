# H2 Unknown 状态与防误提交

## Goal

当执行或验证结果无法确认时，ChangeRequest 必须进入 Unknown，不能误写 Committed，也不能把普通错误当作自动回滚依据。只有实际集群状态确认符合期望后才能无写恢复。

## Requirements

- CRD 与 Go 状态契约以 additive 方式增加 Unknown，不做离线迁移。
- Execute/Verify 失败、在途结果无法核对或 Executor 未接线时进入/保持 Unknown；错误可见且脱敏。
- Unknown 只通过实际状态 Verify 恢复，确认后 Committed，禁止再次 Execute；持续失败保持 Unknown。
- 已确认执行的 checkpoint 日志失败仍走 H1 逆序回滚；不得把该已知路径改成盲悬挂。
- 重复 Unknown 核对不重复追加同一 OpTransition；终态补记继续按 JournalRecorded 去重。
- 增加 Unknown 恢复金样本；既有 golden 不静默重写。
- 本步不包含 preimage/SSA/envtest，不宣称 Unknown 的自动回滚出口或完整 H2 已完成。

## Acceptance Criteria

- [x] CRD enum、Go 状态机和 controller 均支持 Unknown，且不是终态。
- [x] 普通执行/验证失败进入 Unknown，不调用回滚，不写 Committed。
- [x] Unknown 经实际 Verify 可恢复 Committed，且不再次 Execute；持续失败保持 Unknown。
- [x] 新 golden、重复测试、全仓 lint/build/unit/eval/race 与 server dry-run 通过。
- [x] 文档明确 preimage/SSA/envtest 和真实 kill-recovery 仍未完成，L2 改动留待真实人审。
