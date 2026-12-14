from __future__ import annotations

import hashlib
import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest.mock import patch

from eval.external.run_rcaeval import PREFLIGHT_TIMEOUT_SECONDS, main
from eval.external.verify_sources import SourceVerificationError, VerifiedProject

COMMIT = "3c3e25f3f50a511beb777117b63ead4acb8fdf5a"
SREG_COMMIT = "a" * 40
FAULTS = ("cpu", "mem", "disk", "delay", "loss", "socket")
LABEL_ORDER = ("CPU", "MEM", "DISK", "SOCKET", "DELAY", "LOSS")
ALL_CASES = [(f"svc{service:02d}", fault, "1") for service in range(15) for fault in FAULTS]
DATASET_DIR = {"re2-tt": Path("data/RE2/RE2-TT"), "re2-ob": Path("data/RE2/RE2-OB")}
LOCK_NAMES = {"re2-tt": "rcaeval-re2-tt-zenodo", "re2-ob": "rcaeval-re2-ob-zenodo"}
REQUIREMENTS_LINES = ["click==8.1.7", "numpy==2.0.0"]


class FakeRunner:
    def __init__(self, action=None, *, version="3.12.14\n", freeze="", version_result=None, freeze_result=None):
        self.action = action
        self.version = version
        self.freeze = freeze
        self.version_result = version_result
        self.freeze_result = freeze_result
        self.calls: list[tuple[list[str], Path, int]] = []

    def run(self, args: list[str], cwd: Path, timeout: int) -> subprocess.CompletedProcess[str]:
        self.calls.append((list(args), Path(cwd), timeout))
        if len(args) >= 2 and args[1] == "-c":
            return self._preflight(args, cwd, timeout, self.version_result, self.version)
        if len(args) >= 4 and args[1:4] == ["-m", "pip", "freeze"]:
            return self._preflight(args, cwd, timeout, self.freeze_result, self.freeze)
        if self.action is None:
            return subprocess.CompletedProcess(args, 0, "", "")
        return self.action(list(args), Path(cwd), timeout)

    @staticmethod
    def _preflight(args, cwd, timeout, override, default):
        if override is None:
            return subprocess.CompletedProcess(args, 0, default, "")
        if callable(override):
            return override(args, cwd, timeout)
        return override


def make_external(root: Path) -> Path:
    rcaeval = root / "RCAEval"
    (rcaeval / "env" / "bin").mkdir(parents=True)
    (rcaeval / "env" / "bin" / "python").write_text("#!/bin/sh\n")
    (rcaeval / "main.py").write_text("# fake\n")
    return root


def ok_verifier(calls: list | None = None):
    def verify(lock_path: Path, external_root: Path, runner):
        if calls is not None:
            calls.append((lock_path, external_root, runner))
        return [
            VerifiedProject("sregym", "SREGym", SREG_COMMIT),
            VerifiedProject("rcaeval", "RCAEval", COMMIT),
        ]

    return verify


def dataset_file_map(count: int = 90) -> dict[str, bytes]:
    files = {}
    for service, fault, case in ALL_CASES[:count]:
        prefix = f"{service}_{fault}/{case}"
        files[f"{prefix}/simple_metrics.csv"] = b"time,cpu\n0,1\n"
        files[f"{prefix}/inject_time.txt"] = b"10\n"
    return files


def manifest_of(files: dict[str, bytes]) -> str:
    blob = "".join(
        f"{relative}\0{hashlib.sha256(content).hexdigest()}\n"
        for relative, content in sorted(files.items())
    )
    return hashlib.sha256(blob.encode("utf-8")).hexdigest()


def write_tree(base: Path, count: int = 90) -> None:
    files = dataset_file_map(count)
    for relative, content in files.items():
        path = base / relative
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(content)


def write_dataset(run_dir: Path, dataset: str, count: int = 90) -> list[str]:
    write_tree(run_dir / DATASET_DIR[dataset], count)
    names = [f"{service}_{fault}_{case}.json" for service, fault, case in ALL_CASES[:count]]
    return sorted(names)


def write_source(source: Path, count: int = 90) -> Path:
    write_tree(source, count)
    return source


def write_results(results_dir: Path, names: list[str], raw: dict[str, str] | None = None) -> None:
    results_dir.mkdir(parents=True, exist_ok=True)
    for name in names:
        content = raw[name] if raw and name in raw else json.dumps({"0": ["svc00", "svc01"]})
        (results_dir / name).write_text(content, encoding="utf-8")


def stdout_for(labels, *, extra_metrics=()) -> str:
    label_set = set(labels) | set(extra_metrics)
    lines = ["--- Evaluation results ---"]
    for label in (*LABEL_ORDER, *extra_metrics):
        if label in label_set:
            value = "0.85" if label == "CPU" else "0.5"
            lines.append(f"Avg@5-{label}:   {value}")
    lines.extend(["---", "Avg speed: 0.1"])
    return "\n".join(lines) + "\n"


