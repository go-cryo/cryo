# Sourced by the hack scripts: picks the container runtime the KIND loop runs on.
# docker when it is installed, podman otherwise; override with CONTAINER_RUNTIME=docker|podman.
#
# podman on macOS: when podman or kind fail with "ssh: handshake failed: ssh: no common algorithm for
# host key" (an @cert-authority line in ~/.ssh/known_hosts makes the ssh client offer only certificate
# host keys), talk to the machine's socket instead of ssh:
#   export CONTAINER_HOST=unix://$HOME/.local/share/containers/podman/machine/podman.sock

CONTAINER_RUNTIME="${CONTAINER_RUNTIME:-$(command -v docker >/dev/null && echo docker || echo podman)}"
if [ "${CONTAINER_RUNTIME}" = "podman" ]; then
  export KIND_EXPERIMENTAL_PROVIDER=podman
fi

# push_local pushes an image to the local registry, which serves plain HTTP.
push_local() {
  if [ "${CONTAINER_RUNTIME}" = "podman" ]; then
    podman push --tls-verify=false "$1"
  else
    docker push "$1"
  fi
}
