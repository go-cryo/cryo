# Upgrading to Cryo v1.0.0

v1.0.0 rebuilds the controller on the govengers stack: a service layer over a Kubernetes-backed
repository layer, the API on livewire (REST plus a live socket), logins on govengers/auth, wide events
and Prometheus metrics, and a new UI without Quasar. The storage format did not change: hosts,
repositories, backup jobs, settings and the admin user are the same Secrets and ConfigMaps, so existing
objects keep working without migration.

This page is the source of the v1.0.0 release notes. Read the breaking changes before you roll out.

## Breaking changes

### 1. Everyone logs in again, and sessions live in memory

Sessions are now govengers/auth sessions held in the controller's memory. Old session cookies are
invalid, so every user logs in once after the upgrade. Every controller restart logs everyone out again.

- Cookie: `__Host-cryo_session` (Secure, HttpOnly, SameSite Lax, path `/`). With `DEV=true` the cookie
  is sent without Secure as `cryo_session`, for plain http.
- A Secure cookie needs https. Chromium and Firefox also accept it on `http://localhost` (a
  port-forward works); Safari does not.
- The admin user Secret (`AUTH_ADMIN_SECRET_NAME`, default `cryo-admin-credentials`) keeps working.
  When its Argon2id parameters differ from the current ones, the first login rehashes the password and updates the Secret.
- Only `SESSION_ENCRYPTION_KEY` of the session key Secret (`AUTH_SESSION_SECRET_NAME`) is read;
  `SESSION_SIGNING_KEY` is ignored.

**Change:** serve the UI over https (an Ingress with TLS), or reach it through `kubectl port-forward` on
`localhost`. Nothing to change in the manifests.

### 2. Login routes moved out of the API prefix

| v0 | v1.0.0 |
|----|--------|
| `/api/v1/auth/info` (`basicEnabled`, ...) | `GET /auth/info` (public: `passwordEnabled`, `oidcEnabled`, `oidcAvailable`; with OIDC on also `oidcLoginUrl`, and `oidcDisabledReason` while its configuration is invalid) |
| login and logout below `/api/v1/auth/` | `POST /auth/password/login` (body `{"identifier", "password"}`), `POST /auth/password/logout` (204) |
| `/api/v1/auth/me`, `/api/v1/auth/session` | `GET /auth/me` (the identity, 401 `{"code": "unauthenticated"}` without a session) |
| `/auth/oidc/login`, `/auth/oidc/callback`, `/auth/oidc/logout` | unchanged; `/auth/oidc/frontchannel-logout` is served too |

A failed login answers 401 `{"code": "invalid_credentials"}`. Logging in by email is off, as before.

**Change:** scripts that log in through the API use the new routes. An Ingress that routes only
`/api` to cryo must also route `/auth`.

### 3. OIDC: the redirect URI rule, and Google needs a restriction

`OIDC_REDIRECT_URI` must be an absolute URL ending with `/auth/oidc/callback`. The old library's
default callback was the same path, so the identity provider needs no change.

