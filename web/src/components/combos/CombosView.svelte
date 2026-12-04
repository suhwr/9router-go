<script lang="ts">
  import {
    ArrowLeft,
    Layers,
    LayoutGrid,
    List,
    Pencil,
    Search,
    X
  } from 'lucide-svelte'
  import { api, type Combo, type ComboGroup, type ProviderConnection, type ProviderNode, type SmartRule } from '../../api/client'
  import {
    ALL_COMBOS_GROUP_SLUG,
    UNGROUPED_GROUP_SLUG,
    assignCombosToGroup,
    buildComboGroupBuckets,
    moveComboInBucket,
    moveGroup,
    moveGroupToIndex,
    removeCombosFromGroups,
    renameComboInGroups,
    type ComboGroupBucket,
  } from './groups'
  import ComboGroupModal from './ComboGroupModal.svelte'
  import ComboGroupsOverview from './ComboGroupsOverview.svelte'
  import {
    clearJudgeModel,
    comboStrategyOptions,
    getComboModels,
    INHERIT_STRATEGY,
    parseCapacityAdapterSettings,
    updateComboStrategy,
    updateComboBudgetCalls,
    updateComboBudgetWindow,
    updateComboContextWindowMode,
    updateComboContextWindow,
    updateFirstTokenGrace,
    updateFirstTokenTimeout,
    updateJudgeModel,
    updateRouterModel,
    updateSmartPolicy,
    type CapacityAdapterState,
    type ComboStrategyInfo
  } from './types'
  import SmartPolicyModal from './SmartPolicyModal.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import ComboCard from './ComboCard.svelte'
  import CombosHeader from './CombosHeader.svelte'
  import CreateComboModal from './CreateComboModal.svelte'
  import ModelPickerModal from './ModelPickerModal.svelte'
  import CapacityAdapterSection from './CapacityAdapterSection.svelte'
  import ConfirmModal from '../../lib/ui/ConfirmModal.svelte'
  import { copyToClipboard } from '../../lib/clipboard'
  interface Props {
    combos?: Combo[]
    connections?: ProviderConnection[]
    providerNodes?: ProviderNode[]
    onRefresh: () => void
    isCreatingOpen?: boolean
    selectedGroupSlug?: string | null
    onSelectGroup?: (slug: string) => void
    onBackToGroups?: () => void
  }

  let {
    combos = [],
    connections = [],
    providerNodes = [],
    onRefresh,
    isCreatingOpen = $bindable(false),
    selectedGroupSlug = null,
    onSelectGroup,
    onBackToGroups,
  }: Props = $props()

  // Upstream parity (combos page.js fetchData): webSearch/webFetch combos
  // (notably search-combo) live under media-providers/web, not here. The
  // auto-generated kinds are llm combos too and stay visible here.
  function isLlmCombo(c: Combo): boolean {
    if (c.kind && c.kind !== 'llm' && !c.kind.startsWith('auto-')) return false
    if (
      c.name === 'search-combo' ||
      c.name.startsWith('search-combo-') ||
      c.name === 'fetch-combo' ||
      c.name.startsWith('fetch-combo-')
    ) {
      return false
    }
    return true
  }
  let llmCombos = $derived(combos.filter(isLlmCombo))

  let comboStrategies = $state<Record<string, ComboStrategyInfo>>({})
  let comboGroups = $state<ComboGroup[]>([])
  let comboUngroupedOrder = $state<string[]>([])
  let viewMode = $state<'compact' | 'detailed'>(
    typeof window !== 'undefined' && window.localStorage.getItem('9router_combos_view_mode') === 'detailed'
      ? 'detailed'
      : 'compact'
  )
  let groupModalOpen = $state(false)
  let editingGroup = $state<ComboGroup | null>(null)
  let isSavingGroup = $state(false)
  let confirmDeleteGroup = $state<ComboGroup | null>(null)
  let bulkGroupTarget = $state('')
  let draggedComboName = $state<string | null>(null)
  let dragOverComboName = $state<string | null>(null)
  let capacityAdapter = $state<CapacityAdapterState>({
    vision: { enabled: true, roundRobin: false, models: ['ag/gemini-3.8-flash-high'] },
    audioInput: { enabled: true, roundRobin: false, models: [] },
  })
  // Upstream #4576: the inherit option has to name what it inherits, and an
  // inheriting combo still routes with the global mode, so the value has to be
  // here even though nothing else on this page reads it.
  let globalComboStrategy = $state('first-model')
  let copiedId = $state<string | null>(null)

  // Edit / Create Modal state
  let editingCombo = $state<Combo | null>(null)
  let modalModels = $state<string[]>([])
  let isSavingCombo = $state(false)
  let comboSaveError = $state('')
  let modalNameResetKey = $state(0)

  // Model Picker Modal state
  let showModelPicker = $state(false)
  let modelPickerTarget = $state<'combo' | 'vision' | 'audio' | 'judge' | 'router'>('combo')
  let policyCombo = $state<Combo | null>(null)

  // Confirm Delete Modal state (upstream confirmState parity). Carries the ids
  // to remove.
  let confirmState = $state<{ name: string; ids: string[] } | null>(null)

  // Selection drives the bulk bar below the list, matching upstream: a checkbox
  // per card plus a "Select all" that names the count, and bulk strategy /
  // delete / clear actions that only exist while something is selected. The
  // Set is re-created on every change so Svelte 5 sees it (mutating in place is
  // not tracked).
  let selectedIds = $state<Set<string>>(new Set())

  // Upstream 9b4ea9eb: the list takes a search box filtering on the combo name
  // and its member model ids, case-insensitively, so both "deepseek" and
  // "deepseek-v4.1-flash" find the right rows.
  let searchQuery = $state('')
  let normalizedQuery = $derived(searchQuery.trim().toLowerCase())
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

  async function handleTestCombo(combo: Combo) {
    if (!combo?.id || testingCombos[combo.id]) return
    const models = getComboModels(combo)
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
          const res = await api.testComboModels(combo.id, { models: [model], kind: combo.kind || 'llm' })
          if (res?.results?.[0]) {
            currentResults[model] = res.results[0]
          } else {
            currentResults[model] = {
              ok: false,
              latencyMs: 0,
              error: 'Failed',
            }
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
  let partition = $derived(buildComboGroupBuckets(llmCombos, comboGroups, comboUngroupedOrder))
  let moveGroups = $derived([
    ...comboGroups.map((g) => ({ slug: g.slug, name: g.name })),
    { slug: UNGROUPED_GROUP_SLUG, name: 'Ungrouped' },
  ])
  let activeBucket = $derived.by((): ComboGroupBucket | null => {
    if (!selectedGroupSlug) return null
    if (selectedGroupSlug === UNGROUPED_GROUP_SLUG) return partition.ungrouped
    if (selectedGroupSlug === ALL_COMBOS_GROUP_SLUG) return partition.all
    return partition.customGroups.find((g) => g.slug === selectedGroupSlug) || null
  })
  let activeCombos = $derived(selectedGroupSlug ? (activeBucket?.combos || []) : llmCombos)
  let filteredCombos = $derived(
    normalizedQuery
      ? activeCombos.filter(
          (c) =>
            (c.name || '').toLowerCase().includes(normalizedQuery) ||
            getComboModels(c).some((m) => m.toLowerCase().includes(normalizedQuery))
        )
      : activeCombos
  )

  let lastSlugSeen = $state<string | null>(null)
  $effect(() => {
    const slug = selectedGroupSlug ?? null
    if (slug !== lastSlugSeen) {
      lastSlugSeen = slug
      selectedIds = new Set()
      bulkGroupTarget = ''
      searchQuery = ''
      draggedComboName = null
      dragOverComboName = null
    }
  })

  function setViewMode(mode: 'compact' | 'detailed') {
    viewMode = mode
    if (typeof window !== 'undefined') {
      try {
        window.localStorage.setItem('9router_combos_view_mode', mode)
      } catch {
        /* ignore storage failures */
      }
    }
  }

  function toggleSelect(combo: Combo) {
    const next = new Set(selectedIds)
    if (next.has(combo.id)) next.delete(combo.id)
    else next.add(combo.id)
    selectedIds = next
  }

  let selectedCombos = $derived(llmCombos.filter((c) => selectedIds.has(c.id)))
  // Select-all follows the search: with a query active it must only reach the
  // rows on screen, otherwise a bulk Delete would take out hidden combos.
  let allSelected = $derived(
    filteredCombos.length > 0 && filteredCombos.every((c) => selectedIds.has(c.id))
  )

  function toggleSelectAll() {
    selectedIds = allSelected ? new Set() : new Set(filteredCombos.map((c) => c.id))
  }

  function clearSelection() {
    selectedIds = new Set()
  }

  async function loadSettings() {
    try {
      const s = await api.getSettings()
      if (s?.comboStrategies && typeof s.comboStrategies === 'object') {
        comboStrategies = s.comboStrategies as Record<string, ComboStrategyInfo>
      }
      if (Array.isArray(s?.comboGroups)) {
        comboGroups = s.comboGroups
      }
      if (Array.isArray(s?.comboUngroupedOrder)) {
        comboUngroupedOrder = s.comboUngroupedOrder
      }
      if (typeof s?.comboStrategy === 'string') {
        globalComboStrategy = s.comboStrategy
      }
      if (s?.capacityAdapter && typeof s.capacityAdapter === 'object') {
        capacityAdapter = parseCapacityAdapterSettings(s.capacityAdapter as Record<string, unknown>)
      }
    } catch (e) {
      console.error('Failed to load settings:', e)
    }
  }

  async function saveGroupState(nextGroups: ComboGroup[], nextUngroupedOrder: string[], refresh = false) {
    const prevGroups = comboGroups
    const prevUngrouped = comboUngroupedOrder
    comboGroups = nextGroups
    comboUngroupedOrder = nextUngroupedOrder
    try {
      await api.patchSettings({
        comboGroups: nextGroups,
        comboUngroupedOrder: nextUngroupedOrder,
      })
      if (refresh) onRefresh()
    } catch (e) {
      comboGroups = prevGroups
      comboUngroupedOrder = prevUngrouped
      console.error('Failed to save combo groups:', e)
    }
  }

  function openCreateGroupModal() {
    editingGroup = null
    groupModalOpen = true
  }

  function openEditGroupModal(group: ComboGroup) {
    editingGroup = group
    groupModalOpen = true
  }

  async function handleSaveGroup(data: { slug: string; name: string; description: string }) {
    isSavingGroup = true
    try {
      const prevSlug = editingGroup?.slug
      const nextGroups = editingGroup
        ? comboGroups.map((g) =>
            g.slug === prevSlug
              ? {
                  ...g,
                  slug: data.slug,
                  name: data.name,
                  description: data.description || undefined,
                }
              : g
          )
        : [
            ...comboGroups,
            {
              slug: data.slug,
              name: data.name,
              description: data.description || undefined,
              comboNames: [],
            },
          ]
      await saveGroupState(nextGroups, comboUngroupedOrder, true)
      groupModalOpen = false
      if (editingGroup && selectedGroupSlug === prevSlug && prevSlug !== data.slug) {
        onSelectGroup?.(data.slug)
      }
      editingGroup = null
    } finally {
      isSavingGroup = false
    }
  }

  async function handleDeleteGroupConfirm() {
    if (!confirmDeleteGroup) return
    const target = confirmDeleteGroup
    confirmDeleteGroup = null
    const nextGroups = comboGroups.filter((g) => g.slug !== target.slug)
    const nextUngrouped = [...comboUngroupedOrder, ...(target.comboNames || [])]
    await saveGroupState(nextGroups, nextUngrouped, true)
    if (selectedGroupSlug === target.slug) {
      onBackToGroups?.()
    }
  }

  function handleMoveGroup(slug: string, delta: -1 | 1) {
    const nextGroups = moveGroup(comboGroups, slug, delta)
    if (nextGroups === comboGroups) return
    void saveGroupState(nextGroups, comboUngroupedOrder)
  }

  function handleDropGroup(fromSlug: string, toSlug: string) {
    const nextGroups = moveGroupToIndex(comboGroups, fromSlug, toSlug)
    if (nextGroups === comboGroups) return
    void saveGroupState(nextGroups, comboUngroupedOrder)
  }

  function handleMoveCombo(combo: Combo, delta: -1 | 1) {
    if (!selectedGroupSlug) return
    const next = moveComboInBucket(
      comboGroups,
      comboUngroupedOrder,
      llmCombos,
      selectedGroupSlug,
      combo.name,
      { delta }
    )
    void saveGroupState(next.comboGroups, next.comboUngroupedOrder)
  }

  function handleComboDragStart(e: DragEvent, combo: Combo) {
    draggedComboName = combo.name
    if (e.dataTransfer) {
      e.dataTransfer.effectAllowed = 'move'
      e.dataTransfer.setData('text/plain', combo.name)
    }
  }

  function handleComboDragOver(e: DragEvent, combo: Combo) {
    if (!draggedComboName || draggedComboName === combo.name) return
    e.preventDefault()
    if (e.dataTransfer) e.dataTransfer.dropEffect = 'move'
    dragOverComboName = combo.name
  }

  function handleComboDrop(e: DragEvent, targetCombo: Combo) {
    e.preventDefault()
    const fromName = draggedComboName || e.dataTransfer?.getData('text/plain') || ''
    draggedComboName = null
    dragOverComboName = null
    if (!selectedGroupSlug || !fromName || fromName === targetCombo.name) return
    const next = moveComboInBucket(
      comboGroups,
      comboUngroupedOrder,
      llmCombos,
      selectedGroupSlug,
      fromName,
      { targetName: targetCombo.name }
    )
    void saveGroupState(next.comboGroups, next.comboUngroupedOrder)
  }

  function handleComboDragEnd() {
    draggedComboName = null
    dragOverComboName = null
  }

  function handleMoveSingleComboToGroup(combo: Combo, targetSlug: string) {
    const next = assignCombosToGroup(comboGroups, comboUngroupedOrder, [combo.name], targetSlug)
    void saveGroupState(next.comboGroups, next.comboUngroupedOrder)
  }

  async function handleApplyBulkGroup() {
    if (!bulkGroupTarget || selectedCombos.length === 0) return
    const names = selectedCombos.map((c) => c.name)
    const next = assignCombosToGroup(comboGroups, comboUngroupedOrder, names, bulkGroupTarget)
    bulkGroupTarget = ''
    clearSelection()
    await saveGroupState(next.comboGroups, next.comboUngroupedOrder)
  }

  function comboGroupLabel(combo: Combo): string {
    return partition.comboGroupByName.get(combo.name)?.name || 'Ungrouped'
  }

  function currentComboGroupSlug(combo: Combo): string {
    return partition.comboGroupByName.get(combo.name)?.slug || UNGROUPED_GROUP_SLUG
  }

  $effect(() => { loadSettings() })
  // Reset the create form once per open. Unguarded, this looped forever: the
  // effect bumps `modalNameResetKey`, which the `{#key}` block below reads, that
  // block re-creates CreateComboModal, and that re-queues the effect. Svelte
  // aborted the flush with effect_update_depth_exceeded after 1000 rounds, so
  // "Add Model" never opened the picker at all.
  let createSessionOpen = $state(false)
  $effect(() => {
    if (!isCreatingOpen) {
      createSessionOpen = false
      return
    }
    if (editingCombo || createSessionOpen) return
    createSessionOpen = true
    modalModels = []
    modalNameResetKey += 1
  })

  function copyName(name: string, id: string) {
    copyToClipboard(name)
    copiedId = id
    setTimeout(() => {
      if (copiedId === id) copiedId = null
    }, 2000)
  }

  async function handleSetStrategy(combo: Combo, newStrategy: string) {
    const updated = updateComboStrategy(comboStrategies, combo.name, newStrategy)
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      // `inherit` is a dashboard-only value: the combo row has no override to
      // write, and the server would read the literal string as a strategy the
      // router does not implement.
      if (newStrategy !== INHERIT_STRATEGY) {
        await api.updateCombo(combo.id, { strategy: newStrategy })
      }
      onRefresh()
    } catch (e) {
      console.error('Failed to update combo strategy:', e)
    }
  }
  // Respect stored order lives beside the strategy dropdown because it
  // modifies how that strategy behaves: the rotation is skipped and the
  // stored list is walked as-is. The capability reorder still runs, so a
  // request that needs vision floats a capable model to the front.
  async function handleToggleStoredOrder(combo: Combo, respect: boolean) {
    const updated = { ...comboStrategies }
    updated[combo.name] = { ...(updated[combo.name] || {}), respectStoredOrder: respect }
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      onRefresh()
    } catch (e) {
      console.error('Failed to update stored-order flag:', e)
    }
  }

  async function handleToggleWebTools(combo: Combo, enabled: boolean) {
    const previous = comboStrategies
    const updated = { ...comboStrategies }
    updated[combo.name] = { ...(updated[combo.name] || {}), webToolsEnabled: enabled }
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      onRefresh()
    } catch (e) {
      console.error('Failed to update web-tools flag:', e)
      if (comboStrategies === updated) comboStrategies = previous
    }
  }

  async function handleSetResponseTimeout(combo: Combo, timeoutMs: number) {
    const previous = comboStrategies
    const updated = updateFirstTokenTimeout(comboStrategies, combo.name, timeoutMs)
    if (updated === previous) return
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
    } catch (e) {
      if (comboStrategies === updated) comboStrategies = previous
      console.error('Failed to update model response timeout:', e)
    }
  }
  // The budget ceiling sits beside the strategy for the same reason the
  // stored-order flag does: it decides how long the combo keeps serving.
  async function handleSetBudgetCalls(combo: Combo, budgetCalls: number) {
    const previous = comboStrategies
    const updated = updateComboBudgetCalls(comboStrategies, combo.name, budgetCalls)
    if (updated === previous) return
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      onRefresh()
    } catch (e) {
      if (comboStrategies === updated) comboStrategies = previous
      console.error('Failed to update combo budget:', e)
    }
  }
  // The window rides along with the ceiling: setting a ceiling without a
  // window leaves the backend default, so the two are edited in one place.
  async function handleSetBudgetWindow(combo: Combo, windowMs: number) {
    const previous = comboStrategies
    const updated = updateComboBudgetWindow(comboStrategies, combo.name, windowMs)
    if (updated === previous) return
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
      onRefresh()
    } catch (e) {
      if (comboStrategies === updated) comboStrategies = previous
      console.error('Failed to update combo budget window:', e)
    }
  }
