import type { Combo, ProviderConnection, ProviderNode } from '../../api/client'
import { getModelCaps, getModelKind, getModelsByProviderId, PROVIDER_ID_TO_ALIAS } from '../../lib/models'
import { PROVIDER_CATALOG, isChatProvider } from '../../lib/providers'
import {
  parseSearchQuery,
  matchesSearch,
  matchesPrecomputedSearch,
  type ParsedSearchQuery,
} from '../../lib/modelSearchFilter'

/**
 * Providers whose model list the picker reads live from the gateway instead of
 * the static registry bundle. These are the CLI-tool providers (claude, zed,
 * cursor, cline/clinepass, commandcode): their catalogues change upstream on a
 * cadence the snapshot cannot follow, and the backend already serves the live
 * list with the capability block resolved (GET /api/providers/{id}/models).
 */
export const LIVE_CATALOG_PROVIDERS = [
  'cursor',
  'cline',
  'clinepass',
  'zed',
  'claude',
  'commandcode',
] as const

export type LiveCatalogProvider = (typeof LIVE_CATALOG_PROVIDERS)[number]

/** One live catalogue entry, in the shape the gateway serves it. */
export interface LiveCatalogEntry {
  id?: string
  slug?: string
  model?: string
  name?: string
  contextLength?: number
  maxOutput?: number
  isVL?: boolean
  isReasoning?: boolean
  thinking_levels?: string[]
}

/** Reads a live entry's id under the three spellings the feeds use. */
export function liveEntryId(entry: unknown): string {
  if (typeof entry === 'string') return entry
  if (!entry || typeof entry !== 'object') return ''
  const obj = entry as LiveCatalogEntry
  return obj.id || obj.slug || obj.model || ''
}

/** Live entries of one provider as chat models, or null when it has none. */
function liveEntries(providerId: string, liveModels: PickerExtras['liveModels']): unknown[] | null {
  const entries = liveModels?.[providerId]
  if (!Array.isArray(entries) || entries.length === 0) return null
  return entries.filter((m) => isChatModel(m))
}

/** Minimal connection shape the live fetch needs: an id and its provider. */
interface LiveCatalogConnection {
  id: string
  provider?: string
  isActive?: number | boolean | null
}

/** One live-catalogue fetch: resolves to a connection's models, or [] on error. */
type ConnectionModelsFetcher = (connectionId: string) => Promise<{ models?: unknown[] } | null>

/**
 * Builds a stable cache key for the set of active live-catalog connections.
 */
export function liveCatalogConnectionsKey(
  connections: LiveCatalogConnection[],
  providers: readonly string[],
): string {
  const parts: string[] = []
  for (const c of connections) {
    if (!c.provider || !providers.includes(c.provider)) continue
    if (c.isActive === 0 || c.isActive === false) continue
    parts.push(`${c.provider}:${c.id}`)
  }
  parts.sort()
  return parts.join('|')
}

/**
 * Reads every active connection's live catalogue for the given providers,
 * flattens the per-connection lists, and dedupes by model id (keeping the
 * first occurrence). Mirrors upstream useLiveProviderModels
 * (ModelSelectModal.js): two connections of one provider collapse to one row
 * per model id because the picker value (alias/id) is identical. A provider
 * with no active connection is absent from the result, so the caller keeps the
 * static bundle as the fallback instead of emptying the group.
 */
export async function fetchLiveProviderModels(
  connections: LiveCatalogConnection[],
  providers: readonly string[],
  fetchModels: ConnectionModelsFetcher,
): Promise<Record<string, unknown[]>> {
  const activeByProvider = new Map<string, string[]>()
  for (const c of connections) {
    if (!c.provider || !providers.includes(c.provider)) continue
    if (c.isActive === 0 || c.isActive === false) continue
    const ids = activeByProvider.get(c.provider) ?? []
    ids.push(c.id)
    activeByProvider.set(c.provider, ids)
  }

  const result: Record<string, unknown[]> = {}
  await Promise.all(
    [...activeByProvider].map(async ([provider, ids]) => {
      const lists = await Promise.all(ids.map((id) => fetchModels(id).catch(() => null)))
      const seen = new Set<string>()
      const merged: unknown[] = []
      for (const list of lists) {
        for (const m of list?.models ?? []) {
          const id = liveEntryId(m)
          if (!id || seen.has(id)) continue
          seen.add(id)
          merged.push(m)
        }
      }
      if (merged.length > 0) result[provider] = merged
    })
  )
  return result
}

