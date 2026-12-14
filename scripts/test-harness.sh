#!/usr/bin/env bash
# H1 journal/fake 故障注入 + L3 金样本；不需要集群，不作为 envtest/L4 的替代。
set -euo pipefail
AEGIS_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export AEGIS_ROOT
SCRIPT_NAME="test-harness"
# shellcheck source=lib/common.sh
. "${AEGIS_ROOT}/scripts/lib/common.sh"
trap_common_err

mkdir -p "${AEGIS_ROOT}/.cache/test-matrix/L3"
go test -count=1 ./internal/harness ./internal/controller ./cmd/controller \
  2>&1 | tee "${AEGIS_ROOT}/.cache/test-matrix/L3/harness.log"
