<script lang="ts">
  import { Check } from 'lucide-svelte'
  import ModelModalityIcons from '../shared/ModelModalityIcons.svelte'

  interface Props {
    label: string
    value: string
    isAdded: boolean
    /** Flattened out of the model's caps so the props compare by value: an
     *  object prop is a fresh identity on every picker rebuild and reads as a
     *  change to all ~1000 pills at once. */
    vision?: boolean
    reasoning?: boolean
    /** One handler for the whole list, so a pill is never handed a fresh
     *  closure per render pass. */
    onToggle: (value: string) => void
    /** Flattened boolean for the same reason as caps: the picker marks a
     *  model the gateway saw refuse with a 410, so the operator knows before
     *  putting it in a combo. */
    deprecated?: boolean
  }

  let { label, value, isAdded, vision = false, reasoning = false, onToggle, deprecated = false }: Props = $props()

  function handleClick() {
    onToggle(value)
  }

  // The pill carries a boolean flag, so a cooled-down model reads as
  // temporarily unavailable rather than permanently retired.
  const deprecatedStatusTitle = $derived(deprecated ? 'Temporarily unavailable — cooling down' : '')
  const deprecatedStatusLabel = $derived(deprecated ? 'Cooling down' : '')
</script>

<button
  type="button"
  {value}
  onclick={handleClick}
  class={`px-2 py-1 rounded-xl text-xs font-medium transition-all border hover:cursor-pointer flex items-center gap-1.5 ${
    isAdded
      ? 'bg-brand-500 text-white border-brand-500 hover:bg-brand-600'
      : 'bg-surface border-border text-text-main hover:border-brand-500/50 hover:bg-brand-500/5'
  }`}
>
  {#if isAdded}
    <Check class="w-3 h-3 shrink-0" />
  {/if}
  <span class="truncate">{label}</span>
  <ModelModalityIcons
    modelId={value}
    caps={vision || reasoning ? { vision, reasoning } : null}
    size="xs"
    showExtras={false}
    inverted={isAdded}
  />
  {#if deprecated}
    <span
      class="material-symbols-outlined notranslate text-[13px] leading-none shrink-0 {isAdded ? 'text-white/90' : 'text-warning'}"
      translate="no"
      title={deprecatedStatusTitle}
      aria-label={deprecatedStatusLabel}
    >error</span>
  {/if}
</button>