/**
 * liveModelCaps turns a live catalogue entry into the picker's caps block.
 * The backend resolves the capability tables, so the entry states its own
 * numbers; the id heuristics are only the fallback for an entry that predates
 * the enrichment.
 */
export function liveModelCaps(model: LiveCatalogEntry): PickerModel['caps'] {
  const id = model.id || model.slug || model.model || ''
  const fallback = getModelCaps(id)
  return {
    vision: model.isVL ?? fallback.vision,
    audioInput: fallback.audioInput,
    reasoning: model.isReasoning ?? fallback.reasoning,
    ...(model.contextLength ? { contextWindow: model.contextLength } : {}),
    ...(model.maxOutput ? { maxOutput: model.maxOutput } : {}),
    ...(model.thinking_levels?.length ? { thinking_levels: model.thinking_levels } : {}),
  }
}

const MEDIA_KINDS: Record<string, true> = {
  image: true,
  tts: true,
  stt: true,
  embedding: true,
  video: true,
  moderation: true,
}

function isChatModel(m: unknown): boolean {
  const kind = getModelKind(m)
  if (!kind || kind === 'llm' || kind === 'chat') {
    const obj = typeof m === 'object' && m !== null ? (m as { kind?: string; type?: string }) : null
    return !(obj?.kind && MEDIA_KINDS[obj.kind]) && !(obj?.type && MEDIA_KINDS[obj.type])
  }
  return false
}

export interface PickerModel {
  id: string
  name: string
  value: string
  caps: {
    vision: boolean
    audioInput?: boolean
    reasoning: boolean
    /** Declared context window, when the catalogue states one. */
    contextWindow?: number
    /** Declared output ceiling, when the catalogue states one. */
    maxOutput?: number
    /** Thinking levels the model accepts, when it reasons. */
    thinking_levels?: string[]
  }
  /** True when the gateway confirmed this model is gone upstream. */
  deprecated?: boolean
  /** Precomputed lowercase search haystack (`name\0id\0value`). */
  _search?: string
  /** Precomputed lowercase display name for fast sorting. */
  _nameLower?: string
}

export interface PickerConnectionOption {
  id: string
  label: string
}

export interface PickerGroup {
  id: string
  name: string
  color?: string
  models: PickerModel[]
  /** True when the operator has at least one connection (or custom node) for this provider. */
  connected?: boolean
  /** Precomputed lowercase group name for fast search matching. */
  _nameLower?: string
  /** True when models are already sorted alphabetically at build time. */
  _sorted?: boolean
  connections?: PickerConnectionOption[]
}

/**
 * Replaces the provider prefix of a picker model value with a connection ID so
 * the combo pins that specific account (<uuid>/<model>), splitting on the first
 * slash only so nested model IDs stay intact.
 */
export function pinModelValueToConnection(modelValue: string, connectionId: string): string {
  if (!connectionId) return modelValue
  const slash = modelValue.indexOf('/')
  const modelId = slash >= 0 ? modelValue.slice(slash + 1) : modelValue
  return modelId ? `${connectionId}/${modelId}` : modelValue
}

function activeConnectionsForProvider(
  connections: ProviderConnection[],
  providerIds: string[],
): PickerConnectionOption[] {
  const ids = new Set(providerIds.filter(Boolean))
  const out: PickerConnectionOption[] = []
  const seen = new Set<string>()
  for (const c of connections) {
    if (!c.id || !c.provider || !ids.has(c.provider)) continue
    if (c.isActive === 0) continue
    if (seen.has(c.id)) continue
    seen.add(c.id)
    out.push({
      id: c.id,
      label: c.name || c.email || c.id,
    })
  }
  return out
}

export interface PickerExtras {
  modelAliases?: Record<string, string>
  customModels?: Array<{ providerAlias?: string; id: string; name?: string; type?: string }>
  disabledModels?: Record<string, string[]>
  /** Deprecations keyed "<provider>/<model>", from /api/models/deprecations. */
  deprecations?: Record<string, unknown>
  /**
   * Live catalogues keyed by provider id, from GET /api/providers/{id}/models.
   * A provider present here is listed from its live entries; one absent falls
   * back to the static bundle, so a failed fetch degrades instead of emptying
   * the group.
   */
  liveModels?: Record<string, unknown[]>
}

