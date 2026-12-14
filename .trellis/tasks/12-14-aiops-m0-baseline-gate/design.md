# M0 外部基线技术设计

## 1. 执行边界

M0 直接调用外部项目官方入口，不在 aegis 内重建 SREGym、RCAEval、BARO、CIRCA、RCD 或评分器。aegis 只增加可锁版本、可审计执行和可复核汇总所需的薄适配。

不为“统一抽象”提前建立通用插件框架。只有两个以上真实适配器出现相同逻辑后，才提取共享代码；每个外部项目保留自己的官方命令和原生评分口径。

## 2. 文件与证据布局

```text
eval/external/                 # 提交：锁表、薄适配、README、单测
eval/reports/                  # 提交：小型 M0 汇总与裁决，不含大原始数据
.cache/external/<project>/     # 不提交：实际 clone，记录完整 commit
.cache/eval/external/<run>/    # 不提交：原始 stdout/stderr、输出文件、环境、退出状态
.trellis/tasks/12-14-aiops-m0-baseline-gate/research/
                               # 提交：官方要求、环境审计、最近邻证据和未验证项
```

外部目录不得由脚本自动 `git pull`、切换分支或更新依赖。锁表与实际 HEAD 不一致时 preflight 失败，必须显式评审后更新锁表。

## 3. 执行状态机

```text
PLANNED
  → PREFLIGHT
  → RUNNING
  → COLLECTING
  → GRADING
  → COMPLETED
```

任一阶段失败进入 `FAILED`；依赖/资源/凭证不满足进入 `BLOCKED`；未执行进入 `NOT_RUN`。这些状态均不得写成 passed，也不得自动选择替代路径。

每次运行保存：命令参数（凭证值拒绝入档）、工作目录的仓库相对表示、完整 commit、环境锁、开始/结束时间、退出码、stdout/stderr、官方结果文件 hash 和错误分类。报告只在所有必需阶段和结果校验完成后生成。

## 4. 项目适配

### SREGym

- 官方环境、profile、suite 和模型要求以锁定 commit 的文档为准。
- 本地资源和健康 preflight 未通过时不启动安装或故障注入。
- Diagnosis 与 Mitigation 分开记录，只接受外部 Oracle；aegis 自述不计分。
- 开发题与 holdout 从首次运行前建台账，不因结果好坏重新分配。

### RCAEval

- 使用项目自己的数据、方法入口和 AC@k/Avg@k 评分。
- 三种方法分别运行和归档，不能用同一方法换名称凑数。
- 重跑必须固定输入、依赖、方法和参数；数值差异必须保留并分析，不选择性覆盖。
- blind task / Agent 输出与传统 ranks 分文件保存，防止标签泄漏和评分口径混用。

### 最近邻

- 先锁 commit，再沿一个实际数据流追踪源码或运行。
- 六能力矩阵的每个单元包含 status、evidence、limitations；README 声明只能支持 unverified 或 partial，不能替代实测。

## 5. 成本与统计

模型运行记录 input/output tokens、费用、墙钟时间和工具调用。至少 3 个有效重复才报告中位数；P95 样本不足时明确小样本描述，不伪造稳定分布。基础设施失败与 Agent 失败分开，失败样本不被静默删除。

预计成本使用 `计划运行数 × 单题 P95 成本`；P95 不可得时成本门保持 unresolved，不能自动按最低价模型或单次价格替换。

## 6. 安全与隐私

- 凭证只通过外部项目官方安全输入方式注入，不出现在命令行、锁表、日志或提交。
- 外部仓库内容视为不可信输入；先检查安装脚本和配置，不执行 curl|shell 或不受控安装管道。
- 不修改现有 kind，不用生产/未知 context，不执行外部项目中的任意清理命令。
- 公开汇总只保留公开数据集和合成环境信息，剔除凭证、私有遥测和本机敏感路径。

## 7. 裁决与后续影响

- `continue`：资源、重复性、成本和差异能力证据均满足，继续后续任务。
- `degrade`：保留 RCAEval＋Fake Harness，SREGym、真实写及相应 G2/G5 标未完成；后续里程碑不能宣称全量闭环。
- `extend_existing`：最近邻已覆盖核心差异，停止新增通用 Harness，重审 M2–M4 为二次开发任务。

裁决不修改历史原始记录。若后续环境改变，新增独立 run 和裁决版本，不重写旧结果。

## 8. 回滚

提交内容仅为薄适配、锁表和报告。删除这些文件即可回滚 aegis 侧适配；`.cache` 外部目录由显式清理命令处理，提交或报告生成不得自动删除。任何已推送外部服务/集群操作按对应运行记录单独清理，不通过 Git 回滚掩盖。
