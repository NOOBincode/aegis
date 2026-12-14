# 外部源锁与校验

本目录保存 M0 外部源码的薄锁表 `sources.lock.json` 与只读校验脚本 `verify_sources.py`。

## 当前状态（2026-12-15）

- SREGym：`deferred_environment`（本机资源、Helm、inotify、kubectl 与集群健康不满足；未安装、未运行）。
- RCAEval：`cloned_not_run`（只完成 clone、commit/tag/license/数据 revision 核对与源码审查；未安装依赖、未下载数据、未运行）。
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
```

同时比对许可证文件 SHA-256。任何缺目录、非法锁表、命令失败/非 0/空输出、origin/HEAD/gitlink/许可证 hash 不一致或许可证路径越界都会抛出异常，CLI 打印错误并以非零退出；不会自动修复、重试、换路径/URL/commit 或忽略失败项目，也不检查 `git clean`。

## 更新锁表

锁表**不允许由脚本自动更新**。上游变更时必须人工评审实际 clone/commit、gitlink 与许可证 hash 后，显式修改 `sources.lock.json` 并提交；本脚本只负责发现漂移。
