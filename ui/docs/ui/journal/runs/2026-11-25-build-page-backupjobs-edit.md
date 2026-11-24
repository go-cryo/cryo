---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo (ui/)
outcome: done
duration: about 25 min
groomed: no
---

## Task
backupjobs.edit: the job's schedule, repository, type block, staging, retention and overrides over useLiveForm + DetailForm.

## What went wrong on first try
- none; the shared BackupJobFields from the create run carried it.

## Instructions that were wrong or missing
- LiveForm: errors keyed by nested paths (`psql.stagingVolume`) are not a top-level field of the form, so `save()` also sets `saveError` and DetailForm shows a refusal Banner next to the field error (one failure shown twice) (fixed now: no, upstream candidate: treat `a.b` as explained by a touched `a`).

## Questions I had to ask the human
- none

## Pieces that did not fit
- useLiveForm infers the body type from the generated mutation; the form's `number | null` fields need a typed alias of `calls.updateBackupJob` (`updateCall` in form/fields.ts, one cast).

## Gate friction
- none

## Time sinks
- none

## Suggested improvements (for grooming)
- LiveForm card: document that a nested object field is sent whole when touched (it suits APIs that replace a block, as cryo's do).
