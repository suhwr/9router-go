<script lang="ts">
  import { fmtTokens } from '../../lib/compactNumber'
  import { costIn } from '../../lib/currency.svelte'
  import { cacheHitPercent, type StatsData } from './types'
  let { stats = {} }: { stats?: StatsData } = $props()
  type Scope = 'all' | 'llm' | 'media'
  let scope = $state<Scope>('all')
  const SCOPES: { value: Scope; label: string }[] = [
    { value: 'all', label: 'All Traffic' },
    { value: 'llm', label: 'LLM Only' },
    { value: 'media', label: 'Media Only' },
  ]
  const scopedTotals = $derived.by(() => {
    if (scope === 'all') {
      return {
        requests: stats.totalRequests ?? 0,
        errors: stats.totalErrors ?? 0,
        promptTokens: stats.totalPromptTokens ?? 0,
        completionTokens: stats.totalCompletionTokens ?? 0,
        cachedTokens: stats.totalCachedTokens ?? 0,
        cost: stats.totalCost ?? 0,
        successRate: stats.successRate ?? null,
      }
    }
    const total = scope === 'llm' ? stats.llmTotals : stats.mediaTotals
    if (total) {
      const requests = total.requests ?? 0
      const errors = total.errors ?? 0
      return {
        requests,
        errors,
        promptTokens: total.promptTokens ?? 0,
        completionTokens: total.completionTokens ?? 0,
        cachedTokens: total.cachedTokens ?? 0,
        cost: total.cost ?? 0,
        successRate: requests > 0 ? Math.round(((requests - errors) / requests) * 1000) / 10 : null,
      }
    }
    // Fallback for an older backend without the precomputed totals: fold byKind.
    let requests = 0, errors = 0, promptTokens = 0, completionTokens = 0, cachedTokens = 0, cost = 0
    for (const [kind, item] of Object.entries(stats.byKind || {})) {
      const matches = scope === 'llm' ? kind === 'llm' || kind === '' : kind !== 'llm' && kind !== ''
      if (!matches) continue
      requests += item.requests ?? 0
      errors += item.errors ?? 0
      promptTokens += item.promptTokens ?? 0
      completionTokens += item.completionTokens ?? 0
      cachedTokens += item.cachedTokens ?? 0
      cost += item.cost ?? 0
    }
    return {
      requests,
      errors,
      promptTokens,
      completionTokens,
      cachedTokens,
      cost,
      successRate: requests > 0 ? Math.round(((requests - errors) / requests) * 1000) / 10 : null,
    }
  })
  const cacheHitRate = $derived(cacheHitPercent(scopedTotals.cachedTokens, scopedTotals.promptTokens))
  const cacheHitHint = $derived(
    scope === 'media'
      ? 'Media lanes do not use prompt cache'
      : cacheHitRate != null
        ? `${cacheHitRate}% of input tokens`
        : 'No input tokens yet',
  )
  function fmtSuccessRate(rate?: number | null): string {
    if (rate == null) return '—'
    return `${rate.toFixed(1)}%`
  }
  function rateColor(rate?: number | null): string {
    if (rate == null) return 'text-text-muted'
    if (rate >= 95) return 'text-success'
    if (rate >= 80) return 'text-warning'
    return 'text-red-500'
  }
  function fmtSuccessSubtext(s: { requests: number; errors: number }): string {
    const total = s.requests
    if (total === 0) return 'No requests'
    const errors = s.errors
    const successful = Math.max(0, total - errors)
    if (errors > 0) {
      return `${successful.toLocaleString()} ok · ${errors.toLocaleString()} err`
    }
    return `${successful.toLocaleString()}/${total.toLocaleString()} ok`
  }
