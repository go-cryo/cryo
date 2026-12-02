# Cryo v1.0.1

A patch release on v1.0.0. No breaking changes, no configuration changes. Upgrading from v0: read
[upgrading-to-v1.md](upgrading-to-v1.md) first.

## Fixes

- **The leftover cleanup no longer fails every 5 minutes without the VolumeSnapshot API.** The cleanup
  of temporary PVCs left by a controller restart (after the start and every 5 minutes) listed
  VolumeSnapshots on every cluster. Where `snapshot.storage.k8s.io` is not served and the Role has no
  volumesnapshots rule, the API server answers that list 403 (authorization comes before the missing
  API's 404), and v1.0.0 logged a failed `backup.cleanup` event every 5 minutes. The controller now asks
  discovery first, skips the cleanup on a cluster without the API and records
  `backup.cleanup_skipped: snapshot_api_not_served` once, as a success. Discovery is asked again on each
  pass until the API appears, so installing the snapshot CRDs needs no restart.
- **A forbidden VolumeSnapshot list is named once.** Where the API is served but the Role lacks `list` on
  `volumesnapshots`, the cleanup records `backup.cleanup_skipped: snapshot_list_forbidden` with
  `backup.hint` ("grant list on volumesnapshots (snapshot.storage.k8s.io) for the pvc cleanup") once,
  instead of a failure every 5 minutes, and resumes once the permission is granted.
- **RBAC docs.** [upgrading-to-v1.md](upgrading-to-v1.md#10-rbac-grant-patch-on-batchjobs) said an
  existing v0 Role needs only `patch` on batch/jobs. Where the cluster serves the VolumeSnapshot API it
  also needs `list` on `volumesnapshots` (all of `get`, `list`, `create`, `delete` with pvc jobs); on a
  cluster without the API nothing extra. `examples/rbac` says the same.

pvc backups are unchanged: they need the VolumeSnapshot API and its permissions as before.