The Google issuer (`https://accounts.google.com`) admits every Google account, so v1 refuses it without
a restriction: set `OIDC_ALLOWED_EMAIL_DOMAINS` (new, comma-separated, e.g. `example.com`; a Workspace
domain must also be the account's `hd` claim). `OIDC_ROLE` passes the check too, but Google's ID tokens
carry no role claim, so it refuses every account. A v0 setup with Google and an empty `OIDC_ROLE`
admitted every Google account; after the upgrade its OIDC login is off until
`OIDC_ALLOWED_EMAIL_DOMAINS` is set.

An invalid OIDC configuration never stops the controller: the backups and the password login keep
running, and only the OIDC login is off until a restart with a fixed configuration. Invalid means a
redirect URI against the rule above, a missing `OIDC_ISSUER`, `OIDC_CLIENT_ID` or `OIDC_CLIENT_SECRET`,
an issuer that is not https, invalid scopes or the unrestricted Google issuer. Then:

- `/auth/info` answers `oidcAvailable: false` and `oidcDisabledReason` names the variable to fix;
- the OIDC routes answer 503 `{"code": "oidc_disabled"}`;
- the `oidc.discovery` event records the cause with `oidc.classification: disabled`;
- `cryo_oidc_provider_ready` stays 0, and the login page says single sign-on is turned off.

An unreachable identity provider is no configuration error: the discovery is retried (outages with a
doubling delay up to 5 minutes, configuration errors at the identity provider every 5 minutes).
Meanwhile `/auth/info` answers `oidcAvailable: false` and the OIDC routes answer
503 `{"code": "oidc_unavailable"}`.

**Change:** check the redirect URI, for example
`OIDC_REDIRECT_URI: https://cryo.example.com/auth/oidc/callback`. With Google, set
`OIDC_ALLOWED_EMAIL_DOMAINS`. After the rollout, check that `cryo_oidc_provider_ready` is 1.

### 4. API wire format

The paths below `/api/v1` are unchanged; the bodies changed. The contract is `openapi.yaml` in the
repository root.

- Lists answer `{"limit", "offset", "total", "items"}` instead of a bare array.
- Hosts, repositories, backup jobs and runs carry `id` = `namespace/name` (a run's id is its worker
  Job's).
- Errors answer `{"code", "message", "fields"?}`. Validation failures are 400 `invalid_request` with
  `fields` keyed by the JSON path, e.g. `{"s3.stagingStorageClassName": "applies to pvc staging only"}`.
- Request bodies are decoded strictly: an unknown member is a 400.
- `POST /backupjobs` and `PUT /backupjobs/{namespace}/{name}` validate `schedule`: a cron expression
  that cannot be parsed is a 400 (before, it was stored and never scheduled). A GitOps ConfigMap with
  such a schedule (v0.5.3 listed it and only logged a scheduler error) is now an invalid config, see
  "An invalid backup job config stays visible and alerts".
- An update of a job whose GitOps config misses a required field (`schedule`, `repositoryRef`, `type`, the
  type's block) repairs it when the body supplies the field; `type` is accepted only while the stored one
  is missing or unknown. An update that leaves a required field missing is a 400 naming it, and a
  ConfigMap whose YAML does not parse answers 409 `conflict` (fix the ConfigMap itself).
- Updates: an absent or empty value keeps the stored one. Removing an optional value needs its clear
  flag: `clearImage`, `clearRetention`, `clearDeadlineSeconds` (backup jobs), `clearAwsDefaultRegion`,
  `clearAwsCredentials` (hosts), `clearDefaultRetention` (settings). A clear flag together with a value
  for the same field is a 400 on the flag. A given `psql`, `s3` or `pvc` block replaces the stored one.
  An empty update is a no-op (it was a 400).
- `POST /backupjobs/{namespace}/{name}/trigger` answers 202 with the started run (it was an empty body),
  and 409 `in_progress` while a run of the job is still going on.
- `GET /repositories/{namespace}/{name}/snapshots/{snapshotId}/browse?path=` answers a list of the
  folder's entries (it was `{snapshotId, path, entries}`); `path` defaults to `/`.
- restic reads answer 404 `not_found` for an unknown snapshot, 409 `in_progress` while a new repository
  is still being initialized, and 409 `conflict` for a repository whose initialization failed, that is
  gone or has the wrong password. Other restic failures stay 500.
- A repository read carries `initialization`: `state` (`pending`, `ready`, `failed`) and, once an
  attempt failed, `lastError` (restic's error, credentials and URL userinfo redacted), `lastAttempt` and
  `nextAttempt`. It is live like the rest of the repository.
- `DELETE /hosts/{namespace}/{name}` of a host that repositories reference is 409 `conflict`; the body
  no longer lists the repositories (find them by their `hostRef`).

**Change:** API clients follow the new shapes. The UI and the generated TypeScript client already do.

### 5. The WebSocket moved and speaks the livewire protocol

`GET /api/v1/ws` (a broadcast nothing read) is gone. Live updates run over `GET /api/v1/socket`, the
livewire socket: a subscription to a list or object read gets the new state after every change the
controller's informers see, also changes made with kubectl or GitOps. The socket accepts only an
`Origin` of the request's own host.

**Change:** an Ingress or proxy in front of cryo must pass the WebSocket upgrade on `/api/v1/socket` and
keep the `Host` header.

### 6. Environment variables

| Variable | Change |
|----------|--------|
| `STATIC_HOSTING`, `UI_PROXY_URL` | removed and ignored. The binary always serves the embedded UI; development runs behind the Vite dev server (`just dev`). |
| `API_BASE_URL` | only `/api/v1` is accepted, any other value refuses the start (the UI is built against it). |
| `METRICS_PORT` | new, default `9090`: an internal listener for `/metrics`. |
| `ACCESS_LOGS` | API and login requests are always logged as wide events; `ui` adds the UI asset requests. `api` is accepted and does nothing. |
| `LOG_LEVEL` | applies to the few lifecycle lines (start, stop, admin created); wide events are not filtered by level. |
| `DEV` | readable wide events, console lifecycle lines, gin debug mode, no `Cache-Control` on assets and the session cookie without Secure. The dev CORS for `:9000` is gone. |
| `OIDC_CLIENT_SECRET` | now masked in the configuration print at start. |
| `ALERT_OVERDUE_HOURS` | with `SMTP_HOST` set, a value of 0 or less refuses the start. |
| `PSQL_BACKUP_IMAGE`, `S3_BACKUP_IMAGE`, `PVC_BACKUP_IMAGE` | the default tag is still the controller version, as in v0.5.3 (`ghcr.io/go-cryo/cryo-psql:<version>`; a private mirror needs the new version's tags). |
| `OIDC_ALLOWED_EMAIL_DOMAINS` | new: admit only verified emails of these domains; the Google issuer needs it (breaking change 3). |

**Change:** drop `STATIC_HOSTING`, `UI_PROXY_URL` and a non-default `API_BASE_URL` from the values.

### 7. Metrics port and probes

`/metrics` is served on `METRICS_PORT` (default `9090`), not on the API port. The probes:

- `GET /api/health`: liveness.
- `GET /api/ready`: readiness. 503 until the informers delivered their first list and while the
  apiserver does not answer; also 503 while the controller drains after SIGTERM.
- `GET /api/v1/health` (`API_BASE_URL` + `HEALTH_ENDPOINT`): liveness alias, so existing probes keep
  working.

**Change:** expose the metrics port, add a scrape config, and move the readiness probe:

```yaml
ports:
  - name: http
    containerPort: 8080
  - name: metrics
    containerPort: 9090
livenessProbe:
  httpGet: { path: /api/health, port: http }
readinessProbe:
  httpGet: { path: /api/ready, port: http }
```

Expose `metrics` only inside the cluster (a ServiceMonitor or a scrape annotation on an internal
Service), never through the Ingress.

### 8. SMTP security follows the port

| `SMTP_PORT` | Connection |
|-------------|------------|
| `465` | TLS from the first byte |
| `25` | plain, no STARTTLS |
| any other (`587`, the default) | STARTTLS required |

v0 used STARTTLS only when the server offered it. A relay on 587 without STARTTLS stops receiving
alerts.

**Change:** a relay without TLS runs on port 25; every other relay must offer STARTTLS or TLS on 465.

### 9. Worker Jobs have a deadline

Every worker Job now carries `activeDeadlineSeconds`, retries included. The effective deadline is the
backup job's `deadlineSeconds`, else the settings' `jobDeadlineSeconds`, else 86400 (24 hours). A run past
it fails with `ran longer than its deadline of <duration>` and sends the failure mail. v0 had no
deadline, so a stuck worker held its job forever.

**Change:** give backup jobs that legitimately run longer than 24 hours a `deadlineSeconds`:

```yaml
data:
  config: |
    type: s3
    schedule: "0 1 * * 0"
    repositoryRef: cryo/archive
    deadlineSeconds: 172800
    s3: { ... }
```

### 10. RBAC: grant `patch` on batch/jobs

The controller now merge-patches its worker Jobs: it writes a failed run's error, log tail included,
into the annotation `go-cryo.github.com/run-error`, and it stops a Job whose emptyDir staging overflowed
by cutting its `activeDeadlineSeconds`. v0 Roles grant no `patch` on jobs.

**Change:** the v0 Role keeps working once `patch` is added to its jobs rule:

```yaml
  - apiGroups: ["batch"]
    resources: ["jobs"]
    verbs: ["get", "list", "watch", "create", "patch"]
```

**Without it** the controller keeps running and backups still run, but every patch is refused (recorded
on the run's wide event as `workload.run_error_record_error` or `workload.job_stop_error`):

- a failed run shows the Job controller's reason (e.g. `Job has reached the specified backoff limit`)
  instead of cryo's error with the worker's log tail in the runs list (the alert mail still carries
  the full error);
- a run whose emptyDir staging overflowed is not stopped: its retry pod stages the same data and fails
  the same way.
- every controller restart (an upgrade, an eviction, a node drain) takes up each failed v1 run again,
  because its Job has no run-error annotation, and mails its failure again, until the Job's TTL
  (`jobTTLSeconds`, 7 days by default) removes it.

**VolumeSnapshots.** The patch is not the only verb a v0 Role may lack. Where the cluster serves the
VolumeSnapshot API (`snapshot.storage.k8s.io/v1`), the controller lists VolumeSnapshots, so the Role
needs `list` on `volumesnapshots`:

- **pvc jobs** need `get`, `list`, `create` and `delete` on `volumesnapshots`, as in v0.
- **The leftover cleanup** (after the start and every 5 minutes, see "Controller restarts") lists the
  VolumeSnapshots of the watched namespace even without pvc jobs, so a Role without pvc rules needs
  `list` there too. Without it v1.0.1 records `backup.cleanup_skipped: snapshot_list_forbidden` with a
  `backup.hint` once and skips the cleanup; v1.0.0 logged a failed `backup.cleanup` every 5 minutes.
- **A cluster without the VolumeSnapshot API** needs nothing extra: v1.0.1 asks discovery, records
  `backup.cleanup_skipped: snapshot_api_not_served` once and skips the cleanup. v1.0.0 got 403 from such a
  list (authorization comes before the missing API's 404) and logged a failure every 5 minutes.

The set below is the minimum for every backup type: it drops v0 verbs v1 no longer calls (`delete` on
jobs, `get`, `watch` and `delete` on pods, `list` on PVCs). Use it for a new Role, and compare an
existing v0 Role against it; the volumesnapshots rule can go on a cluster without the snapshot API:

```yaml
rules:
  - apiGroups: [""]
    resources: ["secrets", "configmaps"]
    verbs: ["get", "list", "watch", "create", "update", "delete"]
  - apiGroups: ["batch"]
    resources: ["jobs"]
    verbs: ["get", "list", "watch", "create", "patch"]
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["list", "deletecollection"]
  - apiGroups: [""]
    resources: ["pods/log"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["persistentvolumeclaims"]
    verbs: ["get", "create", "delete"]
  - apiGroups: ["snapshot.storage.k8s.io"]
    resources: ["volumesnapshots"]
    verbs: ["get", "list", "create", "delete"]
```

`list` on secrets (the password login looks users up by label) and `pods` `list` plus `pods/log` `get`
(the failure log tail) were already needed in v0; check them while you are there. An empty
`TARGET_NAMESPACE` watches every namespace and needs the same rules in a ClusterRole.

### 11. Controller image: distroless, uid 65532

The controller image is distroless (static, Debian 12, nonroot): no shell, no package manager, user
65532. restic 0.18.1 sits at `/usr/local/bin/restic` and caches in `RESTIC_CACHE_DIR=/tmp/restic`. A
chart that pins `runAsUser: 1000` keeps working; the binary needs no owned files.

**Change:** none required. With `readOnlyRootFilesystem: true` an emptyDir at `/tmp` is recommended, so
restic keeps its cache (faster on large repositories); without it restic runs uncached:

```yaml
volumeMounts:
  - { name: tmp, mountPath: /tmp }
volumes:
  - { name: tmp, emptyDir: {} }
```

`kubectl exec ... sh` into the controller no longer works; use `kubectl debug` with a debug image.

### 12. restic in the controller sees only an allowlist of the environment

The controller runs restic (probe, init, check, snapshots, browse) with the repository's credentials
plus only these variables of its own environment: `PATH`, `HOME`, `TMPDIR`, `XDG_CACHE_HOME`,
`RESTIC_CACHE_DIR`, `SSL_CERT_FILE`, `SSL_CERT_DIR`, `HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY` (and the
lower-case proxy variables). The worker Jobs are not affected.

**Change:** credentials that reached restic through the controller's environment (for example `AWS_*`)
move into the host Secret. A deployment that needs another variable passed through adds it to
`inheritedEnvironment` in `internal/client/restic/restic.go`.

### 13. Logs are wide events

The zerolog lines are replaced by one JSON wide event per unit of work: `http.request`, socket units,
`backup.run`, `schedule.sync`, `repository.initialize`, `alert.run_failed`, `alert.overdue_check`,
`oidc.discovery`, `readiness.check`. Each carries the outcome and every failure of that unit; credentials
are never logged.

**Change:** log queries and alerts on the old zerolog fields move to the event names and fields.

### 14. Single replica, and `strategy: Recreate` for the upgrade

The schedule runs in the controller process, and sessions and idempotency keys are in memory. A second
replica fires every backup twice. Keep `replicas: 1`.

v0 manifests use the default RollingUpdate: the new pod starts and schedules while the old one still
runs, so a schedule inside the overlap fires in both, and a run the old controller started is
orphaned (neither controller sees the other's runs).

**Change:** set `strategy: Recreate` on the Deployment before this upgrade, and keep it:

```yaml
spec:
  replicas: 1
  strategy:
    type: Recreate
```

Roll out while no backup runs. A run in flight survives the restart as a Kubernetes Job; see
"Controller restarts" below for what the new controller does with it.

### 15. UI

The Quasar UI is replaced. Routes are unchanged, so bookmarks keep working. The sidebar shows labels only
(the captions under the entries are gone); the version, Settings and the user with sign-out are at its
bottom. With both logins off there is no sign-out.

### 16. Security headers

Every answer carries `Content-Security-Policy: default-src 'self'; base-uri 'self'; object-src 'none';
form-action 'self'; frame-ancestors 'none'`, `X-Frame-Options: DENY`, `X-Content-Type-Options: nosniff`
and `Referrer-Policy: same-origin`.

**Change:** the UI can no longer be embedded in a frame of another page (a portal or dashboard); link to
it instead. An Ingress that sets its own CSP must not loosen these.

An API request that a browser marks `Sec-Fetch-Site: cross-site` answers 403 `forbidden`: a link on a
foreign page can no longer start a restic check or snapshot read with the operator's session. Scripts and
other clients that are no browser send no such header and are not affected.

### 17. The controller passes the whole retention to the worker

A run's worker gets all four `KEEP_LAST`, `KEEP_DAILY`, `KEEP_WEEKLY` and `KEEP_MONTHLY`: the job's
`retention` intervals above 0, every other one at the default (keep last 1, daily 7, weekly 4, monthly 12).
v0 set only the intervals the job named and let the worker script fill in the rest. The shipped worker
scripts use the same defaults, so their runs forget exactly as before. A job without `retention` never kept
every snapshot, in v0 or v1: it forgets with those defaults. The API names the policy a run applies in
`effectiveRetention` on the backup job item, and the UI shows it with the defaulted intervals marked.

**Change:** a custom worker `image` with KEEP_* defaults of its own now receives the controller's
effective policy (1/7/4/12 for the fields the job leaves unset) instead of applying its own defaults.
Set those intervals in the job's `retention` if they must differ.

### 18. Rate-limit the password login at the edge

Cryo does not limit login attempts (v0 did not either). `POST /auth/password/login` checks an Argon2id
hash per attempt, so an open endpoint lets anyone guess passwords and burn CPU. Limit it in the Ingress or
proxy in front of cryo, per client address. An example for Traefik, a second Ingress for the login path
only (the exact path wins over the main Ingress's `/`):

```yaml
apiVersion: traefik.io/v1alpha1
kind: Middleware
metadata:
  name: cryo-login-limit
  namespace: cryo
spec:
  rateLimit:
    average: 10      # requests per period and client address
    period: 1m
    burst: 5
---
apiVersion: networking.k8s.io/v1
kind: Ingress
metadata:
  name: cryo-login
  namespace: cryo
  annotations:
    traefik.ingress.kubernetes.io/router.middlewares: cryo-cryo-login-limit@kubernetescrd
spec:
  tls:
    - hosts: [cryo.example.com]
      secretName: cryo-tls
  rules:
    - host: cryo.example.com
      http:
        paths:
          - path: /auth/password/login
            pathType: Exact
            backend:
              service:
                name: cryo
                port:
                  number: 8080
```

Behind a load balancer that hides the client address, set the middleware's `sourceCriterion.ipStrategy`
so the limit counts clients, not the balancer. Other proxies have the same tool (nginx `limit_req`,
Envoy's local rate limit). OIDC logins are limited by the identity provider.

**Change:** add such a limit when the password login is reachable from outside the cluster.

## Controller restarts

Backups run as Kubernetes Jobs, so a run outlives a controller restart (an upgrade, an eviction, a
crash). On start the controller takes up the runs no controller saw through: a worker Job without a final
condition, a finished one whose pods still exist, or a failed v1 Job without its
`go-cryo.github.com/run-error` annotation.

- An unfinished worker Job is the job's active run: a schedule meanwhile skips and a trigger answers 409,
  so no second worker starts beside it. A v0 worker Job (no `activeDeadlineSeconds`) gets the job's
  effective deadline; one that already ran longer fails at once and sends its failure mail.
- A run that failed while the controller was down gets its run-error annotation and its failure mail. A
  failed v0 Job whose pods are gone counts as mailed by v0, so the upgrade sends no flood of old failures.
- The `-staging` and `-tmp` PVCs of the runs taken up are deleted, and a pvc job's snapshots are pruned
  after a success.
- Listing the left runs is retried until it succeeds (5 seconds doubling to 5 minutes).

A pvc run that was still restoring its VolumeSnapshot (before its worker Job existed) is lost with the
old process; the next schedule runs the job again. Its `-tmp` PVC (a full volume clone) is deleted once
its snapshot is older than an hour: the controller checks after the start and every 5 minutes (it needs
`list` on volumesnapshots for that, see breaking change 10). Only a
PVC restored from that run's VolumeSnapshot (`spec.dataSource`) under a run name of the labelled job
(`cryo-pvc-<job>-<yyyymmdd-hhmmss>`) counts; any other PVC of that name stays. The
snapshot stays as one of the job's kept snapshots, and the next successful run prunes it.

Claims of runs whose pods are already gone are not touched. v0 left the claims of runs it lost behind;
after the upgrade, once their Jobs finished, delete them: `kubectl delete pvc -l
go-cryo.github.com/staging=true` and the unlabeled `cryo-pvc-*-tmp` claims.

## Known issue: jobs that share a snapshot group prune each other

Older than v1 (the worker scripts are unchanged since v0.5.3). restic groups a job's snapshots by the
database, bucket or claim name plus `-backup` (`app-backup` for the database `app`), not by the backup job
or its namespace, and every run forgets that whole group with its own job's retention. Two jobs that write
the same name into the same repository, such as two psql jobs for databases named `app` on different
servers, or one claim name in two namespaces, therefore prune each other's snapshots, and a restore by
group mixes both.

v1 detects it and changes nothing about the grouping: each such job carries a `shared_snapshot_group`
warning in the API (`warnings` on the backup job item, shown in the UI), the overdue check mails each new
conflict once ("[cryo] 1 snapshot group(s) shared") and records `alert.shared_groups`. The jobs keep
running. Use one repository per backup job, or distinct database, bucket or claim names. A per-job group
with a migration of the existing snapshots is planned for v1.1.

## Rollback to v0.5.3

v0.5.3 can be redeployed: the storage is shared, and the v0 manifest and Role work again (`strategy:
Recreate` applies to the rollback too).

- **Roll back while no backup runs.** v0 does not take up v1's runs: it lists a v1 run in flight as
  Running, and a trigger or schedule starts a second worker beside it. The run's `-staging` or `-tmp` PVC
  stays until a later v1 controller takes the run up; on v0, delete it once its Job finished.

- v0 ignores the v1-only fields `deadlineSeconds`, `<type>.stagingVolume` and settings
  `jobDeadlineSeconds`, and the first save of such a job or of the settings in v0 deletes them. A later
  re-upgrade does not bring them back.
- An emptyDir job stages on a PVC under v0: `stagingSize` becomes the PVC request, which a quota can
  refuse.
- v0 runs its own version's worker images, as root, unless `*_BACKUP_IMAGE` is set.
- Everyone logs in again (v0 sessions are its own).

## New features

- **emptyDir staging for psql and s3 jobs.** `stagingVolume: emptyDir` stages the dump on the node
  instead of a PVC: no provisioner, gone with the pod. `stagingSize` (default `1Gi`) is the emptyDir's
  `sizeLimit` and the container's `ephemeral-storage` request. Combined with `stagingStorageClassName`
  the job is invalid (400 on `<type>.stagingStorageClassName`). A run that outgrows the limit fails with
  `staging volume exceeded sizeLimit <size>` and no retry. Large buckets should keep PVC staging (the
  default), because emptyDir consumes the node's ephemeral storage; a namespace LimitRange or
  ResourceQuota can refuse the request.
- **Worker pods run without privileges.** They run as root with the runtime's default seccomp profile,
  no privilege escalation, every capability dropped and no service account token (v0: the runtime's
  default capabilities and the namespace's default token). A root-owned staging PVC (what provisioners
  create) stays writable whatever fsGroup support its CSI driver has; the pvc worker keeps `CAP_DAC_OVERRIDE` only, to read the PVC's
  files of every owner on its read-only mount. They meet Pod Security `baseline`. A custom worker `image`
  that needs a capability (e.g. `chown`) fails now.
- **Worker deadline** per job (`deadlineSeconds`) and controller-wide (settings `jobDeadlineSeconds`,
  default 86400). See breaking change 9.
- **Live UI.** Lists, details and the runs table update without reload, also for changes made with
  kubectl or GitOps. New dashboard (backup jobs, failed last runs, running now, next run), settings page
  with theme, snapshot file browser, run details with the error and log tail.
- **Run now answers the run.** The UI names the started run; the runs list shows a run in progress
  before its worker Job exists (the VolumeSnapshot phase of a pvc job).
- **A failed run keeps its error.** The error, log tail included, is written to the worker Job's
  annotation `go-cryo.github.com/run-error`, so the run history shows why it failed after the pods are
  gone.
- **Prometheus metrics** on `METRICS_PORT`: `cryo_http_requests_total`,
  `cryo_http_request_duration_seconds`, `cryo_http_requests_in_flight` (per route template),
  `cryo_backup_runs_total{type,outcome}`, `cryo_backup_run_duration_seconds{type}`, `cryo_livewire_*`
  (sockets, subscriptions), `cryo_auth_outcomes_total` and `cryo_oidc_provider_ready` (with OIDC).
- **Readiness probe** `/api/ready` and graceful shutdown: on SIGTERM the controller reports not ready,
  keeps serving for 5 seconds, drains requests and closes the sockets. Running backups keep their Jobs.
- **Clear flags** on updates (breaking change 4) and the AWS region on host items.
- **OpenAPI and a generated client.** `openapi.yaml` and the TypeScript client in `ui/src/api/` are
  generated from the API declarations (`just generate`).
- `Settings.defaultRetention` prefills the retention of a new backup job in the UI. It is not applied to
  existing jobs or by the worker.
- **Backup job items carry `effectiveRetention`** (the policy the worker forgets with, see breaking
  change 17) and `warnings` (problems of a job that still runs, see "Known issue" above).

## Fixes

- **A schedule is never silently dropped.** A backup job whose ConfigMap read failed when the informer
  first reported it got no cron entry until the next edit or restart. The schedule is now reconciled
  every 5 minutes, and a failed read is retried (5 seconds doubling to 5 minutes).
- **An invalid backup job config stays visible and alerts.** A GitOps ConfigMap that does not parse or
  validate (e.g. `stagingVolume: emptyDir` with `stagingStorageClassName`, or a `schedule` such as
  `nightly` that is no cron expression) is listed with `configError`,
  no `nextRun`, and a trigger answers 409 `conflict`; before, it vanished from the list, the schedule and
  the overdue check. It is mailed once per config version in the alert digest and reported overdue once
  it misses its due time.
- **A repository applied before its host** fails naming the missing host, retries, and initializes once the
  host appears; a host change re-probes its repositories. Before, it stayed pending for good, and a host's
  new URL kept the old `ready`.
- **restic probe instead of a full check.** At start and on every repository change the controller ran
  `restic check`, which exhausted the controller's memory on large repositories. It now runs
  `restic cat config` and initializes the repository only when restic reports none. `restic check` runs
  only on request (the Check button). Each probe times out after 30 seconds and is retried with a growing
  delay (1 minute up to 30 minutes).
- **Informers instead of raw watches.** A watch reconnect re-listed every object as new, re-ran the
  repository checks and raced the scheduler. Label-selected informers now deliver only real changes.
- **Scheduler double registration.** Re-registering a job released the lock between remove and add, so a
  job could be registered twice and the overdue check sent false alarms. The lock is now held across
  both.
- **Overdue check skips running jobs.** A job with a run in progress is no longer reported overdue.
- **Snapshot ID read as a restic flag.** The browse endpoint passed the snapshot ID to `restic ls` as a
  plain argument, so an ID starting with `--` was read as a flag. The ID now follows `--`.
- **Stale `nextRun` push.** `nextRun` is computed from the stored schedule, so REST answers and live
  pushes agree.
- **`lastRun` falls back to the newest finished run** when no run is active.
- **Browse lists only the requested folder**, not the whole snapshot tree.
- **restic read errors answer their own codes** (404, 409) instead of 500, an unknown full 64-character
  snapshot ID included.
- **One run per backup job at a time**, like the CronJob's `concurrencyPolicy: Forbid`, also across a
  controller restart (see "Controller restarts"): a second trigger
  is a 409, a schedule that fires while the previous run goes on skips (`backup.skipped` on the
  `backup.run` event, outcome success, no alert mail; a stuck run fails at its worker deadline and alerts then). Before, two triggers in the same second shared a run name and the second failed.
- **A run that failed before its worker Job existed** (a pvc run in its snapshot phase) stays in the run
  history as Failed; before, it vanished from the list. Such runs are kept in memory, the newest per job.
- **A forbidden worker Job patch is named**: when the controller's role lacks `patch` on `batch/jobs`,
  the run is still reported Failed with its own error, and `workload.hint` on the event names the
  missing permission.
- **A missing UI asset answers 404** instead of the app's `index.html`, and `index.html` is no longer
  cached for a day, so an upgrade shows the new UI at once.
- **Readable validation messages** (`is required`, `must be one of pvc, emptyDir`, ...).
- **Trigger feedback and live runs**: the two open UI items of v0 (the trigger banner never showed, the
  runs table did not update) are closed by the new API and UI.
- **Dependencies**: reachable vulnerabilities in quic-go, go-jose, x/net and x/text patched.
