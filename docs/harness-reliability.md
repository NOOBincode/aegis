# aegis-harness：意图日志与操作状态机（项目适配版）

> 状态：**H1、H2a Unknown 与 H2b preimage/SSA 已实现**；真实进程 kill-recovery 与 H3 仍有未闭环项。ApprovalDecision 单写者与 L2 安全代码仍须真实人审，不宣称完整 M2/M3 验收。
> 来源：用户提供的《aegis-harness：意图日志与操作状态机 补充设计文档》v1.0（2026-09-17，参考 unreal-agent 思想）。
> 本文不是对来源文档的逐字复刻，而是**按 aegis 当前代码事实修正后的可执行版本**；冲突处以本文与代码为准，并保留差异说明。
> 关联：I6（可回放）、I10（失效自明）、主线 §4.2.5、`docs/test-matrix` skill；实现排期见 H1–H3，不阻塞当前 M2。

## 1. 当前事实（2026-10-25）

| 组件 | 现状 | 与 harness 的差距 |
| --- | --- | --- |
| ChangeRequest CRD | `spec` 保存意图/操作/幂等键；`status.state` 与受限 `operationEvidence` 由 controller 写；Unknown 已加入 enum | 证据覆盖 scale；其他写工具尚未实现 preimage 计划 |
| gatekeeper | MCP `request_change`、策略、审批 HTTP、mTLS；审批服务只创建 ApprovalDecision | 单写者已于 2026-10-25 落地；其余 H2/H3 可靠性项仍待补 |
| controller | client-go informer + 单 worker；`--enable-writes` 才执行；已接 append/fsync journal 与 PlanExecutor | 无 per-cluster actor、无 leader election；真实 kill-recovery 未验收 |
| ScaleExecutor | 读取 before/desired → dry-run → preimage 核对 → SSA apply → verify/受限 rollback | 仅支持 scale；真实进程中断与并发写冲突仍需故障验证 |
| 审批 | 独立不可变 ApprovalDecision，gatekeeper-approval 只创建决定 | 已于 2026-10-25 落地；不再直接写 ChangeRequest status |
| 恢复 | `Executing/Verifying/Unknown` 只 Verify；desired 确认才 Committed，before 无漂移可无写回滚 | 真实 kill-recovery 未验收；漂移/冲突保持 Unknown |
| 测试 | L0/L5 可运行；H1 fake 故障注入与 L3 金样本骨架已接；本地 envtest 验证 SSA/所有权/恢复 | fake-LLM 契约、L4 kill-recovery 和完整 golden 门禁未实现 |

**结论**：scale 执行链已有真实 preimage、字段所有权和恢复证据，H1 已补持久化审计和 fake 故障验证，H2a/H2b 已阻止未知结果被误提交或直接盲回滚。仍不能视为完整 harness 可靠性闭环，不能用这些结果替代 H3、真实 kill-recovery 或完整集群验收。

## 2. 按项目事实修正的六个不变量

| # | 修正后的不变量 | 与来源文档的差异 |
| --- | --- | --- |
| H-I1 | **CRD `spec`（持久意图）+ `status`（相位/结果）是恢复唯一权威；journal 只追加、只用于审计/金样本，恢复流程不得读 journal** | 来源 §4.3 写“重放意图日志”，与 H-I1 自相矛盾；此处明确裁决 |
| H-I2 | 副作用前先持久化：CRD status 迁到 `Executing` + journal 追加并 fsync；任一失败 → 不执行 | 保留，但 journal 不做恢复权威 |
| H-I3 | 写操作契约以**声明式期望态**为主：SSA `fieldManager=aegis`、`force=false`；命令式操作白名单 + 预镜像 + 幂等键 | scale 已迁移到 SSA；其他写工具尚未实现 preimage 计划 |
| H-I4 | 无法确认结果 → `Unknown`，绝不假装成功、不自动重放 | Unknown 已实现；无真实 preimage 时不伪造回滚依据 |
| H-I5 | 写串行（全局 1 个 in-flight）；读有界并行；429 尊重 Retry-After；单次输出截断 | 保留；controller 当前单 worker/单副本，但无 leader election |
| H-I6 | 恢复 = **读取 CRD spec/status + 对账实际集群**；不是读 journal 纯重放 | 修正来源 §4.3 的表述 |

## 3. 单权威源：不要双写 status

