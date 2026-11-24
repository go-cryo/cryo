# CLAUDE.md

## Project Overview

**Cryo** (`github.com/go-cryo/cryo`) — Kubernetes backup controller for managing PVC, PSQL, and S3 backups using restic. Provides a web UI for managing repository hosts (S3, SFTP, REST, local), repositories, backup jobs, and browsing snapshots.

## Build and Development Commands

### Go Backend
```bash
go build -o controller ./cmd/controller          # Build controller binary
go run ./cmd/controller                           # Run controller locally
go test ./...                                     # Run all tests
go mod tidy                                       # Clean up dependencies
go generate ./...                                 # Run code generation
just air                                          # Run with live reload
```

### UI (Quasar/Vue 3)
```bash
cd ui && npm install                              # Install dependencies
cd ui && npm run dev                              # Start dev server (port 9000)
cd ui && npm run build                            # Build for production
```

### Development Environment
```bash
just start                                        # Create KIND cluster with CSI driver and snapshot support
just stop                                         # Delete KIND cluster
just generate                                     # Run go generate
```

### Docker
```bash
docker build -f docker/controller.Dockerfile .    # Build controller image (multi-stage: Go 1.26 → Alpine 3.23.3)
docker build -f docker/pvc.Dockerfile .           # Build PVC backup image (Alpine with restic)
```

### Development Workflow

1. `just cluster-up` to create the local KIND cluster (registry + CSI + backup images)
2. Terminal 1: `go run ./cmd/controller` (with `DEV=true` in `.env`)
3. Terminal 2: `cd ui && bun run dev`
4. UI at http://localhost:9000 (the Quasar dev server proxies `/api/` and `/auth/` to the Go server on :8080)

### Testing

Three layers, all driven from the `justfile` — see `test/README.md` for details.

```bash
just test        # unit tests (fake k8s clients, no cluster)
just test-e2e    # Go e2e: real psql/s3/pvc backups vs RustFS, auth-protected API
just test-ui     # Playwright: full backup lifecycle through the browser
```

Go e2e and Playwright both need `just cluster-up` first. The S3 backup target is
**RustFS** (in-cluster), and **BasicAuth is enabled** for every test run. The
Playwright suite deploys the controller in-cluster (`cryo-ui` namespace) so
restic-backed snapshot browsing works natively.

## Architecture

### Backend Packages (`internal/`)

| Package | Purpose |
|---------|---------|
| `server/` | Gin HTTP server — registers API routes, middleware, health/version endpoints. Includes BackupJobProvider, Scheduler, RunStore |
| `repositoryhost/` | Storage backend hosts (S3, SFTP, REST, local). Provider interface with Kubernetes Secrets storage |
| `repository/` | Restic repositories. References a host + path. Provider interface with Kubernetes Secrets storage |
| `restic/` | Restic CLI wrapper — `Check()` and `ListSnapshots()` via shell exec |
| `kubernetes/` | Kubernetes client (apiserver calls retried on transport errors via `retry_transport.go`), kubeconfig auto-detection, ConfigMap watch notifier with OnAdd/OnUpdate/OnDelete callbacks |
| `backupjob/` | BackupJob types, YAML config parsing, Provider interface, and Kubernetes ConfigMap-based storage |
| `scheduler/` | Cron scheduler using `robfig/cron/v3`. Maps backup jobs to cron entries, supports SyncAll/SyncJob/RemoveJob/TriggerNow |
| `executor/` | Creates K8s Jobs for PSQL/S3/PVC backups. Resolves repo credentials via repository.Provider. PVC orchestrator handles VolumeSnapshot lifecycle |
| `event/` | Event system with WebSocket support for real-time UI updates (10s ping interval). Includes EventObjectBackupJob and EventObjectBackupRun constants |
| `web/` | UI hosting: serves the embedded UI (a placeholder `index.html` until the image build copies the built UI in) |
| `util/` | Helper functions |
| `alert/` | SMTP alert mails: failed runs (executor `OnRunFailed` hook) and overdue jobs (15 min check against Job history) |

### Entry Point

`cmd/controller/main.go` — initializes config, logger, Kubernetes client, providers (RepositoryHost → Repository → Restic → BackupJob → Scheduler → Executor), and HTTP server.

