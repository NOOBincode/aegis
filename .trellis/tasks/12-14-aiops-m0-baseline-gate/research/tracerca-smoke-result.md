# TraceRCA RE2-TT 两 case 服务级 smoke

日期：2026-12-15

## 真实数据门

两个 case 均通过：整数时间列、非负 duration、`startTime//1000 == startTimeMillis`、服务名无下划线、观测服务属于 metrics 候选、注入两侧非空、异常 operation 至少两个正常样本。

真实 `time` 列是 HH:MM，不能当 Unix 秒；单位交叉检查使用 startTimeMillis。inject_time.txt 的 Unix 秒只在适配边界显式乘 1,000,000。

- case1：1,143,435 spans；normal 574,468 / anomal 568,967；27 observed services。
- case2：838,936 spans；normal 417,128 / anomal 421,808；27 observed services。

## 结果

| case | operation ranks | ground truth 服务位置 |
| --- | ---: | ---: |
| ts-auth-service_cpu_1 | 101 | 3 |
| ts-auth-service_cpu_2 | 131 | 1 |

官方 Evaluator 服务级聚合：

- AC@1 = 0.5
- AC@3 = 1.0
- AC@5 = 1.0
- Avg@5 = 0.8

指标级为 `not_supported`，没有填 0 或把 method 当 indicator。

原始输出 `.cache/eval/external/tracerca-two-case-adapter-v2.json`，SHA-256 `bda7e31749dec690c9ae113ab54349ba651b19a285d672c98eaddb2045efb130`。提交内汇总 `eval/reports/m0-rcaeval-tracerca-re2-tt-smoke.json`。

## 一致性

- 两个 case 的 top10 operation 与直接锁定上游调用完全一致。
- 数据库 `-db` 服务名归一修复后，完整 operation_ranks 与第一次适配器结果逐项相同，service_metrics 完全相同。
- 锁定环境外部测试 33 个通过，含真实小 DataFrame 算法、单位、基线、输入不变、空/重复 ranks、官方 Evaluator 和 CLI 失败不产出。

## 边界

适配器本身不是完整 runner，不做来源/依赖/数据 preflight；本次真实数据已由 M0 数据锁和主会话前置验证。只跑两个 CPU case，不是完整 90 case，也不产生指标级、SREGym 或修复结论。CIRCA 仍在运行。
