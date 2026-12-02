---
date: 25.11.2026
workbook: start-project
project: go-cryo/cryo (ui/)
outcome: done
duration: about 2 h (incl. design-direction and two copy-piece runs)
groomed: no
---

## Task
Replace the Quasar UI with govengers/ui @ 9fe8ba1 (full mode, preset slate): shell, login, placeholders per route, the pieces the page lanes need.

## What went wrong on first try
- `LoginRoute.vue` without `loginRoute` -> signing out threw "No match for {name: 'auth.login'}" (LoginPage's default) because cryo keeps its route name `login` -> pass `:login-route="{ name: 'login' }"`. Only the screenshot run's console showed it.
- `bun test` in `ui/` picked up the Playwright spec under `tests/e2e` and failed -> `bunfig.toml` `[test] root = "src"`.

## Instructions that were wrong or missing
- start-project 02 step 2 / 05 step 3: `scripts/contrast.ts` reads `ui/` and `pages/` next to the script's parent; in a project they are `src/ui`, `src/pages` -> the copy sets `root` to `../src` (one line). (fixed now: no, upstream candidate)
- start-project 02: the starter router names `auth.login`/`auth.loggedOut` are also LoginPage's `loginRoute` default; a project with its own route names must pass `loginRoute`. Not on the LoginPage card's "When copying". (fixed now: no)
- copy-piece 02: the header rule `//` for `.css` yields invalid CSS; used `/* */` (known, plan risk 16).

## Questions I had to ask the human
- none; the brief, preset (slate) and the four exceptions came from the v1.0.0 plan and the owner decisions of 24.11.2026.

## Pieces that did not fit
- LoginForm/LoginPage: no way to show the providers without the password form (server with OIDC only) -> local `layout="providers"`.
- LoginPage: forgot-password and imprint links are hard-coded; cryo has neither -> removed in the copy.
- AppShell: with four nav items and a `navFooter` the More sheet shows an empty list above the footer (a gap and two dividers).
- AppShell `NavItem` has no caption; the owner dropped the old captions.
- Icon: no `server`, `database`, `hard-drive`, `archive` -> added from Lucide.

## Gate friction
- none for vue-tsc, ui-lint (clean), contrast (72/72); `bun test` see above.
- The Go side (WP6b) was not ready: the shell and login were verified against mocked `/auth/*` routes (Playwright `context.route`) on `vite preview`.

## Time sinks
- Splitting the work into commits that each type-check (shell before login needed an intermediate LoginRoute).

## Suggested improvements (for grooming)
- script: `contrast.ts` takes the root as an argument (`bun scripts/contrast.ts src`).
- card LoginPage: "When copying" names `loginRoute` for projects with other route names; footer links as props.
- card LoginForm: a providers-only layout.
- card AppShell: the empty More list when `nav` has at most four items and a `navFooter`.
- maintain-collection: icons `server`, `database`, `hard-drive`, `archive`.
