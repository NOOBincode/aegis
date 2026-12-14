# M0 本机环境审计

日期：2026-12-15（Asia/Shanghai）

## 结论

当前主机不满足实施方案执行 SREGym 活集群部分的默认资源前提，现有 kind 也不是健康、可重复的外部基线环境。本轮不得把 SREGym 标为可运行或通过，不得绕过 inotify、版本钉死、集群健康或模型配置检查。

建议优先执行 RCAEval 离线基线与现有无模型 Fake Harness；SREGym 活集群轨道保留为未完成门。最终 M0 继续/降级/转二次开发裁决仍需官方文档核对和 RCAEval 实测，不能仅凭本文件宣告整个 M0 完成。

## 主机事实

| 项目 | 实测 | 判定 |
| --- | --- | --- |
| CPU | `nproc`=6；Docker NCPU=6 | 低于实施方案 SREGym 默认 8 vCPU |
| 内存 | 总容量约 13 GiB；审计时 available 约 7.5 GiB；Docker MemTotal=14659194880 bytes | 低于实施方案默认 16 GB，且现有负载已占用内存 |
| 磁盘 | `/home/user/aegis` 所在文件系统可用约 910 GB | 满足离线数据缓存空间要求 |
| inotify | `fs.inotify.max_user_instances=128`；`max_user_watches=524288` | instances 低于现有 `scripts/lib/common.sh` 默认 512，隔离 kind 前置检查会失败 |
| Go | go1.26.8 linux/amd64 | 与 go.work 方向一致 |
| Python / uv | Python 3.14.6；uv 0.12.19 | 外部项目是否支持 3.14 必须单独核实；必要时用 uv 选择项目声明的 Python，不能假设兼容 |
| Docker | client/server 29.1.3 | 服务可访问 |
| kind | v0.24.0 | 与 deploy/versions.md 一致 |
| Helm | v3.22.0 | 与 deploy/versions.md 一致 |
| kubectl | client v1.37.1；当前 apiserver v1.31.0 | 与 deploy/versions.md 所述 client v1.31.0 漂移，且超出 ±1 minor skew；基线前必须修正使用路径 |
| Node.js / npm | Node v22.23.2；npm 10.9.8 | 仅记录，不作为 M0 通过依据 |

## 当前 kind 事实

- context：`kind-aegis`；`kind get clusters` 返回 `aegis`。
- 三个节点均为 Ready，apiserver v1.31.0。
- `kagent` namespace 中 `gatekeeper-approval-...` 和 `kagent-controller-...` 为 CrashLoopBackOff。
- 其余若干 Pod Ready 不能抵消上述控制面异常；该集群不满足 M0 健康基线要求。
- 集群已有用户负载和 aegis 控制面，不将其作为 SREGym 或故障注入的干净环境。
- 本次只执行读取命令，未重启、删除、修复或写入任何集群资源。

## 可复用本地证据

- 根 `make test-unit`、`make build`、`make lint` 在 2026-12-15 提交前通过。
- `make test-harness` 通过，覆盖现有 journal/controller fake 与金样本。
- `make test-envtest` 通过，覆盖 SSA、字段所有权和 Unknown 恢复。
- `bash scripts/test-process-recovery.sh` 通过 dry-run、apply-r2、verify-drift 三种真实进程 SIGKILL 场景；这只是阶段 A，不等于完整 L4。
- `make test-eval` 的 26 个标准库测试通过；现有 runner 仍只有一个 OOM kind 场景，不能替代 RCAEval/SREGym。
- `make test` 的 race 未运行：本机 CGO_ENABLED=0 且无 gcc/cc/clang。不得把非 race 单测写成 race 通过。

## 执行的只读命令

```bash
nproc
free -h
df -h /home/user/aegis
docker info --format '{{.ServerVersion}} {{.NCPU}} {{.MemTotal}}'
sysctl fs.inotify.max_user_instances fs.inotify.max_user_watches
go version
python3 --version
uv --version
docker version --format '{{.Server.Version}}'
kubectl version --client
helm version --short
kind version
node --version
npm --version
kubectl config current-context
kind get clusters
kubectl get nodes -o wide
kubectl -n kagent get pods -o wide
```

## 禁止事项

- 不通过降低资源阈值、跳过 preflight、切换未锁定版本或删除既有资源制造“可运行”。
- 不把 Pod Ready、进程退出码 0、空输出或 Mock 结果当作外部 Oracle 通过。
- 不在缺少模型、数据、依赖或许可时生成虚构 baseline 数字。
- 不让失败运行自动切换模型、题目、数据集、集群或评分口径。
- 不把 RCAEval 离线结果推断为 SREGym 活集群或真实修复能力。
