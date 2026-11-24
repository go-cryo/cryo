#!/usr/bin/env bash
#
# Tears down the local KIND test cluster and the local registry.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=hack/container-runtime.sh
source "${SCRIPT_DIR}/container-runtime.sh"

CLUSTER_NAME="${CLUSTER_NAME:-cryo-test}"
REGISTRY_NAME="${REGISTRY_NAME:-kind-registry}"

log() { echo -e "\033[1;36m==>\033[0m $*"; }

log "Deleting KIND cluster '${CLUSTER_NAME}'"
kind delete cluster --name "${CLUSTER_NAME}" || true

if "${CONTAINER_RUNTIME}" inspect "${REGISTRY_NAME}" >/dev/null 2>&1; then
  log "Removing local registry '${REGISTRY_NAME}'"
  "${CONTAINER_RUNTIME}" rm -f "${REGISTRY_NAME}" >/dev/null || true
fi

log "Done."
