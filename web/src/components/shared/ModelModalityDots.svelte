<script lang="ts">
  import type { ModelCaps } from '../../api/client'
  import { getModelModalities } from '../../lib/modelModalities'
  interface Props {
    modelId: string
    model?: unknown
    caps?: Partial<ModelCaps> | null
    showExtras?: boolean
    inverted?: boolean
  }
  let {
    modelId,
    model = undefined,
    caps = null,
    showExtras = false,
    inverted = false,
  }: Props = $props()
  let mod = $derived(getModelModalities(modelId, model, caps))
  let label = $derived.by(() => {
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
    const extras: string[] = []
    if (showExtras && mod.reasoning) extras.push('Reasoning')
    if (showExtras && mod.search) extras.push('Web Search')
    if (showExtras && mod.jailbreak) extras.push('Uncensored')
    const parts = [`Input: ${inp.join(', ') || 'None'}`, `Output: ${out.join(', ') || 'None'}`]
    if (extras.length) parts.push(extras.join(', '))
    return parts.join(' | ')
  })
  const dot = $derived(inverted ? 'bg-white/90' : '')
</script>
<span
  class="inline-flex items-center gap-0.5 shrink-0"
  title={label}
  aria-label={label}
>
  {#if mod.reasoning}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-amber-500'}"></span>
  {/if}
  {#if mod.input.image}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-blue-500'}"></span>
  {/if}
  {#if mod.input.doc}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-sky-500'}"></span>
  {/if}
  {#if mod.input.video}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-purple-500'}"></span>
  {/if}
  {#if mod.input.audio}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-teal-500'}"></span>
  {/if}
  {#if mod.output.image}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-emerald-500'}"></span>
  {/if}
  {#if mod.output.video}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-violet-500'}"></span>
  {/if}
  {#if mod.output.audio}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-cyan-500'}"></span>
  {/if}
  {#if mod.output.embedding}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-indigo-500'}"></span>
  {/if}
  {#if showExtras && mod.search}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-sky-400'}"></span>
  {/if}
  {#if showExtras && mod.jailbreak}
    <span class="size-1.5 rounded-full shrink-0 {dot || 'bg-rose-500'}"></span>
  {/if}
</span>