### API Endpoints

Base URL: `/api/v1` (`API_BASE_URL` accepts only this value)

**Repository Hosts** (`server/host_controller.go`):
- `GET /hosts` — list all hosts
- `GET /hosts/:namespace/:name` — get host
- `POST /hosts` — create host
- `PUT /hosts/:namespace/:name` — update host
- `DELETE /hosts/:namespace/:name` — delete host (409 if referenced by repositories)

**Repositories** (`server/repository_controller.go`):
- `GET /repositories` — list all repositories
- `GET /repositories/:namespace/:name` — get repository
- `GET /repositories/:namespace/:name/check` — restic health check
- `GET /repositories/:namespace/:name/snapshots` — list restic snapshots
- `POST /repositories` — create repository
- `PUT /repositories/:namespace/:name` — update repository
- `DELETE /repositories/:namespace/:name` — delete repository

**Backup Jobs** (`server/backupjob_controller.go`):
- `GET /backupjobs` — list all backup jobs
- `GET /backupjobs/:namespace/:name` — get backup job (includes lastRun, nextRun)
- `POST /backupjobs` — create backup job
- `PUT /backupjobs/:namespace/:name` — update backup job
- `DELETE /backupjobs/:namespace/:name` — delete backup job
- `POST /backupjobs/:namespace/:name/trigger` — trigger backup job immediately (202)
- `GET /backupjobs/:namespace/:name/runs` — list backup runs

**Other**:
- `GET /api/health` (liveness), `GET /api/ready` (readiness, checks the apiserver), `GET /api/v1/health` (liveness alias); no session needed
- `GET /metrics` on `METRICS_PORT` (internal listener): Prometheus metrics, `cryo_http_*` per route
- `GET /version` — service version
- `GET /ws` — WebSocket for real-time events

### Kubernetes Resources

