# CLAUDE.md

## Project Overview

**Cryo** (`github.com/go-cryo/cryo`) - Kubernetes backup controller for PVC, PSQL, and S3 backups using restic. Provides a web UI and a livewire API for repository hosts (S3, SFTP, REST, local), restic repositories, backup jobs, their runs, and snapshot browsing.

Built on the govengers stack (`.govengers.yml`: profile `service`, every exception with its reason): govengers/config, auth, livewire, telemetry, wide-event-logger, mail. State lives only in Kubernetes objects; there is no database. User-facing docs: `README.md`; release notes and the v0 to v1 changes: `docs/upgrading-to-v1.md`. The UI has its own agent instructions in `ui/CLAUDE.md`.

## Rules

- Bun only for the UI (never npm or yarn).
- Never edit `ui/src/api/` or `openapi.yaml`: they are generated from the livewire registry. After an API change run `just generate` and commit the result; `just generate-check` and `cmd/generate/main_test.go` fail while they are stale.
- Every layer is built with `NewX(&Options{...})` in `cmd/controller/application.go`; packages never read configuration or log with zerolog. Units of work record on their wide event (`wideevent.FromContext(ctx)`); only `cmd/controller/main.go` writes zerolog lifecycle lines.
- The controller must run as exactly one replica with `strategy: Recreate` (cron in process, in-memory sessions and idempotency; a rolling update's overlap fires schedules twice).
- Docs, comments and commit messages name no specific cluster, cloud provider, customer or registry other than `ghcr.io/go-cryo`.

## Build and Development Commands

```bash
just dev                                          # Go server :8080 (DEV=true) + Vite :9000 proxying /api (ws) and /auth; open :9000
just air                                          # Go server only, with live reload
just generate                                     # Write ui/src/api/ and openapi.yaml from the registry
just check                                        # lint, generate-check, unit tests, vulncheck, ui-check (what CI runs without a cluster)
just lint ./internal/model/...                    # go vet + golangci-lint on the given packages
just ui-check                                     # vue-tsc, ui-lint, contrast, bun test, vite build
go build -o controller ./cmd/controller           # Build controller binary (embeds internal/web/html)
```

### Development Environment
```bash
just cluster-up                                   # KIND cluster cryo-test: local registry :5001, CSI hostpath + snapshots, backup worker images
just cluster-down                                 # Delete cluster and registry
```

`just cluster-up` runs on docker or podman (`hack/container-runtime.sh`: docker when installed, override with `CONTAINER_RUNTIME=podman`). podman on macOS with "ssh: no common algorithm for host key": `export CONTAINER_HOST=unix://$HOME/.local/share/containers/podman/machine/podman.sock`.

### Docker
```bash
docker build -f docker/controller.Dockerfile .    # bun UI stage, restic 0.18.1 (checksum verified), Go 1.26 build, distroless static nonroot (uid 65532)
docker build -f docker/pvc.Dockerfile hack/backup # PVC worker (Alpine with restic); psql (Ubuntu for PGDG pg_dump) and s3 (Alpine) alike; the Job runs them as root without capabilities
```

### Development Workflow

1. `just cluster-up` to create the local KIND cluster.
2. `just dev`; the Go server reads `.env` when it exists (`.env.template`: `DEV=true`, logins commented out).
3. UI at http://localhost:9000 (Vite proxies `/api/` with the socket and `/auth/` to the Go server; the proxy keeps the `Host` header, which the socket's same-host check needs).

A controller on the host cannot reach in-cluster repository URLs (e.g. `rustfs:9000`): repository probes and snapshot reads fail there, backups (worker Jobs) work.

### Testing

Three layers, all driven from the `justfile` - see `test/README.md` for details.

```bash
just test        # unit tests (fake clientset, no cluster), -race, coverage
just test-e2e    # Go e2e: builds sandbox/e2e-build/controller and runs the suite against it on KIND + RustFS
just test-ui     # Playwright: deploys the controller in-cluster (namespace cryo-ui), drives the browser
```

Go e2e and Playwright both need `just cluster-up` first. The S3 backup target is **RustFS** (in-cluster); the password login is enabled for every run. The Go e2e controller runs on the host with `DEV=true` (the Go cookie jar never sends a Secure cookie over http); its logs land in `sandbox/e2e-build/controller-*.log`. `cmd/controller/gates_test.go` runs the livewire contract gates (Parity, Stale) and the auth checks on fake clients.

## Architecture

Layers (ARC-001): `controller` (transport) -> `service` (business logic) -> `repository` (Kubernetes objects) and `client` (restic CLI, Kubernetes workloads). `model` holds the domain types and errors every layer shares.

### Packages

| Package | Purpose |
|---------|---------|
| `cmd/controller/` | `main.go`: configuration (one `Configuration` struct, govengers/config v2), logging, metrics server, shutdown. `application.go`: builds informers, repositories, services, authentication, livewire engine and server in order |
| `cmd/generate/` | Writes the TypeScript client (`ui/src/api/`) and `openapi.yaml` from `controller.Contract()` |
| `internal/model/` | `Host`, `ResticRepository`, `BackupJob` (+ `PostgresConfig`, `S3Config`, `PVCConfig`, `RetentionPolicy`, `StagingVolume`), `BackupRun`, `Settings`, snapshots; `ErrNotFound`, `ErrConflict`, `ErrReferenced`, `ErrInvalid`, `FieldError` |
| `internal/kubernetes/` | Clientset with retry transport (`retry_transport.go`), kubeconfig detection, label-selected informers (`Informers.Watch`, `Synced`), the label and annotation keys (`labels.go`) |
| `internal/repository/` | Persistence on Secrets, ConfigMaps and Jobs: `HostRepository`, `ResticRepositoryRepository`, `BackupJobRepository` (ConfigMap + YAML, credential Secrets), `BackupRunRepository` (worker Jobs + the active runs), `SettingsRepository`, `UserRepository` (`password.Storage`), `SessionKeyRepository` |
| `internal/client/restic/` | restic CLI: `Probe` (`restic cat config`, exit codes 10/12), `Init`, `Check`, `Snapshots`, `Browse`; environment allowlist `inheritedEnvironment` |
| `internal/client/workload/` | Worker Job run, wait, retry once, log tail, run-error annotation, pod security (root, seccomp RuntimeDefault, no escalation, ALL dropped, no SA token; pvc keeps CAP_DAC_OVERRIDE); staging PVCs and the VolumeSnapshot lifecycle |
| `internal/service/` | `HostService`, `ResticRepositoryService` (+ `Initialize`), `BackupJobService` (trigger, `nextRun`, `lastRun`), `BackupRunService` (per-type worker decisions, `Execute`, run metrics), `ScheduleService` (robfig/cron), `AlertService`, `SettingsService` |
| `internal/controller/` | livewire declarations and payload types; `Declare(options)` and `Contract()`; domain errors to refusals (`errors.go`); `check:"..."` validation with readable messages (`validation.go`) |
| `internal/authentication/` | govengers/auth: memory sessions, password provider, lazy OIDC with role check and discovery retry, anonymous operator with both logins off, `GET /auth/info` |
| `internal/livewireadapter/` | `ChangeFeed` (informers to livewire tables), `Transactor` (rollback hooks only), in-memory `IdempotencyStore` |
| `internal/server/` | gin router (recovery, security headers incl. CSP, wide event, request metrics, probes, version, `/auth/*`, API behind the guard, socket, UI last), `http.Server` timeouts, `Run` with drain |
| `internal/web/` | Embedded UI (`internal/web/html`, filled by the image build) with SPA fallback |

Units of work (one wide event each): `http.request`, socket units, `backup.run`, `schedule.sync`, `repository.initialize`, `alert.run_failed`, `alert.overdue_check`, `oidc.discovery`, `readiness.check`.

### API Endpoints

livewire declarations, base path `/api/v1` (`controller.BasePath`; `API_BASE_URL` accepts only this value). Every declaration needs a user (`authorization.IsUser()`; the anonymous operator with both logins off). Lists answer `{limit, offset, total, items}`, errors `{code, message, fields?}`. Live reads re-run on every change of their tables (`hosts`, `repositories`, `backupjobs`, `backupruns`, `settings`).

| Name | Method + path | Live tables |
|------|---------------|-------------|
| `hosts` / `host` | `GET /hosts`, `GET /hosts/{namespace}/{name}` | hosts |
| `createHost` / `updateHost` / `deleteHost` | `POST /hosts` (201), `PUT`, `DELETE /hosts/{namespace}/{name}` (409 while referenced) | - |
| `repositories` / `repository` | `GET /repositories`, `GET /repositories/{namespace}/{name}` | repositories, hosts |
| `repositoryCheck` | `GET /repositories/{namespace}/{name}/check` | not live (restic) |
| `snapshots` | `GET /repositories/{namespace}/{name}/snapshots` | not live (restic) |
| `snapshotEntries` | `GET /repositories/{namespace}/{name}/snapshots/{snapshotId}/browse?path=` | not live (restic) |
| `createRepository` / `updateRepository` / `deleteRepository` | `POST /repositories`, `PUT`, `DELETE /repositories/{namespace}/{name}` | - |
| `backupJobs` / `backupJob` | `GET /backupjobs`, `GET /backupjobs/{namespace}/{name}` (with `lastRun`, `nextRun`, `effectiveRetention`; `configError` and `configErrorCode` (`unparsable` YAML, fixed only in the ConfigMap, or `invalid`) for an invalid config, `warnings` such as `shared_snapshot_group` for a job that still runs) | backupjobs, backupruns |
| `backupRuns` | `GET /backupjobs/{namespace}/{name}/runs` | backupruns |
| `createBackupJob` / `updateBackupJob` / `deleteBackupJob` | `POST /backupjobs`, `PUT`, `DELETE /backupjobs/{namespace}/{name}` (an update's optional `type` repairs a stored config without a known type; unparsable YAML is 409) | - |
| `triggerBackupJob` | `POST /backupjobs/{namespace}/{name}/trigger` (202, the pending run; 409 `in_progress` while one runs) | - |
| `settings` / `updateSettings` | `GET /settings`, `PUT /settings` | settings |

The restic reads lift the server's WriteTimeout (`longReads` in `internal/server/server.go`). Updates: empty keeps the value, `clear*` flags remove optional ones (`clearImage`, `clearRetention`, `clearDeadlineSeconds`, `clearAwsDefaultRegion`, `clearAwsCredentials`, `clearDefaultRetention`).

Plain HTTP routes:
- `GET /api/health` (liveness), `GET /api/ready` (readiness: informers synced and the apiserver answers), `GET /api/v1/health` (liveness alias, `HEALTH_ENDPOINT`); no session, no events, no metrics
- `GET /api/v1/version` - `{version}`
- `GET /api/v1/socket` - livewire socket, outside the guard (identity from the engine; 4401 when the session ends)
- `GET /auth/info` (public), `POST /auth/password/login`, `POST /auth/password/logout`, `GET /auth/me`, `GET /auth/oidc/{login,callback,logout,frontchannel-logout}`
- `GET /metrics` on `METRICS_PORT`: `cryo_http_*` per route, `cryo_backup_runs_total{type,outcome}`, `cryo_backup_run_duration_seconds{type}`, `cryo_livewire_*`, `cryo_auth_outcomes_total`, `cryo_oidc_provider_ready`

### Kubernetes Resources

Labels and annotation keys: `internal/kubernetes/labels.go` (storage format, never change them).
- Repository hosts: Secrets `go-cryo.github.com/repository-host=true`
  - Data: `BASE_URL`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_DEFAULT_REGION`
- Repositories: Secrets `go-cryo.github.com/repository=true`
  - Data: `HOST_REF` (namespace/name), `PATH`, `RESTIC_PASSWORD`
  - Legacy format: `RESTIC_REPOSITORY` + credentials directly
- Backup jobs: ConfigMaps `go-cryo.github.com/config=true` (YAML in key `config`); credential Secrets carry `go-cryo.github.com/backup-job` and `go-cryo.github.com/managed-by=cryo`
- Backup runs: batch Jobs labeled `go-cryo.github.com/backup-job`; a failed run's error (log tail included) in the annotation `go-cryo.github.com/run-error`
- Staging PVCs: `go-cryo.github.com/staging=true`
- Settings: ConfigMap `cryo-settings` (`go-cryo.github.com/settings=true`)
- Users: Secrets `go-cryo.github.com/auth-user=true` (the admin: `cryo-admin-credentials`, keys `USER_ID`, `USERNAME`, `EMAIL`, `PASSWORD_HASH`, `PASSWORD`); session key: Secret `cryo-session-keys` (`SESSION_ENCRYPTION_KEY`)

Repository resolution: `HOST_REF` -> fetch host -> build URL from `host.BaseURL + path` -> merge credentials. The backend type follows the base URL scheme (`s3:`, `sftp:`, `rest:`, a path for local).

RBAC the controller needs: secrets and configmaps `get, list, watch, create, update, delete`; batch jobs `get, list, watch, create, patch`; pods `list, deletecollection`; pods/log `get`; persistentvolumeclaims `get, create, delete`; volumesnapshots `get, list, create, delete` (only where the snapshot API is served; the leftover cleanup checks discovery and skips without it, and records a hint once when `list` is forbidden).

### Backup Job ConfigMap Format

**Backup types**: `psql`, `s3`, `pvc`

**Common fields**: `type`, `schedule` (five-field cron), `repositoryRef` (namespace/name), `suspend` (bool, optional), `image` (override default), `retention` (`keepLast`, `keepDaily`, `keepWeekly`, `keepMonthly`; an absent or 0 interval takes its default, keep last 1, daily 7, weekly 4, monthly 12, and the controller always passes all four `KEEP_*` to the worker), `deadlineSeconds` (optional, > 0: the worker Job's deadline, retries included; overrides the settings' `jobDeadlineSeconds`). A run past its deadline fails with `ran longer than its deadline of <duration>` and sends the failure mail.

**Settings** (ConfigMap `cryo-settings`, edited through `PUT /settings`): `defaultStorageClassName` (staging PVC class when the job names none), `defaultRetention` (UI prefill for new jobs only, never applied by the worker), `jobTTLSeconds` (how long finished Jobs, and with them the run history, stay; default 604800), `jobDeadlineSeconds` (> 0, default 86400: the worker deadline of every job without its own `deadlineSeconds`).

**Type-specific blocks**:
- `psql`: `hostname`, `port`, `username`, `database`, `credentialSecretRef` (Secret with `hostname`, `username`, `database`, `password`, optional `port`)
- `s3`: `endpoint`, `bucket`, `credentialsSecretRef` (`name`, `accessKeyKey`, `secretKeyKey`)
- `pvc`: `claimName`, `volumeSnapshotClassName`, `snapshotRetention`, `stagingStorageClassName`, `stagingAccessMode` (default `ReadWriteOnce`)
- `psql` and `s3` staging: `stagingVolume` (`pvc`, the default, or `emptyDir`), `stagingSize` (the PVC size or the emptyDir `sizeLimit` plus the same `ephemeral-storage` request, default `1Gi`), `stagingStorageClassName` (pvc only; combined with `emptyDir` the config is invalid, 400 on `<type>.stagingStorageClassName`). An emptyDir that outgrows its `sizeLimit` fails the run with `staging volume exceeded sizeLimit <size>` and no retry. Large buckets should keep PVC staging because emptyDir consumes node ephemeral storage.

### UI Structure (`ui/src/`)

Vue 3 + Vite + vue-router + vue-i18n, TypeScript ~5.9, Bun. Pieces copied from govengers/ui into `src/ui/` (`src/ui/INDEX.md`); the design contract is `ui/DESIGN.md`. Data only through the generated livewire client (`src/api/`: `api.ts` descriptors `reads`, `live`, `calls`; `vue.ts` composables); `/auth/*` and `/api/v1/version` through `src/session.ts`.

One page = `src/pages/<area>/<Page>/<Page>.vue` with `messages.ts` and `actions.ts`; `data-page` comes from the route meta.

| Route | Page | `data-page` |
|-------|------|-------------|
| `/login`, `/logged-out` | `LoginRoute.vue` -> `pages/LoginPage` | `auth.login`, `auth.loggedOut` |
| `/` | `home/Dashboard` | `home.dashboard` |
| `/hosts` | `hosts/HostList` | `hosts.list` |
| `/hosts/add` | `hosts/HostCreate` | `hosts.create` |
| `/hosts/:namespace/:name` | `hosts/HostDetail` | `hosts.detail` |
| `/hosts/:namespace/:name/edit` | `hosts/HostEdit` | `hosts.edit` |
| `/repositories` | `repositories/RepositoryList` | `repositories.list` |
| `/repositories/add` | `repositories/RepositoryCreate` | `repositories.create` |
| `/repositories/:namespace/:name` | `repositories/RepositoryDetail` | `repositories.detail` |
| `/repositories/:namespace/:name/edit` | `repositories/RepositoryEdit` | `repositories.edit` |
| `/repositories/:namespace/:name/snapshots/:snapshotId` | `repositories/SnapshotBrowser` | `repositories.snapshot` |
| `/backupjobs` | `backupjobs/BackupJobList` | `backupjobs.list` |
| `/backupjobs/add` | `backupjobs/BackupJobCreate` | `backupjobs.create` |
| `/backupjobs/:namespace/:name` | `backupjobs/BackupJobDetail` | `backupjobs.detail` |
| `/backupjobs/:namespace/:name/edit` | `backupjobs/BackupJobEdit` | `backupjobs.edit` |
| `/settings` | `settings/Settings` | `settings.general` |
| catch-all | `errors/NotFound` | `errors.notFound` |

Route names are pinned by `src/router.test.ts`. **Layout**: `App.vue` with the `AppShell` piece: brand (icon + "Cryo"), nav Home, Hosts, Repositories, Backup Jobs, footer with version, Settings and the user with sign-out (hidden for the anonymous operator).

## Configuration

Environment variables via `github.com/govengers/config/v2`, bound into `Configuration` in `cmd/controller/main.go` (`.env` is read only when readable):

| Variable | Default | Description |
|----------|---------|-------------|
| `DEPLOYMENT_IMAGE_TAG` | the build version | Docker image tag |
| `LOG_LEVEL` | `info` | Level of the zerolog lifecycle lines (trace/debug/info/warn/error); wide events are not level-filtered |
| `ACCESS_LOGS` | `` | Comma-separated; `ui` adds a wide event per UI asset request (API and `/auth/` requests always get one) |
| `PORT` | `8080` | HTTP server port |
| `METRICS_PORT` | `9090` | Internal `/metrics` port |
| `API_BASE_URL` | `/api/v1` | API route prefix; any other value fails the start |
| `HEALTH_ENDPOINT` | `/health` | Liveness alias path below `API_BASE_URL` |
| `DEV` | `false` | Readable wide events, console lifecycle lines, gin debug mode, no asset Cache-Control, session cookie without Secure |
| `KUBECONFIG_PATH` | `` | Path to kubeconfig (empty: ~/.kube/config, then in-cluster) |
| `TARGET_NAMESPACE` | `` | Kubernetes namespace to watch; empty watches all |
| `PSQL_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-psql:<version>` | Image for PSQL backup jobs |
| `S3_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-s3:<version>` | Image for S3 backup jobs |
| `PVC_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-pvc:<version>` | Image for PVC backup jobs |
| `AUTH_BASIC_ENABLED` | `false` | Password login; with both logins off every request is the anonymous operator |
| `AUTH_OIDC_ENABLED` | `false` | OIDC login |
| `AUTH_ADMIN_USERNAME` | `admin` | Admin created on the first start with the password login |
| `AUTH_ADMIN_SECRET_NAME` | `cryo-admin-credentials` | Admin user Secret |
| `AUTH_SESSION_SECRET_NAME` | `cryo-session-keys` | Session encryption key Secret |
| `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | | Required with OIDC; the issuer must be https; the secret is `Sensitive()` |
| `OIDC_REDIRECT_URI` | | Absolute URL ending with `/auth/oidc/callback`. An invalid OIDC configuration never fails the start: it turns the OIDC login off (`/auth/info` `oidcDisabledReason`, `oidc.discovery` classification `disabled`) |
| `OIDC_SCOPES` | `openid,profile,email` | Comma-separated list |
| `OIDC_ROLE` | | Required role; empty allows every user |
| `OIDC_ROLE_PATH` | `realm_access.roles` | `realm_access.roles`, `resource_access.<client>.roles` or any claim path |
| `OIDC_ALLOWED_EMAIL_DOMAINS` | | Comma-separated email domains; the Google issuer needs it |
| `SMTP_HOST` | | SMTP server for alert mails; empty disables alerting |
| `SMTP_PORT` | `587` | SMTP port; `465` uses implicit TLS, `25` a plain relay, every other port requires STARTTLS |
| `SMTP_USERNAME` | | SMTP username |
| `SMTP_PASSWORD` | | SMTP password (`Sensitive()`) |
| `ALERT_EMAIL_FROM` | | Sender address, required when `SMTP_HOST` is set |
| `ALERT_EMAIL_TO` | | Comma-separated recipients, required when `SMTP_HOST` is set |
| `ALERT_SUBJECT_PREFIX` | `[cryo]` | Subject prefix, e.g. to tell clusters apart |
| `ALERT_OVERDUE_HOURS` | `6` | Hours past a scheduled run without a successful run before an overdue alert; 0 or less fails the start when `SMTP_HOST` is set |

## Key Dependencies

**Go**: gin, govengers/{config/v2, auth, livewire, telemetry, wide-event-logger, mail}, zerolog (lifecycle lines only), k8s.io/client-go, robfig/cron/v3, go-playground/validator, gopkg.in/yaml.v3
**UI**: Vue 3, Vite, vue-router, vue-i18n, date-fns, vue-tsc, Playwright