function buildSearchHaystack(name: string, id: string, value: string): string {
  return `${name}\0${id}\0${value}`.toLowerCase()
}

function comparePickerModels(a: PickerModel, b: PickerModel): number {
  const an = a._nameLower ?? a.name.toLowerCase()
  const bn = b._nameLower ?? b.name.toLowerCase()
  if (an < bn) return -1
  if (an > bn) return 1
  if (a.name < b.name) return -1
  if (a.name > b.name) return 1
  return 0
}

export function resolveModelPickerGroups(
  connections: ProviderConnection[] = [],
  providerNodes: ProviderNode[] = [],
  extras: PickerExtras = {}
): PickerGroup[] {
  // Upstream parity (page.js fetchData + ModelSelectModal.js groupedModels):
  // `activeProviders` holds ALL connections (no isActive filter) — every
  // connected provider shows, plus no-auth providers. Inactive connections
  // are still selectable upstream, so the picker mirrors that.
  const connectedProviderIds = new Set<string>()
  const connByProvider = new Map<string, ProviderConnection>()
  for (const c of connections) {
    if (c.provider) {
      connectedProviderIds.add(c.provider)
      if (!connByProvider.has(c.provider)) {
        connByProvider.set(c.provider, c)
      }
    }
  }

  // Pre-index customModels by providerAlias in one O(C) pass instead of
  // re-scanning all custom models for each of 120+ catalog providers.
  type CustomEntry = NonNullable<PickerExtras['customModels']>[number]
  const customsByAlias = new Map<string, CustomEntry[]>()
  for (const m of extras.customModels || []) {
    if (!m.providerAlias || !m.id) continue
    let list = customsByAlias.get(m.providerAlias)
    if (!list) {
      list = []
      customsByAlias.set(m.providerAlias, list)
    }
    list.push(m)
  }

  // Pre-index modelAliases by prefix before the first `/` in one O(A) pass.
  const aliasesByPrefix = new Map<string, Array<[string, string, string]>>()
  for (const [aliasName, fullModel] of Object.entries(extras.modelAliases || {})) {
    if (typeof fullModel !== 'string') continue
    const slash = fullModel.indexOf('/')
    if (slash <= 0) continue
    const prefix = fullModel.slice(0, slash)
    const modelId = fullModel.slice(slash + 1)
    if (!modelId) continue
    let list = aliasesByPrefix.get(prefix)
    if (!list) {
      list = []
      aliasesByPrefix.set(prefix, list)
    }
    list.push([aliasName, fullModel, modelId])
  }

  const deprecations = extras.deprecations
  const disabledMap = extras.disabledModels || {}

  const connectedGroups: PickerGroup[] = []
  const noAuthOnlyGroups: PickerGroup[] = []
  const seenGroupIds = new Set<string>()

  // 1. Catalog providers (active connections or noAuth)
  for (const catItem of PROVIDER_CATALOG) {
    if (!isChatProvider(catItem) && catItem.id !== 'searxng') {
      continue
    }
    const isConnected =
      connectedProviderIds.has(catItem.id) || Boolean(catItem.alias && connectedProviderIds.has(catItem.alias))
    // Only the explicit noAuth flag (upstream registry semantics): category
    // "free" providers like kiro/gemini-cli still require a connection.
    const isNoAuth = catItem.noAuth === true
    if (!isConnected && !isNoAuth) {
      continue
    }
    const alias = catItem.alias || PROVIDER_ID_TO_ALIAS[catItem.id] || catItem.id
    // A provider the picker fetched live is listed from that catalogue; the
    // static bundle is the fallback for a provider whose fetch failed.
    const live = liveEntries(catItem.id, extras.liveModels)
    const rawModels = live ? [] : getModelsByProviderId(catItem.id)
    const hardcodedIds = new Set<string>()
    if (live) {
      for (const m of live) {
        const id = liveEntryId(m)
        if (id) hardcodedIds.add(id)
      }
    } else {
      for (const m of rawModels || []) {
        if (m.id) hardcodedIds.add(m.id)
      }
    }
    const hasHardcoded = live ? live.length > 0 : (rawModels || []).length > 0

    // Upstream parity (ModelSelectModal.js): custom models registered via
    // /api/models/custom for this provider (only aliasName === modelId shown
    // when hardcoded models exist — the "Add Model" button pattern).
    const rawCustoms = customsByAlias.get(alias) || []
    const customs = rawCustoms.filter((m) => !hardcodedIds.has(m.id))
    // Custom models registered via /api/models/custom are ALWAYS listed for a
    // catalog provider whether or not its built-ins exist (upstream #2109). A
    // name `Qwen Free` for id `qwen-free` is the normal registration shape, not
    // an alias: only the alias enumeration below is name-gated.
    const visibleCustoms: CustomEntry[] = customs.filter(
      (m) => !m.type || m.type === 'llm' || !MEDIA_KINDS[m.type]
    )

    // Upstream parity: aliases stored as {aliasName: "alias/modelId"}.
    const rawAliasEntries = aliasesByPrefix.get(alias) || []
    const aliasEntries = rawAliasEntries.filter(
      ([aliasName, , modelId]) =>
        (hasHardcoded ? aliasName === modelId : true) && !hardcodedIds.has(modelId)
    )

    if (!hasHardcoded && customs.length === 0 && aliasEntries.length === 0) {
      continue
    }

    const seenModelIds = new Set<string>()
    const models: PickerModel[] = []
    const catIdLower = catItem.id.toLowerCase()
    const isDeprecated = deprecations
      ? (modelId: string) => Boolean(deprecations[`${catIdLower}/${modelId.toLowerCase()}`])
      : () => false

    const pushModel = (id: string, name: string, value: string, caps: PickerModel['caps']) => {
      models.push({
        id,
        name,
        value,
        caps,
        deprecated: isDeprecated(id),
        _nameLower: name.toLowerCase(),
        _search: buildSearchHaystack(name, id, value),
      })
    }

    if (live) {
      for (const m of live) {
        const id = liveEntryId(m)
        if (!id || seenModelIds.has(id)) continue
        seenModelIds.add(id)
        const entry = (m && typeof m === 'object' ? m : { id }) as LiveCatalogEntry
        const name = entry.name || id
        pushModel(id, name, `${alias}/${id}`, liveModelCaps(entry))
      }
    } else {
      for (const m of rawModels || []) {
        if (!m.id || seenModelIds.has(m.id) || !isChatModel(m)) continue
        seenModelIds.add(m.id)
        const name = m.name || m.id
        pushModel(m.id, name, `${alias}/${m.id}`, getModelCaps(m.id, m))
      }
    }

    for (const m of visibleCustoms) {
      if (seenModelIds.has(m.id)) continue
      seenModelIds.add(m.id)
      const name = m.name || m.id
      pushModel(m.id, name, `${alias}/${m.id}`, getModelCaps(m.id))
    }

    for (const [aliasName, fullModel, modelId] of aliasEntries) {
      if (!modelId || seenModelIds.has(modelId)) continue
      seenModelIds.add(modelId)
      pushModel(modelId, aliasName, fullModel, getModelCaps(modelId))
    }

    // Upstream parity: filter out disabled models per provider
    // (disabled keyed by storage alias OR providerId).
    const dAlias = disabledMap[alias]
    const dId = disabledMap[catItem.id]
    let visible = models
    if ((dAlias && dAlias.length > 0) || (dId && dId.length > 0)) {
      const disabled = new Set<string>([...(dAlias || []), ...(dId || [])])
      visible = models.filter((m) => !disabled.has(m.id))
    }

    if (visible.length > 0) {
      seenGroupIds.add(catItem.id)
      const groupName = catItem.name || catItem.id
      const groupConns = activeConnectionsForProvider(connections, [
        catItem.id,
        catItem.alias || '',
        PROVIDER_ID_TO_ALIAS[catItem.id] || '',
      ])
      const group: PickerGroup = {
        id: catItem.id,
        name: groupName,
        color: catItem.color,
        models: visible,
        connected: isConnected,
        _nameLower: groupName.toLowerCase(),
        ...(groupConns.length > 0 ? { connections: groupConns } : {}),
      }
      if (isConnected) {
        connectedGroups.push(group)
      } else {
        noAuthOnlyGroups.push(group)
      }
    }
  }

  // 2. Custom (openai/anthropic-compatible) nodes — LLM-only. Upstream parity
  // (ModelSelectModal.js isCustomProvider): aliases filtered by raw providerId,
  // values use the display prefix, plus custom models registered for the node id;
  // placeholder when connected but empty.
  for (const node of providerNodes) {
    if (!node.id || seenGroupIds.has(node.id)) continue
    const conn = connByProvider.get(node.id)
    const psd = (conn?.providerSpecificData || {}) as Record<string, unknown>
    const nodePrefix = (psd.prefix as string) || node.prefix || node.id
    const displayName = node.name || conn?.name || node.id
    const isCompatibleNode = node.type === 'openai-compatible' || node.type === 'anthropic-compatible'
    const nodeIdLower = node.id.toLowerCase()

    const registeredCustom = (customsByAlias.get(node.id) || []).map((m): PickerModel => {
      const name = m.name || m.id
      const value = `${nodePrefix}/${m.id}`
      return {
        id: m.id,
        name,
        value,
        caps: getModelCaps(m.id),
        deprecated: Boolean(deprecations?.[`${nodeIdLower}/${m.id.toLowerCase()}`]),
        _nameLower: name.toLowerCase(),
        _search: buildSearchHaystack(name, m.id, value),
      }
    })

    if (!conn && (!isCompatibleNode || registeredCustom.length === 0)) continue

    const nodeModels: PickerModel[] = (aliasesByPrefix.get(node.id) || []).map(
      ([aliasName, , modelId]): PickerModel => {
        const value = `${nodePrefix}/${modelId}`
        return {
          id: modelId,
          name: aliasName,
          value,
          caps: getModelCaps(modelId),
          deprecated: Boolean(deprecations?.[`${nodeIdLower}/${modelId.toLowerCase()}`]),
          _nameLower: aliasName.toLowerCase(),
          _search: buildSearchHaystack(aliasName, modelId, value),
        }
      }
    )
    const seen = new Set(nodeModels.map((m) => m.value))
    const mergedModels = [...nodeModels, ...registeredCustom.filter((m) => !seen.has(m.value))]

    const modelsToShow: PickerModel[] =
      mergedModels.length > 0
        ? mergedModels
        : [
            {
              id: `__placeholder__${node.id}`,
              name: `${nodePrefix}/model-id`,
              value: `${nodePrefix}/model-id`,
              caps: { vision: false, audioInput: false, reasoning: false },
              _nameLower: `${nodePrefix}/model-id`.toLowerCase(),
              _search: buildSearchHaystack(`${nodePrefix}/model-id`, `__placeholder__${node.id}`, `${nodePrefix}/model-id`),
            },
          ]

    seenGroupIds.add(node.id)
    const groupConns = activeConnectionsForProvider(connections, [node.id])
    connectedGroups.push({
      id: node.id,
      name: displayName,
      models: modelsToShow,
      connected: true,
      _nameLower: displayName.toLowerCase(),
      ...(groupConns.length > 0 ? { connections: groupConns } : {}),
    })
  }

  return [...connectedGroups, ...noAuthOnlyGroups]
}

