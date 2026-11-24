---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo (ui/)
outcome: done
duration: about 2 h for the four pages (hosts.list, hosts.detail, hosts.create, hosts.edit), live checks included
groomed: no
---

## Task
WP8 lane a: the four repository host pages against the live controller (KIND, own namespace), DetailPage recipe for detail, create and edit, the approved ListPage exception for the list.

## What went wrong on first try
- `const fields = reactive(empty())` in HostCreate.vue -> vue-tsc 3: "Property 'value' does not exist on type '{ name: string; ... }'" on some `v-model="fields.x"` lines only (the generated code reads `draft.value.x`; which lines failed changed when an unrelated computed named `type` was renamed) -> `const draft = ref(empty())` (template unwraps it) type-checks clean.
- The first stale-state screenshot showed no stale Banner: the controller drains 5 s after SIGTERM before it closes the sockets -> wait about 9 s after the kill.
- Empty list showed two primary "Add host" buttons (header and EmptyState) -> the EmptyState's button is secondary (DESIGN.md rule 4).

## Instructions that were wrong or missing
- patterns/building-a-form.md#Create a record: says a create form is a Dialog; cryo keeps its `/hosts/add` route, so the create form is a page (Card, Fields, ActionBar, local state, `prepareCall` for the retry key, `useLeaveGuard`). No card shows a create page. (fixed now: no)
- pages/DetailPage/DetailPage.md: assumes inline edit on the detail page; with separate detail and edit routes the detail page is read-only (key/value `dl` in a Card) and the edit page is DetailForm alone. (fixed now: no)
- The v1.0.0 plan's 2.6 table says "Select (host type)" for the host forms; `CreateHostPayload` has no type (the server infers it from the base URL scheme), so a type control could disagree with the URL. Built without it: the form infers the type like `model.InferBackendType`, shows it as a Badge and shows the S3 fields only for `s3:`. (fixed now: no, reported to the lead)

## Questions I had to ask the human
- none.

## Pieces that did not fit
- DetailForm: no prop for a second section heading; the S3 credentials group is an `h3` plus a muted line inside the slot (same markup copied into HostCreate for the sibling look).
- Table inside a `flush` Card at phone width: the rows turn into bordered cards inside the card (cards in a card). Left for the design pass.
- Dialog: no way to swap the description for rich content; the blocked-delete list goes into the default slot with `description` unset.

## Gate friction
- vue-tsc see above; ui-lint clean, contrast 72/72, `bun test` 5 pass (2 new in `pages/hosts/host.test.ts`), build clean, `just check` green (golangci-lint 0 issues, 272 Go tests).

## Time sinks
- The vue-tsc `reactive` quirk (about 20 min, ended by dumping the generated code with `@vue/language-core`).

## Suggested improvements (for grooming)
- building-a-form: add "Create on its own route" (page form, prepareCall, leave guard, navigate to the new record).
- DetailPage card: a variant for "detail read-only, edit on its own route".
- Find the vue-tsc trigger for `reactive()` objects read as maybe-refs in templates (vue-tsc 3.3.x) and note it in the Vue pitfalls knowledge.
