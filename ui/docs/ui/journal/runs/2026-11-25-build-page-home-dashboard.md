---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo
outcome: done
duration: 60 min
groomed: no
---

## Task
home.dashboard from the Dashboard recipe: four tiles and the last run of every backup job, all from `live.backupJobs`.

## What went wrong on first try
- "Next run" tile with "None scheduled" as its value -> the 2xl value font wrapped to two lines -> the value is `-` and the sentence goes into the tile's default slot.
- Relative times from a `now` that ticks every 30 s -> a run triggered after the last tick read "Running in 4 seconds" -> `now` also refreshes on every push of the list.
- Namespace under the job name in the name cell -> in the Table's card mode (phone) the cell is a flex row, so name and namespace sat side by side -> wrap both in one span.

## Instructions that were wrong or missing
- pages/Dashboard/Dashboard.md#What it reads: every tile reads its own `total` of a one-row page; a typed `NewList` (no `Resource`) has no filter, so every figure is counted in the browser from one list (fixed now: no, project-specific).

## Questions I had to ask the human
- None asked of the owner. Reported to the lead: `BackupJobItem.lastRun` is only the run in progress (in-memory `GetActive`), so the failed-runs tile and the last-run column cannot show a finished run until the backend falls back to the newest of the job's runs.

## Pieces that did not fit
- StatusTile: no `muted` or `note` prop for a sentence under the value; the default slot does it, but an empty `<template v-if>` in the slot still renders the extra row.
- JobProgress (recipe `uses`) not copied: cryo's runs have no progress.

## Gate friction
- None: vue-tsc, ui-lint, contrast, bun test clean on first run after the fixes above.

## Time sinks
- Telling the dashboard's own logic from the backend gap: a triggered run that failed vanished from `lastRun`.

## Suggested improvements (for grooming)
- card Dashboard: say how to count without a `Resource` (one typed list, figures computed in a pure module with a test).
