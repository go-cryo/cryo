---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo
outcome: done
duration: 50 min
groomed: no
---

## Task
settings.general from the SettingsPage recipe: the backup job defaults (staging storage class, default retention, run history TTL, run deadline) and the theme.

## What went wrong on first try
- Two `DetailForm`s over `live.settings` (defaults and worker Jobs) -> two sticky ActionBars stacked on the phone, and once (not reproduced in four later runs) the first form showed "Could not load this record" while the second loaded -> one form for all four settings.
- Retention as a nested object in `useLiveForm` -> key order and zero handling made an unchanged policy look touched -> `normalizeRetention` (fixed key order, no zeros) in `pick` and on every edit.

## Instructions that were wrong or missing
- pages/SettingsPage/SettingsPage.md#Gotchas: "Two useLiveForms over one record are fine" holds for the data, not for the layout: each DetailForm brings its own sticky ActionBar (fixed now: no).

## Questions I had to ask the human
- None.

## Pieces that did not fit
- Input type=number emits `null` when empty; a nested numeric field needs a manual `:model-value`/`@update:model-value` pair.
- Server field errors from `validate` tags arrive as the tag name (`gte`), shown as is under the field.

## Gate friction
- None.

## Time sinks
- The intermittent load error of the first of two forms over the same object read; not reproduced after the merge into one form.

## Suggested improvements (for grooming)
- card DetailForm: an option to render the ActionBar non-sticky, or a note that two DetailForms on one page stack their bars.
- livewire: human sentences for validate-tag refusals (`gte` -> "must be 0 or more").