def success_action(
    dataset: str,
    *,
    test: bool = False,
    input_count: int = 90,
    stdout: str | None = None,
    stderr: str = "",
    returncode: int = 0,
    results_builder=None,
    mutate_dataset=None,
    create_dataset: bool = True,
):
    def action(args, cwd, timeout):
        if create_dataset:
            names = write_dataset(cwd, dataset, count=input_count)
        else:
            names = sorted(
                f"{service}_{fault}_{case}.json" for service, fault, case in ALL_CASES
            )
        if mutate_dataset is not None:
            mutate_dataset(cwd, dataset)
        selected = names[:2] if test else names
        labels = {name[:-5].split("_")[1].upper() for name in selected}
        stdout_text = stdout_for(labels) if stdout is None else stdout
        results_dir = cwd / "output" / "results"
        if results_builder is None:
            write_results(results_dir, selected)
        else:
            results_builder(results_dir, names, selected)
        return subprocess.CompletedProcess(args, returncode, stdout_text, stderr)

    return action


def write_requirements(root: Path, lines=REQUIREMENTS_LINES) -> tuple[Path, str]:
    content = "# test requirements lock\n\n" + "\n".join(lines) + "\n"
    path = root / "rcaeval-requirements.lock"
    path.write_text(content, encoding="utf-8")
    return path, hashlib.sha256(content.encode("utf-8")).hexdigest()


def default_dataset_entry(dataset: str, *, count: int = 90, remove=(), **overrides) -> dict:
    files = dataset_file_map(count)
    entry = {
        "name": LOCK_NAMES[dataset],
        "record": "14590730",
        "manifest_sha256": manifest_of(files),
        "file_count": len(files),
    }
    entry.update(overrides)
    for key in remove:
        entry.pop(key, None)
    return entry


def write_sources_lock(root: Path, entries: list[dict]) -> Path:
    path = root / "sources.lock.json"
    path.write_text(
        json.dumps({"schema": "aegis-external-sources-v1", "datasets": entries}),
        encoding="utf-8",
    )
    return path


def editable_freeze_text(external: Path, lines=REQUIREMENTS_LINES, extra_lines=()) -> str:
    parts = [
        "# Editable install from locked VCS (RCAEval==1.12.3)",
        f"-e git+https://github.com/phamquiluan/RCAEval.git@{COMMIT}#egg=RCAEval",
        *lines,
        *extra_lines,
    ]
    return "\n".join(parts) + "\n"


def make_runner(external: Path, action=None, *, freeze=None, version="3.12.14\n") -> FakeRunner:
    if freeze is None:
        freeze = editable_freeze_text(external)
    return FakeRunner(action, version=version, freeze=freeze)


def prepare(root: Path, dataset: str = "re2-tt", *, count: int = 90, requirements_lines=None):
    external = make_external(root / "external")
    req_path, req_sha = write_requirements(root, requirements_lines or REQUIREMENTS_LINES)
    lock_path = write_sources_lock(root, [default_dataset_entry(dataset, count=count)])
    return external, lock_path, req_path, req_sha


def invoke(
    root: Path,
    run_dir: Path,
    runner: FakeRunner,
    *,
    dataset: str = "re2-tt",
    method: str | None = None,
    test: bool = False,
    verifier=None,
    external_root: Path | None = None,
    lock_path: Path | None = None,
    requirements_lock_path: Path | None = None,
    data_source: str | Path | None = None,
    extra_args: list[str] | None = None,
) -> tuple[int, str, str]:
    args = ["--dataset", dataset, "--run-dir", str(run_dir)]
    if method is not None:
        args.extend(["--method", method])
    if test:
        args.append("--test")
    if data_source is not None:
        args.extend(["--data-source", str(data_source)])
    args.extend(extra_args or [])
    stdout = io.StringIO()
    stderr = io.StringIO()
    with redirect_stdout(stdout), redirect_stderr(stderr):
        code = main(
            args,
            runner=runner,
            verifier=verifier or ok_verifier(),
            lock_path=lock_path or root / "sources.lock.json",
            requirements_lock_path=requirements_lock_path or root / "rcaeval-requirements.lock",
            external_root=external_root or (root / "external"),
            timeout=5,
        )
    return code, stdout.getvalue(), stderr.getvalue()


def read_json(path: Path) -> dict:
    return json.loads(path.read_text(encoding="utf-8"))


