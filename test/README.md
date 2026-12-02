# Testing

Cryo has three test layers, all runnable locally against a KIND cluster.

| Layer | Command | Cluster | What it proves |
|-------|---------|---------|----------------|
| Unit | `just test` | none | Services, repositories, clients, authentication and the livewire contract against fake clients |
| Go E2E | `just test-e2e` | KIND + RustFS | The built controller binary: real psql/s3/pvc backups via restic, the auth-protected API and the live socket |
| Playwright UI | `just test-ui` | KIND + RustFS + in-cluster controller | The backup lifecycle driven through the browser |

## Prerequisites

`docker` or `podman`, `kind`, `kubectl`, `helm`, `go`, `bun`, and `restic` (the Go E2E suite runs the
controller binary on the host, and the controller shells out to restic). The container runtime needs a few GB
of free disk for the cluster, RustFS, and backup-job images. `hack/container-runtime.sh` picks docker
when it is installed, podman otherwise (`CONTAINER_RUNTIME=podman` forces it); it also documents the
podman socket workaround for macOS.

## The local loop

```bash
just cluster-up      # KIND cluster + local registry + CSI + backup images
just test            # unit tests (no cluster needed)
just test-e2e        # Go end-to-end tests
just test-ui         # Playwright UI tests
just test-ui-down    # remove the Playwright stack
just cluster-down    # tear everything down
```

`just test-all` runs all three layers in sequence, the unit tests uncached and shuffled. `just check`
runs everything CI runs without a cluster (lint, generate-check, unit tests, vulncheck, UI gates).

## How it fits together

- **RustFS** is the S3 backup target. It runs in-cluster (`test/e2e/manifests/rustfs.yaml`)
  because backup jobs execute as Kubernetes Jobs and must reach it over the cluster
  network. It serves both the restic repository backend (`cryo-repo`) and the S3
  backup source bucket (`test-source`).
- **The password login** is enabled for every test run. The Go E2E suite reads the admin
  password from `cryo-admin-credentials`, logs in at `/auth/password/login`, and routes all API
  calls through the session cookie. The Playwright suite uses the real login form.
- **Backup-job images** (`cryo-{psql,s3,pvc}`) run with `imagePullPolicy: Always`,
  so they are served from a local registry (`localhost:5001`, mirrored into KIND via
  `test/e2e/kind-config.yaml`) rather than `kind load`.

### Unit (`go test ./...`)

Fake clientsets stand in for the apiserver. `cmd/controller/gates_test.go` builds the whole
application on fake clients and runs the livewire gates (`Parity`, `Stale`: every write reaches
the subscriptions of its tables), the 401/4401/logout checks and anonymous mode.
`cmd/generate/main_test.go` fails while `ui/src/api/` or `openapi.yaml` is not what
`just generate` writes. The fake clientset never bumps `resourceVersion` and its watches ignore
label selectors; the gates add a reactor for the first, the e2e covers both on a real apiserver.

### Go E2E (`test/e2e/`, build tag `e2e`)

`just test-e2e` first runs `just e2e-build`: `go build -cover` writes the controller to
`sandbox/e2e-build/controller` (`CRYO_E2E_CONTROLLER` points the suite at another binary).
`TestMain` (`setup_test.go`) creates a throwaway namespace `cryo-e2e-<id>`, deploys RustFS,
PostgreSQL and a test PVC, and starts the binary as a process with `KUBECONFIG_PATH`,
`TARGET_NAMESPACE`, `AUTH_BASIC_ENABLED=true`, random `PORT` and `METRICS_PORT`, the backup images
(`CRYO_PSQL_IMAGE`, `CRYO_S3_IMAGE`, `CRYO_PVC_IMAGE`, default `localhost:5001/cryo-*:test`) and
`DEV=true`, only because the Go cookie jar never sends a Secure cookie over http. It waits for
`/api/ready`, then runs the suites: health, readiness and version; auth (info, 401, login,
`/auth/me`, logout); CRUD per object; deleting a referenced host (409); psql, s3 and pvc backups end
to end; trigger and runs list; an s3 run seen succeeding through a `backupRuns` socket
subscription; s3 on emptyDir staging and the refusal of emptyDir with `stagingStorageClassName`; a
run past `deadlineSeconds`; and a second controller with both logins off (anonymous mode).

Controller logs land in `sandbox/e2e-build/controller-{password,anonymous}.log`; the recipe prints
the controller's coverage from `GOCOVERDIR`. The suite needs the `cryo-test` cluster from
`just cluster-up` reachable through the current kubecontext. The host-run controller cannot reach
the in-cluster repository URLs, so its repository probes fail (harmless: the workers initialize
the repositories) and snapshot reads are left to Playwright.

### Playwright UI (`ui/tests/e2e/`)

`hack/playwright-up.sh` builds the controller image (UI embedded + restic), deploys it
**in-cluster** in the `cryo-ui` namespace with the password login enabled, deploys and seeds
RustFS, port-forwards the controller to `localhost:8080` (`PORT=<free port> just test-ui` when
8080 is taken), and writes the admin credentials to `ui/.e2e-env`. A second controller with every
login off runs in `cryo-ui-anon` (one seeded host) on a port kubectl picks, written to the same
file as `CRYO_ANONYMOUS_BASE_URL`. Running the controller in-cluster lets snapshot browsing
(`restic`, executed by the controller process) reach RustFS natively. The session cookie is Secure
(`__Host-cryo_session`); Chromium stores it on `http://localhost`, so the stack runs without `DEV`.

One spec per journey, selectors by role, label, `data-action` and `data-clear` only, names unique
per run, every object the API seeds deleted after its test (`helpers.ts`):

| Spec | Journey |
|------|---------|
| `lifecycle.spec.ts` | Sign in, host, repository from the host's Add repository, S3 job with the retention prefilled from Settings, Run now (toast names the run), Succeeded by push on the job and in the jobs list, snapshot listed and browsed, sign out |
| `host-delete.spec.ts` | Host delete blocked while a repository references it, allowed after the repository is deleted |
| `edit-clear.spec.ts` | Remove override (image) on the job edit form, gone after reload |
| `validation.spec.ts` | An invalid cron shows the server's reason at the schedule field |
| `repository-initializing.spec.ts` | A repository that cannot be initialized shows "still being initialized", Retry included |
| `anonymous.spec.ts` | Logins off: no login page, no sign-out, data visible |
| `session-ended.spec.ts` | A logout from another context lands the app on the login page once; waits for the server's 60 s identity re-validation, so it takes up to a minute |

`just test-ui-down` (`hack/playwright-down.sh`) removes the port-forwards and both namespaces.
