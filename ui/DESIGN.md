# Design contract

The one look of Cryo's UI. Every page is built against this file; `ui-lint` enforces the
mechanical part. Changing it is a decision, recorded below with a date.

## Direction

- Product: Cryo, a Kubernetes backup controller; operators manage repository hosts, restic
  repositories and scheduled PostgreSQL, S3 and PVC backups, and browse snapshots.
- Tone: a quiet control panel: the state of every backup at a glance, nothing decorative.
- Three adjectives: calm, dense, precise.
- The user must never feel: unsure whether a backup ran, whether a change saved, or what a
  button will delete.
- Context: operators at a desktop browser, now and then a phone during an incident; day and night.
- Brand: the frozen gopher logo (`public/icon.png`) next to the name; its ice blues are the accent
  (decision 3); no brand fonts.

Direction (brief taken from the v1.0.0 plan, not asked again):

1. Tables are the main surface at comfortable density; lists hold tens of items and are grouped
   by namespace and type rather than paged (Miller's Law, chunking).
2. State is a `Badge` with a word next to the item's name (succeeded, failed, running,
   suspended), never colour alone; a failed run is the one thing that stands out (Von Restorff).
3. The accent marks the one primary action per page and the current navigation item, nothing
   else (Hick's Law).
4. Destructive actions sit behind a confirm `Dialog` that names the object and what depends on it;
   the Dialog's confirm is the `danger` button, the header button that opens it is a secondary
   one (decision 4), so a red fill appears only where the deletion happens (Tesler's Law: the
   product carries the safety, not the operator).
5. Slow work (`restic check`, snapshot listing, browsing a snapshot) starts only on request and
   answers in place: a skeleton after the loading delay, then the result (Doherty Threshold).
6. Navigation keeps the order operators know: Home, Hosts, Repositories, Backup Jobs, Settings
   at the bottom (Jakob's Law, serial position effect).
7. Copy names Kubernetes objects as Kubernetes does (namespace/name, PVC, VolumeSnapshot) and
   never a specific cluster, cloud or registry (mental model).

Why (laws cited): millers-law, chunking, von-restorff-effect, hicks-law, teslers-law,
doherty-threshold, jakobs-law, serial-position-effect, mental-model (`docs/ui/knowledge/laws-of-ux/`).

## Preset and tokens

- Preset: `ice`, copied from govengers/ui `slate` @ 9fe8ba1, file `src/ui/presets/ice.css`: slate's
  dark-first technical tool with the accent taken from the logo (deep ice `#0d69a5` by day, bright
  ice `#4db3dc` by night, the soft pair the logo's frost and navy) and steel neutrals in the
  logo's hue instead of slate's violet tint; the light theme is its faithful inverse.
- Themes: light and dark, following the system (`useTheme`, set on the settings page); the
  top bar is black in both.
- Density: comfortable.
- Token overrides (in the preset file, tokens only): surfaces, ink, lines, accent and its soft
  pair, focus, danger, the soft state grounds (deep and quiet at night), radii (card 12px) and the three shadows (a faint lift in light, deeper at
  night). Contrast: every pair of `scripts/contrast.ts` passes in both themes (decision 3).
- Fonts: system stack (`--ui-font-sans`); self-hosted font: none.
- Language: English only; a page's `messages.ts` carries `en` alone.

## Page recipes in use

| Recipe | Pages |
|--------|-------|
| ListPage | none (see the exceptions) |
| DetailPage | hosts.detail, hosts.create, hosts.edit, repositories.detail, repositories.create, repositories.edit, backupjobs.detail, backupjobs.create, backupjobs.edit |
| SettingsPage | settings.general |
| LoginPage | auth.login, auth.loggedOut |
| Dashboard | home.dashboard |

## Rules

1. A new page picks a recipe above or gets an exception below before it is built.
2. No component outside `src/ui/`. Need one: `ui-copy` from govengers/ui first; otherwise write
   it in `src/ui/<Name>/` in the same style and add it to `src/ui/INDEX.md`.
3. No colour, length or font that is not a token. Hover styles sit inside
   `@media (hover: hover)`; heights use `dvh`, never `vh`. `just ui-lint` runs in CI.
4. One primary action per page, in the `PageHeader`. `danger` only for destructive actions.
5. Every page root carries `data-page`, every mutating button `data-action`, every field `name`.
6. Agent drive mode: submits of none may run unattended; everything else pauses on the submit.

## Exceptions

| Page | Closest recipe | Why | Date |
|------|----------------|-----|------|
| hosts.list | ListPage | ListPage and SearchTable need a SQL-backed livewire `Resource` (server filter, sort, paging); hosts are a typed live list of Kubernetes Secrets. Built from `Page`, `PageHeader`, `Input` (client search), `Table` (client sort), `Badge`, `EmptyState`, `Banner`. Approved by the owner. | 24.11.2026 |
| repositories.list | ListPage | as hosts.list (repository Secrets). Approved by the owner. | 24.11.2026 |
| backupjobs.list | ListPage | as hosts.list (backup job ConfigMaps with last and next run). Approved by the owner. | 24.11.2026 |
| repositories.snapshot | none (file browser) | no recipe browses a tree; built from `Page`, `PageHeader` with the path as breadcrumb, `Table` (folder or file icon, sizes and dates through `format`), `Skeleton`, `EmptyState`; client-side search and sort. Approved by the owner. | 24.11.2026 |
| errors.notFound | none | the catch-all route has no recipe; built from `Page`, `PageHeader` and an `EmptyState` that names the address and links to the overview. Listed with recipe "none" in the v1.0.0 plan's page mapping; not among the four the owner approved on 24.11.2026, so it awaits the owner's yes. | 25.11.2026 |

## Local changes to copied pieces

| Piece | Change | Why |
|-------|--------|-----|
| LoginForm, LoginPage | `layout="providers"`: the provider buttons alone, no password form | the server can mount OIDC without the password login |
| LoginPage | no forgot-password and no imprint link; footer shows the version only | cryo has neither page |
| Icon | `archive`, `database`, `hard-drive`, `server` added (Lucide) | backup jobs, repositories, PVCs, hosts; reported upstream as collection candidates |
| Dashboard (home.dashboard) | no greeting, no JobProgress card and no billing card; the four tiles and the table read the one live list of backup jobs and are counted in the browser (`overview.ts`); the three counts share a row and the next run takes a wider column (a row of its own below 64rem); the table is a flush Card with a frameless Table, and with no job the card shows the EmptyState instead of a table head | a typed livewire list has no filter or `total` per figure; cryo's runs have no progress; four tiles stacked one per row filled a phone screen with four numbers |
| AppShell | the More sheet draws its item list and the divider above the footer only when items overflow | with four items and a nav footer the sheet showed an empty list and two dividers; upstream candidate |
| Table | phone layout: the first column leads the row card as its title, without its column label; a `frameless` Table (inside a Card) lists its rows divided by lines at the card's inset instead of as cards, and on wider screens its outer columns line up with the card's title | the name already says what it is; cards inside a card; columns half an inset off the title; upstream candidate |
| Table | a row that holds a link is not a tab stop of its own (the link is); the row stays a pointer target | two tab stops per row on every list; upstream candidate |
| LiveForm | a refusal of a nested field (`psql.stagingVolume`) counts as explained by its top-level field: it shows at the Field only, not also in DetailForm's Banner, and clears when that value changes (`fieldPath.ts`) | the same refusal showed twice; upstream candidate |
| base | link underlines recede to 45 % of the link colour at rest and take its full colour on hover; `::selection` uses the accent's soft pair | the underline stays the link's cue next to body text without striping every table; the browser's selection blue clashed with the ice accent |
| DetailForm | `readonly` prop: the slot's `disabled` and the Save button are disabled and submit does nothing | a backup job whose ConfigMap YAML does not parse can be shown but not saved (the server answers 409); upstream candidate |
| SettingsPage (settings.general) | no tabs, profile, notifications or danger zone: one form for the backup job defaults and an Appearance card with the theme | the settings are four values of one record; two forms stacked two sticky save bars |

## Decisions

| # | Date | What changed | Why |
|---|------|--------------|-----|
| 1 | 25.11.2026 | created by start-project (full mode), preset slate | v1.0.0 migration off Quasar; slate is the plan's default for a cool technical tool |
| 2 | 25.11.2026 | sidebar without captions, Settings, user, sign-out and version in the nav footer | owner decision: the old layout stays, `NavItem` has no caption |
| 3 | 25.11.2026 | preset `ice` replaces `slate` (WP9 design pass): accent from the logo's ice blues, steel neutrals, card radius 12px, lighter resting shadow in the light theme, deep quiet success/danger/warning grounds at night | slate's lavender accent read as a generic default and clashed with the ice-blue logo; a hairline plus a strong shadow drew every card twice; at night a column of succeeded runs read as a row of green blocks. The accent still marks only the primary action, the current nav item, links, focus and a running run |
| 4 | 25.11.2026 | the Delete button in a detail page's header is `secondary` and comes first, away from the primary action; the confirm Dialog keeps the `danger` button and names the object ("Delete host") | two saturated fills (Delete, Run now) competed in one header and outshouted a failed run, the one thing that should stand out (direction 2, Von Restorff); the danger fill now marks the moment of deletion |
