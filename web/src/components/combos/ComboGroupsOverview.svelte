<script lang="ts">
  import {
    ArrowDown,
    ArrowRight,
    ArrowUp,
    Folder,
    FolderPlus,
    GripVertical,
    HelpCircle,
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
  let showGuide = $state(false)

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

<div class="flex flex-col gap-3 min-w-0">
  <!-- Single compact toolbar: Search + Guide + Group/Combo actions -->
  <div class="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
    <div class="flex items-center gap-1.5 min-w-0 flex-1 sm:max-w-sm">
      <div class="relative flex-1 min-w-0">
        <Search class="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-text-muted" />
        <input
          type="text"
          value={searchQuery}
          oninput={(e) => onSearchChange((e.currentTarget as HTMLInputElement).value)}
          placeholder="Search combos or models…"
          aria-label="Search combos"
          class="h-8 w-full rounded-lg border border-border bg-surface pl-8 pr-7 text-xs text-text-main transition-colors placeholder:text-text-muted focus:border-brand-500 focus:outline-none"
        />
        {#if searchQuery}
          <button
            type="button"
            onclick={() => onSearchChange('')}
            aria-label="Clear search"
            class="absolute right-1.5 top-1/2 -translate-y-1/2 inline-flex h-6 w-6 items-center justify-center rounded text-text-muted hover:text-text-main transition-colors cursor-pointer"
          >
            <X class="h-3.5 w-3.5" />
          </button>
        {/if}
      </div>

      <button
        type="button"
        onclick={() => (showGuide = !showGuide)}
        aria-expanded={showGuide}
        title="Strategy guide"
        aria-label="Toggle strategy explanation"
        class="inline-flex h-8 w-8 shrink-0 items-center justify-center rounded-lg border border-border bg-surface text-text-muted hover:text-brand-500 hover:bg-surface-2 transition-colors cursor-pointer {showGuide ? 'border-brand-500/40 text-brand-500 bg-brand-500/8' : ''}"
      >
        <HelpCircle class="w-3.5 h-3.5" />
      </button>
    </div>

    <div class="flex flex-wrap items-center gap-1.5 shrink-0">
      {#if reconcileNote}
        <span class="text-[11px] text-text-muted">{reconcileNote}</span>
      {/if}
      <Button
        onclick={onReconcile}
        variant="ghost"
        size="sm"
        loading={isReconciling}
        class="h-8!"
      >
        Reconcile
      </Button>
      <Button variant="outline" size="sm" onclick={onCreateGroup} class="h-8!">
        <FolderPlus class="w-3.5 h-3.5 mr-1" />
        New Group
      </Button>
      <Button icon="add" size="sm" onclick={onCreateCombo} class="h-8!">
        Create Combo
      </Button>
    </div>
  </div>

  {#if showGuide}
    <div class="grid grid-cols-1 md:grid-cols-3 gap-2 rounded-xl border border-border bg-surface p-2.5 text-xs text-text-muted">
      <div class="p-2 rounded-lg bg-surface-2/60">
        <div class="font-medium text-text-main flex items-center gap-1.5 mb-0.5">
          <span class="size-1.5 rounded-full bg-emerald-500"></span>
          Fallback
        </div>
        <p class="text-[11px] leading-snug">Tries models in priority order; fails over immediately on rate limit or error.</p>
      </div>
      <div class="p-2 rounded-lg bg-surface-2/60">
        <div class="font-medium text-text-main flex items-center gap-1.5 mb-0.5">
          <span class="size-1.5 rounded-full bg-blue-500"></span>
          Round Robin
        </div>
        <p class="text-[11px] leading-snug">Rotates traffic evenly across models on each request to spread quota.</p>
      </div>
      <div class="p-2 rounded-lg bg-surface-2/60">
        <div class="font-medium text-text-main flex items-center gap-1.5 mb-0.5">
          <span class="size-1.5 rounded-full bg-purple-500"></span>
          Fusion & Smart
        </div>
        <p class="text-[11px] leading-snug">Fusion synthesizes parallel panel replies via a judge; Smart Router picks by intent.</p>
      </div>
    </div>
  {/if}

  <!-- Group Cards Grid (shown when no global search is active) -->
  {#if !searchQuery.trim()}
    <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-2.5">
      {#each customGroups as bucket, idx (bucket.slug)}
        {@const preview = bucket.combos.slice(0, 3)}
        {@const groupObj: ComboGroup = {
          slug: bucket.slug,
          name: bucket.name,
          description: bucket.description,
          comboNames: bucket.combos.map((c) => c.name),
        }}
        <div
          class="cv-card group flex flex-col rounded-xl border border-border bg-surface transition-colors hover:border-brand-500/45 {draggedSlug === bucket.slug ? 'opacity-50' : dragOverSlug === bucket.slug ? 'ring-2 ring-brand-500 border-brand-500' : ''}"
          draggable={customGroups.length > 1}
          ondragstart={(e) => handleDragStart(e, bucket.slug)}
          ondragover={(e) => handleDragOver(e, bucket.slug)}
          ondrop={(e) => handleDrop(e, bucket.slug)}
          ondragend={handleDragEnd}
          role="listitem"
        >
          <!-- Compact action/order strip -->
          <div class="flex items-center justify-between gap-2 border-b border-border-subtle/70 px-2.5 py-1.5">
            <div class="flex items-center gap-1.5 min-w-0">
              {#if customGroups.length > 1}
                <span class="hidden sm:inline-flex text-text-muted cursor-grab active:cursor-grabbing" title="Drag to reorder group">
                  <GripVertical class="w-3.5 h-3.5" />
                </span>
              {/if}
              <span class="inline-flex h-5 w-5 shrink-0 items-center justify-center rounded bg-brand-500/10 text-brand-500">
                <Folder class="w-3 h-3" />
              </span>
              <span class="truncate font-mono text-[11px] text-text-muted">/{bucket.slug}</span>
            </div>

            <div class="flex items-center gap-0.5 shrink-0">
              {#if customGroups.length > 1}
                <button
                  type="button"
                  disabled={idx === 0}
                  onclick={() => onMoveGroup(bucket.slug, -1)}
                  aria-label="Move {bucket.name} up"
                  title="Move group up"
                  class="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-muted hover:text-text-main hover:bg-surface-2 disabled:opacity-30 disabled:cursor-not-allowed cursor-pointer"
                >
                  <ArrowUp class="w-3.5 h-3.5" />
                </button>
                <button
                  type="button"
                  disabled={idx === customGroups.length - 1}
                  onclick={() => onMoveGroup(bucket.slug, 1)}
                  aria-label="Move {bucket.name} down"
                  title="Move group down"
                  class="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-muted hover:text-text-main hover:bg-surface-2 disabled:opacity-30 disabled:cursor-not-allowed cursor-pointer"
                >
                  <ArrowDown class="w-3.5 h-3.5" />
                </button>
              {/if}
              <button
                type="button"
                onclick={() => onEditGroup(groupObj)}
                aria-label="Edit {bucket.name}"
                title="Edit group"
                class="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-muted hover:text-text-main hover:bg-surface-2 cursor-pointer"
              >
                <Pencil class="w-3.5 h-3.5" />
              </button>
              <button
                type="button"
                onclick={() => onDeleteGroup(groupObj)}
                aria-label="Delete {bucket.name}"
                title="Delete group"
                class="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-muted hover:text-red-500 hover:bg-red-500/10 cursor-pointer"
              >
                <Trash2 class="w-3.5 h-3.5" />
              </button>
            </div>
          </div>

          <!-- Clickable link body -->
          <a
            href={comboGroupPath(bucket.slug)}
            onclick={(e) => handleCardLinkClick(e, bucket.slug)}
            class="flex flex-1 flex-col justify-between gap-2 p-3 text-left transition-colors hover:bg-surface-2/40 rounded-b-xl focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
          >
            <div class="flex items-start justify-between gap-2">
              <div class="min-w-0">
                <h3 class="truncate text-sm font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                  {bucket.name}
                </h3>
                {#if bucket.description}
                  <p class="mt-0.5 line-clamp-1 text-[11px] text-text-muted">{bucket.description}</p>
                {/if}
              </div>
              <span class="inline-flex shrink-0 items-center rounded-full bg-brand-500/10 px-2 py-0.5 text-[11px] font-semibold tabular-nums text-brand-600 dark:text-brand-400">
                {bucket.combos.length}
              </span>
            </div>

            {#if preview.length === 0}
              <p class="text-[11px] text-text-muted italic py-0.5">Empty group — click to add combos</p>
            {:else}
              <div class="flex flex-col gap-1">
                {#each preview as combo (combo.id)}
                  <div class="flex items-center justify-between gap-2 rounded-md bg-surface-2/70 px-2 py-0.5 text-xs">
                    <code class="truncate font-mono text-[11px] font-medium text-text-main">{combo.name}</code>
                    <span class="shrink-0 text-[10px] text-text-muted tabular-nums">
                      {getComboModels(combo).length}m · {strategyShort(combo)}
                    </span>
                  </div>
                {/each}
                {#if bucket.combos.length > 3}
                  <span class="text-[11px] font-medium text-brand-500 pl-1">
                    +{bucket.combos.length - 3} more
                  </span>
                {/if}
              </div>
            {/if}

            <div class="flex items-center justify-end gap-1 text-[11px] font-medium text-text-muted group-hover:text-brand-500">
              <span>Open</span>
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
          class="cv-card group flex flex-col justify-between gap-2 rounded-xl border border-dashed border-border bg-surface/70 p-3 text-left transition-colors hover:border-brand-500/45 hover:bg-surface focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
        >
          <div class="flex items-start justify-between gap-2">
            <div class="flex items-center gap-2 min-w-0">
              <span class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-surface-2 text-text-muted">
                <Layers class="w-3.5 h-3.5" />
              </span>
              <div class="min-w-0">
                <h3 class="truncate text-sm font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                  {ungroupedBucket.name}
                </h3>
                <p class="truncate text-[11px] text-text-muted">Not assigned to a group</p>
              </div>
            </div>
            <span class="inline-flex shrink-0 items-center rounded-full bg-surface-2 px-2 py-0.5 text-[11px] font-semibold tabular-nums text-text-main">
              {ungroupedBucket.combos.length}
            </span>
          </div>

          {#if preview.length === 0}
            <p class="text-[11px] text-text-muted italic py-0.5">No combos yet</p>
          {:else}
            <div class="flex flex-col gap-1">
              {#each preview as combo (combo.id)}
                <div class="flex items-center justify-between gap-2 rounded-md bg-surface-2/70 px-2 py-0.5 text-xs">
                  <code class="truncate font-mono text-[11px] font-medium text-text-main">{combo.name}</code>
                  <span class="shrink-0 text-[10px] text-text-muted tabular-nums">
                    {getComboModels(combo).length}m · {strategyShort(combo)}
                  </span>
                </div>
              {/each}
              {#if ungroupedBucket.combos.length > 3}
                <span class="text-[11px] font-medium text-brand-500 pl-1">
                  +{ungroupedBucket.combos.length - 3} more
                </span>
              {/if}
            </div>
          {/if}

          <div class="flex items-center justify-end gap-1 text-[11px] font-medium text-text-muted group-hover:text-brand-500">
            <span>Manage</span>
            <ArrowRight class="w-3 h-3" />
          </div>
        </a>
      {/if}

      <!-- System Bucket: All Combos -->
      {#if allBucket.combos.length > 0}
        <a
          href={comboGroupPath(ALL_COMBOS_GROUP_SLUG)}
          onclick={(e) => handleCardLinkClick(e, ALL_COMBOS_GROUP_SLUG)}
          class="cv-card group flex flex-col justify-between gap-2 rounded-xl border border-border/80 bg-surface p-3 text-left transition-colors hover:border-brand-500/45 focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
        >
          <div class="flex items-start justify-between gap-2">
            <div class="flex items-center gap-2 min-w-0">
              <span class="inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md bg-surface-2 text-brand-500">
                <Layers class="w-3.5 h-3.5" />
              </span>
              <div class="min-w-0">
                <h3 class="truncate text-sm font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                  {allBucket.name}
                </h3>
                <p class="truncate text-[11px] text-text-muted">Every combo in one list</p>
              </div>
            </div>
            <span class="inline-flex shrink-0 items-center rounded-full bg-surface-2 px-2 py-0.5 text-[11px] font-semibold tabular-nums text-text-main">
              {allBucket.combos.length}
            </span>
          </div>

          <p class="text-xs text-text-muted">
            {customGroups.length} group{customGroups.length === 1 ? '' : 's'} · {ungroupedBucket.combos.length} ungrouped
          </p>

          <div class="flex items-center justify-end gap-1 text-[11px] font-medium text-text-muted group-hover:text-brand-500">
            <span>View all</span>
            <ArrowRight class="w-3 h-3" />
          </div>
        </a>
      {/if}
    </div>

    {#if allBucket.combos.length === 0 && customGroups.length === 0}
      <Card>
        <div class="text-center py-8">
          <div class="inline-flex items-center justify-center w-12 h-12 rounded-full bg-brand-500/10 text-brand-500 mb-2.5">
            <Layers class="w-6 h-6" />
          </div>
          <p class="text-text-main font-medium mb-1 text-sm">No combos or groups yet</p>
          <p class="text-xs text-text-muted mb-3.5">Create a group to organize combos, or add your first combo directly.</p>
          <div class="flex flex-col sm:flex-row items-center justify-center gap-2">
            <Button variant="outline" size="sm" onclick={onCreateGroup} class="w-full sm:w-auto">
              <FolderPlus class="w-3.5 h-3.5 mr-1.5" />
              New Group
            </Button>
            <Button icon="add" size="sm" onclick={onCreateCombo} class="w-full sm:w-auto">
              Create Combo
            </Button>
          </div>
        </div>
      </Card>
    {/if}
  {/if}
</div>
