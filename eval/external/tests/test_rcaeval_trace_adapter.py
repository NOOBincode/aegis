from __future__ import annotations

import contextlib
import io
import json
import sys
import tempfile
import unittest
import warnings
from pathlib import Path
from unittest import mock

import numpy as np
import pandas as pd

ROOT = Path(__file__).resolve().parents[3]
if str(ROOT) not in sys.path:
    sys.path.insert(0, str(ROOT))

from eval.external import rcaeval_trace_adapter as adapter

INJECT_SECONDS = 100
INJECT_US = 100_000_000
CANDIDATES = {"svc-a", "svc-b"}


def make_valid_frame() -> pd.DataFrame:
    starts = [
        90_000_000,
        90_000_001,
        100_000_000,
        90_000_000,
        90_000_001,
        100_000_001,
    ]
    durations = [
        1_000_000,
        1_000_000,
        5_000_000,
        1_000_000,
        1_000_000,
        5_000_000,
    ]
    return pd.DataFrame(
        {
            "time": ["00:01"] * 6,
            "serviceName": ["svc-a"] * 3 + ["svc-b"] * 3,
            "methodName": [np.nan] * 6,
            "operationName": ["opA"] * 3 + ["opB"] * 3,
            "startTimeMillis": [value // 1000 for value in starts],
            "startTime": starts,
            "duration": durations,
        }
    )


def prepare(frame: pd.DataFrame, candidates=CANDIDATES, inject_time_us=INJECT_US):
    return adapter.prepare_trace_frame(
        frame, candidate_services=candidates, inject_time_us=inject_time_us
    )


def write_case_dir(
    root: Path,
    fault_dir: str,
    index: str,
    frame: pd.DataFrame,
    *,
    inject_text: str | None = None,
    metrics_header: str = "time,svc-a_cpu,svc-b_cpu\n90,1.0,1.0\n",
) -> Path:
    case_path = root / fault_dir / index
    case_path.mkdir(parents=True, exist_ok=True)
    (case_path / adapter.INJECT_TIME_FILE).write_text(
        inject_text if inject_text is not None else str(INJECT_SECONDS),
        encoding="utf-8",
    )
    (case_path / adapter.SIMPLE_METRICS_FILE).write_text(metrics_header, encoding="utf-8")
    frame.to_csv(case_path / adapter.TRACES_FILE, index=False)
    return case_path


def run_main(argv):
    stderr = io.StringIO()
    with contextlib.redirect_stderr(stderr):
        code = adapter.main(argv)
    return code, stderr.getvalue()


class InjectTimeTests(unittest.TestCase):
    def test_parse_inject_time_accepts_positive_integer_strings(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            path = root / "inject_time.txt"
            path.write_text("1705918105", encoding="utf-8")
            self.assertEqual(adapter.parse_inject_time(path), 1705918105)
            path.write_text("42\n", encoding="utf-8")
            self.assertEqual(adapter.parse_inject_time(path), 42)

    def test_parse_inject_time_rejects_non_positive_integer_strings(self):
        bad_values = [
            "0",
            "-1",
            "+1",
            "1.0",
            "1e3",
            "-0",
            "",
            "   ",
            "abc",
            "1_000",
            "١٢",
            "True",
            "None",
            "12 34",
        ]
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "inject_time.txt"
            for value in bad_values:
                with self.subTest(value=value):
                    path.write_text(value, encoding="utf-8")
                    with self.assertRaises(adapter.TraceInputError):
                        adapter.parse_inject_time(path)

    def test_parse_inject_time_missing_file_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(adapter.TraceInputError):
                adapter.parse_inject_time(Path(tmp) / "missing.txt")

    def test_seconds_to_microseconds_single_boundary_conversion(self):
        self.assertEqual(adapter.seconds_to_microseconds(1), 1_000_000)
        self.assertEqual(adapter.seconds_to_microseconds(1705918105), 1705918105000000)

    def test_seconds_to_microseconds_rejects_bool_float_none_and_non_positive(self):
        for value in (True, False, 1.0, 100.0, None, "100", 0, -1, []):
            with self.subTest(value=repr(value)):
                with self.assertRaises(adapter.TraceInputError):
                    adapter.seconds_to_microseconds(value)

    def test_end_equal_to_inject_time_is_anomalous_and_strictly_before_is_normal(self):
        starts = [90_000_000, 90_000_001, 95_000_000]
        durations = [1_000_000, 1_000_000, 5_000_000]
        boundary = pd.DataFrame(
            {
                "time": ["00:01"] * 3,
                "serviceName": ["svc-a"] * 3,
                "methodName": [np.nan] * 3,
                "operationName": ["opA"] * 3,
                "startTimeMillis": [value // 1000 for value in starts],
                "startTime": starts,
                "duration": durations,
            }
        )
        work = prepare(boundary, candidates={"svc-a"})
        self.assertEqual(len(work), 3)

        before_starts = [90_000_000, 90_000_001, 94_999_999]
        strictly_before = pd.DataFrame(
            {
                "time": ["00:01"] * 3,
                "serviceName": ["svc-a"] * 3,
                "methodName": [np.nan] * 3,
                "operationName": ["opA"] * 3,
                "startTimeMillis": [value // 1000 for value in before_starts],
                "startTime": before_starts,
                "duration": durations,
            }
        )
        with self.assertRaisesRegex(adapter.TraceInputError, "anomalous trace partition is empty"):
            prepare(strictly_before, candidates={"svc-a"})


class TraceFrameValidationTests(unittest.TestCase):
    def test_missing_required_columns_fail(self):
        for column in adapter.REQUIRED_TRACE_COLUMNS:
            with self.subTest(column=column):
                frame = make_valid_frame().drop(columns=[column])
                with self.assertRaisesRegex(adapter.TraceInputError, "missing required trace columns"):
                    prepare(frame)

    def test_time_and_duration_validation(self):
        mutations = {
            "float startTime": lambda frame: frame.assign(
                startTime=frame["startTime"].astype(float)
            ),
            "float startTimeMillis": lambda frame: frame.assign(
                startTimeMillis=frame["startTimeMillis"].astype(float)
            ),
            "null nullable startTime": lambda frame: _with_nullable_na(frame, "startTime"),
            "float duration": lambda frame: frame.assign(
                duration=frame["duration"].astype(float)
            ),
            "bool duration": lambda frame: frame.assign(duration=frame["duration"] > 0),
            "negative duration": lambda frame: _set_cell(frame, 0, "duration", -1),
            "millis mismatch": lambda frame: _increment_cell(
                frame, 0, "startTimeMillis", 1
            ),
            "millisecond startTime unit": lambda frame: frame.assign(
                startTime=frame["startTime"] // 1000
            ),
            "nan startTime": lambda frame: frame.assign(
                startTime=frame["startTime"].astype(float).where(frame.index != 0)
            ),
            "inf duration": lambda frame: frame.assign(
                duration=frame["duration"].astype(float).where(frame.index != 0, np.inf)
            ),
        }
        for name, mutate in mutations.items():
            with self.subTest(name=name):
                frame = mutate(make_valid_frame())
                with self.assertRaises(adapter.TraceInputError):
                    prepare(frame)

    def test_service_name_validation(self):
        for bad_value in ("", "   ", "svc_a", None, np.nan, 123):
            with self.subTest(value=repr(bad_value)):
                frame = make_valid_frame()
                frame["serviceName"] = frame["serviceName"].astype(object)
                frame.loc[0, "serviceName"] = bad_value
                with self.assertRaises(adapter.TraceInputError):
                    prepare(frame)

    def test_method_and_operation_validation(self):
        frame = make_valid_frame()
        frame["operationName"] = frame["operationName"].astype(object)
        frame.loc[0, "operationName"] = None
        with self.assertRaisesRegex(
            adapter.TraceInputError, "methodName and operationName cannot both be missing"
        ):
            prepare(frame)

        for column in ("methodName", "operationName"):
            with self.subTest(column=column):
                frame = make_valid_frame()
                frame[column] = frame[column].astype(object)
                frame.loc[0, column] = 123
                with self.assertRaisesRegex(adapter.TraceInputError, "must be strings"):
                    prepare(frame)

    def test_method_name_takes_precedence_over_operation_name(self):
        frame = make_valid_frame()
        frame["methodName"] = frame["methodName"].astype(object)
        frame.loc[0, "methodName"] = "customMethod"
        extra_row = pd.DataFrame(
            [
                {
                    "time": "00:01",
                    "serviceName": "svc-a",
                    "methodName": np.nan,
                    "operationName": "opA",
                    "startTimeMillis": 90_000,
                    "startTime": 90_000_002,
                    "duration": 1_000_000,
                }
            ],
            columns=frame.columns,
        )
        frame = pd.concat([frame, extra_row], ignore_index=True)
        work = prepare(frame)
        self.assertEqual(work.loc[0, "operation"], "svc-a_customMethod")
        self.assertEqual(work.loc[1, "operation"], "svc-a_opA")

    def test_unknown_observed_service_fails(self):
        frame = make_valid_frame()
        frame.loc[0, "serviceName"] = "svc-x"
        with self.assertRaisesRegex(adapter.TraceInputError, "not in simple_metrics candidates"):
            prepare(frame)

    def test_database_service_names_use_official_mapping(self):
        frame = make_valid_frame()
        frame["serviceName"] = frame["serviceName"].replace({"svc-a": "svc-a-db"})
        work = prepare(frame, candidates={"svc-a", "svc-b"})
        self.assertEqual(work.loc[0, "operation"], "svc-a-db_opA")
        self.assertEqual(
            [node.entity for node in adapter.official_service_ranks(work["operation"].tolist())][:2],
            ["svc-a", "svc-b"],
        )

    def test_candidate_services_must_be_non_empty_and_valid(self):
        for candidates in (set(), "svc-a", ["svc-a", ""]):
            with self.subTest(candidates=repr(candidates)):
                with self.assertRaises(adapter.TraceInputError):
                    prepare(make_valid_frame(), candidates=candidates)

    def test_empty_partitions_fail(self):
        normal_empty = make_valid_frame()
        starts = [INJECT_US] * len(normal_empty)
        normal_empty["startTime"] = starts
        normal_empty["startTimeMillis"] = [value // 1000 for value in starts]
        with self.assertRaisesRegex(adapter.TraceInputError, "normal trace partition is empty"):
            prepare(normal_empty)

        anomal_empty = make_valid_frame()
        anomal_empty.loc[[2, 5], "startTime"] = 90_000_000
        anomal_empty["startTimeMillis"] = anomal_empty["startTime"] // 1000
        with self.assertRaisesRegex(
            adapter.TraceInputError, "anomalous trace partition is empty"
        ):
            prepare(anomal_empty)

    def test_anomalous_operation_requires_at_least_two_normal_samples(self):
        for normal_rows in (0, 1):
            with self.subTest(normal_rows=normal_rows):
                frame = make_valid_frame()
                extra_rows = []
                for index in range(normal_rows):
                    start = 90_000_000 + index
                    extra_rows.append(
                        {
                            "time": "00:01",
                            "serviceName": "svc-c",
                            "methodName": np.nan,
                            "operationName": "opC",
                            "startTimeMillis": start // 1000,
                            "startTime": start,
                            "duration": 1_000_000,
                        }
                    )
                extra_rows.append(
                    {
                        "time": "00:02",
                        "serviceName": "svc-c",
                        "methodName": np.nan,
                        "operationName": "opC",
                        "startTimeMillis": INJECT_US // 1000,
                        "startTime": INJECT_US,
                        "duration": 5_000_000,
                    }
                )
                combined = pd.concat(
                    [frame, pd.DataFrame(extra_rows, columns=frame.columns)],
                    ignore_index=True,
                )
                with self.assertRaisesRegex(
                    adapter.TraceInputError, "at least two normal samples"
                ):
                    prepare(combined, candidates={"svc-a", "svc-b", "svc-c"})


def _set_cell(frame: pd.DataFrame, row: int, column: str, value) -> pd.DataFrame:
    result = frame.copy(deep=True)
    result.loc[row, column] = value
    return result


def _increment_cell(frame: pd.DataFrame, row: int, column: str, delta: int) -> pd.DataFrame:
    result = frame.copy(deep=True)
    result.loc[row, column] = result.loc[row, column] + delta
    return result


def _with_nullable_na(frame: pd.DataFrame, column: str) -> pd.DataFrame:
    result = frame.copy(deep=True)
    result[column] = result[column].astype("Int64")
    result.loc[0, column] = pd.NA
    return result


class PreparationTests(unittest.TestCase):
    def test_returns_deep_copy_with_object_dtypes_and_does_not_mutate_input(self):
        original = make_valid_frame()
        snapshot = original.copy(deep=True)
        work = prepare(original)

        pd.testing.assert_frame_equal(original, snapshot, check_dtype=True)
        self.assertNotIn("operation", original.columns)
        self.assertIn("operation", work.columns)
        self.assertIsNot(work, original)
        for column in ("serviceName", "methodName", "operationName", "operation"):
            self.assertEqual(work[column].dtype, object, column)
        self.assertEqual(
            work["operation"].tolist(),
            ["svc-a_opA", "svc-a_opA", "svc-a_opA", "svc-b_opB", "svc-b_opB", "svc-b_opB"],
        )

        work.loc[0, "duration"] = 123
        work["mutated"] = 1
        pd.testing.assert_frame_equal(original, snapshot, check_dtype=True)

    def test_prepare_emits_no_pandas4_warning(self):
        pandas4_warning = getattr(pd.errors, "Pandas4Warning", None)
        with warnings.catch_warnings(record=True) as caught:
            warnings.simplefilter("always")
            prepare(make_valid_frame())
        if pandas4_warning is not None:
            matching = [item for item in caught if issubclass(item.category, pandas4_warning)]
            self.assertEqual([str(item.message) for item in matching], [])


class AlgorithmCallTests(unittest.TestCase):
    def test_real_small_dataframe_algorithm(self):
        source = make_valid_frame()
        snapshot = source.copy(deep=True)
        work = prepare(source)
        ranks, duration = adapter.call_tracerca(work, INJECT_US)

        self.assertEqual(ranks, ["svc-a_opA", "svc-b_opB"])
        self.assertIsInstance(duration, float)
        self.assertGreaterEqual(duration, 0.0)
        pd.testing.assert_frame_equal(source, snapshot, check_dtype=True)
        service_entities = [node.entity for node in adapter.official_service_ranks(ranks)]
        self.assertEqual(service_entities, ["svc-a", "svc-b"])

    def test_upstream_error_is_wrapped_and_cause_preserved(self):
        work = prepare(make_valid_frame())
        upstream_error = RuntimeError("upstream boom")
        with mock.patch.object(adapter, "tracerca", side_effect=upstream_error):
            with self.assertRaises(adapter.TraceInputError) as ctx:
                adapter.call_tracerca(work, INJECT_US)
        self.assertIs(ctx.exception.__cause__, upstream_error)
        self.assertIn("upstream boom", str(ctx.exception))

    def test_invalid_ranks_fail_without_fallback(self):
        bad_results = [
            ("not dict", ["svc-a_opA"]),
            ("missing ranks", {}),
            ("empty ranks", {"ranks": []}),
            ("string ranks", {"ranks": "svc-a_opA"}),
            ("non string rank", {"ranks": [123]}),
            ("empty string rank", {"ranks": [""]}),
            ("whitespace rank", {"ranks": ["   "]}),
            ("duplicate ranks", {"ranks": ["svc-a_opA", "svc-a_opA"]}),
            ("unknown operation", {"ranks": ["svc-x_op"]}),
        ]
        for name, result in bad_results:
            with self.subTest(name=name):
                work = prepare(make_valid_frame())
                with mock.patch.object(adapter, "tracerca", return_value=result):
                    with self.assertRaises(adapter.TraceInputError):
                        adapter.call_tracerca(work, INJECT_US)

    def test_calls_locked_tracerca_with_microseconds_and_object_dtypes(self):
        captured = {}

        def fake_tracerca(frame, inject_time_us):
            captured["inject_time_us"] = inject_time_us
            captured["dtypes"] = {
                column: frame[column].dtype
                for column in ("serviceName", "methodName", "operationName", "operation")
            }
            captured["operations"] = frame["operation"].tolist()
            return {"ranks": ["svc-a_opA", "svc-b_opB"]}

        work = prepare(make_valid_frame())
        with mock.patch.object(adapter, "tracerca", side_effect=fake_tracerca):
            ranks, duration = adapter.call_tracerca(work, INJECT_US)
        self.assertEqual(ranks, ["svc-a_opA", "svc-b_opB"])
        self.assertIsInstance(duration, float)
        self.assertGreaterEqual(duration, 0.0)
        self.assertEqual(captured["inject_time_us"], INJECT_US)
        for column, dtype in captured["dtypes"].items():
            self.assertEqual(dtype, object, column)
        self.assertIn("svc-a_opA", captured["operations"])


class RunCaseTests(unittest.TestCase):
    def test_run_case_real_files_and_algorithm(self):
        with tempfile.TemporaryDirectory() as tmp:
            case_path = write_case_dir(Path(tmp), "svc-a_cpu", "1", make_valid_frame())
            result = adapter.run_case(case_path)

        self.assertEqual(result["case_id"], "svc-a_cpu_1")
        self.assertEqual(result["ground_truth_service"], "svc-a")
        self.assertEqual(result["inject_time_seconds"], INJECT_SECONDS)
        self.assertEqual(result["inject_time_us"], INJECT_US)
        self.assertEqual(result["observed_candidate_count"], 2)
        self.assertIs(result["answer_in_candidates"], True)
        self.assertEqual(result["operation_ranks"], ["svc-a_opA", "svc-b_opB"])
        self.assertEqual(result["service_ranks"], ["svc-a", "svc-b"])
        self.assertIsInstance(result["algorithm_duration_seconds"], float)
        self.assertGreaterEqual(result["algorithm_duration_seconds"], 0.0)
        self.assertEqual(result["indicator_metrics"], {"status": "not_supported"})

    def test_ground_truth_absent_from_observed_is_preserved_as_false(self):
        with tempfile.TemporaryDirectory() as tmp:
            case_path = write_case_dir(Path(tmp), "svc-z_cpu", "1", make_valid_frame())
            result = adapter.run_case(case_path)

        self.assertEqual(result["case_id"], "svc-z_cpu_1")
        self.assertEqual(result["ground_truth_service"], "svc-z")
        self.assertIs(result["answer_in_candidates"], False)
        self.assertEqual(result["operation_ranks"], ["svc-a_opA", "svc-b_opB"])
        self.assertEqual(result["indicator_metrics"], {"status": "not_supported"})

    def test_mutating_algorithm_does_not_change_loaded_caller_frame(self):
        original = make_valid_frame()
        snapshot = original.copy(deep=True)

        def mutating_tracerca(frame, inject_time_us):
            frame["mutated"] = 1
            frame["mean"] = 42
            frame.loc[frame.index[0], "duration"] = 999
            return {"ranks": ["svc-a_opA", "svc-b_opB"]}

        with tempfile.TemporaryDirectory() as tmp:
            case_path = write_case_dir(Path(tmp), "svc-a_cpu", "1", make_valid_frame())
            with mock.patch.object(adapter, "load_trace_frame", return_value=original):
                with mock.patch.object(adapter, "tracerca", side_effect=mutating_tracerca):
                    result = adapter.run_case(case_path)

        pd.testing.assert_frame_equal(original, snapshot, check_dtype=True)
        self.assertNotIn("mutated", original.columns)
        self.assertEqual(result["operation_ranks"], ["svc-a_opA", "svc-b_opB"])

    def test_missing_case_directory_fails(self):
        with tempfile.TemporaryDirectory() as tmp:
            with self.assertRaises(adapter.TraceInputError):
                adapter.run_case(Path(tmp) / "missing")


class AggregationTests(unittest.TestCase):
    def test_official_evaluator_expected_service_metrics(self):
        cases = [
            {
                "operation_ranks": ["svc-a_op", "svc-b_op", "svc-c_op"],
                "ground_truth_service": "svc-b",
                "observed_candidate_count": 3,
                "answer_in_candidates": True,
            },
            {
                "operation_ranks": ["svc-c_op1", "svc-a_op", "svc-c_op2"],
                "ground_truth_service": "svc-a",
                "observed_candidate_count": 3,
                "answer_in_candidates": True,
            },
            {
                "operation_ranks": ["svc-d_op"],
                "ground_truth_service": "missing-service",
                "observed_candidate_count": 1,
                "answer_in_candidates": False,
            },
        ]
        metrics = adapter.aggregate_service_metrics(cases)
        self.assertEqual(set(metrics), {"AC@1", "AC@3", "AC@5", "Avg@5"})
        self.assertAlmostEqual(metrics["AC@1"], 0.0)
        self.assertAlmostEqual(metrics["AC@3"], 2.0 / 3.0)
        self.assertAlmostEqual(metrics["AC@5"], 2.0 / 3.0)
        self.assertAlmostEqual(metrics["Avg@5"], 8.0 / 15.0)

    def test_aggregation_rejects_empty_and_invalid_case_lists(self):
        for bad_cases in ([], None, "case", ()):
            with self.subTest(cases=repr(bad_cases)):
                with self.assertRaises(adapter.TraceInputError):
                    adapter.aggregate_service_metrics(bad_cases)

        valid_case = {
            "operation_ranks": ["svc-a_op"],
            "ground_truth_service": "svc-a",
            "observed_candidate_count": 1,
            "answer_in_candidates": True,
        }
        for field in (
            "operation_ranks",
            "ground_truth_service",
            "observed_candidate_count",
            "answer_in_candidates",
        ):
            with self.subTest(missing_field=field):
                case = dict(valid_case)
                del case[field]
                with self.assertRaises(adapter.TraceInputError):
                    adapter.aggregate_service_metrics([case])

        bad_flag_case = dict(valid_case, answer_in_candidates="yes")
        with self.assertRaises(adapter.TraceInputError):
            adapter.aggregate_service_metrics([bad_flag_case])


class CliTests(unittest.TestCase):
    def test_cli_single_case_success(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            case_path = write_case_dir(root, "svc-a_cpu", "1", make_valid_frame())
            output_path = root / "result-one.json"
            code, stderr = run_main(
                ["--case", str(case_path), "--output", str(output_path)]
            )
            self.assertEqual(code, 0, stderr)
            payload = json.loads(output_path.read_text(encoding="utf-8"))

        self.assertEqual(payload["schema"], "aegis-tracerca-service-smoke-v1")
        self.assertEqual(payload["method"], "tracerca")
        self.assertEqual(len(payload["cases"]), 1)
        case = payload["cases"][0]
        self.assertEqual(case["case_id"], "svc-a_cpu_1")
        self.assertEqual(case["indicator_metrics"], {"status": "not_supported"})
        self.assertEqual(set(payload["service_metrics"]), {"AC@1", "AC@3", "AC@5", "Avg@5"})
        self.assertAlmostEqual(payload["service_metrics"]["AC@1"], 1.0)
        self.assertAlmostEqual(payload["service_metrics"]["AC@3"], 1.0)
        self.assertAlmostEqual(payload["service_metrics"]["AC@5"], 1.0)
        self.assertAlmostEqual(payload["service_metrics"]["Avg@5"], 1.0)
        self.assertNotIn("indicator_metrics", payload["service_metrics"])

    def test_cli_multiple_cases_aggregate(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            case_one = write_case_dir(root, "svc-a_cpu", "1", make_valid_frame())
            case_two = write_case_dir(root, "svc-b_cpu", "2", make_valid_frame())
            output_path = root / "result-two.json"
            code, stderr = run_main(
                [
                    "--case",
                    str(case_one),
                    "--case",
                    str(case_two),
                    "--output",
                    str(output_path),
                ]
            )
            self.assertEqual(code, 0, stderr)
            payload = json.loads(output_path.read_text(encoding="utf-8"))

        self.assertEqual(len(payload["cases"]), 2)
        self.assertEqual(
            [case["case_id"] for case in payload["cases"]],
            ["svc-a_cpu_1", "svc-b_cpu_2"],
        )
        metrics = payload["service_metrics"]
        self.assertEqual(set(metrics), {"AC@1", "AC@3", "AC@5", "Avg@5"})
        self.assertAlmostEqual(metrics["AC@1"], 0.5)
        self.assertAlmostEqual(metrics["AC@3"], 1.0)
        self.assertAlmostEqual(metrics["AC@5"], 1.0)
        self.assertAlmostEqual(metrics["Avg@5"], 0.9)

    def test_cli_failure_does_not_write_output(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            good_case = write_case_dir(root, "svc-a_cpu", "1", make_valid_frame())
            bad_case = write_case_dir(
                root, "svc-a_cpu", "2", make_valid_frame(), inject_text="0"
            )

            cases = [
                ("missing directory", [str(root / "missing")]),
                ("invalid case after valid case", [str(good_case), str(bad_case)]),
                ("invalid case content", [str(bad_case)]),
            ]
            for index, (name, case_args) in enumerate(cases):
                with self.subTest(name=name):
                    output_path = root / f"failed-{index}.json"
                    argv = []
                    for case_arg in case_args:
                        argv.extend(["--case", case_arg])
                    argv.extend(["--output", str(output_path)])
                    code, stderr = run_main(argv)
                    self.assertNotEqual(code, 0)
                    self.assertNotEqual(stderr.strip(), "")
                    self.assertFalse(output_path.exists())

    def test_cli_refuses_existing_output_and_keeps_contents(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            case_path = write_case_dir(root, "svc-a_cpu", "1", make_valid_frame())
            output_path = root / "existing.json"
            output_path.write_text("keep", encoding="utf-8")
            code, _ = run_main(
                ["--case", str(case_path), "--output", str(output_path)]
            )
            self.assertNotEqual(code, 0)
            self.assertEqual(output_path.read_text(encoding="utf-8"), "keep")

    def test_cli_requires_output_and_at_least_one_case(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            case_path = write_case_dir(root, "svc-a_cpu", "1", make_valid_frame())
            with contextlib.redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit) as ctx:
                    adapter.main(["--case", str(case_path)])
            self.assertNotEqual(ctx.exception.code, 0)
            with contextlib.redirect_stderr(io.StringIO()):
                with self.assertRaises(SystemExit) as ctx:
                    adapter.main(["--output", str(root / "no-case.json")])
            self.assertNotEqual(ctx.exception.code, 0)
            self.assertFalse((root / "no-case.json").exists())


if __name__ == "__main__":
    unittest.main()
