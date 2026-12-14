# M0 路线裁决：降级到 RCAEval＋Fake Harness

日期：2026-12-15

## 裁决

`degrade`

主线转为 **RCAEval 离线基线＋现有 Fake Harness**。SREGym 活集群、真实模型成本对照和 M3b 真实写不在当前主机继续推进，重新开启条件见下文。

该裁决是路线选择，不代表 M0 已归档：RCAEval 三方法、Trace 方法、严格 BARO 成绩和成本字段仍需完成或明确 unresolved。

## 证据

### 不继续当前 SREGym 环境

- 官方 Lite 最低 8 vCPU/16 GB/100 GB；本机 6 vCPU、约 13.65 GiB，磁盘满足。
- 官方要求 Helm ≥4.0、inotify 1024/1048576、独立四节点拓扑；本机 Helm 3.22、128/524288，现有三节点 aegis 集群且有控制面 CrashLoopBackOff。
- kubectl client 1.37.1 与 server 1.31.0 漂移，不符合本仓版本纪律。
- svelte 改变可观测信息，不能与 full 比较；autosubmit/Oracle 验证不是 Agent baseline。
- 因此不在现有主机安装或运行 SREGym，不通过降低前置条件制造成绩。

证据：`environment-audit.md`、`sregym-official.md`。

### 不转最近邻二次开发

- stromboli 只有 Fly 类型化动作，虽有 TTL/原子认领，但无 K8s resourceVersion、字段所有权、Unknown 对账和 SREGym。
- AURA 有通用 MCP/HITL/持久化审批/wait_for，但无类型化 K8s 写前置、所有权、实际副作用恢复和 SREGym。
- 扩展任一项目都需要新增多个核心子系统，不属于低成本薄适配。

证据：`nearest-neighbor-matrix.md`。

## 影响范围

1. 保留 M2 Evidence Plane、只读双端和 M3a Fake Harness 的后续评审；真实写 M3b 在 SREGym/独立合格环境和外部 Oracle 重开前不得宣称完成。
2. G2 的 SREGym-Lite Agent baseline 和 G5 的真实动作闭环当前未完成，不能用 RCAEval 或 envtest 替代。
3. RCAEval 结果必须标出低于官方推荐 8 核/16 GB 的资源偏差；离线分数不能推断活集群诊断或修复成功率。
4. 无模型时 LLM RCA baseline、token 成本和 P50/P95 保持 not_run/unresolved，不生成 0 成本或公平比较结论。
5. 后续发布名称必须带“离线/Fake”边界；不得使用“全量 AIOps 闭环”或“生产可用”。

## 重新开启 SREGym/真实写的条件

- 独立主机至少 8 vCPU/16 GB，推荐 16/32；
- Helm ≥4.0、inotify 1024/1048576、kubectl 版本对齐；
- 官方支持的独立四节点 kind 或 SSH/root Linux 集群；
- 明确 Agent/judge 模型、预算、凭证安全输入和至少 3 题×3 次计划；
- 外部 Oracle、失败样本、成本和原始轨迹完整；
- M3a 全部确定性安全门通过后，才重新评审真实写。

## 未完成项

- RE2-TT 官方数据仍在下载/校验，BARO 严格成绩尚未产生。
- CIRCA/RCD 和 TraceRCA/MicroRank 尚未完成；Trace 不能用其他方法替代。
- RCAEval blind-task LLM baseline 与成本没有运行。
- 因此 M0 任务保持 in_progress，父任务保持 active。
