# contracts — AIOps 跨语言契约

本目录是 EvidenceRef、Diagnosis、ActionProposal 和 IncidentEvent 的语言中立事实源，供后续 Go、Python 和 TypeScript 消费者共同使用。当前只有契约、合成样例与验证测试，不包含 Evidence Store、Incident FSM、HTTP 服务或写执行实现。

## 契约清单

| 文件 | 职责 | 首版边界 |
| --- | --- | --- |
| `evidence.schema.json` | 可重放查询、时间窗、资源、原文 hash、摘要和脱敏元数据 | `raw_uri` 仅 file URI；遥测固定为不可信；query 任意嵌套层级禁止自由命令字段 |
| `diagnosis.schema.json` | 假设、支撑/反证、未知项、证据覆盖和模型版本 | diagnosed 必须有证据假设；inconclusive 不得选择确定根因 |
| `action_proposal.schema.json` | 提交给 Harness 检查的类型化动作提案 | 仅 `deployment.rollout_undo`；强制单次限时人工审批；不声明自动补偿 |
| `incident_event.schema.json` | 事故时间线、回放和 SSE 的服务端事件 envelope | event_id/seq/version 由未来 writer 分配，客户端无权生成权威事件 |

所有对象使用 JSON Schema 2020-12，实例携带 `schema_version: v1`。协议对象默认拒绝未知字段；`query`、`expected_fields` 和事件 `payload` 是明确保留的开放键值位置，消费者仍须按具体工具、动作或事件类型做二次校验。

## 验证

```bash
go test ./contracts
```

根 module 的 `go test ./...` 和 `make test-unit` 会包含同一测试。测试使用 `go.mod` 中已有的 `github.com/santhosh-tekuri/jsonschema/v6`（Apache-2.0），只读取嵌入的合成夹具，不访问网络、集群、模型或 `raw_uri` 指向的文件。

`examples/` 的 diagnosed、action 和 event 属于同一 `inc_01`，diagnosed/action 都引用 `ev_01`。`diagnosis-inconclusive.json` 演示证据不足时的合法结果。样例 hash 仅用于展示字段格式，不是真实集群证据。

## JSON Schema 之外的强制语义

以下检查不能由当前 Schema 单独完成，后续领域服务必须执行并测试：

| 检查 | 责任层 |
| --- | --- |
| evidence_id 存在且属于同一 incident；selected_hypothesis 指向现有假设 | Diagnosis Gate / Evidence Store |
| evidence_id、hypothesis_id、event_id 唯一；引用无重复/伪造 | 对应 Store 与入口校验 |
| time_range start ≤ end ≤ observed_at，审批 TTL/执行/验证窗口关系合理 | Incident application service |
| sources_succeeded 与 sources_failed 不重叠，盲区与工具结果一致 | Evidence service |
| raw_uri 解析后位于配置的证据根目录内，不允许路径穿越或 symlink 逃逸 | Evidence Store / 原文读取 adapter |
| expected_fields 的键是受支持字段路径，值与当前集群状态一致 | Runtime precondition recheck |
| gitops_managed/conflicting_writers、目标范围和爆炸半径是否允许执行 | 既有 L2 policy/authority/gatekeeper |
| event_id/seq/incident_version 单调连续，payload_hash 与规范化 payload 一致 | Incident event writer / Store |
| IncidentEvent 的 incident_state 迁移合法，动作与 ChangeRequest 状态一致 | Incident FSM / projection |

Schema 通过只表示“结构可接受”，不表示证据充分、审批有效、动作安全或事故已恢复。

## 与现有契约的关系

- `api/v1alpha1/` 继续拥有 ChangeRequest、ApprovalDecision、DecisionRecord 等 K8s CRD。
- EvidenceRef 支撑诊断；ChangeRequest OperationEvidence 证明写操作 before/desired/after，两者通过 incident/action 关联。
- IncidentEvent 是事故时间线；现有 `internal/harness` journal 继续负责执行审计，二者不能互相替代恢复权威。
- ActionProposal 必须经过既有 gatekeeper、ApprovalDecision 和 controller 链，不能成为浏览器或 Agent 直写 Runtime 的新通道。
- `compensation.type=none` 只表示不承诺万能自动补偿，不免除既有 L2 对 dry-run、逆操作和可恢复性的准入判断；无法满足当前策略时必须拒绝执行。

## 版本演进

v1 在真实消费者接入后冻结。封闭 Schema 下，新增字段也可能被旧消费者拒绝，因此字段新增、删除、改名、类型或语义变化都需要新版本和双读/迁移证明。校验规则的放松或收紧也必须做兼容评审，不能只更新样例使测试变绿。

后续消费者应复用这些文件或从同一事实源生成类型，不在 CLI、Web、Python Agent 中各自维护字段定义。

## 修订历史

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-15 | v1 | 建立四个 AIOps v1 Schema、合成样例、负例测试和跨层语义边界 |
