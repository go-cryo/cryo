<p align="center">
  <img src="docs/img/icon.png" alt="Cryo" width="200" />
</p>

<h1 align="center">Cryo</h1>

<p align="center">
  Kubernetes backup controller for PSQL, S3, and PVC workloads using <a href="https://restic.net">restic</a>.
</p>

<p align="center">
  <a href="https://github.com/go-cryo/cryo/actions"><img src="https://github.com/go-cryo/cryo/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://github.com/go-cryo/cryo/releases"><img src="https://img.shields.io/github/v/release/go-cryo/cryo" alt="Release" /></a>
  <a href="https://github.com/go-cryo/cryo/blob/main/LICENSE"><img src="https://img.shields.io/github/license/go-cryo/cryo" alt="License" /></a>
</p>

---

Cryo runs inside your Kubernetes cluster and provides a web UI and API for managing backup jobs. It supports three backup types:

- **PostgreSQL** -- dumps databases via `pg_dump` and stores them in a restic repository
- **S3** -- mirrors S3-compatible buckets into a restic repository
- **PVC** -- creates VolumeSnapshots of PersistentVolumeClaims, mounts them as temporary volumes, and backs up the files into a restic repository

Backups are scheduled via cron expressions and stored in restic repositories backed by S3, SFTP, REST, or local storage.

Upgrading from v0? Read [docs/upgrading-to-v1.md](docs/upgrading-to-v1.md) first.

## Features

- Cron-based backup scheduling with a manual "Run now"
- Repository host abstraction (S3, SFTP, REST, local) with credential management
- VolumeSnapshot-based PVC backups with configurable snapshot retention
- PVC or emptyDir staging for PostgreSQL and S3 dumps
- Restic repository health checks on request, snapshot listing and file browsing
- Live UI: lists, details and run status update without reload, also for changes made with kubectl or GitOps
- Configurable retention policies (keep last, daily, weekly, monthly) and worker deadlines
- Alert mails for failed and overdue backups
- Password login, OIDC login, or no login behind your own access control
- Prometheus metrics, liveness and readiness probes, one JSON wide event per unit of work

## Quick Start

### Prerequisites

- Kubernetes cluster (1.27+)
- For PVC backups: a CSI driver with snapshot support and a VolumeSnapshotClass

### Images

Container images are published for `linux/amd64` and `linux/arm64`:

| Image | Purpose |
|-------|---------|
| `ghcr.io/go-cryo/cryo` | Controller with web UI (distroless, uid 65532, restic included) |
| `ghcr.io/go-cryo/cryo-psql` | PostgreSQL backup worker |
| `ghcr.io/go-cryo/cryo-s3` | S3 backup worker |
| `ghcr.io/go-cryo/cryo-pvc` | PVC backup worker |

The [`examples/`](examples/) directory has manifests for the RBAC, repository hosts, repositories, and backup jobs of all three types. The [examples README](examples/README.md) walks through a full setup.

### Deployment rules

