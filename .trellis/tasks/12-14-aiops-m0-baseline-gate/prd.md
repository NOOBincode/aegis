# M0 外部基线与最近邻决策门

## Goal

用可复核的外部环境、原始运行记录和最近邻能力证据，决定后续继续自研、降级到 RCAEval＋Fake Harness，或转为现有项目二次开发；在裁决前不扩大通用 Harness，也不形成性能优越性结论。

## Requirements

1. 所有外部项目记录官方 URL、实际获取的完整 commit、获取日期、许可证和版本来源；禁止使用“latest/main 当前版”代替锁定值。
2. 外部源码、依赖、数据和大日志放 `.cache/external/` 或 `.cache/eval/`；仓库只提交薄配置、锁表、台账和经检查的汇总证据。
3. 运行前记录 CPU、内存、磁盘、工具链、集群健康、Python 与外部项目声明的兼容要求。任何前置条件不满足即标记 blocked/not_run，不执行后续阶段。
4. SREGym 活集群路径按官方锁定文档执行。开发计划为 3 个 Lite 问题、每题 3 次，记录题目、profile、模型精确版本、工具、原始输出、Diagnosis/Mitigation Oracle、时延和成本。
5. 当前主机资源或集群健康不满足时，不直接运行 SREGym；正式降级必须明确列出未满足的 G2/G5、真实写限制和重新开启条件。
6. RCAEval 路径至少跑通 BARO、CIRCA 或 RCD、一个 Trace 方法共三种传统方法；每种方法保留官方命令、数据版本、原始 ranks/scores 和可重跑证据，不混用服务级与字段级指标。
7. RCAEval blind task / LLM Agent 只作为独立基线记录；缺少合法模型配置时标 not_run，不生成成本、准确率或公平比较结论。
8. 最近邻从 stromboli、AURA、HolmesGPT 中选至少两个，按类型化动作、写前复核、所有权冲突、审批单次/TTL/幂等/恢复、验证窗口/外部 Oracle、SREGym 黑盒接入六项标 covered/partial/missing/unverified。
9. 每项最近邻结论必须指向实际运行证据或锁定源码路径；仅阅读 README 的能力不能标为已验证覆盖。
10. 汇总单题 P50/P95 成本与方差；没有足够重复样本时报告 insufficient_data，不用单次值冒充 P95。
11. 所有命令失败、超时、缺依赖、缺数据和评分错误均保留原始状态并非零退出；禁止自动换题、换数据集、换模型、换集群、换评分口径或省略失败样本。
12. 不读取或提交真实 API key，不把外部原始遥测、凭证、绝对本机路径或大体积数据写入公开文档。
13. 最终裁决只能是 continue、degrade、extend_existing 之一，并由证据表支撑。degrade 的交付名必须是“RCAEval＋Fake Harness（SREGym/真实写未完成）”，extend_existing 必须触发后续 Trellis 任务重审。

## Acceptance Criteria

### 环境与可复现性

- [x] 本机环境审计和外部项目官方要求已落盘，工具版本漂移与集群异常有明确处置。
- [x] 外部源锁表来自实际 clone/fetch 的完整 commit，离线重取可验证一致。
- [ ] 每个运行阶段都有 preflight、原始日志、退出状态和机器可读结果；失败不会生成通过报告。

### 外部基线

- [ ] continue 路径：SREGym 3 题×3 次和 RCAEval 三方法均有完整原始结果，成本/方差可计算。
- [ ] degrade 路径：SREGym 未运行原因和重开门完整，RCAEval 三方法有可重跑结果；不得宣称 G2 三类基线或真实修复闭环完成。
- [ ] 每个纳入汇总的运行均可追溯到锁表和原始输出；失败/超时保留在分母或明确的基础设施分类中。

### 最近邻与裁决

- [x] 至少两个最近邻的六能力矩阵有锁定证据，未验证项没有被打成已覆盖。
- [x] 路线裁决为 degrade：RCAEval＋Fake Harness；选择理由、被否决选项、G2/G5 影响和重开门已记录，M0 基线验收仍继续。
- [x] 最近邻未覆盖全部差异能力，未触发停止通用 Harness 或转二次开发。

### 质量门禁

- [x] 新增 Python/脚本有标准库 fake 单测，覆盖前置失败、命令失败、缺输出、非法结果和禁止静默兜底。
- [x] 阶段 A 的 `make test-eval`、真实锁校验和 `scripts/check-secrets.sh --history` 通过；后续阶段继续执行受影响门禁。
- [ ] 研究、锁表、台账和裁决已同步到落地文档；未运行项和无法验证项明确可见。

## Notes

- M0 是决策门，不以“运行了很多项目”为完成标准。
- 本任务不实现 Evidence Plane、Incident FSM、本地 API、Web 或新写工具。
- 当前环境审计见 `research/environment-audit.md`；外部官方研究与本机实测分开保存。
