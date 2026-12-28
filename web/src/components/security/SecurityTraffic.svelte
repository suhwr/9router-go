<script lang="ts">
  import { api, type SpamPeriod, type SpamRankingResponse } from '../../api/client'
  import { notifications as notify } from '../../lib/notifications'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import ConfirmModal from '../../lib/ui/ConfirmModal.svelte'
  import Input from '../../lib/ui/Input.svelte'
  import LoadState from './LoadState.svelte'
  import { errorText, formatWhen, isThisServer } from './securityTabs'

  const PERIODS: { id: SpamPeriod; label: string }[] = [
    { id: '24h', label: 'Last 24 hours' },
    { id: '7d', label: 'Last 7 days' },
    { id: '30d', label: 'Last 30 days' },
    { id: 'all', label: 'All time' },
  ]

  let period = $state<SpamPeriod>('24h')
  let traffic = $state<SpamRankingResponse | null>(null)
  let error = $state('')
  let isLoading = $state(false)
  let busyIP = $state('')
  let manualIP = $state('')
  let manualError = $state('')
  let pendingBlock = $state<{ ip: string; country: string } | null>(null)
  let latest = 0

  const blocked = $derived(new Set((traffic?.blocked ?? []).map((entry) => entry.ip)))

  async function load() {
    // Only the newest answer counts when the period changes quickly.
    const turn = ++latest
    isLoading = true
    error = ''
    try {
      const answer = await api.getSpamRanking(period)
      if (turn === latest) traffic = answer
    } catch (err) {
      if (turn === latest) error = errorText(err)
    } finally {
      if (turn === latest) isLoading = false
    }
  }

  $effect(() => {
    void period
    load()
  })

  async function block() {
    if (!pendingBlock) return
    const { ip, country } = pendingBlock
    busyIP = ip
    manualError = ''
    try {
      await api.blockIP(ip, country, 'Blocked from the Security page')
      notify.success(`${ip} is blocked`)
      if (manualIP.trim() === ip) manualIP = ''
      await load()
    } catch (err) {
      if (manualIP.trim() === ip) manualError = errorText(err)
      else notify.error(errorText(err))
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
      await load()
    } catch (err) {
      notify.error(errorText(err))
    } finally {
      busyIP = ''
    }
  }

  const count = (n: number) => n.toLocaleString()
</script>

