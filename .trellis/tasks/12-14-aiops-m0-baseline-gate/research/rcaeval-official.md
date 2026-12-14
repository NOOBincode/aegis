# RCAEval 官方路径与风险

核验日期：2026-12-15

## 锁定来源

- 官方仓库：https://github.com/phamquiluan/RCAEval
- 实际 clone：`https://github.com/phamquiluan/RCAEval.git`
- HEAD/main/tag `1.12.3`：`3c3e25f3f50a511beb777117b63ead4acb8fdf5a`
- commit 时间：`2026-11-23T18:50:25+07:00`
- setup.py 包版本：1.12.3
- License：MIT，`LICENSE` SHA-256 `9f2c6bb71f29569d5547e52b207bdf10743fbc1943fbe3b5ae200041f3d787e6`
- Hugging Face 数据仓库：https://huggingface.co/datasets/phamquiluan/RCAEval
- 实测数据 HEAD/main：`8b6c06a7a15bcecdbf70b611a13b789c5925dc17`
- 官方文档：[README](https://github.com/phamquiluan/RCAEval/blob/3c3e25f3f50a511beb777117b63ead4acb8fdf5a/README.md)、[SETUP](https://github.com/phamquiluan/RCAEval/blob/3c3e25f3f50a511beb777117b63ead4acb8fdf5a/docs/SETUP.md)、[AGENTS](https://github.com/phamquiluan/RCAEval/blob/3c3e25f3f50a511beb777117b63ead4acb8fdf5a/docs/AGENTS.md)

## 环境与数据

- 官方推荐 Ubuntu 22.04/24.04、至少 8 cores、16 GB RAM、约 50 GB 可用磁盘。
- 默认文档环境为 Python 3.14，也说明 3.12/3.13 可用；RCD 使用独立 Python 3.8 `env-rcd`，不能混入默认环境。
- 当前主机低于官方推荐 CPU/内存，但磁盘充足。任何小范围运行都必须标为 resource deviation smoke，不能写成满足官方推荐环境的完整 baseline。
- 数据可使用 Zenodo 套件或 Hugging Face Parquet。HF 扁平布局不能直接假定兼容 `main.py` 的 Zenodo 目录发现逻辑。
- 下载器可能即使 `--test` 也下载完整 suite；必须记录实际下载内容和数据 revision，不能声称只下载两个 case。

## 官方/源码命令入口

官方基本路径：

```bash
python -m pytest tests/test.py::test_basic
python main.py --method baro --dataset re2-tt --length 20
```

默认环境官方安装使用 venv＋pip，并可先安装 CPU-only torch。uv 默认环境命令是等价改写，执行前必须作为本机适配明确记录，不能伪称上游原命令。

三种传统方法优先顺序：

1. BARO：默认 Python 环境，官方 CLI 路径存在。
2. CIRCA：默认 Python 环境，`main.py --method circa` 有源码入口，但具体 dataset 组合需实测。
3. RCD：独立 Python 3.8 环境，官方 SETUP 有 `python main.py --method rcd --dataset online-boutique`；旧依赖和 `script/link.sh` 路径必须保持。

## 必须阻止的上游静默行为

### CIRCA fallback

锁定源码 `RCAEval/e2e/__init__.py` 的 `@rca` 在算法异常时打印：

```text
circa failed (...); returning the unranked column order
```

随后返回未排序列顺序，`main.py` 仍可能退出 0 并打印 Avg@5。aegis 适配必须把该 stderr 视为失败，不得将结果纳入评分。不得修改为由本机继续算分的兜底。

### 输出目录污染

上游 `main.py` 非 EventADL 路径运行前不会可靠清空 `output/results`，评分会 glob 旧 JSON。每次运行必须使用独立干净工作目录、核对预期 case 数和输出清单，不能复用上次输出填补失败。

### Trace 方法未闭环

TraceRCA/MicroRank 有算法源码，但当前锁定版本没有经官方文档验证的端到端 CLI 路径。`main.py` 的普通方法输入是 metrics，不读取 traces 传给它们；还存在 inject_time 秒与 span 微秒、operation/service 候选映射问题。

因此：

- 不把 `main.py --method tracerca` 的推断命令标为官方可运行；
- 不用 `inject_time*1e6` 等未验证 workaround 生成成绩；
- 不把 mmbaro 等多源方法改名为 Trace 方法；
- M0 可先实测 BARO/CIRCA/RCD，但 P1 的 Trace 要求保持未完成，后续需独立适配与测试。

## 评分与 blind task

- `Evaluator.accuracy(k)` 是 AC@k，`average(k)` 是 Avg@k；服务级与 indicator 级分开。
- `main.py` 主要输出 Avg@5 和 per-case ranks；`rcaeval-agent evaluate` 可输出 AC@1/3/5、Avg@5、Coverage 及 usage。
- blind task 使用匿名 case，答案单独保存；Agent predictions 缺项按 miss，格式错误非零退出。
- 公开数据仍可能被联网 Agent 匹配，holdout 和工具/网络配置必须记录。

## 当前状态

只完成 clone、commit/tag/license/数据 revision 和源码审查。未安装依赖、未下载数据、未运行 pytest/方法/评分，故没有任何 RCAEval 数字或本机兼容性结论。

研究由子智能体完成官方路径初查，主会话实际 clone、核对 tag/commit/license/数据 HEAD，并直接阅读 CIRCA fallback 源码。
