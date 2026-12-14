#!/usr/bin/env bash
# 真实 envtest：本地 etcd + kube-apiserver，验证 SSA/字段所有权/恢复；不作为 L4 kill-recovery 的替代。
set -euo pipefail
AEGIS_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export AEGIS_ROOT
SCRIPT_NAME="test-envtest"
# shellcheck source=lib/common.sh
. "${AEGIS_ROOT}/scripts/lib/common.sh"
trap_common_err

SETUP_VERSION="v0.0.0-20250308055145-5fe7bb3edc86"
SETUP_BIN="${AEGIS_ROOT}/.cache/bin/setup-envtest"
ASSET_ROOT="${AEGIS_ROOT}/.cache/envtest"
INDEX_URL="https://raw.githubusercontent.com/kubernetes-sigs/controller-tools/HEAD/envtest-releases.yaml"
if [ ! -x "${SETUP_BIN}" ]; then
  GOBIN="${AEGIS_ROOT}/.cache/bin" go install "sigs.k8s.io/controller-runtime/tools/setup-envtest@${SETUP_VERSION}"
fi
ASSET_PLATFORM="$(go env GOOS)-$(go env GOARCH)"
if [ ! -x "${ASSET_ROOT}/k8s/1.31.0-${ASSET_PLATFORM}/kube-apiserver" ] \
  || [ ! -x "${ASSET_ROOT}/k8s/1.31.0-${ASSET_PLATFORM}/etcd" ] \
  || [ ! -x "${ASSET_ROOT}/k8s/1.31.0-${ASSET_PLATFORM}/kubectl" ]; then
  "${SETUP_BIN}" use 1.31.0 --bin-dir "${ASSET_ROOT}" --index "${INDEX_URL}" -p path >/dev/null
fi
KUBEBUILDER_ASSETS="$("${SETUP_BIN}" use -i 1.31.0 --bin-dir "${ASSET_ROOT}" -p path)"
export KUBEBUILDER_ASSETS ENVTEST_INSTALLED_ONLY=true
export KUBEBUILDER_CONTROLPLANE_START_TIMEOUT="${AEGIS_ENVTEST_START_TIMEOUT:-90s}"
export KUBEBUILDER_CONTROLPLANE_STOP_TIMEOUT="${AEGIS_ENVTEST_STOP_TIMEOUT:-60s}"
mkdir -p "${AEGIS_ROOT}/.cache/test-matrix/L1"
go test -v -tags integration -count=1 -timeout 10m ./internal/adapters/k8s \
  2>&1 | tee "${AEGIS_ROOT}/.cache/test-matrix/L1/envtest.log"
