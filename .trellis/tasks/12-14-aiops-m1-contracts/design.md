# M1 契约基线技术设计

## 1. 文件与所有权

```text
contracts/
  evidence.schema.json
  diagnosis.schema.json
  action_proposal.schema.json
  incident_event.schema.json
  examples/
    evidence.json
    diagnosis.json
    diagnosis-inconclusive.json
    action_proposal.json
    incident_event.json
  contract_test.go
  README.md
```

`contracts/` 是语言中立协议事实源；`api/v1alpha1/` 继续拥有 K8s CRD。首版不增加代码生成器、运行时 validator 包或平行 Go/Python/TS 类型，待实际消费者任务再生成/定义窄适配。

## 2. Schema 通用约定

- 使用 `https://json-schema.org/draft/2020-12/schema`。
- `$id` 使用 `https://aegis.dev/contracts/v1/<file>`，测试按文件加载全部资源。
- 每个实例要求 `schema_version` 常量 `v1`。
- 对协议对象设置 `additionalProperties: false`；只有明确承载开放键值的 `query`、`expected_fields`、`payload` 等位置保留受控开放对象。
- ID、hash、file URI、时间、正整数和枚举均在入口验证；ID 格式只约束字符和长度，不在 Schema 内承诺全局唯一。
- 时间使用 RFC 3339 `date-time`；start/end 的先后顺序由应用层验证。

## 3. EvidenceRef

`query` 必须是递归结构，其任意嵌套对象的 propertyNames 都拒绝 shell/command/cmd/script（大小写不敏感）。结构化查询仍由具体工具 adapter 做二次 schema 校验，EvidenceRef 不接受任意可执行文本。

`raw_uri` 首版只接受 file URI，避免把公网 URL 自动当作证据读取地址。后续 Evidence Store 必须将解析后的路径限制在配置的证据根目录内，并阻止路径穿越和 symlink 逃逸，不能把 URI 当作任意本机文件读取入口。`content_hash` 只接受 `sha256:<64 hex>`。`redaction.applied=true` 表示已经过脱敏流程，不表示一定命中过敏感数据，因此 rules 是已应用规则集合，可为空数组。

## 4. Diagnosis

每个 hypothesis 都要求至少一个 supporting_evidence，反证和未知项可空。`diagnosed` 要求非空 hypotheses 和字符串 selected_hypothesis；`inconclusive` 要求 selected_hypothesis=null。

Schema 不验证 selected_hypothesis 是否指向现有 hypothesis，也不验证 ev ID 是否存在；这些由后续 Diagnosis Gate 对同一文档和 Evidence Store 做引用解析。模型 provider/name/version 均必填，避免同名漂移模型被混报。

## 5. ActionProposal

首版动作 type 和 parameters 只支持 rollout_undo 的 to_revision。它描述“可提交给 Harness 检查的提案”，不是已批准动作：即使 gitops_managed=true 或 conflicting_writers 非空也可通过 Schema，随后必须由策略拒绝，避免 Schema 取代 L2 决策。

审批必填、单次和 TTL 是结构安全约束。补偿首版只允许 none＋限制说明，防止模型声明万能回滚。Verification 固定 ready/desired 检查，并包含 SLO、稳定窗口和超时；真正恢复仍由外部 Oracle 判定。

## 6. IncidentEvent

事件包含 Incident FSM 的当前状态快照和单调 incident_version，供 API/UI 投影使用。type 枚举覆盖告警、工具、证据、诊断、提案、策略拒绝、审批、执行、验证、恢复、取消、关闭和通用状态迁移。

payload 是事件类型相关的脱敏对象，本任务不提前为每类事件发明平行 Schema。writer 后续负责 event_id/seq/incident_version、序号连续、hash 和事件 payload 的专项校验；reader 不信任客户端提交这些字段。

## 7. 测试设计

测试使用 `github.com/santhosh-tekuri/jsonschema/v6`；该模块已经以 v6.0.2 存在于根 go.mod 间接依赖中，本任务只提升为直接依赖。

- `TestValidExamples`：编译四个 Schema，验证全部有效样例。
- `TestExampleReferences`：验证 diagnosed/action 的 ev_01 与 EvidenceRef 样例一致。
- 表驱动负例：深拷贝有效 JSON，每次只做一个 mutation，确认 validator 拒绝。
- `TestClosedContracts`：对四个根对象分别添加未知字段并拒绝。
- 测试不访问网络、模型、集群或本机证据文件，raw_uri 只作为字符串验证。

## 8. 版本与兼容

封闭 Schema 下，新增字段也可能被旧 consumer 拒绝。因此 v1 在有真实消费者后冻结：字段新增、删除、改名、类型/语义变化都需要新 Schema 版本和双读/迁移证明。纯文档修正不改变实例契约；放松/收紧校验也必须做兼容评审。

本任务只建立初始基线，不声称已证明与未来版本兼容。

## 9. 回滚

删除 `contracts/`、文档索引项及 go.mod/go.sum 的直接依赖变更即可回滚。现有 CRD、执行、审批和 Eval 运行时不读取这些文件，无数据迁移和集群回滚步骤。
