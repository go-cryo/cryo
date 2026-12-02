---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo (ui/)
outcome: done
duration: about 1 h 15 min (incl. the shared form for create and edit)
groomed: no
---

## Task
backupjobs.create: a new PostgreSQL, S3 or PVC job with retention, suspend, deadlineSeconds and the WP4b staging fields; server `Invalid` fields on the matching Field.

## What went wrong on first try
- `Select` with `modelValue: ''` and a placeholder showed the first repository as chosen while the model stayed empty (the placeholder only shows for `null`) -> bind `fields.repositoryRef || null`.
- `font-family: var(--ui-font-mono)` on a page style -> UL-003; dropped the monospace inputs.
- vue-i18n: "such as @daily" needs `{'@'}daily` (known trap) and the message then needs double quotes in the TS file.
- `fieldset` with `border-top` and a legend drew the rule through the legend and doubled the spacing -> sections separated by margin only.

## Instructions that were wrong or missing
- patterns/building-a-form.md: "A form with Save uses Checkbox", but the plan's 2.6 row says Switch for suspend and Checkbox was not copied -> copied Checkbox @ 9fe8ba1 (fixed now: yes, shared-files commit).
- patterns/building-a-form.md "Create a record" assumes a Dialog; a create route with many fields needs a page form with its own error map and Idempotency-Key reuse (prepareCall), which no block gives (fixed now: no).

## Questions I had to ask the human
- none; the lead decided afterwards that the add form prefills retention from `Settings.defaultRetention` (once, on the first settings read; edit never touches it).

## Pieces that did not fit
- Input type=number emits `null` while empty; the generated payload types say `number | undefined`, so the form keeps `number | null` and the create body drops empties (`createPayload`).
- Validate-tag refusals carry the tag as reason (`"lte"`, `"required"`); native `min`/`max`/`required` catch them first, the server sentence only shows for domain errors (staging, deadline).

## Gate friction
- none after the fixes above.

## Time sinks
- Working out the update semantics (a type block replaces the stored block, `""` keeps, numbers cannot be cleared) before the shared form could serve both pages.

## Suggested improvements (for grooming)
- block: a CreateForm counterpart of DetailForm (errors, refusal Banner, focus the first invalid field, prepared Idempotency-Key) so create pages stop re-writing it.
