# SREGym 官方要求与本机裁决

核验日期：2026-12-15

## 锁定来源

- 官方仓库：https://github.com/SREGym/SREGym
- 实际 clone：`https://github.com/SREGym/SREGym.git`
- HEAD/main：`ffb0a1dcf2f0f8b57a3172d70c2cb0e730fd2159`
- commit 时间：`2026-12-09T20:50:27-05:00`
- `SREGym-applications` gitlink：`647cd5584632460c260019f85ab008b64a799ad3`
- License：MIT，`LICENSE.txt` SHA-256 `c71e7a54574335adc1d33786d46f69350561ad2645444c4a99faea0fde56cfb2`
- 官方文档：[README](https://github.com/SREGym/SREGym/blob/ffb0a1dcf2f0f8b57a3172d70c2cb0e730fd2159/README.md)、[SREGym-Lite](https://github.com/SREGym/SREGym/blob/ffb0a1dcf2f0f8b57a3172d70c2cb0e730fd2159/docs/SREGym-Lite.md)

子智能体最初报告的 submodule 远端 HEAD 与实际父仓库 gitlink 不同；锁表采用实际 clone 后 `git rev-parse HEAD:SREGym-applications` 的值。这证明必须锁父提交与 gitlink，不能记录一个独立“最新子模块”。

## 官方前置条件

| 项目 | 官方要求 | 本机 |
| --- | --- | --- |
| Lite 最低硬件 | 8 vCPU、16 GB、100 GB | 6 vCPU、约 13.65 GiB、910 GB 可用；CPU/内存不满足 |
| Lite 推荐硬件 | 16 vCPU、32 GB、200 GB | 不满足 |
| 软件 | Python ≥3.12、Docker、kind、kubectl、Helm ≥4.0、uv | Python/Docker/uv 可用；Helm 3.22.0 不满足 |
| inotify | instances=1024、watches=1048576 | 128 / 524288，不满足 |
| kind | 1 control-plane＋3 workers，官方专用设置 | 现有 aegis 为 1＋2、K8s 1.31，且控制面组件异常 |
| 模型 | 正常 Agent baseline 需要 provider 或容器可达本地模型 | 未取得可用配置证据 |

## suite/profile 与文档漂移

- 锁定源码 `sregym/conductor/problem_sets.py` 的 `SREGYM_LITE_PROBLEMS` 实际有 17 项，Lite 文档也列 17 项。
- 同一 commit 的根 README 仍写“21 representative problems”。这是上游文档漂移；运行必须记录实际源码问题列表和题目 ID，不能只引用 README 数量。
- `--profile full` 是标准可比较栈；`svelte` 会改变可观测信息，官方明确其结果不能与 full 比较，只用于本地迭代。
- 不用 svelte、单阶段或 noop 结果冒充完整 Lite baseline。

## 零模型边界

官方环境验证、Oracle 验证和 autosubmit 空答案负对照可以不需要正常 Agent 模型，但它们不产出有竞争力的 Agent 诊断/缓解 baseline。正常 Stratus 运行仍需模型与相应凭证，judge 默认复用模型。

## 裁决

当前 SREGym 状态为 `DEFERRED_ENVIRONMENT`，不进入安装、故障注入或评分。重新开启必须同时满足：

1. 独立主机至少 8 vCPU/16 GB，推荐 16/32；
2. Helm ≥4.0，inotify 达到官方值；
3. 修正 kubectl 版本漂移；
4. 使用官方四节点独立 kind 或官方支持的 SSH/root Linux 集群；
5. 准备明确的 Agent/judge 模型和预算；
6. 再验证锁定 commit、gitlink、依赖锁与节点镜像 digest。

本次仅 clone 和读取，没有初始化 submodule、安装依赖、修改集群或运行题目。

研究由子智能体完成官方路径初查，主会话重新 Fetch 官方 README/Lite、执行 `git ls-remote` 并实际 clone 复核关键结论。
