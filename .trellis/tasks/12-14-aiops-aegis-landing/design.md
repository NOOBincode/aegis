# 技术设计：AIOps 目标架构在现有 aegis 中的映射

## 1. 设计边界

本设计是 `AIOps学习与aegis项目实施方案.md` 的仓库适配层。原技术方案的安全不变量和现有 CRD 恢复语义优先；方案中的逻辑目录和 runtime-worker 不触发大规模目录搬迁或第二执行面。

## 2. 目标数据流

```text
Alert/Scenario
  → deterministic Brief
  → EvidenceRef[] + source gaps
  → A0/A1 Diagnosis
  → evidence/reference gate
  → Incident FSM
  → ActionProposal
  → existing gatekeeper / ApprovalDecision
  → existing controller Runtime / ChangeRequest
  → external Oracle + Incident projection
  → IncidentEvent timeline
  → local OpenAPI/SSE
  → CLI + Web
```

所有跨 Go/Python/TypeScript 的数据先经 `contracts/`。数据库表、kagent 内部对象和 Python SDK 对象不直接暴露给客户端。

## 3. 权威与依赖

| 聚合/协议 | 权威 | 允许写入者 | 非权威消费者 |
| --- | --- | --- | --- |
| Incident | Incident Store + 合法 FSM 事件 | Incident application service | API projection、CLI、Web、Eval |
| Evidence | Evidence Store 的脱敏元数据与受控原文引用 | Evidence service | Agent、诊断门禁、双端 UI |
| ChangeRequest | CRD spec/status | spec 走既有 gatekeeper；status 仅 controller | Incident projection、审计、UI 只读 |
| 操作审计 | 既有 journal | controller 既有单写者 | 回放/故障取证 |
| 事故事件流 | IncidentEvent Store | Incident event writer | SSE、CLI follow/replay、Web |

Incident 与 ChangeRequest 使用 action_id/change_request_ref 关联。任何投影失败不得反向修改 CR status。

## 4. 组件落点

- `contracts/`：JSON Schema、样例和后续 OpenAPI；根 module 的契约测试自动纳入 `make test-unit`。
- `internal/incident/`：后续纯 FSM、domain、ports 和 application service；不得 import K8s/MCP/UI。
- `internal/adapters/`：后续 SQLite、Evidence 原文和外部评测适配器。
- `internal/localapi/`：后续 HTTP/SSE 编解码、认证、Origin、错误映射；无事故策略。
- `cmd/aegis-local-api/`：后续独立 Go module 装配入口，默认 loopback。
- `cmd/aegis-cli/`：新增命令只负责参数、输出和 API client 调用。
- `web/`：后续 React/TypeScript 客户端，浏览器无 K8s/LLM/MCP 凭证。
- `cmd/controller/`：继续作为唯一 K8s Runtime；rollout_undo 通过既有 L2 链进入。

## 5. 审批兼容

目标 action_version+nonce+expiry 需要在 M3a 设计中映射到现有 ApprovalDecision 的 CR UID/evidenceHash 绑定。优先 additive 扩展和明确迁移，不建立另一个可独立放行的审批权威。审批命令经 local API 后仍进入既有 gatekeeper/controller 链，409 后客户端重读而非自动重放。

## 6. Agent 策略

现有 kagent 路径继续可用，并作为对照能力。独立 Python A0/A1 runner 的引入须在 M0 与 ADR-002 复评后确认；两臂必须共享 Brief、模型、只读工具、预算和停止条件。模型置信度不能进入风险计算或审批降级。

## 7. 存储与恢复

目标 Incident Store 使用 SQLite＋JSONL 原始事件，具体驱动和迁移格式由对应子任务评审。Incident 恢复读取自身持久状态和 ChangeRequest 实际状态；ChangeRequest 恢复仍只读 CRD 和实际集群，不读 IncidentEvent 或 journal 重放副作用。

## 8. 本地 API 与浏览器安全

默认 127.0.0.1、随机会话 token、严格 Origin allowlist、非通配 CORS；命令使用 Idempotency-Key，审批另带 action_version/nonce/decision。SSE 使用单调 seq 和 Last-Event-ID，缺口触发事故全量重读。浏览器存储仅作可丢弃缓存。

## 9. 分步兼容与回滚

- 契约阶段新增独立文件，无运行时行为；删除新增契约和直接依赖即可回滚。
- Evidence/API/UI 阶段以 additive 方式接入，既有 scan/chat/gatekeeper 路径保留至能力矩阵迁移完成。
- Incident Store 不接管 CRD 恢复；投影故障可停用 local API，不影响既有 controller。
- rollout_undo 是单独类型化操作，Fake 门未通过时不得启用。
- M0 若转二次开发，保留语言中立契约和原始实验数据，重新评审后续实现任务。

## 10. 首个切片设计约束

首切片只编译和验证四个 JSON Schema。JSON Schema 负责结构、枚举、必填和格式；EvidenceRef 可解析性、时间顺序、证据来源冲突、seq/hash 分配和状态迁移由后续领域服务校验。封闭对象拒绝未知字段；v1 一旦供消费者使用，字段演进需新版本和迁移证明。