<div class="flex flex-wrap items-center justify-between gap-3">
  <p class="text-sm text-text-muted">Who sends requests to this gateway, and who may not.</p>
  <div class="flex items-center gap-2">
    <select
      bind:value={period}
      aria-label="Period"
      class="h-11 sm:h-9 rounded-[10px] border border-border bg-surface px-3 text-sm text-text-main focus:outline-none focus:ring-2 focus:ring-brand-500/40 cursor-pointer"
    >
      {#each PERIODS as option (option.id)}
        <option value={option.id}>{option.label}</option>
      {/each}
    </select>
    <Button variant="outline" loading={isLoading} class="h-11 sm:h-9" onclick={load}>Refresh</Button>
  </div>
</div>

{#if error || !traffic}
  <LoadState {error} onretry={load} />
{/if}

{#if traffic}
  <dl class="grid grid-cols-2 overflow-hidden rounded-[14px] border border-border-subtle bg-surface sm:grid-cols-4">
    {#each [
      { label: 'Requests', value: traffic.totals.requests, tone: 'text-text-main' },
      { label: 'Failed', value: traffic.totals.errors, tone: traffic.totals.errors ? 'text-red-700 dark:text-red-400' : 'text-text-main' },
      { label: 'Rate limited', value: traffic.totals.rate429, tone: traffic.totals.rate429 ? 'text-amber-700 dark:text-amber-400' : 'text-text-main' },
      { label: 'Addresses', value: traffic.totals.uniqueIps, tone: 'text-text-main' },
    ] as stat (stat.label)}
      <div class="border-border-subtle p-4 not-first:sm:border-l nth-[2n]:border-l nth-[n+3]:border-t nth-[n+3]:sm:border-t-0">
        <dt class="text-xs text-text-muted">{stat.label}</dt>
        <dd class="mt-1 text-xl font-semibold tabular-nums {stat.tone}">{count(stat.value)}</dd>
      </div>
    {/each}
  </dl>

  <Card title="Addresses" subtitle="Busiest first">
    {#if traffic.byIp.length === 0}
      <p class="text-sm text-text-muted">No requests in this period.</p>
    {:else}
      <ul class="divide-y divide-border-subtle">
        {#each traffic.byIp as row (row.ip)}
          <li class="flex items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
            <div class="min-w-0">
              <p class="flex flex-wrap items-center gap-2 font-code text-sm text-text-main">
                <span class="break-all">{row.flag} {row.ip}</span>
                {#if isThisServer(row.ip)}<Badge size="sm">Programs on this server</Badge>{/if}
              </p>
              <p class="mt-0.5 text-xs text-text-muted">
                {count(row.requests)} requests, {count(row.errors)} failed, {count(row.rate429)} rate limited.
                Last seen {formatWhen(row.lastSeen)}
              </p>
              {#if row.keys.length}
                <p class="mt-0.5 truncate font-code text-xs text-text-subtle" title={row.keys.join(', ')}>{row.keys.join(', ')}</p>
              {/if}
            </div>
            {#if blocked.has(row.ip)}
              <Badge tone="danger" size="sm">Blocked</Badge>
            {:else if !isThisServer(row.ip)}
              <Button
                variant="outline"
                size="sm"
                title={`Refuse every request from ${row.ip}`}
                onclick={() => (pendingBlock = { ip: row.ip, country: row.country === 'unknown' ? '' : row.country })}
              >
                Block
              </Button>
            {/if}
          </li>
        {/each}
      </ul>
    {/if}
  </Card>

  <div class="grid grid-cols-1 items-start gap-5 lg:grid-cols-2">
    <Card title="Blocked addresses" subtitle="Their API requests are refused with 403">
      <form
        class="flex flex-col gap-2 sm:flex-row sm:items-end"
        onsubmit={(e) => {
          e.preventDefault()
          if (manualIP.trim()) pendingBlock = { ip: manualIP.trim(), country: '' }
        }}
      >
        <Input id="block-ip" label="Block an address" placeholder="203.0.113.7" bind:value={manualIP} error={manualError} class="flex-1" />
        <Button type="submit" variant="outline" class="h-11" disabled={!manualIP.trim()}>Block</Button>
      </form>
      {#if traffic.blocked.length === 0}
        <p class="mt-4 text-sm text-text-muted">No address is blocked.</p>
      {:else}
        <ul class="mt-4 divide-y divide-border-subtle">
          {#each traffic.blocked as entry (entry.ip)}
            <li class="flex items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
              <div class="min-w-0">
                <p class="break-all font-code text-sm text-text-main">{entry.ip}</p>
                <p class="text-xs text-text-muted">Since {formatWhen(entry.blockedAt)}</p>
              </div>
              <Button variant="outline" size="sm" loading={busyIP === entry.ip} title={`Allow ${entry.ip} again`} onclick={() => unblock(entry.ip)}>
                Unblock
              </Button>
            </li>
          {/each}
        </ul>
      {/if}
    </Card>

    <Card title="Latest requests" subtitle="Newest first, whatever the period">
      {#if traffic.recent.length === 0}
        <p class="text-sm text-text-muted">No requests yet.</p>
      {:else}
        <ul class="max-h-96 divide-y divide-border-subtle overflow-y-auto custom-scrollbar">
          <!-- Keyed by id: one client often sends several requests in the same second. -->
          {#each traffic.recent as row (row.id)}
            <li class="flex items-center justify-between gap-3 py-2 pr-2">
              <div class="min-w-0">
                <p class="truncate font-code text-xs text-text-main">{row.flag} {row.clientIp}</p>
                <p class="truncate text-xs text-text-subtle">{formatWhen(row.timestamp)}, {row.apiKeyMasked}</p>
              </div>
              <Badge size="sm" tone={row.statusCode === 429 ? 'warning' : row.status === 'success' ? 'success' : 'danger'}>
                {row.statusCode || row.status}
              </Badge>
            </li>
          {/each}
        </ul>
      {/if}
    </Card>
  </div>
{/if}

<ConfirmModal
  isOpen={!!pendingBlock}
  title="Block this address?"
  message={`${pendingBlock?.ip ?? ''} gets a 403 for every API request until you unblock it. The dashboard stays reachable from there.`}
  confirmText="Block address"
  loading={!!busyIP}
  onClose={() => (pendingBlock = null)}
  onConfirm={block}
/>
