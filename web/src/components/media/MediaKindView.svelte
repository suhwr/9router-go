<script lang="ts">
  import { onMount } from 'svelte'
  import { Plus, Search } from 'lucide-svelte'
  import {
    api,
    type APIKey,
    type Combo,
    type ProviderConnection,
    type ProviderNode,
    type ProviderNodeLimitsPatch,
    type Settings,
  } from '../../api/client'
  import { getModelsByProviderId, PROVIDER_ID_TO_ALIAS } from '../../lib/models'
  import { modelMatchesMediaKind } from '../../lib/modelKindInference'
  import { parseCustomModelsResponse, subscribeCustomModelsChanged } from '../../lib/customModels'
  import { getProvidersByKind, PROVIDER_CATALOG, type ProviderCatalogItem } from '../../lib/providers'
  import { hasAnyNodeLimitPatch } from '../../lib/node-limits'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import AddCompatibleNodeModal from '../connections/AddCompatibleNodeModal.svelte'
  import MediaProviderCard from './MediaProviderCard.svelte'
  import MediaProviderDetail from './MediaProviderDetail.svelte'
  import { MEDIA_KIND_INFO, type MediaKind } from './mediaTypes'
  import { MEDIA_COMBO_KINDS, getComboModels } from '../combos/types'

  interface Props {
    kind: MediaKind
    connections?: ProviderConnection[]
    providerNodes?: ProviderNode[]
    apiKeys?: APIKey[]
    settings?: Settings
    combos?: Combo[]
    onRefresh: () => void
    onSelectProvider?: (kind: string, id: string) => void
    initialProviderId?: string | null
  }

  interface CustomModelRow {
    id: string
    name?: string
    providerAlias?: string
    type?: string
    kind?: string
    caps?: Record<string, unknown>
  }

  let {
    kind,
    connections = [],
    providerNodes = [],
    apiKeys = [],
    settings = {},
    combos = [],
    onRefresh,
    onSelectProvider,
    initialProviderId = null,
  }: Props = $props()

  let selectedProvider = $state<ProviderCatalogItem | null>(null)
  let fetchedNodes = $state<ProviderNode[]>([])
  let customModels = $state<CustomModelRow[]>([])
  let showCustomModal = $state(false)
  let searchQuery = $state('')
  let statusFilter = $state<'all' | 'connected' | 'not_connected'>('all')
  let showEmptyPassthrough = $state(false)

  const COMBO_KINDS = new Set<string>(MEDIA_COMBO_KINDS)
  const COMBO_BASE_NAMES: Record<string, string> = { image: 'image-combo', tts: 'tts-combo', stt: 'stt-combo' }

  let kindConfig = $derived(MEDIA_KIND_INFO[kind])
  let isEmbedding = $derived(kind === 'embedding')
  let supportsCombo = $derived(COMBO_KINDS.has(kind))
  let kindCombos = $derived(
    combos.filter((c) => (c.kind || '').trim().toLowerCase() === kind.trim().toLowerCase())
  )

  // Combine passed providerNodes with freshly fetched nodes as fallback
  let allNodes = $derived(providerNodes.length > 0 ? providerNodes : fetchedNodes)

  function loadCustomModels() {
    api
      .getCustomModels?.()
      .then((res) => {
        customModels = parseCustomModelsResponse(res) as CustomModelRow[]
      })
      .catch(() => {})
  }

  onMount(() => {
    if (providerNodes.length === 0) {
      api
        .getProviderNodes()
        .then((nodes) => {
          fetchedNodes = Array.isArray(nodes) ? nodes : []
        })
        .catch(() => {})
    }
    loadCustomModels()
    return subscribeCustomModelsChanged(loadCustomModels)
  })

  function providerHasConnection(providerId: string, noAuth?: boolean): boolean {
    if (noAuth) return true
    return connections.some((c) => c.provider === providerId && c.isActive !== 0)
  }

  function matchesStatus(providerId: string, noAuth?: boolean): boolean {
    if (statusFilter === 'all') return true
    const has = providerHasConnection(providerId, noAuth)
    return statusFilter === 'connected' ? has : !has
  }

  function matchesSearch(name: string, id: string, alias?: string): boolean {
    const q = searchQuery.trim().toLowerCase()
    if (!q) return true
    return (
      name.toLowerCase().includes(q) ||
      id.toLowerCase().includes(q) ||
      (alias ? alias.toLowerCase().includes(q) : false)
    )
  }

  function customModelsForProvider(id: string, alias?: string): CustomModelRow[] {
    const storageAlias = alias || PROVIDER_ID_TO_ALIAS[id] || id
    return customModels.filter(
      (m) =>
        m.id &&
        (m.providerAlias === id || m.providerAlias === storageAlias) &&
        modelMatchesMediaKind(m, kind),
    )
  }

  function totalModelsCount(providerId: string, alias?: string): number {
    const builtinIds = new Set(
      getModelsByProviderId(providerId)
        .filter((m) => modelMatchesMediaKind(m, kind))
        .map((m) => m.id),
    )
    const custom = customModelsForProvider(providerId, alias)
    for (const cm of custom) builtinIds.add(cm.id)
    return builtinIds.size
  }

  // Compatible / custom nodes from dashboard/providers that have models matching this media kind
  let compatibleMediaProviders = $derived.by(() => {
    const out: Array<{ item: ProviderCatalogItem; apiType?: string; modelCount: number }> = []
    for (const n of allNodes) {
      const matched = customModelsForProvider(n.id, n.prefix)
      const isCustomEmbed = isEmbedding && n.type === 'custom-embedding'
      if (!isCustomEmbed && matched.length === 0) continue
      if (!matchesSearch(n.name || n.id, n.id, n.prefix)) continue
      if (!matchesStatus(n.id, n.type === 'custom-embedding')) continue

      const item: ProviderCatalogItem = {
        id: n.id,
        name: n.name || (isCustomEmbed ? 'Custom Embedding' : n.id),
        category: 'custom',
        alias: n.prefix || n.id,
        modelPrefix: n.prefix || n.id,
        color: '#6366F1',
        icon: isCustomEmbed ? 'data_array' : 'hub',
        serviceKinds: [kind],
        noAuth: n.type === 'custom-embedding',
        website: n.baseUrl,
      }
      out.push({ item, apiType: n.apiType, modelCount: matched.length })
    }
    return out.sort(
      (a, b) =>
        (providerHasConnection(b.item.id, b.item.noAuth) ? 1 : 0) -
          (providerHasConnection(a.item.id, a.item.noAuth) ? 1 : 0) ||
        b.modelCount - a.modelCount ||
        a.item.name.localeCompare(b.item.name),
    )
  })

  // Built-in providers: union of registry serviceKinds + any non-hidden catalog provider
  // that actually has builtin/custom models matching this kind (e.g. Vertex Veo for video).
  let builtinEntries = $derived.by(() => {
    const byId = new Map<string, ProviderCatalogItem>()
    for (const p of getProvidersByKind(kind)) {
      byId.set(p.id, p)
    }
    if (kind !== 'systemone' && kind !== 'webSearch' && kind !== 'webFetch') {
      for (const p of PROVIDER_CATALOG) {
        if (p.hidden || p.hiddenKinds?.includes(kind) || byId.has(p.id)) continue
        if (totalModelsCount(p.id, p.alias) > 0) {
          byId.set(p.id, p)
        }
      }
    }

    const list = [...byId.values()]
      .filter((p) => matchesSearch(p.name, p.id, p.alias) && matchesStatus(p.id, p.noAuth))
      .map((item) => ({
        item,
        modelCount: totalModelsCount(item.id, item.alias),
        connected: providerHasConnection(item.id, item.noAuth),
      }))
      .sort(
        (a, b) =>
          (b.connected ? 1 : 0) - (a.connected ? 1 : 0) ||
          (b.modelCount > 0 ? 1 : 0) - (a.modelCount > 0 ? 1 : 0) ||
          b.modelCount - a.modelCount ||
          a.item.name.localeCompare(b.item.name),
      )
    return list
  })

  // Primary built-in providers have actual models for this kind (or active connections).
  // Empty 0-model passthrough providers stay tucked behind a toggle so the grid stays clean.
  let primaryBuiltin = $derived(
    builtinEntries.filter((e) => e.modelCount > 0 || e.connected || kind === 'systemone'),
  )
  let emptyBuiltin = $derived(
    builtinEntries.filter((e) => e.modelCount === 0 && !e.connected && kind !== 'systemone'),
  )
  let visibleBuiltin = $derived(
    showEmptyPassthrough || searchQuery.trim() !== '' ? builtinEntries : primaryBuiltin,
  )

  let allVisibleProviders = $derived([
    ...compatibleMediaProviders.map((e) => e.item),
    ...visibleBuiltin.map((e) => e.item),
  ])

  $effect(() => {
    if (initialProviderId) {
      const match =
        compatibleMediaProviders.find((p) => p.item.id === initialProviderId)?.item ||
        builtinEntries.find((p) => p.item.id === initialProviderId)?.item ||
        null
      if (match) selectedProvider = match
    }
  })

  async function handleToggleProvider(providerId: string, newActive: boolean) {
    const list = connections.filter((c) => c.provider === providerId)
    await Promise.allSettled(
      list.map((c) => api.updateConnection(c.id, { isActive: newActive ? 1 : 0 }))
    )
    onRefresh()
  }

  async function handleCreateCombo() {
    const base = COMBO_BASE_NAMES[kind] || `${kind}-combo`
    let name = base
    let i = 1
    const existing = new Set(combos.map((c) => c.name))
    while (existing.has(name)) {
      name = `${base}-${i++}`
    }
    try {
      await api.createCombo({ name, models: [], kind })
      onRefresh()
    } catch (err: any) {
      alert(err.message || 'Failed to create combo')
    }
  }

  async function handleCreateCustomNode(data: {
    name: string
    prefix: string
    baseUrl: string
    type: string
    urlSuffix?: string
    rateLimitMode?: string
    rateLimitMaxCooldownSec?: number
    limits: ProviderNodeLimitsPatch
  }) {
    const node = await api.createProviderNode({
      name: data.name,
      prefix: data.prefix,
      baseUrl: data.baseUrl,
      type: data.type,
      urlSuffix: data.urlSuffix || undefined,
      rateLimitMode: data.rateLimitMode || undefined,
      rateLimitMaxCooldownSec: data.rateLimitMaxCooldownSec || undefined,
    })
    if (hasAnyNodeLimitPatch(data.limits)) {
      try {
        await api.setProviderNodeLimits(node.id, data.limits)
      } catch (err) {
        alert(
          `Provider node created, but its capacity limits did not save: ${err instanceof Error ? err.message : String(err)}`,
        )
      }
    }
    fetchedNodes = [...fetchedNodes, node]
    showCustomModal = false
    onRefresh()
  }
