# RCAEval 隔离环境记录

日期：2026-12-15

## 预先选择，不作失败兜底

锁定 RCAEval 的 `requirements.txt` 明确说明 `scikit-network>=0.33.5` 没有 CPython 3.14 wheel，需要 C++ 编译器和 Python headers；本机已确认没有 gcc/cc/clang。上游默认 CI 明确支持 Python 3.12、3.13、3.14，本机已安装 CPython 3.12.14。

因此在首次安装前固定选择 **Python 3.12.14**，不先制造 3.14 编译失败，也不在失败后自动切换版本。后续 RCAEval 默认方法只能使用该环境；如果安装或测试失败，记录失败并停止，不自动改用另一解释器或依赖集合。

## 官方顺序

采用上游 CI 的顺序：

1. 创建隔离 `env`，只通过 uv 提供已安装的 Python 3.12 和初始 pip。
2. `python -m pip install torch --index-url https://download.pytorch.org/whl/cpu`，避免 CUDA wheels。
3. `python -m pip install -e '.[default]'`。
4. `python -m pip check` 并保存完整 freeze。
5. `python -m pytest tests/test.py::test_basic -v`。

所有命令在锁定 RCAEval 根目录执行，日志写入独立 `.cache/eval/external/rcaeval-setup-*` 目录。没有 sudo、系统包安装、依赖降级或版本更新。

## BARO 验收前提

官方 smoke 通过后，BARO 运行仍必须满足：

- 来源锁和实际 HEAD 继续匹配；
- 每次使用不存在的独立运行目录，禁止复用旧 `output/results`；
- stdout/stderr 分开保存，任何 `failed (...) returning the unranked column order` 都判失败，即使进程为 0；
- 数据 revision/实际下载文件、官方命令、数据集、长度和 case 选择完整记录；
- 预期 case 数与实际 per-case JSON 一一对应，空 ranks 或缺失输出判失败；
- 原始结果只读归档并计算 hash，汇总从该次结果生成，不读取以前 run；
- 低于官方推荐 8 核/16 GB 的偏差与实测耗时/资源占用随结果说明。

## 当前状态

隔离安装、`pip check` 与官方 `test_basic` 已通过。样本 `data.csv` 为 721 行、58 列，SHA-256 `3eb6169a63f86c5878c277434936e1f4bbbd7f30dcf7f87dc3496bea8cae7f1a`；setup 证据为 `.cache/eval/external/rcaeval-setup-20261214T164845Z-84509/`。

首次 BARO 启动在导入阶段失败，未执行 RCAEval：文档误用直接脚本入口导致 `ModuleNotFoundError: eval`。已统一标准模块入口并加回归，不添加导入 fallback。

RE2-TT 数据已通过官方大小/MD5、ZIP CRC 和 manifest 校验。严格 BARO 前两个 case 已通过，服务级 Avg@5-CPU=0.5；证据为 `.cache/eval/external/baro-re2-tt-strict-test-20261214T181742Z-152169/`。完整 90 case、CIRCA 和 Trace 仍无通过结果。
