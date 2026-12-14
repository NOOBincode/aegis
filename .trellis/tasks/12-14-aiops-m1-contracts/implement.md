# M1 契约基线执行计划

## 实施

- [x] 加载 Go/依赖/测试/安全规范，确认 validator API 与 go.sum。
- [x] 写 EvidenceRef、Diagnosis、ActionProposal、IncidentEvent v1 Schema。
- [x] 写有效 diagnosed、inconclusive、action、event 样例。
- [x] 写 validator 表驱动测试和跨样例引用检查。
- [x] 写 `contracts/README.md`，同步 `docs/README.md` 的落地文档入口。
- [x] gofmt/go mod tidy，只保留本任务依赖变化。

## 验证

- [x] `go test ./contracts`：有效样例与全部负例。
- [x] `go test ./...`：根 module 无回归。
- [x] `make test-unit`：逐 module L0 标准入口。
- [x] `make build`：逐 module 标准构建。
- [x] 根 module `golangci-lint run ./...`；若工具可用再运行 `make lint`。
- [x] `git diff --check` 与 `git status --short`，区分本任务和既有 dirty 文件。

证据保存到 `.cache/test-matrix/L0/contracts.log` 和对应标准命令日志；日志不提交。

## 审查重点

- 封闭 Schema 是否误伤明确要求的合法字段。
- ActionProposal 是否仍是待 Harness 检查的提案，未把策略判断搬进 Schema。
- 任何 query/payload 开放对象是否被误当作可执行命令入口。
- 测试是否真正 mutate 后失败，而非只验证 Schema 自身可编译。
- 文档是否只声明契约通过，不声明 Evidence Store/API/UI/真实写完成。

## 回滚点

实现错误可整体删除新增 `contracts/` 并还原本任务 go.mod/go.sum/docs 索引变化；既有用户 dirty 文件不做 checkout/reset。

## 完成记录（2026-12-15）

- `go test ./contracts`：通过，日志 `.cache/test-matrix/L0/contracts.log`。
- `go test ./...`：通过，日志 `.cache/test-matrix/L0/root-unit.log`。
- `make test-unit`：逐 module 通过，日志 `.cache/test-matrix/L0/unit.log`。
- `make build`：逐 module 通过，日志 `.cache/test-matrix/L0/build.log`。
- `make lint`：12 个 module 均 0 issues，日志 `.cache/test-matrix/L0/lint.log`。
- `go mod tidy && go mod verify`：通过；validator 版本未变化。
- `make check-skills`：结果 pass；工具仍输出既有 lock computedHash canonicalization HASH_WARN。
- `git diff --check`：通过。
- Trellis context validate：implement/check 各 6 条，校验通过。

### 安全审查

结论：契约切片审查通过，不构成任何真实写或 Runtime 准入。

- `evidence.schema.json`：递归拒绝命令字段，强制脱敏与不可信标记；文件路径根目录约束已明确留给 Evidence Store。
- `diagnosis.schema.json`：diagnosed 的证据和选择要求、inconclusive 的 null 选择均有正负例。
- `action_proposal.schema.json`：只有单一类型化提案，未增加执行入口；审批、爆炸半径、前置状态和验证字段完整。compensation=none 的 L2 可恢复性边界已写清。
- `incident_event.schema.json`：只定义 envelope；writer 独占 seq/version/hash，客户端不能借 Schema 获得权威写能力。
- `contract_test.go`：使用嵌入合成数据，无网络、模型、集群或本机证据读取。
- `go.mod`：已有间接 validator 提升为直接依赖，Apache-2.0，无版本升级。

I1/I2：无模型参与决策或热路径；I3：无任意写工具；I4：证据信任与脱敏入契约；I5：保留既有 L2 可恢复性门；I6：定义事故 envelope 但未宣称完整回放；I7：爆炸半径必填；I8：无 prompt/真实模型变更；I9：所有权与前置状态必填，实际检查仍在 L2；I10：结构非法输入 fail-closed，运行恢复行为未改变。

本切片没有新运行组件或真实写工具，威胁模型无需新增攻击面。后续 local API、Evidence 原文读取和 rollout_undo 子任务必须分别更新威胁模型并执行对应红队测试。

### 未运行范围

未运行 kind/envtest、完整 L1–L7、真实模型、Playwright 或任何集群写。本任务只验收 L0 契约与标准本地构建/lint，不替代后续阶段门。
