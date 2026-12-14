#!/usr/bin/env bash
# H2c 阶段 A：真实 controller 进程 + envtest apiserver 的三边界 SIGKILL/恢复；不代表完整 L4 或 namespace/PVC 零污染。
set -euo pipefail
AEGIS_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
export AEGIS_ROOT
SCRIPT_NAME="test-process-recovery"
# shellcheck source=lib/common.sh
. "${AEGIS_ROOT}/scripts/lib/common.sh"
trap_common_err

L4_ROOT="${AEGIS_ROOT}/.cache/test-matrix/L4"
RUN_ID="$(date -u +%Y%m%dT%H%M%SZ)-$$"
RUN_DIR="${L4_ROOT}/${RUN_ID}"
EVIDENCE_DIR="${RUN_DIR}/evidence"
CONTROLLER_BIN="${RUN_DIR}/aegis-controller-process-recovery"
mkdir -p "${EVIDENCE_DIR}"

info build component=controller action=process_recovery_build
(
  cd "${AEGIS_ROOT}/cmd/controller"
  CGO_ENABLED=0 go build -trimpath -o "${CONTROLLER_BIN}" .
) 2>&1 | tee "${RUN_DIR}/build.log"
[ -x "${CONTROLLER_BIN}" ] || die 2 preflight missing_binary "真实 controller 构建产物不可执行：${CONTROLLER_BIN}"

SETUP_VERSION="v0.0.0-20250308055145-5fe7bb3edc86"
SETUP_BIN="${AEGIS_ROOT}/.cache/bin/setup-envtest"
ASSET_ROOT="${AEGIS_ROOT}/.cache/envtest"
INDEX_URL="https://raw.githubusercontent.com/kubernetes-sigs/controller-tools/HEAD/envtest-releases.yaml"
if [ -z "${KUBEBUILDER_ASSETS:-}" ]; then
  if [ ! -x "${SETUP_BIN}" ]; then
    GOBIN="${AEGIS_ROOT}/.cache/bin" go install "sigs.k8s.io/controller-runtime/tools/setup-envtest@${SETUP_VERSION}" \
      2>&1 | tee "${RUN_DIR}/setup-envtest-install.log"
  fi
  ASSET_PLATFORM="$(go env GOOS)-$(go env GOARCH)"
  if [ ! -x "${ASSET_ROOT}/k8s/1.31.0-${ASSET_PLATFORM}/kube-apiserver" ] \
    || [ ! -x "${ASSET_ROOT}/k8s/1.31.0-${ASSET_PLATFORM}/etcd" ] \
    || [ ! -x "${ASSET_ROOT}/k8s/1.31.0-${ASSET_PLATFORM}/kubectl" ]; then
    "${SETUP_BIN}" use 1.31.0 --bin-dir "${ASSET_ROOT}" --index "${INDEX_URL}" -p path \
      >"${RUN_DIR}/setup-envtest-assets.log"
  fi
  KUBEBUILDER_ASSETS="$("${SETUP_BIN}" use -i 1.31.0 --bin-dir "${ASSET_ROOT}" -p path)"
fi
for asset in kube-apiserver etcd kubectl; do
  [ -x "${KUBEBUILDER_ASSETS}/${asset}" ] \
    || die 2 preflight missing_asset "${KUBEBUILDER_ASSETS}/${asset} 不存在或不可执行"
done

export KUBEBUILDER_ASSETS ENVTEST_INSTALLED_ONLY=true
export KUBEBUILDER_CONTROLPLANE_START_TIMEOUT="${AEGIS_ENVTEST_START_TIMEOUT:-90s}"
export KUBEBUILDER_CONTROLPLANE_STOP_TIMEOUT="${AEGIS_ENVTEST_STOP_TIMEOUT:-60s}"
export AEGIS_CONTROLLER_BIN="${CONTROLLER_BIN}"
export AEGIS_PROCESS_RECOVERY_EVIDENCE_DIR="${EVIDENCE_DIR}"

info test component=controller action=process_recovery evidence="${RUN_DIR}"
go test -count=1 -tags 'integration process_recovery' \
  -run '^TestControllerProcessRecoveryEnvtest$' -v -timeout 10m \
  ./internal/adapters/k8s 2>&1 | tee "${RUN_DIR}/process-recovery.log"
info evidence component=controller action=process_recovery path="${RUN_DIR}"