旧实现曾由 `gatekeeper.ApprovalServer` 与 `controller.Reconciler` 双写 status，存在 resourceVersion 冲突和覆盖窗口；该问题已修复。当前审批服务只创建不可变决定，controller 是 ChangeRequest `status` 的唯一 writer。

**已实现（2026-10-25）**：

1. `controller` 是 ChangeRequest `status` 的唯一 writer，RBAC 同时禁止 gatekeeper 写 status。
2. gatekeeper 审批端点只创建不可变 `ApprovalDecision`，字段：
   ```yaml
   kind: ApprovalDecision
   spec:
     changeRequestRef: {namespace, name, uid}
     approver: alice
     decision: Approved|Denied
     channel: cli|webhook
     decidedAt: ...
     evidenceHash: sha256:...
   ```
3. controller 消费 ApprovalDecision，写 `status.approval` 并推进状态机。
4. 审批 API 保持**只读校验**，不写 status；否则 H-I1 不成立。

> 这是对现有 `internal/gatekeeper/approval_server.go` 的明确修正项，不是可选优化。

## 4. 状态机映射

来源图的相位映射到当前 CRD：

| harness 相位 | 当前 `ChangeRequestState` | 说明 |
| --- | --- | --- |
| `DryRun` | `DryRunning` | 需先落盘 dry-run hash/preimage |
| `GateCheck` | `Pending`/`AwaitingApproval` | gatekeeper 已裁决；不要把“判定”和“执行”混在一个相位 |
| `AwaitingApproval` | `AwaitingApproval` | 只由 controller 依据 ApprovalDecision 写 |
| `Applying` | `Executing` | 执行前 status 先落盘 |
| `Verifying` | `Verifying` | 读回 observedGeneration/spec |
| `Recorded` | `Committed` | `after` 必须读回并持久化 |
| `Rejected` | `Rejected` | R3/策略拒绝不落执行 |
| `RollingBack` / `RolledBack` | `RolledBack` / `PartiallyRolledBack` | 回滚也是同一状态机的操作 |
| `Unknown` | `Unknown`（H2a 已实现） | 非终态；需对账确认，不得假成功或盲回滚 |
| `StopHard`/`StopWhenIdle` | `Aborted` 条件 | 需补 in-flight 等待语义 |

**Unknown 已进入/保持条件**（CRD enum + controller transition + tests 已实现）：

- apply 超时/API 不可达/watch 未确认；
- 执行结果无法与期望态对齐；
- 字段所有权冲突且无法安全判定。

离开条件仅两种：对账确认期望态 → `Committed`；真实 preimage/after 支持的安全回滚 → `RolledBack`/`PartiallyRolledBack`，并记录证据。H2a 已实现期望态的无写恢复；H2b 增加真实 preimage 和受限回滚，不能用通用错误或伪造 before 代替。实际状态与 before 一致时无需逆操作；漂移或冲突保持 Unknown。

## 5. 预镜像与声明式执行

`ChangeOperation` 保持 `tool/args/risk/authority/inverse` 契约，scale 证据写入 `status.operationEvidence`：

```yaml
operationEvidence:
  - operation: 1
    before:
      uid: "..."
      resourceVersion: "12345"
      objectHash: sha256:...
      payload: {spec: {replicas: 1}}
    desired:
      patchType: application/apply-patch+yaml
      fieldManager: aegis
      objectHash: sha256:...
      payload: {spec: {replicas: 2}}
    after:
      uid: "..."
      resourceVersion: "..."
      objectHash: sha256:...
      payload: {spec: {replicas: 2}}
```

纪律：

- before/desired 随 Executing status 在 apply 前落盘；after 在实际核对后随下一状态落盘；
- scale 证据 payload 只允许 `spec.replicas`，不得保存 env、Secret 或原始 args/intent/note；
- SSA 固定 `fieldManager=aegis`，`force=false`；Verify 重算完整期望 manifest 的 hash 并遍历全部 Apply owner，成功必须有非空实际 after；冲突 → `Unknown` + 人审/冲突分支，不偷偷抢字段；
- 回滚从真实 before 恢复 replicas，guard 要求已核对的 after 与完整 desired，仍走同一状态机，不绕过 journal/审批；
- 多操作仅全部 before 可无写 RolledBack，仅全部 desired 可 Committed，混合态保持 Unknown；evidence hash 不是签名，status 单写者与 RBAC 仍是信任边界；
- 无法期望态化的 delete/restart 等，白名单 + 预镜像 + 默认 R2；当前未实现这些写工具；
- ScaleExecutor 已迁移为 SSA；`make test-envtest` 验证 field management、409 冲突和恢复（fake clientset 不足以验证 SSA）。

