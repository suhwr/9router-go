<script lang="ts">
  import { fmtTokens } from '../../lib/compactNumber'
  import { costIn } from '../../lib/currency.svelte'
  import { cacheHitPercent, type StatsData } from './types'

  let { stats = {} }: { stats?: StatsData } = $props()

  const cachedTokens = $derived(stats.totalCachedTokens ?? 0)
  const cacheHitRate = $derived(cacheHitPercent(cachedTokens, stats.totalPromptTokens))
  const cacheHitHint = $derived(
    cacheHitRate != null ? `${cacheHitRate}% of input tokens` : 'No input tokens yet',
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

  function fmtSuccessSubtext(s: StatsData): string {
    const total = s.totalRequests ?? 0
    if (total === 0) return 'No requests'
    const errors = s.totalErrors ?? 0
    const successful = Math.max(0, total - errors)
    if (errors > 0) {
      return `${successful.toLocaleString()} ok · ${errors.toLocaleString()} err`
    }
    return `${successful.toLocaleString()}/${total.toLocaleString()} ok`
  }
</script>

<div class="grid min-w-0 grid-cols-2 gap-2 sm:grid-cols-3 xl:grid-cols-6">
  <!-- Card 1: Total Requests -->
  <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
    <div class="flex items-center justify-between gap-1">
      <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Requests</span>
      <span class="material-symbols-outlined shrink-0 text-[14px] text-text-muted/70">swap_horiz</span>
    </div>
    <span
      class="truncate text-lg font-bold tracking-tight text-text-main tabular-nums sm:text-xl leading-snug"
      title={(stats.totalRequests ?? 0).toLocaleString()}
    >
      {fmtTokens(stats.totalRequests)}
    </span>
    <span class="truncate text-[10px] text-text-muted">All attempts</span>
  </div>

  <!-- Card 2: Success Rate -->
  <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
    <div class="flex items-center justify-between gap-1">
      <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Success Rate</span>
      <span class="material-symbols-outlined shrink-0 text-[14px] text-emerald-500/80">check_circle</span>
    </div>
    <span
      class="truncate text-lg font-bold tracking-tight tabular-nums sm:text-xl leading-snug {rateColor(stats.successRate)}"
      title={fmtSuccessRate(stats.successRate)}
    >
      {fmtSuccessRate(stats.successRate)}
    </span>
    <span class="truncate text-[10px] text-text-muted" title={fmtSuccessSubtext(stats)}>
      {fmtSuccessSubtext(stats)}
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
      title={(stats.totalPromptTokens ?? 0).toLocaleString()}
    >
      {fmtTokens(stats.totalPromptTokens)}
    </span>
    <span
      class="truncate text-[10px] text-text-muted"
      title={cacheHitRate != null && cachedTokens > 0 ? `${cacheHitRate}% of input tokens served from cache` : 'Prompt tokens sent upstream'}
    >
      {cachedTokens > 0 && cacheHitRate != null ? `Prompt · ${cacheHitRate}% cache hit` : 'Prompt payload'}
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
      {fmtTokens(cachedTokens)}
    </span>
    <span class="truncate text-[10px] text-text-muted" title="Cache hit tokens ÷ input tokens">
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
      title={(stats.totalCompletionTokens ?? 0).toLocaleString()}
    >
      {fmtTokens(stats.totalCompletionTokens)}
    </span>
    <span class="truncate text-[10px] text-text-muted">Generated output</span>
  </div>

  <!-- Card 6: Estimated Cost -->
  <div class="flex min-w-0 flex-col justify-between gap-0.5 rounded-xl border border-border bg-surface px-3 py-2">
    <div class="flex items-center justify-between gap-1">
      <span class="truncate text-[10px] font-semibold uppercase tracking-wide text-text-muted">Est. Cost</span>
      <span class="material-symbols-outlined shrink-0 text-[14px] text-amber-500/80">payments</span>
    </div>
    <span
      class="truncate text-lg font-bold tracking-tight text-warning tabular-nums sm:text-xl leading-snug"
      title={costIn(stats.totalCost ?? 0)}
    >
      ~{costIn(stats.totalCost ?? 0)}
    </span>
    <span class="truncate text-[10px] text-text-muted">Estimated spend</span>
  </div>
</div>
