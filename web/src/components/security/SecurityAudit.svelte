<script lang="ts">
  import { api, type AuditEntry, type AuditReport } from '../../api/client'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import LoadState from './LoadState.svelte'
  import { actionName, deviceName } from './auditText'
  import { errorText, formatWhen } from './securityTabs'

  const OUTCOMES = [
    { id: '', label: 'Every result' },
    { id: 'success', label: 'Done' },
    { id: 'denied', label: 'Refused' },
    { id: 'failure', label: 'Failed' },
  ]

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
</script>

<div class="flex flex-wrap items-center justify-between gap-3">
  <p class="text-sm text-text-muted">Sign-ins, backups and every change, with where it came from.</p>
  <Button variant="outline" loading={isVerifying} class="h-11 sm:h-9" onclick={verify}>Check for tampering</Button>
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