</script>

{#if selectedProvider}
  <MediaProviderDetail
    provider={selectedProvider}
    {kind}
    {connections}
    {apiKeys}
    {settings}
    onBack={() => (selectedProvider = null)}
    {onRefresh}
  />
{:else}
  <div class="flex flex-col gap-5 sm:gap-6 animate-fade-in">
    <!-- Legacy Search & Filter Bar (matches dashboard/providers) -->
    <div class="flex flex-col gap-2.5 sm:flex-row sm:items-center sm:justify-between">
      <div class="relative flex-1 max-w-sm">
        <Search class="w-3.5 h-3.5 text-text-muted absolute left-3 top-1/2 -translate-y-1/2" />
        <input
          type="text"
          bind:value={searchQuery}
          placeholder="Search {kindConfig?.title?.toLowerCase() || kind} providers..."
          class="w-full pl-8.5 pr-3 py-1.5 text-xs rounded-lg bg-surface border border-border text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500 transition-colors"
        />
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <select
          bind:value={statusFilter}
          aria-label="Filter by connection status"
          class="h-8 rounded-lg border border-border bg-surface px-2.5 text-xs text-text-main outline-none transition-colors hover:border-brand-500/40 cursor-pointer"
        >
          <option value="all">All Status</option>
          <option value="connected">Connected / Ready</option>
          <option value="not_connected">Not Connected</option>
        </select>

        {#if supportsCombo}
          <Button size="sm" variant="secondary" onclick={handleCreateCombo}>
            <Plus class="w-3.5 h-3.5 mr-1" /> Create Combo
          </Button>
        {/if}

        {#if isEmbedding}
          <Button size="sm" onclick={() => (showCustomModal = true)}>
            <Plus class="w-3.5 h-3.5 mr-1" /> Add Custom Embedding
          </Button>
        {/if}
      </div>
    </div>

    {#if supportsCombo && kindCombos.length > 0}
      <div class="flex flex-col gap-2.5">
        <div class="flex items-center justify-between gap-2">
          <h2 class="text-sm sm:text-base font-semibold text-text-main flex items-center gap-1.5">
            <span>Combos</span>
            <span class="text-xs font-normal text-text-muted">({kindCombos.length})</span>
          </h2>
          <a href="/dashboard/combos" class="text-xs font-medium text-brand-500 hover:underline">Manage in Combo &amp; Routing</a>
        </div>
        <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2 md:grid-cols-3 xl:grid-cols-4">
          {#each kindCombos as combo (combo.id)}
            <Card padding="xs" class="h-full p-3 rounded-xl border border-border">
              <div class="flex items-center gap-3">
                <div class="size-8 rounded-lg flex items-center justify-center shrink-0 bg-primary/10 text-primary">
                  <span class="material-symbols-outlined text-lg">alt_route</span>
                </div>
                <div class="min-w-0 flex-1">
                  <h3 class="font-semibold text-sm truncate">{combo.name}</h3>
                  <div class="flex items-center gap-2 mt-0.5">
                    <Badge variant="default" size="sm">{getComboModels(combo).length} models</Badge>
                  </div>
                </div>
              </div>
            </Card>
          {/each}
        </div>
      </div>
    {/if}

    <!-- 1. Compatible & Custom Endpoints with models supporting this media kind -->
    {#if compatibleMediaProviders.length > 0}
      <div class="flex flex-col gap-3">
        <div class="flex items-center justify-between">
          <h2 class="text-sm sm:text-base font-semibold text-text-main flex items-center gap-1.5">
            <span>Compatible Endpoints</span>
            <span class="text-xs font-normal text-text-muted">({compatibleMediaProviders.length})</span>
          </h2>
        </div>
        <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2 md:grid-cols-3 xl:grid-cols-4">
          {#each compatibleMediaProviders as entry (entry.item.id)}
            <MediaProviderCard
              provider={entry.item}
              {kind}
              {connections}
              isCustom
              apiType={entry.apiType}
              modelCount={entry.modelCount}
              onToggle={handleToggleProvider}
              onSelect={() => {
                if (onSelectProvider) {
                  onSelectProvider(kind, entry.item.id)
                } else {
                  selectedProvider = entry.item
                }
              }}
            />
          {/each}
        </div>
      </div>
    {/if}

    <!-- 2. Built-in Providers -->
    {#if visibleBuiltin.length > 0}
      <div class="flex flex-col gap-3">
        <div class="flex items-center justify-between">
          <h2 class="text-sm sm:text-base font-semibold text-text-main flex items-center gap-1.5">
            <span>Providers</span>
            <span class="text-xs font-normal text-text-muted">({visibleBuiltin.length})</span>
          </h2>
        </div>
        <div class="grid grid-cols-1 gap-2.5 sm:grid-cols-2 md:grid-cols-3 xl:grid-cols-4">
          {#each visibleBuiltin as entry (entry.item.id)}
            <MediaProviderCard
              provider={entry.item}
              {kind}
              {connections}
              modelCount={entry.modelCount}
              onToggle={handleToggleProvider}
              onSelect={() => {
                if (onSelectProvider) {
                  onSelectProvider(kind, entry.item.id)
                } else {
                  selectedProvider = entry.item
                }
              }}
            />
          {/each}
        </div>

        {#if !showEmptyPassthrough && !searchQuery.trim() && emptyBuiltin.length > 0}
          <button
            type="button"
            onclick={() => (showEmptyPassthrough = true)}
            class="flex w-full items-center justify-center gap-1.5 rounded-xl border border-dashed border-border py-2 text-xs font-medium text-text-muted hover:text-brand-500 hover:border-brand-500/40 transition-colors cursor-pointer"
          >
            Show {emptyBuiltin.length} additional passthrough {emptyBuiltin.length === 1 ? 'provider' : 'providers'} (no built-in {kind} models)
          </button>
        {/if}
      </div>
    {/if}

    {#if allVisibleProviders.length === 0}
      <div class="text-center py-12 border border-dashed border-border rounded-xl text-text-muted text-sm">
        No providers match <strong>{kindConfig?.title || kind}</strong> yet.
      </div>
    {/if}

    {#if isEmbedding && showCustomModal}
      <AddCompatibleNodeModal
        isOpen={showCustomModal}
        type="custom-embedding"
        allowedTypes={['custom-embedding']}
        onClose={() => (showCustomModal = false)}
        onSubmit={handleCreateCustomNode}
      />
    {/if}
  </div>
{/if}
