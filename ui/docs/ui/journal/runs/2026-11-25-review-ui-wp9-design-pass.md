---
date: 25.11.2026
workbook: review-ui
project: go-cryo/cryo
outcome: done
duration: about 3 h (design pass with the impeccable skill, then review-ui on the whole app)
groomed: no
---

## Task
WP9 of the v1.0.0 plan: design pass over every page (impeccable polish, Operate mode), then
review-ui on the whole app; fix blockers and majors; screenshots before and after.

## What went wrong on first try
- Full-page Playwright screenshots (`fullPage: true`) draw the sticky sidebar, the phone tab bar and
  the sticky ActionBar where the first viewport ends -> the WP8d note "the sidebar ends at the
  viewport height on long pages" is this capture artifact, not a shell defect -> a viewport
  screenshot after scrolling to the bottom shows the sidebar and the bar in place.
- Nested refusal check: a port of 70000 never reached the server (native `max` validation) ->
  setting `noValidate` on the form in the probe got the server's `psql.port` refusal.
- Conditional slot content (`<template v-if>` inside a component, no slot name) still passes the
  slot: StatusTile and Dialog drew an empty row or body -> `<template v-if="..." #default>`.

## Instructions that were wrong or missing
- DESIGN.md#Decisions: unnumbered; the WP9 brief asks for numbered decisions -> numbered 1 to 4
  (fixed now: yes).
- DESIGN.md#Exceptions and the WP8 notes list "two tab stops per row" and "cards in cards on phone"
  as page findings; both are Table behaviour, fixed once in the piece (local change listed).

## Questions I had to ask the human
- none (subagent run; product context taken from DESIGN.md and the repo docs, no impeccable
  PRODUCT.md interview).

## Pieces that did not fit
- Table: phone cards inside a flush Card (cards in cards), the column label in front of the
  row's own name, a frameless table's columns half an inset off the card title, and a row plus its
  link as two tab stops. Local changes, upstream candidates.
- AppShell: the More sheet draws an empty list and a divider when only the nav footer overflows.
- LiveForm: compares server field paths (`psql.stagingVolume`) with top-level fields, so a nested
  refusal also raised DetailForm's Banner and never cleared on leave (`fieldPath.ts`).
- No govengers/ui piece for label and value pairs: three detail pages styled their own `<dl>`
  three ways; a project piece `Facts` now sets them.
- No `danger` outline or ghost Button variant: the header Delete became `secondary` (decision 4).

## Gate friction
- contrast.ts reads `light-dark(var(--ui-red-100), #3b1517)` in a preset correctly; no friction.
- The project has no touch-probe script; touch targets were measured live at 390 px with a coarse
  pointer by the reviewer (every button, input and select at 44 px).

## Time sinks
- Partial staging of DESIGN.md per commit (no interactive `git add -p`): staged versions built with
  `git hash-object -w` and `git update-index --cacheinfo`.
- Reading 70 full-page screenshots: montages (`magick montage`) of four to six shots at a time.

## Suggested improvements (for grooming)
- review-ui stage 03: name the full-page capture artifact (sticky elements drawn mid-page) so a
  reviewer does not report it as a layout defect.
- Table card: say what a frameless Table does on phones inside a Card; adopt the cryo local change.
- AppShell card: a nav footer alone in the More sheet; adopt the cryo local change.
- LiveForm card: field paths from the server are dotted; adopt `fieldPath.ts`.
- Collection: a `Facts` (description list) primitive and a quiet destructive Button variant.
- ui-lint: flag a `<template v-if>` that is the only child passed to a piece that checks `$slots.default`.

Review verdict: first pass REJECT (MAJOR 6, MINOR 15); all six MAJORs fixed in 7be95e7..9b32748,
second pass see the plan's WP9 handoff note. Open MINORs are listed there for WP12.
