set shell := ["bash", "-euo", "pipefail", "-c"]

# Tools are pinned in go.mod (TCH-002): go get -tool gotest.tools/gotestsum@v1.13.0 golang.org/x/vuln/cmd/govulncheck@v1.9.0
# Container runtime: docker when installed, podman otherwise (hack/container-runtime.sh).

gotestsum := "go tool gotestsum"
# Unit coverage counts the statements of internal/ (cmd/, test/ and ui/ are out; no Go file is generated)
# that any unit test runs: the cmd/controller gates drive the controllers through the HTTP API (TST-010)
coverage_packages := "./internal/..."
coverage_excluded := "/cmd/|/test/"
coverage_minimum := "80"
# Generated files, committed; generate-check fails when they differ from what generate writes (TCH-003)
generated := "ui/src/api openapi.yaml"

default:
    @just --list

# start the Go API with live reload
air:
    air -c .air.toml

tag +TAG_NAME:
    git tag {{ TAG_NAME }}
    git push origin {{ TAG_NAME }}

# Write the generated API clients (ui/src/api) and openapi.yaml from the livewire registry
generate:
    go run ./cmd/generate

# Fail when a generated file is not what generate writes, changed or new (TCH-003)
generate-check: generate
    git diff --exit-code -- {{ generated }}
    test -z "$(git status --porcelain -- {{ generated }})"

# Vet and lint with the govengers baseline (.golangci.yml); pass packages or flags, e.g. `just lint ./internal/model/...`
lint *args:
    go vet ./...
    go vet -tags e2e ./test/e2e/...
    golangci-lint run {{ args }}

# Scan for known vulnerabilities in reachable code (TCH-008)
vulncheck:
    go tool govulncheck ./...

# create the local KIND test cluster (registry + CSI + backup images)
cluster-up:
    ./hack/cluster-up.sh

# delete the local KIND test cluster and registry
cluster-down:
    ./hack/cluster-down.sh

# aliases kept for backwards compatibility
start: cluster-up
stop: cluster-down

# Unit tests (no cluster), race detector on, fails below the coverage minimum; the Go test cache replays unchanged packages (TST-014)
test *flags:
    mkdir -p sandbox
    {{ gotestsum }} --format testname --jsonfile sandbox/unit.json -- -race -coverpkg={{ coverage_packages }} -coverprofile=sandbox/unit.raw.cover {{ flags }} ./...
    grep -v -E '{{ coverage_excluded }}' sandbox/unit.raw.cover > sandbox/unit.cover
    go tool cover -func=sandbox/unit.cover | awk -v minimum={{ coverage_minimum }} '/^total:/ { sub("%", "", $3); print "coverage " $3 "% (minimum " minimum "%)"; exit ($3 + 0 < minimum) }'

# Build the controller binary the Go e2e suite runs, with coverage instrumentation
e2e-build:
    mkdir -p sandbox/e2e-build
    go build -cover -coverpkg=./internal/...,./cmd/... -o sandbox/e2e-build/controller ./cmd/controller

# Go end-to-end tests: the built controller against the local cluster + RustFS (needs `just cluster-up`)
test-e2e: e2e-build
    rm -rf sandbox/e2e-build/coverage && mkdir -p sandbox/e2e-build/coverage
    GOCOVERDIR="$PWD/sandbox/e2e-build/coverage" go test -v -tags=e2e -count=1 -timeout=20m ./test/e2e/...
    go tool covdata textfmt -i=sandbox/e2e-build/coverage -o sandbox/e2e.cover
    go tool cover -func=sandbox/e2e.cover | awk '/^total:/ { print "controller coverage " $3 }'

# Playwright UI end-to-end tests (deploys the controller in-cluster, needs `just cluster-up`)
test-ui:
    #!/usr/bin/env bash
    set -euo pipefail
    ./hack/playwright-up.sh
    cd ui
    set -a; source .e2e-env; set +a
    bun run test:e2e

# tear down the Playwright stack (port-forward + cryo-ui namespace)
test-ui-down:
    ./hack/playwright-down.sh

# The full local loop: every unit test uncached and shuffled (TST-014, TST-005), then Go e2e and Playwright
test-all: (test "-count=1" "-shuffle=on") test-e2e test-ui

# Install the UI dependencies from the lockfile
ui-install:
    cd ui && bun install --frozen-lockfile

# The UI gates: type-check, ui-lint, contrast, unit tests, then the production build (ui/dist, embedded by the image)
ui-check: ui-install ui-lint ui-contrast
    cd ui && bun run check && bun test && bun run build

# The design contract's mechanical rules (govengers/ui ui-lint) on the pieces and pages
ui-lint:
    cd ui && bun scripts/ui-lint.ts src/ui src/pages

# Contrast of every token pair in the preset, light and dark
ui-contrast:
    cd ui && bun scripts/contrast.ts

# Development: the Go server on :8080 (DEV=true) and Vite on :9000 proxying /api and /auth to it; open :9000
dev: ui-install
    #!/usr/bin/env bash
    set -euo pipefail
    trap 'kill 0' EXIT
    DEV=true go run ./cmd/controller &
    cd ui && bun run dev

# Everything CI runs without a cluster (the e2e and ui-e2e jobs need one: just cluster-up, then test-e2e and test-ui)
check: lint generate-check test vulncheck ui-check gitleaks

# Scan the git history for committed secrets with gitleaks default rules, as CI does
gitleaks:
    gitleaks git --redact --no-banner .
