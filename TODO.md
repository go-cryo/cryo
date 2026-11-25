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
- **A backup job ConfigMap that turns invalid keeps its previous schedule**; `schedule.sync`
  records the failure, nothing else tells the operator, and the UI shows the job as not
  scheduled while the old entry still fires. Keeping the old schedule is deliberate (a typo in
  GitOps never stops backups); surfacing the stale state needs a status the API can answer.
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
- **Not built (nobody asked yet)**: a Go client or `cryo` CLI for triggers, a per-job
  `last_success` gauge.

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
