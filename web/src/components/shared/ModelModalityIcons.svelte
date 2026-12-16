<script lang="ts">
  import type { ModelCaps } from '../../api/client'
  import { getModelModalities } from '../../lib/modelModalities'
  interface Props {
    modelId: string
    model?: unknown
    caps?: Partial<ModelCaps> | null
    size?: 'xs' | 'sm'
    showExtras?: boolean
    inverted?: boolean
  }
  let {
    modelId,
    model = undefined,
    caps = null,
    size = 'sm',
    showExtras = true,
    inverted = false,
  }: Props = $props()
  let mod = $derived(getModelModalities(modelId, model, caps))
  let iconSize = $derived(size === 'xs' ? 'size-3' : 'size-3.5')
  let dividerClass = $derived(
    inverted
      ? size === 'xs'
        ? 'mx-0.5 h-2.5 w-px shrink-0 bg-white/35'
        : 'mx-1 h-3 w-px shrink-0 bg-white/35'
      : size === 'xs'
        ? 'mx-0.5 h-2.5 w-px shrink-0 bg-border'
        : 'mx-1 h-3 w-px shrink-0 bg-border',
  )
  function tone(color: string): string {
    return inverted ? 'text-white/90' : color
  }
  let summaries = $derived.by(() => {
    const inp: string[] = []
    if (mod.input.text) inp.push('Text')
    if (mod.input.doc) inp.push('Document')
    if (mod.input.image) inp.push('Image')
    if (mod.input.video) inp.push('Video')
    if (mod.input.audio) inp.push('Audio')
    const out: string[] = []
    if (mod.output.text) out.push('Text')
    if (mod.output.image) out.push('Image')
    if (mod.output.video) out.push('Video')
    if (mod.output.audio) out.push('Audio')
    if (mod.output.embedding) out.push('Embedding')
    return {
      input: inp.join(', '),
      output: out.join(', '),
    }
  })
</script>
<span
  class="inline-flex items-center gap-1 {inverted ? 'text-white/90' : 'text-text-muted'}"
  aria-label="Input: {summaries.input || 'None'} | Output: {summaries.output || 'None'}"
>
  {#if mod.reasoning}
    <span
      class="mod-icon mod-icon-reasoning {iconSize} {tone('text-amber-500')}"
      title="Reasoning / Thinking"
      aria-label="Reasoning / Thinking"
      role="img"
    ></span>
    <span class={dividerClass} aria-hidden="true"></span>
  {/if}
  <!-- Input modalities -->
  <span class="inline-flex items-center gap-1" title="Input: {summaries.input}">
    {#if mod.input.text}
      <span class="mod-icon mod-icon-text {iconSize} {tone('text-text-muted')}" title="Input: Text" role="img" aria-label="Input: Text"></span>
    {/if}
    {#if mod.input.doc}
      <span class="mod-icon mod-icon-doc {iconSize} {tone('text-sky-500')}" title="Input: Document / PDF" role="img" aria-label="Input: Document / PDF"></span>
    {/if}
    {#if mod.input.image}
      <span class="mod-icon mod-icon-image {iconSize} {tone('text-blue-500')}" title="Input: Image" role="img" aria-label="Input: Image"></span>
    {/if}
    {#if mod.input.video}
      <span class="mod-icon mod-icon-video-in {iconSize} {tone('text-purple-500')}" title="Input: Video" role="img" aria-label="Input: Video"></span>
    {/if}
    {#if mod.input.audio}
      <span class="mod-icon mod-icon-audio-in {iconSize} {tone('text-teal-500')}" title="Input: Audio" role="img" aria-label="Input: Audio"></span>
    {/if}
  </span>
  <!-- Divider between input and output modalities -->
  <span class={dividerClass} aria-hidden="true"></span>
  <!-- Output modalities -->
  <span class="inline-flex items-center gap-1" title="Output: {summaries.output}">
    {#if mod.output.text}
      <span class="mod-icon mod-icon-text-out {iconSize} {tone('text-text-muted')}" title="Output: Text" role="img" aria-label="Output: Text"></span>
    {/if}
    {#if mod.output.image}
      <span class="mod-icon mod-icon-image-out {iconSize} {tone('text-emerald-500')}" title="Output: Image" role="img" aria-label="Output: Image"></span>
    {/if}
    {#if mod.output.video}
      <span class="mod-icon mod-icon-video-out {iconSize} {tone('text-violet-500')}" title="Output: Video" role="img" aria-label="Output: Video"></span>
    {/if}
    {#if mod.output.audio}
      <span class="mod-icon mod-icon-audio-out {iconSize} {tone('text-cyan-500')}" title="Output: Audio" role="img" aria-label="Output: Audio"></span>
    {/if}
    {#if mod.output.embedding}
      <span class="mod-icon mod-icon-embedding {iconSize} {tone('text-indigo-500')}" title="Output: Embedding" role="img" aria-label="Output: Embedding"></span>
    {/if}
  </span>
  {#if showExtras && (mod.search || mod.jailbreak)}
    <span class={dividerClass} aria-hidden="true"></span>
    {#if mod.search}
      <span class="mod-icon mod-icon-search {iconSize} {tone('text-sky-500')}" title="Web Search" aria-label="Web Search" role="img"></span>
    {/if}
    {#if mod.jailbreak}
      <span class="mod-icon mod-icon-jailbreak {iconSize} {tone('text-rose-500')}" title="Uncensored / Unrestricted" aria-label="Uncensored" role="img"></span>
    {/if}
  {/if}
</span>
