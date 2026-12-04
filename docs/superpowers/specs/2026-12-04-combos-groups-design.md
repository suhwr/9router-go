# Combos Groups & Compact Ordering Design

**Goal:** Replace the single long vertical list on `/dashboard/combos` with a two-level custom group workflow (`/dashboard/combos` overview grid → `/dashboard/combos/:slug` group detail), complete with group/combo reordering and a compact row mode.

## Approaches Considered

1. **Custom Groups stored in `settings.comboGroups` (Chosen)**
   - Groups (`{ slug, name, description?, comboNames[] }`) are stored in `settings` via `GET/PATCH /api/settings`, matching `comboStrategies`.
   - Zero SQLite schema changes to `combos` and full upstream DB compatibility; combo API model names remain untouched.
2. **Auto-grouping by name prefix or strategy**
   - Zero config, but forces operators to rename API-facing combo slugs or accept rigid strategy buckets.

## Architecture

- **Backend (`internal/db`, `internal/handlers/dashboard`)**
  - Add `ComboGroup` and `ComboGroups []ComboGroup` (+ `ComboUngroupedOrder []string`) to `SettingsData` in `internal/db/settings.go`, parsed in `settings_parse_maps.go`.
  - Normalize `comboGroups` and `comboUngroupedOrder` in `internal/handlers/dashboard/settings_combo_groups.go` on `PATCH /api/settings`: valid unique non-reserved slugs (`all`, `ungrouped`, `new`), non-empty names, and each combo assigned to at most one group.
- **Frontend Routing (`web/src/lib/router.ts`, `web/src/App.svelte`, `web/src/components/TopBar.svelte`)**
  - Support `/dashboard/combos/:slug` (and `/combos/:slug`) via `parseComboGroupSlug` and `comboGroupPath`, mirroring `/dashboard/providers/:id`.
  - Show breadcrumb `Combos / <Group Name>` in `TopBar` when inside a group.
- **Frontend Combos UI (`web/src/components/combos/`)**
  - `/dashboard/combos`: Global search bar (cross-group live filter when non-empty) + responsive group cards grid (`ComboGroupsOverview.svelte`) with group reordering (`↑`/`↓` + drag-and-drop), create/edit/delete group, `Ungrouped` fallback bucket, and `All Combos` quick entry, plus `CapacityAdapterSection`.
  - `/dashboard/combos/:slug`: Group detail header (`← All Groups`, `Compact` / `Detailed` toggle, `+ Create Combo` pre-assigned to active group), bulk bar with `Move to group…`, and `ComboCard.svelte` supporting `compact` row mode + per-card expand + `↑`/`↓`/drag-and-drop combo reordering.
