<script lang="ts">
  import Badge from '../../lib/ui/Badge.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import ProviderArtwork from '../providers/ProviderArtwork.svelte'
  import {
    cacheHitPercent,
    fmt,
    timeAgo,
    providerDisplayName,
    TABLE_OPTIONS,
    type StatsData,
    type TableView,
    type ViewMode,
    type UsageItem
  } from './types'
  import { costIn } from '../../lib/currency.svelte'

  interface Props {
    stats?: StatsData
    /** Custom provider nodes, so a synthetic id renders as its configured name. */
    providerNodes?: { id: string; name?: string }[]
  }

  let { stats = {}, providerNodes = [] }: Props = $props()

  let tableView = $state<TableView>('model')
  let viewMode = $state<ViewMode>('costs')
  let searchQuery = $state('')

  // Every column of the breakdown table is sortable: click a header for that
  // column, click it again to reverse. The default (requests, descending) is
  // what the table showed before the headers became clickable, so nothing about
  // the initial view changed.
  type SortKey =
    | 'name'
    | 'provider'
    | 'requests'
    | 'cost'
    | 'promptTokens'
    | 'completionTokens'
    | 'cachedTokens'
    | 'avgTps'
    | 'lastUsed'

  let sortKey = $state<SortKey>('requests')
  let sortDir = $state<'asc' | 'desc'>('desc')

  function toggleSort(key: SortKey) {
    if (sortKey === key) {
      sortDir = sortDir === 'asc' ? 'desc' : 'asc'
      return
    }
    sortKey = key
    // Text columns read best A→Z first; every numeric/timestamp column is more
    // useful biggest/newest first, which is also the unsorted default.
    sortDir = key === 'name' || key === 'provider' ? 'asc' : 'desc'
  }

  interface ProcessedUsageRow extends UsageItem {
    key: string
    /** The name this row is rendered under, and what the Name column sorts on. */
    label: string
    totalTokens: number
  }

  const KIND_LABELS: Record<string, string> = {
    llm: 'LLM',
    moderation: 'Moderation',
    stt: 'Speech to Text',
    tts: 'Text to Speech',
    image: 'Text to Image',
    video: 'Video',
    embedding: 'Embedding',
    webSearch: 'Web Search',
    webFetch: 'Web Fetch',
    systemone: 'System One',
  }
  function rowLabel(tableView: TableView, key: string, item: UsageItem): string {
    switch (tableView) {
      case 'kind':
        return KIND_LABELS[key] || key
      case 'combo':
        return item.rawModel || key
      case 'account':
        return item.accountName || key
      case 'apiKey':
        return item.keyName || key
      case 'endpoint':
        return item.endpoint || key
      case 'provider':
        // byProvider is keyed by the provider id; the dashboard shows its
        // display name, so the column and the sort agree with what is drawn.
        return providerDisplayName(key, providerNodes)
      default:
        return item.rawModel || key
    }
  }

  const PAGE_SIZE = 25
  let currentPage = $state(1)

  $effect(() => {
    void tableView
    void searchQuery
    void sortKey
    void sortDir
    currentPage = 1
  })

  let tableData = $derived.by((): ProcessedUsageRow[] => {
    if (!stats) return []
    let sourceMap: Record<string, UsageItem> = {}
    if (tableView === 'kind') sourceMap = stats.byKind || {}
    else if (tableView === 'model') sourceMap = stats.byModel || {}
    else if (tableView === 'combo') sourceMap = stats.byCombo || {}
    else if (tableView === 'provider') sourceMap = stats.byProvider || {}
    else if (tableView === 'account') sourceMap = stats.byAccount || {}
    else if (tableView === 'apiKey') sourceMap = stats.byApiKey || {}
    else if (tableView === 'endpoint') sourceMap = stats.byEndpoint || {}

    const rows = Object.entries(sourceMap).map(([key, item]) => {
      const totalTokens = (item.promptTokens || 0) + (item.completionTokens || 0)
      return {
        key,
        ...item,
        // The provider breakdown carries no provider field of its own (the key
        // is the provider), so fill it in: the artwork and badge read it.
        provider: tableView === 'provider' ? item.provider || key : item.provider,
        label: rowLabel(tableView, key, item),
        totalTokens,
      }
    })

    const q = searchQuery.trim().toLowerCase()
    const filtered = q
      ? rows.filter(
          (r) =>
            r.label.toLowerCase().includes(q) ||
            (r.provider && providerDisplayName(r.provider, providerNodes).toLowerCase().includes(q)),
        )
      : rows

    const dir = sortDir === 'asc' ? 1 : -1
    return filtered.sort((a, b) => {
      switch (sortKey) {
        case 'name':
          return dir * a.label.localeCompare(b.label)
        case 'provider':
          return dir * (a.provider || '').localeCompare(b.provider || '')
        case 'cost':
          return dir * ((a.cost || 0) - (b.cost || 0))
        case 'promptTokens':
          return dir * ((a.promptTokens || 0) - (b.promptTokens || 0))
        case 'completionTokens':
          return dir * ((a.completionTokens || 0) - (b.completionTokens || 0))
        case 'cachedTokens':
          return dir * ((a.cachedTokens || 0) - (b.cachedTokens || 0))
        case 'avgTps':
          return dir * (((a.avgTps ?? a.avgSpeed) || 0) - ((b.avgTps ?? b.avgSpeed) || 0))
        case 'lastUsed':
          return dir * (a.lastUsed || '').localeCompare(b.lastUsed || '')
        default:
          return dir * ((a.requests || 0) - (b.requests || 0))
      }
    })
  })

  let totalPages = $derived(Math.max(1, Math.ceil(tableData.length / PAGE_SIZE)))
  let pagedRows = $derived(
    tableData.slice((currentPage - 1) * PAGE_SIZE, currentPage * PAGE_SIZE)
  )

  const nameHeader = $derived(
    tableView === 'kind'
      ? 'Kind'
      : tableView === 'combo'
        ? 'Combo'
        : tableView === 'model'
          ? 'Model'
          : tableView === 'provider'
            ? 'Provider'
            : tableView === 'account'
              ? 'Account'
              : tableView === 'apiKey'
                ? 'Key Name'
                : 'Endpoint'
  )

  // A header is a button: the arrow marks the active column and its direction,
  // and an inactive column shows a dimmed pair so the affordance is visible.
  function arrow(key: SortKey): string {
    if (sortKey !== key) return '↕'
    return sortDir === 'asc' ? '↑' : '↓'
  }

  function headerClass(key: SortKey, align: 'left' | 'right' = 'left'): string {
    const base =
      'inline-flex w-full items-center gap-1 text-[10px] font-semibold uppercase tracking-wider cursor-pointer select-none hover:text-text-main transition-colors'
    return `${base} ${align === 'right' ? 'justify-end' : 'justify-start'} ${
      sortKey === key ? 'text-text-main' : 'text-text-muted'
    }`
  }