class RunRcaevalTests(unittest.TestCase):
    def test_full_baro_success_writes_passing_summary(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, req_sha = prepare(root)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt"))
            code, stdout, stderr = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )

            self.assertEqual(code, 0)
            self.assertEqual(stderr, "")
            self.assertIn("status=passed", stdout)
            self.assertIn(str(run_dir.resolve()), stdout)
            self.assertEqual(len(runner.calls), 3)
            version_call, freeze_call, main_call = runner.calls
            python_path = str(external.resolve() / "RCAEval" / "env" / "bin" / "python")
            self.assertEqual(version_call[0][0], python_path)
            self.assertEqual(version_call[0][1], "-c")
            self.assertEqual(version_call[1], run_dir.resolve())
            self.assertEqual(version_call[2], PREFLIGHT_TIMEOUT_SECONDS)
            self.assertEqual(freeze_call[0][:4], [python_path, "-m", "pip", "freeze"])
            self.assertEqual(freeze_call[1], run_dir.resolve())
            self.assertEqual(freeze_call[2], PREFLIGHT_TIMEOUT_SECONDS)
            expected_command = [
                python_path,
                str(external.resolve() / "RCAEval" / "main.py"),
                "--method",
                "baro",
                "--dataset",
                "re2-tt",
                "--length",
                "20",
            ]
            self.assertEqual(main_call[0], expected_command)
            self.assertEqual(main_call[1], run_dir.resolve())
            self.assertEqual(main_call[2], 5)

            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "passed")
            self.assertIsNone(summary["error"])
            self.assertEqual(summary["method"], "baro")
            self.assertEqual(summary["project_commit"], COMMIT)
            self.assertEqual(summary["python_version"], "3.12.14")
            self.assertEqual(summary["requirements_lock_sha256"], req_sha)
            self.assertEqual(summary["dataset_manifest_sha256"], manifest_of(dataset_file_map(90)))
            self.assertEqual(summary["dataset_file_count"], 180)
            self.assertEqual(summary["dataset"], "re2-tt")
            self.assertFalse(summary["data_source_used"])
            self.assertIsNone(summary["data_source"])
            self.assertEqual(summary["length"], 20)
            self.assertFalse(summary["test"])
            self.assertEqual(summary["command"], expected_command)
            self.assertEqual(summary["returncode"], 0)
            self.assertIsNotNone(summary["started_at"])
            self.assertIsNotNone(summary["ended_at"])
            self.assertGreaterEqual(summary["duration_seconds"], 0)
            self.assertEqual(summary["input_case_count"], 90)
            self.assertEqual(summary["case_count"], 90)
            expected_avg5 = {label: (0.85 if label == "CPU" else 0.5) for label in LABEL_ORDER}
            self.assertEqual(summary["avg5"], expected_avg5)
            self.assertEqual(len(summary["result_sha256"]), 90)
            name = "svc00_cpu_1.json"
            expected_hash = hashlib.sha256((run_dir / "output" / "results" / name).read_bytes()).hexdigest()
            self.assertEqual(summary["result_sha256"][name], expected_hash)

            metadata = read_json(run_dir / "metadata.json")
            self.assertEqual(metadata["schema"], summary["schema"].replace("summary", "run"))
            self.assertEqual(metadata["method"], "baro")
            self.assertEqual(metadata["project_commit"], COMMIT)
            self.assertEqual(metadata["python_version"], "3.12.14")
            self.assertEqual(metadata["requirements_lock_sha256"], req_sha)
            self.assertEqual(metadata["dataset"], "re2-tt")
            self.assertFalse(metadata["data_source_used"])
            self.assertIsNone(metadata["data_source"])
            self.assertEqual(metadata["length"], 20)
            self.assertFalse(metadata["test"])
            self.assertEqual(metadata["command"], expected_command)
            self.assertEqual(metadata["returncode"], 0)
            self.assertIsNotNone(metadata["started_at"])
            self.assertIsNotNone(metadata["ended_at"])
            self.assertGreaterEqual(metadata["duration_seconds"], 0)
            self.assertEqual(
                (run_dir / "stdout.txt").read_text(encoding="utf-8"), stdout_for(LABEL_ORDER)
            )
            self.assertEqual((run_dir / "stderr.txt").read_text(encoding="utf-8"), "")

    def test_test_mode_outputs_first_two_sorted_cases(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root, "re2-ob")
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-ob", test=True))
            code, _, stderr = invoke(
                root,
                run_dir,
                runner,
                dataset="re2-ob",
                test=True,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 0, stderr)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "passed")
            self.assertTrue(summary["test"])
            self.assertEqual(summary["input_case_count"], 90)
            self.assertEqual(summary["case_count"], 2)
            self.assertEqual(
                sorted(summary["result_sha256"]),
                ["svc00_cpu_1.json", "svc00_delay_1.json"],
            )
            self.assertEqual(summary["avg5"], {"CPU": 0.85, "DELAY": 0.5})
            self.assertEqual(summary["dataset_manifest_sha256"], manifest_of(dataset_file_map(90)))
            self.assertEqual(summary["command"][-1], "--test")
            self.assertEqual(summary["dataset"], "re2-ob")

    def test_nonzero_exit_fails_and_preserves_outputs(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(
                external,
                success_action("re2-tt", returncode=3, stdout="partial out", stderr="partial err"),
            )
            code, stdout, stderr = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            self.assertEqual(stdout, "")
            self.assertIn("status=failed", stderr)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("exited with code 3", summary["error"])
            self.assertEqual(summary["returncode"], 3)
            self.assertEqual((run_dir / "stdout.txt").read_text(encoding="utf-8"), "partial out")
            self.assertEqual((run_dir / "stderr.txt").read_text(encoding="utf-8"), "partial err")
            self.assertTrue((run_dir / "output" / "results").is_dir())

    def test_stderr_fallback_marker_fails_even_on_zero_exit(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(
                external,
                success_action("re2-tt", stderr="baro failed: returning the unranked column order\n"),
            )
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("returning the unranked column order", summary["error"])
            self.assertIn("returning the unranked column order", (run_dir / "stderr.txt").read_text())

    def test_missing_result_case_fails(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(
                external,
                success_action("re2-tt", results_builder=lambda r, names, selected: write_results(r, selected[:-1])),
            )
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("missing result files", summary["error"])
            self.assertIn("svc14_socket_1.json", summary["error"])

    def test_extra_old_result_case_fails(self) -> None:
        def builder(results_dir, names, selected):
            write_results(results_dir, selected)
            write_results(results_dir, ["legacy_cpu_1.json"])

        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt", results_builder=builder))
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("unexpected result files", summary["error"])
            self.assertIn("legacy_cpu_1.json", summary["error"])

    def test_invalid_result_json_and_empty_ranks_fail(self) -> None:
        cases = [
            ("truncated", "{not json", "invalid result JSON"),
            ("not_object", "[]", "must be a JSON object"),
            ("error_field", '{"error":"boom","0":["svc00"]}', "contains error field"),
            ("empty_ranks", '{"0":[]}', "non-empty ranks"),
            ("missing_zero", '{"1":["svc00"]}', "non-empty ranks"),
            ("non_string_rank", '{"0":[1]}', "non-empty strings"),
            ("empty_string_rank", '{"0":[""]}', "non-empty strings"),
        ]
        for label, content, needle in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, _ = prepare(root)
                run_dir = root / "run"

                def builder(results_dir, names, selected, raw=content):
                    write_results(results_dir, selected, raw={selected[0]: raw})

                runner = make_runner(external, success_action("re2-tt", results_builder=builder))
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                )
                self.assertEqual(code, 1)
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])

    def test_insufficient_input_cases_fail_even_in_test_mode(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root, count=89)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt", test=True, input_count=89))
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                test=True,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("expected 90 input cases", summary["error"])
            self.assertIn("found 89", summary["error"])

    def test_existing_run_dir_fails_without_touching_it(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external = make_external(root / "external")
            run_dir = root / "existing"
            run_dir.mkdir()
            sentinel = run_dir / "keep.txt"
            sentinel.write_text("keep")
            verifier_calls: list = []
            runner = make_runner(external, success_action("re2-tt"))
            code, _, stderr = invoke(
                root,
                run_dir,
                runner,
                verifier=ok_verifier(verifier_calls),
                external_root=external,
            )
            self.assertEqual(code, 1)
            self.assertIn("already exists", stderr)
            self.assertEqual(runner.calls, [])
            self.assertEqual(verifier_calls, [])
            self.assertEqual(sentinel.read_text(), "keep")
            self.assertFalse((run_dir / "summary.json").exists())

    def test_source_verification_failure_does_not_run_command(self) -> None:
        def failing_verifier(lock_path, external_root, runner):
            raise SourceVerificationError("HEAD mismatch")

        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt"))
            code, _, stderr = invoke(
                root,
                run_dir,
                runner,
                verifier=failing_verifier,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            self.assertIn("status=failed", stderr)
            self.assertEqual(runner.calls, [])
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("source verification failed", summary["error"])
            self.assertIn("HEAD mismatch", summary["error"])
            metadata = read_json(run_dir / "metadata.json")
            self.assertIsNone(metadata["project_commit"])
            self.assertTrue((run_dir / "stdout.txt").exists())
            self.assertTrue((run_dir / "stderr.txt").exists())

    def test_rcaeval_directory_mismatch_fails_before_command(self) -> None:
        def wrong_directory_verifier(lock_path, external_root, runner):
            return [VerifiedProject("rcaeval", "RCAEvalOther", COMMIT)]

        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt"))
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                verifier=wrong_directory_verifier,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            self.assertEqual(runner.calls, [])
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("unexpected rcaeval directory", summary["error"])
            self.assertIn("RCAEvalOther", summary["error"])

    def test_missing_python_or_main_fails_before_command(self) -> None:
        for label, missing, needle in (
            ("python", Path("RCAEval/env/bin/python"), "RCAEval python executable missing"),
            ("main", Path("RCAEval/main.py"), "RCAEval main.py missing"),
        ):
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, _ = prepare(root)
                (external / missing).unlink()
                run_dir = root / "run"
                runner = make_runner(external, success_action("re2-tt"))
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                )
                self.assertEqual(code, 1)
                self.assertEqual(runner.calls, [])
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])

    def test_preflight_python_version_drift_fails_before_main(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, req_sha = prepare(root)
            run_dir = root / "run"
            runner = make_runner(
                external, success_action("re2-tt"), version="3.12.13\n"
            )
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            self.assertEqual(len(runner.calls), 1)
            self.assertEqual(runner.calls[0][0][1], "-c")
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("python version mismatch", summary["error"])
            self.assertIn("3.12.14", summary["error"])
            self.assertIn("3.12.13", summary["error"])
            self.assertEqual(summary["python_version"], "3.12.13")
            self.assertEqual(summary["requirements_lock_sha256"], req_sha)
            self.assertFalse((run_dir / "output").exists())

    def test_preflight_dependency_drift_fails_before_main(self) -> None:
        cases = [
            ("changed", "mismatch", lambda ext: editable_freeze_text(ext, ["click==8.1.7", "numpy==2.0.1"])),
            ("missing", "missing locked requirement", lambda ext: editable_freeze_text(ext, ["click==8.1.7"])),
            ("extra", "extra requirement", lambda ext: editable_freeze_text(ext, REQUIREMENTS_LINES, ["requests==2.0.0"])),
            ("reordered", "mismatch", lambda ext: editable_freeze_text(ext, list(reversed(REQUIREMENTS_LINES)))),
            ("other_editable", "extra requirement", lambda ext: editable_freeze_text(ext, REQUIREMENTS_LINES, [f"-e {(ext / 'RCAEval' / 'other').resolve()}"])),
            ("wrong_vcs_editable", "extra requirement", lambda ext: editable_freeze_text(ext, REQUIREMENTS_LINES, [f"-e git+https://github.com/phamquiluan/RCAEval.git@{'0' * 40}#egg=RCAEval"])),
        ]
        for label, needle, build_freeze in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, req_sha = prepare(root)
                freeze = build_freeze(external)
                runner = make_runner(external, success_action("re2-tt"), freeze=freeze)
                run_dir = root / "run"
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                )
                self.assertEqual(code, 1)
                self.assertEqual(len(runner.calls), 2)
                self.assertFalse(any(call[0][1].endswith("main.py") for call in runner.calls))
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn("pip freeze", summary["error"])
                self.assertIn(needle, summary["error"])
                self.assertEqual(summary["python_version"], "3.12.14")
                self.assertEqual(summary["requirements_lock_sha256"], req_sha)
                self.assertFalse((run_dir / "output").exists())

    def test_preflight_command_failure_and_timeout_fail_before_main(self) -> None:
        def raise_timeout(args, cwd, timeout):
            raise subprocess.TimeoutExpired(args, timeout, output="partial", stderr="late")

        cases = [
            ("version_failure", {"version_result": lambda a, c, t: subprocess.CompletedProcess(a, 1, "", "bad interpreter")}, "python version preflight failed with exit code 1"),
            ("freeze_failure", {"freeze_result": lambda a, c, t: subprocess.CompletedProcess(a, 2, "", "pip broken")}, "pip freeze preflight failed with exit code 2"),
            ("freeze_timeout", {"freeze_result": raise_timeout}, "pip freeze preflight timed out after 30 seconds"),
        ]
        for label, runner_kwargs, needle in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, _ = prepare(root)
                runner = make_runner(external, success_action("re2-tt"))
                for key, value in runner_kwargs.items():
                    setattr(runner, key, value)
                run_dir = root / "run"
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                )
                self.assertEqual(code, 1)
                self.assertFalse(any(call[0][1].endswith("main.py") for call in runner.calls))
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])
                self.assertFalse((run_dir / "output").exists())

    def test_data_lock_missing_or_invalid_fails_before_command(self) -> None:
        cases = [
            ("missing_entry", [], "requires exactly one dataset entry named rcaeval-re2-tt-zenodo"),
            ("wrong_name", [default_dataset_entry("re2-tt", name="other")], "requires exactly one dataset entry"),
            ("bad_manifest", [default_dataset_entry("re2-tt", manifest_sha256="A" * 64)], "manifest_sha256 must be 64 lowercase hex"),
            ("missing_manifest", [default_dataset_entry("re2-tt", remove=("manifest_sha256",))], "manifest_sha256 must be 64 lowercase hex"),
            ("zero_count", [default_dataset_entry("re2-tt", file_count=0)], "file_count must be a positive integer"),
            ("bool_count", [default_dataset_entry("re2-tt", file_count=True)], "file_count must be a positive integer"),
            ("str_count", [default_dataset_entry("re2-tt", file_count="180")], "file_count must be a positive integer"),
            ("bad_record", [default_dataset_entry("re2-tt", record="999")], "record must be 14590730"),
            ("missing_record", [default_dataset_entry("re2-tt", remove=("record",))], "record must be 14590730"),
        ]
        for label, entries, needle in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external = make_external(root / "external")
                req_path, _ = write_requirements(root)
                lock_path = write_sources_lock(root, entries)
                run_dir = root / "run"
                runner = make_runner(external, success_action("re2-tt"))
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                )
                self.assertEqual(code, 1)
                self.assertEqual(runner.calls, [])
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn("dataset lock", summary["error"])
                self.assertIn(needle, summary["error"])

    def test_dataset_manifest_symlinks_and_non_regular_files_fail(self) -> None:
        def mutate_content(cwd: Path, dataset: str) -> None:
            target = cwd / DATASET_DIR[dataset] / "svc00_cpu" / "1" / "simple_metrics.csv"
            target.write_bytes(target.read_bytes() + b"x")

        def mutate_extra_file(cwd: Path, dataset: str) -> None:
            (cwd / DATASET_DIR[dataset] / "extra.txt").write_text("extra\n")

        def mutate_symlink(cwd: Path, dataset: str) -> None:
            base = cwd / DATASET_DIR[dataset]
            (base / "link").symlink_to("svc00_cpu/1/inject_time.txt")

        def mutate_fifo(cwd: Path, dataset: str) -> None:
            os.mkfifo(cwd / DATASET_DIR[dataset] / "pipe")

        cases = [
            ("manifest", mutate_content, "dataset manifest sha256 mismatch"),
            ("file_count", mutate_extra_file, "dataset file count mismatch"),
            ("symlink", mutate_symlink, "dataset contains symlink"),
            ("non_regular", mutate_fifo, "dataset contains non-regular file"),
        ]
        for label, mutate, needle in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, _ = prepare(root)
                run_dir = root / "run"
                runner = make_runner(
                    external, success_action("re2-tt", mutate_dataset=mutate)
                )
                try:
                    code, _, _ = invoke(
                        root,
                        run_dir,
                        runner,
                        external_root=external,
                        lock_path=lock_path,
                        requirements_lock_path=req_path,
                    )
                except OSError as exc:
                    if label == "non_regular":
                        self.skipTest(f"mkfifo unavailable: {exc}")
                    raise
                self.assertEqual(code, 1)
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])
                self.assertIsNone(summary["dataset_manifest_sha256"])
                self.assertIsNone(summary["dataset_file_count"])
                self.assertTrue((run_dir / "stdout.txt").exists())

    def test_avg5_label_validation_rejects_missing_extra_and_duplicate(self) -> None:
        missing_stdout = stdout_for([label for label in LABEL_ORDER if label != "SOCKET"])
        extra_stdout = stdout_for(LABEL_ORDER, extra_metrics=["EXTRA"])
        duplicate_stdout = stdout_for(LABEL_ORDER).replace(
            "---\nAvg speed", "Avg@5-CPU:   0.9\n---\nAvg speed"
        )
        cases = [
            ("missing", False, missing_stdout, "Avg@5 label set mismatch"),
            ("missing_name", False, missing_stdout, "missing SOCKET"),
            ("extra", False, extra_stdout, "unexpected EXTRA"),
            ("duplicate", False, duplicate_stdout, "duplicate Avg@5 label: CPU"),
            ("test_extra", True, stdout_for(LABEL_ORDER), "unexpected"),
        ]
        for label, test_mode, stdout_text, needle in cases:
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                dataset = "re2-ob" if test_mode else "re2-tt"
                external, lock_path, req_path, _ = prepare(root, dataset)
                run_dir = root / "run"
                runner = make_runner(
                    external,
                    success_action(dataset, test=test_mode, stdout=stdout_text),
                )
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    dataset=dataset,
                    test=test_mode,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                )
                self.assertEqual(code, 1)
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])
                self.assertEqual(summary["avg5"], {})

    def test_data_source_explicit_reuse_success(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            source = write_source(root / "locked-re2-tt")
            source_before = {
                path.relative_to(source).as_posix(): path.read_bytes()
                for path in source.rglob("*")
                if path.is_file()
            }
            run_dir = root / "run"
            runner = make_runner(
                external, success_action("re2-tt", create_dataset=False)
            )
            code, stdout, stderr = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
                data_source=source,
            )
            self.assertEqual(code, 0, stderr)
            self.assertIn("status=passed", stdout)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "passed")
            self.assertTrue(summary["data_source_used"])
            self.assertEqual(summary["data_source"], str(source.resolve()))
            self.assertEqual(summary["dataset_manifest_sha256"], manifest_of(dataset_file_map(90)))
            self.assertEqual(summary["dataset_file_count"], 180)
            self.assertEqual(summary["case_count"], 90)
            metadata = read_json(run_dir / "metadata.json")
            self.assertTrue(metadata["data_source_used"])
            self.assertEqual(metadata["data_source"], str(source.resolve()))
            copied = run_dir / "data" / "RE2" / "RE2-TT"
            self.assertTrue(copied.is_dir() and not copied.is_symlink())
            self.assertEqual(manifest_of({
                path.relative_to(copied).as_posix(): path.read_bytes()
                for path in copied.rglob("*")
                if path.is_file()
            }), manifest_of(dataset_file_map(90)))
            source_after = {
                path.relative_to(source).as_posix(): path.read_bytes()
                for path in source.rglob("*")
                if path.is_file()
            }
            self.assertEqual(source_after, source_before)
            self.assertFalse((source / "output").exists())

    def test_data_source_manifest_mismatch_skips_main(self) -> None:
        def mutate_content(cwd: Path, dataset: str) -> None:
            target = cwd / DATASET_DIR[dataset] / "svc00_cpu" / "1" / "simple_metrics.csv"
            target.write_bytes(target.read_bytes() + b"x")

        def mutate_extra(cwd: Path, dataset: str) -> None:
            (cwd / DATASET_DIR[dataset] / "extra.txt").write_text("extra")

        for label, mutate, needle in (
            ("manifest", mutate_content, "data source manifest sha256 mismatch"),
            ("file_count", mutate_extra, "data source file count mismatch"),
        ):
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, _ = prepare(root)
                source = write_source(root / "source")
                runner = make_runner(
                    external, success_action("re2-tt", create_dataset=False)
                )
                if label == "manifest":
                    target = source / "svc00_cpu" / "1" / "simple_metrics.csv"
                    target.write_bytes(target.read_bytes() + b"x")
                else:
                    (source / "extra.txt").write_text("extra")
                run_dir = root / "run"
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                    data_source=source,
                )
                self.assertEqual(code, 1)
                self.assertEqual(runner.calls, [])
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])
                self.assertTrue(summary["data_source_used"])
                self.assertFalse((run_dir / "output").exists())

    def test_data_source_missing_symlink_or_bad_entries_rejected(self) -> None:
        for label, needle in (
            ("missing", "data source directory missing"),
            ("symlink", "data source must not be a symlink"),
            ("file", "data source is not a directory"),
            ("nested_symlink", "dataset contains symlink"),
        ):
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, _ = prepare(root)
                run_dir = root / "run"
                runner = make_runner(
                    external, success_action("re2-tt", create_dataset=False)
                )
                if label == "missing":
                    source: Path = root / "missing-source"
                elif label == "symlink":
                    real_source = write_source(root / "real-source")
                    path = root / "link-source"
                    path.symlink_to(real_source, target_is_directory=True)
                    source = path
                elif label == "file":
                    source = root / "file-source"
                    source.write_text("not a directory")
                else:
                    source = write_source(root / "source")
                    (source / "link").symlink_to("svc00_cpu/1/inject_time.txt")
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                    data_source=source,
                )
                self.assertEqual(code, 1)
                self.assertEqual(runner.calls, [])
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])

    def test_data_source_post_copy_mutation_fails_validation(self) -> None:
        def mutate_copied(cwd: Path, dataset: str) -> None:
            target = cwd / DATASET_DIR[dataset] / "svc00_cpu" / "1" / "inject_time.txt"
            target.write_bytes(target.read_bytes() + b"changed")

        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            source = write_source(root / "source")
            run_dir = root / "run"
            runner = make_runner(
                external,
                success_action("re2-tt", create_dataset=False, mutate_dataset=mutate_copied),
            )
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
                data_source=source,
            )
            self.assertEqual(code, 1)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("dataset manifest sha256 mismatch", summary["error"])
            self.assertIsNone(summary["dataset_manifest_sha256"])
            self.assertTrue((run_dir / "output" / "results").is_dir())

    def test_data_source_copy_error_fails_before_main(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            source = write_source(root / "source")
            run_dir = root / "run"
            runner = make_runner(
                external, success_action("re2-tt", create_dataset=False)
            )
            with patch("eval.external.run_rcaeval.shutil.copytree", side_effect=OSError("copy failed")):
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                    data_source=source,
                )
            self.assertEqual(code, 1)
            self.assertEqual(runner.calls, [])
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertIn("copy data source failed", summary["error"])
            self.assertIn("copy failed", summary["error"])

    def test_circa_success_uses_selected_method(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt"))
            code, stdout, stderr = invoke(
                root,
                run_dir,
                runner,
                method="circa",
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 0, stderr)
            self.assertIn("status=passed", stdout)
            main_calls = [call for call in runner.calls if call[0][1].endswith("main.py")]
            self.assertEqual(len(main_calls), 1)
            expected_command = [
                str(external.resolve() / "RCAEval" / "env" / "bin" / "python"),
                str(external.resolve() / "RCAEval" / "main.py"),
                "--method",
                "circa",
                "--dataset",
                "re2-tt",
                "--length",
                "20",
            ]
            self.assertEqual(main_calls[0][0], expected_command)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "passed")
            self.assertEqual(summary["method"], "circa")
            self.assertEqual(summary["schema"], "aegis-rcaeval-circa-summary-v1")
            self.assertEqual(summary["command"], expected_command)
            self.assertEqual(summary["case_count"], 90)
            metadata = read_json(run_dir / "metadata.json")
            self.assertEqual(metadata["method"], "circa")
            self.assertEqual(metadata["schema"], "aegis-rcaeval-circa-run-v1")
            self.assertEqual(metadata["command"], expected_command)

    def test_circa_zero_exit_stderr_fallback_fails(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(
                external,
                success_action(
                    "re2-tt", stderr="circa failed: returning the unranked column order\n"
                ),
            )
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                method="circa",
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertEqual(summary["method"], "circa")
            self.assertIn("returning the unranked column order", summary["error"])
            main_calls = [call for call in runner.calls if call[0][1].endswith("main.py")]
            self.assertEqual(len(main_calls), 1)

    def test_explicit_baro_method_keeps_default_behavior(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt"))
            code, _, stderr = invoke(
                root,
                run_dir,
                runner,
                method="baro",
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 0, stderr)
            main_calls = [call for call in runner.calls if call[0][1].endswith("main.py")]
            self.assertEqual(len(main_calls), 1)
            command = main_calls[0][0]
            self.assertEqual(command[command.index("--method") + 1], "baro")
            self.assertEqual(command.count("--method"), 1)
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "passed")
            self.assertEqual(summary["method"], "baro")
            self.assertEqual(read_json(run_dir / "metadata.json")["method"], "baro")

    def test_circa_nonzero_exit_does_not_run_second_method(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            run_dir = root / "run"
            runner = make_runner(
                external,
                success_action("re2-tt", returncode=5, stdout="partial out", stderr="circa error"),
            )
            code, _, _ = invoke(
                root,
                run_dir,
                runner,
                method="circa",
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 1)
            main_calls = [call for call in runner.calls if call[0][1].endswith("main.py")]
            self.assertEqual(len(main_calls), 1)
            methods = [call[0][call[0].index("--method") + 1] for call in main_calls]
            self.assertEqual(methods, ["circa"])
            summary = read_json(run_dir / "summary.json")
            self.assertEqual(summary["status"], "failed")
            self.assertEqual(summary["method"], "circa")
            self.assertEqual(summary["returncode"], 5)
            self.assertIn("exited with code 5", summary["error"])
            self.assertEqual((run_dir / "stdout.txt").read_text(encoding="utf-8"), "partial out")

    def test_timeout_and_runner_exception_preserve_outputs(self) -> None:
        def raise_timeout(args, cwd, timeout):
            raise subprocess.TimeoutExpired(args, timeout, output="partial out", stderr="partial err")

        def raise_runtime(args, cwd, timeout):
            raise RuntimeError("boom")

        for label, action, out_text, err_text, needle in (
            ("timeout", raise_timeout, "partial out", "partial err", "timed out"),
            ("exception", raise_runtime, "", "", "failed to run"),
        ):
            with self.subTest(label=label), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external, lock_path, req_path, _ = prepare(root)
                run_dir = root / "run"
                runner = make_runner(external, action)
                code, _, _ = invoke(
                    root,
                    run_dir,
                    runner,
                    external_root=external,
                    lock_path=lock_path,
                    requirements_lock_path=req_path,
                )
                self.assertEqual(code, 1)
                summary = read_json(run_dir / "summary.json")
                self.assertEqual(summary["status"], "failed")
                self.assertIn(needle, summary["error"])
                self.assertIsNone(summary["returncode"])
                self.assertEqual((run_dir / "stdout.txt").read_text(encoding="utf-8"), out_text)
                self.assertEqual((run_dir / "stderr.txt").read_text(encoding="utf-8"), err_text)

    def test_venv_python_symlink_path_is_preserved(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external, lock_path, req_path, _ = prepare(root)
            python_link = external.resolve() / "RCAEval" / "env" / "bin" / "python"
            python_real = python_link.with_name("python-real")
            python_link.rename(python_real)
            python_link.symlink_to(python_real.name)
            run_dir = root / "run"
            runner = make_runner(external, success_action("re2-tt"))
            code, _, stderr = invoke(
                root,
                run_dir,
                runner,
                external_root=external,
                lock_path=lock_path,
                requirements_lock_path=req_path,
            )
            self.assertEqual(code, 0, stderr)
            self.assertTrue(python_link.is_symlink())
            self.assertEqual(len(runner.calls), 3)
            for args, _, _ in runner.calls:
                self.assertEqual(args[0], str(python_link))

    def test_module_entrypoint_help(self) -> None:
        repo_root = Path(__file__).resolve().parents[2]
        result = subprocess.run(
            [sys.executable, "-m", "eval.external.run_rcaeval", "--help"],
            cwd=repo_root,
            text=True,
            capture_output=True,
            timeout=30,
            check=False,
        )
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("--dataset", result.stdout)
        self.assertIn("--run-dir", result.stdout)
        self.assertIn("--data-source", result.stdout)

    def test_cli_rejects_invalid_length_and_dataset(self) -> None:
        for dataset, extra_args in (
            ("re2-tt", ["--length", "0"]),
            ("re2-tt", ["--length", "-3"]),
            ("re2-tt", ["--length", "abc"]),
            ("re2-ss", []),
            ("re2-tt", ["--method", "rcd"]),
        ):
            with self.subTest(dataset=dataset, extra_args=extra_args), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                external = make_external(root / "external")
                run_dir = root / "run"
                argv = ["--dataset", dataset, "--run-dir", str(run_dir), *extra_args]
                with self.assertRaises(SystemExit) as raised:
                    with redirect_stderr(io.StringIO()):
                        main(
                            argv,
                            runner=FakeRunner(),
                            verifier=ok_verifier(),
                            lock_path=root / "sources.lock.json",
                            requirements_lock_path=root / "rcaeval-requirements.lock",
                            external_root=external,
                        )
                self.assertNotEqual(raised.exception.code, 0)
                self.assertFalse(run_dir.exists())


if __name__ == "__main__":
    unittest.main()
