# AIOps 学习与 aegis 项目落地改造方案

版本：v1.7
日期：2026-12-14
来源：`AIOps学习与aegis项目实施方案.md`
Trellis 父任务：`.trellis/tasks/12-14-aiops-aegis-landing/`

## 1. 落地裁决

沿用现有 aegis，不新建同域平台。目标是把已有的“只读诊断＋K8s 写闸门＋单场景 Eval”扩展为：

```text
告警/故障
  → 确定性 Brief
  → EvidenceRef / Diagnosis（证据不足则 inconclusive）
  → Incident FSM / ActionProposal
  → 既有 gatekeeper + ApprovalDecision + controller
  → 类型化执行 / Unknown 恢复 / 外部 Oracle
  → IncidentEvent 审计回放
  → 同一本地 OpenAPI + SSE
       ├─ Go CLI
       └─ React Web
```

差异化仍放在“事故状态＋K8s 当前状态＋控制器共存＋外部验证”。模型训练、多集群、多租户、生产接入、任意 shell/YAML/kubectl 写、多 Agent 抢先扩张均不在本期范围内。

本文是当前代码到目标架构的实施附件，不替换原技术方案的 I1–I10、L2 安全边界和 CRD 单写者约束。

## 2. 当前状态基线

已核实的可复用能力：

- `api/v1alpha1/`：ChangeRequest、ApprovalDecision、DecisionRecord、GuardrailPolicy 等 CRD 契约。
- `internal/controller/`、`internal/gatekeeper/`：写状态机、审批单写者、策略、执行与恢复。
- `internal/adapters/k8s/`：scale 的 preimage、SSA、verify 和受限 rollback。
- `internal/harness/`：append/fsync/checksum journal；它是执行审计，不是事故 Store 或恢复权威。
- `internal/scan/`：版本化 scan-v1、确定性 finding、partial reads；证据目前为字符串摘要。
- `cmd/aegis-cli/`：chat、scan、replay、approve/deny 和交互界面。
- `agent/`、`deploy/agent/`：kagent 配置和只读 Agent 路径。
- `eval/`：一个 OOM 场景、确定性 grader、原始 run 归档。
- 根 Makefile：逐 Go module 构建/测试及现有测试矩阵入口。

盘点时根 module `go test ./...` 通过。完整多 module、kind/envtest、真实模型和完整 L1–L7 不能据此视为通过。

## 3. 当前状态与目标状态差距

| 领域 | 当前状态 | 目标状态 | 差距与优先级 |
| --- | --- | --- | --- |
| 外部决策门 | 内部 kind/kagent 环境已有；无 SREGym/RCAEval 基线证据 | 锁 commit，三类基线、重复运行、成本方差、最近邻转换门 | **P0：补外部证据与继续/降级/二次开发裁决** |
| 跨语言契约 | K8s CRD 与 scan-v1 已有；无 AIOps 统一 Schema | EvidenceRef、Diagnosis、ActionProposal、IncidentEvent v1 与兼容测试 | **P0：所有 Agent/API/UI 之前冻结** |
| Evidence Plane | Finding.Evidence 为字符串；工具 hash/preview 可复用 | 可重放查询、时间窗、原文 hash、脱敏、盲区、可解析引用 | **P0：从现有只读输出适配，不建遥测数据库** |
| 诊断策略 | kagent 单路径；无统一诊断对象 | A0 ReAct/A1 Workflow 同 Brief、同模型、同预算；支持 inconclusive | **P1：先共享契约，再比较编排收益** |
| 事故状态 | 只有 ChangeRequest 写状态机 | 独立 Incident FSM，关联 Action/ChangeRequest | **P0：不得用操作状态冒充事故状态** |
| 审批与安全 | CR UID/evidenceHash、controller 单写者已有 | action_version+nonce+expiry、409 重读、双端单次副作用、完整 Fake 门 | **P0：新增真实写前必须闭环** |
| Runtime | scale 已有 SSA/Unknown/恢复证据 | 仅新增 `deployment.rollout_undo`，外部 Oracle 验证 | **P1：复用现有唯一执行面** |
| 审计回放 | 六类操作 journal 与 CLI replay 已有 | 全事故时间线、策略拒绝、诊断版本、验证与 SSE resume | **P0：新增 IncidentEvent，不替换操作 journal** |
| 本地 API | 无统一 Incident OpenAPI/SSE | loopback、token、Origin allowlist、capabilities、幂等命令 | **P0：双端唯一后端入口** |
| CLI | 原生命令直接面向现有服务 | incident/investigate/action/eval 使用同一 API client | **P1：按能力矩阵迁移** |
| Web | 未实现 | 收件箱、调查、审批、回放、Eval 和完整异常态 | **P1：与后端能力逐竖切交付** |
| Eval | 单 OOM 场景与确定性评分 | RCAEval、SREGym、holdout、A0/A1、安全和成本原始结果 | **P0：外部 Oracle 与重复实验不可省略** |
| 学习/发布 | ADR/威胁模型/版本表已有 | 学习与源码笔记、负结果、复现脚本、双端演示 | **P2：作为验收产物，不靠口头总结** |