export function resolveFilteredCombos(
  combos: Combo[] = [],
  currentComboName: string | undefined,
  searchQuery: string,
  target: string
): Combo[] {
  if (target === 'vision' || target === 'audio') {
    return []
  }

  const parsed = parseSearchQuery(searchQuery)
  if (parsed.isEmpty) {
    return combos.filter((c) => {
      if (c.kind && c.kind !== 'llm') return false
      if (c.name === 'search-combo' || c.name.startsWith('search-combo-')) return false
      if (currentComboName && c.name === currentComboName) return false
      return true
    })
  }
  return combos.filter((c) => {
    if (c.kind && c.kind !== 'llm') return false
    if (c.name === 'search-combo' || c.name.startsWith('search-combo-')) return false
    if (currentComboName && c.name === currentComboName) return false
    return matchesPrecomputedSearch(c.name.toLowerCase(), parsed)
  })
}

// Cache the sorted model list per PickerGroup object identity so repeated
// keystrokes filter an already-sorted array in O(N) with zero re-sorting.
const sortedModelsByGroup = new WeakMap<PickerGroup, PickerModel[]>()

function getSortedGroupModels(group: PickerGroup): PickerModel[] {
  if (group._sorted) return group.models
  let sorted = sortedModelsByGroup.get(group)
  if (!sorted) {
    sorted = [...group.models].sort(comparePickerModels)
    sortedModelsByGroup.set(group, sorted)
  }
  return sorted
}

