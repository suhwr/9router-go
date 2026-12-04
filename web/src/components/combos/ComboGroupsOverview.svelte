<script lang="ts">
  import {
    ArrowDown,
    ArrowRight,
    ArrowUp,
    Folder,
    FolderPlus,
    GripVertical,
    Layers,
    Pencil,
    Search,
    Trash2,
    X,
  } from 'lucide-svelte'
  import type { Combo, ComboGroup } from '../../api/client'
  import { comboGroupPath } from '../../lib/router'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import {
    ALL_COMBOS_GROUP_SLUG,
    UNGROUPED_GROUP_SLUG,
    type ComboGroupBucket,
  } from './groups'
  import { effectiveComboStrategy, getComboModels, type ComboStrategyInfo } from './types'

  interface Props {
    customGroups: ComboGroupBucket[]
    ungroupedBucket: ComboGroupBucket
    allBucket: ComboGroupBucket
    comboStrategies: Record<string, ComboStrategyInfo>
    globalComboStrategy: string
    searchQuery: string
    isReconciling?: boolean
    reconcileNote?: string
    onSearchChange: (q: string) => void
    onSelectGroup: (slug: string) => void
    onCreateGroup: () => void
    onEditGroup: (group: ComboGroup) => void
    onDeleteGroup: (group: ComboGroup) => void
    onMoveGroup: (slug: string, delta: -1 | 1) => void
    onDropGroup: (fromSlug: string, toSlug: string) => void
    onCreateCombo: () => void
    onReconcile: () => void
  }

  let {
    customGroups,
    ungroupedBucket,
    allBucket,
    comboStrategies,
    globalComboStrategy,
    searchQuery,
    isReconciling = false,
    reconcileNote = '',
    onSearchChange,
    onSelectGroup,
    onCreateGroup,
    onEditGroup,
    onDeleteGroup,
    onMoveGroup,
    onDropGroup,
    onCreateCombo,
    onReconcile,
  }: Props = $props()

  let draggedSlug = $state<string | null>(null)
  let dragOverSlug = $state<string | null>(null)

  function handleCardLinkClick(e: MouseEvent, slug: string) {
    if (e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    e.preventDefault()
    onSelectGroup(slug)
  }

  function strategyShort(combo: Combo): string {
    return effectiveComboStrategy(
      comboStrategies[combo.name]?.fallbackStrategy || combo.strategy,
      globalComboStrategy
    )
  }

  function handleDragStart(e: DragEvent, slug: string) {
    draggedSlug = slug
    if (e.dataTransfer) {
      e.dataTransfer.effectAllowed = 'move'
      e.dataTransfer.setData('text/plain', slug)
    }
  }

  function handleDragOver(e: DragEvent, slug: string) {
    if (!draggedSlug || draggedSlug === slug) return
    e.preventDefault()
    if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
    dragOverSlug = slug
  }

  function handleDrop(e: DragEvent, targetSlug: string) {
    e.preventDefault()
    const fromSlug = draggedSlug || e.dataTransfer?.getData('text/plain') || ''
    draggedSlug = null
    dragOverSlug = null
    if (fromSlug && fromSlug !== targetSlug) {
      onDropGroup(fromSlug, targetSlug)
    }
  }

  function handleDragEnd() {
    draggedSlug = null
    dragOverSlug = null
  }
</script>

<div class="flex flex-col gap-3.5 min-w-0">
  <!-- Mobile-friendly search + quick actions bar -->
  <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
    <div class="relative w-full sm:max-w-sm">
      <Search class="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-text-muted" />
      <input
        type="text"
        value={searchQuery}
        oninput={(e) => onSearchChange((e.currentTarget as HTMLInputElement).value)}
        placeholder="Search combos or models across groups…"
        aria-label="Search combos"
        class="h-10 sm:h-9 w-full rounded-lg border border-border bg-surface-2 pl-8.5 pr-9 text-xs text-text-main transition-colors placeholder:text-text-muted focus:border-brand-500 focus:outline-none"
      />
      {#if searchQuery}
        <button
          type="button"
          onclick={() => onSearchChange('')}
          aria-label="Clear search"
          class="absolute right-1.5 top-1/2 -translate-y-1/2 inline-flex h-7 w-7 items-center justify-center rounded text-text-muted hover:text-text-main transition-colors cursor-pointer"
        >
          <X class="h-3.5 w-3.5" />
        </button>
      {/if}
    </div>

    <div class="grid grid-cols-2 sm:flex sm:flex-wrap items-center gap-2 shrink-0">
      <Button variant="outline" size="sm" onclick={onCreateGroup} class="w-full sm:w-auto justify-center">
        <FolderPlus class="w-3.5 h-3.5 mr-1.5" />
        New Group
      </Button>
      <Button icon="add" size="sm" onclick={onCreateCombo} class="w-full sm:w-auto justify-center">
        Create Combo
      </Button>
      <Button
        onclick={onReconcile}
        variant="ghost"
        size="sm"
        loading={isReconciling}
        class="col-span-2 sm:col-span-1 justify-center"
      >
        Reconcile rules
      </Button>
      {#if reconcileNote}
        <span class="col-span-2 sm:col-span-1 text-[11px] text-text-muted text-center sm:text-left">{reconcileNote}</span>
      {/if}
    </div>
  </div>

  <!-- Group Cards Grid (shown when no global search is active) -->
  {#if !searchQuery.trim()}
    <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-3">
      {#each customGroups as bucket, idx (bucket.slug)}
        {@const preview = bucket.combos.slice(0, 3)}
        {@const groupObj: ComboGroup = {
          slug: bucket.slug,
          name: bucket.name,
          description: bucket.description,
          comboNames: bucket.combos.map((c) => c.name),
        }}
        <div
          class="group flex flex-col rounded-xl border border-border bg-surface transition-all hover:border-brand-500/45 shadow-[var(--shadow-soft)] {draggedSlug === bucket.slug ? 'opacity-50' : dragOverSlug === bucket.slug ? 'ring-2 ring-brand-500 border-brand-500' : ''}"
          draggable={customGroups.length > 1}
          ondragstart={(e) => handleDragStart(e, bucket.slug)}
          ondragover={(e) => handleDragOver(e, bucket.slug)}
          ondrop={(e) => handleDrop(e, bucket.slug)}
          ondragend={handleDragEnd}
          role="listitem"
        >
          <!-- Top action/order bar (separate from clickable card link for clean mobile taps & a11y) -->
          <div class="flex items-center justify-between gap-2 border-b border-border-subtle/70 px-3 py-2">
            <div class="flex items-center gap-1.5 min-w-0">
              {#if customGroups.length > 1}
                <span class="hidden sm:inline-flex text-text-muted cursor-grab active:cursor-grabbing" title="Drag to reorder group">
                  <GripVertical class="w-3.5 h-3.5" />
                </span>
              {/if}
              <span class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-brand-500/10 text-brand-500">
                <Folder class="w-3.5 h-3.5" />
              </span>
              <span class="truncate font-mono text-[11px] text-text-muted">/{bucket.slug}</span>
            </div>

            <div class="flex items-center gap-1 shrink-0">
              {#if customGroups.length > 1}
                <button
                  type="button"
                  disabled={idx === 0}
                  onclick={() => onMoveGroup(bucket.slug, -1)}
                  aria-label="Move {bucket.name} up"
                  title="Move group up"
                  class="inline-flex h-8 w-8 sm:h-7 sm:w-7 items-center justify-center rounded-md border border-border/60 bg-surface-2 text-text-muted hover:text-text-main hover:bg-surface-3 disabled:opacity-30 disabled:cursor-not-allowed cursor-pointer"
                >
                  <ArrowUp class="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  disabled={idx === customGroups.length - 1}
                  onclick={() => onMoveGroup(bucket.slug, 1)}
                  aria-label="Move {bucket.name} down"
                  title="Move group down"
                  class="inline-flex h-8 w-8 sm:h-7 sm:w-7 items-center justify-center rounded-md border border-border/60 bg-surface-2 text-text-muted hover:text-text-main hover:bg-surface-3 disabled:opacity-30 disabled:cursor-not-allowed cursor-pointer"
                >
                  <ArrowDown class="w-3.5 h-3.5" />
                </button>
              {/if}
              <button
                type="button"
                onclick={() => onEditGroup(groupObj)}
                aria-label="Edit {bucket.name}"
                title="Edit group"
                class="inline-flex h-8 w-8 sm:h-7 sm:w-7 items-center justify-center rounded-md text-text-muted hover:text-text-main hover:bg-surface-2 cursor-pointer"
              >
                <Pencil class="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onclick={() => onDeleteGroup(groupObj)}
                aria-label="Delete {bucket.name}"
                title="Delete group"
                class="inline-flex h-8 w-8 sm:h-7 sm:w-7 items-center justify-center rounded-md text-text-muted hover:text-red-500 hover:bg-red-500/10 cursor-pointer"
              >
                <Trash2 class="w-3.5 h-3.5" />
              </button>
            </div>
          </div>

          <!-- Clickable link body -->
          <a
            href={comboGroupPath(bucket.slug)}
            onclick={(e) => handleCardLinkClick(e, bucket.slug)}
            class="flex flex-1 flex-col justify-between gap-2.5 p-3.5 text-left transition-colors hover:bg-surface-2/40 rounded-b-xl focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
          >
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0">
                <h3 class="truncate text-sm font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                  {bucket.name}
                </h3>
                {#if bucket.description}
                  <p class="mt-0.5 line-clamp-1 text-xs text-text-muted">{bucket.description}</p>
                {/if}
              </div>
              <span class="inline-flex shrink-0 items-center rounded-full bg-brand-500/10 px-2 py-0.5 text-xs font-semibold tabular-nums text-brand-600 dark:text-brand-400">
                {bucket.combos.length}
              </span>
            </div>

            {#if preview.length === 0}
              <p class="text-xs text-text-muted italic py-1">Empty group — tap to add combos</p>
            {:else}
              <div class="flex flex-col gap-1">
                {#each preview as combo (combo.id)}
                  <div class="flex items-center justify-between gap-2 rounded-md bg-surface-2/70 px-2 py-1 text-xs">
                    <code class="truncate font-mono text-[11px] font-medium text-text-main">{combo.name}</code>
                    <span class="shrink-0 text-[10px] text-text-muted">
                      {getComboModels(combo).length}m · {strategyShort(combo)}
                    </span>
                  </div>
                {/each}
                {#if bucket.combos.length > 3}
                  <span class="text-[11px] font-medium text-brand-500 pl-1">
                    +{bucket.combos.length - 3} more combos
                  </span>
                {/if}
              </div>
            {/if}

            <div class="flex items-center justify-end gap-1 text-[11px] font-medium text-text-muted group-hover:text-brand-500 pt-0.5">
              <span>Open group</span>
              <ArrowRight class="w-3 h-3" />
            </div>
          </a>
        </div>
      {/each}

      <!-- System Bucket: Ungrouped -->
      {#if ungroupedBucket.combos.length > 0 || customGroups.length === 0}
        {@const preview = ungroupedBucket.combos.slice(0, 3)}
        <a
          href={comboGroupPath(UNGROUPED_GROUP_SLUG)}
          onclick={(e) => handleCardLinkClick(e, UNGROUPED_GROUP_SLUG)}
          class="group flex flex-col justify-between gap-2.5 rounded-xl border border-dashed border-border bg-surface/60 p-3.5 text-left transition-all hover:border-brand-500/45 hover:bg-surface shadow-[var(--shadow-soft)] focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
        >
          <div class="flex items-start justify-between gap-2">
            <div class="flex items-center gap-2 min-w-0">
              <span class="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-surface-2 text-text-muted">
                <Layers class="w-3.5 h-3.5" />
              </span>
              <div class="min-w-0">
                <h3 class="truncate text-sm font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                  {ungroupedBucket.name}
                </h3>
                <p class="truncate text-[11px] text-text-muted">Not assigned to a custom group</p>
              </div>
            </div>
            <span class="inline-flex shrink-0 items-center rounded-full bg-surface-2 px-2 py-0.5 text-xs font-semibold tabular-nums text-text-main">
              {ungroupedBucket.combos.length}
            </span>
          </div>

          {#if preview.length === 0}
            <p class="text-xs text-text-muted italic py-1">No combos yet</p>
          {:else}
            <div class="flex flex-col gap-1">
              {#each preview as combo (combo.id)}
                <div class="flex items-center justify-between gap-2 rounded-md bg-surface-2/70 px-2 py-1 text-xs">
                  <code class="truncate font-mono text-[11px] font-medium text-text-main">{combo.name}</code>
                  <span class="shrink-0 text-[10px] text-text-muted">
                    {getComboModels(combo).length}m · {strategyShort(combo)}
                  </span>
                </div>
              {/each}
              {#if ungroupedBucket.combos.length > 3}
                <span class="text-[11px] font-medium text-brand-500 pl-1">
                  +{ungroupedBucket.combos.length - 3} more combos
                </span>
              {/if}
            </div>
          {/if}

          <div class="flex items-center justify-end gap-1 text-[11px] font-medium text-text-muted group-hover:text-brand-500 pt-0.5">
            <span>Manage ungrouped</span>
            <ArrowRight class="w-3 h-3" />
          </div>
        </a>
      {/if}

      <!-- System Bucket: All Combos -->
      {#if allBucket.combos.length > 0}
        <a
          href={comboGroupPath(ALL_COMBOS_GROUP_SLUG)}
          onclick={(e) => handleCardLinkClick(e, ALL_COMBOS_GROUP_SLUG)}
          class="group flex flex-col justify-between gap-2.5 rounded-xl border border-border/70 bg-surface-1/60 p-3.5 text-left transition-all hover:border-brand-500/45 hover:bg-surface focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
        >
          <div class="flex items-start justify-between gap-2">
            <div class="flex items-center gap-2 min-w-0">
              <span class="inline-flex h-7 w-7 shrink-0 items-center justify-center rounded-md bg-surface-2 text-brand-500">
                <Layers class="w-3.5 h-3.5" />
              </span>
              <div class="min-w-0">
                <h3 class="truncate text-sm font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                  {allBucket.name}
                </h3>
                <p class="truncate text-[11px] text-text-muted">Browse every combo in one list</p>
              </div>
            </div>
            <span class="inline-flex shrink-0 items-center rounded-full bg-surface-2 px-2 py-0.5 text-xs font-semibold tabular-nums text-text-main">
              {allBucket.combos.length}
            </span>
          </div>

          <p class="text-xs text-text-muted leading-relaxed">
            {customGroups.length} custom group{customGroups.length === 1 ? '' : 's'} · {ungroupedBucket.combos.length} ungrouped
          </p>

          <div class="flex items-center justify-end gap-1 text-[11px] font-medium text-text-muted group-hover:text-brand-500 pt-0.5">
            <span>View all combos</span>
            <ArrowRight class="w-3 h-3" />
          </div>
        </a>
      {/if}
    </div>

    {#if allBucket.combos.length === 0 && customGroups.length === 0}
      <Card>
        <div class="text-center py-10">
          <div class="inline-flex items-center justify-center w-14 h-14 rounded-full bg-brand-500/10 text-brand-500 mb-3">
            <Layers class="w-7 h-7" />
          </div>
          <p class="text-text-main font-medium mb-1">No combos or groups yet</p>
          <p class="text-xs text-text-muted mb-4">Create a group to organize your combos, or add your first combo directly.</p>
          <div class="flex flex-col sm:flex-row items-center justify-center gap-2">
            <Button variant="outline" onclick={onCreateGroup} class="w-full sm:w-auto">
              <FolderPlus class="w-3.5 h-3.5 mr-1.5" />
              New Group
            </Button>
            <Button icon="add" onclick={onCreateCombo} class="w-full sm:w-auto">
              Create Combo
            </Button>
          </div>
        </div>
      </Card>
    {/if}
  {/if}
</div>