## 6. 意图日志（journal）

### 6.1 角色

- **只追加**、每行一个事件、带校验和；
- H1 使用 controller 的 RWO PVC 文件 `/var/lib/aegis/journal.jsonl`，不是 emptyDir；单副本 + `Recreate` 防止并发写同一文件；备份/轮转仍是后续生产加固项；
- 仅用于审计、金样本回放、故障取证；**恢复不读它**。

### 6.2 事件

保留来源的六类：`Input / Intent / Approval / OpTransition / Checkpoint / Result`（结果事件建议显式，不用“隐式结束”）。Intent 是尚未完成的迁移意图，OpTransition 只在 status 持久化后记录；两者不能混写为已发生事实。

每行最小字段：

```json
{"v":1,"seq":42,"type":"OpTransition","ts":"...","cr":"kagent/cr-...","requestID":"sha256:...","from":"Executing","to":"Unknown","reason":"watch timeout","checksum":"sha256:..."}
```

- `seq` 单调；`checksum` 覆盖上一行 checksum（hash chain）；
- H1 的 `requestID` 为 idempotencyKey 的 SHA-256，不写原始 key；目标对象 `aegis.dev/request-id` 注解与 preimage 的关联留待 H2；
- 入日志前必须过 `internal/sanitize`/`internal/redact`，只保留固定摘要并做 Unicode 限长，禁止 Secret、原始 args/intent/note 或上游错误全文；
- fsync 失败 → 视为事件未持久化，**不执行目标写**；操作后 checkpoint 失败走逆序回滚，回滚意图未持久化则阻止逆操作并转人工。
- 终态 Result 写入成功后，以 `status.conditions[type=JournalRecorded]` 标记对应的 generation/state；缺失时重试补记，已存在则不重复写。该条件只用于去重，恢复决策仍不读 journal。

### 6.3 journal 与恢复

恢复流程固定为：

```text
读取 CRD spec + status
  → 读取 ApprovalDecision（如有）
  → 读取实际集群/目标对象（ownership + field manager）
  → 三分支：未生效→受限重试；半途→按 before 回滚；被他人改→Unknown/冲突升 R2
```

即“重放意图”应理解为**重读持久意图（CRD spec）**，不是回放 journal。来源 §4.3 的“重放日志”表述在本文作废。

## 7. 有界、心跳与 Stop

- 写：controller 全局单 in-flight；多副本前必须 leader election；
- 读：诊断工具可有界并行；模型在飞请求限制只约束写路径决策；
- API 429：按 `Retry-After` 退避，不把 429 当成功；
- 长 reconcile：heartbeat/条件时间戳；看门狗探活；
- `StopHard`：取消 pending，等待 in-flight 到终态（或 Unknown），再退出；
- `StopWhenIdle`：对账完成才退出；
- 当前 controller 无 probe/leader election，H2 必须补。

## 8. 与现有测试矩阵的关系

| 测试级别 | harness 验收 |
| --- | --- |
| L0 单测 | fake clientset + fake watch 注入 NotFound/Conflict/Timeout/429；断言失败后不推进 |
| L1 集成 | **envtest**（真 apiserver、真 SSA、真 watch）；fake clientset 不用于字段所有权断言 |
| L2 E2E | 完整 ChangeRequest 状态序列 + ApprovalDecision + DecisionRecord/audit 对账 |
| L3 回放/金样本 | journal==执行 + **规范化后字节一致**；golden 目录见 §9 |
| L4 故障注入 | kill -9 controller（dry-run 后/apply 后/verify 中）、断 apiserver、重启；零污染 + 三分支 |
| L5 | race + 性能；SSA 序列化稳定（map 键序） |
| L6 | 真模型只触发 request_change；审计完整 |
| L7 | 审批绕过/重放/自定 ownership 冲突/Unknown 诱导 |

**L3 的“字节一致”定义**：对事件做规范化（固定时间戳/随机 ID 为占位符、JSON 键排序、去掉调试验证字段）后，journal 与期望状态序列的 canonical bytes 必须一致；原始含动态 ID 的输出不能直接比较。

**L4 零污染定义**：测试 namespace/CR/finalizer/审批对象/PVC 临时文件全部清理；重复 idempotencyKey 不产生第二个副作用；Unknown 不被写成 Committed。

## 9. 金样本目录（H1 已落地，后续扩展）

