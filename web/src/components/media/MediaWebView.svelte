<script lang="ts">
  import {
    ArrowDown,
    ArrowUp,
    Check,
    Copy,
    Globe,
    GripVertical,
    Layers,
    Loader2,
    Lock,
    Pencil,
    Play,
    Plus,
    Search,
    SlidersHorizontal,
    X,
  } from 'lucide-svelte'
  import { api, type Combo, type ProviderConnection, type Settings } from '../../api/client'
  import { copyToClipboard } from '../../lib/clipboard'
  import { getProvidersByKind, type ProviderCatalogItem } from '../../lib/providers'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import {
    comboStrategyOptions,
    effectiveComboStrategy,
    INHERIT_STRATEGY,
    resolveComboStrategy,
    updateComboStrategy,
    type ComboStrategyInfo,
  } from '../combos/types'
  import ProviderArtwork from '../providers/ProviderArtwork.svelte'

  interface Props {
    connections?: ProviderConnection[]
    combos?: Combo[]
    settings?: Settings
    onRefresh: () => void
    onSelectProvider: (kind: 'webSearch' | 'webFetch', providerId: string) => void
  }

  let {
    connections = [],
    combos = [],
    settings = {},
    onRefresh,
    onSelectProvider,
  }: Props = $props()

  const WEB_STRATEGIES = new Set(['inherit', 'fallback', 'round-robin', 'sticky'])

  let searchProviders = $derived(getProvidersByKind('webSearch'))
  let fetchProviders = $derived(getProvidersByKind('webFetch'))

  function pickDefaultCombo(kind: 'webSearch' | 'webFetch'): Combo | null {
    const canonicalName = kind === 'webSearch' ? 'search-combo' : 'fetch-combo'
    const byName = combos.find((c) => c.name === canonicalName)
    if (byName) return byName
    return combos.find((c) => c.kind === kind) ?? null
  }

  let searchDefaultCombo = $derived(pickDefaultCombo('webSearch'))
  let fetchDefaultCombo = $derived(pickDefaultCombo('webFetch'))

  let globalComboStrategy = $derived(settings?.comboStrategy || 'first-model')
  let comboStrategies = $state<Record<string, ComboStrategyInfo>>({})

  $effect(() => {
    if (settings?.comboStrategies && typeof settings.comboStrategies === 'object') {
      comboStrategies = settings.comboStrategies as Record<string, ComboStrategyInfo>
    }
  })

  let strategyOptions = $derived(
    comboStrategyOptions(globalComboStrategy).filter((s) => WEB_STRATEGIES.has(s.value))
  )

  // Inline UI state for combo cards
  let copiedId = $state<string | null>(null)
  let tuningOpen = $state<Record<string, boolean>>({})
  let testingCombos = $state<Record<string, boolean>>({})
  let comboTestResults = $state<
    Record<
      string,
      {
        results?: Record<string, { ok: boolean; latencyMs: number; error?: string }>
        summary?: { total: number; alive: number; dead: number }
        activeModel?: string | null
      }
    >
  >({})

  // Edit Chain Modal state (singleton default combo: name locked, no delete)
  let managingCombo = $state<Combo | null>(null)
  let managingKind = $state<'webSearch' | 'webFetch'>('webSearch')
  let manageModels = $state<string[]>([])
  let draggedIdx = $state<number | null>(null)
  let dragOverIdx = $state<number | null>(null)
  let customProviderInput = $state('')
  let saveError = $state('')
  let isSubmitting = $state(false)

  function parseModels(combo: Combo | null): string[] {
    if (!combo) return []
    const suffix = combo.kind === 'webFetch' || combo.name === 'fetch-combo' ? '/fetch' : '/search'
    let list: string[] = []
    if (Array.isArray(combo.models)) {
      list = combo.models
    } else {
      try {
        const p = JSON.parse(combo.models || '[]')
        list = Array.isArray(p) ? p : combo.models ? [combo.models] : []
      } catch {
        list = combo.models ? [combo.models] : []
      }
    }
    return list.map((m) => (m.includes('/') ? m : `${m}${suffix}`))
  }

  function getStats(providerId: string, noAuth = false) {
    const list = connections.filter((c) => c.provider === providerId)
    const connected = list.filter(
      (c) => (c.testStatus === 'active' || c.testStatus === 'success' || !c.testStatus) && c.isActive === 1 && !c.lastError
    ).length
    const error = list.filter((c) => c.testStatus === 'error' || !!c.lastError).length
    return {
      total: list.length,
      connected,
      error,
      allDisabled: list.length > 0 && list.every((c) => c.isActive === 0),
      noAuth,
    }
  }

  function getProviderMeta(modelEntry: string, kind: 'webSearch' | 'webFetch') {
    const pid = modelEntry.includes('/') ? modelEntry.split('/')[0] : modelEntry
    const list = kind === 'webFetch' ? fetchProviders : searchProviders
    return list.find((p) => p.id === pid || p.alias === pid)
  }

  function copyName(name: string, id: string) {
    copyToClipboard(name)
    copiedId = id
    setTimeout(() => {
      if (copiedId === id) copiedId = null
    }, 2000)
  }

  function strategyFor(combo: Combo): ComboStrategyInfo {
    return comboStrategies[combo.name] || {}
  }

  function currentStrategyValue(combo: Combo): string {
    const info = strategyFor(combo) as ComboStrategyInfo & { strategy?: string }
    const raw = info.fallbackStrategy || info.strategy
    return raw ? resolveComboStrategy(raw) : INHERIT_STRATEGY
  }

  function effectiveStrategyValue(combo: Combo): string {
    const info = strategyFor(combo) as ComboStrategyInfo & { strategy?: string }
    return effectiveComboStrategy(info.fallbackStrategy || info.strategy, globalComboStrategy)
  }

  async function handleSetStrategy(combo: Combo, newStrategy: string) {
    const previous = comboStrategies
    const updated = updateComboStrategy(comboStrategies, combo.name, newStrategy)
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      if (newStrategy !== INHERIT_STRATEGY) {
        await api.updateCombo(combo.id, { strategy: newStrategy })
      }
      onRefresh()
    } catch (e) {
      comboStrategies = previous
      console.error('Failed to update web combo strategy:', e)
    }
  }

  async function handleToggleStoredOrder(combo: Combo, respect: boolean) {
    const previous = comboStrategies
    const updated = {
      ...comboStrategies,
      [combo.name]: { ...(comboStrategies[combo.name] || {}), respectStoredOrder: respect },
    }
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      onRefresh()
    } catch (e) {
      comboStrategies = previous
      console.error('Failed to update stored-order flag:', e)
    }
  }

  async function handleSetStickyLimit(combo: Combo, rawVal: string) {
    const num = Math.max(1, Math.min(100, Math.floor(Number(rawVal) || 1)))
    const previous = comboStrategies
    const updated = {
      ...comboStrategies,
      [combo.name]: { ...(comboStrategies[combo.name] || {}), stickyLimit: num },
    }
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      onRefresh()
    } catch (e) {
      comboStrategies = previous
      console.error('Failed to update sticky limit:', e)
    }
  }

  async function handleTestCombo(combo: Combo, kind: 'webSearch' | 'webFetch') {
    if (!combo?.id || testingCombos[combo.id]) return
    const models = parseModels(combo)
    if (models.length === 0) return

    testingCombos[combo.id] = true
    const currentResults: Record<string, { ok: boolean; latencyMs: number; error?: string }> = {}
    try {
      for (const model of models) {
        comboTestResults[combo.id] = {
          ...comboTestResults[combo.id],
          activeModel: model,
        }
        try {
          const res = await api.testComboModels(combo.id, { models: [model], kind })
          if (res?.results?.[0]) {
            currentResults[model] = res.results[0]
          } else {
            currentResults[model] = { ok: false, latencyMs: 0, error: 'No result' }
          }
        } catch (err) {
          currentResults[model] = {
            ok: false,
            latencyMs: 0,
            error: err instanceof Error ? err.message : String(err),
          }
        }
        const alive = Object.values(currentResults).filter((r) => r.ok).length
        const totalTested = Object.values(currentResults).length
        comboTestResults[combo.id] = {
          results: { ...currentResults },
          summary: {
            total: models.length,
            alive,
            dead: totalTested - alive,
          },
        }
      }
    } finally {
      testingCombos[combo.id] = false
      if (comboTestResults[combo.id]) {
        comboTestResults[combo.id].activeModel = null
      }
    }
  }

  async function handleMoveCardModel(combo: Combo, idx: number, delta: -1 | 1) {
    const arr = parseModels(combo)
    const target = idx + delta
    if (target < 0 || target >= arr.length) return
    const tmp = arr[idx]
    arr[idx] = arr[target]
    arr[target] = tmp
    try {
      await api.updateCombo(combo.id, { models: arr, kind: combo.kind })
      onRefresh()
    } catch (e) {
      console.error('Failed to reorder web combo:', e)
    }
  }

  function openManageDialog(combo: Combo, kind: 'webSearch' | 'webFetch') {
    managingCombo = combo
    managingKind = kind
    manageModels = parseModels(combo)
    customProviderInput = ''
    saveError = ''
  }

  function addModelToManage(p: ProviderCatalogItem) {
    const suffix = managingKind === 'webFetch' ? '/fetch' : '/search'
    const id = `${p.id}${suffix}`
    if (!manageModels.includes(id) && !manageModels.includes(p.id)) {
      manageModels = [...manageModels, id]
    }
  }

  function addCustomEntry() {
    const trimmed = customProviderInput.trim()
    if (!trimmed) return
    const suffix = managingKind === 'webFetch' ? '/fetch' : '/search'
    const normalized = trimmed.includes('/') ? trimmed : `${trimmed}${suffix}`
    if (!manageModels.includes(normalized)) {
      manageModels = [...manageModels, normalized]
    }
    customProviderInput = ''
  }

  function moveManageModel(idx: number, delta: -1 | 1) {
    const arr = [...manageModels]
    const target = idx + delta
    if (target < 0 || target >= arr.length) return
    const tmp = arr[idx]
    arr[idx] = arr[target]
    arr[target] = tmp
    manageModels = arr
  }

  function removeModelFromManage(idx: number) {
    manageModels = manageModels.filter((_, i) => i !== idx)
  }

  function handleDragStart(e: DragEvent, idx: number) {
    draggedIdx = idx
    if (e.dataTransfer) {
      e.dataTransfer.effectAllowed = 'move'
      e.dataTransfer.setData('text/plain', String(idx))
    }
  }

  function handleDragOver(e: DragEvent, idx: number) {
    e.preventDefault()
    if (e.dataTransfer) {
      e.dataTransfer.dropEffect = 'move'
    }
    dragOverIdx = idx
  }

  function handleDragLeave(idx: number) {
    if (dragOverIdx === idx) dragOverIdx = null
  }

  function handleDrop(e: DragEvent, targetIdx: number) {
    e.preventDefault()
    if (draggedIdx === null || draggedIdx === targetIdx) {
      draggedIdx = null
      dragOverIdx = null
      return
    }
    const arr = [...manageModels]
    const [moved] = arr.splice(draggedIdx, 1)
    arr.splice(targetIdx, 0, moved)
    manageModels = arr
    draggedIdx = null
    dragOverIdx = null
  }

  function handleDragEnd() {
    draggedIdx = null
    dragOverIdx = null
  }

  async function handleSaveCombo() {
    if (!managingCombo) return
    if (manageModels.length === 0) {
      saveError = 'Select at least 1 provider for the default combo.'
      return
    }
    isSubmitting = true
    saveError = ''
    try {
      await api.updateCombo(managingCombo.id, {
        models: manageModels,
        kind: managingCombo.kind || managingKind,
      })
      managingCombo = null
      onRefresh()
    } catch (err) {
      saveError = err instanceof Error ? err.message : String(err)
    } finally {
      isSubmitting = false
    }
  }
