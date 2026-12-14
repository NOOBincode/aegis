# 当前状态与目标状态差距（代码盘点）

日期：2026-12-14

## 盘点口径

依据 `AIOps学习与aegis项目实施方案.md`，以代码、测试和当前目录文档为事实源。根 `README.md` 的“骨架期”描述已经过期，不能作为现状依据。本次只运行了根 module 的 `go test ./...`，结果通过；kind、真实模型、完整 L1–L7、SREGym 和 RCAEval 均未在本次盘点中运行。

状态含义：

- **已有**：仓库存在对应实现和至少局部测试。
- **部分**：有可复用基础，但目标语义或验收未闭环。
- **缺失**：未找到目标实现。
- **未验证**：存在设计或历史记录，但本次没有取得运行证据。

## 分项差距

| 目标能力 | 当前证据与状态 | 主要差距 | 落地动作 |
| --- | --- | --- | --- |
| M0 外部环境决策门 | `deploy/versions.md` 已钉死 kind/kagent/Chaos Mesh 等内部环境；`eval/runner.py` 可跑单一 OOM 场景。**部分** | 没有 SREGym/RCAEval 锁 commit、3 题×3 次原始基线、P50/P95 成本、最近邻六能力实测和继续/降级/二次开发裁决 | `12-14-aiops-m0-baseline-gate`；外部证据未齐备前不宣称 M0 通过 |
| 跨语言契约 | `api/v1alpha1/` 有 ChangeRequest、ApprovalDecision、DecisionRecord 等 K8s CRD；scan 有 `scan-v1`。**部分** | 没有语言中立的 EvidenceRef、Diagnosis、ActionProposal、IncidentEvent JSON Schema 与兼容测试 | `12-14-aiops-m1-contracts`，先冻结 `contracts/` v1 |
| Evidence Plane | `internal/scan/finding.go` 的 `Finding.Evidence` 为脱敏字符串；DecisionRecord 有工具结果 hash/preview；sanitize/redact 已有。**部分** | 无独立 evidence_id、结构化查询、时间窗、raw_uri、content_hash、redaction/trust 元数据；无空结果/RBAC 失败证据模型与原文按需切片 | 增加 Evidence Store 和只读工具包装，复用 sanitize/redact，不新建可观测性数据库 |
| 确定性 Brief | scan 可生成确定性 findings、partial_reads 和执行成功标志。**部分** | 未形成统一事故时间窗、服务映射、近期变更、owner/managedFields 摘要、数据盲区 Brief | 在 Evidence Plane 任务内聚合现有 scan/k8s-read/prom/logs/events 输出 |
| Diagnosis 与证据门禁 | kagent Agent 和 A2A 客户端已有，规则 scan 可输出根因。**部分** | 无 diagnosed/inconclusive 契约、支撑/反证引用解析、证据覆盖门禁和 Harness 计算的置信档位 | 实现共享 Brief 下的诊断入口；证据不足必须 inconclusive |
| A0/A1 Agent 对照 | `agent/` 当前是 kagent 配置层，ADR-002 保留薄运行时降级方案。**部分** | 没有同模型、同工具、同预算的 ReAct 与 Workflow 两臂，也没有 Python agent-runner 和 FakeModel | M2 先建立契约与工具适配，M4 做对照；kagent 保留为现有/外部基线，不直接删除 |
| Incident FSM | `internal/controller/state.go` 是 ChangeRequest 的 Pending→…→Committed/Unknown 状态机。**缺失（目标层级）** | 没有 RECEIVED→CONTEXTUALIZING→INVESTIGATING→DIAGNOSED/INCONCLUSIVE→ACTION_PROPOSED 等事故状态；不能用写操作状态替代事故状态 | 新建独立 Incident 聚合和合法迁移表，Action 只引用 ChangeRequest 执行结果 |
| 写策略、审批与恢复 | gatekeeper、policy/risk/authority、ApprovalDecision 单写者、controller SSA/Unknown/journal 已有。**已有但目标不完整** | 当前真实执行以 scale 为主；ApprovalDecision 绑定 CR UID/evidenceHash，但目标 action_version+nonce+expiry、409 重读和双端并发验收未闭环；真实 kill-recovery 未完成 | 复用 L2 链路并增量扩展审批契约；完整 Fake/恢复门通过前禁止新增真实写 |
| Fake Harness | journal 有 fake 故障注入，controller 有 fake/envtest。**部分** | 没有面向 Incident 的 FakeAgent/FakeRuntime，未覆盖所有恶意诊断、伪造证据、双端审批重放和事故恢复 | 新 Incident Harness 使用无网络、无 LLM 的确定性测试；现有执行可靠性测试继续保留 |
| 审计与事故回放 | `internal/harness/journal.go` 有六类事件、seq、fsync、checksum chain；CLI 有 replay。**部分** | 六类事件不含工具、证据、诊断版本、事故策略拒绝、验证窗口和人工取消的完整事故时间线；无统一 incident_id+seq+version API 事件 | 保留操作 journal 作为执行审计，新增 IncidentEvent 时间线并用 projection 关联，不双写 ChangeRequest status |
| 单一真实动作 | 当前 ScaleExecutor 支持 preimage、SSA、verify 和受限 rollback。**部分** | 方案指定的 `deployment.rollout_undo` 未实现；外部 SREGym/独立 Oracle 未接入 | 在既有 controller Runtime 边界中新增一种类型化操作，不增加第二执行面 |
| 本地领域 API | `api/` 当前是 CRD 类型；现有进程暴露 MCP、审批 HTTP、A2A 客户端。**缺失** | 无 `/api/v1/incidents`、capabilities、统一命令、OpenAPI、SSE Last-Event-ID、loopback token/Origin allowlist | 新增 `cmd/aegis-local-api` 和薄协议层，应用服务复用 Incident Harness；禁止浏览器直连 CRD/Runtime |
| CLI 双端能力 | 现有 Cobra CLI 支持 chat/scan/replay/approve/deny 和交互 TUI。**部分** | 无 incident list/show/follow、investigate start、action cancel、eval list/export；现有命令并非统一本地 API 客户端 | 新事故命令只走同一 OpenAPI client；旧路径在能力迁移完成前保持既有安全语义 |
| Web 操作台 | 未找到 `web/` 或前端 manifest。**缺失** | 收件箱、调查、审批抽屉、回放、Eval、异常态和 Playwright 全缺 | M2 与只读 API 同步交付；无后端能力的控件不渲染，不先画 Mock 完成态 |
| Eval 与外部评分 | `eval/runner.py`、确定性 grader 和 1 个 OOM 场景已有。**部分** | 无 RCAEval 三方法、LLM baseline、SREGym 黑盒适配、8 开发题+4 holdout、A0/A1 重复实验和完整原始结果 API | 扩展现有 runner/归档格式，新增适配器与台账；失败/超时计入分母 |
| 安全与测试矩阵 | L0、部分 L1/L2/L3/L5/L7 入口已有，安全包与 RBAC 已有。**部分** | L1 fake-LLM、完整 L3、L4 仍未闭环；新 localhost API/浏览器攻击面尚未进入威胁模型和测试 | 各子任务先补对应确定性测试；真实模型和集群证据不能替代 L0/L1 |
| 学习与公开实验报告 | `docs/` 有 ADR、威胁模型、可靠性和历史 sessions。**部分** | 无 `learning/` 概念/源码笔记、脱离 AI 复述记录、可复核实验报告和负结果集合 | M0 起持续记录，M5 作为独立可验收交付 |
| 复现与发布 | 根 Makefile 可逐 module build/test，环境脚本和版本表已有。**部分** | 没有一条命令重建新 API/CLI/Web/Fake 全链；外部依赖和不可自动重建项未统一说明 | M5 做新用户复现验证，并保留不可重建项的显式清单 |

