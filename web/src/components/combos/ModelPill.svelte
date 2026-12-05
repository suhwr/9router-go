<script module lang="ts">
  // Pre-allocated frozen caps objects so ModelModalityIcons never receives a
  // fresh object identity on every render pass.
  const CAPS_VR = Object.freeze({ vision: true, reasoning: true })
  const CAPS_V = Object.freeze({ vision: true, reasoning: false })
  const CAPS_R = Object.freeze({ vision: false, reasoning: true })
</script>

<script lang="ts">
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

  const capsObj = $derived(
    vision && reasoning ? CAPS_VR : vision ? CAPS_V : reasoning ? CAPS_R : null
  )
</script>

<button
  type="button"
  {value}
  onclick={handleClick}
  class={`px-2 py-1 rounded-xl text-xs font-medium transition-colors border hover:cursor-pointer flex items-center gap-1.5 max-w-full ${
    isAdded
      ? 'bg-brand-500 text-white border-brand-500 hover:bg-brand-600'
      : 'bg-surface border-border text-text-main hover:border-brand-500/50 hover:bg-brand-500/5'
  }`}
>
  {#if isAdded}
    <svg class="w-3 h-3 shrink-0" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
      <polyline points="20 6 9 17 4 12" />
    </svg>
  {/if}
  <span class="truncate">{label}</span>
  <ModelModalityIcons
    modelId={value}
    caps={capsObj}
    size="xs"
    showExtras={false}
    inverted={isAdded}
  />
  {#if deprecated}
    <span
      class="material-symbols-outlined notranslate text-[13px] leading-none shrink-0 {isAdded ? 'text-white/90' : 'text-warning'}"
      translate="no"
      title="Temporarily unavailable — cooling down"
      aria-label="Cooling down"
    >error</span>
  {/if}
</button>
