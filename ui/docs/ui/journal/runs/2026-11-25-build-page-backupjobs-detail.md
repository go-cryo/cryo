---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo (ui/)
outcome: done
duration: about 45 min (incl. live runs against KIND)
groomed: no
---

## Task
backupjobs.detail: configuration and type cards, live runs table, Run now (toast names the started run), Edit, Delete; run error in a Sheet.

## What went wrong on first try
- The fact list's label column (`minmax(8rem, max-content)`) squeezed values on a phone -> `fit-content(40%) 1fr`.
- A triggered PVC run was invisible in the runs table until its worker Job existed: the VolumeSnapshot and restore phase come first (minutes in a real cluster; here the test PVC was unbound until a pod used it).

## Instructions that were wrong or missing
- DetailPage card: the recipe's related list is a SearchTable on a Resource; a typed list (`live.backupRuns`) goes into a plain Table inside a `flush` Card with `frameless` (fixed now: no).

## Questions I had to ask the human
- none

## Pieces that did not fit
- Table: no "newest first" default without sort state; the page sorts the runs itself.
- The runs list is the job's worker Jobs only, so a pending PVC run (snapshot phase) has no row: API gap reported.

## Gate friction
- none

## Time sinks
- The local test fixture: the csi-hostpath PVC stays Pending (WaitForFirstConsumer) until a pod mounts it, so the snapshot never became ready.

## Suggested improvements (for grooming)
- DetailPage card: a typed related list example (Table in a flush Card, frameless, empty slot with an EmptyState).
