---
date: 25.11.2026
workbook: build-page
project: go-cryo/cryo
outcome: done
duration: 10 min
groomed: no
---

## Task
errors.notFound for the catch-all route: Page, PageHeader and an EmptyState that names the address and leads to the overview.

## What went wrong on first try
- PageHeader title and EmptyState title both "Page not found" -> the EmptyState names the path instead.

## Instructions that were wrong or missing
- workbooks/build-page/stages/01-recipe: no recipe covers an error page; written as a DESIGN.md exception (plan mapping table: recipe none) (fixed now: no).

## Questions I had to ask the human
- None.

## Pieces that did not fit
- None.

## Gate friction
- None.

## Time sinks
- None.

## Suggested improvements (for grooming)
- govengers/ui: a tiny NotFound recipe (Page + EmptyState + home link) so every project stops writing an exception for it.
