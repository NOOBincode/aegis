# H2b preimage/SSA 设计

## 数据与执行

`ResourceSnapshot` 包含 UID、resourceVersion、完整对象 hash 与受限 payload；`DesiredState` 包含 SSA patchType、fieldManager=aegis、payload 与 hash。`status.operationEvidence` 以 operation 序号保存 before/desired/after。scale 的 payload 只允许 `spec.replicas`，hash 可以覆盖完整对象但不泄露原值。

`internal/rollback.ExecutionPlan` 关联原 operation、before、desired。`PlanExecutor` 提供 Plan/ExecutePlan/VerifyPlan/RollbackPlan；`internal/adapters/k8s` 实现，controller 仅依赖接口。生产 main 强制该接口，旧 fake 走兼容分支，含证据 CR 禁止降级。

## 写入与恢复

1. Plan 读取对象，生成 before/desired；全部操作证据先随 Executing status 和 journal 持久化。
2. ExecutePlan 先 dry-run 同一 SSA payload，再校验 UID/RV/对象哈希，最后 ApplyPatchType、Force=false 应用。漂移或其他 Apply owner 冲突不强行抢字段。
3. VerifyPlan 返回实际 after 和错误。desired 匹配才可 Committed；before 无漂移/冲突时可无写 RolledBack；其它未知/冲突状态保持 Unknown。
4. RollbackPlan 使用真实 before 而非 from_replicas，校验当前对象与期望后 SSA 回写，并返回回滚后的 after。部分失败保持人工处理。
5. 重复 Unknown 不重复 Execute；既有 journal 和 JournalRecorded 语义不变。replicas 拒绝小数、NaN/Inf 和溢出。

## envtest 与依赖

controller-runtime v0.25.2（Apache-2.0）匹配 Go 1.26/Kubernetes 0.37，不降级 client-go v0.37.1。`setup-envtest` 固定 v0.0.0-20250308055145-5fe7bb3edc86，官方 1.31.0 二进制，必要时按官方索引 SHA-512 sideload。`make test-envtest` 启动真实 etcd/apiserver，缺资产即失败，不用 fake 代替。

## 验证

单测覆盖 payload 约束、patch options、哈希与回滚；真实 envtest 覆盖 SSA owner/409/证据/恢复/漂移/敏感字段。最后运行全仓标准门禁和 server dry-run。真实进程 kill-recovery、H3 与完整 M3 另列。