</script>
<div class="flex min-w-0 flex-col gap-2">
  <div class="flex flex-wrap items-center justify-between gap-2">
    <div
      class="inline-flex rounded-lg border border-border bg-surface p-0.5"
      role="group"
      aria-label="Usage scope"
    >
      {#each SCOPES as { value, label } (value)}
        <button
          type="button"
          onclick={() => (scope = value)}
          aria-pressed={scope === value}
          class="rounded-md px-2.5 py-0.5 text-[11px] font-semibold transition-colors cursor-pointer {scope === value
            ? 'bg-brand-500 text-white shadow-xs'
            : 'text-text-muted hover:text-text-main'}"
        >
          {label}
        </button>
      {/each}
    </div>
    {#if scope === 'media'}
      <span class="text-[11px] text-text-muted">Media lanes (moderation, STT/TTS, image, video, embedding, web tools) are request-counted and cache-free.</span>
    {:else if scope === 'llm'}
      <span class="text-[11px] text-text-muted">Token and cache-hit metrics count LLM chat traffic only.</span>
    {/if}
  </div>
  <div class="grid min-w-0 grid-cols-2 gap-2 sm:grid-cols-3 xl:grid-cols-6">
    <!-- Card 1: Total Requests -->
    <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
      <div class="flex items-center justify-between gap-1">
        <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Requests</span>
        <span class="material-symbols-outlined shrink-0 text-[14px] text-text-muted/70">swap_horiz</span>
      </div>
      <span
        class="truncate text-lg font-bold tracking-tight text-text-main tabular-nums sm:text-xl leading-snug"
        title={scopedTotals.requests.toLocaleString()}
      >
        {fmtTokens(scopedTotals.requests)}
      </span>
      <span class="truncate text-[10px] text-text-muted">{scope === 'all' ? 'All attempts' : scope === 'llm' ? 'LLM attempts' : 'Media attempts'}</span>
    </div>
    <!-- Card 2: Success Rate -->
    <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
      <div class="flex items-center justify-between gap-1">
        <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Success Rate</span>
        <span class="material-symbols-outlined shrink-0 text-[14px] text-emerald-500/80">check_circle</span>
      </div>
      <span
        class="truncate text-lg font-bold tracking-tight tabular-nums sm:text-xl leading-snug {rateColor(scopedTotals.successRate)}"
        title={fmtSuccessRate(scopedTotals.successRate)}
      >
        {fmtSuccessRate(scopedTotals.successRate)}
      </span>
      <span class="truncate text-[10px] text-text-muted" title={fmtSuccessSubtext(scopedTotals)}>
        {fmtSuccessSubtext(scopedTotals)}
      </span>
    </div>
    <!-- Card 3: Input Tokens -->
    <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
      <div class="flex items-center justify-between gap-1">
        <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Input Tokens</span>
        <span class="material-symbols-outlined shrink-0 text-[14px] text-primary/80">login</span>
      </div>
      <span
        class="truncate text-lg font-bold tracking-tight text-primary tabular-nums sm:text-xl leading-snug"
        title={scopedTotals.promptTokens.toLocaleString()}
      >
        {fmtTokens(scopedTotals.promptTokens)}
      </span>
      <span
        class="truncate text-[10px] text-text-muted"
        title={scope === 'media'
          ? 'Media endpoints do not report LLM input tokens or prompt cache'
          : cacheHitRate != null && scopedTotals.cachedTokens > 0
            ? `${cacheHitRate}% of input tokens served from cache`
            : 'Prompt tokens sent upstream'}
      >
        {scope === 'media'
          ? 'Not applicable to media'
          : scopedTotals.cachedTokens > 0 && cacheHitRate != null
            ? `Prompt · ${cacheHitRate}% cache hit`
            : 'Prompt payload'}
      </span>
    </div>
    <!-- Card 4: Cache Hit Tokens -->
    <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
      <div class="flex items-center justify-between gap-1">
        <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Cache Hit Tokens</span>
        <span class="material-symbols-outlined shrink-0 text-[14px] text-sky-500/80">bolt</span>
      </div>
      <span
        class="truncate text-lg font-bold tracking-tight text-info tabular-nums sm:text-xl leading-snug"
        title="Prompt tokens read from the upstream cache (included in Input Tokens)"
      >
        {fmtTokens(scopedTotals.cachedTokens)}
      </span>
      <span class="truncate text-[10px] text-text-muted" title={scope === 'media' ? 'Media lanes never use prompt cache' : 'Cache hit tokens ÷ input tokens'}>
        {cacheHitHint}
      </span>
    </div>
    <!-- Card 5: Output Tokens -->
    <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
      <div class="flex items-center justify-between gap-1">
        <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Output Tokens</span>
        <span class="material-symbols-outlined shrink-0 text-[14px] text-emerald-500/80">logout</span>
      </div>
      <span
        class="truncate text-lg font-bold tracking-tight text-success tabular-nums sm:text-xl leading-snug"
        title={scopedTotals.completionTokens.toLocaleString()}
      >
        {fmtTokens(scopedTotals.completionTokens)}
      </span>
      <span class="truncate text-[10px] text-text-muted">{scope === 'media' ? 'Not applicable to media' : 'Generated output'}</span>
    </div>
    <!-- Card 6: Estimated Cost -->
    <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
      <div class="flex items-center justify-between gap-1">
        <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Est. Cost</span>
        <span class="material-symbols-outlined shrink-0 text-[14px] text-amber-500/80">payments</span>
      </div>
      <span
        class="truncate text-lg font-bold tracking-tight text-warning tabular-nums sm:text-xl leading-snug"
        title={costIn(scopedTotals.cost)}
      >
        ~{costIn(scopedTotals.cost)}
      </span>
      <span class="truncate text-[10px] text-text-muted">Estimated spend</span>
    </div>
  </div>
</div>