- **Run exactly one replica, with `strategy: Recreate`.** The schedule runs in the controller process; a second replica, or a rolling update's overlap, runs every backup twice. Sessions are in memory, so a restart logs users out.
- **RBAC**: `get, list, watch, create, update, delete` on secrets and configmaps; `get, list, watch, create, patch` on batch jobs; `list, deletecollection` on pods; `get` on pods/log; `get, create, delete` on persistentvolumeclaims; `get, list, create, delete` on volumesnapshots (where the cluster serves the snapshot API; `list` also without pvc jobs, for the cleanup of temporary PVCs). A Role in the watched namespace, or a ClusterRole when `TARGET_NAMESPACE` is empty. See [`examples/rbac/role.yaml`](examples/rbac/role.yaml).
- **Probes**: liveness `GET /api/health`, readiness `GET /api/ready` (503 until the informers synced and while draining). `GET /api/v1/health` stays as a liveness alias.
- **Metrics**: `GET /metrics` on `METRICS_PORT` (default 9090), an internal listener; scrape it inside the cluster, never expose it through the Ingress.
- **Ingress**: route `/`, `/api` and `/auth` to the controller, pass the WebSocket upgrade on `/api/v1/socket`, keep the `Host` header, serve https (the session cookie is Secure).
- **Rate-limit the password login at the edge**: cryo does not limit login attempts, so limit `POST /auth/password/login` per client address in the Ingress or proxy. An example is in [docs/upgrading-to-v1.md](docs/upgrading-to-v1.md#18-rate-limit-the-password-login-at-the-edge).
- **Cross-site requests**: an API request a browser marks `Sec-Fetch-Site: cross-site` answers 403; scripts and other clients send no such header.
- **readOnlyRootFilesystem**: an emptyDir at `/tmp` is recommended, so restic keeps its cache (`/tmp/restic`, faster on large repositories); without it restic runs uncached.
- **Worker pods** run as root without capabilities: the runtime's default seccomp profile, no privilege escalation, every capability dropped and no service account token. A root-owned staging volume (what provisioners create) stays writable whatever fsGroup support its CSI driver has. The pvc worker keeps `CAP_DAC_OVERRIDE` only, to read the PVC's files of every owner on its read-only mount. The workers meet Pod Security `baseline`, not `restricted` (they run as root).
- **Security headers**: every answer carries a Content-Security-Policy (`default-src 'self'`, `frame-ancestors 'none'`), `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff` and `Referrer-Policy: same-origin`, so the UI cannot be embedded in a frame.

## Configuration

Cryo is configured via environment variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `PORT` | `8080` | HTTP server port (UI, API, login routes, probes) |
| `METRICS_PORT` | `9090` | Internal `/metrics` port |
| `DEV` | `false` | Development: readable wide events, console lifecycle lines, session cookie without Secure (plain http) |
| `LOG_LEVEL` | `info` | Level of the lifecycle lines (trace/debug/info/warn/error); wide events are not filtered |
| `ACCESS_LOGS` | | `ui` adds a wide event per UI asset request; API and login requests always get one |
| `API_BASE_URL` | `/api/v1` | Only `/api/v1` is accepted; any other value refuses the start |
| `HEALTH_ENDPOINT` | `/health` | Liveness alias below `API_BASE_URL` |
| `KUBECONFIG_PATH` | | Kubeconfig path; empty tries `~/.kube/config`, then the in-cluster config |
| `TARGET_NAMESPACE` | | Namespace to watch; empty watches every namespace |
| `PSQL_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-psql:<controller version>` | PostgreSQL backup worker image |
| `S3_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-s3:<controller version>` | S3 backup worker image |
| `PVC_BACKUP_IMAGE` | `ghcr.io/go-cryo/cryo-pvc:<controller version>` | PVC backup worker image |
| `AUTH_BASIC_ENABLED` | `false` | Password login |
| `AUTH_OIDC_ENABLED` | `false` | OIDC login |
| `AUTH_ADMIN_USERNAME` | `admin` | Admin user created on the first start with the password login |
| `AUTH_ADMIN_SECRET_NAME` | `cryo-admin-credentials` | Secret of the admin user; its `PASSWORD` key holds the generated password |
| `AUTH_SESSION_SECRET_NAME` | `cryo-session-keys` | Secret with the session encryption key, created on the first start |
| `OIDC_ISSUER` | | Issuer URL (https), required with OIDC |
| `OIDC_CLIENT_ID` | | Client ID, required with OIDC |
| `OIDC_CLIENT_SECRET` | | Client secret, required with OIDC |
| `OIDC_REDIRECT_URI` | | Absolute URL ending with `/auth/oidc/callback` |
| `OIDC_SCOPES` | `openid,profile,email` | Comma-separated scopes |
| `OIDC_ROLE` | | Role a user needs; empty lets every authenticated user in |
| `OIDC_ROLE_PATH` | `realm_access.roles` | Claim path of the roles, e.g. `resource_access.<client>.roles` |
| `OIDC_ALLOWED_EMAIL_DOMAINS` | | Comma-separated: admit only verified emails of these domains. The Google issuer needs it |
| `SMTP_HOST` | | SMTP server for alert mails; empty disables alerting |
| `SMTP_PORT` | `587` | SMTP port; `465` uses implicit TLS, `25` a plain relay, every other port requires STARTTLS |
| `SMTP_USERNAME` | | SMTP username |
| `SMTP_PASSWORD` | | SMTP password |
| `ALERT_EMAIL_FROM` | | Sender address, required when `SMTP_HOST` is set |
| `ALERT_EMAIL_TO` | | Comma-separated recipients, required when `SMTP_HOST` is set |
| `ALERT_SUBJECT_PREFIX` | `[cryo]` | Subject prefix, e.g. to tell clusters apart |
| `ALERT_OVERDUE_HOURS` | `6` | Hours past a scheduled run without a successful run before an overdue alert; must be greater than 0 when `SMTP_HOST` is set |

### Authentication

- **Password login** (`AUTH_BASIC_ENABLED=true`): on the first start Cryo creates the admin user. Read its password with `kubectl get secret cryo-admin-credentials -o jsonpath='{.data.PASSWORD}' | base64 -d`.
- **OIDC login** (`AUTH_OIDC_ENABLED=true`): authorization code flow with an optional role check (`OIDC_ROLE`, `OIDC_ROLE_PATH`) and email domain restriction (`OIDC_ALLOWED_EMAIL_DOMAINS`). An unreachable identity provider never stops the controller or the backups: the discovery is retried, and the OIDC login answers 503 until it succeeds (`cryo_oidc_provider_ready` is 0 meanwhile). An invalid OIDC configuration does not stop them either: the OIDC login stays off until a restart with a fixed configuration, `/auth/info` names the cause in `oidcDisabledReason`, and the `oidc.discovery` event records it with `oidc.classification: disabled`. The password login keeps working. The Google issuer (`https://accounts.google.com`) admits every Google account, so it needs `OIDC_ALLOWED_EMAIL_DOMAINS`, else the OIDC login stays off (Google's ID tokens carry no role claim for `OIDC_ROLE`).
- **No login** (both `false`): every request acts as an anonymous operator. Use it only behind your own access control, such as `kubectl port-forward` or an authenticating proxy.

Sessions are kept in the controller's memory in the cookie `__Host-cryo_session` (`cryo_session` with `DEV=true`). A controller restart logs everyone out.

### Alerting

With `SMTP_HOST` set, Cryo mails `ALERT_EMAIL_TO`:

- **on every failed run**, scheduled or manual, with the error and the last 40 log lines (at most 4 KiB) of the failed worker pod;
- **when a job is overdue**: its latest scheduled run is more than `ALERT_OVERDUE_HOURS` old, no run has succeeded since, and no run is in progress. This catches runs that never started. Overdue jobs are checked every 15 minutes, batched into one mail, and alerted once per missed run.

Success history comes from the backup Kubernetes Jobs, which expire after the job TTL (settings `jobTTLSeconds`, default 7 days), so schedules must run more often than that.

## Backup jobs

Backup jobs are ConfigMaps labeled `go-cryo.github.com/config: "true"` with the YAML in the data key `config`. The UI and the API write the same format.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: nightly-db
  namespace: cryo
  labels:
    go-cryo.github.com/config: "true"
data:
  config: |
    type: psql                       # psql | s3 | pvc
    schedule: "0 2 * * *"            # cron, five fields
    repositoryRef: cryo/my-repo      # namespace/name of the repository
    suspend: false
    deadlineSeconds: 86400           # optional: the worker Job's deadline, retries included
    retention:
      keepLast: 7
      keepDaily: 30
    psql:
      hostname: postgres.db.svc.cluster.local
      port: 5432
      username: app
      database: app
      credentialSecretRef: nightly-db-psql-credentials
      stagingVolume: pvc             # pvc (default) | emptyDir
      stagingSize: 5Gi               # PVC size, or the emptyDir sizeLimit; default 1Gi
```

- **Common fields**: `type`, `schedule`, `repositoryRef`, `suspend`, `image` (worker image override), `retention` (`keepLast`, `keepDaily`, `keepWeekly`, `keepMonthly`), `deadlineSeconds`.
- **`psql`**: `hostname`, `port`, `username`, `database`, `credentialSecretRef` (a Secret with the keys `hostname`, `username`, `database`, `password` and optionally `port`; the API writes it from the job's fields), plus the staging fields.
- **`s3`**: `endpoint`, `bucket`, `credentialsSecretRef` (`name`, `accessKeyKey`, `secretKeyKey`), plus the staging fields.
- **`pvc`**: `claimName`, `volumeSnapshotClassName`, `snapshotRetention`, `stagingStorageClassName`, `stagingAccessMode` (default `ReadWriteOnce`; `ReadOnlyMany` lets drivers that support it mount the snapshot without a clone).

**Retention.** After every run the worker runs `restic forget --prune` on the job's snapshot group with the effective policy: each `retention` interval above 0, every other one at its default (keep last 1, daily 7, weekly 4, monthly 12). No `retention` means exactly those defaults, never "keep everything". The controller passes all four values (`KEEP_LAST`, `KEEP_DAILY`, `KEEP_WEEKLY`, `KEEP_MONTHLY`) to the worker, also to a custom `image`. The API reports the policy as `effectiveRetention`; clearing the retention (`clearRetention`) goes back to the defaults.

**Staging for psql and s3.** The worker writes the dump to a staging volume before restic reads it:

- `stagingVolume: pvc` (default): a PVC of `stagingSize` created for the run and deleted after it; `stagingStorageClassName` picks its class (default: the settings' `defaultStorageClassName`, else the cluster default).
- `stagingVolume: emptyDir`: an emptyDir with `stagingSize` as its `sizeLimit`, and the same amount requested as `ephemeral-storage`. No provisioner, gone with the pod. `stagingStorageClassName` with `emptyDir` is invalid. A run that outgrows the limit fails with `staging volume exceeded sizeLimit <size>` and is not retried. Large buckets should keep PVC staging, because emptyDir consumes the node's ephemeral storage.

**Worker deadline.** A worker Job ends after the job's `deadlineSeconds`, else the settings' `jobDeadlineSeconds`, else 86400 seconds, retries included. A run past it fails with `ran longer than its deadline of <duration>` and sends the failure mail. A failed worker pod is retried once before the run counts as failed.

**Known issue: one repository per job.** restic groups a job's snapshots by the database, bucket or claim name plus `-backup`, not by the job, and every run forgets the whole group with its own retention. Jobs that write the same name into the same repository prune each other's snapshots. Cryo warns about such jobs (`warnings` on the backup job, one alert mail per conflict) but does not change the grouping yet: use one repository per backup job, or distinct database, bucket or claim names.

**Settings** live in the ConfigMap `cryo-settings` (UI: Settings): `defaultStorageClassName`, `defaultRetention` (prefills the retention of a new job in the UI; never applied to existing jobs), `jobTTLSeconds` (default 604800), `jobDeadlineSeconds` (default 86400).

## Architecture

Cryo stores all state as native Kubernetes resources:

- **Repository Hosts** -- Secrets holding a storage backend's base URL and credentials
- **Repositories** -- Secrets referencing a host, a path and the restic password
- **Backup Jobs** -- ConfigMaps with YAML configuration (type, schedule, retention, source)
- **Backup Runs** -- the worker Kubernetes Jobs; a failed run's error is the Job annotation `go-cryo.github.com/run-error`
- **Settings** -- the ConfigMap `cryo-settings`
- **Users and session key** -- Secrets labeled `go-cryo.github.com/auth-user` and `go-cryo.github.com/auth-session-keys`

The controller watches these objects through label-selected informers, schedules backup jobs via cron, and creates a Kubernetes Job per backup run. A new or changed repository is probed with `restic cat config` and initialized when it does not exist yet; `restic check` runs only on request.

## API

Base URL: `/api/v1`. The full contract is [`openapi.yaml`](openapi.yaml); lists answer `{limit, offset, total, items}`, errors `{code, message, fields?}`.

| Endpoint | Description |
|----------|-------------|
| `GET/POST /hosts` | List/create repository hosts |
| `GET/PUT/DELETE /hosts/{namespace}/{name}` | Manage a host (delete answers 409 while repositories reference it) |
| `GET/POST /repositories` | List/create repositories |
| `GET/PUT/DELETE /repositories/{namespace}/{name}` | Manage a repository |
| `GET /repositories/{namespace}/{name}/check` | Run `restic check` |
| `GET /repositories/{namespace}/{name}/snapshots` | List restic snapshots |
| `GET /repositories/{namespace}/{name}/snapshots/{snapshotId}/browse?path=` | List a folder of a snapshot |
| `GET/POST /backupjobs` | List/create backup jobs (items carry `lastRun`, `nextRun`, `effectiveRetention`, and when present `configError` with `configErrorCode` `unparsable` (fix the ConfigMap; an update answers 409) or `invalid`, and `warnings`) |
| `GET/PUT/DELETE /backupjobs/{namespace}/{name}` | Manage a backup job; a PUT repairs a GitOps config that misses a required field, `type` included (409 when its YAML does not parse) |
| `POST /backupjobs/{namespace}/{name}/trigger` | Run a backup now (202 with the started run, 409 while a run of the job goes on) |
| `GET /backupjobs/{namespace}/{name}/runs` | List backup runs |
| `GET/PUT /settings` | Read/change the settings |
| `GET /version` | Controller version |
| `GET /socket` | livewire socket: live subscriptions to the reads above |

Outside the base URL: `GET /auth/info`, `POST /auth/password/login`, `POST /auth/password/logout`, `GET /auth/me`, `GET /auth/oidc/{login,callback,logout}`, and the probes `GET /api/health`, `GET /api/ready`.

## Development

### Prerequisites

- Go 1.26+
- [Bun](https://bun.sh) (never npm)
- Docker or Podman (on macOS see [`hack/container-runtime.sh`](hack/container-runtime.sh) for the podman socket workaround)
- [just](https://github.com/casey/just), [KIND](https://kind.sigs.k8s.io/), `kubectl`, `helm`

### Getting Started

```bash
just cluster-up    # local KIND cluster: registry, CSI snapshot driver, backup worker images (docker or podman)
just dev           # Go server on :8080 (DEV=true) + Vite on :9000, which proxies /api and /auth
```

Open `http://localhost:9000`. `just generate` rewrites the generated API client (`ui/src/api/`) and `openapi.yaml` after an API change.

### Running Tests

```bash
just test          # Unit tests with race detection (no cluster)
just test-e2e      # Go e2e: the built controller against the KIND cluster + RustFS
just test-ui       # Playwright UI tests against the in-cluster controller
just test-all      # All three, unit tests uncached and shuffled
just check         # Lint, generate-check, unit tests, vulncheck, UI gates (no cluster)
```

See [test/README.md](test/README.md) for the test layers.

### Building

```bash
go build -o controller ./cmd/controller

# Docker images
docker build -f docker/controller.Dockerfile .
docker build -f docker/psql.Dockerfile hack/backup
docker build -f docker/s3.Dockerfile hack/backup
docker build -f docker/pvc.Dockerfile hack/backup
```

## License

See [LICENSE](LICENSE) for details.
