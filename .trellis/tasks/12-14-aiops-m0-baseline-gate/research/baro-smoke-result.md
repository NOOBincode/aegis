# BARO RE2-TT 两 case 严格 smoke

日期：2026-12-15

## 结果

`passed`（仅 two_case_smoke）

- 源码：RCAEval `3c3e25f3f50a511beb777117b63ead4acb8fdf5a`
- Python：3.12.14；依赖锁 hash `ab358bd382471bd4aacd348fc060525fcd8f938aeec520fe18effc8953940097`
- 数据：Zenodo record 14590730，1080 文件，manifest `6b580471da03693441ba62e497ddad566dd2ed40ea6cdfce40eb015eea324104`
- ZIP：2801345134 bytes，官方 MD5 `a7fbcd1ada406067dcc50771ae398408` 匹配，SHA-256 `6706311d2c00d9f5a335f73f6a11f4ad4417522abed7e7ee8c88b8e898088805`
- 官方命令形状：`python main.py --method baro --dataset re2-tt --length 20 --test`
- 输入完整性：90 case；实际执行/输出：排序后的前 2 个 case
- 输出：`ts-auth-service_cpu_1.json`、`ts-auth-service_cpu_2.json`
- 服务级 `Avg@5-CPU = 0.5`
- 原始 stdout：`--- Evaluation results ---`、`Avg@5-CPU: 0.5`、`Avg speed: 0.2`
- stderr 只有 2/2 tqdm 进度，没有 fallback/Traceback。
- 严格 runner 总耗时 94.582 秒，包含数据/来源校验、22 GB copy、官方命令和结果校验，不能当作算法时延。

## 原始证据

`.cache/eval/external/baro-re2-tt-strict-test-20261214T181742Z-152169/`

包含 metadata、summary、stdout/stderr、完整数据副本和两份 result JSON。提交内小型汇总：`eval/reports/m0-rcaeval-baro-re2-tt-smoke.json`。

## 前置失败与修复

- 首次严格运行未执行主命令：preflight 未识别 pip freeze 的 editable VCS URL。
- 修复只识别精确 `git+https://github.com/phamquiluan/RCAEval.git@<锁定commit>#egg=RCAEval`，错误 commit 仍被拒绝；31 个专项测试通过。
- 没有用忽略所有 editable 行的方式绕过。

## 限制

本结果不是 90 case 完整 BARO 基线，只覆盖前两个 CPU case，不能外推完整 RCAEval 成绩、SREGym 或真实修复能力。主机低于 RCAEval 推荐 8 核/16 GB。CIRCA、Trace 和完整重跑仍未完成。
