<script lang="ts">
  interface Props {
    label: string
    value: string
    isAdded: boolean
    /** Flattened out of the model's caps so the props compare by value: an
     *  object prop is a fresh identity on every picker rebuild and reads as a
     *  change to all ~1000 pills at once. */
    vision?: boolean
    reasoning?: boolean
    audioInput?: boolean
    /** One handler for the whole list, so a pill is never handed a fresh
     *  closure per render pass. */
    onToggle: (value: string) => void
    /** Flattened boolean for the same reason as caps: the picker marks a
     *  model the gateway saw refuse with a 410, so the operator knows before
     *  putting it in a combo. */
    deprecated?: boolean
  }
  let {
    label,
    value,
    isAdded,
    vision = false,
    reasoning = false,
    audioInput = false,
    onToggle,
    deprecated = false,
  }: Props = $props()
  function handleClick() {
    onToggle(value)
  }
  // Dots instead of the full SVG modality icon stack: the picker mounts
  // dozens of pills and re-renders them while typing, and a dozen inline
  // SVGs per pill was the main cost on low-end devices.
  let capsTitle = $derived(
    [vision ? 'Vision' : '', reasoning ? 'Reasoning' : '', audioInput ? 'Audio input' : '']
      .filter(Boolean)
      .join(' · '),
  )
</script>
<button
  type="button"
  {value}
  onclick={handleClick}
  title={deprecated ? 'Temporarily unavailable — cooling down' : capsTitle || undefined}
  class={`px-2 py-1 rounded-xl text-xs font-medium border hover:cursor-pointer flex items-center gap-1.5 max-w-full ${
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
  {#if vision || reasoning || audioInput}
    <span class="inline-flex items-center gap-0.5 shrink-0" title={capsTitle} aria-label={capsTitle}>
      {#if vision}
        <span class="size-1.5 rounded-full {isAdded ? 'bg-white/90' : 'bg-sky-500'}"></span>
      {/if}
      {#if reasoning}
        <span class="size-1.5 rounded-full {isAdded ? 'bg-white/90' : 'bg-amber-500'}"></span>
      {/if}
      {#if audioInput}
        <span class="size-1.5 rounded-full {isAdded ? 'bg-white/90' : 'bg-teal-500'}"></span>
      {/if}
    </span>
  {/if}
  {#if deprecated}
    <span
      class="inline-flex size-3.5 items-center justify-center rounded-full text-[10px] font-bold leading-none shrink-0 {isAdded ? 'bg-white/25 text-white' : 'bg-warning/15 text-warning'}"
      title="Temporarily unavailable — cooling down"
      aria-label="Cooling down"
    >!</span>
  {/if}
</button>