</script>

{#snippet sectionBlock(
  title: string,
  Icon: any,
  kind: 'webSearch' | 'webFetch',
  providers: ProviderCatalogItem[],
  combo: Combo | null
)}
  <div class="space-y-4">
    <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
      <div class="flex items-center gap-2.5">
        <div class="size-8 rounded-lg bg-brand-500/10 flex items-center justify-center text-brand-500">
          <Icon class="w-4 h-4" />
        </div>
        <div class="flex items-center gap-2 flex-wrap">
          <h2 class="text-base font-semibold text-text-main">{title}</h2>
          <span class="text-xs text-text-muted">({providers.length} providers · 1 locked default combo)</span>
        </div>
      </div>
    </div>

    {#if combo}
      {@const models = parseModels(combo)}
      {@const info = strategyFor(combo)}
      {@const curStrat = currentStrategyValue(combo)}
      {@const effStrat = effectiveStrategyValue(combo)}
      {@const isTesting = Boolean(testingCombos[combo.id])}
      {@const testData = comboTestResults[combo.id]}
      {@const isTuningOpen = Boolean(tuningOpen[combo.id])}
      {@const isFixedOrder = info.respectStoredOrder === true}
      {@const isStickyMode = effStrat === 'sticky' || effStrat === 'round-robin'}
      {@const hasCustomTuning = Boolean(isFixedOrder || (isStickyMode && (info.stickyLimit ?? 0) > 1))}
      <Card padding="sm" class="transition-all duration-150 hover:border-border-subtle/80">
        <div class="flex flex-col gap-3 min-w-0">
          <!-- Header row -->
          <div class="flex items-start justify-between gap-2 min-w-0 flex-wrap">
            <div class="flex items-center gap-2 min-w-0 flex-wrap">
              <div class="size-8 rounded-lg bg-brand-500/10 text-brand-500 flex items-center justify-center shrink-0">
                <Layers class="w-4 h-4" />
              </div>
              <code class="font-mono text-sm sm:text-base font-semibold text-text-main">{combo.name}</code>
              <button
                type="button"
                onclick={() => copyName(combo.name, combo.id)}
                class="p-1 rounded text-text-muted hover:text-brand-500 transition-colors shrink-0 cursor-pointer"
                title={copiedId === combo.id ? 'Copied to clipboard' : 'Copy combo name'}
              >
                {#if copiedId === combo.id}
                  <Check class="w-3.5 h-3.5 text-emerald-500" />
                {:else}
                  <Copy class="w-3.5 h-3.5" />
                {/if}
              </button>
              <Badge variant="success" size="sm">Active Default</Badge>
              <span
                class="inline-flex items-center gap-1 rounded-full bg-surface-2 px-2 py-0.5 text-[10px] font-medium text-text-muted border border-border"
                title="Singleton system default combo (cannot be deleted or duplicated)"
              >
                <Lock class="w-2.5 h-2.5" />
                System Default
              </span>
            </div>

            <div class="flex items-center gap-1.5 shrink-0">
              {#if testData?.summary}
                <span
                  class="inline-flex items-center px-2 py-0.5 rounded text-[11px] font-medium {testData.summary.dead > 0
                    ? 'bg-amber-500/10 text-amber-600 dark:text-amber-400 border border-amber-500/30'
                    : 'bg-emerald-500/10 text-emerald-700 dark:text-emerald-400 border border-emerald-500/30'}"
                >
                  {testData.summary.alive}/{testData.summary.total} Alive
                </span>
              {/if}
              {#if models.length > 0}
                <button
                  type="button"
                  onclick={() => handleTestCombo(combo, kind)}
                  disabled={isTesting}
                  class="inline-flex items-center gap-1 h-8 px-2.5 rounded-lg border border-border/70 hover:bg-surface-2 text-xs text-text-muted hover:text-text-main transition-colors cursor-pointer disabled:opacity-50"
                  title="Test all providers in this chain"
                >
                  {#if isTesting}
                    <Loader2 class="animate-spin text-brand-500 size-3.5" />
                  {:else}
                    <Play class="w-3.5 h-3.5 text-brand-500" />
                  {/if}
                  <span>{isTesting ? 'Testing...' : 'Test'}</span>
                </button>
              {/if}
              <button
                type="button"
                onclick={() => openManageDialog(combo, kind)}
                class="inline-flex items-center gap-1 h-8 px-2.5 rounded-lg bg-brand-500/10 border border-brand-500/30 text-xs font-medium text-brand-500 hover:bg-brand-500/20 transition-colors cursor-pointer"
                title="Reorder, add, or remove providers in this chain"
              >
                <Pencil class="w-3.5 h-3.5" />
                <span>Edit Chain</span>
              </button>
            </div>
          </div>

          <!-- Ordered provider pills with quick inline reorder -->
          <div class="flex flex-wrap items-center gap-1.5 min-w-0">
            {#if models.length === 0}
              <span class="text-xs text-text-muted italic">No providers configured — click Edit Chain to add providers.</span>
            {:else}
              {#each models as model, idx}
                {@const pid = model.includes('/') ? model.split('/')[0] : model}
                {@const res = testData?.results?.[model]}
                {@const isModelActive = isTesting && (testData?.activeModel ? testData.activeModel === model : !res)}
                <div
                  class="inline-flex items-center gap-1.5 rounded-lg border px-2 py-1 font-mono text-xs transition-colors {res
                    ? res.ok
                      ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400 font-medium'
                      : 'border-rose-500/40 bg-rose-500/10 text-rose-700 dark:text-rose-400 font-medium'
                    : 'border-border/60 bg-surface-2 text-text-main'}"
                  title={res ? (res.ok ? `Alive · ${res.latencyMs}ms` : `Dead · ${res.error || 'Failed'}`) : `Priority #${idx + 1}: ${model}`}
                >
                  <span class="inline-flex items-center justify-center size-4 rounded-full bg-surface text-[10px] font-bold text-text-muted border border-border/50 shrink-0">
                    {idx + 1}
                  </span>
                  <div class="size-4 rounded flex items-center justify-center bg-black/5 dark:bg-white/5 overflow-hidden shrink-0">
                    <ProviderArtwork id={pid} alt={pid} class="size-3.5 object-contain text-[8px] leading-none font-semibold" />
                  </div>
                  {#if isModelActive}
                    <Loader2 class="animate-spin text-brand-500 size-3 shrink-0" />
                  {:else if res}
                    <span
                      class="material-symbols-outlined text-[13px] {res.ok
                        ? 'text-emerald-600 dark:text-emerald-400'
                        : 'text-rose-600 dark:text-rose-400'}"
                    >
                      {res.ok ? 'check_circle' : 'cancel'}
                    </span>
                  {/if}
                  <span class="truncate max-w-[200px]">{model}</span>
                  {#if res?.ok}
                    <span class="text-[10px] opacity-75 font-sans font-normal">{res.latencyMs}ms</span>
                  {/if}
                  {#if models.length > 1}
                    <span class="inline-flex items-center gap-0.5 ml-0.5 pl-1 border-l border-border/50">
                      <button
                        type="button"
                        disabled={idx === 0}
                        onclick={() => handleMoveCardModel(combo, idx, -1)}
                        class="p-0.5 rounded hover:bg-surface disabled:opacity-25 cursor-pointer disabled:cursor-not-allowed text-text-muted hover:text-brand-500"
                        title="Move left / higher priority"
                      >
                        <ArrowUp class="w-3 h-3 -rotate-90" />
                      </button>
                      <button
                        type="button"
                        disabled={idx === models.length - 1}
                        onclick={() => handleMoveCardModel(combo, idx, 1)}
                        class="p-0.5 rounded hover:bg-surface disabled:opacity-25 cursor-pointer disabled:cursor-not-allowed text-text-muted hover:text-brand-500"
                        title="Move right / lower priority"
                      >
                        <ArrowDown class="w-3 h-3 -rotate-90" />
                      </button>
                    </span>
                  {/if}
                </div>
              {/each}
            {/if}
          </div>

          <!-- Routing mode & Tuning controls -->
          <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-2 pt-2 border-t border-border/40">
            <div class="flex flex-wrap items-center gap-2 flex-1 min-w-0">
              <div class="w-full sm:w-[230px] shrink-0">
                <select
                  value={curStrat}
                  onchange={(e) => handleSetStrategy(combo, e.currentTarget.value)}
                  class="w-full bg-surface-2 border border-border rounded-lg px-2.5 py-1.5 text-xs font-medium text-text-main focus:outline-none focus:border-brand-500 cursor-pointer"
                  aria-label="Routing strategy"
                >
                  {#each strategyOptions as strategy (strategy.value)}
                    <option value={strategy.value}>{strategy.label}</option>
                  {/each}
                </select>
              </div>

              <button
                type="button"
                onclick={() => (tuningOpen = { ...tuningOpen, [combo.id]: !isTuningOpen })}
                class="inline-flex items-center gap-1.5 h-8 px-2.5 rounded-lg border text-xs font-medium transition-colors cursor-pointer {isTuningOpen ||
                hasCustomTuning
                  ? 'bg-brand-500/10 border-brand-500/40 text-brand-500'
                  : 'border-border/70 text-text-muted hover:text-text-main hover:bg-surface-2'}"
                title="Configure order lock and sticky limit"
              >
                <SlidersHorizontal class="w-3.5 h-3.5" />
                <span>Tuning</span>
                {#if hasCustomTuning}
                  <span class="size-1.5 rounded-full bg-brand-500 shrink-0"></span>
                {/if}
              </button>

              {#if !isTuningOpen}
                <div class="hidden md:flex items-center gap-1.5 text-[11px] text-text-muted">
                  {#if isFixedOrder}
                    <span class="px-1.5 py-0.5 rounded bg-surface-2 border border-border/50">Fixed order</span>
                  {/if}
                  {#if isStickyMode && (info.stickyLimit ?? 1) > 1}
                    <span class="px-1.5 py-0.5 rounded bg-surface-2 border border-border/50">
                      Sticky ×{info.stickyLimit}
                    </span>
                  {/if}
                </div>
              {/if}
            </div>
            <span class="text-[11px] text-text-muted shrink-0 font-medium">
              {models.length} {models.length === 1 ? 'provider' : 'providers'} · Priority 1 → {models.length || 1}
            </span>
          </div>

          {#if isTuningOpen}
            <div class="mt-1 pt-3 border-t border-border/50 bg-surface-2/40 rounded-lg p-3 grid grid-cols-1 sm:grid-cols-2 gap-3 text-xs">
              <div class="flex flex-col gap-1">
                <span class="font-medium text-text-main">Model Order</span>
                <label class="flex items-center gap-2 cursor-pointer mt-1 select-none text-text-muted hover:text-text-main">
                  <input
                    type="checkbox"
                    checked={isFixedOrder}
                    onchange={(e) => handleToggleStoredOrder(combo, e.currentTarget.checked)}
                    class="size-4 rounded accent-brand-500 cursor-pointer"
                  />
                  <span>Respect stored order (always try #1 → #{models.length || 1} first)</span>
                </label>
              </div>
              <div class="flex flex-col gap-1">
                <label for="sticky-limit-{combo.id}" class="font-medium text-text-main">
                  Sticky Limit (Round Robin / Sticky)
                </label>
                <div class="flex items-center gap-2 mt-0.5">
                  <input
                    id="sticky-limit-{combo.id}"
                    type="number"
                    min="1"
                    max="100"
                    value={info.stickyLimit ?? 1}
                    onchange={(e) => handleSetStickyLimit(combo, e.currentTarget.value)}
                    disabled={!isStickyMode || isFixedOrder}
                    class="w-24 px-2.5 py-1 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500 disabled:opacity-40"
                  />
                  <span class="text-[11px] text-text-muted">requests per provider before rotating</span>
                </div>
              </div>
            </div>
          {/if}
        </div>
      </Card>
    {:else}
      <p class="text-xs text-text-muted italic py-1">Default {kind} combo is initializing…</p>
    {/if}

    <div class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 xl:grid-cols-4 gap-4 pt-1">
      {#each providers as p (p.id)}
        {@const stats = getStats(p.id, p.noAuth)}
        <a
          href="/dashboard/media-providers/{kind}/{p.id}"
          onclick={(e) => {
            e.preventDefault()
            onSelectProvider(kind, p.id)
          }}
          class="group block text-left focus:outline-none"
        >
          <div
            class="p-3 rounded-xl border border-border bg-surface hover:border-brand-500/40 hover:bg-black/[0.01] dark:hover:bg-white/[0.01] transition-all {stats.allDisabled
              ? 'opacity-50'
              : ''}"
          >
            <div class="flex min-w-0 items-center gap-3">
              <div
                class="size-8 rounded-lg flex items-center justify-center shrink-0 border border-border/40 overflow-hidden"
                style="background-color: {p.color && p.color.length > 7 ? p.color : (p.color ?? '#888') + '15'}"
              >
                <ProviderArtwork id={p.id} alt={p.name} class="size-5 object-contain rounded text-[10px] leading-none font-semibold" />
              </div>
              <div class="min-w-0 flex-1">
                <h3 class="font-semibold text-sm text-text-main group-hover:text-brand-500 transition-colors truncate">{p.name}</h3>
                <div class="flex items-center gap-1.5 mt-0.5 flex-wrap">
                  {#if p.noAuth}
                    <Badge variant="success" size="sm">Ready</Badge>
                  {:else if stats.allDisabled}
                    <Badge variant="default" size="sm">Disabled</Badge>
                  {:else if stats.total === 0}
                    <span class="text-xs text-text-muted">No connections</span>
                  {:else}
                    {#if stats.connected > 0}
                      <Badge variant="success" size="sm" dot>{stats.connected} Connected</Badge>
                    {/if}
                    {#if stats.error > 0}
                      <Badge variant="error" size="sm" dot>{stats.error} Error</Badge>
                    {/if}
                    {#if stats.connected === 0 && stats.error === 0}
                      <Badge variant="default" size="sm">{stats.total} Added</Badge>
                    {/if}
                  {/if}
                </div>
              </div>
            </div>
          </div>
        </a>
      {/each}
    </div>
  </div>
{/snippet}

<div class="flex flex-col gap-8 animate-fade-in">
  {@render sectionBlock('Web Search', Search, 'webSearch', searchProviders, searchDefaultCombo)}
  <div class="border-t border-border"></div>
  {@render sectionBlock('Web Fetch', Globe, 'webFetch', fetchProviders, fetchDefaultCombo)}
</div>

{#if managingCombo}
  <div
    class="fixed inset-0 z-50 flex items-center justify-center bg-black/50 p-4"
    onclick={(e) => {
      if (e.target === e.currentTarget) managingCombo = null
    }}
  >
    <div class="w-full max-w-xl rounded-2xl border border-border bg-surface p-6 shadow-xl space-y-4 max-h-[90vh] overflow-y-auto">
      <div class="flex items-center justify-between">
        <div class="flex items-center gap-2">
          <h3 class="text-base font-semibold text-text-main">Edit Default {managingKind === 'webFetch' ? 'Web Fetch' : 'Web Search'} Combo</h3>
        </div>
        <button onclick={() => (managingCombo = null)} class="text-text-muted hover:text-text-main cursor-pointer">
          <X class="w-5 h-5" />
        </button>
      </div>

      <div>
        <span class="block text-xs font-medium text-text-muted mb-1">Combo Name (System Default · Locked)</span>
        <div class="flex items-center justify-between px-3 py-2 text-sm rounded-lg border border-border bg-surface-2 text-text-muted">
          <code class="font-mono font-semibold text-text-main">{managingCombo.name}</code>
          <span class="inline-flex items-center gap-1 text-[11px]">
            <Lock class="w-3 h-3" />
            Protected default
          </span>
        </div>
      </div>

      <div>
        <div class="flex items-center justify-between mb-2">
          <span class="text-xs font-medium text-text-muted">Execution Priority Order (Top = Tried First · Drag or use arrows)</span>
          <span class="text-[11px] text-text-muted">{manageModels.length} selected</span>
        </div>

        {#if manageModels.length === 0}
          <p class="text-xs text-text-muted italic mb-2">No providers in this combo yet. Add at least one below.</p>
        {:else}
          <div class="space-y-1.5 mb-3 max-h-[260px] overflow-y-auto pr-1">
            {#each manageModels as model, idx}
              {@const pid = model.includes('/') ? model.split('/')[0] : model}
              {@const meta = getProviderMeta(model, managingKind)}
              {@const stats = meta ? getStats(meta.id, meta.noAuth) : null}
              <div
                draggable="true"
                ondragstart={(e) => handleDragStart(e, idx)}
                ondragover={(e) => handleDragOver(e, idx)}
                ondragleave={() => handleDragLeave(idx)}
                ondrop={(e) => handleDrop(e, idx)}
                ondragend={handleDragEnd}
                role="listitem"
                class="flex items-center justify-between gap-2 px-2.5 py-1.5 rounded-xl border border-border bg-bg text-xs transition-all {draggedIdx ===
                idx
                  ? 'opacity-40 bg-brand-500/10'
                  : dragOverIdx === idx
                    ? 'border-2 border-brand-500 bg-brand-500/5'
                    : 'hover:border-brand-500/40'}"
              >
                <div class="flex items-center gap-2 min-w-0 flex-1">
                  <GripVertical class="w-3.5 h-3.5 text-text-muted/60 cursor-grab active:cursor-grabbing shrink-0" />
                  <span class="inline-flex items-center justify-center size-5 rounded-full bg-surface-2 text-[10px] font-bold text-text-muted border border-border/50 shrink-0">
                    {idx + 1}
                  </span>
                  <div class="size-5 rounded flex items-center justify-center bg-black/5 dark:bg-white/5 border border-border/40 overflow-hidden shrink-0">
                    <ProviderArtwork id={pid} alt={pid} class="size-3.5 object-contain text-[8px] leading-none font-semibold" />
                  </div>
                  <span class="font-mono font-medium text-text-main truncate">{model}</span>
                  {#if meta?.noAuth}
                    <Badge variant="success" size="sm">Ready</Badge>
                  {:else if stats && stats.connected > 0}
                    <Badge variant="success" size="sm" dot>{stats.connected}</Badge>
                  {:else if stats}
                    <Badge variant="default" size="sm">No key</Badge>
                  {/if}
                </div>

                <div class="flex items-center gap-1 shrink-0">
                  <button
                    type="button"
                    onclick={() => moveManageModel(idx, -1)}
                    disabled={idx === 0}
                    class="size-6 flex items-center justify-center rounded border border-border/60 bg-surface-2 text-text-muted hover:text-brand-500 disabled:opacity-25 cursor-pointer disabled:cursor-not-allowed"
                    title="Move up"
                  >
                    <ArrowUp class="w-3 h-3" />
                  </button>
                  <button
                    type="button"
                    onclick={() => moveManageModel(idx, 1)}
                    disabled={idx === manageModels.length - 1}
                    class="size-6 flex items-center justify-center rounded border border-border/60 bg-surface-2 text-text-muted hover:text-brand-500 disabled:opacity-25 cursor-pointer disabled:cursor-not-allowed"
                    title="Move down"
                  >
                    <ArrowDown class="w-3 h-3" />
                  </button>
                  <button
                    type="button"
                    onclick={() => removeModelFromManage(idx)}
                    class="p-1 rounded text-text-muted hover:text-red-500 hover:bg-red-500/10 cursor-pointer"
                    title="Remove"
                  >
                    <X class="w-3.5 h-3.5" />
                  </button>
                </div>
              </div>
            {/each}
          </div>
        {/if}

        <span class="block text-xs font-medium text-text-muted mb-1.5">Add Providers</span>
        <div class="flex flex-wrap gap-1.5 mb-3">
          {#each (managingKind === 'webFetch' ? fetchProviders : searchProviders) as p}
            {@const suffix = managingKind === 'webFetch' ? '/fetch' : '/search'}
            {@const isAdded = manageModels.includes(`${p.id}${suffix}`) || manageModels.includes(p.id)}
            <button
              type="button"
              onclick={() => addModelToManage(p)}
              disabled={isAdded}
              class="px-2.5 py-1 text-xs rounded-lg border border-border bg-surface-2 hover:bg-surface-3 text-text-main flex items-center gap-1.5 cursor-pointer disabled:opacity-40 disabled:cursor-not-allowed"
            >
              <Plus class="w-3.5 h-3.5" />
              <span>{p.name}</span>
            </button>
          {/each}
        </div>

        <div class="flex items-center gap-2">
          <input
            type="text"
            bind:value={customProviderInput}
            placeholder={managingKind === 'webFetch' ? 'Optional custom entry (e.g. jina-reader/fetch)' : 'Optional custom model (e.g. gemini/gemini-2.5-flash)'}
            onkeydown={(e) => e.key === 'Enter' && (e.preventDefault(), addCustomEntry())}
            class="flex-1 px-2.5 py-1.5 text-xs font-mono rounded-lg border border-border bg-bg text-text-main focus:outline-none focus:border-brand-500"
          />
          <Button variant="secondary" size="sm" onclick={addCustomEntry}>Add</Button>
        </div>
      </div>

      {#if saveError}
        <p class="text-xs text-rose-500 font-medium">{saveError}</p>
      {/if}

      <div class="flex items-center justify-between pt-4 border-t border-border">
        <span class="text-[11px] text-text-muted">Singleton default · cannot be deleted</span>
        <div class="flex gap-2">
          <Button variant="secondary" size="sm" onclick={() => (managingCombo = null)}>Cancel</Button>
          <Button size="sm" loading={isSubmitting} onclick={handleSaveCombo}>Save Changes</Button>
        </div>
      </div>
    </div>
  </div>
{/if}