// resolveFilteredGroups applies the search text and the modality target. The
// already-added models are deliberately not an input: nothing here reads them, but
// passing them from the caller made the signature part of the reactive graph, so
// clicking one pill re-filtered and re-sorted every group and reconciled the
// whole pill list again (#61).
export function resolveFilteredGroups(
  groups: PickerGroup[] = [],
  searchQuery: string,
  target: string
): PickerGroup[] {
  const parsed = parseSearchQuery(searchQuery)
  const negOnlyParsed: ParsedSearchQuery | null =
    !parsed.isEmpty && !parsed.isRegex && parsed.negativeTerms.length > 0
      ? { ...parsed, positiveTerms: [] }
      : null

  const out: PickerGroup[] = []

  for (let gi = 0; gi < groups.length; gi++) {
    const group = groups[gi]
    let models = getSortedGroupModels(group)

    // Filter by input-modality capability (vision / audio) matching upstream ModelSelectModal capFilter
    if (target === 'vision') {
      models = models.filter((m) => m.caps.vision)
    } else if (target === 'audio') {
      models = models.filter((m) => m.caps.audioInput)
    }

    if (models.length === 0) continue

    if (!parsed.isEmpty) {
      const groupLower = group._nameLower ?? group.name.toLowerCase()
      const groupMatches = matchesPrecomputedSearch(groupLower, parsed)
      const matched: PickerModel[] = []
      for (let mi = 0; mi < models.length; mi++) {
        const m = models[mi]
        const hay = m._search
        const hit =
          hay !== undefined
            ? matchesPrecomputedSearch(hay, parsed)
            : matchesSearch(m, parsed)
        if (hit) {
          matched.push(m)
        } else if (groupMatches) {
          if (negOnlyParsed) {
            const negOk =
              hay !== undefined
                ? matchesPrecomputedSearch(hay, negOnlyParsed)
                : matchesSearch(m, negOnlyParsed)
            if (negOk) matched.push(m)
          } else {
            matched.push(m)
          }
        }
      }
      models = matched
    }

    if (models.length === 0) continue

    out.push({
      ...group,
      models,
      _sorted: true,
    })
  }

  return out
}

