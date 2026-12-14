# 最近邻六能力转换门

日期：2026-12-15

## 锁定与取证边界

| 项目 | 实际 commit | License | 状态 |
| --- | --- | --- | --- |
| openstatusHQ/stromboli | `57a8ec03890530ac15efb31dc2d26eca848c05f4` | MIT | 源码审查，未安装/运行 |
| mezmo/aura | `cb47bf6d870472e5b8b696341403358db5473ddf`（v0.3.0） | Apache-2.0 | 源码审查，未安装/运行 |

两个独立子智能体完成初查，主会话实际 clone、核对 origin/HEAD/tag/license/干净状态，并抽查关键动作、审批、恢复和等待源码。所有项目已加入 `eval/external/sources.lock.json`。

## 六能力矩阵

| 能力 | stromboli | AURA |
| --- | --- | --- |
| 类型化 K8s 动作 | **missing** | **missing** |
| resourceVersion／预期字段写前复核 | **partial** | **missing** |
| 控制器／字段所有权冲突拒绝 | **missing** | **missing** |
| 审批单次、TTL、幂等和崩溃恢复 | **partial** | **partial** |
| 验证窗口与外部 Oracle | **partial** | **partial** |
| SREGym 黑盒接入 | **missing** | **missing** |

`partial` 只表示存在明确源码证据的邻近能力，不表示满足 aegis 验收，也不表示已做运行验证。

## stromboli 证据

1. **动作仅支持 Fly Machines。** `proto/stromboli/v1/investigation.proto` 的 MachineAction 只含 restart/clone/cordon/uncordon/stop/start；`internal/action/action.go` 仅接受 KindFlyMachine。`docs/adr/0013-approved-fly-machine-actions.md` 明确 Kubernetes 需要另一套 connector 和 allow-list。
2. **有实时重读但不是对象前置条件。** `Service.Approve` 重新加载 catalog 并检查 app/machine 归属与 connector；没有 resourceVersion、UID、expected fields、配置 hash 或写前字段漂移比较。
3. **无 K8s ownership。** 没有 managedFields/fieldManager/ownerReferences/HPA/GitOps 冲突拒绝；catalog owners 是团队文本。
4. **TTL 与原子认领真实存在。** `ClaimAction` 用单条 SQL `WHERE status='proposed' AND expires_at > now()` 保证一个赢家。审批 RPC 和外部 Fly 写没有幂等键。
5. **重启恢复只是失败标记。** `FailRunningActions` 把 running 全改为 failed 并提示人工检查机器；没有逐操作进度、Unknown 或实际状态对账。
6. **验证只有 60 秒 started 等待。** 没有动作绑定 SLO/稳定窗口或外部 Oracle；模型填写的 verify 文本不是自动验证器。
7. **无 SREGym。** 锁定源码无 SREGym driver、K8s 环境或提交协议。

## AURA 证据

1. **工具是通用 MCP 转发。** `McpToolAdaptor` 接受通用 Value，Kubernetes 由外部 MCP server 和 YAML 字符串提供；AURA 没有类型化 K8s ActionProposal/Runtime。
2. **审批绑定调用参数，不绑定 live object。** MCP 执行没有写前重读、resourceVersion/UID/expected fields 条件更新。
3. **无字段所有权。** 没有 SSA/fieldManager/managedFields/controller owner 拒绝路径。
4. **审批单次与 TTL 有实现。** 文件 `create_new` 和 Redis Lua 提供单赢家认领，记录 expires_at，并有持久化审批测试。
5. **端到端恢复未完成。** park rehydrate 入口注释明确等待 P45 resume endpoint，生产路由尚未接通；executed tombstone 防重复调用但不能判断副作用是否已发生，也无外部状态对账。
6. **wait_for 是有界通用工具。** 默认 120 秒、硬上限 300 秒，支持 matches/not_matches/quiet_for；由模型自行选择，不是动作后的强制验证，超时不自动判事故未恢复。
7. **无 SREGym 注册或 driver。** 通用 OpenAI 兼容 HTTP 接口不等于 SREGym 黑盒 agent 协议。

## 转换门裁决

**最近邻子门：不触发 `extend_existing`，继续保留 aegis 差异实现。**

可复用/借鉴：

- stromboli 的确定性 brief、原子认领、TTL 和动作审计；
- AURA 的角色工具隔离、审批持久化和有界等待原语。

仍需 aegis 自研或验证的核心：类型化 K8s 动作、写前 live-state 复核、字段所有权冲突、Unknown/实际状态恢复、动作绑定外部 Oracle，以及 SREGym 黑盒适配。将两者之一扩成完整底座需要新增多个核心子系统，不是低成本薄适配。

本裁决只完成最近邻转换门，不代表 M0 的 RCAEval、成本、SREGym 降级或最终 continue 裁决已完成。
