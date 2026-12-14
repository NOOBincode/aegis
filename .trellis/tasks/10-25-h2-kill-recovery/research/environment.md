# H2c 环境核验（2026-10-26）

## 本机事实

- `fs.inotify.max_user_instances=128`，低于 `scripts/lib/common.sh` 的默认门槛 512。
- `fs.inotify.max_user_watches=524288`，高于默认门槛 262144。
- kind 为 v0.24.0，Docker server 为 29.1.3；未使用 sudo 或修改 sysctl。
- 当前 `kind-aegis` apiserver 可访问，H2b CRD/controller manifest server dry-run 和 `make test-integration` 通过。
- 现有集群仍有 gatekeeper-approval、kagent-controller、metrics-server、部分 kube-proxy/CoreDNS/observability 组件 CrashLoop，不能据此宣称集群健康或完整 E2E 通过。

## 对 H2c 的约束

标准隔离集群入口是 `AEGIS_CLUSTER_NAME=<测试专用名> bash scripts/env-up.sh --cluster-only`，它在创建前调用 `require_host_inotify`。当前 128 会使前置检查失败；不得通过调低阈值、手工绕过脚本或改变宿主配置来伪装通过。

现有 kind 已运行 aegis-controller 和其他用户资源，不作为 kill/recovery 故障注入目标。阶段 A 只在本地 envtest 中创建独立 apiserver 和测试进程；它不证明完整 namespace controller/PVC 的清理。

## 未完成验收

完整 L4 的隔离 kind、RWO PVC 与 namespace 零污染断言，需要满足宿主前置条件或使用符合项目标准的干净 CI runner。在此之前只记录阶段 A 的真实进程恢复证据，不把 `make test-kill-recovery` 或完整 L4 标为通过。
