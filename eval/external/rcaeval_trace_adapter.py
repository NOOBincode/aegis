"""Narrow TraceRCA adapter over the locked RCAEval checkout.

This module only adapts one or more prepared RCAEval case directories to the
locked ``RCAEval.e2e.tracerca.tracerca`` algorithm and scores the resulting
operation ranking at the service level with the official ``Evaluator`` and
``Node`` classes. It is an adapter, not a dataset runner or source-lock checker.
"""

from __future__ import annotations

import argparse
import json
import math
import re
import sys
import time
from collections.abc import Iterable, Mapping, Sequence
from pathlib import Path
from typing import Any

import pandas as pd

from RCAEval.benchmark.evaluation import Evaluator
from RCAEval.benchmark.scoring import service_ranks as official_service_ranks
from RCAEval.benchmark.scoring import to_service
from RCAEval.classes.graph import Node
from RCAEval.e2e.tracerca import tracerca

SCHEMA = "aegis-tracerca-service-smoke-v1"
METHOD = "tracerca"

REQUIRED_TRACE_COLUMNS = (
    "serviceName",
    "methodName",
    "operationName",
    "startTimeMillis",
    "startTime",
    "duration",
)
INTEGER_TIME_COLUMNS = ("startTimeMillis", "startTime", "duration")
STRING_INDICATOR_COLUMNS = ("serviceName", "methodName", "operationName")

INJECT_TIME_FILE = "inject_time.txt"
SIMPLE_METRICS_FILE = "simple_metrics.csv"
TRACES_FILE = "traces.csv"

_POSITIVE_INT_PATTERN = re.compile(r"^[0-9]+$")
_CASE_INDEX_PATTERN = re.compile(r"^[0-9]+$")
_TRAILING_CASE_INDEX_PATTERN = re.compile(r"^(.*)_[0-9]+$")


class TraceInputError(Exception):
    """Raised when trace adapter input or locked algorithm output is invalid."""


def parse_inject_time(path: str | Path) -> int:
    """Read Unix-seconds inject time as a positive integer string."""
    inject_path = Path(path)
    try:
        raw = inject_path.read_text(encoding="utf-8")
    except OSError as exc:
        raise TraceInputError(f"cannot read inject_time file {inject_path}: {exc}") from exc

    text = raw.strip()
    if not _POSITIVE_INT_PATTERN.fullmatch(text):
        raise TraceInputError(
            f"inject_time must be a positive integer Unix-seconds string, got {raw!r}"
        )
    seconds = int(text)
    if seconds <= 0:
        raise TraceInputError(f"inject_time must be positive, got {seconds}")
    return seconds


def seconds_to_microseconds(seconds: Any) -> int:
    """Convert positive integer Unix seconds to microseconds at one boundary."""
    if isinstance(seconds, bool) or not isinstance(seconds, int):
        raise TraceInputError(
            f"inject_time seconds must be a positive int, got {type(seconds).__name__}"
        )
    if seconds <= 0:
        raise TraceInputError(f"inject_time seconds must be positive, got {seconds}")
    return seconds * 1_000_000


def _require_positive_int(value: Any, label: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int) or value <= 0:
        raise TraceInputError(f"{label} must be a positive int, got {value!r}")
    return value


def load_candidate_services(simple_metrics_path: str | Path) -> set[str]:
    """Derive unique candidate services from simple_metrics header via to_service."""
    metrics_path = Path(simple_metrics_path)
    try:
        header = pd.read_csv(metrics_path, nrows=0)
    except Exception as exc:
        raise TraceInputError(
            f"cannot read simple_metrics header {metrics_path}: {exc}"
        ) from exc

    candidates: set[str] = set()
    for column in header.columns:
        if column == "time":
            continue
        if not isinstance(column, str) or not column:
            raise TraceInputError(f"invalid simple_metrics column name: {column!r}")
        service = to_service(column)
        if not isinstance(service, str) or not service:
            raise TraceInputError(
                f"simple_metrics column {column!r} does not map to a service"
            )
        candidates.add(service)

    if not candidates:
        raise TraceInputError(f"simple_metrics header has no candidate services: {metrics_path}")
    return candidates


