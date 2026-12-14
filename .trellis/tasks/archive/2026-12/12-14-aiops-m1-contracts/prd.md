# M1 AIOps 跨语言契约基线

## Goal

为后续 Go Harness/API/CLI、Python Agent 和 TypeScript Web 建立同一份封闭、版本化、可自动验证的 AIOps v1 契约，避免各端自行解释证据、诊断、动作和事件字段。

## Requirements

1. 新增 `contracts/evidence.schema.json`，表达 EvidenceRef 的来源、工具、结构化查询、时间窗、资源、原文引用/hash、摘要、脱敏和不可信属性。
2. 新增 `contracts/diagnosis.schema.json`，表达 diagnosed/inconclusive、假设、支撑/反证、未知项、后续查询、证据覆盖和精确模型信息。
3. 新增 `contracts/action_proposal.schema.json`，首版只允许 `deployment.rollout_undo`，强制证据、前置状态、所有权、爆炸半径、单次限时审批、超时、幂等、验证和补偿限制。
4. 新增 `contracts/incident_event.schema.json`，表达 SSE/回放所需的 event_id、incident_id、seq、类型、时间、版本、事故状态、payload 和 payload_hash。
5. 所有实例携带 `schema_version: v1`；封闭对象拒绝未知字段，必填字段缺失或非法枚举必须失败。
6. EvidenceRef 和后续查询不接受任意嵌套层级的 shell/command/cmd/script 自由命令字段；证据标记固定为 untrusted_telemetry，脱敏 applied 必须为 true。
7. diagnosed 必须有至少一个有支撑证据的假设和 selected_hypothesis；inconclusive 的 selected_hypothesis 必须为 null。
8. ActionProposal 的 approval.required 和 approval.single_use 必须为 true，verification.ready_replicas_equals_desired 必须为 true，首版 compensation.type 只允许 none。
9. 提供可互相引用的 diagnosed/action/event 有效样例，以及 inconclusive 有效样例。
10. 使用仓库现有 module 图中的 JSON Schema validator 编写自动测试，覆盖有效样例、缺失字段、未知字段、非法枚举、空证据、危险查询字段、错误审批/补偿和非法事件序号/版本。
11. 文档说明 JSON Schema 无法表达的跨对象语义：引用解析、ID 唯一、时间顺序、succeeded/failed 不重叠、seq/version writer、hash 校验和状态迁移。
12. 不新增运行时服务、数据库、Web、Python Agent 或真实写能力，不改变现有 ChangeRequest/gatekeeper/controller 行为。

## Acceptance Criteria

- [x] 四个 JSON Schema 使用 JSON Schema 2020-12，具有稳定 `$id`、title、description 和封闭对象约束。
- [x] 有效样例全部通过对应 Schema，diagnosed/action 样例只引用样例中真实存在的 ev_01。
- [x] inconclusive 样例无确定根因且通过 Schema；diagnosed 无证据或 selected_hypothesis=null 的负例失败。
- [x] 任意 shell 类查询、非 rollout_undo 动作、无 TTL/单次审批、自由补偿、未知事件和 seq=0 等负例失败。
- [x] `go test ./contracts` 通过，且由根 `go test ./...` 与 `make test-unit` 自动覆盖。
- [x] `contracts/README.md` 明确版本演进、语义校验责任、与 CRD/OperationEvidence/journal 的关系。
- [x] `go.mod` 只把已有 validator 间接依赖提升为直接依赖，不升级 Go 工具链或其他组件版本。
- [x] 受影响标准 build/lint/test 有本次证据；未运行的测试等级如实记录。

## Notes

- 本子任务只验收契约基线，不代表 M0、整个 M1 或父任务完成。
- M0 外部基线任务独立运行；本任务不形成任何外部项目优势结论。
