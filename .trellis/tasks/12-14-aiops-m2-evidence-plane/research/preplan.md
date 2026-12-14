# Evidence Plane 实施预审（任务未启动）

日期：2026-12-15

本文件来自只读 plan 子智能体与主会话要求，M2 仍为 planning。M0 外部基线继续执行，本预审不代表并行放行或开始实现。

## 可复用入口

- `contracts/evidence.schema.json` / `diagnosis.schema.json`：跨语言结构事实源。
- `internal/scan`：确定性 finding、排序、截断、partial_reads 和现有 scan-v1 输出。
- `internal/mcpserver`：Registry.Invoke、中间件、Result.Meta、脱敏/审计接缝。
- `internal/session`：工具调用/token/QPS 预算。
- `internal/redact` / `sanitize`：脱敏与不可信输入包裹。
- DecisionRecord/audit 只保存参数预览、hash/预览，不能替代 Evidence Store。

## 不得伪造的证据

`Finding.Evidence []string` 只是截断后的展示摘要，没有真实 query、raw_uri、集群、事故或时间窗。禁止把字符串包装成 EvidenceRef，禁止按规则名猜查询或按报告文本重建原文。

只有 scan 执行时同时捕获真实 Snapshot、CollectOptions、规则集、观测时间和逻辑 cluster/incident ID，才能通过受控 bridge 生成引用。无捕获的旧 scan 报告必须保持不可解析。

## 最小领域与存储

建议后续在 `internal/evidence` 定义纯领域值对象：EvidenceRef、StructuredQuery、ResourceRef、TimeRange、Observation、Coverage、CaptureContext、Brief。

- incident_id 由调用方显式提供，证据层不生成事故 ID。
- cluster 是启动期显式配置的逻辑标识，不从 kubeconfig 路径/apiserver 猜测，不写 default。
- ToolDescriptor 按工具声明 source、真实 query、resource_ref、时间窗、空结果和截断语义。
- Observation 区分 data、empty、permission_denied、not_found、timeout、downstream_error、invalid_request、budget_exhausted。
- 失败和空结果不生成伪造 EvidenceRef，但必须进入覆盖/Brief。

建议文件系统最小布局：

```text
<evidence-root>/incidents/<incident_id>/
  evidence/<evidence_id>.json
  raw/<evidence_id>.json
  observations/<observation_id>.json
```

不引入 SQLite/TSDB/新观测数据库。ID 由显式 allocator 分配，独占创建，冲突失败。原文先脱敏再落盘，原子写、不可覆盖，读取重算 hash；路径穿越、symlink 逃逸、超预算和写盘失败均显式失败，不做内存兜底。

`content_hash` 对应脱敏后归档实际字节。`redaction.rules` 只写真实命中类别；当前没有 PII 检测器，不得宣称 pii。

## 当前硬缺口

1. MCP 调用链没有 incident/cluster CaptureContext；Mcp-Session-Id 不是 incident_id。
2. 跨进程只拿到 I4 包裹字符串，不能恢复原始对象；需要进程内捕获或先冻结显式跨进程契约。
3. 工具没有统一真实 query/resource/time-range/empty 解释。
4. scan.Service 当前丢弃 Snapshot 和采集选项，无法重放 finding。
5. k8s-read 等工具把 Forbidden 压成 not_found/downstream_err，RBAC 覆盖不可信。
6. redact 只返回命中数，没有规则类别。
7. 没有 Evidence ID allocator、原文 Store、路径 containment 和归档预算。

## 最小验收

- Go 值对象序列化通过现有 JSON Schema；嵌套命令字段、非法 URI、跨事故 ID、ID 冲突全拒绝。
- Brief 在固定时钟和乱序输入下字节一致；成功、空、RBAC、超时、截断、未调用均可见。
- Store 路径/symlink/hash/不可覆盖/超预算/秘密泄漏有负例。
- 只有字符串的 scan 必须拒绝生成引用；有真实快照时才可解析。
- Forbidden 不再伪装成 not_found/downstream_err；部分 Pod 失败保留结构化原因。
- 真实 MCP fake 工具集成中，成功产生可回读 EvidenceRef；失败只产生 Observation/盲点；伪造/跨事故引用全部失败。

## 停止条件

缺 incident/cluster/query/resource/raw artifact 任一必填事实时停止生成 EvidenceRef。只能拿到包裹字符串、需要解析摘要、需要默认 ID、需要静默截断、需要内存回退或需要掩盖 RBAC 类别时，均停止对应能力，不宣称 Evidence Plane 完成。
