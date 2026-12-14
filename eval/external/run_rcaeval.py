#!/usr/bin/env python3
"""Strict thin runner for the locked RCAEval BARO/CIRCA baselines only."""

from __future__ import annotations

import argparse
import glob
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import time
from datetime import datetime, timezone
from pathlib import Path
from typing import Any, Callable, Protocol
from urllib.parse import unquote, urlparse

from eval.external.verify_sources import VerifiedProject, verify_sources

REPO_ROOT = Path(__file__).resolve().parents[2]
DEFAULT_LOCK_PATH = REPO_ROOT / "eval" / "external" / "sources.lock.json"
DEFAULT_REQUIREMENTS_LOCK_PATH = REPO_ROOT / "eval" / "external" / "rcaeval-requirements.lock"
DEFAULT_EXTERNAL_ROOT = REPO_ROOT / ".cache" / "external"
DEFAULT_TIMEOUT_SECONDS = 6 * 60 * 60
PREFLIGHT_TIMEOUT_SECONDS = 30
REQUIRED_PYTHON_VERSION = "3.12.14"
ZENODO_RECORD = "14590730"
DATASET_DIRS = {
    "re2-tt": Path("data") / "RE2" / "RE2-TT",
    "re2-ob": Path("data") / "RE2" / "RE2-OB",
}
DATASET_LOCK_NAMES = {
    "re2-tt": "rcaeval-re2-tt-zenodo",
    "re2-ob": "rcaeval-re2-ob-zenodo",
}
EXPECTED_INPUT_CASES = 90
METHODS = ("baro", "circa")
FALLBACK_MARKER = "returning the unranked column order"
EVAL_MARKER = "--- Evaluation results ---"
METADATA_SCHEMAS = {
    "baro": "aegis-rcaeval-baro-run-v1",
    "circa": "aegis-rcaeval-circa-run-v1",
}
SUMMARY_SCHEMAS = {
    "baro": "aegis-rcaeval-baro-summary-v1",
    "circa": "aegis-rcaeval-circa-summary-v1",
}
_VERSION_PROBE = "import sys; print('.'.join(str(v) for v in sys.version_info[:3]))"
_COMMIT_RE = re.compile(r"^[0-9a-f]{40}$")
_SHA256_RE = re.compile(r"^[0-9a-f]{64}$")
_AVG5_RE = re.compile(r"^Avg@5(?:-([A-Za-z0-9_]+))?:\s*(-?\d+(?:\.\d+)?)\s*$", re.MULTILINE)


class RunSetupError(RuntimeError):
    pass


class RunFailure(RuntimeError):
    pass


class CommandRunner(Protocol):
    def run(self, args: list[str], cwd: Path, timeout: int) -> subprocess.CompletedProcess[str]:
        ...


class SubprocessRunner:
    def run(self, args: list[str], cwd: Path, timeout: int) -> subprocess.CompletedProcess[str]:
        return subprocess.run(args, cwd=cwd, timeout=timeout, text=True, capture_output=True, check=False)


SourceVerifier = Callable[[Path, Path, CommandRunner], list[VerifiedProject]]


def _positive_int(value: str) -> int:
    try:
        number = int(value)
    except ValueError as exc:
        raise argparse.ArgumentTypeError(f"expected a positive integer, got {value!r}") from exc
    if number <= 0:
        raise argparse.ArgumentTypeError(f"expected a positive integer, got {value!r}")
    return number


def _utc_now() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _as_text(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, bytes):
        return value.decode("utf-8", errors="replace")
    return value if isinstance(value, str) else str(value)


def _exception_text(exc: BaseException) -> tuple[str, str]:
    out = getattr(exc, "stdout", None)
    if out is None:
        out = getattr(exc, "output", None)
    return _as_text(out), _as_text(getattr(exc, "stderr", None))


def _write_text(path: Path, text: str) -> None:
    with path.open("w", encoding="utf-8", errors="replace") as handle:
        handle.write(text)