// The advertised context window mode rides beside the budget: min/max/min
// fallback decide what /v1/models promises, and custom needs its own
// explicit window written alongside it.
async function handleSetContextWindowMode(
  combo: Combo,
  mode: 'min' | 'max' | 'custom' | null
) {
  const previous = comboStrategies
  const updated = updateComboContextWindowMode(comboStrategies, combo.name, mode)
  if (updated === previous) return
  comboStrategies = updated
  try {
    await api.patchSettings({ comboStrategies: updated })
    onRefresh()
  } catch (e) {
    if (comboStrategies === updated) comboStrategies = previous
    console.error('Failed to update combo context window mode:', e)
  }
}
async function handleSetContextWindow(combo: Combo, contextWindow: number) {
  const previous = comboStrategies
  const updated = updateComboContextWindow(comboStrategies, combo.name, contextWindow)
  if (updated === previous) return
  comboStrategies = updated
  try {
    await api.patchSettings({ comboStrategies: updated })
    onRefresh()
  } catch (e) {
    if (comboStrategies === updated) comboStrategies = previous
    console.error('Failed to update combo context window:', e)
  }
}

  async function handleSetJudge(comboName: string, judgeModel: string) {
    const updated = updateJudgeModel(comboStrategies, comboName, judgeModel)
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
    } catch (e) {
      console.error('Failed to update judge model:', e)
    }
  }

  async function clearJudge(comboName: string) {
    const updated = clearJudgeModel(comboStrategies, comboName)
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
    } catch (e) {
      console.error('Failed to clear judge:', e)
    }
  }

  async function handleSetRouterModel(comboName: string, routerModel: string) {
    const updated = updateRouterModel(comboStrategies, comboName, routerModel)
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
    } catch (e) {
      console.error('Failed to set smart router model:', e)
    }
  }

  async function handleSaveSmartPolicy(
    comboName: string,
    cfg: { smartPolicy: string; sessionSticky: boolean; confidenceThreshold: number }
  ) {
    const updated = updateSmartPolicy(comboStrategies, comboName, cfg)
    comboStrategies = updated
    try {
      await api.patchSettings({ comboStrategies: updated })
    } catch (e) {
      console.error('Failed to save smart policy:', e)
    }
  }

  async function saveCapacityAdapter(next: CapacityAdapterState) {
    capacityAdapter = next
    try {
      await api.patchSettings({ capacityAdapter: next })
    } catch (e) {
      console.error('Failed to update capacity adapter:', e)
    }
  }

  function openCreateModal() {
    editingCombo = null
    modalModels = []
    comboSaveError = ''
    isCreatingOpen = true
  }
  function openEditModal(combo: Combo) {
    editingCombo = combo
    modalModels = [...getComboModels(combo)]
    comboSaveError = ''
    isCreatingOpen = true
  }
  function closeModal() {
    isCreatingOpen = false
    editingCombo = null
    comboSaveError = ''
  }

  async function handleSaveCombo(
    name: string,
    models: string[],
    matchRules: SmartRule[],
    timeoutMs: number,
    graceMs: number | undefined,
    customPrompt: string,
    groupSlug: string
  ) {
    isSavingCombo = true
    comboSaveError = ''
    try {
      const previousName = editingCombo?.name
      if (editingCombo) {
        await api.updateCombo(editingCombo.id, { name, models, matchRules, customPrompt })
      } else {
        await api.createCombo({ name, models, strategy: 'fallback', matchRules, customPrompt })
      }
      // Strategies are keyed by combo name, so the timeout and grace are
      // written under the saved name, in one patch, and only when they differ
      // from what is stored: a plain save must not create an empty strategy row.
      const stored = comboStrategies[name]
      if ((stored?.firstTokenTimeoutMs ?? 0) !== timeoutMs || stored?.firstTokenGraceMs !== graceMs) {
        const updated = updateFirstTokenGrace(
          updateFirstTokenTimeout(comboStrategies, name, timeoutMs),
          name,
          graceMs
        )
        await api.patchSettings({ comboStrategies: updated })
        comboStrategies = updated
      }
      let nextGroups = comboGroups
      let nextUngrouped = comboUngroupedOrder
      if (previousName && previousName !== name) {
        const renamed = renameComboInGroups(nextGroups, nextUngrouped, previousName, name)
        nextGroups = renamed.comboGroups
        nextUngrouped = renamed.comboUngroupedOrder
      }
      const prevGroupSlug = previousName
        ? partition.comboGroupByName.get(previousName)?.slug || UNGROUPED_GROUP_SLUG
        : UNGROUPED_GROUP_SLUG
      const desiredGroupSlug = groupSlug || UNGROUPED_GROUP_SLUG
      if (desiredGroupSlug !== prevGroupSlug || (previousName && previousName !== name)) {
        const assigned = assignCombosToGroup(nextGroups, nextUngrouped, [name], desiredGroupSlug)
        await saveGroupState(assigned.comboGroups, assigned.comboUngroupedOrder)
      }
      closeModal()
      onRefresh()
    } catch (e) {
      // A refused write (the name already addresses a combo, a model alias or
      // a custom model id) must be visible, or the guard looks inert.
      comboSaveError = e instanceof Error ? e.message : String(e)
      console.error('Failed to save combo:', e)
    } finally {
      isSavingCombo = false
    }
  }

  // Applying the rules on demand covers what no model write announces: a
  // catalogue sync that published new models, or a restore.
  let isReconciling = $state(false)
  let reconcileNote = $state('')
  async function handleReconcile() {
    isReconciling = true
    reconcileNote = ''
    try {
      const res = await api.reconcileCombos()
      const parts: string[] = [`${res.reconciled} combo${res.reconciled === 1 ? '' : 's'} updated`]
      if (res.added?.length) parts.push(`+${res.added.length} added`)
      if (res.removed?.length) parts.push(`-${res.removed.length} removed`)
      reconcileNote = parts.join(' · ')
      onRefresh()
    } catch (e) {
      reconcileNote = e instanceof Error ? e.message : String(e)
      console.error('Failed to reconcile combos:', e)
    } finally {
      isReconciling = false
    }
  }

  function openModelPicker(target: 'combo' | 'vision' | 'audio' | 'judge' | 'router') {
    modelPickerTarget = target
    showModelPicker = true
  }

  let addedModelValues = $derived.by(() => {
    if (modelPickerTarget === 'combo') return modalModels
    if (modelPickerTarget === 'vision') return capacityAdapter.vision.models
    if (modelPickerTarget === 'audio') return capacityAdapter.audioInput.models
    if (modelPickerTarget === 'judge') {
      const judge = editingCombo?.name ? comboStrategies[editingCombo.name]?.judgeModel : undefined
      return judge ? [judge] : []
    }
    if (modelPickerTarget === 'router') {
      const router = editingCombo?.name ? comboStrategies[editingCombo.name]?.routerModel : undefined
      return router ? [router] : []
    }
    return []
  })

  function handleSelectModel(val: string) {
    if (modelPickerTarget === 'combo') {
      if (!modalModels.includes(val)) modalModels = [...modalModels, val]
    } else if (modelPickerTarget === 'vision') {
      const cur = capacityAdapter.vision.models
      if (!cur.includes(val)) {
        saveCapacityAdapter({ ...capacityAdapter, vision: { ...capacityAdapter.vision, models: [...cur, val] } })
      }
    } else if (modelPickerTarget === 'audio') {
      const cur = capacityAdapter.audioInput.models
      if (!cur.includes(val)) {
        saveCapacityAdapter({ ...capacityAdapter, audioInput: { ...capacityAdapter.audioInput, models: [...cur, val] } })
      }
    } else if (modelPickerTarget === 'judge' && editingCombo) {
      handleSetJudge(editingCombo.name, val)
      showModelPicker = false
    } else if (modelPickerTarget === 'router' && editingCombo) {
      handleSetRouterModel(editingCombo.name, val)
      showModelPicker = false
    }
  }

  function handleDeselectModel(val: string) {
    if (modelPickerTarget === 'combo') {
      modalModels = modalModels.filter((m) => m !== val)
    } else if (modelPickerTarget === 'vision') {
      const cur = capacityAdapter.vision.models
      saveCapacityAdapter({ ...capacityAdapter, vision: { ...capacityAdapter.vision, models: cur.filter((m) => m !== val) } })
    } else if (modelPickerTarget === 'audio') {
      const cur = capacityAdapter.audioInput.models
      saveCapacityAdapter({ ...capacityAdapter, audioInput: { ...capacityAdapter.audioInput, models: cur.filter((m) => m !== val) } })
    } else if (modelPickerTarget === 'judge' && editingCombo) {
      clearJudge(editingCombo.name)
      showModelPicker = false
    } else if (modelPickerTarget === 'router' && editingCombo) {
      handleSetRouterModel(editingCombo.name, '')
      showModelPicker = false
    }
  }
  async function handleDeleteCombos() {
    if (!confirmState) return
    const ids = confirmState.ids
    const deletedNames = llmCombos.filter((c) => ids.includes(c.id)).map((c) => c.name)
    let deleted = 0
    for (const id of ids) {
      try {
        await api.deleteCombo(id)
        deleted++
      } catch (e) {
        console.error(`Failed to delete combo ${id}:`, e)
      }
    }
    if (deletedNames.length > 0) {
      const cleaned = removeCombosFromGroups(comboGroups, comboUngroupedOrder, deletedNames)
      if (cleaned.comboGroups !== comboGroups || cleaned.comboUngroupedOrder !== comboUngroupedOrder) {
        await saveGroupState(cleaned.comboGroups, cleaned.comboUngroupedOrder)
      }
    }
    confirmState = null
    clearSelection()
    onRefresh()
    if (deleted < ids.length) {
      alert(`Deleted ${deleted} of ${ids.length} combo(s). The rest could not be removed.`)
    }
  }

  function handleDeleteSelected() {
    if (selectedCombos.length === 0) return
    confirmState = {
      name: selectedCombos.map((c) => c.name).join(', '),
      ids: selectedCombos.map((c) => c.id),
    }
  }

  let bulkStrategy = $state('')

  // Upstream writes the strategy through the same settings patch a single card
  // uses, then one updateCombo per row: comboStrategies is keyed by combo NAME,
  // so it has to be rewritten as a whole or the last write wins.
  async function handleApplyBulkStrategy() {
    if (!bulkStrategy || selectedCombos.length === 0) return
    const targets = selectedCombos
    let next = comboStrategies
    for (const combo of targets) {
      next = updateComboStrategy(next, combo.name, bulkStrategy)
    }
    comboStrategies = next
    try {
      await api.patchSettings({ comboStrategies: next })
      // `inherit` is dashboard-only: it removes the override, so there is no
      // strategy to write on the combo row. Sending the literal string would
      // hand the router a mode it does not implement.
      if (bulkStrategy !== INHERIT_STRATEGY) {
        for (const combo of targets) {
          await api.updateCombo(combo.id, { strategy: bulkStrategy })
        }
      }
      bulkStrategy = ''
      onRefresh()
    } catch (e) {
      alert(
        'Failed to set strategy: ' + (e instanceof Error ? e.message : String(e))
      )
    }
  }