</script>

<Card padding="none" class="overflow-hidden border border-border">
  <!-- Unified Header Toolbar -->
  <div class="flex flex-wrap items-center justify-between gap-2 border-b border-border bg-surface-2/60 px-3 py-2">
    <div class="flex flex-wrap items-center gap-2">
      <select
        bind:value={tableView}
        aria-label="Breakdown dimension"
        class="h-8 rounded-lg border border-border bg-surface px-2.5 text-xs font-semibold text-text-main focus:border-brand-500 focus:outline-none cursor-pointer"
      >
        {#each TABLE_OPTIONS as opt}
          <option value={opt.value}>{opt.label}</option>
        {/each}
      </select>

      <div class="relative">
        <span class="material-symbols-outlined pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-[15px] text-text-subtle">
          search
        </span>
        <input
          type="text"
          bind:value={searchQuery}
          placeholder="Filter {nameHeader.toLowerCase()}..."
          class="h-8 w-44 rounded-lg border border-border bg-surface pl-8 pr-2.5 text-xs text-text-main placeholder:text-text-subtle focus:border-brand-500 focus:outline-none sm:w-56"
        />
      </div>
    </div>

    <!-- Toggle: Costs | Tokens -->
    <div class="inline-flex self-start rounded-lg border border-border bg-surface p-0.5 sm:self-auto">
      <button
        type="button"
        onclick={() => (viewMode = 'costs')}
        class="rounded-md px-3 py-1 text-xs font-semibold transition-colors cursor-pointer {viewMode === 'costs'
          ? 'bg-brand-500 text-white shadow-xs'
          : 'text-text-muted hover:text-text-main'}"
      >
        Costs
      </button>
      <button
        type="button"
        onclick={() => (viewMode = 'tokens')}
        class="rounded-md px-3 py-1 text-xs font-semibold transition-colors cursor-pointer {viewMode === 'tokens'
          ? 'bg-brand-500 text-white shadow-xs'
          : 'text-text-muted hover:text-text-main'}"
      >
        Tokens
      </button>
    </div>
  </div>

  {#if tableData.length === 0}
    <div class="p-6 text-center text-xs text-text-muted font-body">
      {searchQuery.trim() ? `No entries matching "${searchQuery.trim()}".` : 'No usage recorded for this period.'}
    </div>
  {:else}
    <div class="overflow-x-auto">
      <table class="w-full min-w-[640px] text-left border-collapse text-xs font-body">
        <thead class="bg-surface-2/80 border-b border-border uppercase font-semibold">
          <tr>
            <th class="py-2 px-3" aria-sort={sortKey === 'name' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
              <button type="button" class={headerClass('name')} onclick={() => toggleSort('name')}>
                {nameHeader}
                <span class="text-[9px]">{arrow('name')}</span>
              </button>
            </th>
            {#if tableView !== 'provider' && tableView !== 'kind'}
              <th class="py-2 px-3" aria-sort={sortKey === 'provider' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                <button type="button" class={headerClass('provider')} onclick={() => toggleSort('provider')}>
                  Provider
                  <span class="text-[9px]">{arrow('provider')}</span>
                </button>
              </th>
            {/if}
            <th class="py-2 px-3" aria-sort={sortKey === 'requests' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
              <button type="button" class={headerClass('requests', 'right')} onclick={() => toggleSort('requests')}>
                Requests
                <span class="text-[9px]">{arrow('requests')}</span>
              </button>
            </th>
            {#if viewMode === 'costs'}
              <th class="py-2 px-3" aria-sort={sortKey === 'cost' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                <button type="button" class={headerClass('cost', 'right')} onclick={() => toggleSort('cost')}>
                  Total Cost
                  <span class="text-[9px]">{arrow('cost')}</span>
                </button>
              </th>
            {:else}
              <th class="py-2 px-3" aria-sort={sortKey === 'promptTokens' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                <button type="button" class={headerClass('promptTokens', 'right')} onclick={() => toggleSort('promptTokens')}>
                  In Tokens
                  <span class="text-[9px]">{arrow('promptTokens')}</span>
                </button>
              </th>
              <th class="py-2 px-3" aria-sort={sortKey === 'completionTokens' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                <button type="button" class={headerClass('completionTokens', 'right')} onclick={() => toggleSort('completionTokens')}>
                  Out Tokens
                  <span class="text-[9px]">{arrow('completionTokens')}</span>
                </button>
              </th>
              <th class="py-2 px-3" aria-sort={sortKey === 'cachedTokens' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                <button
                  type="button"
                  class={headerClass('cachedTokens', 'right')}
                  onclick={() => toggleSort('cachedTokens')}
                  title="Prompt tokens served from cache; already included in In Tokens"
                >
                  Cache Hit Tokens
                  <span class="text-[9px]">{arrow('cachedTokens')}</span>
                </button>
              </th>
            {/if}
            {#if tableView === 'model'}
              <th class="py-2 px-3" aria-sort={sortKey === 'avgTps' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
                <button type="button" class={headerClass('avgTps', 'right')} onclick={() => toggleSort('avgTps')}>
                  Avg Speed
                  <span class="text-[9px]">{arrow('avgTps')}</span>
                </button>
              </th>
            {/if}
            <th class="py-2 px-3" aria-sort={sortKey === 'lastUsed' ? (sortDir === 'asc' ? 'ascending' : 'descending') : 'none'}>
              <button type="button" class={headerClass('lastUsed', 'right')} onclick={() => toggleSort('lastUsed')}>
                Last Used
                <span class="text-[9px]">{arrow('lastUsed')}</span>
              </button>
            </th>
          </tr>
        </thead>
        <tbody class="divide-y divide-border/60">
          {#each pagedRows as row (row.key)}
            {@const resolvedProv = row.provider ? providerDisplayName(row.provider, providerNodes) : 'unknown'}
            {@const hitPct = cacheHitPercent(row.cachedTokens, row.promptTokens)}
            <tr class="hover:bg-surface-2/60 transition-colors">
              <td class="py-2 px-3 font-mono font-medium text-text-main text-xs max-w-[280px]">
                <div class="flex min-w-0 items-center gap-2" title={row.label}>
                  {#if row.provider}
                    <ProviderArtwork
                      id={row.provider}
                      alt={resolvedProv}
                      class="w-4 h-4 object-contain rounded shrink-0 bg-surface-2 p-0.5 border border-border/40 text-[9px] leading-none font-semibold"
                    />
                  {/if}
                  <span class="truncate">{row.label}</span>
                </div>
              </td>
              {#if tableView !== 'provider' && tableView !== 'kind'}
                <td class="py-2 px-3 max-w-[180px]">
                  <div class="flex min-w-0 items-center gap-1.5" title={resolvedProv}>
                    <Badge variant="neutral" size="sm" class="max-w-full truncate">{resolvedProv}</Badge>
                  </div>
                </td>
              {/if}
              <td class="py-2 px-3 text-right font-mono font-semibold text-text-main whitespace-nowrap">
                {fmt(row.requests)}
                {#if row.errors}
                  <span class="block text-[10px] font-normal text-red-500">{fmt(row.errors)} err</span>
                {/if}
              </td>
              {#if viewMode === 'costs'}
                <td class="py-2 px-3 text-right font-mono font-bold text-warning whitespace-nowrap">
                  {costIn(row.cost ?? 0)}
                </td>
              {:else}
                <td class="py-2 px-3 text-right font-mono text-brand-500 whitespace-nowrap">
                  {fmt(row.promptTokens)}
                </td>
                <td class="py-2 px-3 text-right font-mono text-success whitespace-nowrap">
                  {fmt(row.completionTokens)}
                </td>
                <td
                  class="py-2 px-3 text-right font-mono text-info whitespace-nowrap"
                  title={hitPct != null ? `${hitPct}% of this row's input tokens` : 'No input tokens'}
                >
                  {fmt(row.cachedTokens)}{#if hitPct != null && (row.cachedTokens || 0) > 0}<span class="ml-1 text-[10px] text-text-muted">({hitPct}%)</span>{/if}
                </td>
              {/if}
              {#if tableView === 'model'}
                <td class="py-2 px-3 text-right font-mono font-medium text-text-main whitespace-nowrap">
                  {#if ((row.avgTps ?? row.avgSpeed) || 0) > 0}
                    <span class="text-brand-500 font-semibold">{((row.avgTps ?? row.avgSpeed) as number).toFixed(1)}</span>
                    <span class="text-[10px] text-text-muted"> tok/s</span>
                  {:else}
                    <span class="text-text-muted">—</span>
                  {/if}
                </td>
              {/if}
              <td class="py-2 px-3 text-right text-text-muted whitespace-nowrap text-[11px]">
                {timeAgo(row.lastUsed)}
              </td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    {#if totalPages > 1}
      <div class="flex items-center justify-between gap-2 border-t border-border bg-surface-2/40 px-3 py-1.5 text-[11px] text-text-muted">
        <span class="tabular-nums">
          {(currentPage - 1) * PAGE_SIZE + 1}–{Math.min(currentPage * PAGE_SIZE, tableData.length)} of {tableData.length}
        </span>
        <div class="flex items-center gap-1">
          <button
            type="button"
            disabled={currentPage <= 1}
            onclick={() => (currentPage = Math.max(1, currentPage - 1))}
            class="rounded-md border border-border bg-surface px-2 py-0.5 text-xs text-text-main hover:bg-surface-2 disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed"
          >
            Prev
          </button>
          <span class="px-1.5 font-mono tabular-nums">{currentPage}/{totalPages}</span>
          <button
            type="button"
            disabled={currentPage >= totalPages}
            onclick={() => (currentPage = Math.min(totalPages, currentPage + 1))}
            class="rounded-md border border-border bg-surface px-2 py-0.5 text-xs text-text-main hover:bg-surface-2 disabled:opacity-40 cursor-pointer disabled:cursor-not-allowed"
          >
            Next
          </button>
        </div>
      </div>
    {/if}
  {/if}
</Card>