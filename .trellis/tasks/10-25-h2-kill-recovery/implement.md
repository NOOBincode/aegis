# H2 真实进程 kill-recovery 实施清单

- [x] 核对 controller 进程入口、finalizer、审批和配置契约，形成可执行测试装配。
- [ ] 实现 TLS 故障代理和真实二进制三阶段 SIGKILL/重启 integration 测试。
- [ ] 覆盖 R2、finalizer、持久 journal、漂移 Unknown 和无重复 apply。
- [ ] 实现隔离 kind 的 PVC/namespace/CR/ApprovalDecision 零污染验证与安全清理。
- [ ] 增加 `make test-kill-recovery` 和 L4 证据，运行标准门禁。
- [ ] 同步 harness/controller/测试矩阵文档，只勾选真实通过项。

## 验证命令

```bash
make test-envtest
make test-kill-recovery
go test -count=10 ./internal/controller ./internal/adapters/k8s ./internal/harness ./cmd/controller
make lint
make test-unit
make build
CGO_ENABLED=1 CC="$PWD/.cache/toolchain/bin/gcc" make test
scripts/check-secrets.sh --history
```

## 回滚点

保留已推送提交和用户未跟踪文档。不修改宿主 sysctl、不使用 sudo、不停止既有 controller、不清理现有 namespace/PVC/CR，不在生产代码加入测试故障钩子。未获明确指令不提交或推送。