def _validate_candidate_services(candidate_services: Iterable[str]) -> set[str]:
    if isinstance(candidate_services, (str, bytes)) or not isinstance(
        candidate_services, Iterable
    ):
        raise TraceInputError("candidate_services must be an iterable of service names")
    services = set(candidate_services)
    if not services:
        raise TraceInputError("candidate_services must not be empty")
    for service in services:
        if not isinstance(service, str) or not service.strip():
            raise TraceInputError(f"invalid candidate service name: {service!r}")
    return services


def _validate_integer_column(frame: pd.DataFrame, column: str) -> None:
    series = frame[column]
    dtype = series.dtype
    if pd.api.types.is_bool_dtype(dtype) or not pd.api.types.is_integer_dtype(dtype):
        raise TraceInputError(f"{column} must be an integer column, got dtype {dtype}")
    if series.isna().any():
        raise TraceInputError(f"{column} contains missing values")


def _validate_optional_string_column(series: pd.Series, column: str) -> None:
    non_null = series[series.notna()]
    if not non_null.map(lambda value: isinstance(value, str)).all():
        raise TraceInputError(f"{column} values must be strings when present")


def _validate_service_names(series: pd.Series) -> None:
    if series.isna().any():
        raise TraceInputError("serviceName contains missing values")
    invalid = ~series.map(
        lambda value: isinstance(value, str) and value.strip() != "" and "_" not in value
    )
    if invalid.any():
        bad_index = invalid[invalid].index[0]
        raise TraceInputError(
            f"serviceName must be a non-empty string without underscores, "
            f"got {series.loc[bad_index]!r} at index {bad_index!r}"
        )


