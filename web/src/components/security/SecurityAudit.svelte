<script lang="ts">
  import { api, type AuditAccessSummary, type AuditEntry, type AuditLogFilter, type AuditReport, type SpamPeriod } from '../../api/client'
  import { notifications as notify } from '../../lib/notifications'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import ConfirmModal from '../../lib/ui/ConfirmModal.svelte'
  import LoadState from './LoadState.svelte'
  import { actionName, deviceName } from './auditText'
  import { errorText, formatWhen, isThisServer } from './securityTabs'

  const OUTCOMES = [
    { id: '', label: 'Every result' },
    { id: 'success', label: 'Done' },
    { id: 'denied', label: 'Refused' },
    { id: 'failure', label: 'Failed' },
  ]

  const CATEGORIES = [
    { id: '', label: 'Every category' },
    { id: 'auth.*', label: 'Auth & login' },
    { id: 'ip.*', label: 'IP block & auto-ban' },
    { id: 'blocked-ips.*', label: 'Blocklist changes' },
    { id: 'settings.*', label: 'Settings' },
    { id: 'keys.*', label: 'Gateway keys' },
    { id: 'providers.*', label: 'Provider accounts' },
    { id: 'connections.*', label: 'Connections' },
    { id: 'combos.*', label: 'Combos' },
    { id: 'guardrails.*', label: 'Guardrails' },
    { id: 'ip.*,blocked-ips.*', label: 'Blocked & auto-ban' },
    { id: 'settings.database*,vault.*,keys.*,providers.*', label: 'DB & sensitive' },
  ]

  const STATUS_OPTIONS = [
    { id: '', label: 'Any status' },
    { id: '401', label: '401 Unauthorized' },
    { id: '403', label: '403 Forbidden' },
    { id: '429', label: '429 Rate limited' },
    { id: '4xx', label: '4xx Client errors' },
    { id: '5xx', label: '5xx Server errors' },
    { id: '2xx', label: '2xx Success' },
  ]

  const METHOD_OPTIONS = ['', 'GET', 'POST', 'PUT', 'DELETE', 'PATCH']

  const PERIODS: { id: SpamPeriod; label: string }[] = [
    { id: '24h', label: 'Last 24 hours' },
    { id: '7d', label: 'Last 7 days' },
    { id: '30d', label: 'Last 30 days' },
    { id: 'all', label: 'All time' },
  ]

  type PresetId = 'all' | 'threats' | 'auth' | 'blocked' | 'sensitive'

  const PRESETS: { id: PresetId; label: string }[] = [
    { id: 'all', label: 'All' },
    { id: 'threats', label: 'Threats & Denied' },
    { id: 'auth', label: 'Auth & Login' },
    { id: 'blocked', label: 'Blocked & Auto-Ban' },
    { id: 'sensitive', label: 'DB & Sensitive' },
  ]

  let period = $state<SpamPeriod>('7d')
  let summary = $state<AuditAccessSummary | null>(null)
  let summaryError = $state('')
  let summaryLoading = $state(false)
  let pendingBlock = $state<string | null>(null)
  let busyIP = $state('')

  // Filter drafts (committed on submit / Enter / preset / click-to-filter IP).
  let searchInput = $state('')
  let ipInput = $state('')

  // Active filters sent to /api/audit and /api/audit/export.
  let outcome = $state('')
  let query = $state('')
  let ipFilter = $state('')
  let actionFilter = $state('')
  let statusFilter = $state('')
  let methodFilter = $state('')
  let hideBlocked = $state(false)
  let syncPeriod = $state(true)

  let entries = $state<AuditEntry[] | null>(null)
  let cursor = $state('')
  let error = $state('')
  let isLoading = $state(false)
  let report = $state<AuditReport | null>(null)
  let reportError = $state('')
  let isVerifying = $state(false)
  let latest = 0
  let latestSummary = 0
  let auditCardEl = $state<HTMLDivElement | null>(null)

  const blocked = $derived(new Set((summary?.blocked ?? []).map((entry) => entry.ip)))
  const autoBanned = $derived(summary?.autoBanned ?? [])

  const activeFilter = $derived<Omit<AuditLogFilter, 'cursor'>>({
    outcome: outcome || undefined,
    q: query || undefined,
    ip: ipFilter || undefined,
    action: actionFilter || undefined,
    exclude_action: hideBlocked ? 'ip.blocked' : undefined,
    status: statusFilter || undefined,
    method: methodFilter || undefined,
    period: syncPeriod && period !== 'all' ? period : undefined,
  })

  const exportUrl = $derived(api.getAuditExportUrl(activeFilter))

  const hasActiveFilters = $derived(
    Boolean(outcome || query || ipFilter || actionFilter || statusFilter || methodFilter || hideBlocked)
  )

  const activePreset = $derived.by((): PresetId | null => {
    if (!outcome && !query && !ipFilter && !actionFilter && !statusFilter && !methodFilter) return 'all'
    if (outcome === 'denied' && !actionFilter && !statusFilter && !methodFilter) return 'threats'
    if (actionFilter === 'auth.*' && !outcome && !statusFilter && !methodFilter) return 'auth'
    if (actionFilter === 'ip.*,blocked-ips.*' && !outcome && !statusFilter && !methodFilter) return 'blocked'
    if (actionFilter === 'settings.database*,vault.*,keys.*,providers.*' && !outcome && !statusFilter && !methodFilter) {
      return 'sensitive'
    }
    return null
  })

  function applyPreset(id: PresetId) {
    statusFilter = ''
    methodFilter = ''
    if (id === 'all') {
      outcome = ''
      actionFilter = ''
      query = ''
      searchInput = ''
      ipFilter = ''
      ipInput = ''
      hideBlocked = false
      return
    }
    if (id === 'threats') {
      outcome = 'denied'
      actionFilter = ''
      return
    }
    outcome = ''
    if (id === 'auth') actionFilter = 'auth.*'
    else if (id === 'blocked') actionFilter = 'ip.*,blocked-ips.*'
    else if (id === 'sensitive') actionFilter = 'settings.database*,vault.*,keys.*,providers.*'
  }

  function clearFilters() {
    applyPreset('all')
  }

  function filterByIP(ip: string) {
    if (!ip) return
    ipInput = ip
    ipFilter = ip
    auditCardEl?.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }

  function submitFilters(e: Event) {
    e.preventDefault()
    query = searchInput.trim()
    ipFilter = ipInput.trim()
  }

  function statusClass(code: number): string {
    if (code >= 500 || code === 401 || code === 403) return 'bg-red-500/12 text-red-700 dark:text-red-400 border-red-500/25'
    if (code === 404 || code === 429) return 'bg-amber-500/12 text-amber-700 dark:text-amber-400 border-amber-500/25'
    if (code >= 200 && code < 300) return 'bg-surface-2 text-text-muted border-border-subtle'
    return 'bg-surface-2 text-text-muted border-border-subtle'
  }

  async function loadSummary() {
    const turn = ++latestSummary
    summaryLoading = true
    summaryError = ''
    try {
      const answer = await api.getAuditAccessSummary(period)
      if (turn === latestSummary) summary = answer
    } catch (err) {
      if (turn === latestSummary) summaryError = errorText(err)
    } finally {
      if (turn === latestSummary) summaryLoading = false
    }
  }

  async function load(older = false) {
    // Only the newest answer counts when a filter changes quickly.
    const turn = ++latest
    isLoading = true
    error = ''
    const params: AuditLogFilter = {
      ...activeFilter,
      cursor: older ? cursor : '',
    }
    try {
      const answer = await api.getAuditLog(params)
      if (turn !== latest) return
      entries = older ? [...(entries ?? []), ...answer.entries] : answer.entries
      cursor = answer.next_cursor ?? ''
    } catch (err) {
      if (turn === latest) error = errorText(err)
    } finally {
      if (turn === latest) isLoading = false
    }
  }

  $effect(() => {
    void period
    loadSummary()
  })

  $effect(() => {
    void outcome
    void query
    void ipFilter
    void actionFilter
    void statusFilter
    void methodFilter
    void hideBlocked
    void syncPeriod
    void period
    load()
  })

  async function verify() {
    isVerifying = true
    report = null
    reportError = ''
    try {
      report = await api.verifyAuditLog()
    } catch (err) {
      reportError = errorText(err)
    } finally {
      isVerifying = false
    }
  }

  async function confirmBlock() {
    if (!pendingBlock) return
    const ip = pendingBlock
    busyIP = ip
    try {
      await api.blockIP(ip, '', 'Blocked from the Audit & Access page')
      notify.success(`${ip} is blocked`)
      await loadSummary()
    } catch (err) {
      notify.error(errorText(err))
    } finally {
      pendingBlock = null
      busyIP = ''
    }
  }

  async function unblock(ip: string) {
    busyIP = ip
    try {
      await api.unblockIP(ip)
      notify.success(`${ip} is no longer blocked`)
      await loadSummary()
    } catch (err) {
      notify.error(errorText(err))
    } finally {
      busyIP = ''
    }
  }

  const count = (n: number) => n.toLocaleString()