def _write_json(path: Path, data: dict[str, Any]) -> None:
    path.write_text(json.dumps(data, ensure_ascii=False, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def _metric_files(dataset_dir: Path) -> list[str]:
    root = str(dataset_dir)
    paths = glob.glob(os.path.join(root, "**/data.csv"), recursive=True)
    if not paths:
        paths = glob.glob(os.path.join(root, "**/simple_metrics.csv"), recursive=True)
    chosen: list[str] = []
    for path in paths:
        simple = os.path.join(os.path.dirname(path), "simple_data.csv")
        chosen.append(simple if os.path.exists(simple) else path)
    return sorted(chosen)


def _case_labels(data_path: str) -> tuple[str, str, str]:
    service, fault, *batch = os.path.basename(os.path.dirname(os.path.dirname(data_path))).split("_")
    case = os.path.basename(os.path.dirname(data_path))
    return service, fault, "-".join(batch + [case])


def _verified_rcaeval_project(verified: Any) -> VerifiedProject:
    if not isinstance(verified, (list, tuple)):
        raise RunFailure("source verification did not return a project list")
    matches = [project for project in verified if getattr(project, "name", None) == "rcaeval"]
    if len(matches) != 1:
        raise RunFailure("source verification did not return exactly one rcaeval project")
    project = matches[0]
    directory = getattr(project, "directory", None)
    if directory != "RCAEval":
        raise RunFailure(f"source verification returned unexpected rcaeval directory: {directory!r}")
    commit = getattr(project, "commit", None)
    if not isinstance(commit, str) or not _COMMIT_RE.fullmatch(commit):
        raise RunFailure("source verification returned an invalid rcaeval commit")
    return project


def _load_dataset_lock(lock_path: Path, dataset: str) -> tuple[str, int]:
    expected_name = DATASET_LOCK_NAMES[dataset]
    try:
        raw = lock_path.read_bytes()
    except OSError as exc:
        raise RunFailure(f"cannot read sources lock: {exc}") from exc
    try:
        data = json.loads(raw.decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError) as exc:
        raise RunFailure(f"invalid sources lock JSON: {exc}") from exc
    if not isinstance(data, dict):
        raise RunFailure("sources lock must be a JSON object")
    datasets = data.get("datasets")
    if not isinstance(datasets, list):
        raise RunFailure("sources lock datasets must be a list")
    matches = [
        entry for entry in datasets if isinstance(entry, dict) and entry.get("name") == expected_name
    ]
    if len(matches) != 1:
        raise RunFailure(f"dataset lock requires exactly one dataset entry named {expected_name}")
    entry = matches[0]
    manifest_sha256 = entry.get("manifest_sha256")
    if not isinstance(manifest_sha256, str) or not _SHA256_RE.fullmatch(manifest_sha256):
        raise RunFailure(
            f"dataset lock {expected_name}: manifest_sha256 must be 64 lowercase hex characters"
        )
    file_count = entry.get("file_count")
    if isinstance(file_count, bool) or not isinstance(file_count, int) or file_count <= 0:
        raise RunFailure(f"dataset lock {expected_name}: file_count must be a positive integer")
    record = entry.get("record")
    if isinstance(record, bool) or record not in (ZENODO_RECORD, int(ZENODO_RECORD)):
        raise RunFailure(f"dataset lock {expected_name}: record must be {ZENODO_RECORD}")
    return manifest_sha256, file_count


def _load_requirements_lock(path: Path) -> tuple[str, list[str]]:
    try:
        raw = path.read_bytes()
    except OSError as exc:
        raise RunFailure(f"cannot read requirements lock {path}: {exc}") from exc
    sha256 = hashlib.sha256(raw).hexdigest()
    try:
        text = raw.decode("utf-8")
    except UnicodeDecodeError as exc:
        raise RunFailure(f"requirements lock is not valid UTF-8: {exc}") from exc
    lines = [
        line for line in text.splitlines() if line.strip() and not line.lstrip().startswith("#")
    ]
    if not lines:
        raise RunFailure("requirements lock contains no dependency lines")
    return sha256, lines


def _editable_target_is_rcaeval(target: str, rcaeval_root: Path) -> bool:
    target = target.strip()
    if target.startswith("file://"):
        parsed = urlparse(target)
        if parsed.netloc not in ("", "localhost"):
            return False
        target = unquote(parsed.path)
    else:
        target = target.split("#", 1)[0]
    if not target:
        return False
    try:
        resolved = Path(target).resolve()
    except OSError:
        return False
    return resolved == Path(rcaeval_root).resolve()


def _is_editable_self_line(line: str, rcaeval_root: Path, expected_commit: str) -> bool:
    stripped = line.strip()
    if not stripped:
        return False
    lower = stripped.lower()
    if stripped.startswith("#"):
        return "editable" in lower and ("rcaeval" in lower or str(rcaeval_root) in stripped)
    target = None
    for prefix in ("-e ", "--editable "):
        if stripped.startswith(prefix):
            target = stripped[len(prefix):].strip()
            break
    if target is None:
        for prefix in ("-e=", "--editable="):
            if stripped.startswith(prefix):
                target = stripped[len(prefix):].strip()
                break
    if target is None and lower.startswith(("rcaeval @ ", "rcaeval@")) and " @ " in stripped:
        target = stripped.split(" @ ", 1)[1].strip()
    if target is None:
        return False
    expected_vcs = (
        "git+https://github.com/phamquiluan/RCAEval.git@"
        f"{expected_commit}#egg=RCAEval"
    )
    if target == expected_vcs:
        return True
    return _editable_target_is_rcaeval(target, rcaeval_root)


def _compare_freeze(
    freeze_stdout: str,
    rcaeval_root: Path,
    expected_lines: list[str],
    expected_commit: str,
) -> None:
    actual = [
        line
        for line in freeze_stdout.splitlines()
        if line.strip() and not _is_editable_self_line(line, rcaeval_root, expected_commit)
    ]
    for index, expected in enumerate(expected_lines):
        if index >= len(actual):
            raise RunFailure(f"pip freeze missing locked requirement at line {index + 1}: {expected!r}")
        if actual[index] != expected:
            raise RunFailure(
                f"pip freeze mismatch at line {index + 1}: expected {expected!r}, got {actual[index]!r}"
            )
    if len(actual) > len(expected_lines):
        raise RunFailure(f"pip freeze has unexpected extra requirement: {actual[len(expected_lines)]!r}")


def _run_preflight_command(
    runner: CommandRunner,
    command: list[str],
    cwd: Path,
    label: str,
) -> tuple[str, str]:
    try:
        result = runner.run(command, cwd, PREFLIGHT_TIMEOUT_SECONDS)
    except subprocess.TimeoutExpired as exc:
        raise RunFailure(f"{label} timed out after {PREFLIGHT_TIMEOUT_SECONDS} seconds") from exc
    except Exception as exc:
        raise RunFailure(f"{label} failed to run: {type(exc).__name__}: {exc}") from exc
    if result.returncode != 0:
        detail = _as_text(result.stderr).strip() or _as_text(result.stdout).strip()
        detail = detail or f"exit code {result.returncode}"
        raise RunFailure(f"{label} failed with exit code {result.returncode}: {detail}")
    return _as_text(result.stdout), _as_text(result.stderr)


def _parse_avg5(stdout_text: str) -> dict[str, float]:
    metrics: dict[str, float] = {}
    for match in _AVG5_RE.finditer(stdout_text):
        label = match.group(1) or "overall"
        if label in metrics:
            raise RunFailure(f"duplicate Avg@5 label: {label}")
        metrics[label] = float(match.group(2))
    if not metrics:
        raise RunFailure("stdout missing parsed Avg@5 metrics")
    return metrics


def _dataset_manifest(dataset_dir: Path) -> tuple[str, int]:
    if dataset_dir.is_symlink() or not dataset_dir.is_dir():
        raise RunFailure("dataset directory missing or not a regular directory")
    files: list[tuple[str, Path]] = []

    def walk(current: Path) -> None:
        try:
            children = sorted(current.iterdir(), key=lambda child: child.name)
        except OSError as exc:
            raise RunFailure(f"cannot list dataset directory: {exc}") from exc
        for child in children:
            relative = child.relative_to(dataset_dir).as_posix()
            if child.is_symlink():
                raise RunFailure(f"dataset contains symlink: {relative}")
            if child.is_dir():
                walk(child)
            elif child.is_file():
                files.append((relative, child))
            else:
                raise RunFailure(f"dataset contains non-regular file: {relative}")

    walk(dataset_dir)
    files.sort(key=lambda item: item[0])
    manifest_chunks: list[str] = []
    for relative, path in files:
        try:
            with path.open("rb") as handle:
                digest = hashlib.file_digest(handle, "sha256").hexdigest()
        except OSError as exc:
            raise RunFailure(f"cannot read dataset file {relative}: {exc}") from exc
        manifest_chunks.append(f"{relative}\0{digest}\n")
    manifest_sha256 = hashlib.sha256("".join(manifest_chunks).encode("utf-8")).hexdigest()
    return manifest_sha256, len(files)


def _verify_locked_manifest(
    dataset_dir: Path,
    expected_manifest_sha256: str,
    expected_file_count: int,
    *,
    context: str,
) -> tuple[str, int]:
    manifest_sha256, file_count = _dataset_manifest(dataset_dir)
    if file_count != expected_file_count:
        raise RunFailure(
            f"{context} file count mismatch: lock expects {expected_file_count}, found {file_count}"
        )
    if manifest_sha256 != expected_manifest_sha256:
        raise RunFailure(
            f"{context} manifest sha256 mismatch: lock expects {expected_manifest_sha256}, "
            f"got {manifest_sha256}"
        )
    return manifest_sha256, file_count


def _resolve_data_source(data_source: str | Path) -> Path:
    source = Path(data_source)
    display = os.path.abspath(str(data_source))
    if source.is_symlink():
        raise RunFailure(f"data source must not be a symlink: {display}")
    if not source.exists():
        raise RunFailure(f"data source directory missing: {display}")
    if not source.is_dir():
        raise RunFailure(f"data source is not a directory: {display}")
    return source.resolve()


def _copy_data_source(source: Path, target: Path) -> None:
    if target.exists() or target.is_symlink():
        raise RunFailure(f"dataset target already exists: {target}")
    try:
        target.parent.mkdir(parents=True, exist_ok=False)
        shutil.copytree(source, target, symlinks=False)
    except Exception as exc:
        raise RunFailure(f"copy data source failed: {type(exc).__name__}: {exc}") from exc


def _validate_outputs(
    run_dir: Path,
    dataset: str,
    test: bool,
    stdout_text: str,
    stderr_text: str,
    expected_manifest_sha256: str,
    expected_file_count: int,
) -> dict[str, Any]:
    if FALLBACK_MARKER in stderr_text:
        raise RunFailure(f"RCAEval stderr contains failure marker: {FALLBACK_MARKER}")
    if EVAL_MARKER not in stdout_text:
        raise RunFailure(f"stdout missing evaluation marker: {EVAL_MARKER}")

    dataset_dir = run_dir / DATASET_DIRS[dataset]
    data_paths = _metric_files(dataset_dir)
    if len(data_paths) != EXPECTED_INPUT_CASES:
        raise RunFailure(
            f"expected {EXPECTED_INPUT_CASES} input cases for {dataset}, found {len(data_paths)}"
        )

    selected = data_paths[:2] if test else data_paths
    try:
        labels = [_case_labels(path) for path in selected]
    except Exception as exc:
        raise RunFailure(f"cannot derive case labels from dataset inputs: {exc}") from exc
    expected_names: list[str] = []
    for service, fault, case in labels:
        name = f"{service}_{fault}_{case}.json"
        if not name or os.path.basename(name) != name:
            raise RunFailure(f"invalid result filename derived from dataset inputs: {name!r}")
        expected_names.append(name)
    if len(set(expected_names)) != len(expected_names):
        raise RunFailure("dataset inputs derive duplicate result filenames")
    expected_count = 2 if test else EXPECTED_INPUT_CASES
    if len(expected_names) != expected_count:
        raise RunFailure(f"expected {expected_count} result cases, derived {len(expected_names)}")

    avg5 = _parse_avg5(stdout_text)
    expected_labels = {fault.upper() for _, fault, _ in labels}
    actual_labels = set(avg5)
    if actual_labels != expected_labels:
        missing = sorted(expected_labels - actual_labels)
        extra = sorted(actual_labels - expected_labels)
        details = []
        if missing:
            details.append(f"missing {', '.join(missing)}")
        if extra:
            details.append(f"unexpected {', '.join(extra)}")
        raise RunFailure(f"Avg@5 label set mismatch: {'; '.join(details)}")

    manifest_sha256, file_count = _verify_locked_manifest(
        dataset_dir,
        expected_manifest_sha256,
        expected_file_count,
        context="dataset",
    )

    results_dir = run_dir / "output" / "results"
    if not results_dir.is_dir():
        raise RunFailure("output/results directory missing")
    entries = list(results_dir.iterdir())
    non_files = sorted(entry.name for entry in entries if not entry.is_file())
    if non_files:
        raise RunFailure(f"unexpected non-file entries in output/results: {', '.join(non_files)}")
    actual_names = {entry.name for entry in entries}
    expected_set = set(expected_names)
    missing = sorted(expected_set - actual_names)
    if missing:
        raise RunFailure(f"missing result files: {', '.join(missing)}")
    extra = sorted(actual_names - expected_set)
    if extra:
        raise RunFailure(f"unexpected result files: {', '.join(extra)}")

    result_sha256: dict[str, str] = {}
    for name in sorted(expected_names):
        raw = (results_dir / name).read_bytes()
        try:
            data = json.loads(raw.decode("utf-8"))
        except (UnicodeDecodeError, json.JSONDecodeError) as exc:
            raise RunFailure(f"invalid result JSON {name}: {exc}") from exc
        if not isinstance(data, dict):
            raise RunFailure(f"result {name} must be a JSON object")
        if "error" in data:
            raise RunFailure(f"result {name} contains error field")
        ranks = data.get("0")
        if not isinstance(ranks, list) or not ranks:
            raise RunFailure(f"result {name} must contain a non-empty ranks list at key '0'")
        if any(not isinstance(rank, str) or not rank for rank in ranks):
            raise RunFailure(f"result {name} ranks must be non-empty strings")
        result_sha256[name] = hashlib.sha256(raw).hexdigest()

    return {
        "input_case_count": len(data_paths),
        "case_count": len(expected_names),
        "result_sha256": result_sha256,
        "avg5": avg5,
        "dataset_manifest_sha256": manifest_sha256,
        "dataset_file_count": file_count,
    }


def _run_method(
    method: str,
    dataset: str,
    run_dir: str | Path,
    *,
    test: bool = False,
    length: int = 20,
    runner: CommandRunner | None = None,
    verifier: SourceVerifier | None = None,
    lock_path: Path | None = None,
    requirements_lock_path: Path | None = None,
    external_root: Path | None = None,
    data_source: str | Path | None = None,
    timeout: int = DEFAULT_TIMEOUT_SECONDS,
) -> dict[str, Any]:
    if method not in METHODS:
        raise RunSetupError(f"unsupported method: {method}")
    if dataset not in DATASET_DIRS:
        raise RunSetupError(f"unsupported dataset: {dataset}")
    if isinstance(length, bool) or not isinstance(length, int) or length <= 0:
        raise RunSetupError("--length must be a positive integer")
    if not isinstance(test, bool):
        raise RunSetupError("--test must be a boolean")

    requested = Path(run_dir)
    if requested.exists() or requested.is_symlink():
        raise RunSetupError(f"run directory already exists: {requested}")
    try:
        requested.mkdir(parents=True, exist_ok=False)
    except OSError as exc:
        raise RunSetupError(f"cannot create run directory {requested}: {exc}") from exc
    run_path = requested.resolve()

    external_root_path = (Path(external_root) if external_root is not None else DEFAULT_EXTERNAL_ROOT).resolve()
    lock_path_resolved = (Path(lock_path) if lock_path is not None else DEFAULT_LOCK_PATH).resolve()
    requirements_path = (
        Path(requirements_lock_path)
        if requirements_lock_path is not None
        else DEFAULT_REQUIREMENTS_LOCK_PATH
    ).resolve()
    rcaeval_root = external_root_path / "RCAEval"
    python_path = rcaeval_root / "env" / "bin" / "python"
    main_path = rcaeval_root / "main.py"

    command = [
        str(python_path),
        str(main_path),
        "--method",
        method,
        "--dataset",
        dataset,
        "--length",
        str(length),
    ]
    if test:
        command.append("--test")

    active_runner = runner if runner is not None else SubprocessRunner()
    active_verifier = verifier if verifier is not None else verify_sources

    metadata_path = run_path / "metadata.json"
    summary_path = run_path / "summary.json"
    stdout_path = run_path / "stdout.txt"
    stderr_path = run_path / "stderr.txt"

    started_at = _utc_now()
    started_mono = time.monotonic()
    data_source_configured = data_source is not None
    data_source_display = os.path.abspath(str(data_source)) if data_source_configured else None
    metadata: dict[str, Any] = {
        "schema": METADATA_SCHEMAS[method],
        "project": "rcaeval",
        "method": method,
        "project_commit": None,
        "python_version": None,
        "requirements_lock_sha256": None,
        "dataset": dataset,
        "data_source_used": data_source_configured,
        "data_source": data_source_display,
        "length": length,
        "test": test,
        "command": command,
        "cwd": str(run_path),
        "started_at": started_at,
    }
    summary: dict[str, Any] = {
        "schema": SUMMARY_SCHEMAS[method],
        "status": "failed",
        "error": None,
        "project": "rcaeval",
        "method": method,
        "project_commit": None,
        "python_version": None,
        "requirements_lock_sha256": None,
        "dataset": dataset,
        "data_source_used": data_source_configured,
        "data_source": data_source_display,
        "length": length,
        "test": test,
        "command": command,
        "cwd": str(run_path),
        "started_at": started_at,
        "ended_at": None,
        "duration_seconds": None,
        "returncode": None,
        "input_case_count": None,
        "case_count": None,
        "dataset_manifest_sha256": None,
        "dataset_file_count": None,
        "result_sha256": {},
        "avg5": {},
    }
    _write_json(metadata_path, metadata)
    _write_text(stdout_path, "")
    _write_text(stderr_path, "")

    returncode: int | None = None
    error: str | None = None
    passed_fields: dict[str, Any] | None = None
    try:
        try:
            verified = active_verifier(lock_path_resolved, external_root_path, active_runner)
        except Exception as exc:
            raise RunFailure(f"source verification failed: {type(exc).__name__}: {exc}") from exc
        project = _verified_rcaeval_project(verified)
        metadata["project_commit"] = project.commit
        summary["project_commit"] = project.commit
        _write_json(metadata_path, metadata)

        expected_manifest_sha256, expected_file_count = _load_dataset_lock(lock_path_resolved, dataset)

        if data_source is not None:
            source_path = _resolve_data_source(data_source)
            metadata["data_source"] = str(source_path)
            summary["data_source"] = str(source_path)
            _write_json(metadata_path, metadata)
            _verify_locked_manifest(
                source_path,
                expected_manifest_sha256,
                expected_file_count,
                context="data source",
            )
            target_dir = run_path / DATASET_DIRS[dataset]
            _copy_data_source(source_path, target_dir)
            _verify_locked_manifest(
                target_dir,
                expected_manifest_sha256,
                expected_file_count,
                context="copied dataset",
            )

        if not python_path.is_file():
            raise RunFailure(f"RCAEval python executable missing: {python_path}")
        if not main_path.is_file():
            raise RunFailure(f"RCAEval main.py missing: {main_path}")

        requirements_sha256, expected_requirements = _load_requirements_lock(requirements_path)
        metadata["requirements_lock_sha256"] = requirements_sha256
        summary["requirements_lock_sha256"] = requirements_sha256
        _write_json(metadata_path, metadata)

        version_stdout, _ = _run_preflight_command(
            active_runner,
            [str(python_path), "-c", _VERSION_PROBE],
            run_path,
            "RCAEval python version preflight",
        )
        actual_version = version_stdout.strip()
        metadata["python_version"] = actual_version
        summary["python_version"] = actual_version
        _write_json(metadata_path, metadata)
        if actual_version != REQUIRED_PYTHON_VERSION:
            raise RunFailure(
                f"RCAEval python version mismatch: expected {REQUIRED_PYTHON_VERSION}, "
                f"got {actual_version or '<empty>'}"
            )

        freeze_stdout, _ = _run_preflight_command(
            active_runner,
            [str(python_path), "-m", "pip", "freeze"],
            run_path,
            "RCAEval pip freeze preflight",
        )
        _compare_freeze(freeze_stdout, rcaeval_root, expected_requirements, project.commit)

        try:
            result = active_runner.run(command, run_path, timeout)
        except subprocess.TimeoutExpired as exc:
            out_text, err_text = _exception_text(exc)
            _write_text(stdout_path, out_text)
            _write_text(stderr_path, err_text)
            raise RunFailure(f"RCAEval command timed out after {timeout} seconds") from exc
        except Exception as exc:
            out_text, err_text = _exception_text(exc)
            _write_text(stdout_path, out_text)
            _write_text(stderr_path, err_text)
            raise RunFailure(f"RCAEval command failed to run: {type(exc).__name__}: {exc}") from exc

        returncode = result.returncode
        stdout_text = _as_text(result.stdout)
        stderr_text = _as_text(result.stderr)
        _write_text(stdout_path, stdout_text)
        _write_text(stderr_path, stderr_text)
        if returncode != 0:
            raise RunFailure(f"RCAEval command exited with code {returncode}")
        passed_fields = _validate_outputs(
            run_path,
            dataset,
            test,
            stdout_text,
            stderr_text,
            expected_manifest_sha256,
            expected_file_count,
        )
    except RunFailure as exc:
        error = str(exc)
    except Exception as exc:
        error = f"unexpected failure: {type(exc).__name__}: {exc}"

    ended_at = _utc_now()
    duration_seconds = round(time.monotonic() - started_mono, 3)
    metadata.update(
        ended_at=ended_at,
        duration_seconds=duration_seconds,
        returncode=returncode,
    )
    _write_json(metadata_path, metadata)
    summary.update(
        ended_at=ended_at,
        duration_seconds=duration_seconds,
        returncode=returncode,
    )
    if passed_fields is not None:
        summary.update(passed_fields)
        summary["status"] = "passed"
        summary["error"] = None
    else:
        summary["status"] = "failed"
        summary["error"] = error or "run failed"
    _write_json(summary_path, summary)
    return summary


def run_baro(
    dataset: str,
    run_dir: str | Path,
    *,
    test: bool = False,
    length: int = 20,
    runner: CommandRunner | None = None,
    verifier: SourceVerifier | None = None,
    lock_path: Path | None = None,
    requirements_lock_path: Path | None = None,
    external_root: Path | None = None,
    data_source: str | Path | None = None,
    timeout: int = DEFAULT_TIMEOUT_SECONDS,
) -> dict[str, Any]:
    return _run_method(
        "baro",
        dataset,
        run_dir,
        test=test,
        length=length,
        runner=runner,
        verifier=verifier,
        lock_path=lock_path,
        requirements_lock_path=requirements_lock_path,
        external_root=external_root,
        data_source=data_source,
        timeout=timeout,
    )


def run_circa(
    dataset: str,
    run_dir: str | Path,
    *,
    test: bool = False,
    length: int = 20,
    runner: CommandRunner | None = None,
    verifier: SourceVerifier | None = None,
    lock_path: Path | None = None,
    requirements_lock_path: Path | None = None,
    external_root: Path | None = None,
    data_source: str | Path | None = None,
    timeout: int = DEFAULT_TIMEOUT_SECONDS,
) -> dict[str, Any]:
    return _run_method(
        "circa",
        dataset,
        run_dir,
        test=test,
        length=length,
        runner=runner,
        verifier=verifier,
        lock_path=lock_path,
        requirements_lock_path=requirements_lock_path,
        external_root=external_root,
        data_source=data_source,
        timeout=timeout,
    )


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(description="Run locked RCAEval baseline in a fresh run directory")
    parser.add_argument("--method", choices=METHODS, default="baro")
    parser.add_argument("--dataset", required=True, choices=sorted(DATASET_DIRS))
    parser.add_argument("--run-dir", required=True)
    parser.add_argument("--test", action="store_true")
    parser.add_argument("--length", type=_positive_int, default=20)
    parser.add_argument("--data-source", default=None, help="already unpacked and locked RE2 dataset directory")
    return parser


def main(
    argv: list[str] | None = None,
    *,
    runner: CommandRunner | None = None,
    verifier: SourceVerifier | None = None,
    lock_path: Path | None = None,
    requirements_lock_path: Path | None = None,
    external_root: Path | None = None,
    data_source: str | Path | None = None,
    timeout: int = DEFAULT_TIMEOUT_SECONDS,
) -> int:
    args = _build_parser().parse_args(argv)
    runner_fn = run_circa if args.method == "circa" else run_baro
    try:
        summary = runner_fn(
            args.dataset,
            args.run_dir,
            test=args.test,
            length=args.length,
            runner=runner,
            verifier=verifier,
            lock_path=lock_path,
            requirements_lock_path=requirements_lock_path,
            external_root=external_root,
            data_source=args.data_source,
            timeout=timeout,
        )
    except RunSetupError as exc:
        print(f"status=failed error={exc}", file=sys.stderr)
        return 1
    if summary["status"] == "passed":
        print(f"status=passed run_dir={summary['cwd']}")
        return 0
    print(f"status=failed run_dir={summary['cwd']} error={summary['error']}", file=sys.stderr)
    return 1


if __name__ == "__main__":
    raise SystemExit(main())
