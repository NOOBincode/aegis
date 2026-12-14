# 外部源锁与校验

本目录保存 M0 外部源码的薄锁表 `sources.lock.json` 与只读校验脚本 `verify_sources.py`。

## 当前状态（2026-12-15）

- SREGym：`deferred_environment`（本机资源、Helm、inotify、kubectl 与集群健康不满足；未安装、未运行）。
- RCAEval：隔离环境、53 个第三方依赖锁、官方 `test_basic`、BARO 和 TraceRCA 两 case smoke 已通过；TraceRCA 服务级 AC@1/3/5=0.5/1/1、Avg@5=0.8。完整 90 case 和 CIRCA 尚未完成。
- stromboli / AURA：实际源码锁和六能力矩阵已完成，均为 `source_reviewed_not_run`；两者都不能低成本覆盖 aegis 核心差异，未触发转二次开发。
- 锁表中的 commit、gitlink 与许可证 hash 是**来源锁定值，不是 baseline 结果或运行通过证据**。不得把两者混用。

锁表只校验 `projects` 中的源码克隆；`datasets` 仍为 `locked_not_downloaded`，不在本脚本校验范围内。

## 获取与检出（人工执行）

脚本本身不会 clone、fetch、checkout 或 pull。首次或重建 `.cache/external/` 时由人工显式执行：

```bash
mkdir -p .cache/external

git clone https://github.com/SREGym/SREGym.git .cache/external/SREGym
git -C .cache/external/SREGym checkout --detach ffb0a1dcf2f0f8b57a3172d70c2cb0e730fd2159

git clone https://github.com/phamquiluan/RCAEval.git .cache/external/RCAEval
git -C .cache/external/RCAEval checkout --detach 3c3e25f3f50a511beb777117b63ead4acb8fdf5a
```

SREGym 的 `SREGym-applications` gitlink 通过父提交对象 `HEAD:SREGym-applications` 校验，不需要初始化 submodule。

## 校验

```bash
# 校验默认锁表 eval/external/sources.lock.json 与 .cache/external/
python3 eval/external/verify_sources.py

# 运行 fake runner 单测（不访问网络，也不读取真实外部 clone）
python3 -m unittest eval.tests.test_verify_sources -v
```

脚本对每个项目执行无 shell 的只读 git 命令，超时 30 秒：

```text
git -C .cache/external/<directory> remote get-url origin
git -C .cache/external/<directory> rev-parse HEAD
git -C .cache/external/<directory> rev-parse HEAD:<gitlink-path>
git -C .cache/external/<directory> status --porcelain
```

同时比对许可证文件 SHA-256。任何缺目录、非法锁表、命令失败/非 0/空输出、origin/HEAD/gitlink/许可证 hash 不一致、许可证路径越界或工作树不干净（`status --porcelain` 非空，包括未跟踪文件）都会抛出异常，CLI 打印错误并以非零退出；不会自动修复、重试、换路径/URL/commit 或忽略失败项目。`git status` 默认不列出被 `.gitignore` 忽略的文件，但本流程仍要求所有运行输出都放在独立 `run_dir`（位于 `.cache/eval/external/`），不得在外部 clone 内产生运行产物或改动工作树。

## 更新锁表

锁表**不允许由脚本自动更新**。上游变更时必须人工评审实际 clone/commit、gitlink 与许可证 hash 后，显式修改 `sources.lock.json` 并提交；本脚本只负责发现漂移。

## RCAEval 隔离依赖锁

`rcaeval-requirements.lock` 是本次 CPython 3.12.14 实际 `pip freeze` 的第三方精确版本；RCAEval 自身仍由 `sources.lock.json` 固定，不把 editable 本机路径写入依赖锁。重建时从 aegis 仓库根显式执行：

```bash
AEGIS_ROOT="$PWD"
cd .cache/external/RCAEval
uv venv --python 3.12 --seed env
env/bin/python -m pip install --upgrade pip
env/bin/python -m pip install torch==2.15.0+cpu \
  --index-url https://download.pytorch.org/whl/cpu
env/bin/python -m pip install \
  -r "$AEGIS_ROOT/eval/external/rcaeval-requirements.lock" \
  --extra-index-url https://download.pytorch.org/whl/cpu
env/bin/python -m pip install -e . --no-deps
env/bin/python -m pip check
```

选择 3.12 是因为锁定依赖注明 scikit-network 无 CPython 3.14 wheel，而上游 CI 明确支持 3.12；不是运行失败后的版本回退。依赖锁变更必须单独评审，不允许运行器自动升级或降级。

## RCAEval BARO/CIRCA 严格运行器（`run_rcaeval.py`）

