from __future__ import annotations

import copy
import hashlib
import io
import json
import subprocess
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path

from eval.external.verify_sources import (
    GIT_TIMEOUT_SECONDS,
    SourceLockError,
    SourceVerificationError,
    VerifiedProject,
    load_lock,
    main,
    validate_lock,
    verify_sources,
)

REPO_A = "https://github.com/SREGym/SREGym.git"
REPO_B = "https://github.com/phamquiluan/RCAEval.git"
COMMIT_A = "a" * 40
COMMIT_B = "b" * 40
GITLINK_A = "c" * 40


def license_content(directory: str) -> bytes:
    return f"MIT license for {directory}\n".encode("utf-8")


def make_lock() -> dict:
    return {
        "schema": "aegis-external-sources-v1",
        "verified_at": "2026-12-15",
        "projects": [
            {
                "name": "sregym",
                "directory": "SREGym",
                "repository": REPO_A,
                "commit": COMMIT_A,
                "license": {
                    "spdx": "MIT",
                    "path": "LICENSE.txt",
                    "sha256": hashlib.sha256(license_content("SREGym")).hexdigest(),
                },
                "gitlinks": {"SREGym-applications": GITLINK_A},
            },
            {
                "name": "rcaeval",
                "directory": "RCAEval",
                "repository": REPO_B,
                "commit": COMMIT_B,
                "license": {
                    "spdx": "MIT",
                    "path": "LICENSE",
                    "sha256": hashlib.sha256(license_content("RCAEval")).hexdigest(),
                },
                "gitlinks": {},
            },
        ],
    }


def write_external(root: Path, lock: dict) -> None:
    for project in lock["projects"]:
        project_dir = root / project["directory"]
        project_dir.mkdir(parents=True, exist_ok=True)
        license_path = project_dir.joinpath(*project["license"]["path"].split("/"))
        license_path.parent.mkdir(parents=True, exist_ok=True)
        license_path.write_bytes(license_content(project["directory"]))


def expected_outputs(lock: dict) -> dict[tuple[str, tuple[str, ...]], str]:
    outputs: dict[tuple[str, tuple[str, ...]], str] = {}
    for project in lock["projects"]:
        directory = project["directory"]
        outputs[(directory, ("remote", "get-url", "origin"))] = project["repository"] + "\n"
        outputs[(directory, ("rev-parse", "HEAD"))] = project["commit"] + "\n"
        for path, commit in project["gitlinks"].items():
            outputs[(directory, ("rev-parse", f"HEAD:{path}"))] = commit + "\n"
        outputs[(directory, ("status", "--porcelain"))] = ""
    return outputs


class FakeRunner:
    def __init__(
        self,
        outputs: dict[tuple[str, tuple[str, ...]], str] | None = None,
        *,
        failures: dict[tuple[str, tuple[str, ...]], tuple[int, str]] | None = None,
        exceptions: dict[tuple[str, tuple[str, ...]], Exception] | None = None,
        empty: set[tuple[str, tuple[str, ...]]] | None = None,
    ) -> None:
        self.outputs = outputs or {}
        self.failures = failures or {}
        self.exceptions = exceptions or {}
        self.empty = empty or set()
        self.calls: list[list[str]] = []
        self.timeouts: list[int] = []

    def run(self, args: list[str], cwd: Path, timeout: int) -> subprocess.CompletedProcess[str]:
        self.calls.append(list(args))
        self.timeouts.append(timeout)
        if len(args) < 3 or args[0] != "git" or args[1] != "-C":
            raise AssertionError(f"unexpected command: {args}")
        key = (Path(args[2]).name, tuple(args[3:]))
        if key in self.exceptions:
            raise self.exceptions[key]
        if key in self.failures:
            code, stderr = self.failures[key]
            return subprocess.CompletedProcess(args, code, "", stderr)
        if key in self.empty:
            return subprocess.CompletedProcess(args, 0, "", "")
        if key in self.outputs:
            return subprocess.CompletedProcess(args, 0, self.outputs[key], "")
        raise AssertionError(f"unexpected command: {args}")