</script>

<div class="flex flex-wrap items-center justify-between gap-3">
  <p class="text-sm text-text-muted">Sign-ins, backend access, probing attempts and every change, with where it came from.</p>
  <div class="flex flex-wrap items-center gap-2">
    <select
      bind:value={period}
      aria-label="Summary period"
      class="h-11 sm:h-9 rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 cursor-pointer"
    >
      {#each PERIODS as option (option.id)}
        <option value={option.id}>{option.label}</option>
      {/each}
    </select>
    <Button variant="outline" loading={summaryLoading} class="h-11 sm:h-9" onclick={() => { loadSummary(); load() }}>Refresh</Button>
    <Button variant="outline" loading={isVerifying} class="h-11 sm:h-9" onclick={verify}>Check for tampering</Button>
  </div>
</div>

{#if reportError}
  <LoadState error={reportError} onretry={verify} />
{:else if report}
  <p role="status" class="text-sm font-medium {report.ok ? 'text-text-main' : 'text-red-700 dark:text-red-400'}">
    {#if report.ok}
      All {report.entries.toLocaleString()} entries are unchanged.
    {:else}
      {report.breaks.length} places do not match: {report.breaks[0]?.reason}.
    {/if}
  </p>
{/if}

{#if summaryError && !summary}
  <LoadState error={summaryError} onretry={loadSummary} />
{:else if summary}
  <dl class="grid grid-cols-2 overflow-hidden rounded-[14px] border border-border-subtle bg-surface sm:grid-cols-4">
    {#each [
      { label: 'Non-LLM hits', value: summary.live.totals.requests, tone: 'text-text-main' },
      { label: 'Denied (401/403)', value: summary.live.totals.denied, tone: summary.live.totals.denied ? 'text-red-700 dark:text-red-400' : 'text-text-main' },
      { label: 'Probing (404)', value: summary.live.totals.notFound, tone: summary.live.totals.notFound ? 'text-amber-700 dark:text-amber-400' : 'text-text-main' },
      { label: 'Blocked hits', value: summary.live.totals.blockedHits, tone: summary.live.totals.blockedHits ? 'text-red-700 dark:text-red-400' : 'text-text-main' },
    ] as stat (stat.label)}
      <div class="border-border-subtle p-4 not-first:sm:border-l nth-[2n]:border-l nth-[n+3]:border-t nth-[n+3]:sm:border-t-0">
        <dt class="text-xs text-text-muted">{stat.label}</dt>
        <dd class="mt-1 text-xl font-semibold tabular-nums {stat.tone}">{count(stat.value)}</dd>
      </div>
    {/each}
  </dl>

  {#if autoBanned.length > 0}
    <Card title="Auto-banned attackers" subtitle="Temporarily blocked after brute-force lockout or 401 scanning burst">
      <ul class="divide-y divide-border-subtle">
        {#each autoBanned as row (row.key)}
          <li class="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
            <div class="min-w-0">
              <p class="flex flex-wrap items-center gap-2 font-code text-sm text-text-main">
                <button
                  type="button"
                  onclick={() => filterByIP(row.key)}
                  title="Filter audit log by {row.key}"
                  class="break-all text-left underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40 rounded cursor-pointer"
                >{row.key}</button>
                <Badge tone="danger" size="sm">Strike {row.strikes}</Badge>
              </p>
              <p class="mt-0.5 text-xs text-text-muted">
                {row.reason}. Until {formatWhen(row.expiresAt)}
              </p>
            </div>
            <Button variant="outline" size="sm" loading={busyIP === row.key} onclick={() => unblock(row.key)}>Unblock</Button>
          </li>
        {/each}
      </ul>
    </Card>
  {/if}

  <div class="grid grid-cols-1 items-start gap-5 lg:grid-cols-2">
    <Card title="Who accessed this gateway" subtitle="From tamper-evident audit log — click an IP to filter">
      {#if summary.visitors.length === 0}
        <p class="text-sm text-text-muted">No recorded dashboard activity in this period.</p>
      {:else}
        <ul class="divide-y divide-border-subtle">
          {#each summary.visitors.slice(0, 12) as row (row.clientIp)}
            <li class="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
              <div class="min-w-0">
                <p class="flex flex-wrap items-center gap-2 font-code text-sm text-text-main">
                  <button
                    type="button"
                    onclick={() => filterByIP(row.clientIp)}
                    title="Filter audit log by {row.clientIp}"
                    class="break-all text-left underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40 rounded cursor-pointer"
                  >{row.clientIp}</button>
                  {#if isThisServer(row.clientIp)}<Badge size="sm">This server</Badge>{/if}
                </p>
                <p class="mt-0.5 text-xs text-text-muted">
                  {count(row.logins)} sign-ins, {count(row.total)} events{#if row.denied > 0}, <span class="text-red-700 dark:text-red-400">{count(row.denied)} refused</span>{/if}.
                  Last seen {formatWhen(row.lastSeen)}
                </p>
                {#if row.userAgent}
                  <p class="mt-0.5 truncate text-xs text-text-subtle" title={row.userAgent}>{deviceName(row.userAgent)}</p>
                {/if}
              </div>
              {#if blocked.has(row.clientIp)}
                <Button variant="outline" size="sm" loading={busyIP === row.clientIp} onclick={() => unblock(row.clientIp)}>Unblock</Button>
              {:else if !isThisServer(row.clientIp)}
                <Button variant="outline" size="sm" onclick={() => (pendingBlock = row.clientIp)}>Block</Button>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </Card>

    <Card title="Non-LLM backend & probing tracker" subtitle="Live since restart (401/403, 404 scans, blocked hits) — click an IP to filter">
      {#if summary.live.byIp.length === 0}
        <p class="text-sm text-text-muted">No non-LLM traffic recorded since restart.</p>
      {:else}
        <ul class="divide-y divide-border-subtle">
          {#each summary.live.byIp.slice(0, 12) as row (row.ip)}
            <li class="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
              <div class="min-w-0">
                <p class="flex flex-wrap items-center gap-2 font-code text-sm text-text-main">
                  <button
                    type="button"
                    onclick={() => filterByIP(row.ip)}
                    title="Filter audit log by {row.ip}"
                    class="break-all text-left underline-offset-2 hover:underline focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40 rounded cursor-pointer"
                  >{row.ip}</button>
                  {#if isThisServer(row.ip)}<Badge size="sm">This server</Badge>{/if}
                  {#if row.blockedHits > 0}<Badge tone="danger" size="sm">{count(row.blockedHits)} blocked</Badge>{/if}
                </p>
                <p class="mt-0.5 text-xs text-text-muted">
                  {count(row.requests)} hits{#if row.denied > 0}, <span class="text-red-700 dark:text-red-400">{count(row.denied)} denied</span>{/if}{#if row.notFound > 0}, <span class="text-amber-700 dark:text-amber-400">{count(row.notFound)} 404</span>{/if}.
                  Last seen {formatWhen(row.lastSeen)}
                </p>
                {#if row.paths.length > 0}
                  <p class="mt-0.5 truncate font-code text-xs text-text-subtle" title={row.paths.join(', ')}>{row.paths.join(', ')}</p>
                {/if}
              </div>
              {#if blocked.has(row.ip)}
                <Button variant="outline" size="sm" loading={busyIP === row.ip} onclick={() => unblock(row.ip)}>Unblock</Button>
              {:else if !isThisServer(row.ip)}
                <Button variant="outline" size="sm" onclick={() => (pendingBlock = row.ip)}>Block</Button>
              {/if}
            </li>
          {/each}
        </ul>
      {/if}
    </Card>
  </div>
{/if}

<div bind:this={auditCardEl} class="scroll-mt-4">
  <Card title="Audit log" subtitle="Newest first — combine filters or click any IP">
    <!-- Quick-filter preset chips + blocked-noise toggle -->
    <div class="mb-3 flex flex-wrap items-center gap-1.5" role="group" aria-label="Quick audit filters">
      {#each PRESETS as preset (preset.id)}
        {@const selected = activePreset === preset.id}
        <button
          type="button"
          aria-pressed={selected}
          onclick={() => applyPreset(preset.id)}
          class="h-9 sm:h-7 rounded-full border px-3 text-xs font-medium transition-colors cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40 {selected
            ? 'border-brand-500 bg-brand-500 text-white'
            : 'border-border bg-surface text-text-muted hover:bg-surface-2 hover:text-text-main'}"
        >
          {preset.label}
        </button>
      {/each}

      <button
        type="button"
        aria-pressed={hideBlocked}
        onclick={() => (hideBlocked = !hideBlocked)}
        class="h-9 sm:h-7 rounded-full border px-3 text-xs font-medium transition-colors cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40 {hideBlocked
          ? 'border-amber-500/50 bg-amber-500/15 text-amber-800 dark:text-amber-300'
          : 'border-border bg-surface text-text-muted hover:bg-surface-2 hover:text-text-main'}"
      >
        Hide blocked IP noise
      </button>

      <div class="ml-auto flex flex-wrap items-center gap-2">
        {#if hasActiveFilters}
          <button
            type="button"
            onclick={clearFilters}
            class="h-9 sm:h-7 rounded-lg px-2 text-xs font-medium text-text-muted hover:text-text-main hover:bg-surface-2 transition-colors cursor-pointer focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40"
          >
            Clear filters
          </button>
        {/if}
        <a
          href={exportUrl}
          download
          class="inline-flex h-9 sm:h-7 items-center rounded-lg border border-border bg-surface px-2.5 text-xs font-medium text-text-main hover:bg-surface-2 transition-colors focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40"
        >
          Export JSONL
        </a>
      </div>
    </div>

    <!-- Combinable filter bar -->
    <form class="mb-4 flex flex-col gap-2" onsubmit={submitFilters}>
      <div class="flex flex-wrap gap-2">
        <input
          type="search"
          bind:value={searchInput}
          aria-label="Search the audit log"
          placeholder="Search route, user agent (e.g. python-requests), action, or request ID"
          class="h-11 min-w-0 flex-1 basis-full rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 sm:h-9 sm:basis-60"
        />
        <input
          type="search"
          bind:value={ipInput}
          aria-label="Filter by IP address or subnet prefix"
          placeholder="IP or prefix (e.g. 91.92.)"
          class="h-11 min-w-0 flex-1 basis-40 rounded-[10px] border border-border bg-surface px-3 font-code text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 sm:h-9 sm:max-w-52"
        />
        <Button type="submit" variant="outline" class="h-11 sm:h-9">Apply</Button>
      </div>

      <div class="flex flex-wrap items-center gap-2">
        <select
          bind:value={actionFilter}
          aria-label="Action category"
          class="h-11 min-w-0 flex-1 rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 cursor-pointer sm:h-9 sm:flex-none"
        >
          {#each CATEGORIES as option (option.id)}
            <option value={option.id}>{option.label}</option>
          {/each}
        </select>

        <select
          bind:value={outcome}
          aria-label="Result"
          class="h-11 min-w-0 flex-1 rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 cursor-pointer sm:h-9 sm:flex-none"
        >
          {#each OUTCOMES as option (option.id)}
            <option value={option.id}>{option.label}</option>
          {/each}
        </select>

        <select
          bind:value={statusFilter}
          aria-label="HTTP status"
          class="h-11 min-w-0 flex-1 rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 cursor-pointer sm:h-9 sm:flex-none"
        >
          {#each STATUS_OPTIONS as option (option.id)}
            <option value={option.id}>{option.label}</option>
          {/each}
        </select>

        <select
          bind:value={methodFilter}
          aria-label="HTTP method"
          class="h-11 min-w-0 flex-1 rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 cursor-pointer sm:h-9 sm:flex-none"
        >
          {#each METHOD_OPTIONS as m (m)}
            <option value={m}>{m || 'Any method'}</option>
          {/each}
        </select>

        <label class="inline-flex h-11 sm:h-9 items-center gap-2 rounded-[10px] border border-border-subtle bg-surface-2/60 px-3 text-xs text-text-muted cursor-pointer select-none">
          <input
            type="checkbox"
            bind:checked={syncPeriod}
            class="size-4 accent-brand-500 rounded cursor-pointer"
          />
          <span>Follow period ({period === 'all' ? 'All' : period})</span>
        </label>
      </div>
    </form>

    {#if error || !entries}
      <LoadState {error} onretry={() => load()} />
    {/if}
    {#if entries?.length === 0}
      <p class="text-sm text-text-muted">{hasActiveFilters ? 'Nothing matches the current filters.' : 'Nothing recorded yet.'}</p>
    {:else if entries}
      <ul class="divide-y divide-border-subtle">
        {#each entries as entry (entry.id)}
          <li class="flex items-start justify-between gap-3 py-3 first:pt-0 last:pb-0">
            <div class="min-w-0">
              <div class="flex flex-wrap items-center gap-x-2 gap-y-1">
                <p class="break-words text-sm font-medium text-text-main">{actionName(entry.action)}</p>
                {#if entry.method || entry.route || entry.status_code > 0}
                  <span class="inline-flex max-w-full items-center gap-1.5 rounded-md border px-1.5 py-0.5 font-code text-[11px] {statusClass(entry.status_code)}">
                    {#if entry.method}<span class="font-semibold">{entry.method}</span>{/if}
                    {#if entry.route}<span class="truncate">{entry.route}</span>{/if}
                    {#if entry.status_code > 0}<span class="tabular-nums opacity-90">· {entry.status_code}</span>{/if}
                  </span>
                {/if}
              </div>
              <p class="mt-0.5 break-words text-xs text-text-muted">
                {#if entry.client_ip}
                  <button
                    type="button"
                    onclick={() => filterByIP(entry.client_ip)}
                    title="Filter audit log by {entry.client_ip}"
                    class="font-code underline-offset-2 hover:underline hover:text-text-main focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/40 rounded cursor-pointer"
                  >{entry.client_ip}</button>
                {:else}
                  <span class="font-code">unknown address</span>
                {/if},
                <span title={entry.user_agent}>{deviceName(entry.user_agent)}</span>
              </p>
              {#if entry.details.fields}
                <p class="mt-0.5 truncate font-code text-xs text-text-muted" title={entry.details.fields}>{entry.details.fields}</p>
              {/if}
            </div>
            <div class="flex shrink-0 flex-col items-end gap-1">
              <time datetime={entry.time} class="text-xs tabular-nums text-text-muted">{formatWhen(entry.time)}</time>
              {#if entry.outcome === 'denied'}
                <Badge tone="danger" size="sm">Refused</Badge>
              {:else if entry.outcome === 'failure'}
                <Badge size="sm">Failed</Badge>
              {/if}
            </div>
          </li>
        {/each}
      </ul>
      {#if cursor}
        <Button variant="outline" class="mt-4 h-11 sm:h-9" loading={isLoading} onclick={() => load(true)}>Show older entries</Button>
      {/if}
    {/if}
  </Card>
</div>

<ConfirmModal
  isOpen={pendingBlock !== null}
  title={pendingBlock ? `Block ${pendingBlock}?` : ''}
  message="Requests from this address will be refused with 403 until you unblock it."
  confirmText="Block address"
  variant="danger"
  loading={busyIP !== ''}
  onConfirm={confirmBlock}
  onCancel={() => (pendingBlock = null)}
/>
