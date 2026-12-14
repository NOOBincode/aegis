# H1 实施清单

- [x] 为 controller 增加窄 journal port、受限事件构造和确定性 clock。
- [x] 按 Intent → status → OpTransition 顺序记录迁移，在 Executing 全部持久化后才调用 Executor。
- [x] 审批、操作 checkpoint、终态和回滚接入 journal；恢复不读 journal。
- [x] `cmd/controller` 增加 `--journal-path` / `AEGIS_JOURNAL_PATH` 与启用写时的 fail-closed 校验，正确关闭文件。
- [x] `deploy/controller` 增加单副本 RWO PVC、fsGroup、Recreate 和镜像版本同步。
- [x] 增加 R1/R2 golden、真实文件 journal 故障注入、敏感数据/损坏/关闭测试。
- [x] 增加 `make test-harness` 和 L3 证据路径，不宣称完整 L3/L4。
- [x] 更新 harness、controller、部署和 Agent 导航文档，只勾选实测完成项。

## 验证命令

```bash
make test-harness
go test -count=10 ./internal/controller ./internal/harness
make test-unit
make lint
make build
make test-eval
CGO_ENABLED=1 CC="$PWD/.cache/toolchain/bin/gcc" make test
git diff --check
scripts/check-secrets.sh --history
```

## 回滚点

新代码与 `830a80d` 分离，不重写已推送提交。保留用户未跟踪文档；不部署到故障 kind，不删除现有 CR、PVC 或集群资源。未获明确指令不提交、不推送。
