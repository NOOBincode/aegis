# 父任务执行计划

## 已完成规划

- [x] 读取实施方案、Agent.md、Trellis workflow 和项目规范。
- [x] 盘点现有 CRD、写状态机、journal、scan、CLI、Agent、Eval 和文档。
- [x] 根 module 基线：`go test ./...` 通过（2026-12-14）。
- [x] 创建八个独立子任务并写入差距/落地文档。

## 首批实施：M1 契约基线

- [x] 完善并校验 `12-14-aiops-m1-contracts` 的 prd/design/implement/context。
- [x] 启动该子任务，交付四个 v1 Schema、样例和负例。
- [x] 运行 `go test ./contracts`、根 module 测试、逐 module `make test-unit` 和受影响 lint/build。
- [x] 更新文档索引、任务证据和规范判断。
- [x] 用户确认提交并推送；实现提交为 `0b52010`，任务归档提交为 `653e375`。

回滚点：本切片只新增 `contracts/` 与文档，并将已有间接 JSON Schema 依赖提升为直接依赖；回滚不影响现有运行路径。

## 后续独立任务（未启动）

- [ ] M0：阶段 A 环境/来源锁已完成；继续 RCAEval、最近邻与成本门，若转二次开发则重审后续范围。
- [ ] M2 Evidence Plane：先通过引用、盲区、RBAC 和预算测试。
- [ ] M2 local API＋CLI/Web 只读：先通过 Fake Incident 双端一致性与 SSE 恢复。
- [ ] M3a Fake Harness：所有确定性安全门通过后，才允许 M3b。
- [ ] M3b rollout_undo：只在现有唯一执行面落地，外部 Oracle 判恢复。
- [ ] M4 实验和 Eval UI：保留全部原始结果、负结果和成本。
- [ ] M5 学习与发布：新用户复现和双端演示通过。

## 最终集成审查

- [ ] 八个任务验收证据完整，无未完成的前置门。
- [ ] 全量受影响 Go modules、Python、Web、API 契约和 Playwright 标准命令通过。
- [ ] 完整 L3/L4/L6/L7 按最终发布声明运行；未运行项阻止相应完成声明。
- [ ] 更新父任务差距表为验收后状态，并记录继续/降级/停止裁决。

## 验证边界

当前阶段不运行真实模型、不操作真实写、不部署 Web，不以根 module 单测代替完整 L0–L7。既有未提交文件不属于本任务提交批次。
