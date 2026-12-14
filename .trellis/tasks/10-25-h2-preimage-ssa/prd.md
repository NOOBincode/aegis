# H2 preimage 与 SSA

## Goal

以真实 before/desired/after 证据和 SSA 执行 scale，使用 envtest 验证字段所有权、冲突和安全恢复，不能再用 merge patch 或客户端提供的 from_replicas 代替事实。

## Requirements

- `status.operationEvidence` 保存受限 before/desired/after；payload 对 scale 仅允许 `spec.replicas`，不得保存 env、Secret 或原始 args/intent/note。
- 生产执行使用 `fieldManager=aegis`、`Force=false`、ApplyPatchType，先 dry-run，再核对 UID/RV/对象哈希后应用。
- 生产写路径必须有 PlanExecutor；含证据的 CR 不得退回 merge patch。旧 fake 仅作测试兼容。
- before/desired 在目标写前持久化，after 在核对后持久化。回滚使用真实 before，回写后记录实际 after。
- desired 匹配才能 Committed；before 无漂移/冲突时可无写 RolledBack；其他 Apply owner、UID/RV 漂移或未知错误保持 Unknown。
- envtest 使用 controller-runtime v0.25.2 和官方 1.31.0 二进制；缺二进制或真实断言失败必须返回非零。
- 完整 L4 kill-recovery、H3 Stop/心跳和 M3 后续不在本步宣称完成。

## Acceptance Criteria

- [x] 受限证据契约、SSA 执行和真实 preimage 回滚通过单测。
- [x] envtest 验证 SSA owner、409 冲突、before/desired/after、回滚、Unknown 恢复和漂移。
- [x] `make test-envtest` 可运行并接入 `test-integration`，证据保存在 `.cache/test-matrix/L1/`。
- [x] 全仓 lint/build/unit/eval/race、CRD server dry-run 和密钥检查通过。
- [x] controller 镜像/文档同步，L2 改动标明真实人审要求。
