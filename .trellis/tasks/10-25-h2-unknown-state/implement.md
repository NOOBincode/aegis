# H2a 实施清单

- [x] CRD/Go/纯状态机增加 Unknown 与恢复动作。
- [x] Execute/Verify/无 Executor 的不确定结果统一进入 Unknown；普通错误不直接回滚。
- [x] Unknown 只 Verify 恢复，确认后 Committed，持续失败不误提交、不重复迁移日志。
- [x] 调整旧安全语义测试，新增失败/恢复用例和 unknown-recovered 金样本。
- [x] 同步 controller 0.1.3、文档与规范；不提前勾选 preimage/SSA/envtest。
- [x] 运行完整 Go/eval/race/lint/build、server dry-run 和密钥检查，复核 L2 边界。

验证命令沿用 `make test-harness`、`make test-unit`、`make lint`、`make build`、`make test-eval`、项目内 GCC 的 `make test`、`go test -count=10` 与 `kubectl apply --dry-run=server`。不提交、不推送、不改写既有 golden。
