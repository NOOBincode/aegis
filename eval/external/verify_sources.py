#!/usr/bin/env python3
"""Verify locked external sources against local clones without mutating them."""

from __future__ import annotations

import argparse
import hashlib
import json
import re
import subprocess
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Protocol
from urllib.parse import urlparse

GIT_TIMEOUT_SECONDS = 30
_COMMIT_RE = re.compile(r"^[0-9a-f]{40}$")
_SHA256_RE = re.compile(r"^[0-9a-f]{64}$")


class SourceLockError(ValueError):
    pass


class SourceVerificationError(RuntimeError):
    pass


@dataclass(frozen=True)
class VerifiedProject:
    name: str
    directory: str
    commit: str


class CommandRunner(Protocol):
    def run(self, args: list[str], cwd: Path, timeout: int) -> subprocess.CompletedProcess[str]:
        ...


class SubprocessRunner:
    def run(self, args: list[str], cwd: Path, timeout: int) -> subprocess.CompletedProcess[str]:
        return subprocess.run(args, cwd=cwd, timeout=timeout, text=True, capture_output=True, check=False)


def load_lock(path: Path) -> dict[str, Any]:
    try:
        raw = path.read_text(encoding="utf-8")
    except (OSError, UnicodeDecodeError) as exc:
        raise SourceLockError(f"read lock file {path}: {exc}") from exc
    try:
        data = json.loads(raw)
    except json.JSONDecodeError as exc:
        raise SourceLockError(f"invalid lock JSON: {exc}") from exc
    validate_lock(data)
    return data


def validate_lock(data: Any) -> None:
    if not isinstance(data, dict):
        raise SourceLockError("lock must be a JSON object")
    if data.get("schema") != "aegis-external-sources-v1":
        raise SourceLockError("lock schema must be aegis-external-sources-v1")
    projects = data.get("projects")
    if not isinstance(projects, list) or not projects:
        raise SourceLockError("projects must be a non-empty list")
    seen_names: set[str] = set()
    seen_directories: set[str] = set()
    for index, project in enumerate(projects):
        if not isinstance(project, dict):
            raise SourceLockError(f"projects[{index}] must be an object")
        name = _project_name(project, index)
        if name in seen_names:
            raise SourceLockError(f"project {name}: duplicate name")
        seen_names.add(name)
        directory = _project_directory(project, name)
        if directory in seen_directories:
            raise SourceLockError(f"project {name}: duplicate directory {directory!r}")
        seen_directories.add(directory)
        _validate_repository(project, name)
        _validate_commit(project, name)
        _validate_license(project, name)
        _validate_gitlinks(project, name)


def _project_name(project: dict[str, Any], index: int) -> str:
    name = project.get("name")
    if not isinstance(name, str) or not name.strip() or name != name.strip():
        raise SourceLockError(f"projects[{index}]: name must be a non-empty string")
    return name


def _project_directory(project: dict[str, Any], name: str) -> str:
    directory = project.get("directory")
    if not isinstance(directory, str) or not directory:
        raise SourceLockError(f"project {name}: directory must be a non-empty relative directory name")
    _require_relative_path(name, "directory", directory)
    if "/" in directory or "\\" in directory:
        raise SourceLockError(f"project {name}: directory must be a single directory name")
    return directory


def _require_relative_path(name: str, field: str, value: str) -> None:
    if not value or value.startswith("/") or value.endswith("/") or "\\" in value or "\x00" in value:
        raise SourceLockError(f"project {name}: {field} must be a relative path inside the project")
    parts = value.split("/")
    if any(part in {"", ".", ".."} for part in parts):
        raise SourceLockError(f"project {name}: {field} must not escape or normalize the project directory")


def _validate_repository(project: dict[str, Any], name: str) -> None:
    repository = project.get("repository")
    if not isinstance(repository, str) or not repository or any(ch.isspace() for ch in repository):
        raise SourceLockError(f"project {name}: repository must be an https URL without credentials")
    try:
        parsed = urlparse(repository)
    except ValueError as exc:
        raise SourceLockError(f"project {name}: invalid repository URL: {exc}") from exc
    if (
        parsed.scheme != "https"
        or not parsed.netloc
        or not parsed.hostname
        or parsed.username is not None
        or parsed.password is not None
    ):
        raise SourceLockError(f"project {name}: repository must be an https URL without credentials")


def _validate_commit(project: dict[str, Any], name: str) -> None:
    commit = project.get("commit")
    if not isinstance(commit, str) or not _COMMIT_RE.fullmatch(commit):
        raise SourceLockError(f"project {name}: commit must be a 40-character lowercase hex string")


def _validate_license(project: dict[str, Any], name: str) -> None:
    license_data = project.get("license")
    if not isinstance(license_data, dict):
        raise SourceLockError(f"project {name}: license must be an object")
    spdx = license_data.get("spdx")
    if not isinstance(spdx, str) or not spdx.strip():
        raise SourceLockError(f"project {name}: license.spdx must be a non-empty string")
    path = license_data.get("path")
    if not isinstance(path, str):
        raise SourceLockError(f"project {name}: license.path must be a relative path inside the project")
    _require_relative_path(name, "license.path", path)
    sha256 = license_data.get("sha256")
    if not isinstance(sha256, str) or not _SHA256_RE.fullmatch(sha256):
        raise SourceLockError(f"project {name}: license.sha256 must be a 64-character lowercase hex string")


