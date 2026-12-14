# M0 执行计划

## 阶段 A：官方要求与环境锁

- [x] 审计本机资源、工具版本、kind 健康和既有测试证据。
- [x] 子智能体核对 SREGym/Stratus 与 RCAEval 官方文档，主会话复核关键结论并写入 research。
- [x] 将外部项目 clone 到 `.cache/external/`，记录实际完整 commit、许可证和官方命令来源。
- [x] 完善 Trellis context 并启动 M0。
- [x] 实现最小 preflight/锁表校验与 fake 单测；缺少前置条件必须非零退出且不生成通过报告。

验证：锁表与实际 HEAD 一致；篡改 commit、缺目录、错误工具和失败命令均有负例。

## 阶段 B：RCAEval 离线基线

- [x] 按锁定文档安装隔离依赖并获取声明的数据，记录官方 MD5、ZIP hash、manifest 和文件数。
- [x] BARO RE2-TT 前两个 case 严格 smoke 通过，原始 ranks/scores/hash 已归档；不外推为完整基线。
- [x] TraceRCA 前两个 case 服务级 smoke 通过，官方 Evaluator AC@1/3/5=0.5/1/1、Avg@5=0.8；指标级 not_supported。
- [ ] 跑通 BARO、CIRCA/RCD 中至少一个、TraceRCA/MicroRank 中至少一个，共三种方法；CIRCA 尚未通过，完整重跑仍未完成。
- [ ] 重跑验证，保存 ranks/scores、日志和退出状态。
- [ ] 生成 RCAEval 汇总；任一方法未跑通则保持 M0 未完成。

验证：三种不同方法均有原始输出和原生评分；结果可重跑；无标签泄漏和评分口径混用。

## 阶段 C：最近邻转换门

- [x] 选择 stromboli 与 AURA，实际 clone 并锁 commit/license。
- [x] 对六项能力做源码数据流证据，区分 covered/partial/missing/unverified。
- [x] 两者均未覆盖全部核心能力，extend_existing 条件未触发；裁决和差异证据已落盘。

## 阶段 D：SREGym 或正式降级

- [ ] continue：在合格独立环境执行 3 题×3 次，保留外部 Oracle 和成本。
- [x] degrade：已记录资源/健康阻断、未完成 G2/G5 和重开门，不运行不合格的活集群基线。
- [ ] 模型成本样本不足时保持 unresolved，不伪造 P50/P95 或公平比较。

## 阶段 E：裁决与提交

- [ ] 汇总 continue/degrade/extend_existing 裁决及后续任务影响。
- [ ] 运行 `make test-eval`、受影响测试/lint/build、密钥历史扫描和 diff 检查。
- [ ] 更新落地文档、Trellis 任务状态和证据路径。
- [ ] 每个完成的独立大步骤提交并推送当前分支；不在提交中包含 `.cache`、凭证或外部源码。

## 禁止实现

- 不重试时自动换模型、题目、数据集、集群或评分器。
- 不用空结果、部分结果、Mock 或上次成功结果覆盖本次失败。
- 不为了通过而降低 preflight、删除失败样本或跳过原始输出校验。
- 不预先建设通用插件系统、数据库、消息队列或新服务。

## 阶段 A 完成记录（2026-12-15）

- 两个只读研究子智能体分别核对 SREGym/Stratus 与 RCAEval；主会话重新获取关键官方文档、执行 ls-remote、实际 clone 并检查锁定源码。
- SREGym 实际 HEAD 为 `ffb0a1dcf2f0f8b57a3172d70c2cb0e730fd2159`，父提交中的 applications gitlink 为 `647cd5584632460c260019f85ab008b64a799ad3`；RCAEval HEAD/tag 1.12.3 为 `3c3e25f3f50a511beb777117b63ead4acb8fdf5a`。
- SREGym 状态为 deferred_environment，未安装、未初始化 submodule、未运行；RCAEval 状态为 cloned_not_run，未安装、未下载数据、未评分。
- 实现子智能体交付 `eval/external/verify_sources.py`、README 和 fake 单测；独立检查子智能体补受控 UTF-8 错误、symlink 越界与 CLI 失败回归。
- `python3 -m unittest eval.tests.test_verify_sources -v`：27 个测试通过。
- `python3 eval/external/verify_sources.py`：两个实际 clone 的 origin/HEAD/gitlink/license 全部匹配。
- `make test-eval`：53 个测试通过。
- `scripts/check-secrets.sh --history`：通过。
- 日志：`.cache/test-matrix/L0/verify-sources.log`、`.cache/test-matrix/L0/eval.log`。

本步只完成环境和来源锁。RCAEval 方法、Trace、最近邻、成本、SREGym 正式降级记录和 M0 最终裁决仍未完成。

## 阶段 B 准备门完成记录（2026-12-15）

- BARO 只读研究子智能体核对官方依赖、下载、工作目录、输出污染和 case 规则。
- 在首次安装前选择上游支持的 CPython 3.12.14，避免无编译器主机的 cp314 wheel 问题；CPU-only torch＋default 依赖安装成功，`pip check` 通过。
- 官方 `tests/test.py::test_basic` 1 passed；样本 721 行、58 列，hash 已记录。环境证据 `.cache/eval/external/rcaeval-setup-20261214T164845Z-84509/`。
- `rcaeval-requirements.lock` 固定 53 个第三方包，已逐行比对实际 freeze；本地 RCAEval editable 自身由源码锁固定。
- 初次 BARO 入口文档错误导致 ModuleNotFoundError，未执行 RCAEval；统一为 `python3 -m eval.external.run_rcaeval` 并加入口回归。
- 严格运行器初版 14 个测试后，独立只读审查发现脏源码、依赖漂移、数据内容、目录漂移和指标完整性风险；实现子智能体补齐所有前置校验。
- 来源验证新增 `git status --porcelain`；运行器要求精确 Python/依赖、数据 manifest/file_count、数据目录无链接/特殊文件、所选故障 Avg@5 标签完整且无重复。
- 数据 hash 使用流式读取，避免大文件一次性进入低内存主机。
- `python3 -m unittest eval.tests.test_verify_sources eval.tests.test_run_rcaeval -v`：51 个测试通过；完整 Eval 77 个测试通过。

官方 RE2-TT 数据仍在旧版 acquisition/smoke 进程下载，旧结果只用于取得和审查数据，不作为通过基线。真实 manifest 尚未锁入 sources.lock.json，严格重跑尚未发生，M0 阶段 B 仍未完成。