def prepare_trace_frame(
    frame: pd.DataFrame,
    *,
    candidate_services: Iterable[str],
    inject_time_us: int,
) -> pd.DataFrame:
    """Validate a trace frame and return an independent work copy for tracerca."""
    if not isinstance(frame, pd.DataFrame):
        raise TraceInputError(f"trace frame must be a pandas DataFrame, got {type(frame).__name__}")
    inject_time_us = _require_positive_int(inject_time_us, "inject_time_us")
    services = _validate_candidate_services(candidate_services)

    missing = [column for column in REQUIRED_TRACE_COLUMNS if column not in frame.columns]
    if missing:
        raise TraceInputError(f"missing required trace columns: {', '.join(missing)}")
    if frame.empty:
        raise TraceInputError("trace frame is empty")

    for column in INTEGER_TIME_COLUMNS:
        _validate_integer_column(frame, column)
    if (frame["duration"] < 0).any():
        raise TraceInputError("duration must be non-negative")
    if not (frame["startTime"] // 1000 == frame["startTimeMillis"]).all():
        raise TraceInputError(
            "startTime must be microseconds consistent with startTimeMillis "
            "(startTime // 1000 == startTimeMillis)"
        )

    _validate_service_names(frame["serviceName"])
    for column in ("methodName", "operationName"):
        _validate_optional_string_column(frame[column], column)
    if (frame["methodName"].isna() & frame["operationName"].isna()).any():
        raise TraceInputError("methodName and operationName cannot both be missing")

    observed_services = {to_service(service) for service in frame["serviceName"].tolist()}
    unknown_services = sorted(observed_services - services)
    if unknown_services:
        raise TraceInputError(
            f"observed trace services are not in simple_metrics candidates: {unknown_services}"
        )

    work_frame = frame.copy(deep=True)
    for column in STRING_INDICATOR_COLUMNS:
        work_frame[column] = work_frame[column].astype(object)
    effective_method = work_frame["methodName"].where(
        work_frame["methodName"].notna(), work_frame["operationName"]
    )
    work_frame["operation"] = (
        work_frame["serviceName"].astype(object) + "_" + effective_method.astype(object)
    )

    end_times = work_frame["startTime"] + work_frame["duration"]
    normal_mask = end_times < inject_time_us
    anomal_mask = end_times >= inject_time_us
    if not normal_mask.any():
        raise TraceInputError("normal trace partition is empty")
    if not anomal_mask.any():
        raise TraceInputError("anomalous trace partition is empty")

    operations = work_frame["operation"]
    anomal_operations = list(pd.unique(operations[anomal_mask]))
    normal_counts = operations[normal_mask].value_counts()
    weak_operations = [
        operation
        for operation in anomal_operations
        if int(normal_counts.get(operation, 0)) < 2
    ]
    if weak_operations:
        raise TraceInputError(
            "anomalous operations require at least two normal samples: "
            f"{weak_operations}"
        )

    normal_durations = work_frame.loc[normal_mask, "duration"]
    grouped = normal_durations.groupby(operations[normal_mask])
    means = grouped.mean()
    stds = grouped.std()
    for operation in anomal_operations:
        mean = means.get(operation)
        std = stds.get(operation)
        if (
            mean is None
            or std is None
            or not math.isfinite(float(mean))
            or not math.isfinite(float(std))
        ):
            raise TraceInputError(f"non-finite normal baseline for operation {operation!r}")

    return work_frame


def _validate_ranks(raw_result: Any, valid_operations: set[str] | None = None) -> list[str]:
    if not isinstance(raw_result, dict):
        raise TraceInputError(
            f"tracerca result must be a dict with 'ranks', got {type(raw_result).__name__}"
        )
    if "ranks" not in raw_result:
        raise TraceInputError("tracerca result is missing 'ranks'")
    ranks = raw_result["ranks"]
    if not isinstance(ranks, list) or not ranks:
        raise TraceInputError("tracerca ranks must be a non-empty list")

    validated: list[str] = []
    seen: set[str] = set()
    for rank in ranks:
        if not isinstance(rank, str) or not rank.strip():
            raise TraceInputError(f"tracerca rank must be a non-empty string, got {rank!r}")
        if rank in seen:
            raise TraceInputError(f"tracerca ranks contain duplicate operation: {rank!r}")
        if valid_operations is not None and rank not in valid_operations:
            raise TraceInputError(f"tracerca returned unknown operation: {rank!r}")
        seen.add(rank)
        validated.append(rank)
    return validated


def call_tracerca(
    work_frame: pd.DataFrame, inject_time_us: int
) -> tuple[list[str], float]:
    """Call locked tracerca directly and return validated operation ranks and duration."""
    inject_time_us = _require_positive_int(inject_time_us, "inject_time_us")
    valid_operations = (
        set(work_frame["operation"].tolist()) if "operation" in work_frame.columns else None
    )
    started = time.perf_counter()
    try:
        raw_result = tracerca(work_frame, inject_time_us)
    except Exception as exc:
        raise TraceInputError(f"locked tracerca failed: {exc}") from exc
    duration = time.perf_counter() - started
    ranks = _validate_ranks(raw_result, valid_operations)
    return ranks, duration


def load_trace_frame(traces_path: str | Path) -> pd.DataFrame:
    trace_path = Path(traces_path)
    try:
        header = pd.read_csv(trace_path, nrows=0)
    except Exception as exc:
        raise TraceInputError(f"cannot read traces header {trace_path}: {exc}") from exc
    missing = [column for column in REQUIRED_TRACE_COLUMNS if column not in header.columns]
    if missing:
        raise TraceInputError(f"missing required trace columns: {', '.join(missing)}")
    try:
        return pd.read_csv(trace_path, usecols=list(REQUIRED_TRACE_COLUMNS))
    except Exception as exc:
        raise TraceInputError(f"cannot read traces {trace_path}: {exc}") from exc


def infer_case_identity(case_dir: str | Path) -> tuple[str, str]:
    """Return (case_id, ground_truth_service) from the RCAEval case path layout."""
    path = Path(case_dir)
    name = path.name
    if _CASE_INDEX_PATTERN.fullmatch(name):
        stem = path.parent.name
        case_id = f"{stem}_{name}"
    else:
        case_id = name
        match = _TRAILING_CASE_INDEX_PATTERN.fullmatch(name)
        stem = match.group(1) if match else name
    if not stem:
        raise TraceInputError(f"cannot infer case identity from path: {path}")
    service = stem.rsplit("_", 1)[0] if "_" in stem else stem
    if not service:
        raise TraceInputError(f"cannot infer ground truth service from path: {path}")
    return case_id, service


def run_case(case_dir: str | Path) -> dict[str, Any]:
    path = Path(case_dir)
    if not path.is_dir():
        raise TraceInputError(f"case directory does not exist or is not a directory: {path}")
    case_id, ground_truth_service = infer_case_identity(path)
    inject_seconds = parse_inject_time(path / INJECT_TIME_FILE)
    inject_time_us = seconds_to_microseconds(inject_seconds)
    candidates = load_candidate_services(path / SIMPLE_METRICS_FILE)
    frame = load_trace_frame(path / TRACES_FILE)
    work_frame = prepare_trace_frame(
        frame,
        candidate_services=candidates,
        inject_time_us=inject_time_us,
    )
    observed_services = {to_service(service) for service in frame["serviceName"].tolist()}
    operation_ranks, duration = call_tracerca(work_frame, inject_time_us)
    service_entities = [node.entity for node in official_service_ranks(operation_ranks)]
    return {
        "case_id": case_id,
        "ground_truth_service": ground_truth_service,
        "inject_time_seconds": inject_seconds,
        "inject_time_us": inject_time_us,
        "observed_candidate_count": len(observed_services),
        "answer_in_candidates": ground_truth_service in observed_services,
        "operation_ranks": operation_ranks,
        "service_ranks": service_entities,
        "algorithm_duration_seconds": duration,
        "indicator_metrics": {"status": "not_supported"},
    }


def aggregate_service_metrics(cases: Sequence[Mapping[str, Any]]) -> dict[str, float]:
    """Compute service-level AC@1/3/5 and Avg@5 with official Evaluator + Node."""
    if isinstance(cases, (str, bytes)) or not isinstance(cases, Sequence) or len(cases) == 0:
        raise TraceInputError("cases must be a non-empty list")

    evaluator = Evaluator(max_k=5)
    for case in cases:
        if not isinstance(case, Mapping):
            raise TraceInputError(f"case must be a mapping, got {type(case).__name__}")
        for field in (
            "operation_ranks",
            "ground_truth_service",
            "observed_candidate_count",
            "answer_in_candidates",
        ):
            if field not in case:
                raise TraceInputError(f"case is missing field: {field}")

        operation_ranks = _validate_ranks({"ranks": case["operation_ranks"]})
        ground_truth_service = case["ground_truth_service"]
        if not isinstance(ground_truth_service, str) or not ground_truth_service.strip():
            raise TraceInputError(
                f"ground_truth_service must be a non-empty string, got {ground_truth_service!r}"
            )
        observed_count = _require_positive_int(
            case["observed_candidate_count"], "observed_candidate_count"
        )
        answer_in_candidates = case["answer_in_candidates"]
        if not isinstance(answer_in_candidates, bool):
            raise TraceInputError(
                "answer_in_candidates must be a bool, "
                f"got {type(answer_in_candidates).__name__}"
            )

        evaluator.add_case(
            official_service_ranks(operation_ranks),
            Node(ground_truth_service, "unknown"),
            n_candidates=observed_count,
            answer_in_candidates=answer_in_candidates,
        )

    return {
        "AC@1": evaluator.accuracy_service(1),
        "AC@3": evaluator.accuracy_service(3),
        "AC@5": evaluator.accuracy_service(5),
        "Avg@5": evaluator.average_service(5),
    }


def _build_parser() -> argparse.ArgumentParser:
    parser = argparse.ArgumentParser(
        description="Narrow TraceRCA service-level adapter over locked RCAEval"
    )
    parser.add_argument(
        "--case",
        action="append",
        required=True,
        metavar="DIR",
        help="prepared RCAEval case directory (repeat for multiple cases)",
    )
    parser.add_argument(
        "--output",
        required=True,
        metavar="FILE",
        help="new JSON output path; must not already exist",
    )
    return parser


def main(argv: Sequence[str] | None = None) -> int:
    parser = _build_parser()
    args = parser.parse_args(argv)
    output_path = Path(args.output)
    if output_path.exists() or output_path.is_symlink():
        print(f"error: output already exists: {output_path}", file=sys.stderr)
        return 1

    try:
        case_results = [run_case(case_dir) for case_dir in args.case]
        service_metrics = aggregate_service_metrics(case_results)
        payload = {
            "schema": SCHEMA,
            "method": METHOD,
            "cases": case_results,
            "service_metrics": service_metrics,
        }
        serialized = json.dumps(
            payload, indent=2, ensure_ascii=False, allow_nan=False
        ) + "\n"
    except TraceInputError as exc:
        print(f"error: {exc}", file=sys.stderr)
        return 1
    except Exception as exc:
        print(f"error: unexpected adapter failure: {exc}", file=sys.stderr)
        return 1

    try:
        with output_path.open("x", encoding="utf-8") as handle:
            handle.write(serialized)
    except FileExistsError:
        print(f"error: output already exists: {output_path}", file=sys.stderr)
        return 1
    except OSError as exc:
        print(f"error: cannot write output {output_path}: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