def _validate_gitlinks(project: dict[str, Any], name: str) -> None:
    gitlinks = project.get("gitlinks")
    if not isinstance(gitlinks, dict):
        raise SourceLockError(f"project {name}: gitlinks must be an object")
    for path, commit in gitlinks.items():
        if not isinstance(path, str):
            raise SourceLockError(f"project {name}: gitlink path must be a relative path inside the project")
        _require_relative_path(name, f"gitlinks[{path!r}]", path)
        if not isinstance(commit, str) or not _COMMIT_RE.fullmatch(commit):
            raise SourceLockError(
                f"project {name}: gitlink {path} commit must be a 40-character lowercase hex string"
            )


def verify_sources(
    lock_path: Path,
    external_root: Path,
    runner: CommandRunner,
) -> list[VerifiedProject]:
    data = load_lock(lock_path)
    verified: list[VerifiedProject] = []
    for project in data["projects"]:
        verified.append(_verify_project(project, external_root, runner))
    return verified


def _verify_project(
    project: dict[str, Any],
    external_root: Path,
    runner: CommandRunner,
) -> VerifiedProject:
    name = project["name"]
    directory_name = project["directory"]
    project_dir = external_root / directory_name
    if not project_dir.is_dir():
        raise SourceVerificationError(f"project {name}: directory missing: {project_dir}")

    origin = _run_git(runner, project_dir, ["remote", "get-url", "origin"], name, "origin")
    if origin != project["repository"]:
        raise SourceVerificationError(f"project {name}: origin mismatch (expected {project['repository']})")

    head = _run_git(runner, project_dir, ["rev-parse", "HEAD"], name, "HEAD")
    if head != project["commit"]:
        raise SourceVerificationError(
            f"project {name}: HEAD mismatch (expected {project['commit']}, got {head})"
        )

    for path, expected_commit in project["gitlinks"].items():
        actual_commit = _run_git(
            runner,
            project_dir,
            ["rev-parse", f"HEAD:{path}"],
            name,
            f"gitlink {path}",
        )
        if actual_commit != expected_commit:
            raise SourceVerificationError(
                f"project {name}: gitlink {path} mismatch "
                f"(expected {expected_commit}, got {actual_commit})"
            )

    _verify_clean_project(runner, project_dir, name)
    _verify_license(project, project_dir, name)
    return VerifiedProject(name=name, directory=directory_name, commit=project["commit"])


def _run_git(
    runner: CommandRunner,
    project_dir: Path,
    git_args: list[str],
    project_name: str,
    purpose: str,
) -> str:
    args = ["git", "-C", str(project_dir), *git_args]
    try:
        result = runner.run(args, project_dir, GIT_TIMEOUT_SECONDS)
    except Exception as exc:
        raise SourceVerificationError(
            f"project {project_name}: git {purpose} failed to run: {exc}"
        ) from exc
    if result.returncode != 0:
        detail = result.stderr.strip() or result.stdout.strip() or f"exit code {result.returncode}"
        raise SourceVerificationError(
            f"project {project_name}: git {purpose} failed with exit code {result.returncode}: {detail}"
        )
    output = result.stdout.strip()
    if not output:
        raise SourceVerificationError(f"project {project_name}: git {purpose} returned empty output")
    return output


def _verify_clean_project(runner: CommandRunner, project_dir: Path, name: str) -> None:
    args = ["git", "-C", str(project_dir), "status", "--porcelain"]
    try:
        result = runner.run(args, project_dir, GIT_TIMEOUT_SECONDS)
    except Exception as exc:
        raise SourceVerificationError(f"project {name}: git status failed to run: {exc}") from exc
    if result.returncode != 0:
        detail = result.stderr.strip() or result.stdout.strip() or f"exit code {result.returncode}"
        raise SourceVerificationError(
            f"project {name}: git status failed with exit code {result.returncode}: {detail}"
        )
    status = result.stdout.strip()
    if status:
        raise SourceVerificationError(f"project {name}: working tree is not clean: {status}")


def _verify_license(project: dict[str, Any], project_dir: Path, name: str) -> None:
    license_data = project["license"]
    relative = Path(*license_data["path"].split("/"))
    project_root = project_dir.resolve()
    license_path = (project_root / relative).resolve()
    if not license_path.is_relative_to(project_root):
        raise SourceVerificationError(f"project {name}: license path escapes project directory")
    try:
        content = license_path.read_bytes()
    except OSError as exc:
        raise SourceVerificationError(f"project {name}: read license file failed: {exc}") from exc
    actual = hashlib.sha256(content).hexdigest()
    if actual != license_data["sha256"]:
        raise SourceVerificationError(
            f"project {name}: license sha256 mismatch "
            f"(expected {license_data['sha256']}, got {actual})"
        )


def main(argv: list[str] | None = None, runner: CommandRunner | None = None) -> int:
    parser = argparse.ArgumentParser(description="Verify locked external sources against .cache/external")
    parser.add_argument("--lock", default="eval/external/sources.lock.json", help="lock file path")
    parser.add_argument("--external-root", default=".cache/external", help="external clone root")
    args = parser.parse_args(argv)
    repo_root = Path(__file__).resolve().parents[2]
    lock_path = Path(args.lock) if Path(args.lock).is_absolute() else repo_root / args.lock
    external_root = (
        Path(args.external_root)
        if Path(args.external_root).is_absolute()
        else repo_root / args.external_root
    )
    active_runner = runner if runner is not None else SubprocessRunner()
    try:
        verified = verify_sources(lock_path, external_root, active_runner)
    except (SourceLockError, SourceVerificationError) as exc:
        print(f"source verification error: {exc}", file=sys.stderr)
        return 1
    for item in verified:
        print(f"{item.name} {item.directory} {item.commit}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
