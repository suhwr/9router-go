<script module lang="ts">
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
    vision?: boolean
    reasoning?: boolean
    audioInput?: boolean
    onToggle: (value: string) => void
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
  let capsObj = $derived(
    audioInput
      ? Object.freeze({ vision, reasoning, audioInput: true })
      : vision && reasoning
        ? CAPS_VR
        : vision
          ? CAPS_V
          : reasoning
            ? CAPS_R
            : null,
  )
</script>
<button
  type="button"
  {value}
  onclick={handleClick}
  title={deprecated ? 'Temporarily unavailable — cooling down' : undefined}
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
  <ModelModalityIcons
    modelId={value}
    caps={capsObj}
    size="xs"
    showExtras={false}
    inverted={isAdded}
  />
  {#if deprecated}
    <span
      class="inline-flex size-3.5 items-center justify-center rounded-full text-[10px] font-bold leading-none shrink-0 {isAdded ? 'bg-white/25 text-white' : 'bg-warning/15 text-warning'}"
      title="Temporarily unavailable — cooling down"
      aria-label="Cooling down"
    >!</span>
  {/if}
</button>
