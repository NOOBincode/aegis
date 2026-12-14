# H2 真实进程 kill-recovery

## Goal

以真实 controller 进程在 dry-run 后、apply 后和 verify 中终止恢复，验证三分支和测试资源零污染

## Requirements

- 终止并重启真实编译的 controller 进程，覆盖 dry-run 成功后、apply 成功后和 verify 进行中三个边界；不能只调用 `Reconcile` 或 fake Executor 冒充。
- 使用真实 apiserver 和有效 TLS/认证。故障注入只存在于测试代理/进程编排，不给生产执行器增加测试后门，不关闭证书校验。
- dry-run 后未写目标时不得重复执行；apply 已生效时只能核对后 Committed，不能重复 apply；恢复期间出现第三方漂移必须 Unknown，不能覆盖或盲回滚。
- 断言跨重启只有目标操作预期的一次真实 apply，before/desired/after、journal 与最终状态可解释；不依赖 `from_replicas`。
- 验证 R2 审批对象、CR finalizer 和持久 journal 的恢复边界。清理仅针对测试创建的对象，不强摘 finalizer，不修改或删除现有 kind 资源。
- 在隔离的完整 Kubernetes 环境验证测试 namespace、CR、ApprovalDecision、finalizer 和 PVC 零残留；envtest 缺少 namespace controller 时不得把 namespace 清理写成已通过。
- 缺二进制、隔离集群或真实断言失败必须返回非零。测试不调用真实模型，不写入任何真实凭据。

## Acceptance Criteria

- [ ] 三个真实进程 SIGKILL/重启场景通过，并证明无重复副作用、无伪造 Committed。
- [ ] 漂移恢复保持 Unknown，before/desired/after 和 journal 审计可解释。
- [ ] R2 ApprovalDecision 与 finalizer 路径至少覆盖一次真实进程恢复。
- [ ] 隔离完整集群内测试 namespace/CR/ApprovalDecision/finalizer/PVC 清理断言通过。
- [ ] `make test-kill-recovery` 提供可重复入口，证据保存在 `.cache/test-matrix/L4/`，标准 Go 门禁通过。
- [ ] 文档区分进程恢复、完整 L4、H3 与 M3；本任务不自动提交或推送。
