# H2b 实施清单

- [x] API/CRD 增加受限 snapshot、desired 和 operationEvidence；rollback 增加 ExecutionPlan。
- [x] ScaleExecutor 实现真实 SSA Plan/Execute/Verify/Rollback、ownership 与受限快照。
- [x] controller 先持久化计划再执行/恢复，回滚使用真实 before；生产强制 PlanExecutor。
- [x] 准备官方 envtest 二进制，编写真实 SSA/冲突/恢复/漂移/脱敏 integration 测试。
- [x] 增加 `make test-envtest` 并接入 `test-integration`，保存 L1 证据。
- [x] 同步 controller 0.1.4、版本与可靠性文档；全仓门禁和 AI 复核通过，真实 L2 人审仍待进行。

不得自动提交/推送，不得把 fake 测试或 server dry-run 写成 envtest/L4 通过。
