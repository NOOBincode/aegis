# TraceRCA 最小适配规划（未实施）

日期：2026-12-15

## 选择

优先 TraceRCA，不选 MicroRank。TraceRCA 只需要一张 span 表和一次排序；MicroRank 还需要 trace/span/parent 图、PageRank 和更多内部一致性处理，锁定源码存在额外静态缺陷。

本规划来自只读 plan 子智能体，主会话尚未用真实 trace 验证，不据此宣称 Trace 可运行。

## 可复用与不可伪造的边界

- 直接调用锁定 `RCAEval.e2e.tracerca.tracerca`，不复制、不修改、不 monkeypatch 上游算法。
- 复用官方 `service_ranks`、`Node`、`Evaluator` 计算**服务级** AC@k/Avg@k。
- TraceRCA 只返回 operation 排名，没有指标语义；指标级结果必须 `not_supported`，不能填 0、调用 indicator_ranks 或把 method 当 indicator。
- 如果验收强制要求 Trace 指标级分数，停止实现并保持 blocked，不换方法或数据集。

## 适配器必须拥有的契约

1. 外部 inject_time 只接受 Unix 秒整数，在唯一边界显式乘 1,000,000；禁止自动猜单位。
2. span 的 `time` 为秒、`startTime/duration` 为微秒，交叉验证时间关系；缺列、NaN/Inf、负 duration、非整数、错单位全部失败。
3. 保留上游边界：end < inject_time_us 为正常，end == inject_time_us 属于异常。
4. 正常/异常分区均非空；异常 operation 必须有至少两个正常样本和有限统计基线。
5. 服务名必须精确属于 metrics 候选集合；不建别名、不模糊匹配、不删除未知服务 case。
6. 深拷贝 DataFrame 后调用上游，避免上游原地加列污染输入。
7. 上游异常、空 ranks、重复/未知 operation 都失败，不生成默认排名。

## 服务级评分

- 用官方 `service_ranks` 将 operation 按首次出现去重为 service 排名。
- case 分母在运行前固定，真实服务不在 trace 候选集时保留 case 并记 answer_in_candidates=false，不删样本。
- 不补未出现服务、不填充 top-k、不按排名长度猜候选数。
- 指标级字段显式 null/not_supported，下游若要求数字则失败。

## 实施前置门

先在真实 RE2-TT 上只做只读 schema/单位/服务名/基线检查。若需要修改上游算法、逐 case 调乘数、别名表、跳过缺 trace case 或补造基线，立即停止。

通过后才允许：

1. 写独立 `rcaeval_trace_adapter.py` 与合成 DataFrame 单测；
2. 写独立严格 runner，不把 Trace 混入 BARO；
3. 所有固定 case 成功才生成服务级通过报告；
4. 至少一个真实 case 与直接上游调用 ranks 完全一致，重跑 hash 稳定；
5. 失败保留原始记录，不用 CIRCA/RCD/BARO 替代 Trace。

## 当前状态

仅规划，未写适配代码、未跑真实 trace、无任何 Trace 分数。
