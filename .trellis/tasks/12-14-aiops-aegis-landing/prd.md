# AIOps 学习与 aegis 落地改造

## Goal

基于 `AIOps学习与aegis项目实施方案.md`，保留并复用现有 K8s 安全操作链路，以可独立验收的 Trellis 子任务交付证据约束诊断、事故 Harness、统一本地 API、CLI/Web 双客户端和外部评测。

## Requirements

1. 盘点代码事实，形成当前状态、目标状态、差距和优先级，不依据过期“骨架期”描述判断。
2. 将 26 周方案映射为父子任务，每个子任务有独立产物、前置门和验证口径。
3. 保留现有架构不变量：Agent 不是安全边界；controller 独占 ChangeRequest status 和 K8s 写执行；journal 不成为恢复权威。
4. 新增 Incident 与 ChangeRequest 的明确关联，避免事故状态和执行状态相互替代。
5. 先冻结语言中立契约，再实现 Evidence Plane、API、CLI、Web 和 Agent。
6. M0 外部基线/最近邻转换门与契约补救可并行；外部决策未通过前不得扩大通用 Harness 或宣称优势。
7. 当前首批实施只交付四个 v1 JSON Schema、样例、负例和兼容测试，不扩大为整个平台一次性重写。
8. 保留工作区既有未提交修改，不回滚、不覆盖、不将其纳入本任务提交。
9. 所有完成声明必须有本次运行证据；未运行的集群、真实模型和测试等级明确记录。

## Acceptance Criteria

- [x] 创建父任务和八个独立子任务，归属与执行顺序已落盘。
- [x] `docs/aiops-implementation-plan.md` 包含差距、目标架构映射、阶段门、当前切片和降级口径。
- [x] 详细代码证据写入父任务 `research/current-state-gap.md`。
- [x] 首个 `12-14-aiops-m1-contracts` 子任务完成自身验收。
- [ ] Evidence Plane、双端只读、Fake Harness、rollout_undo、实验和发布子任务分别验收。
- [ ] G1–G7 和最终双端一致性、安全、外部 Oracle、复现要求均有原始证据。
- [ ] 最终集成检查覆盖所有受影响 module 和测试等级，再决定父任务归档。

## Notes

- 父任务当前只直接拥有路线文档和最终集成审查，实际代码由子任务拥有。
- 全量范围是多里程碑工作；首批契约通过不代表整个父任务完成。
- 若 M0 正式降级，交付名改为“双端只读诊断＋Fake Harness”，真实写相关验收标 N/A。