详细代码证据见 `.trellis/tasks/12-14-aiops-aegis-landing/research/current-state-gap.md`。

## 4. 目标架构与现有边界映射

### 4.1 两个状态聚合

- **Incident**：调查、证据、诊断、动作提案、事故时间线，由 Incident Store 和事故 FSM 负责。
- **ChangeRequest**：写意图、审批关联、执行、Unknown 和恢复，继续以 CRD spec/status 为权威。

local API 只编排应用服务，不直接写 K8s，也不写 ChangeRequest status。Incident projection 可以读取执行状态，但不能成为第二个执行恢复权威。

### 4.2 两种证据

- **EvidenceRef**：支撑诊断事实，包含来源、结构化查询、时间窗、摘要、原文 hash 和脱敏信息。
- **OperationEvidence**：证明写操作 before/desired/after，继续留在 ChangeRequest status。

两者通过 incident_id/action_id 关联，不相互替代。

### 4.3 两个审计视角

- 现有操作 journal：副作用前后的持久化与完整性检查。
- 新 IncidentEvent：统一事故时间线、回放和 SSE 游标。

新事件 writer 独占 event_id/seq/version 分配。API 和 UI 只消费事件或投影，不在浏览器里重建权威状态。

### 4.4 进程和目录

```text
contracts/                    语言中立 JSON Schema / 后续 OpenAPI
cmd/aegis-local-api/          新本地 API 装配入口
internal/incident/            后续 Incident 领域、FSM、ports、service
internal/localapi/            后续 HTTP/SSE 协议适配，业务规则留在应用层
cmd/controller/               继续承担唯一 K8s Runtime 写执行与恢复
cmd/aegis-cli/                新命令通过统一 API client
web/                          M2 起与只读 API 同步交付
agent/                        现有 kagent + 经 ADR 复评的 A0/A1 实验路径
eval/                         复用 runner，扩展 RCAEval/SREGym 和实验台账
```

`api/v1alpha1/` 继续只承载 K8s CRD 类型。方案中的逻辑目录不要求搬移已有代码。

## 5. Trellis 分步任务与阶段门

八个子任务已创建；M1 契约任务已完成并归档，M0 当前为 in_progress，其余任务保持 planning。父子树只表达归属，实际前置关系如下。

| 顺序 | Trellis 子任务 | 必交产物 | 进入下一步的门 |
| --- | --- | --- | --- |
| 0A（证据轨，当前） | `12-14-aiops-m0-baseline-gate` | 环境锁表、SREGym 3 题×3 次、RCAEval 计划/结果、成本方差、最近邻六能力复核 | 连续三次重建；明确继续/降级/转二次开发。未完成不得宣称 M0 或公平基线完成 |
| 0B（补救轨，已完成） | `12-14-aiops-m1-contracts` | 四个 v1 Schema、有效/无效样例、兼容测试、语义边界 | 所有 Schema 和负例测试通过；字段冻结后才接 Agent/API/UI |
| 1 | `12-14-aiops-m2-evidence-plane` | Evidence Store、只读 MCP 包装、输出预算、缓存、原文落盘、确定性 Brief、诊断引用门禁 | 引用 100% 可解析；工具错误/RBAC/空结果不丢失；无 Secret/exec/写能力 |
| 2 | `12-14-aiops-m2-local-api-readonly-ui` | OpenAPI、SSE resume、capabilities、CLI/Web 只读事故与回放 | 同一 Fake Incident 双端状态/证据/盲区/seq 一致；无写按钮和死按钮 |
| 3 | `12-14-aiops-m3a-fake-incident-harness` | Incident FSM、SQLite/JSONL、FakeAgent/FakeRuntime、审批 nonce/TTL/version、访问控制 | 越权、伪造证据、漂移、过期/重放、并发、崩溃恢复、审计测试 100% 通过；否则禁止真实写 |
| 4 | `12-14-aiops-m3b-rollout-undo` | 单动作 Runtime、独立窄身份、写前重读、外部 Oracle、双端执行视图 | 未授权写和重放副作用均为 0；漂移拒绝；验证失败不 RESOLVED |
| 5 | `12-14-aiops-m4-experiments-ui` | A0/A1、8 开发题+4 holdout、每题每臂 3 次、安全/成本、Eval CLI/Web | 原始轨迹含失败；真实后端 Playwright 主流程和异常态通过；不隐藏负结果 |
| 6 | `12-14-aiops-m5-release-learning` | 复现脚本、学习/源码笔记、实验报告、双端演示、后续 ADR | 新用户按文档重建可复现范围；未自动化外部依赖有明确清单 |

0A 与 0B 可并行，是因为当前仓库已有实现，需要补契约债；在 0A 决策门通过前，不扩大自研通用 Harness，也不发布相对外部项目的优越性结论。若 0A 裁决转二次开发，后续任务重新评审并保留可迁移契约。

## 6. 已完成与当前执行切片

### M1 契约基线：已完成

