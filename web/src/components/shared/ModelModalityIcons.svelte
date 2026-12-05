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
      class="inline-flex items-center justify-center rounded p-0.5 {tone('text-amber-500')}"
      title="Reasoning / Thinking"
      aria-label="Reasoning / Thinking"
    >
      <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
        <path d="M12 5a3 3 0 1 0-5.997.125 4 4 0 0 0-2.526 5.77 4 4 0 0 0 .556 6.588A4 4 0 1 0 12 18Z" />
        <path d="M12 5a3 3 0 1 1 5.997.125 4 4 0 0 1 2.526 5.77 4 4 0 0 1-.556 6.588A4 4 0 1 1 12 18Z" />
        <path d="M15 13a4.5 4.5 0 0 1-3-4 4.5 4.5 0 0 1-3 4" />
      </svg>
    </span>
    <span class={dividerClass} aria-hidden="true"></span>
  {/if}

  <!-- Input modalities -->
  <span class="inline-flex items-center gap-1" title="Input: {summaries.input}">
    {#if mod.input.text}
      <span class="inline-flex {tone('text-text-muted')}" title="Input: Text">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <polyline points="4 7 4 4 20 4 20 7" /><line x1="9" x2="15" y1="20" y2="20" /><line x1="12" x2="12" y1="4" y2="20" />
        </svg>
      </span>
    {/if}
    {#if mod.input.doc}
      <span class="inline-flex {tone('text-sky-500')}" title="Input: Document / PDF">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M15 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7Z" /><path d="M14 2v4a2 2 0 0 0 2 2h4" /><path d="M10 9H8" /><path d="M16 13H8" /><path d="M16 17H8" />
        </svg>
      </span>
    {/if}
    {#if mod.input.image}
      <span class="inline-flex {tone('text-blue-500')}" title="Input: Image">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect width="18" height="18" x="3" y="3" rx="2" ry="2" /><circle cx="9" cy="9" r="2" /><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21" />
        </svg>
      </span>
    {/if}
    {#if mod.input.video}
      <span class="inline-flex {tone('text-purple-500')}" title="Input: Video">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="m16 13 5.223 3.482a.5.5 0 0 0 .777-.416V7.87a.5.5 0 0 0-.752-.432L16 10.5" /><rect x="2" y="6" width="14" height="12" rx="2" />
        </svg>
      </span>
    {/if}
    {#if mod.input.audio}
      <span class="inline-flex {tone('text-teal-500')}" title="Input: Audio">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M12 2a3 3 0 0 0-3 3v7a3 3 0 0 0 6 0V5a3 3 0 0 0-3-3Z" /><path d="M19 10v2a7 7 0 0 1-14 0v-2" /><line x1="12" x2="12" y1="19" y2="22" />
        </svg>
      </span>
    {/if}
  </span>

  <!-- Divider between input and output modalities -->
  <span class={dividerClass} aria-hidden="true"></span>

  <!-- Output modalities -->
  <span class="inline-flex items-center gap-1" title="Output: {summaries.output}">
    {#if mod.output.text}
      <span class="inline-flex {tone('text-text-muted')}" title="Output: Text">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <line x1="21" x2="3" y1="6" y2="6" /><line x1="15" x2="3" y1="12" y2="12" /><line x1="17" x2="3" y1="18" y2="18" />
        </svg>
      </span>
    {/if}
    {#if mod.output.image}
      <span class="inline-flex {tone('text-emerald-500')}" title="Output: Image">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect width="18" height="18" x="3" y="3" rx="2" ry="2" /><circle cx="9" cy="9" r="2" /><path d="m21 15-3.086-3.086a2 2 0 0 0-2.828 0L6 21" />
        </svg>
      </span>
    {/if}
    {#if mod.output.video}
      <span class="inline-flex {tone('text-violet-500')}" title="Output: Video">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect width="18" height="18" x="3" y="3" rx="2" /><path d="M7 3v18" /><path d="M3 7.5h4" /><path d="M3 12h18" /><path d="M3 16.5h4" /><path d="M17 3v18" /><path d="M17 7.5h4" /><path d="M17 16.5h4" />
        </svg>
      </span>
    {/if}
    {#if mod.output.audio}
      <span class="inline-flex {tone('text-cyan-500')}" title="Output: Audio">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <polygon points="11 5 6 9 2 9 2 15 6 15 11 19 11 5" /><path d="M15.54 8.46a5 5 0 0 1 0 7.07" /><path d="M19.07 4.93a10 10 0 0 1 0 14.14" />
        </svg>
      </span>
    {/if}
    {#if mod.output.embedding}
      <span class="inline-flex {tone('text-indigo-500')}" title="Output: Embedding">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <rect x="14" y="14" width="4" height="6" rx="2" /><rect x="6" y="4" width="4" height="6" rx="2" /><path d="M6 20h4" /><path d="M14 10h4" /><path d="M6 14h2v6" /><path d="M14 4h2v6" />
        </svg>
      </span>
    {/if}
  </span>

  {#if showExtras && (mod.search || mod.jailbreak)}
    <span class={dividerClass} aria-hidden="true"></span>
    {#if mod.search}
      <span class="inline-flex {tone('text-sky-500')}" title="Web Search" aria-label="Web Search">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <circle cx="12" cy="12" r="10" /><path d="M12 2a14.5 14.5 0 0 0 0 20 14.5 14.5 0 0 0 0-20" /><path d="M2 12h20" />
        </svg>
      </span>
    {/if}
    {#if mod.jailbreak}
      <span class="inline-flex {tone('text-rose-500')}" title="Uncensored / Unrestricted" aria-label="Uncensored">
        <svg class={iconClass} viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
          <path d="M8.5 14.5A2.5 2.5 0 0 0 11 12c0-1.38-.5-2-1-3-1.072-2.143-.224-4.054 2-6 .5 2.5 2 4.9 4 6.5 2 1.6 3 3.5 3 5.5a7 7 0 1 1-14 0c0-1.153.433-2.294 1-3a2.5 2.5 0 0 0 2.5 2.5z" />
        </svg>
      </span>
    {/if}
  {/if}
</span>