只支持锁定的 BARO 与 CIRCA 方法（`--method {baro,circa}`，默认 `baro`）及被审计的 `re2-tt` / `re2-ob` 数据集，不提供插件化、动态导入、自动重试、自动安装/下载依赖或方法/数据集/Python 回退。两种方法共用同一来源锁、环境 preflight、数据锁/manifest 和输出校验。当前仅完成 runner 支持，**真实 CIRCA 尚未运行**；CIRCA 失败时会直接 failed，不会自动回退到 BARO、换数据集或删除 case。运行前必须满足：

- 来源锁校验通过（含项目 `directory == RCAEval` 与工作树干净，不能用忽略文件藏运行产物）；
- `.cache/external/RCAEval/env/bin/python` 与 `.cache/external/RCAEval/main.py` 存在，命令保留 venv Python 路径，不解析其最终符号链接；
- `eval/external/sources.lock.json` 中存在与 CLI 数据集对应的 Zenodo 条目（`re2-tt` → `rcaeval-re2-tt-zenodo`，`re2-ob` → `rcaeval-re2-ob-zenodo`），且 `record` 为 `14590730`、`manifest_sha256` 为 64 位小写 hex、`file_count` 为正整数；缺条目或字段即失败，不自动补锁；
- 显式 preflight（无 shell runner，单命令超时 30 秒）：解释器版本必须为 `3.12.14`；`python -m pip freeze` 排除 editable RCAEval 自身后必须与 `eval/external/rcaeval-requirements.lock` 的非注释行精确有序一致，任何退出码非 0、超时或输出漂移都直接失败且不启动主命令。

`python_version` 与 requirements lock 的 SHA-256 写入本次 `metadata.json` / `summary.json`。

```bash
# run_dir 必须是不存在的新目录；示例为相对仓库路径
python3 -m eval.external.run_rcaeval \
  --dataset re2-tt \
  --run-dir .cache/eval/external/baro-re2-tt-<run-id> \
  --length 20

# 官方 smoke（输入仍需完整 90 case，输出仅校验排序后的前 2 个 case）
python3 -m eval.external.run_rcaeval \
  --dataset re2-ob \
  --run-dir .cache/eval/external/baro-re2-ob-test-<run-id> \
  --length 20 --test

# 显式复用已解压且已锁定的 RE2 数据目录（不会自动寻找旧 run）
python3 -m eval.external.run_rcaeval \
  --dataset re2-tt \
  --run-dir .cache/eval/external/baro-re2-tt-reuse-<run-id> \
  --data-source .cache/eval/external/<unpacked-re2-tt> \
  --length 20

# CIRCA（仅 runner 支持，真实 CIRCA 尚未运行）
python3 -m eval.external.run_rcaeval \
  --method circa \
  --dataset re2-tt \
  --run-dir .cache/eval/external/circa-re2-tt-<run-id> \
  --length 20
```

`--data-source` 只在显式提供时使用，source 必须是已存在且不是 symlink 的普通目录（内部也不允许 symlink 或特殊文件）。主命令前先用 `_dataset_manifest` 校验 source 的 manifest 与文件数必须与本次 dataset lock 完全一致，再用标准库 `shutil.copytree` 复制到本次新 `run_dir` 的 `DATASET_DIRS[dataset]` 目标；目标必须事先不存在、父目录由本次创建，不硬链接、不移动、不修改源。复制后与 main 执行后都会重新校验 `run_dir` 内 manifest，复制错误或运行期间数据变化均失败并保留现场。未提供 `--data-source` 时保持官方 downloader 路径，不自动切换或搜索旧 run。`metadata.json` / `summary.json` 记录 `data_source_used` 与 `data_source`（绝对路径仅写入 `.cache` 下本次运行元数据）。

执行过程只通过无 shell 的绝对路径命令调用 `.cache/external/RCAEval/env/bin/python .cache/external/RCAEval/main.py --method <baro|circa> --dataset <dataset> --length <length> [--test]`，cwd 为该次新建的 `run_dir`，上游数据和 `output/results` 都落在其中。运行目录保存：

- `metadata.json`：schema、`method`、锁定 commit、数据集、`length`、`test`、完整命令、UTC 起止时间、耗时、退出码；
- `stdout.txt` / `stderr.txt`：原始进程输出（超时或 runner 异常也保留已有输出）；
- `summary.json`：仅在所有校验通过后写 `status=passed`，包含 `method`、命令、耗时、case 数、结果文件 SHA-256 映射和解析出的 Avg@5 指标；任何失败写 `status=failed` 与明确 `error`，保留部分输出且 CLI 非零退出。

校验规则：

