# TODO

Tech debt and follow-ups. None block the current functionality.

## Backend

- **psql backup image is heavy.** `docker/psql.Dockerfile` is still `ubuntu:noble`
  (~210 MB). `s3` and `pvc` were slimmed to Alpine; psql could follow using
  `postgresql-client` from Alpine (mind the pg_dump/server version skew).
- **Sessions in memory.** Every controller restart logs everyone out. A Secret-backed
  `session.Backend` (compare-and-swap through `resourceVersion`) would keep them, at an API
  write per login, refresh and logout.
- **Idempotency keys in memory.** A client retry after a restart may repeat a create (then 409)
  or a trigger (a second run).
- **Failed runs without a worker Job live in memory**: a pvc run that failed in its snapshot
  phase, or a run whose Job the controller may not patch, is kept per backup job (the newest
  only) and is gone after a restart; the failure mail went out. An object of their own (an
  annotated ConfigMap or Event) would keep their history.
- **Repository initialization is sequential per informer**: one unreachable host delays the
  probe of the repositories after it by up to 30 s each.
- **Upstream candidates**: a livewire message hook for `validate` failures (then move the
  `check:"..."` rules back to `validate`), `livewire.Conflict` with fields (the 409 of a
  referenced host could list the repositories again), `Removes` effects for `{namespace}/{name}`
  paths, an exported `oidc.Validate` in govengers/auth, `password/passwordtest` after the next
  auth tag (replaces the ported cases in `internal/repository/user_repository_test.go`).
- **Per-job snapshot group (v1.1).** The workers group and forget by `<database|bucket|claim>-backup`
  (`--host`), so jobs that share a repository and that name prune each other's snapshots; v1 only
  warns (`shared_snapshot_group`). Fix: the controller passes a per-job tag or host
  (`<namespace>/<job>`) and forgets by it, with a migration for the snapshots of existing jobs
  (forget them once under the old group, or keep the old group for jobs created before v1.1).
- **Not built (nobody asked yet)**: a Go client or `cryo` CLI for triggers, a per-job
  `last_success` gauge.

## Standards (govengers v1.3.1, should-level, open after G1)

Round-2 should findings G1 left open: each is a rename, a move or a test cleanup without a
behaviour gain, kept out of the final fix round to keep its diff reviewable. Fixed in G1: LOG-005,
ERR-004 (pvc run, authentication), TCH-005 (ui-e2e on just recipes), the shadowed `clear`.

- **CMT-002** restating doc comments on about 15 option types and constructors (`lazyOIDCOptions`,
  `workload.go`, `informers.go`, the service options).
- **CON-006** `informers.go` never calls `factory.Shutdown()`: a handler can still run after `serve`
  returns. Needs a stop path inside the errgroup (pairs with TST-009).
- **CFG-005** `main_test.go` calls `loadConfiguration()`, which also reads a readable `.env`; test
  `validate()` on a built struct instead.
- **ARC-004** service input types carry JSON tags and go into the repositories as they are.
- **API-008** the `backupJobs` list answers the full item; a flat list item is a contract change for
  the UI.
- **DES-010** run object names (`-snap`, `-tmp`, `-staging`) are built at creation and again at
  cleanup; the `namespace/name` key is assembled in about 36 places; `validateJobFields` twice in
  `backup_job_service.go`; the root-directory rule in the controller and `restic.cleanDirectory`;
  `restart_e2e_test.go` re-implements `newClient`.
- **FUN-005** `left_runs.go` decides left and abandoned runs inline; pure `isLeft`/`isAbandoned`.
- **FUN-007** `restic.go` `failure` and `unknownFullSnapshotID` sit above their callers.
- **NAM-003** `server.Server`; **NAM-007** tests name wide events `event`, not `we`;
  **NAM-010** repeated literals (`"true"` label values, `"cryo"` metrics namespace, livewire read
  names in `Upserts`, `schedule.*` keys).
- **JOB-004** `AlertServiceOptions.CheckInterval` has no caller; the other intervals are constants.
- **MET-007** only the run duration histogram is linted, not `cryo_backup_runs_total` and
  `cryo_oidc_provider_ready`.
