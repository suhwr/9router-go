<script lang="ts">
  import {
    AlignLeft,
    Binary,
    Brain,
    FileText,
    Film,
    Flame,
    Globe,
    Image,
    Mic,
    Type,
    Video,
    Volume2,
  } from 'lucide-svelte'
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
  let iconClass = $derived(size === 'xs' ? 'size-3 shrink-0' : 'size-3.5 shrink-0')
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

  let inputSummary = $derived.by(() => {
    const list: string[] = []
    if (mod.input.text) list.push('Text')
    if (mod.input.doc) list.push('Document')
    if (mod.input.image) list.push('Image')
    if (mod.input.video) list.push('Video')
    if (mod.input.audio) list.push('Audio')
    return list.join(', ')
  })

  let outputSummary = $derived.by(() => {
    const list: string[] = []
    if (mod.output.text) list.push('Text')
    if (mod.output.image) list.push('Image')
    if (mod.output.video) list.push('Video')
    if (mod.output.audio) list.push('Audio')
    if (mod.output.embedding) list.push('Embedding')
    return list.join(', ')
  })
</script>

<span
  class="inline-flex items-center gap-1 {inverted ? 'text-white/90' : 'text-text-muted'}"
  aria-label="Input: {inputSummary || 'None'} | Output: {outputSummary || 'None'}"
>
  {#if mod.reasoning}
    <span
      class="inline-flex items-center justify-center rounded p-0.5 {tone('text-amber-500')}"
      title="Reasoning / Thinking"
      aria-label="Reasoning / Thinking"
    >
      <Brain class={iconClass} />
    </span>
    <span class={dividerClass} aria-hidden="true"></span>
  {/if}

  <!-- Input modalities -->
  <span class="inline-flex items-center gap-1" title="Input: {inputSummary}">
    {#if mod.input.text}
      <span class="inline-flex {tone('text-text-muted')}" title="Input: Text">
        <Type class={iconClass} />
      </span>
    {/if}
    {#if mod.input.doc}
      <span class="inline-flex {tone('text-sky-500')}" title="Input: Document / PDF">
        <FileText class={iconClass} />
      </span>
    {/if}
    {#if mod.input.image}
      <span class="inline-flex {tone('text-blue-500')}" title="Input: Image">
        <Image class={iconClass} />
      </span>
    {/if}
    {#if mod.input.video}
      <span class="inline-flex {tone('text-purple-500')}" title="Input: Video">
        <Video class={iconClass} />
      </span>
    {/if}
    {#if mod.input.audio}
      <span class="inline-flex {tone('text-teal-500')}" title="Input: Audio">
        <Mic class={iconClass} />
      </span>
    {/if}
  </span>

  <!-- Divider between input and output modalities -->
  <span class={dividerClass} aria-hidden="true"></span>

  <!-- Output modalities -->
  <span class="inline-flex items-center gap-1" title="Output: {outputSummary}">
    {#if mod.output.text}
      <span class="inline-flex {tone('text-text-muted')}" title="Output: Text">
        <AlignLeft class={iconClass} />
      </span>
    {/if}
    {#if mod.output.image}
      <span class="inline-flex {tone('text-emerald-500')}" title="Output: Image">
        <Image class={iconClass} />
      </span>
    {/if}
    {#if mod.output.video}
      <span class="inline-flex {tone('text-violet-500')}" title="Output: Video">
        <Film class={iconClass} />
      </span>
    {/if}
    {#if mod.output.audio}
      <span class="inline-flex {tone('text-cyan-500')}" title="Output: Audio">
        <Volume2 class={iconClass} />
      </span>
    {/if}
    {#if mod.output.embedding}
      <span class="inline-flex {tone('text-indigo-500')}" title="Output: Embedding">
        <Binary class={iconClass} />
      </span>
    {/if}
  </span>

  {#if showExtras && (mod.search || mod.jailbreak)}
    <span class={dividerClass} aria-hidden="true"></span>
    {#if mod.search}
      <span class="inline-flex {tone('text-sky-500')}" title="Web Search" aria-label="Web Search">
        <Globe class={iconClass} />
      </span>
    {/if}
    {#if mod.jailbreak}
      <span class="inline-flex {tone('text-rose-500')}" title="Uncensored / Unrestricted" aria-label="Uncensored">
        <Flame class={iconClass} />
      </span>
    {/if}
  {/if}
</span>