- 来源锁、数据锁配置、Python/main.py 或 preflight 失败时不启动主命令；
- 进程非零、超时、runner 异常、stderr 出现 `returning the unranked column order`（即使退出码为 0）、stdout 缺少 `--- Evaluation results ---` 或 Avg@5 均失败；
- BARO 与 CIRCA 使用完全相同的 90 case、精确结果文件名、manifest、非空 ranks 与 Avg@5 标签规则；CIRCA 失败后不会触发第二次主命令或回退 BARO；
- Avg@5 标签拒绝重复，且必须与所选输入由上游 `_case_labels` 推导出的故障标签（大写）集合精确一致（完整真实六故障为六条，`--test` 只接受排序后前 2 个 case 的标签）；
- 输入必须恰好 90 个 case（`--test` 也不例外），`output/results` 的文件名集合必须由本次下载的数据按上游 `metric_files` / `case_labels` 规则精确推导并完全一致（完整 90 个，`--test` 为排序后的前 2 个），额外或缺失文件、非法 JSON、含 `error`、`0` 键不是非空字符串列表均失败；
- 下载或显式复制的 dataset 目录必须与锁表 manifest 一致：拒绝符号链接与非普通文件，对全部常规文件按排序的 `<相对 POSIX 路径>\0<sha256>\n` 清单计算 SHA-256，文件数与 manifest 任一不符即失败；`--data-source` 的 source 不匹配、缺失、链接或复制失败时不执行 main；`summary.json` 记录 `dataset_manifest_sha256` 与 `dataset_file_count`。

```bash
# fake runner 单测（不访问网络、真实 clone 或真实 RCAEval）
python3 -m unittest eval.tests.test_run_rcaeval -v
```

## RCAEval TraceRCA 窄适配器（`rcaeval_trace_adapter.py`）

本文件只做 M0 TraceRCA 的窄适配：将已准备好的 RCAEval case 目录交给锁定源码的 `RCAEval.e2e.tracerca.tracerca`，并用官方 `service_ranks`、`Evaluator` 与 `Node` 计算**服务级**指标。它**不是 runner**，不包含来源锁、数据集 manifest、下载、正式 90 case 调度或结果归档；这些由后续独立任务实现，适配器也不自动重试、回退方法、换数据集、补排名或删除 case。

契约要点：

- `inject_time.txt` 只接受正整数字符串（Unix 秒）；秒到微秒只在 `seconds_to_microseconds` 中乘 `1_000_000` 一次，拒绝 bool/float/None/非正数，不猜单位。
- 验证 trace 必需列 `serviceName/methodName/operationName/startTimeMillis/startTime/duration`：`startTimeMillis`、`startTime`、`duration` 必须是非空整数列，`duration >= 0`，`startTime // 1000 == startTimeMillis`；`serviceName` 必须是非空且不含下划线的字符串；`methodName`/`operationName` 不能同时缺失。真实 trace 的 `time` 列为 `HH:MM`，适配器不把它当 Unix 秒。
- 候选服务从 `simple_metrics.csv` header 经官方 `to_service` 得到；trace 观测服务必须是候选子集，未知服务直接失败。构造 `operation` 前把字符串列统一为 `object` dtype，避免 `Pandas4Warning`；正常/异常分区均非空，每个异常 operation 至少有两个正常样本和有限基线，返回深拷贝工作帧，调用方 DataFrame 不被修改。
- 直接调用锁定 `tracerca(work_frame, inject_time_us)`，不 monkeypatch 上游、不返回替代排名；上游异常包装为 `TraceInputError` 并保留 `__cause__`。`ranks` 必须非空、均为非空字符串、无重复且属于已知 operation，再用官方 `service_ranks` 转服务实体列表。
- 每个 case 输出 `case_id`、`ground_truth_service`、`inject_time_seconds`、`inject_time_us`、`observed_candidate_count`、`answer_in_candidates`、`operation_ranks`、`service_ranks`、`algorithm_duration_seconds`、`indicator_metrics={"status": "not_supported"}`。TraceRCA 无指标级语义，不填 0 或伪造指标排名；ground truth 不在观测服务中时保留 case 并明确 `answer_in_candidates=false`，聚合分母不删 case。
- 聚合只用官方 `Evaluator` + `Node` 输出服务级 `AC@1`、`AC@3`、`AC@5`、`Avg@5`，不输出指标级数字。

CLI 支持一个或多个 `--case DIR`，`--output FILE` 必填且必须不存在；所有 case 与聚合成功后才写 `schema=aegis-tracerca-service-smoke-v1`、`method=tracerca`、`cases`、`service_metrics` 的 JSON，任一失败非零退出且不写通过结果：

```bash
# 使用锁定解释器；输出写入新的 .cache JSON
.cache/external/RCAEval/env/bin/python eval/external/rcaeval_trace_adapter.py \
  --case .cache/eval/external/<run>/data/RE2/RE2-TT/ts-auth-service_cpu/1 \
  --case .cache/eval/external/<run>/data/RE2/RE2-TT/ts-auth-service_cpu/2 \
  --output .cache/eval/external/tracerca-two-case-adapter.json

# 合成单测（monkeypatch 上游，另含一个真实小 DataFrame 算法测试）
.cache/external/RCAEval/env/bin/python -m unittest discover -s eval/external/tests -v
```
