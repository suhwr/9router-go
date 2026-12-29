<script lang="ts">
  import { api, type AuditAccessSummary, type AuditEntry, type AuditReport, type SpamPeriod } from '../../api/client'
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

  const PERIODS: { id: SpamPeriod; label: string }[] = [
    { id: '24h', label: 'Last 24 hours' },
    { id: '7d', label: 'Last 7 days' },
    { id: '30d', label: 'Last 30 days' },
    { id: 'all', label: 'All time' },
  ]

  let period = $state<SpamPeriod>('7d')
  let summary = $state<AuditAccessSummary | null>(null)
  let summaryError = $state('')
  let summaryLoading = $state(false)
  let pendingBlock = $state<string | null>(null)
  let busyIP = $state('')

  let outcome = $state('')
  let search = $state('')
  let query = $state('')
  let entries = $state<AuditEntry[] | null>(null)
  let cursor = $state('')
  let error = $state('')
  let isLoading = $state(false)
  let report = $state<AuditReport | null>(null)
  let reportError = $state('')
  let isVerifying = $state(false)
  let latest = 0
  let latestSummary = 0

  const blocked = $derived(new Set((summary?.blocked ?? []).map((entry) => entry.ip)))
  const autoBanned = $derived(summary?.autoBanned ?? [])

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
    try {
      const answer = await api.getAuditLog({ outcome, q: query, cursor: older ? cursor : '' })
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
                <span class="break-all">{row.key}</span>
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
    <Card title="Who accessed this gateway" subtitle="From tamper-evident audit log">
      {#if summary.visitors.length === 0}
        <p class="text-sm text-text-muted">No recorded dashboard activity in this period.</p>
      {:else}
        <ul class="divide-y divide-border-subtle">
          {#each summary.visitors.slice(0, 12) as row (row.clientIp)}
            <li class="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
              <div class="min-w-0">
                <p class="flex flex-wrap items-center gap-2 font-code text-sm text-text-main">
                  <span class="break-all">{row.clientIp}</span>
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

    <Card title="Non-LLM backend & probing tracker" subtitle="Live since restart (401/403, 404 scans, blocked hits)">
      {#if summary.live.byIp.length === 0}
        <p class="text-sm text-text-muted">No non-LLM traffic recorded since restart.</p>
      {:else}
        <ul class="divide-y divide-border-subtle">
          {#each summary.live.byIp.slice(0, 12) as row (row.ip)}
            <li class="flex items-center justify-between gap-3 py-2.5 first:pt-0 last:pb-0">
              <div class="min-w-0">
                <p class="flex flex-wrap items-center gap-2 font-code text-sm text-text-main">
                  <span class="break-all">{row.ip}</span>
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

<Card title="Audit log" subtitle="Newest first">
  <form
    class="mb-4 flex flex-wrap gap-2"
    onsubmit={(e) => {
      e.preventDefault()
      query = search.trim()
    }}
  >
    <input
      type="search"
      bind:value={search}
      aria-label="Search the audit log"
      placeholder="IP address, or a code such as auth.login"
      class="h-11 min-w-0 flex-1 basis-full rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 sm:h-9 sm:basis-0"
    />
    <Button type="submit" variant="outline" class="h-11 sm:h-9">Search</Button>
    <select
      bind:value={outcome}
      aria-label="Result"
      class="h-11 flex-1 rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 cursor-pointer sm:h-9 sm:flex-none"
    >
      {#each OUTCOMES as option (option.id)}
        <option value={option.id}>{option.label}</option>
      {/each}
    </select>
  </form>

  {#if error || !entries}
    <LoadState {error} onretry={() => load()} />
  {/if}
  {#if entries?.length === 0}
    <p class="text-sm text-text-muted">{query || outcome ? 'Nothing matches.' : 'Nothing recorded yet.'}</p>
  {:else if entries}
    <ul class="divide-y divide-border-subtle">
      {#each entries as entry (entry.id)}
        <li class="flex items-start justify-between gap-3 py-3 first:pt-0 last:pb-0">
          <div class="min-w-0">
            <p class="break-words text-sm font-medium text-text-main">{actionName(entry.action)}</p>
            <p class="mt-0.5 break-words text-xs text-text-muted">
              <span class="font-code">{entry.client_ip || 'unknown address'}</span>, <span title={entry.user_agent}>{deviceName(entry.user_agent)}</span>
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
