<script lang="ts">
  import { Search } from 'lucide-svelte'
  import type { Combo } from '../../api/client'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import MediaComboCard from './MediaComboCard.svelte'
  import {
    MEDIA_COMBO_KINDS,
    MEDIA_COMBO_KIND_META,
    matchesMediaCombo,
    mediaComboEntries,
    type MediaComboKind,
  } from '../../lib/mediaCombos'

  interface Props {
    combos?: Combo[]
    onRefresh: () => void
  }

  let { combos = [], onRefresh }: Props = $props()
  let query = $state('')
  let activeKind = $state<'all' | MediaComboKind>('all')

  let entries = $derived(mediaComboEntries(combos))
  let counts = $derived.by(() => {
    const byKind: Record<string, number> = {}
    for (const entry of entries) byKind[entry.kind] = (byKind[entry.kind] || 0) + 1
    return byKind
  })
  let filtered = $derived(
    entries.filter(
      (entry) => (activeKind === 'all' || entry.kind === activeKind) && matchesMediaCombo(entry, query),
    ),
  )
  let sections = $derived.by(() =>
    MEDIA_COMBO_KINDS.filter((kind) => activeKind === 'all' || kind === activeKind)
      .map((kind) => ({
        kind,
        meta: MEDIA_COMBO_KIND_META[kind],
        entries: filtered.filter((entry) => entry.kind === kind),
      }))
      .filter((section) => section.entries.length > 0),
  )
  let totalCount = $derived(entries.length)
  let visibleCount = $derived(filtered.length)

  const kindFilters: Array<{ value: 'all' | MediaComboKind; label: string }> = [
    { value: 'all', label: 'All' },
    ...MEDIA_COMBO_KINDS.map((kind) => ({ value: kind, label: MEDIA_COMBO_KIND_META[kind].singular })),
  ]
</script>

<div class="flex flex-col gap-5 animate-fade-in">
  <Card padding="sm" class="flex flex-col gap-4">
    <div class="flex flex-wrap items-start justify-between gap-3">
      <div class="min-w-0">
        <div class="flex items-center gap-2">
          <span class="material-symbols-outlined text-[20px] text-brand-500" aria-hidden="true">alt_route</span>
          <h2 class="text-base font-semibold text-text-main">Media Combos</h2>
          <Badge variant="default" size="sm">{totalCount}</Badge>
        </div>
        <p class="mt-1 text-xs text-text-muted">
          Ordered fallback chains for media endpoints. Each combo is used by its media kind only.
        </p>
      </div>
      <Button variant="secondary" size="sm" icon="refresh" onclick={onRefresh}>
        Refresh
      </Button>
    </div>

    <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
      <div class="flex flex-wrap items-center gap-1.5" role="group" aria-label="Filter media combo kind">
        {#each kindFilters as filter (filter.value)}
          {@const count = filter.value === 'all' ? totalCount : counts[filter.value] || 0}
          <button
            type="button"
            aria-pressed={activeKind === filter.value}
            onclick={() => (activeKind = filter.value)}
            class="inline-flex h-8 items-center gap-1.5 rounded-full border px-3 text-xs font-medium transition-colors cursor-pointer {activeKind === filter.value
              ? 'border-brand-500/40 bg-brand-500/10 text-brand-600 dark:text-brand-400'
              : 'border-border bg-surface text-text-muted hover:border-brand-500/30 hover:text-text-main'}"
          >
            <span>{filter.label}</span>
            <span class="text-[10px] tabular-nums opacity-75">{count}</span>
          </button>
        {/each}
      </div>
      <div class="relative w-full sm:w-64 shrink-0">
        <Search class="pointer-events-none absolute left-3 top-1/2 size-3.5 -translate-y-1/2 text-text-muted" />
        <input
          type="search"
          bind:value={query}
          placeholder="Search combos or models…"
          aria-label="Search media combos"
          class="h-9 w-full rounded-lg border border-border bg-surface pl-8 pr-3 text-xs text-text-main placeholder:text-text-muted focus:border-brand-500/50 focus:outline-none focus:ring-2 focus:ring-brand-500/20"
        />
      </div>
    </div>
  </Card>

  {#if totalCount === 0}
    <Card class="flex flex-col items-center justify-center gap-2 py-12 text-center">
      <span class="material-symbols-outlined text-4xl text-text-muted/50" aria-hidden="true">alt_route</span>
      <p class="text-sm font-semibold text-text-main">No media combos configured</p>
      <p class="max-w-md text-xs text-text-muted">
        Media combos appear here once created with a media kind such as STT, TTS, image, embedding, video, or System One.
      </p>
    </Card>
  {:else if visibleCount === 0}
    <Card class="flex flex-col items-center justify-center gap-2 py-10 text-center">
      <span class="material-symbols-outlined text-3xl text-text-muted/50" aria-hidden="true">search_off</span>
      <p class="text-sm font-semibold text-text-main">No matching combos</p>
      <p class="text-xs text-text-muted">Try clearing the search or choosing another media kind.</p>
    </Card>
  {:else}
    {#each sections as section (section.kind)}
      <section class="flex flex-col gap-2.5" aria-labelledby={`media-combo-kind-${section.kind}`}>
        <div class="flex items-start gap-2.5">
          <div class="flex size-8 shrink-0 items-center justify-center rounded-lg bg-surface-2 text-text-muted">
            <span class="material-symbols-outlined text-[18px]" aria-hidden="true">{section.meta.icon}</span>
          </div>
          <div class="min-w-0 flex-1">
            <div class="flex items-center gap-2">
              <h3 id={`media-combo-kind-${section.kind}`} class="text-sm font-semibold text-text-main">
                {section.meta.label}
              </h3>
              <Badge variant="default" size="sm">{section.entries.length}</Badge>
            </div>
            <p class="mt-0.5 text-xs text-text-muted">{section.meta.description}</p>
          </div>
        </div>
        <div class="grid grid-cols-1 gap-2.5 md:grid-cols-2 xl:grid-cols-3">
          {#each section.entries as entry (entry.combo.id)}
            <MediaComboCard combo={entry.combo} meta={section.meta} />
          {/each}
        </div>
      </section>
    {/each}
  {/if}
</div>
