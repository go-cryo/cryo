---
date: 25.11.2026
workbook: build-page
project: github.com/go-cryo/cryo (ui)
outcome: done
duration: about 2 h
groomed: no
---

## Task
WP8 lane b: repositories.list, repositories.detail, repositories.create, repositories.edit and
repositories.snapshot (snapshot browser) against the live controller on KIND.

## What went wrong on first try
- `bun run check` in a fresh worktree -> `vue-tsc: command not found` -> `bun install` first.
- `font-family: var(--ui-font-mono)` in a page style -> UL-003 would flag it -> `<code>` already
  carries the mono stack through `base.css`; no font rule needed.
- Socket `query` for `repositoryCheck` -> would time out after 30 s (`requestTimeout`) while
  restic check runs minutes -> REST through the pair's client (`pair.value.client.read(reads.x,
  params, { signal })`), whose route lifts the write deadline.
- Flow probe asked for the snapshots right after moving a repository's path -> 500: the
  controller initializes the new path in the background -> the probe retries until the empty state.

## Instructions that were wrong or missing
- build-page 04 "stale": a REST read of an immutable object (a restic snapshot listing) has no
  stale state; the snapshot browser says so in its header comment. (fixed now: no)
- patterns/showing-live-data.md names no way to run a slow non-live read on demand; the lane
  wrote `useOnDemand` (pages/repositories/repository.ts: abort on re-run and on leave). (fixed now: no)

## Questions I had to ask the human
- none

## Pieces that did not fit
- Table: with `onRowClick` every row is a tab stop and the link in its first cell another one
  (two stops per row); kept as the piece does it.
- Dialog: a screenshot right after opening catches the open transition; wait about half a second.
- Card `flush` + Table `frameless` (as the hosts lane did) leaves the phone cards touching the
  card's edges; left for the design pass.

## Gate friction
- `just check`: `TestEveryWriteReachesTheSubscriptionsOfItsTables` (cmd/controller) failed twice
  under `-race` with the other lanes' builds running (backupJob nextRun 01:00 pushed vs 02:00 read),
  passed 3/3 and 5/5 with `-race` alone. No Go change in this lane.
- golangci-lint refuses to run while another worktree's golangci-lint runs ("parallel
  golangci-lint is running"); retry later.

## Time sinks
- Seeding real restic data: a `local` host pointing at a directory on the machine running the
  controller (restic runs in the controller process) gave check, snapshots and ls without S3.

## Suggested improvements (for grooming)
- pattern: showing-live-data gets a "slow non-live read" section (REST, on request, abort on leave).
- card: Table documents the double tab stop with `onRowClick` plus a link cell.
- backend (cryo): restic failures in check, snapshots and ls answer 500 `internal` without a
  reason; an unknown snapshot ID or a missing repository could answer `not_found`.