</script>

<div class="flex min-w-0 flex-col gap-4 px-1 sm:px-0">
  <CombosHeader onCreateClick={openCreateModal} />

  {#if !selectedGroupSlug}
    <!-- Overview Mode (/dashboard/combos): Group Cards + Global Cross-Group Search -->
    <ComboGroupsOverview
      customGroups={partition.customGroups}
      ungroupedBucket={partition.ungrouped}
      allBucket={partition.all}
      {comboStrategies}
      {globalComboStrategy}
      {searchQuery}
      {isReconciling}
      {reconcileNote}
      onSearchChange={(q) => (searchQuery = q)}
      onSelectGroup={(slug) => onSelectGroup?.(slug)}
      onCreateGroup={openCreateGroupModal}
      onEditGroup={openEditGroupModal}
      onDeleteGroup={(grp) => (confirmDeleteGroup = grp)}
      onMoveGroup={handleMoveGroup}
      onDropGroup={handleDropGroup}
      onCreateCombo={openCreateModal}
      onReconcile={handleReconcile}
    />

    {#if normalizedQuery}
      {#if filteredCombos.length === 0}
        <Card>
          <div class="text-center py-10">
            <p class="text-text-main font-medium mb-1">No combos match “{searchQuery.trim()}”</p>
            <p class="text-sm text-text-muted mb-4">
              Try a shorter query, or clear the search to see all groups.
            </p>
            <Button variant="secondary" onclick={() => (searchQuery = '')}>Clear search</Button>
          </div>
        </Card>
      {:else}
        <div class="flex flex-col gap-2">
          <div class="flex items-center justify-between text-xs text-text-muted px-1">
            <span>{filteredCombos.length} match{filteredCombos.length === 1 ? '' : 'es'} across all groups</span>
          </div>
          {#each filteredCombos as combo (combo.id)}
            <ComboCard
              {combo}
              strategyInfo={comboStrategies[combo.name]}
              globalStrategy={globalComboStrategy}
              {copiedId}
              compact={true}
              groupBadge={comboGroupLabel(combo)}
              {moveGroups}
              currentGroupSlug={currentComboGroupSlug(combo)}
              onMoveToGroup={handleMoveSingleComboToGroup}
              onSetStrategy={handleSetStrategy}
              onSetResponseTimeout={handleSetResponseTimeout}
              onToggleStoredOrder={handleToggleStoredOrder}
              onToggleWebTools={handleToggleWebTools}
              onSetBudgetCalls={handleSetBudgetCalls}
              onSetBudgetWindow={handleSetBudgetWindow}
              onSetContextWindowMode={handleSetContextWindowMode}
              onSetContextWindow={handleSetContextWindow}
              onOpenJudgePicker={(c) => { editingCombo = c; openModelPicker('judge') }}
              onClearJudge={clearJudge}
              onOpenRouterPicker={(c) => { editingCombo = c; openModelPicker('router') }}
              onOpenPolicyModal={(c) => (policyCombo = c)}
              onCopy={copyName}
              onEdit={openEditModal}
              onDelete={(c) => (confirmState = { name: c.name, ids: [c.id] })}
              onTest={handleTestCombo}
              isTesting={!!testingCombos[combo.id]}
              testData={comboTestResults[combo.id]}
              isSelected={selectedIds.has(combo.id)}
              onToggleSelect={toggleSelect}
              {providerNodes}
            />
          {/each}
        </div>
      {/if}
    {/if}
  {:else if !activeBucket}
    <!-- Unknown group slug fallback -->
    <Card>
      <div class="flex flex-col items-center text-center py-10 gap-3">
        <Layers class="w-10 h-10 text-text-muted opacity-50" />
        <div>
          <p class="text-sm font-semibold text-text-main">Group “{selectedGroupSlug}” not found</p>
          <p class="text-xs text-text-muted mt-1">This combo group may have been renamed or deleted.</p>
        </div>
        <Button variant="outline" size="sm" onclick={() => onBackToGroups?.()}>
          <ArrowLeft class="w-3.5 h-3.5 mr-1.5" />
          Back to All Groups
        </Button>
      </div>
    </Card>
  {:else}
    <!-- Group Detail Mode (/dashboard/combos/:slug) -->
    <div class="flex flex-col gap-3 rounded-xl border border-border/70 bg-surface p-3 sm:p-4">
      <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
        <div class="flex items-start sm:items-center gap-2.5 min-w-0">
          <button
            type="button"
            onclick={() => onBackToGroups?.()}
            class="inline-flex h-9 shrink-0 items-center gap-1.5 rounded-lg border border-border bg-surface-2 px-2.5 text-xs font-medium text-text-main hover:bg-surface-3 transition-colors cursor-pointer"
          >
            <ArrowLeft class="w-3.5 h-3.5" />
            <span>Groups</span>
          </button>
          <div class="min-w-0">
            <div class="flex items-center gap-2 flex-wrap">
              <h2 class="truncate text-sm sm:text-base font-semibold text-text-main">{activeBucket.name}</h2>
              <span class="rounded-full bg-brand-500/10 px-2 py-0.5 text-[11px] font-semibold tabular-nums text-brand-600 dark:text-brand-400">
                {activeBucket.combos.length}
              </span>
              {#if !activeBucket.isSystem}
                <button
                  type="button"
                  onclick={() => {
                    const grp = comboGroups.find((g) => g.slug === activeBucket?.slug)
                    if (grp) openEditGroupModal(grp)
                  }}
                  class="inline-flex h-7 w-7 items-center justify-center rounded-md text-text-muted hover:text-text-main hover:bg-surface-2 cursor-pointer"
                  title="Edit group details"
                  aria-label="Edit group details"
                >
                  <Pencil class="w-3.5 h-3.5" />
                </button>
              {/if}
            </div>
            {#if activeBucket.description}
              <p class="text-xs text-text-muted truncate mt-0.5">{activeBucket.description}</p>
            {/if}
          </div>
        </div>

        <div class="flex flex-wrap items-center justify-between sm:justify-end gap-2 shrink-0">
          <!-- Compact / Detailed mode toggle -->
          <div class="inline-flex rounded-lg border border-border bg-surface-2 p-0.5" role="group" aria-label="View density">
            <button
              type="button"
              onclick={() => setViewMode('compact')}
              class="inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer {viewMode === 'compact' ? 'bg-surface text-brand-500 shadow-2xs' : 'text-text-muted hover:text-text-main'}"
            >
              <List class="w-3.5 h-3.5" />
              <span>Compact</span>
            </button>
            <button
              type="button"
              onclick={() => setViewMode('detailed')}
              class="inline-flex items-center gap-1 rounded-md px-2.5 py-1 text-xs font-medium transition-colors cursor-pointer {viewMode === 'detailed' ? 'bg-surface text-brand-500 shadow-2xs' : 'text-text-muted hover:text-text-main'}"
            >
              <LayoutGrid class="w-3.5 h-3.5" />
              <span>Detailed</span>
            </button>
          </div>

          <Button icon="add" size="sm" onclick={openCreateModal}>
            Create Combo
          </Button>
        </div>
      </div>

      <div class="flex flex-col sm:flex-row sm:items-center justify-between gap-2">
        <div class="relative w-full sm:max-w-xs">
          <Search class="pointer-events-none absolute left-3 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-text-muted" />
          <input
            type="text"
            bind:value={searchQuery}
            placeholder="Filter in {activeBucket.name}…"
            aria-label="Filter combos in group"
            class="h-9 w-full rounded-lg border border-border bg-surface-2 pl-8.5 pr-8 text-xs text-text-main transition-colors placeholder:text-text-muted focus:border-brand-500 focus:outline-none"
          />
          {#if searchQuery}
            <button
              type="button"
              onclick={() => (searchQuery = '')}
              aria-label="Clear search"
              class="absolute right-2 top-1/2 -translate-y-1/2 rounded p-1 text-text-muted hover:text-text-main transition-colors cursor-pointer"
            >
              <X class="h-3.5 w-3.5" />
            </button>
          {/if}
        </div>
        {#if activeBucket.canReorderCombos && !normalizedQuery && activeBucket.combos.length > 1}
          <span class="text-[11px] text-text-muted">Use ↑ / ↓ or drag cards to reorder</span>
        {/if}
      </div>
    </div>

    {#if activeCombos.length > 0}
      <div
        class="flex min-w-0 flex-col gap-2 rounded-lg border border-black/5 bg-black/[0.015] px-3 py-2 dark:border-white/5 dark:bg-white/[0.02] sm:flex-row sm:items-center sm:justify-between"
      >
        <label class="flex cursor-pointer items-center gap-2 text-xs text-text-muted hover:text-primary select-none">
          <input
            type="checkbox"
            checked={allSelected}
            onchange={toggleSelectAll}
            class="h-3.5 w-3.5 rounded border-gray-300 text-primary focus:ring-primary"
          />
          <span>
            {selectedCombos.length > 0 ? `${selectedCombos.length} selected` : `Select all (${filteredCombos.length})`}
          </span>
        </label>

        {#if selectedCombos.length > 0 || normalizedQuery}
          <div class="flex min-w-0 flex-wrap items-center gap-2">
            {#if normalizedQuery}
              <span class="text-xs text-text-muted">
                {filteredCombos.length} of {activeCombos.length} shown
              </span>
            {/if}
            {#if selectedCombos.length > 0}
              <div class="w-full min-w-[140px] sm:w-[175px]">
                <select
                  bind:value={bulkStrategy}
                  class="w-full h-9 sm:h-8 bg-surface-2 border border-border rounded-lg px-2.5 text-xs text-text-main focus:outline-none focus:ring-brand-500 focus:border-brand-500 cursor-pointer"
                >
                  <option value="" disabled>Set strategy…</option>
                  {#each comboStrategyOptions(globalComboStrategy) as strategy (strategy.value)}
                    <option value={strategy.value}>{strategy.label}</option>
                  {/each}
                </select>
              </div>
              <Button
                size="sm"
                variant="outline"
                onclick={handleApplyBulkStrategy}
                disabled={!bulkStrategy}
                class="whitespace-nowrap"
              >
                Apply Strategy
              </Button>

              {#if moveGroups.length > 0}
                <div class="w-full min-w-[140px] sm:w-[170px]">
                  <select
                    bind:value={bulkGroupTarget}
                    class="w-full h-9 sm:h-8 bg-surface-2 border border-border rounded-lg px-2.5 text-xs text-text-main focus:outline-none focus:ring-brand-500 focus:border-brand-500 cursor-pointer"
                  >
                    <option value="" disabled>Move to group…</option>
                    {#each moveGroups as grp (grp.slug)}
                      <option value={grp.slug}>{grp.name}</option>
                    {/each}
                  </select>
                </div>
                <Button
                  size="sm"
                  variant="outline"
                  onclick={handleApplyBulkGroup}
                  disabled={!bulkGroupTarget}
                  class="whitespace-nowrap"
                >
                  Move
                </Button>
              {/if}

              <Button
                icon="delete"
                size="sm"
                variant="danger"
                onclick={handleDeleteSelected}
                class="whitespace-nowrap"
              >
                Delete ({selectedCombos.length})
              </Button>
              <Button size="sm" variant="ghost" onclick={clearSelection} class="whitespace-nowrap">
                Clear
              </Button>
            {/if}
          </div>
        {/if}
      </div>
    {/if}

    {#if activeCombos.length === 0}
      <Card>
        <div class="text-center py-10">
          <div class="inline-flex items-center justify-center w-14 h-14 rounded-full bg-brand-500/10 text-brand-500 mb-3">
            <Layers class="w-7 h-7" />
          </div>
          <p class="text-text-main font-medium mb-1">No combos in {activeBucket.name}</p>
          <p class="text-xs text-text-muted mb-4">Create a combo here or move existing combos into this group.</p>
          <Button icon="add" onclick={openCreateModal} class="w-full sm:w-auto">
            Create Combo
          </Button>
        </div>
      </Card>
    {:else if filteredCombos.length === 0}
      <Card>
        <div class="text-center py-10">
          <p class="text-text-main font-medium mb-1">No combos match “{searchQuery.trim()}”</p>
          <p class="text-sm text-text-muted mb-4">
            Try a shorter query, or clear the filter to see all {activeCombos.length} combos in this group.
          </p>
          <Button variant="secondary" onclick={() => (searchQuery = '')}>Clear search</Button>
        </div>
      </Card>
    {:else}
      <div class="flex flex-col gap-2" role="list">
        {#each filteredCombos as combo, idx (combo.id)}
          {@const canReorderHere = activeBucket.canReorderCombos && !normalizedQuery && filteredCombos.length > 1}
          <ComboCard
            {combo}
            strategyInfo={comboStrategies[combo.name]}
            globalStrategy={globalComboStrategy}
            {copiedId}
            compact={viewMode === 'compact'}
            groupBadge={activeBucket.slug === ALL_COMBOS_GROUP_SLUG ? comboGroupLabel(combo) : ''}
            {moveGroups}
            currentGroupSlug={currentComboGroupSlug(combo)}
            onMoveToGroup={handleMoveSingleComboToGroup}
            canReorder={canReorderHere}
            isFirst={idx === 0}
            isLast={idx === filteredCombos.length - 1}
            onMoveUp={(c) => handleMoveCombo(c, -1)}
            onMoveDown={(c) => handleMoveCombo(c, 1)}
            isDragging={draggedComboName === combo.name}
            isDragOver={dragOverComboName === combo.name}
            onDragStartCombo={handleComboDragStart}
            onDragOverCombo={handleComboDragOver}
            onDropCombo={handleComboDrop}
            onDragEndCombo={handleComboDragEnd}
            onSetStrategy={handleSetStrategy}
            onSetResponseTimeout={handleSetResponseTimeout}
            onToggleStoredOrder={handleToggleStoredOrder}
            onToggleWebTools={handleToggleWebTools}
            onSetBudgetCalls={handleSetBudgetCalls}
            onSetBudgetWindow={handleSetBudgetWindow}
            onSetContextWindowMode={handleSetContextWindowMode}
            onSetContextWindow={handleSetContextWindow}
            onOpenJudgePicker={(c) => { editingCombo = c; openModelPicker('judge') }}
            onClearJudge={clearJudge}
            onOpenRouterPicker={(c) => { editingCombo = c; openModelPicker('router') }}
            onOpenPolicyModal={(c) => (policyCombo = c)}
            onCopy={copyName}
            onEdit={openEditModal}
            onDelete={(c) => (confirmState = { name: c.name, ids: [c.id] })}
            onTest={handleTestCombo}
            isTesting={!!testingCombos[combo.id]}
            testData={comboTestResults[combo.id]}
            isSelected={selectedIds.has(combo.id)}
            onToggleSelect={toggleSelect}
            {providerNodes}
          />
        {/each}
      </div>
    {/if}
  {/if}

  <!-- Vision / Audio Adapter Section -->
  {#if !selectedGroupSlug}
    <CapacityAdapterSection
      {capacityAdapter}
      onSaveAdapter={saveCapacityAdapter}
      onOpenModelPicker={openModelPicker}
    />
  {/if}
</div>

<!-- Create / Edit Combo Modal (key forces remount = upstream remount reset) -->
{#key editingCombo?.id || modalNameResetKey}
  <CreateComboModal
    isOpen={isCreatingOpen}
    {editingCombo}
    models={modalModels}
    isSaving={isSavingCombo}
    saveError={comboSaveError}
    responseTimeoutMs={editingCombo ? comboStrategies[editingCombo.name]?.firstTokenTimeoutMs ?? 0 : 0}
    responseGraceMs={editingCombo ? comboStrategies[editingCombo.name]?.firstTokenGraceMs : undefined}
    onClose={closeModal}
    onSave={handleSaveCombo}
    onOpenModelPicker={() => openModelPicker('combo')}
    onUpdateModels={(newModels) => (modalModels = newModels)}
    groups={moveGroups}
    initialGroupSlug={
      editingCombo
        ? currentComboGroupSlug(editingCombo)
        : selectedGroupSlug && selectedGroupSlug !== ALL_COMBOS_GROUP_SLUG
          ? selectedGroupSlug
          : UNGROUPED_GROUP_SLUG
    }
  />
{/key}

<!-- Create / Edit Group Modal -->
<ComboGroupModal
  isOpen={groupModalOpen}
  {editingGroup}
  existingSlugs={comboGroups.map((g) => g.slug)}
  isSaving={isSavingGroup}
  onClose={() => {
    groupModalOpen = false
    editingGroup = null
  }}
  onSave={handleSaveGroup}
/>

<!-- Confirm Delete Group Modal (moves combos safely back to Ungrouped) -->
<ConfirmModal
  isOpen={!!confirmDeleteGroup}
  title="Delete Group"
  message={
    confirmDeleteGroup
      ? `Delete group "${confirmDeleteGroup.name}"? Its combos will be moved back to Ungrouped (not deleted).`
      : 'Delete this group?'
  }
  onClose={() => (confirmDeleteGroup = null)}
  onConfirm={handleDeleteGroupConfirm}
/>

<!-- Model Picker Modal -->
<ModelPickerModal
  isOpen={showModelPicker}
  target={modelPickerTarget}
  {connections}
  combos={llmCombos}
  {providerNodes}
  currentComboName={editingCombo?.name}
  {addedModelValues}
  onSelect={handleSelectModel}
  onDeselect={handleDeselectModel}
  onClose={() => (showModelPicker = false)}
/>

<!-- Smart Router policy editor (upstream SmartPolicyModal parity) -->
<SmartPolicyModal
  isOpen={!!policyCombo}
  onClose={() => (policyCombo = null)}
  comboName={policyCombo?.name || ''}
  currentPolicy={policyCombo ? comboStrategies[policyCombo.name]?.smartPolicy : undefined}
  currentThreshold={policyCombo ? comboStrategies[policyCombo.name]?.confidenceThreshold : undefined}
  onSave={(cfg) => policyCombo && handleSaveSmartPolicy(policyCombo.name, cfg)}
/>

<!-- Confirm Delete Modal (upstream ConfirmModal parity) -->
<ConfirmModal
  isOpen={!!confirmState}
  title="Delete Combo"
  message={
    confirmState
      ? confirmState.ids.length === 1
        ? `Delete combo "${confirmState.name}"?`
        : `Delete ${confirmState.ids.length} combo(s)? (${confirmState.name})`
      : 'Delete this combo?'
  }
  onClose={() => (confirmState = null)}
  onConfirm={handleDeleteCombos}
/>