## 关键边界裁决

### 1. Incident 与 ChangeRequest 是两个聚合

Incident Store 是事故调查与事件流权威；ChangeRequest CRD 仍是写意图和执行恢复权威。事故投影可以引用 CR 状态，但 local API、Web、Agent 均不得写 ChangeRequest status。这样不会破坏现有 controller 单写者、Unknown 和恢复语义。

### 2. OperationEvidence 不等于 EvidenceRef

OperationEvidence 证明一次写操作的 before/desired/after；EvidenceRef 支撑诊断事实。二者通过 incident_id/action_id 关联，不能混成一个字段，也不能把集群原始 Secret/日志放进审批 payload。

### 3. IncidentEvent 不替代现有 journal

现有 journal 继续提供写操作 fsync/checksum 审计。IncidentEvent 提供跨调查、审批、执行、验证的统一时间线和 SSE 游标。后续实现必须定义两种记录的关联和各自权威范围，不通过读 journal 恢复 Incident 或 ChangeRequest。

### 4. 复用 controller 作为唯一 Runtime 执行面

方案中的 runtime-worker 是逻辑边界。当前仓库已经由 controller 独占写执行与恢复，因此 `deployment.rollout_undo` 应扩展该路径，而不是另起可绕开 gatekeeper/ApprovalDecision 的 worker。

### 5. 契约目录与 CRD 目录分离

`api/v1alpha1/` 保持 K8s CRD 类型；`contracts/` 放语言中立 JSON Schema 和后续 OpenAPI。Go 本地 API 进程放在 `cmd/aegis-local-api`，协议适配放对应 internal 包，不把业务状态机塞进 HTTP handler。

### 6. kagent 与 Python 实验运行时的关系

保留现有 kagent 只读路径作为已部署能力和对照对象。A0/A1 是否采用独立 Python runner，必须在 M0/ADR-002 复评后落实；两者只能消费同一版本化契约，不能让 Python 对象穿透 Go/API 边界。

## 本次未验证事项

- 未部署或运行 SREGym、RCAEval、OpenRCA、stromboli、AURA、HolmesGPT。
- 未访问真实模型，未执行任何集群写操作。
- 未运行 kind/envtest、完整 race、Playwright、完整 L3/L4/L6/L7。
- 工作区存在大量既有未提交修改；本次差距结论包含这些当前文件，但不代表它们已经提交或完成人审。
