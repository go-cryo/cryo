#!/usr/bin/env bash
#
# Tears down the Playwright stack: stops the port-forwards and deletes the
# cryo-ui and cryo-ui-anon namespaces. Leaves the KIND cluster intact (use hack/cluster-down.sh
# to remove that).
set -euo pipefail

NAMESPACE="${NAMESPACE:-cryo-ui}"
ANONYMOUS_NAMESPACE="${ANONYMOUS_NAMESPACE:-cryo-ui-anon}"

log() { echo -e "\033[1;36m==>\033[0m $*"; }

log "Stopping port-forwards"
for pid_file in /tmp/cryo-ui-pf.pid /tmp/cryo-ui-anon-pf.pid; do
  if [ -f "${pid_file}" ]; then
    kill "$(cat "${pid_file}")" 2>/dev/null || true
    rm -f "${pid_file}"
  fi
done

log "Deleting namespaces ${NAMESPACE} ${ANONYMOUS_NAMESPACE}"
kubectl delete namespace "${NAMESPACE}" "${ANONYMOUS_NAMESPACE}" --ignore-not-found --wait=false >/dev/null || true

log "Done."
