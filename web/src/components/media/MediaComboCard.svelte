<script lang="ts">
  import type { Combo } from '../../api/client'
  import Badge from '../../lib/ui/Badge.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import { getComboModels } from '../combos/types'
  import type { MediaComboKindMeta } from '../../lib/mediaCombos'

  interface Props {
    combo: Combo
    meta: MediaComboKindMeta
  }

  let { combo, meta }: Props = $props()
  let models = $derived(getComboModels(combo))
</script>

<Card padding="sm" class="flex h-full min-w-0 flex-col gap-3">
  <div class="flex min-w-0 items-start justify-between gap-2">
    <div class="flex min-w-0 items-center gap-2.5">
      <div class="flex size-9 shrink-0 items-center justify-center rounded-lg bg-brand-500/10 text-brand-500">
        <span class="material-symbols-outlined text-[19px]" aria-hidden="true">{meta.icon}</span>
      </div>
      <div class="min-w-0">
        <h3 class="truncate font-mono text-sm font-semibold text-text-main" title={combo.name}>{combo.name}</h3>
        <p class="mt-0.5 text-[11px] text-text-muted">{models.length} model{models.length === 1 ? '' : 's'}</p>
      </div>
    </div>
    <Badge variant="primary" size="sm" class="shrink-0">{meta.singular}</Badge>
  </div>

  {#if models.length === 0}
    <p class="rounded-lg border border-dashed border-border px-3 py-2 text-xs italic text-text-muted">
      No models configured yet.
    </p>
  {:else}
    <ol class="flex min-w-0 flex-col gap-1.5" aria-label={`${combo.name} models in priority order`}>
      {#each models as model, idx (model)}
        <li class="flex min-w-0 items-center gap-2 rounded-lg border border-border/70 bg-surface-2/60 px-2 py-1.5">
          <span class="inline-flex size-5 shrink-0 items-center justify-center rounded-full border border-border/60 bg-surface text-[10px] font-semibold tabular-nums text-text-muted">
            {idx + 1}
          </span>
          <code class="min-w-0 flex-1 truncate font-mono text-xs text-text-main" title={model}>{model}</code>
        </li>
      {/each}
    </ol>
  {/if}
</Card>
