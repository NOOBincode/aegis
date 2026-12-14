# H2 真实进程 kill-recovery 设计

## 边界与真实依赖

测试构建当前 `cmd/controller` 二进制，在临时目录写入仅限测试的 kubeconfig 和 journal，启动独立进程并只 kill 本次记录的 PID。不得使用 `pkill`，不得触碰现有 `aegis-controller`。先以本地 envtest 的 etcd/apiserver 验证确定性进程边界；完整资源清理由隔离 kind 验证，不能混为一级证据。

复用已钉死的 envtest 版本和测试 CA。生产二进制及 Go 测试不引入新依赖或 `InsecureSkipVerify`。

## 确定性故障点

在测试进程与 apiserver 之间放置本地 TLS 反向代理。代理信任真实 apiserver CA，controller 仅信任测试代理 CA；客户端认证保持有效。代理在请求已到达真实 apiserver、响应尚未交给 controller 的边界等待：

1. dry-run PATCH 成功后暂停；kill 后 Deployment 必须保持 before，恢复不得再 apply。
2. 实际 apply PATCH 成功后暂停；kill 后 Deployment 已为 desired，恢复只能 Verify 并 Committed。
3. apply 响应已交付后的目标 GET 核对期间暂停；kill 后可注入第三方漂移，恢复必须 Unknown 且不写目标。

代理同步计数 dry-run/apply/verify，等待均有 deadline，进程退出时释放阻塞请求。测试记录不含 Authorization、证书私钥或原始敏感 payload。代理属于测试代码，不是生产执行路径的开关。

## 状态与清理

每场景使用唯一 namespace、Deployment、CR 和 journal。重启沿用同一 CR、审批对象与 journal；验证 operationEvidence、执行次数和状态，不读 journal 决定恢复。至少一个场景使用 R2 ApprovalDecision，并验证 CR finalizer 的正常清理。

完整 L4 在脚本创建的独立 kind 中运行，不部署到既有故障 kind。仅在该隔离环境创建 CRD、测试 RBAC/controller、namespace 和 RWO PVC；按名称/UID 删除测试对象并等待 Kubernetes 正常 finalizer 与 namespace controller 清理。禁止手工强摘 finalizer。脚本 trap 只删除自己创建的临时进程和隔离集群。

## 验证与失败语义

- 缺进程二进制、apiserver、kind 或断言超时均为失败，不 skip 为成功。
- 进程退出码、状态序列、apply 次数和清理结果写入 `.cache/test-matrix/L4/`。
- envtest 进程恢复通过不自动等于完整 L4；只有隔离完整集群的零污染断言也通过才更新 L4 状态。
- H3 actor/Stop/heartbeat、多副本 leader election 和 M3 场景扩充不在本任务完成项内。