class VerifySourcesTests(unittest.TestCase):
    def test_two_projects_with_gitlink_success(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(expected_outputs(lock))
            verified = verify_sources(lock_path, root / "external", runner)
        self.assertEqual(
            verified,
            [
                VerifiedProject(name="sregym", directory="SREGym", commit=COMMIT_A),
                VerifiedProject(name="rcaeval", directory="RCAEval", commit=COMMIT_B),
            ],
        )
        self.assertEqual(
            [args[3:] for args in runner.calls],
            [
                ["remote", "get-url", "origin"],
                ["rev-parse", "HEAD"],
                ["rev-parse", "HEAD:SREGym-applications"],
                ["status", "--porcelain"],
                ["remote", "get-url", "origin"],
                ["rev-parse", "HEAD"],
                ["status", "--porcelain"],
            ],
        )
        self.assertTrue(all(timeout == GIT_TIMEOUT_SECONDS for timeout in runner.timeouts))
        for args in runner.calls:
            self.assertEqual(args[:2], ["git", "-C"])
            self.assertNotIn("clone", args)
            self.assertNotIn("fetch", args)
            self.assertNotIn("checkout", args)
            self.assertNotIn("pull", args)
            self.assertNotIn("clean", args)

    def test_invalid_json_raises_before_verification(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            lock_path = Path(temporary) / "sources.lock.json"
            lock_path.write_text("{not-json", encoding="utf-8")
            runner = FakeRunner({})
            with self.assertRaises(SourceLockError):
                verify_sources(lock_path, Path(temporary) / "external", runner)
            self.assertEqual(runner.calls, [])

    def test_missing_lock_file_raises(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            runner = FakeRunner({})
            with self.assertRaises(SourceLockError):
                verify_sources(Path(temporary) / "missing.json", Path(temporary) / "external", runner)
            self.assertEqual(runner.calls, [])

    def test_invalid_utf8_lock_raises_and_cli_returns_nonzero(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            lock_path = root / "sources.lock.json"
            lock_path.write_bytes(b"\xff\xfe\x00")
            runner = FakeRunner({})
            with self.assertRaises(SourceLockError):
                load_lock(lock_path)
            stdout = io.StringIO()
            stderr = io.StringIO()
            with redirect_stdout(stdout), redirect_stderr(stderr):
                code = main(["--lock", str(lock_path), "--external-root", str(root / "external")], runner=runner)
        self.assertEqual(code, 1)
        self.assertEqual(stdout.getvalue(), "")
        self.assertIn("source verification error", stderr.getvalue())
        self.assertIn("read lock file", stderr.getvalue())
        self.assertEqual(runner.calls, [])

    def test_invalid_schema_and_projects_list_rejected(self) -> None:
        for mutator in (
            lambda data: data.update(schema="aegis-external-sources-v2"),
            lambda data: data.pop("schema"),
            lambda data: data.update(projects=[]),
            lambda data: data.update(projects="not-a-list"),
            lambda data: data.update(projects=[{}]),
        ):
            lock = make_lock()
            mutator(lock)
            with self.subTest(lock=lock):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_duplicate_name_or_directory_rejected(self) -> None:
        for field, value in (
            ("name", "sregym"),
            ("directory", "SREGym"),
        ):
            lock = make_lock()
            lock["projects"][1][field] = value
            with self.subTest(field=field, value=value):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_invalid_directory_rejected(self) -> None:
        for directory in ("/abs/SREGym", "../SREGym", "a/b", "..", ".", "", "a\\b", "a//b"):
            lock = make_lock()
            lock["projects"][0]["directory"] = directory
            with self.subTest(directory=directory):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_invalid_repository_rejected(self) -> None:
        for repository in (
            "http://github.com/SREGym/SREGym.git",
            "https://user@github.com/SREGym/SREGym.git",
            "https://user:password@github.com/SREGym/SREGym.git",
            "git@github.com:SREGym/SREGym.git",
            "https:///missing-host",
            "",
            123,
        ):
            lock = make_lock()
            lock["projects"][0]["repository"] = repository
            with self.subTest(repository=repository):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_invalid_commit_rejected(self) -> None:
        for commit in (
            COMMIT_A.upper(),
            COMMIT_A[:39],
            COMMIT_A + "0",
            "g" * 40,
            "",
            None,
        ):
            lock = make_lock()
            lock["projects"][0]["commit"] = commit
            with self.subTest(commit=commit):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_invalid_license_rejected(self) -> None:
        cases = [
            ("spdx", None),
            ("spdx", ""),
            ("path", "/etc/passwd"),
            ("path", "../LICENSE"),
            ("path", "licenses/../../LICENSE"),
            ("path", ""),
            ("path", 5),
            ("sha256", "A" * 64),
            ("sha256", "a" * 63),
            ("sha256", "z" * 64),
            ("sha256", None),
        ]
        for field, value in cases:
            lock = make_lock()
            lock["projects"][0]["license"][field] = value
            with self.subTest(field=field, value=value):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_license_must_be_object(self) -> None:
        lock = make_lock()
        lock["projects"][0]["license"] = "MIT"
        with self.assertRaises(SourceLockError):
            validate_lock(lock)

    def test_invalid_gitlinks_rejected(self) -> None:
        cases = [
            ["not", "an", "object"],
            {"../escape": COMMIT_A},
            {"/abs": COMMIT_A},
            {"": COMMIT_A},
            {"valid": COMMIT_A.upper()},
            {"valid": COMMIT_A[:39]},
            {"valid": 123},
        ]
        for gitlinks in cases:
            lock = make_lock()
            lock["projects"][0]["gitlinks"] = gitlinks
            with self.subTest(gitlinks=gitlinks):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_missing_project_fields_rejected(self) -> None:
        for field in ("name", "directory", "repository", "commit", "license", "gitlinks"):
            lock = make_lock()
            del lock["projects"][0][field]
            with self.subTest(field=field):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)
        for field in ("spdx", "path", "sha256"):
            lock = make_lock()
            del lock["projects"][0]["license"][field]
            with self.subTest(license_field=field):
                with self.assertRaises(SourceLockError):
                    validate_lock(lock)

    def test_missing_directory_raises_without_verifying_that_project(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external = root / "external"
            write_external(external, lock)
            (external / "RCAEval" / "LICENSE").unlink()
            (external / "RCAEval").rmdir()
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(expected_outputs(lock))
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, external, runner)
        self.assertIn("project rcaeval", str(captured.exception))
        self.assertIn("directory missing", str(captured.exception))
        self.assertTrue(all(Path(args[2]).name == "SREGym" for args in runner.calls))

    def test_wrong_origin_raises_and_hides_actual_credentials(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            outputs = expected_outputs(lock)
            outputs[("SREGym", ("remote", "get-url", "origin"))] = (
                "https://user:secret-token@github.com/other/repo.git\n"
            )
            runner = FakeRunner(outputs)
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project sregym", message)
        self.assertIn("origin mismatch", message)
        self.assertNotIn("secret-token", message)
        self.assertNotIn("user:", message)

    def test_wrong_head_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            outputs = expected_outputs(lock)
            outputs[("RCAEval", ("rev-parse", "HEAD"))] = "d" * 40 + "\n"
            runner = FakeRunner(outputs)
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project rcaeval", message)
        self.assertIn("HEAD mismatch", message)

    def test_wrong_gitlink_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            outputs = expected_outputs(lock)
            outputs[("SREGym", ("rev-parse", "HEAD:SREGym-applications"))] = "e" * 40 + "\n"
            runner = FakeRunner(outputs)
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project sregym", message)
        self.assertIn("gitlink SREGym-applications mismatch", message)

    def test_wrong_license_hash_raises(self) -> None:
        lock = make_lock()
        lock["projects"][0]["license"]["sha256"] = "0" * 64
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(expected_outputs(lock))
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project sregym", message)
        self.assertIn("license sha256 mismatch", message)

    def test_missing_license_file_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            (root / "external" / "SREGym" / "LICENSE.txt").unlink()
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(expected_outputs(lock))
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        self.assertIn("project sregym", str(captured.exception))
        self.assertIn("read license file failed", str(captured.exception))

    def test_license_symlink_escape_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            outside = root / "outside-LICENSE"
            outside.write_bytes(license_content("SREGym"))
            license_path = root / "external" / "SREGym" / "LICENSE.txt"
            license_path.unlink()
            license_path.symlink_to(outside)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(expected_outputs(lock))
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        self.assertIn("project sregym", str(captured.exception))
        self.assertIn("license path escapes project directory", str(captured.exception))

    def test_git_command_nonzero_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(
                expected_outputs(lock),
                failures={("SREGym", ("rev-parse", "HEAD")): (128, "fatal: bad git dir\n")},
            )
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project sregym", message)
        self.assertIn("exit code 128", message)
        self.assertIn("bad git dir", message)

    def test_git_runner_exception_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(
                expected_outputs(lock),
                exceptions={("SREGym", ("remote", "get-url", "origin")): OSError("git missing")},
            )
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project sregym", message)
        self.assertIn("git origin failed to run", message)
        self.assertIn("git missing", message)

    def test_empty_git_output_raises(self) -> None:
        for key in (
            ("SREGym", ("remote", "get-url", "origin")),
            ("SREGym", ("rev-parse", "HEAD")),
            ("SREGym", ("rev-parse", "HEAD:SREGym-applications")),
        ):
            lock = make_lock()
            with tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                write_external(root / "external", lock)
                lock_path = root / "sources.lock.json"
                lock_path.write_text(json.dumps(lock), encoding="utf-8")
                runner = FakeRunner(expected_outputs(lock), empty={key})
                with self.subTest(key=key):
                    with self.assertRaises(SourceVerificationError) as captured:
                        verify_sources(lock_path, root / "external", runner)
                    self.assertIn("project sregym", str(captured.exception))
                    self.assertIn("empty output", str(captured.exception))

    def test_dirty_working_tree_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            outputs = expected_outputs(lock)
            outputs[("RCAEval", ("status", "--porcelain"))] = " M README.md\n?? stray.txt\n"
            runner = FakeRunner(outputs)
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project rcaeval", message)
        self.assertIn("working tree is not clean", message)
        self.assertIn("stray.txt", message)

    def test_git_status_failure_raises(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(
                expected_outputs(lock),
                failures={("SREGym", ("status", "--porcelain")): (128, "fatal: not a git repository\n")},
            )
            with self.assertRaises(SourceVerificationError) as captured:
                verify_sources(lock_path, root / "external", runner)
        message = str(captured.exception)
        self.assertIn("project sregym", message)
        self.assertIn("git status failed with exit code 128", message)
        self.assertIn("not a git repository", message)

    def test_cli_success_prints_verified_projects(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            write_external(root / "external", lock)
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(expected_outputs(lock))
            stdout = io.StringIO()
            stderr = io.StringIO()
            with redirect_stdout(stdout), redirect_stderr(stderr):
                code = main(["--lock", str(lock_path), "--external-root", str(root / "external")], runner=runner)
        self.assertEqual(code, 0)
        self.assertEqual(stderr.getvalue(), "")
        self.assertIn(f"sregym SREGym {COMMIT_A}", stdout.getvalue())
        self.assertIn(f"rcaeval RCAEval {COMMIT_B}", stdout.getvalue())

    def test_cli_failure_prints_error_and_returns_nonzero(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            lock_path = root / "sources.lock.json"
            bad = make_lock()
            bad["schema"] = "wrong"
            lock_path.write_text(json.dumps(bad), encoding="utf-8")
            runner = FakeRunner({})
            stdout = io.StringIO()
            stderr = io.StringIO()
            with redirect_stdout(stdout), redirect_stderr(stderr):
                code = main(["--lock", str(lock_path), "--external-root", str(root / "external")], runner=runner)
        self.assertEqual(code, 1)
        self.assertEqual(stdout.getvalue(), "")
        self.assertIn("source verification error", stderr.getvalue())
        self.assertIn("schema", stderr.getvalue())
        self.assertEqual(runner.calls, [])

    def test_cli_verification_failure_returns_nonzero(self) -> None:
        lock = make_lock()
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            external = root / "external"
            write_external(external, lock)
            (external / "RCAEval" / "LICENSE").unlink()
            (external / "RCAEval").rmdir()
            lock_path = root / "sources.lock.json"
            lock_path.write_text(json.dumps(lock), encoding="utf-8")
            runner = FakeRunner(expected_outputs(lock))
            stdout = io.StringIO()
            stderr = io.StringIO()
            with redirect_stdout(stdout), redirect_stderr(stderr):
                code = main(["--lock", str(lock_path), "--external-root", str(external)], runner=runner)
        self.assertEqual(code, 1)
        self.assertEqual(stdout.getvalue(), "")
        self.assertIn("source verification error", stderr.getvalue())
        self.assertIn("project rcaeval", stderr.getvalue())
        self.assertIn("directory missing", stderr.getvalue())

    def test_load_lock_validates_file(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            lock_path = Path(temporary) / "sources.lock.json"
            lock_path.write_text(json.dumps(make_lock()), encoding="utf-8")
            data = load_lock(lock_path)
        self.assertEqual(len(data["projects"]), 2)
        tampered = copy.deepcopy(data)
        tampered["projects"][0]["commit"] = "bad"
        with self.assertRaises(SourceLockError):
            validate_lock(tampered)


if __name__ == "__main__":
    unittest.main()