```text
testdata/harness/
  r1-committed/
    journal.jsonl
    expected.json
  r2-approved/
    journal.jsonl
    expected.json
  r2-denied/
    journal.jsonl
    expected.json
  unknown-recovered/
    journal.jsonl
    expected.json
```

- 内容必须含 `v/seq/checksum` 链；`unknown-recovered` 证明 Unknown 只经实际 Verify 无写恢复；真实 unknown-timeout/kill-recovery 仍待后续场景；
- `expected.json` 当前固定 `final_state`、`transitions`、`executions`；preimage/after 和真实对象 hash 由 H2 加入，不用 fake 对象 hash 冒充真实集群证据；
- 更新 golden 必须在 PR 说明“行为变化”并经 reviewer 确认，不能测试失败就静默重生成。

## 10. 里程碑（不阻塞 M2）

| 阶段 | 内容 | 退出标准 |
| --- | --- | --- |
| H1 | journal + checksum + fake 故障注入；不改恢复权威 | fake 下 journal==演进；L3 骨架可跑 |
| H2 | Unknown 状态 + preimage + SSA + envtest + kill-recovery | L1 envtest、L4 三分支、零污染 |
| H3 | ApprovalDecision 单写者 + controller actor + Stop/心跳 | 审批→执行全链路单一 status writer |

**当前状态（2026-10-25）**：H1 已完成；H2a 已实现 Unknown 及其实际核对恢复。Execute/Verify 失败、在途无法核对或 Executor 未接线会进入/保持 Unknown，普通错误不再直接回滚；Unknown 仅在全部期望态确认后 Committed，恢复不再次 Execute。`unknown-recovered` 已加入 `make test-harness`。H2b 已实现受限 preimage/desired/after、scale SSA 与真实 preimage 回滚，`make test-envtest` 验证所有权冲突、证据和恢复。H3 的 ApprovalDecision 单写者已落地，actor/Stop/心跳仍未实现。完整 L3/L4、真实 kill-recovery 和 M3 全量验收仍未完成，安全代码仍须真实逐行人审。

## 11. 决策与后续开放项

1. **单写者迁移（已决定并实现）**：采用 ApprovalDecision 新 CRD，保持审批/执行进程边界。
2. **journal 存储（H1 已决定并实现）**：现有单副本 Deployment + RWO PVC 文件 journal，`Recreate` 防止双写；不启用 emptyDir，不引入第二套 audit sink。备份/轮转仍未实现，不能静默删除历史文件。
3. **CRD 迁移（H2b 已落地 scale 证据）**：Unknown 与 `status.operationEvidence` 均为 additive 字段；scale 的 before/desired/after 已读写，requestID 注解与 preimage 的关联仍待补，不做离线数据重写。
4. **envtest 可用性（H2b 已决定并实现）**：固定 controller-runtime v0.25.2、setup-envtest 版本与官方 1.31.0 二进制；`make test-envtest` 缺资产或断言失败即非零退出。H1 fake 与 H2a golden 不替代真 apiserver 的字段所有权验证。
5. **多副本（当前约束）**：保持 replicas=1 和 Recreate；扩容前必须实现 leader election，不以占位配置冒充单写者保证。

## 12. 与当前流程的同步

- 本文纳入 `docs/README.md` 档案层；
- `aegis-test-matrix` Skill 的 L3/L4 以本文为 oracle；
- Trellis 任务 `10-21-harness-reliability` 跟踪 H1–H3；
- PR 模板的 I6/I10 检查项引用本文，并按 H1/H2/H3 实际完成状态填写，不把局部骨架称为全矩阵通过；
- 后续实现必须先回答本节相关开放项，不能边写边定。

## 修订历史

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-10-21 | v0.1 | 基于用户提供的 harness 设计，按当前 gatekeeper/controller/CRD 事实修正；标记 H1–H3 未实现 |
| 2026-10-25 | v0.2 | 落地 H1 controller journal、单副本 PVC、fake 故障注入与 R1/R2 金样本；明确恢复权威和 H2/H3 剩余边界 |
| 2026-10-25 | v0.3 | 增加 Unknown 与实际核对无写恢复；普通执行/验证失败不再直接盲回滚；preimage/SSA 留待后续 |
| 2026-10-25 | v0.4 | 落地 scale 的受限 preimage/desired/after、SSA、真实 preimage 回滚与本地 envtest；controller 镜像 0.1.4；真实进程 kill-recovery 和 H3 另列 |
