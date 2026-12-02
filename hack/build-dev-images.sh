#!/usr/bin/env bash
#
# Builds the backup-job images for amd64 and arm64 and pushes them as :development.
set -euo pipefail

REGISTRY="ghcr.io/go-cryo"
TAG="development"
PLATFORMS="linux/amd64,linux/arm64"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"
# shellcheck source=hack/container-runtime.sh
source "${SCRIPT_DIR}/container-runtime.sh"

echo "Building development images for ${PLATFORMS} with ${CONTAINER_RUNTIME}"
echo "Registry: ${REGISTRY}"
echo "Tag: ${TAG}"
echo ""

if [ "${CONTAINER_RUNTIME}" = "docker" ]; then
  if ! docker buildx inspect cryo-builder >/dev/null 2>&1; then
    echo "Creating buildx builder..."
    docker buildx create --name cryo-builder --use
  else
    docker buildx use cryo-builder
  fi
fi

# build_and_push <dockerfile> <image> <context>
build_and_push() {
  if [ "${CONTAINER_RUNTIME}" = "podman" ]; then
    podman manifest rm "$2" >/dev/null 2>&1 || true
    podman build --platform "${PLATFORMS}" --manifest "$2" -f "$1" "$3"
    podman manifest push --all "$2" "docker://$2"
  else
    docker buildx build --platform "${PLATFORMS}" -f "$1" -t "$2" --push "$3"
  fi
}

for img in psql s3 pvc; do
  echo "==> Building ${img}"
  build_and_push "${ROOT_DIR}/docker/${img}.Dockerfile" "${REGISTRY}/cryo-${img}:${TAG}" "${ROOT_DIR}/hack/backup"
done

echo ""
echo "All development images pushed to ${REGISTRY} with tag ${TAG}"
