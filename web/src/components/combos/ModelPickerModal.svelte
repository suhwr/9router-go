<script module lang="ts">
  import type { ResolvedPickerExtras } from './pickerExtras'
  import {
    resolveModelPickerGroups,
    type PickerExtras,
    type PickerGroup,
  } from './pickerData'

  type PickerConnections = NonNullable<Parameters<typeof resolveModelPickerGroups>[0]>
  type PickerNodes = NonNullable<Parameters<typeof resolveModelPickerGroups>[1]>

  const CACHE_TTL_MS = 30_000

  let cachedLiveModels: Record<string, unknown[]> | null = null
  let cachedLiveModelsKey = ''
  let cachedLiveModelsAt = 0

  let cachedGroups: PickerGroup[] | null = null
  let cachedGroupInputs: unknown[] = []
  function getCachedPickerGroups(
    connections: PickerConnections,
    providerNodes: PickerNodes,
    extras: PickerExtras,
  ): PickerGroup[] {
    const inputs = [
      connections,
      providerNodes,
      extras.modelAliases,
      extras.customModels,
      extras.disabledModels,
      extras.deprecations,
      extras.liveModels,
    ]
    if (
      cachedGroups &&
      inputs.length === cachedGroupInputs.length &&
      inputs.every((value, i) => value === cachedGroupInputs[i])
    ) {
      return cachedGroups
    }
    cachedGroups = resolveModelPickerGroups(connections, providerNodes, extras)
    cachedGroupInputs = inputs
    return cachedGroups
  }

  // Ref-count for the body scroll lock below (see the effect on isOpen).
  let openPickers = 0
  let previousBodyOverflow = ''
</script>