四个 v1 Schema、五份合成样例、递归命令字段拒绝、跨样例引用和封闭字段/安全负例测试已完成。`go test ./contracts`、`go test ./...`、`make test-unit`、`make build`、`make lint`、`go mod verify` 和 `make check-skills` 均通过。实现提交为 `0b52010`，Trellis 任务已归档到 `.trellis/tasks/archive/2026-12/12-14-aiops-m1-contracts/`。

### M0 外部基线与转换门进展

- 实际 clone 并锁定 SREGym `ffb0a1dcf2f0f8b57a3172d70c2cb0e730fd2159` 和 RCAEval `3c3e25f3f50a511beb777117b63ead4acb8fdf5a`。
- 记录 SREGym gitlink、RCAEval 数据 revision、许可证 hash 和官方文档；主会话修正了子智能体初查的 submodule 值。
- SREGym 因本机 CPU/内存、Helm、inotify、集群拓扑与健康不满足而 `deferred_environment`，未使用 svelte/noop 凑 baseline。
- RCAEval 已完成隔离环境、依赖锁和 RE2-TT 数据官方 MD5/manifest 校验。BARO 两 case 服务级 Avg@5-CPU=0.5；TraceRCA 两 case 服务级 AC@1/3/5=0.5/1/1、Avg@5=0.8，指标级 not_supported。均不是完整 90 case 基线；CIRCA 尚未完成。
- `eval/external/verify_sources.py` 对 origin、HEAD、gitlink、干净工作树和许可证 hash 做精确只读校验，失败非零退出，没有自动更新或替代来源。
- stromboli 与 AURA 已完成实际源码锁和六能力矩阵；二者均缺少 K8s 写前状态/所有权、实际状态恢复和 SREGym 等核心差异，最近邻子门不触发转二次开发。
- M0 路线已正式裁决为 `degrade`：RCAEval＋Fake Harness；SREGym、真实模型成本和真实写延期，G2/G5 不得用离线或 envtest 结果替代。RCAEval/Trace 验收仍未完成。
- 当前完整 `make test-eval` 86 个测试通过，密钥历史扫描通过。

### 下一切片：CIRCA 与完整重跑验收

CIRCA 两 case 仍在计算，任何未排序 fallback 都判失败。BARO/TraceRCA smoke 不代表完整基线；后续需要固定 case 集重跑验证和完整范围评审，不能用两 case 结果外推 90 case 或活集群能力。

## 7. 统一验收与证据纪律

每个子任务必须：

1. 在自身 `prd.md/design.md/implement.md` 中写清可观察验收和回滚点。
2. 运行受影响 module 的标准 build/test/lint；无集群测试与真实集群测试分开报告。
3. 将测试证据写 `.cache/test-matrix/<level>/`，失败和未运行等级明确列出。
4. 涉及 L2 安全包、系统提示词、新写工具或浏览器攻击面时执行对应安全审查。
5. 同步 README、威胁模型、版本表和 Trellis spec（按实际影响面）。
6. 未经外部 Oracle 和原始运行记录，不宣称诊断提升、修复成功、SOTA 或公平比较。

## 8. 完成定义

父任务只有在八个子任务各自验收、最终集成审查完成，并满足以下来源目标后才可归档：

- G1–G7 均有对应原始证据。
- CLI/Web 对同一事故的状态、证据、动作版本和审计一致。
- Fake 安全门全绿后才存在真实写；外部 Oracle 判定恢复。
- 开发集、holdout、重复次数、模型/代码/题目版本、成本与失败均可复核。
- 新用户能按文档重建离线、Fake 和双端主流程。

若正式降级，只交付“双端只读诊断＋Fake Harness”，真实写和外部修复项标 N/A，父任务和发布说明不得使用“全量闭环”。

## 修订历史

| 日期 | 版本 | 变更 |
| --- | --- | --- |
| 2026-12-14 | v1.0 | 基于当前代码完成差距盘点，建立 Trellis 八个子任务、目标边界和首个契约实施切片 |
| 2026-12-15 | v1.1 | 完成首个跨语言契约切片及本地测试、构建、lint 验证，记录实际完成边界 |
| 2026-12-15 | v1.2 | 归档 M1，完成 M0 阶段 A 外部来源锁、官方环境审计和 53 个 Eval 测试；RCAEval 实测仍未开始 |
| 2026-12-15 | v1.3 | 完成 RCAEval 隔离环境、官方 smoke、依赖锁和严格 BARO 运行门；数据下载与通过成绩仍未完成 |
| 2026-12-15 | v1.4 | 完成 stromboli/AURA 实际源码锁和六能力转换门，最近邻未覆盖核心差异；M0 最终裁决仍未完成 |
| 2026-12-15 | v1.5 | 正式裁决 M0 降级到 RCAEval＋Fake Harness，记录 G2/G5 限制和 SREGym/真实写重开门 |
| 2026-12-15 | v1.6 | 完成 RE2-TT 官方数据校验和 BARO 两 case 严格 smoke，服务级 Avg@5-CPU=0.5；完整基线/CIRCA/Trace 未完成 |
| 2026-12-15 | v1.7 | 完成 TraceRCA 两 case 服务级 smoke，AC@1/3/5=0.5/1/1、Avg@5=0.8；指标级不支持，CIRCA/完整重跑未完成 |
