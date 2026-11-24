---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo (ui/)
outcome: done
duration: about 30 min
groomed: no
---

## Task
backupjobs.list: every backup job of the watched namespace, client search and sort (DESIGN.md exception, closest ListPage).

## What went wrong on first try
- Search placeholder "Search by name, type, repository or schedule" was cut off at 390 px -> "Search backup jobs"; seen only in the phone screenshot.

## Instructions that were wrong or missing
- none for the workbook. The plan's 2.6 row asks for a "last run status Badge"; `BackupJobItem.lastRun` was only the run in progress until 1e9abc7 (active run, else the newest finished one), now a "Last run" column (badge and age). Live: the list's push stays on Running after the run finished (REST already says Succeeded); backend issue reported to the lead (fixed now: no).

## Questions I had to ask the human
- none

## Pieces that did not fit
- Table: no grouping, so DESIGN.md direction 1 ("grouped by namespace and type") is a sortable namespace and type column instead.
- `useLiveList` not used: the typed list has no ListQuery parameters; `useLive(live.backupJobs)` with `data.items` is enough and avoids the row-drop quirk.

## Gate friction
- none (vue-tsc, ui-lint, contrast, bun test, build clean).

## Time sinks
- none

## Suggested improvements (for grooming)
- build-page 01: say how to build an exception list on a typed (non-Resource) list: `useLive(live.x)` plus client filter and sort, the recipe hosts/repositories/backupjobs share.