<script lang="ts">
  import { Info, Search, X } from 'lucide-svelte'
  import { api, type Combo, type ProviderConnection, type ProviderNode } from '../../api/client'
  import ModelPill from './ModelPill.svelte'
  import ProviderArtwork from '../providers/ProviderArtwork.svelte'
  import {
    LIVE_CATALOG_PROVIDERS,
    fetchLiveProviderModels,
    liveCatalogConnectionsKey,
    pinModelValueToConnection,
    resolveFilteredCombos,
    resolveFilteredGroups,
    sliceVisiblePickerGroups,
  } from './pickerData'
  import { getComboModels, hasVision, hasReasoning } from './types'
  import {
    EMPTY_PICKER_EXTRAS,
    loadPickerExtrasCached,
    peekPickerExtras,
    pickerExtrasFresh,
  } from './pickerExtras'
  import { emailPrivacy, formatEmailLabel } from '../../lib/privacy'
  import { parseSearchQuery } from '../../lib/modelSearchFilter'
  import { pushEscapeHandler } from '../../lib/ui/escapeStack'

  interface Props {
    isOpen: boolean
    target: 'combo' | 'vision' | 'audio' | 'judge' | 'router' | 'key'
    connections?: ProviderConnection[]
    combos?: Combo[]
    providerNodes?: ProviderNode[]
    modelAliases?: Record<string, string>
    customModels?: Array<{ providerAlias?: string; id: string; name?: string; type?: string }>
    disabledModels?: Record<string, string[]>
    /** Overrides the batched fetch; the provider page passes its own cache. */
    deprecations?: Record<string, unknown>
    currentComboName?: string
    addedModelValues?: string[]
    onSelect: (modelValue: string) => void
    onDeselect?: (modelValue: string) => void
    onClose: () => void
  }

  let {
    isOpen,
    target,
    connections = [],
    combos = [],
    providerNodes = [],
    modelAliases,
    customModels,
    disabledModels,
    deprecations,
    currentComboName,
    addedModelValues = [],
    onSelect,
    onDeselect,
    onClose,
  }: Props = $props()

  const INITIAL_TOTAL_BUDGET = 40
  const BUDGET_STEP = 60
  const PER_GROUP_CAP = 10
  const COMBO_INITIAL_CAP = 12

  /**
   * Live catalogues for the CLI-tool providers, keyed by provider id. These
   * change upstream faster than the static bundle, so the picker reads them
   * from the gateway (which resolves the capability block server-side).
   */
  let liveModels = $state.raw<Record<string, unknown[]>>(cachedLiveModels ?? {})

  let searchInput = $state('')
  let debouncedQuery = $state('')
  let selectedProviderId = $state<string>('__all__')
  let totalBudget = $state(INITIAL_TOTAL_BUDGET)
  let expandedGroupIds = $state<Set<string>>(new Set())
  let combosExpanded = $state(false)
  let searchEl = $state<HTMLInputElement | null>(null)
  let scrollEl = $state<HTMLDivElement | null>(null)
  let fetchedExtras = $state.raw<ResolvedPickerExtras>(peekPickerExtras() ?? EMPTY_PICKER_EXTRAS)

  // Light debounce keeps typing completely fluid on low-end devices while
  // clearing immediately when the field is emptied.
  $effect(() => {
    const q = searchInput
    if (!q.trim()) {
      debouncedQuery = ''
      return
    }
    const timer = setTimeout(() => {
      debouncedQuery = q
    }, 110)
    return () => clearTimeout(timer)
  })

  // Reset pagination/scroll when query or provider filter changes.
  $effect(() => {
    void debouncedQuery
    void selectedProviderId
    totalBudget = INITIAL_TOTAL_BUDGET
    expandedGroupIds = new Set()
    combosExpanded = false
    if (scrollEl) scrollEl.scrollTop = 0
  })

  // One request per active connection of each live-catalog provider, cached
  // briefly across rapid re-opens for the same connection set.
  $effect(() => {
    if (!isOpen) return
    const key = liveCatalogConnectionsKey(connections, LIVE_CATALOG_PROVIDERS)
    if (!key) return
    const now = Date.now()
    if (cachedLiveModels && cachedLiveModelsKey === key && now - cachedLiveModelsAt < CACHE_TTL_MS) {
      if (liveModels !== cachedLiveModels) liveModels = cachedLiveModels
      return
    }
    let cancelled = false
    void fetchLiveProviderModels(connections, LIVE_CATALOG_PROVIDERS, (id) =>
      api.getConnectionModels(id)
    ).then((next) => {
      if (cancelled) return
      cachedLiveModels = next
      cachedLiveModelsKey = key
      cachedLiveModelsAt = Date.now()
      liveModels = next
    })
    return () => {
      cancelled = true
    }
  })
  let pinnedConnectionByGroup = $state<Record<string, string>>({})

  $effect(() => {
    if (!isOpen) return
    searchInput = ''
    debouncedQuery = ''
    selectedProviderId = '__all__'
    pinnedConnectionByGroup = {}
    totalBudget = INITIAL_TOTAL_BUDGET
    expandedGroupIds = new Set()
    combosExpanded = false
    requestAnimationFrame(() => searchEl?.focus())

    const cached = peekPickerExtras()
    if (cached && fetchedExtras !== cached) fetchedExtras = cached
    if (pickerExtrasFresh()) return
    let cancelled = false
    void loadPickerExtrasCached(api).then((extras) => {
      if (cancelled) return
      if (fetchedExtras !== extras) fetchedExtras = extras
    })
    return () => {
      cancelled = true
    }
  })

  // The picker opens over Create/Edit Combo. Registering on the shared stack
  // makes Escape close the picker alone; without it the dialog underneath
  // took the key and closed, leaving the picker floating over nothing.
  $effect(() => {
    if (!isOpen) return
    return pushEscapeHandler(() => onClose())
  })

  // Same scroll lock as the shared Modal: the page behind the picker must not
  // scroll while it is up. Ref-counted so closing the picker does not restore
  // scrolling while the dialog underneath is open.
  $effect(() => {
    if (!isOpen) return
    if (openPickers++ === 0) {
      previousBodyOverflow = document.body.style.overflow
      document.body.style.overflow = 'hidden'
    }
    return () => {
      if (--openPickers === 0) document.body.style.overflow = previousBodyOverflow
    }
  })

  let parsedQuery = $derived(parseSearchQuery(searchInput))

  // O(1) lookup for selected state instead of O(M) .includes() per pill.
  let addedSet = $derived(new Set(addedModelValues))

  // Gate all catalog building and filtering on `isOpen` so closed pickers
  // mounted in parent views cost zero CPU/memory.
  let groups = $derived(
    isOpen
      ? getCachedPickerGroups(connections, providerNodes, {
          modelAliases: modelAliases ?? fetchedExtras.modelAliases,
          customModels: customModels ?? fetchedExtras.customModels,
          disabledModels: disabledModels ?? fetchedExtras.disabledModels,
          deprecations: deprecations ?? fetchedExtras.deprecations,
          liveModels,
        })
      : []
  )

  let filteredCombos = $derived(
    isOpen ? resolveFilteredCombos(combos, currentComboName, debouncedQuery, target) : []
  )

  let filteredGroups = $derived(
    isOpen ? resolveFilteredGroups(groups, debouncedQuery, target) : []
  )

  let activeGroups = $derived.by(() => {
    if (selectedProviderId === '__all__') return filteredGroups
    if (selectedProviderId === '__combos__') return []
    return filteredGroups.filter((g) => g.id === selectedProviderId)
  })

  let showCombosSection = $derived(
    filteredCombos.length > 0 &&
      (selectedProviderId === '__all__' || selectedProviderId === '__combos__')
  )

  let visibleSlice = $derived(
    sliceVisiblePickerGroups(activeGroups, {
      totalBudget,
      perGroupCap:
        selectedProviderId !== '__all__' || debouncedQuery.trim() !== '' ? 0 : PER_GROUP_CAP,
      expandedGroupIds,
    })
  )

  let totalMatchingCount = $derived(
    filteredCombos.length + filteredGroups.reduce((sum, g) => sum + g.models.length, 0)
  )
  let visibleCombos = $derived(
    combosExpanded ? filteredCombos : filteredCombos.slice(0, COMBO_INITIAL_CAP)
  )
  const comboFlagCache = new WeakMap<Combo, { vision: boolean; reasoning: boolean }>()
  function comboFlags(c: Combo) {
    let hit = comboFlagCache.get(c)
    if (!hit) {
      const list = getComboModels(c)
      hit = { vision: list.some((m) => hasVision(m)), reasoning: list.some((m) => hasReasoning(m)) }
      comboFlagCache.set(c, hit)
    }
    return hit
  }

  function handleToggle(val: string) {
    if (addedSet.has(val)) {
      if (onDeselect) {
        onDeselect(val)
      } else {
        onSelect(val)
      }
    } else {
      onSelect(val)
    }
  }

  function clearSearch() {
    searchInput = ''
    debouncedQuery = ''
    searchEl?.focus()
  }

  function expandGroup(groupId: string, needed: number) {
    const next = new Set(expandedGroupIds)
    next.add(groupId)
    expandedGroupIds = next
    if (needed > 0) {
      totalBudget += needed
    }
  }

  function showMoreModels() {
    totalBudget += BUDGET_STEP
  }

  function handleListScroll(e: Event) {
    if (visibleSlice.hiddenModels <= 0) return
    const el = e.currentTarget as HTMLDivElement
    if (el.scrollTop + el.clientHeight >= el.scrollHeight - 120) {
      totalBudget += BUDGET_STEP
    }
  }

