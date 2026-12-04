# Combos Groups & Compact Ordering Implementation Plan

> **For agentic workers:** Execute task-by-task using TDD where applicable.

**Goal:** Implement `/dashboard/combos` custom group overview, `/dashboard/combos/:slug` detail view, group/combo reordering, and compact `ComboCard` mode.

**Architecture:** Persist group definitions and ordering in `settings.comboGroups` (and `settings.comboUngroupedOrder`) via `PATCH /api/settings` with backend normalization; wire `/dashboard/combos/:slug` routing alongside `/dashboard/providers/:id`; split frontend state/partitioning into pure tested helpers (`groups.ts`) and focused Svelte 5 components.

**Tech Stack:** Go (`internal/db`, `internal/handlers/dashboard`), TypeScript + Svelte 5 + Tailwind CSS + Lucide (`web/src/`), `bun test`, `go test`.

**Spec:** `docs/superpowers/specs/2026-12-04-combos-groups-design.md`

---

### Task 1: Backend `comboGroups` & `comboUngroupedOrder` settings support
- **Files:** `internal/db/settings.go`, `internal/db/settings_parse.go`, `internal/db/settings_parse_maps.go`, `internal/handlers/dashboard/settings_combo_groups.go`, `internal/handlers/dashboard/settings.go`, `internal/db/settings_test.go`, `internal/handlers/dashboard/settings_combo_groups_test.go`
- Add `ComboGroup` struct + `ComboGroups` / `ComboUngroupedOrder` on `SettingsData` with `cloneSettings` support and `applyComboGroups` parser.
- Add `applyComboGroupsUpdate` normalizer on `PATCH /api/settings` (validates/sanitizes slugs, drops reserved slugs `all`/`ungrouped`/`new`, deduplicates slugs & combo memberships across groups, deduplicates `comboUngroupedOrder`).
- Verify with `go test ./internal/db ./internal/handlers/dashboard`.

### Task 2: Frontend types, router `/dashboard/combos/:slug`, and pure group helpers
- **Files:** `web/src/api/types.ts`, `web/src/lib/router.ts`, `web/src/lib/router.test.ts` (or existing router test), `web/src/components/combos/groups.ts`, `web/src/components/combos/groups.test.ts`
- Add `ComboGroup`, `comboGroups`, `comboUngroupedOrder` to `Settings`.
- Add `parseComboGroupSlug` and `comboGroupPath` to `router.ts` and test URL parsing/building.
- Build and test `groups.ts` helpers: `slugifyGroupName`, `buildComboGroupSummaries`, `moveGroup`, `moveComboInView`, `assignCombosToGroup`, `renameComboInGroups`.

### Task 3: TopBar, App.svelte routing, and Combos UI components
- **Files:** `web/src/App.svelte`, `web/src/components/TopBar.svelte`, `web/src/components/combos/ComboGroupModal.svelte`, `web/src/components/combos/ComboGroupsOverview.svelte`, `web/src/components/combos/ComboCard.svelte`, `web/src/components/combos/ComboActionsMenu.svelte`, `web/src/components/combos/CreateComboModal.svelte`, `web/src/components/combos/CombosView.svelte`
- Wire `selectedComboGroupSlug` in `App.svelte` and breadcrumb in `TopBar.svelte`.
- Add `compact`, `onToggleExpand`, `onMoveUp`, `onMoveDown`, `onMoveToGroup`, and drag-and-drop support to `ComboCard.svelte` + `ComboActionsMenu.svelte`.
- Add group selector to `CreateComboModal.svelte`.
- Build `ComboGroupsOverview.svelte` + `ComboGroupModal.svelte` and integrate with `CombosView.svelte`.

### Task 4: Verification & binary/service update
- Run `bun run check:svelte`, `bun run lint`, `bun test src/`, `bun run build`, `go test ./internal/db/... ./internal/handlers/dashboard/...`, and rebuild/restart `9router.service` if requested or ready.