- **INT-003** an unchanged update rewrites the ConfigMap or Secret in canonical form.
- **TCH-007** `robfig/cron/v3` has had no release since 2020; it is the scheduler and the parser.
- **TST-005** hand-rolled sleep polls in `schedule_service_test.go`, `backup_job_service_test.go` and
  `backup_run_recover_test.go` (besides the two below); **TST-007** look-alike tests in
  `backup_run_repository_test.go` and `backup_job_config_test.go` want tables.

- **CFG-004 `ALERT_ENABLED`.** Alerting is still switched by `SMTP_HOST != ""`. A new bool would
  silently turn alerting off for every deployment that sets only `SMTP_HOST`; do it with a release
  note in a minor that may break config.
- **DES-010 staging volume and job types twice**: the `check:"oneof=..."` tags in
  `internal/controller` and the model constants. livewire's check tags take literals only; one
  source needs a livewire hook for enum values (upstream candidate).
- **DES-010 credential Secret keys** (`hostname`, `username`, `database`, `password`, `port`, AWS
  keys) are written in the repositories and re-typed in `internal/service/backup_run_service.go`;
  they belong in one exported set of constants (model or repository).
- **FUN-006 named predicates** left: `internal/authentication/oidc.go` (Google issuer check),
  `internal/client/workload/worker_job.go` (eviction and newest failed pod), `internal/controller/registry.go`
  (five required options, the usual options-nil check), `internal/repository/backup_run_repository.go`
  `SetActive`, `cmd/controller/gates_test.go`.
- **LAY-001**: `cmd/controller/` holds the wiring (`application.go`) besides `main.go`. Moving it to an
  internal package is a refactor of its own with no behaviour gain; document the exception or move it
  in one go.
- **MET-006**: restic and the workload client have no call counter or duration histogram; their
  calls are on the wide events now (LOG-004). Needs a `Registerer` in both clients' options.
- **TST-005**: `cmd/controller/gates_test.go` still sleeps 300 ms for an informer event whose effect
  is a re-run of a live read nothing observable marks; it needs a hook on the engine's re-run.
  `TestResticRepositoryServiceInitializeTimesOutAndRetries` keeps one wall-clock upper bound.
- **TST-009 goleak**: not in `go.mod`; the informer, engine and timer goroutines of the service and
  controller tests need a stop path first, else `VerifyTestMain` fails on goroutines the tests leave
  on purpose.
- **TST-012**: `fakeBackupJobs` in `internal/service/schedule_service_test.go` stands in for the
  repository; the read failures it injects need a reactor on the fake clientset instead.
- **TST-014 nightly**: no `schedule:` run of `just test-all`; a schedule trigger on ci.yml would also
  run the build and push jobs, so it needs a workflow of its own.
- **TST-015**: CI runs e2e and ui-e2e on every push; no artifact-hash skip key and no reproducible
  e2e binary build yet.

## UI

- **No stale Banner on hosts.edit and settings.general** when the object changes under an open
  form; it needs a live source on those pages (backupjobs.edit has one).
- **hosts.create** keeps the focus on Submit after field errors and shows its failure Banner
  outside the Card.
- **Nav "Home" vs page title "Overview"** and the wording of `errors.notFound` wait for the
  owner's choice.

## Tests

- **No emptyDir overflow e2e.** The kubelet measures emptyDir usage once a minute, so a small
  staged run finishes before it is measured; the eviction path is covered by unit fixtures only.
- **Snapshot listing and browsing are not in the Go e2e**: the host-run controller cannot reach
  the in-cluster RustFS. They stay with the in-cluster Playwright run.

## Done in v1.0.0 (for reference)

- **Trigger feedback**: `POST /backupjobs/{namespace}/{name}/trigger` answers the started run and
  the UI names it.
- **Runs table live-updates** through the livewire socket.
- The rest is in [docs/upgrading-to-v1.md](docs/upgrading-to-v1.md).