export interface VisiblePickerGroup {
  group: PickerGroup
  models: PickerModel[]
  totalCount: number
  hiddenCount: number
}

export interface VisiblePickerSlice {
  groups: VisiblePickerGroup[]
  totalModels: number
  shownModels: number
  hiddenModels: number
}

/**
 * Bounds the number of model pills mounted into the DOM at once so opening or
 * searching a 2,000+ model catalog stays instant on low-end devices.
 *
 * - `perGroupCap` keeps large providers (e.g. OpenRouter 300+ models) from
 *   consuming the entire initial budget and hiding other providers below them.
 * - `expandedGroupIds` lifts `perGroupCap` for any group the user explicitly
 *   expanded.
 * - `totalBudget` bounds the total DOM pills rendered across all groups until
 *   the user scrolls or clicks "Show more".
 */
export function sliceVisiblePickerGroups(
  groups: PickerGroup[],
  opts: {
    totalBudget: number
    perGroupCap: number
    expandedGroupIds?: ReadonlySet<string>
  },
): VisiblePickerSlice {
  const { totalBudget, perGroupCap, expandedGroupIds } = opts
  let totalModels = 0
  let shownModels = 0
  const visible: VisiblePickerGroup[] = []

  for (let i = 0; i < groups.length; i++) {
    const group = groups[i]
    const groupTotal = group.models.length
    totalModels += groupTotal

    const remainingBudget = totalBudget - shownModels
    if (remainingBudget <= 0) continue

    const isExpanded = expandedGroupIds?.has(group.id) ?? false
    const limit =
      perGroupCap > 0 && !isExpanded
        ? Math.min(groupTotal, perGroupCap, remainingBudget)
        : Math.min(groupTotal, remainingBudget)

    if (limit <= 0) continue

    const models = limit >= groupTotal ? group.models : group.models.slice(0, limit)
    shownModels += models.length
    visible.push({
      group,
      models,
      totalCount: groupTotal,
      hiddenCount: groupTotal - models.length,
    })
  }

  return {
    groups: visible,
    totalModels,
    shownModels,
    hiddenModels: Math.max(0, totalModels - shownModels),
  }
}