</script>

{#if isOpen}
  <div class="fixed inset-0 z-[110] flex items-center justify-center p-3 sm:p-4">
    <!-- Overlay (plain scrim without backdrop-blur for smooth rendering on low-end devices) -->
    <div class="absolute inset-0 bg-black/55" onclick={onClose} aria-hidden="true"></div>

    <div
      class="relative w-full max-w-lg bg-surface border border-border-subtle rounded-[14px] shadow-[var(--shadow-elev)] overflow-hidden flex flex-col max-h-[85vh] z-10 p-3.5 sm:p-4"
      role="dialog"
      aria-modal="true"
    >
      <!-- Header (traffic lights + title) -->
      <div class="flex items-center justify-between px-3 py-2 border-b border-border-subtle -mx-3.5 -mt-3.5 sm:-mx-4 sm:-mt-4 mb-3">
        <div class="flex items-center min-w-0">
          <div class="hidden md:flex items-center gap-2 mr-3">
            <button
              type="button"
              onclick={onClose}
              aria-label="Close"
              title="Close"
              class="w-3.5 h-3.5 rounded-full bg-[#FF5F56] hover:brightness-90 transition-colors cursor-pointer flex items-center justify-center group"
            >
              <span class="material-symbols-outlined notranslate text-[9px] text-white opacity-0 group-hover:opacity-100 transition-opacity leading-none" translate="no">close</span>
            </button>
            <div class="w-3.5 h-3.5 rounded-full bg-[#3a3a3a]/20 dark:bg-white/15 cursor-not-allowed"></div>
            <div class="w-3.5 h-3.5 rounded-full bg-[#3a3a3a]/20 dark:bg-white/15 cursor-not-allowed"></div>
          </div>
          <h2 class="text-sm sm:text-base font-semibold text-text-main truncate">
            {target === 'vision'
              ? 'Add Vision Model'
              : target === 'audio'
                ? 'Add Audio Model'
                : target === 'judge'
                  ? 'Select Judge Model'
                  : target === 'router'
                    ? 'Select System One Router'
                    : target === 'key'
                      ? 'Models this key may call'
                      : 'Add Model to Combo'}
          </h2>
          <span class="ml-2 rounded-full bg-surface-2 px-2 py-0.5 font-mono text-[10px] font-medium text-text-muted tabular-nums shrink-0">
            {totalMatchingCount}
          </span>
        </div>
        <button
          type="button"
          onclick={onClose}
          aria-label="Close"
          class="md:hidden p-1 rounded-lg text-text-muted hover:bg-surface-2 hover:text-text-main transition-colors cursor-pointer"
        >
          <X class="w-4 h-4" />
        </button>
      </div>

      <!-- Compact info line -->
      <div class="flex items-center gap-1.5 mb-2.5 px-2 py-1.5 bg-brand-500/8 border border-brand-500/15 rounded-lg text-[11px] text-text-muted">
        <Info class="w-3.5 h-3.5 text-brand-500 shrink-0" />
        <span>
          {target === 'key'
            ? 'Click to add or remove a model. Applied when the policy is saved.'
            : 'Click to add, click again to remove. Changes save automatically.'}
        </span>
      </div>

      <!-- Search -->
      <div class="mb-2">
        <div class="relative">
          <Search class="w-3.5 h-3.5 absolute left-2.5 top-1/2 -translate-y-1/2 text-text-muted pointer-events-none" />
          <input
            bind:this={searchEl}
            type="text"
            placeholder="Search models (e.g. claude -haiku, !embed, /regex/)..."
            bind:value={searchInput}
            class="w-full bg-surface-2/60 border border-border rounded-lg pl-8 pr-20 py-1.5 text-xs text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500"
          />
          <div class="absolute right-1.5 top-1/2 -translate-y-1/2 flex items-center gap-1">
            {#if parsedQuery.isRegex}
              <span class="text-[10px] px-1 py-0.2 rounded bg-brand-500/10 text-brand-500 font-mono font-medium">regex</span>
            {:else if parsedQuery.negativeTerms.length > 0}
              <span class="text-[10px] px-1 py-0.2 rounded bg-amber-500/10 text-amber-500 font-mono font-medium">!exclude</span>
            {/if}
            {#if searchInput}
              <button
                type="button"
                onclick={clearSearch}
                aria-label="Clear search"
                class="p-1 rounded text-text-muted hover:text-text-main hover:bg-surface-2 transition-colors cursor-pointer"
              >
                <X class="w-3.5 h-3.5" />
              </button>
            {/if}
          </div>
        </div>
      </div>

      <!-- Provider Quick-Filter Strip -->
      {#if filteredGroups.length > 1 || filteredCombos.length > 0}
        <div class="flex items-center gap-1 overflow-x-auto pb-2 mb-2 border-b border-border-subtle/70 custom-scrollbar shrink-0">
          <button
            type="button"
            onclick={() => (selectedProviderId = '__all__')}
            class="shrink-0 rounded-lg px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer {selectedProviderId === '__all__'
              ? 'bg-brand-500/15 text-brand-600 dark:text-brand-400 font-semibold'
              : 'bg-surface-2/60 text-text-muted hover:text-text-main hover:bg-surface-2'}"
          >
            All ({totalMatchingCount})
          </button>
          {#if filteredCombos.length > 0}
            <button
              type="button"
              onclick={() => (selectedProviderId = '__combos__')}
              class="shrink-0 rounded-lg px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer {selectedProviderId === '__combos__'
                ? 'bg-brand-500/15 text-brand-600 dark:text-brand-400 font-semibold'
                : 'bg-surface-2/60 text-text-muted hover:text-text-main hover:bg-surface-2'}"
            >
              Combos ({filteredCombos.length})
            </button>
          {/if}
          {#each filteredGroups as g (g.id)}
            <button
              type="button"
              onclick={() => (selectedProviderId = g.id)}
              class="shrink-0 inline-flex items-center gap-1 rounded-lg px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer {selectedProviderId === g.id
                ? 'bg-brand-500/15 text-brand-600 dark:text-brand-400 font-semibold'
                : 'bg-surface-2/60 text-text-muted hover:text-text-main hover:bg-surface-2'}"
            >
              <span class="max-w-[110px] truncate">{formatEmailLabel(g.name, $emailPrivacy)}</span>
              <span class="font-mono text-[10px] opacity-70">{g.models.length}</span>
            </button>
          {/each}
        </div>
      {/if}

      <!-- Categories & Models List (bounded DOM for instant open & search) -->
      <div
        bind:this={scrollEl}
        onscroll={handleListScroll}
        class="max-h-[420px] min-h-[180px] overflow-y-auto space-y-3 custom-scrollbar pr-0.5"
      >
        <!-- Combos section - always first -->
        {#if showCombosSection}
          <div>
            <div class="flex items-center gap-1.5 mb-1.5">
              <span class="text-xs font-medium text-brand-500">Combos</span>
              <span class="text-[10px] text-text-muted">({filteredCombos.length})</span>
            </div>
            <div class="flex flex-wrap gap-1.5">
              {#each visibleCombos as combo (combo.id)}
                {@const flags = comboFlags(combo)}
                <ModelPill
                  label={combo.name}
                  value={combo.name}
                  isAdded={addedSet.has(combo.name)}
                  vision={flags.vision}
                  reasoning={flags.reasoning}
                  onToggle={handleToggle}
                />
              {/each}
              {#if filteredCombos.length > visibleCombos.length}
                <button
                  type="button"
                  onclick={() => (combosExpanded = true)}
                  class="rounded-xl border border-border bg-surface-2 px-2 py-1 text-xs font-medium text-text-muted hover:text-text-main cursor-pointer"
                >
                  Show all {filteredCombos.length} combos
                </button>
              {/if}
            </div>
          </div>
        {/if}

        <!-- Provider sections -->
        {#each visibleSlice.groups as item (item.group.id)}
          {@const selectedConn = pinnedConnectionByGroup[item.group.id] ?? ''}
          <div class="cv-auto">
            <div class="flex items-center justify-between gap-2 mb-1.5">
              <div class="flex items-center gap-1.5 min-w-0">
                <ProviderArtwork
                  id={item.group.id}
                  alt={item.group.name}
                  class="w-3.5 h-3.5 object-contain rounded-sm text-[9px] leading-none font-semibold shrink-0"
                />
                <span class="text-xs font-medium text-brand-500 truncate">
                  {formatEmailLabel(item.group.name, $emailPrivacy)}
                </span>
                <span class="text-[10px] text-text-muted tabular-nums shrink-0">
                  ({item.totalCount})
                </span>
              </div>
              <div class="flex items-center gap-2 shrink-0">
                {#if target === 'combo' && item.group.connections && item.group.connections.length > 0}
                  <select
                    aria-label={`Pin account for ${item.group.name}`}
                    value={selectedConn}
                    onchange={(e) => {
                      pinnedConnectionByGroup = {
                        ...pinnedConnectionByGroup,
                        [item.group.id]: e.currentTarget.value,
                      }
                    }}
                    class="text-[11px] bg-surface-2 border border-border rounded px-1.5 py-0.5 text-text-main max-w-[150px] truncate focus:outline-none focus:ring-1 focus:ring-brand-500/50"
                  >
                    <option value="">Any account</option>
                    {#each item.group.connections as conn (conn.id)}
                      <option value={conn.id}>{formatEmailLabel(conn.label, $emailPrivacy)}</option>
                    {/each}
                  </select>
                {/if}
                {#if item.hiddenCount > 0}
                  <button
                    type="button"
                    onclick={() => expandGroup(item.group.id, item.hiddenCount)}
                    class="text-[11px] font-medium text-brand-500 hover:underline cursor-pointer shrink-0"
                  >
                    +{item.hiddenCount} more
                  </button>
                {/if}
              </div>
            </div>
            <div class="flex flex-wrap gap-1.5">
              {#each item.models as model (model.value)}
                {@const effectiveValue = selectedConn
                  ? pinModelValueToConnection(model.value, selectedConn)
                  : model.value}
                <ModelPill
                  label={model.name}
                  value={effectiveValue}
                  isAdded={addedSet.has(effectiveValue)}
                  vision={model.caps.vision}
                  reasoning={model.caps.reasoning}
                  audioInput={model.caps.audioInput}
                  deprecated={model.deprecated}
                  onToggle={handleToggle}
                />
              {/each}
            </div>
          </div>
        {/each}

        {#if visibleSlice.hiddenModels > 0}
          <div class="flex items-center justify-center pt-1 pb-2">
            <button
              type="button"
              onclick={showMoreModels}
              class="rounded-lg border border-border bg-surface-2 px-3 py-1.5 text-xs font-medium text-text-main hover:bg-surface-3 transition-colors cursor-pointer"
            >
              Show more ({visibleSlice.hiddenModels} remaining)
            </button>
          </div>
        {/if}

        {#if !showCombosSection && visibleSlice.groups.length === 0}
          <div class="text-center py-6 text-text-muted">
            <Search class="w-6 h-6 mx-auto mb-1 opacity-50" />
            <p class="text-xs">No models found</p>
          </div>
        {/if}
      </div>
    </div>
  </div>
{/if}