All stored as **Kubernetes Secrets** with labels:
- Repository hosts: `go-cryo.github.com/repository-host=true`
  - Data: `BASE_URL`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_DEFAULT_REGION`
- Repositories: `go-cryo.github.com/repository=true`
  - Data: `HOST_REF` (namespace/name), `PATH`, `RESTIC_PASSWORD`
  - Legacy format: `RESTIC_REPOSITORY` + credentials directly
- Backup configs (watched): `go-cryo.github.com/config=true` (ConfigMaps)

Repository resolution: `HOST_REF` → fetch host → build URL from `host.BaseURL + path` → merge credentials.

### Backup Job ConfigMap Format

Backup jobs are stored as **Kubernetes ConfigMaps** with label `go-cryo.github.com/config=true`, data key `config` containing YAML.

**Backup types**: `psql`, `s3`, `pvc`

**Common fields**: `type`, `schedule` (cron expression), `repositoryRef` (namespace/name), `suspend` (bool, optional), `image` (override default), `retention` (`keepLast`, `keepDaily`, `keepWeekly`, `keepMonthly`), `deadlineSeconds` (optional, > 0: the worker Job's deadline, retries included; overrides the settings' `jobDeadlineSeconds`). A run past its deadline fails with `ran longer than its deadline of <duration>` and sends the failure mail.

**Settings** (ConfigMap `cryo-settings`, edited through `PUT /settings`): `defaultStorageClassName`, `defaultRetention`, `jobTTLSeconds` (how long finished Jobs, and with them the run history, stay; default 604800), `jobDeadlineSeconds` (> 0, default 86400: the worker deadline of every job without its own `deadlineSeconds`).

**Type-specific blocks**:
- `psql`: `hostname`, `port`, `username`, `database`, `passwordSecretRef`
- `s3`: `endpoint`, `bucket`, `credentialsSecretRef`
- `pvc`: `claimName`, `volumeSnapshotClassName`, `snapshotRetention`, `stagingStorageClassName`
- `psql` and `s3` staging: `stagingVolume` (`pvc`, the default, or `emptyDir`), `stagingSize` (the PVC size or the emptyDir `sizeLimit`, default `1Gi`), `stagingStorageClassName` (pvc only; combined with `emptyDir` the config is invalid). An emptyDir that outgrows its `sizeLimit` fails the run with `staging volume exceeded sizeLimit <size>` and no retry. Large buckets should keep PVC staging because emptyDir consumes node ephemeral storage.

### UI Structure (`ui/src/`)

Quasar 2 (Vue 3) with TypeScript. Axios base URL: `/api/v1`.

**Pages:**
| Route | Page | Purpose |
|-------|------|---------|
| `/` | IndexPage | Home/overview |
| `/hosts` | HostListPage | Host card grid |
| `/hosts/add` | HostAddPage | Create host form |
| `/hosts/:ns/:name` | HostDetailPage | Host details + edit/delete |
| `/hosts/:ns/:name/edit` | HostEditPage | Edit host form |
| `/repositories` | RepositoryListPage | Repository card grid |
| `/repositories/add` | RepositoryAddPage | Create repository form |
| `/repositories/:ns/:name` | RepositoryDetailPage | Repository details + snapshot table |
| `/repositories/:ns/:name/edit` | RepositoryEditPage | Edit repository form |
| `/backupjobs` | BackupJobListPage | Backup job card grid |
| `/backupjobs/add` | BackupJobAddPage | Create backup job form |
| `/backupjobs/:ns/:name` | BackupJobDetailPage | Job details + runs + trigger |
| `/backupjobs/:ns/:name/edit` | BackupJobEditPage | Edit backup job form |

**API clients** (`ui/src/api/`): `hosts.ts`, `repositories.ts`, `backupjobs.ts`, `version.ts`

**Layout**: `MainLayout.vue` — sidebar drawer with navigation (Home, Hosts, Repositories, Backup Jobs)

## Configuration

Environment variables via `github.com/mxcd/go-config` (`internal/util/config.go`):

| Variable | Default | Description |
|----------|---------|-------------|
| `DEPLOYMENT_IMAGE_TAG` | `development` | Docker image tag |
| `LOG_LEVEL` | `info` | Level of the zerolog lines (trace/debug/info/warn/error); wide events are not level-filtered |
| `ACCESS_LOGS` | `` | Comma-separated; `ui` adds a wide event per UI asset request (API requests always get one) |
| `PORT` | `8080` | HTTP server port |
| `METRICS_PORT` | `9090` | Internal `/metrics` port |
| `API_BASE_URL` | `/api/v1` | API route prefix; any other value fails the start |
| `HEALTH_ENDPOINT` | `/health` | Liveness alias path below `API_BASE_URL` |
| `DEV` | `false` | Enables CORS, console logging, readable wide events |
| `KUBECONFIG_PATH` | `` | Path to kubeconfig (auto-detects ~/.kube/config or in-cluster) |
| `TARGET_NAMESPACE` | `` | Kubernetes namespace to watch |
| `PSQL_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-psql:latest` | Docker image for PSQL backup jobs |
| `S3_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-s3:latest` | Docker image for S3 backup jobs |
| `PVC_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-pvc:latest` | Docker image for PVC backup jobs |
| `SMTP_HOST` | | SMTP server for alert mails; empty disables alerting |
| `SMTP_PORT` | `587` | SMTP port; `465` uses implicit TLS, `25` a plain relay, every other port requires STARTTLS |
| `SMTP_USERNAME` | | SMTP username (Resend relay: `resend`) |
| `SMTP_PASSWORD` | | SMTP password (Resend relay: the API key) |
| `ALERT_EMAIL_FROM` | | Sender address, required when `SMTP_HOST` is set |
| `ALERT_EMAIL_TO` | | Comma-separated recipients, required when `SMTP_HOST` is set |
| `ALERT_SUBJECT_PREFIX` | `[cryo]` | Subject prefix, e.g. to tell clusters apart |
| `ALERT_OVERDUE_HOURS` | `6` | Hours past a scheduled run without a successful run before an overdue alert |

## Key Dependencies

**Go**: gin, gin-contrib/cors, gorilla/websocket, zerolog, govengers/config, govengers/wide-event-logger, govengers/telemetry, k8s.io/client-go, gocron, robfig/cron/v3
**UI**: Vue 3, Quasar 2, Axios, TypeScript, Vue Router
