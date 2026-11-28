<script lang="ts">
  import {
    Brain,
    Check,
    ChevronDown,
    Copy,
    Cpu,
    Key,
    Layers,
    RotateCcw,
    Search,
    Send,
    SlidersHorizontal,
    Square,
    Trash2,
    X,
  } from 'lucide-svelte'
  import { api, type APIKey, type Combo } from '../api/client'
  import { copyToClipboard } from '../lib/clipboard'
  import ProviderArtwork from './providers/ProviderArtwork.svelte'
  import ModelModalityIcons from './shared/ModelModalityIcons.svelte'

  /**
   * The Playground: a conversation with any model or combo the gateway routes,
   * from the dashboard session, through the engine's own dispatch.
   *
   * Nothing is persisted to localStorage or sessionStorage: reloading starts
   * a fresh conversation, and the only server write is the usage row attributed
   * to the selected API key (or global scope when none is chosen).
   */

  interface Props {
    classes?: string
  }

  interface Turn {
    id: number
    role: 'user' | 'assistant'
    content: string
    reasoning?: string
    pending?: boolean
    note?: string
    ms?: number
    model?: string
    tokens?: number | null
    finish?: string
  }

  interface ContentBlock {
    kind: 'text' | 'code'
    lang?: string
    value: string
  }

  let { classes = '' }: Props = $props()

  let modelId = $state('')
  let keyId = $state('')
  let systemPrompt = $state('')
  let temperature = $state('')
  let maxTokens = $state('')
  let showParams = $state(false)

  let prompt = $state('')
  let turns = $state<Turn[]>([])
  let nextTurnId = 1
  let streaming = $state(false)
  let error = $state('')
  let controller: AbortController | null = null
  let logEl: HTMLDivElement | null = $state(null)
  let composerEl: HTMLTextAreaElement | null = $state(null)

  let keys = $state<APIKey[]>([])
  let combos = $state<Combo[]>([])
  let catalog = $state<string[]>([])
  let catalogLoaded = $state(false)

  // Searchable model dropdown state
  let modelMenuOpen = $state(false)
  let modelPickerWrap: HTMLDivElement | null = $state(null)

  // Copy feedback state
  let copiedKey = $state<string | null>(null)

  const STARTER_PROMPTS = [
    {
      title: 'Explain concurrency',
      body: 'Summarize how goroutines and channels coordinate safely in Go in 4 bullet points.',
    },
    {
      title: 'Debug a SQL query',
      body: 'What are the top 3 causes of slow SQLite queries on large time-series tables and how do I fix them?',
    },
    {
      title: 'Structured JSON output',
      body: 'Return a compact JSON object listing 3 HTTP status codes for rate limiting and gateway errors with brief descriptions.',
    },
  ]

  $effect(() => {
    if (keys.length > 0) return
    api.getApiKeys().then(
      (list) => (keys = Array.isArray(list) ? list : []),
      () => (keys = []),
    )
  })

  $effect(() => {
    if (catalogLoaded) return
    catalogLoaded = true
    api.getJailbreakModelCatalog().then(
      (res) => (catalog = Array.isArray(res.models) ? res.models : []),
      () => (catalog = []),
    )
    api.getCombos().then(
      (list) => (combos = Array.isArray(list) ? list.filter((c) => !c.kind || c.kind === 'llm') : []),
      () => (combos = []),
    )
  })

  // Close model picker on outside click or Escape
  $effect(() => {
    if (!modelMenuOpen) return
    function onDocClick(e: MouseEvent) {
      const target = e.target as Node | null
      if (modelPickerWrap && target && !modelPickerWrap.contains(target)) {
        modelMenuOpen = false
      }
    }
    function onKey(e: KeyboardEvent) {
      if (e.key === 'Escape') modelMenuOpen = false
    }
    document.addEventListener('click', onDocClick)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('click', onDocClick)
      document.removeEventListener('keydown', onKey)
    }
  })

  // Auto-scroll conversation log as chunks stream
  $effect(() => {
    void turns.length
    void turns[turns.length - 1]?.content
    void turns[turns.length - 1]?.reasoning
    const el = logEl
    if (el) el.scrollTop = el.scrollHeight
  })

  let filteredCombos = $derived.by(() => {
    const q = modelId.trim().toLowerCase()
    const list = combos.map((c) => c.name).filter(Boolean)
    if (!q) return list.slice(0, 12)
    return list.filter((name) => name.toLowerCase().includes(q)).slice(0, 12)
  })

  let filteredModels = $derived.by(() => {
    const q = modelId.trim().toLowerCase()
    const comboSet = new Set(combos.map((c) => c.name))
    const pureModels = catalog.filter((m) => !comboSet.has(m))
    if (!q) return pureModels.slice(0, 60)
    return pureModels.filter((m) => m.toLowerCase().includes(q)).slice(0, 60)
  })

  let hasCustomParams = $derived(
    Boolean(systemPrompt.trim() || temperature.trim() || maxTokens.trim()),
  )

  function providerOfModel(id?: string): string {
    if (!id) return ''
    const idx = id.indexOf('/')
    return idx > 0 ? id.slice(0, idx) : ''
  }

  function parseContentBlocks(raw: string): ContentBlock[] {
    if (!raw || !raw.includes('```')) {
      return raw ? [{ kind: 'text', value: raw }] : []
    }
    const blocks: ContentBlock[] = []
    const regex = /```([a-zA-Z0-9_+-]*)\n?([\s\S]*?)```/g
    let lastIndex = 0
    let match: RegExpExecArray | null
    while ((match = regex.exec(raw)) !== null) {
      if (match.index > lastIndex) {
        const textPart = raw.slice(lastIndex, match.index)
        if (textPart) blocks.push({ kind: 'text', value: textPart })
      }
      blocks.push({
        kind: 'code',
        lang: match[1] || 'code',
        value: match[2].replace(/\n$/, ''),
      })
      lastIndex = regex.lastIndex
    }
    if (lastIndex < raw.length) {
      const tail = raw.slice(lastIndex)
      if (tail) blocks.push({ kind: 'text', value: tail })
    }
    return blocks
  }

  function handleCopy(text: string, key: string): void {
    copyToClipboard(text)
    copiedKey = key
    setTimeout(() => {
      if (copiedKey === key) copiedKey = null
    }, 1800)
  }

  function message(e: unknown): string {
    return e instanceof Error ? e.message : String(e)
  }

  function stop(): void {
    controller?.abort()
    controller = null
  }

  function reset(): void {
    if (streaming) stop()
    turns = []
    error = ''
  }

  function autoResizeComposer(): void {
    if (!composerEl) return
    composerEl.style.height = 'auto'
    composerEl.style.height = `${Math.min(composerEl.scrollHeight, 180)}px`
  }

  async function runCompletion(
    historyMessages: { role: string; content: string }[],
    userText: string,
  ): Promise<void> {
    error = ''
    const userTurn: Turn = { id: nextTurnId++, role: 'user', content: userText }
    const replyTurn: Turn = {
      id: nextTurnId++,
      role: 'assistant',
      content: '',
      pending: true,
      model: modelId.trim(),
    }
    turns = [...turns, userTurn, replyTurn]
    streaming = true
    const started = performance.now()

    const ac = new AbortController()
    controller = ac

    const wireMessages: { role: string; content: string }[] = []
    if (systemPrompt.trim()) {
      wireMessages.push({ role: 'system', content: systemPrompt.trim() })
    }
    wireMessages.push(...historyMessages, { role: 'user', content: userText })

    const parsedTemp = temperature.trim() !== '' ? Number(temperature.trim()) : NaN
    const parsedMaxTok = maxTokens.trim() !== '' ? Number(maxTokens.trim()) : NaN

    try {
      const result = await api.playgroundChatStream(
        {
          model: modelId.trim(),
          messages: wireMessages,
          ...(keyId ? { keyId } : {}),
          ...(Number.isFinite(parsedTemp) ? { temperature: parsedTemp } : {}),
          ...(Number.isFinite(parsedMaxTok) && parsedMaxTok > 0
            ? { maxTokens: Math.floor(parsedMaxTok) }
            : {}),
        },
        {
          signal: ac.signal,
          onDelta: (kind, chunk) => {
            const last = turns[turns.length - 1]
            if (!last || !last.pending) return
            if (kind === 'content') last.content += chunk
            else last.reasoning = (last.reasoning || '') + chunk
          },
        },
      )
      const last = turns[turns.length - 1]
      if (last) {
        last.pending = false
        last.model = result.model || modelId.trim()
        last.tokens = result.tokens
        last.finish = result.finish || (ac.signal.aborted ? 'stopped' : '')
        last.ms = Math.round((performance.now() - started) / 100) / 10
        if (ac.signal.aborted) last.note = 'Stopped'
        if (!result.text && !result.reasoning && !last.note) {
          last.note = 'The model returned no text.'
        }
      }
    } catch (e) {
      const last = turns[turns.length - 1]
      if (ac.signal.aborted) {
        if (last) {
          last.pending = false
          last.finish = 'stopped'
          last.note = 'Stopped'
          last.ms = Math.round((performance.now() - started) / 100) / 10
        }
      } else {
        error = message(e)
        if (last) {
          last.pending = false
          last.note = message(e)
        }
      }
    } finally {
      if (controller === ac) controller = null
      streaming = false
    }
  }

  async function send(): Promise<void> {
    const text = prompt.trim()
    if (!text || !modelId.trim() || streaming) return

    const history = turns
      .filter((t) => t.content.trim())
      .map((t) => ({ role: t.role, content: t.content }))

    prompt = ''
    if (composerEl) composerEl.style.height = 'auto'
    await runCompletion(history, text)
  }

  async function regenerateLast(): Promise<void> {
    if (streaming || turns.length < 2 || !modelId.trim()) return
    // Find the last user turn and replay from there
    let lastUserIdx = -1
    for (let i = turns.length - 1; i >= 0; i--) {
      if (turns[i].role === 'user') {
        lastUserIdx = i
        break
      }
    }
    if (lastUserIdx < 0) return
    const userText = turns[lastUserIdx].content
    const prior = turns.slice(0, lastUserIdx)
    const history = prior
      .filter((t) => t.content.trim())
      .map((t) => ({ role: t.role, content: t.content }))
    turns = prior
    await runCompletion(history, userText)
  }

  function applyStarter(body: string): void {
    prompt = body
    requestAnimationFrame(() => {
      autoResizeComposer()
      composerEl?.focus()
    })
  }

  function selectModel(value: string): void {
    modelId = value
    modelMenuOpen = false
  }

  function onKeydown(e: KeyboardEvent): void {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault()
      void send()
    }
  }
</script>

<div
  class="flex flex-col overflow-hidden rounded-2xl border border-border bg-surface shadow-[var(--shadow-soft)] h-[calc(100vh-11rem)] min-h-[540px] max-h-[900px] {classes}"
>
  <!-- Top Workspace Toolbar -->
  <div class="shrink-0 border-b border-border bg-surface-2/60 px-3.5 py-2.5 sm:px-4">
    <div class="flex flex-wrap items-center gap-2.5">
      <!-- Searchable Model / Combo Selector -->
      <div bind:this={modelPickerWrap} class="relative min-w-[220px] flex-1 max-w-md">
        <div
          class="flex items-center gap-2 rounded-xl border border-border bg-surface px-2.5 py-1.5 transition-colors focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-500/15"
        >
          {#if modelId.trim() && providerOfModel(modelId)}
            <ProviderArtwork
              id={providerOfModel(modelId)}
              alt={providerOfModel(modelId)}
              class="size-4 shrink-0 rounded object-contain"
            />
          {:else}
            <Search class="size-3.5 shrink-0 text-text-muted" />
          {/if}
          <input
            type="text"
            bind:value={modelId}
            onfocus={() => (modelMenuOpen = true)}
            oninput={() => (modelMenuOpen = true)}
            placeholder="Select or type model (e.g. deepseek/deepseek-chat)"
            aria-label="Model to chat with"
            autocomplete="off"
            class="min-w-0 flex-1 bg-transparent font-mono text-xs text-text-main placeholder:font-sans placeholder:text-text-subtle focus:outline-none"
          />
          {#if modelId.trim()}
            <span class="hidden sm:inline-flex shrink-0 items-center">
              <ModelModalityIcons modelId={modelId.trim()} size="xs" showExtras={false} />
            </span>
            <button
              type="button"
              onclick={() => {
                modelId = ''
                modelMenuOpen = true
              }}
              class="rounded p-0.5 text-text-muted hover:bg-surface-2 hover:text-text-main cursor-pointer"
              title="Clear model"
              aria-label="Clear model"
            >
              <X class="size-3.5" />
            </button>
          {/if}
          <button
            type="button"
            onclick={() => (modelMenuOpen = !modelMenuOpen)}
            class="rounded p-0.5 text-text-muted hover:bg-surface-2 hover:text-text-main cursor-pointer"
            aria-label="Toggle model list"
          >
            <ChevronDown class="size-3.5 transition-transform {modelMenuOpen ? 'rotate-180' : ''}" />
          </button>
        </div>

        {#if modelMenuOpen && (filteredCombos.length > 0 || filteredModels.length > 0)}
          <div
            class="absolute left-0 right-0 top-full z-40 mt-1.5 max-h-72 overflow-y-auto rounded-xl border border-border bg-surface p-1.5 shadow-[var(--shadow-elev)]"
          >
            {#if filteredCombos.length > 0}
              <div class="px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-text-muted">
                Combos
              </div>
              {#each filteredCombos as comboName (comboName)}
                <button
                  type="button"
                  onclick={() => selectModel(comboName)}
                  class="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-surface-2 cursor-pointer {modelId === comboName
                    ? 'bg-brand-500/10 text-brand-500 font-semibold'
                    : 'text-text-main'}"
                >
                  <span class="flex min-w-0 items-center gap-2">
                    <Layers class="size-3.5 shrink-0 text-brand-500" />
                    <span class="truncate font-mono">{comboName}</span>
                  </span>
                  <span class="shrink-0 text-[10px] text-text-muted">combo</span>
                </button>
              {/each}
            {/if}

            {#if filteredModels.length > 0}
              <div class="mt-1 px-2 py-1 text-[10px] font-semibold uppercase tracking-wider text-text-muted">
                Models ({filteredModels.length})
              </div>
              {#each filteredModels as m (m)}
                {@const prov = providerOfModel(m)}
                <button
                  type="button"
                  onclick={() => selectModel(m)}
                  class="flex w-full items-center justify-between gap-2 rounded-lg px-2.5 py-1.5 text-left text-xs transition-colors hover:bg-surface-2 cursor-pointer {modelId === m
                    ? 'bg-brand-500/10 text-brand-500 font-semibold'
                    : 'text-text-main'}"
                >
                  <span class="flex min-w-0 items-center gap-2">
                    {#if prov}
                      <ProviderArtwork id={prov} alt={prov} class="size-3.5 shrink-0 rounded object-contain" />
                    {:else}
                      <Cpu class="size-3.5 shrink-0 text-text-muted" />
                    {/if}
                    <span class="truncate font-mono">{m}</span>
                  </span>
                  <span class="shrink-0">
                    <ModelModalityIcons modelId={m} size="xs" showExtras={false} />
                  </span>
                </button>
              {/each}
            {/if}
          </div>
        {/if}
      </div>

      <!-- API Key Scope Selector -->
      <div class="flex items-center gap-1.5 rounded-xl border border-border bg-surface px-2.5 py-1.5">
        <Key class="size-3.5 shrink-0 text-text-muted" />
        <select
          bind:value={keyId}
          aria-label="API key to bill the turn to"
          class="max-w-[175px] bg-transparent text-xs text-text-main focus:outline-none cursor-pointer"
        >
          <option value="">Global scope (no key)</option>
          {#each keys as k (k.id)}
            <option value={k.id}>{k.name || k.keyDisplay || k.id}</option>
          {/each}
        </select>
      </div>

      <!-- Right Controls: Parameters & Reset -->
      <div class="ml-auto flex items-center gap-1.5">
        <button
          type="button"
          onclick={() => (showParams = !showParams)}
          class="relative inline-flex items-center gap-1.5 rounded-xl border px-2.5 py-1.5 text-xs font-medium transition-colors cursor-pointer {showParams || hasCustomParams
            ? 'border-brand-500/40 bg-brand-500/10 text-brand-500'
            : 'border-border bg-surface text-text-muted hover:bg-surface-2 hover:text-text-main'}"
          title="System prompt and generation parameters"
        >
          <SlidersHorizontal class="size-3.5" />
          <span class="hidden sm:inline">Parameters</span>
          {#if hasCustomParams}
            <span class="size-1.5 rounded-full bg-brand-500"></span>
          {/if}
        </button>

        {#if turns.length > 0}
          <button
            type="button"
            onclick={reset}
            class="inline-flex items-center gap-1.5 rounded-xl border border-border bg-surface px-2.5 py-1.5 text-xs font-medium text-text-muted transition-colors hover:border-rose-500/30 hover:bg-rose-500/10 hover:text-rose-500 cursor-pointer"
            title="Start a new conversation"
          >
            <Trash2 class="size-3.5" />
            <span class="hidden sm:inline">Clear</span>
          </button>
        {/if}
      </div>
    </div>

    <!-- Collapsible System Prompt & Generation Parameters Panel -->
    {#if showParams}
      <div class="mt-3 grid grid-cols-1 gap-3 border-t border-border pt-3 sm:grid-cols-[minmax(0,1fr)_120px_130px]">
        <label class="flex flex-col gap-1">
          <span class="text-[11px] font-medium text-text-muted">System Prompt (optional)</span>
          <textarea
            bind:value={systemPrompt}
            rows="2"
            placeholder="You are a concise, helpful assistant..."
            class="w-full rounded-lg border border-border bg-surface px-2.5 py-1.5 text-xs text-text-main placeholder:text-text-subtle focus:border-brand-500 focus:outline-none resize-y"
          ></textarea>
        </label>
        <label class="flex flex-col gap-1">
          <span class="text-[11px] font-medium text-text-muted">Temperature</span>
          <input
            type="number"
            min="0"
            max="2"
            step="0.1"
            bind:value={temperature}
            placeholder="Default"
            class="h-8 rounded-lg border border-border bg-surface px-2.5 font-mono text-xs text-text-main placeholder:font-sans placeholder:text-text-subtle focus:border-brand-500 focus:outline-none"
          />
        </label>
        <label class="flex flex-col gap-1">
          <span class="text-[11px] font-medium text-text-muted">Max Tokens</span>
          <input
            type="number"
            min="1"
            step="64"
            bind:value={maxTokens}
            placeholder="Default"
            class="h-8 rounded-lg border border-border bg-surface px-2.5 font-mono text-xs text-text-main placeholder:font-sans placeholder:text-text-subtle focus:border-brand-500 focus:outline-none"
          />
        </label>
      </div>
    {/if}
  </div>

  <!-- Conversation Transcript Area -->
  <div
    bind:this={logEl}
    class="flex-1 overflow-y-auto px-4 py-5 sm:px-6"
    aria-label="Conversation"
    role="log"
  >
    {#if turns.length === 0}
      <div class="mx-auto flex h-full max-w-2xl flex-col items-center justify-center text-center py-6">
        <div class="mb-3 flex size-11 items-center justify-center rounded-2xl border border-border bg-surface-2 text-brand-500 shadow-xs">
          <Cpu class="size-5" />
        </div>
        <h2 class="text-base font-semibold text-text-main">Gateway Chat Playground</h2>
        <p class="mt-1 max-w-md text-xs leading-relaxed text-text-muted">
          Test any model or combo directly through the router dispatch path with live streaming,
          reasoning trace, and usage telemetry. Sessions stay in memory and are never stored.
        </p>

        <div class="mt-6 grid w-full grid-cols-1 gap-2.5 sm:grid-cols-3 text-left">
          {#each STARTER_PROMPTS as starter}
            <button
              type="button"
              onclick={() => applyStarter(starter.body)}
              class="group flex flex-col gap-1 rounded-xl border border-border bg-surface-2/40 p-3 text-left transition-all hover:border-brand-500/40 hover:bg-surface-2 cursor-pointer"
            >
              <span class="text-xs font-semibold text-text-main group-hover:text-brand-500 transition-colors">
                {starter.title}
              </span>
              <span class="line-clamp-2 text-[11px] leading-relaxed text-text-muted">
                {starter.body}
              </span>
            </button>
          {/each}
        </div>
      </div>
    {:else}
      <div class="mx-auto flex max-w-3xl flex-col gap-5">
        {#each turns as turn, idx (turn.id)}
          {#if turn.role === 'user'}
            <div class="flex justify-end">
              <div class="group relative max-w-[85%] sm:max-w-[78%] rounded-2xl rounded-tr-sm border border-brand-500/25 bg-brand-500/10 px-4 py-2.5 text-sm text-text-main">
                <p class="whitespace-pre-wrap break-words leading-relaxed">{turn.content}</p>
                <button
                  type="button"
                  onclick={() => handleCopy(turn.content, `turn-${turn.id}`)}
                  class="absolute -left-8 top-1.5 rounded-md p-1 text-text-muted opacity-0 transition-opacity hover:bg-surface-2 hover:text-text-main group-hover:opacity-100 cursor-pointer"
                  title="Copy message"
                >
                  {#if copiedKey === `turn-${turn.id}`}
                    <Check class="size-3.5 text-emerald-500" />
                  {:else}
                    <Copy class="size-3.5" />
                  {/if}
                </button>
              </div>
            </div>
          {:else}
            {@const prov = providerOfModel(turn.model)}
            {@const blocks = parseContentBlocks(turn.content)}
            <div class="flex items-start gap-3">
              <div class="mt-0.5 flex size-7 shrink-0 items-center justify-center rounded-lg border border-border bg-surface-2">
                {#if prov}
                  <ProviderArtwork id={prov} alt={prov} class="size-4 rounded object-contain" />
                {:else}
                  <Cpu class="size-3.5 text-brand-500" />
                {/if}
              </div>

              <div class="min-w-0 flex-1 space-y-2">
                <!-- Assistant Header -->
                <div class="flex flex-wrap items-center gap-2 text-[11px] text-text-muted">
                  <span class="font-mono font-semibold text-text-main">
                    {turn.model || modelId || 'Assistant'}
                  </span>
                  {#if turn.pending}
                    <span class="inline-flex items-center gap-1 rounded-full bg-brand-500/10 px-2 py-0.5 text-[10px] font-medium text-brand-500">
                      <span class="size-1.5 rounded-full bg-brand-500 animate-pulse"></span>
                      streaming
                    </span>
                  {/if}
                </div>

                <!-- Collapsible Reasoning Trace -->
                {#if turn.reasoning}
                  <details class="rounded-xl border border-amber-500/25 bg-amber-500/[0.04] px-3 py-2 text-xs">
                    <summary class="flex cursor-pointer select-none items-center gap-1.5 font-medium text-amber-600 dark:text-amber-400">
                      <Brain class="size-3.5 shrink-0" />
                      <span>Reasoning</span>
                    </summary>
                    <p class="mt-2 whitespace-pre-wrap break-words border-t border-amber-500/15 pt-2 font-mono text-[11px] leading-relaxed text-text-muted">
                      {turn.reasoning}
                    </p>
                  </details>
                {/if}

                <!-- Message Body -->
                {#if blocks.length > 0}
                  <div class="space-y-2.5 text-sm leading-relaxed text-text-main">
                    {#each blocks as block, bIdx (bIdx)}
                      {#if block.kind === 'code'}
                        <div class="overflow-hidden rounded-xl border border-border bg-surface-2/80">
                          <div class="flex items-center justify-between border-b border-border/70 bg-surface-2 px-3 py-1.5 text-[11px] text-text-muted">
                            <span class="font-mono uppercase tracking-wide">{block.lang || 'code'}</span>
                            <button
                              type="button"
                              onclick={() => handleCopy(block.value, `code-${turn.id}-${bIdx}`)}
                              class="inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] hover:bg-surface-3 hover:text-text-main cursor-pointer"
                            >
                              {#if copiedKey === `code-${turn.id}-${bIdx}`}
                                <Check class="size-3 text-emerald-500" />
                                <span>Copied</span>
                              {:else}
                                <Copy class="size-3" />
                                <span>Copy</span>
                              {/if}
                            </button>
                          </div>
                          <pre class="overflow-x-auto p-3 font-mono text-xs leading-relaxed text-text-main"><code>{block.value}</code></pre>
                        </div>
                      {:else}
                        <p class="whitespace-pre-wrap break-words">{block.value}</p>
                      {/if}
                    {/each}
                  </div>
                {:else if turn.pending}
                  <div class="flex items-center gap-1.5 py-1 text-xs text-text-muted">
                    <span class="size-1.5 rounded-full bg-text-muted/60 animate-bounce"></span>
                    <span class="size-1.5 rounded-full bg-text-muted/60 animate-bounce [animation-delay:120ms]"></span>
                    <span class="size-1.5 rounded-full bg-text-muted/60 animate-bounce [animation-delay:240ms]"></span>
                  </div>
                {/if}

                {#if turn.note}
                  <p class="rounded-lg border border-amber-500/25 bg-amber-500/10 px-2.5 py-1.5 text-xs text-amber-600 dark:text-amber-400">
                    {turn.note}
                  </p>
                {/if}

                <!-- Telemetry & Action Footer -->
                {#if !turn.pending}
                  <div class="flex flex-wrap items-center gap-2 pt-1 text-[11px] text-text-subtle">
                    {#if turn.ms != null}
                      <span class="rounded-md bg-surface-2 px-1.5 py-0.5 font-mono">{turn.ms}s</span>
                    {/if}
                    {#if turn.tokens != null}
                      <span class="rounded-md bg-surface-2 px-1.5 py-0.5 font-mono">{turn.tokens} tok</span>
                    {/if}
                    {#if turn.finish}
                      <span class="rounded-md bg-surface-2 px-1.5 py-0.5 font-mono">{turn.finish}</span>
                    {/if}
                    <div class="ml-auto flex items-center gap-1">
                      {#if turn.content}
                        <button
                          type="button"
                          onclick={() => handleCopy(turn.content, `ans-${turn.id}`)}
                          class="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-text-muted transition-colors hover:bg-surface-2 hover:text-text-main cursor-pointer"
                          title="Copy reply"
                        >
                          {#if copiedKey === `ans-${turn.id}`}
                            <Check class="size-3 text-emerald-500" />
                            <span>Copied</span>
                          {:else}
                            <Copy class="size-3" />
                            <span>Copy</span>
                          {/if}
                        </button>
                      {/if}
                      {#if idx === turns.length - 1 && !streaming}
                        <button
                          type="button"
                          onclick={() => void regenerateLast()}
                          class="inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] text-text-muted transition-colors hover:bg-surface-2 hover:text-text-main cursor-pointer"
                          title="Regenerate response"
                        >
                          <RotateCcw class="size-3" />
                          <span>Retry</span>
                        </button>
                      {/if}
                    </div>
                  </div>
                {/if}
              </div>
            </div>
          {/if}
        {/each}
      </div>
    {/if}
  </div>

  <!-- Bottom Composer Dock -->
  <div class="shrink-0 border-t border-border bg-surface-2/50 px-3.5 py-3 sm:px-5">
    {#if error}
      <div
        role="alert"
        class="mx-auto mb-2.5 flex max-w-3xl items-center justify-between gap-2 rounded-xl border border-rose-500/30 bg-rose-500/10 px-3 py-2 text-xs text-rose-600 dark:text-rose-400"
      >
        <span class="min-w-0 break-words">{error}</span>
        <button
          type="button"
          onclick={() => (error = '')}
          class="shrink-0 rounded p-0.5 hover:bg-rose-500/20 cursor-pointer"
          aria-label="Dismiss error"
        >
          <X class="size-3.5" />
        </button>
      </div>
    {/if}

    <div
      class="mx-auto max-w-3xl rounded-xl border border-border bg-surface shadow-xs transition-colors focus-within:border-brand-500 focus-within:ring-2 focus-within:ring-brand-500/15"
    >
      <textarea
        bind:this={composerEl}
        bind:value={prompt}
        oninput={autoResizeComposer}
        onkeydown={onKeydown}
        rows="2"
        aria-label="Prompt to send"
        placeholder={modelId.trim()
          ? `Message ${modelId.trim()}... (Enter to send, Shift+Enter for newline)`
          : 'Pick a model above, then type a message...'}
        class="block w-full resize-none bg-transparent px-3.5 pt-3 pb-1.5 text-sm text-text-main placeholder:text-text-subtle focus:outline-none"
      ></textarea>

      <div class="flex items-center justify-between gap-2 px-3 pb-2.5 pt-1">
        <div class="flex min-w-0 items-center gap-2 text-[11px] text-text-subtle">
          <span class="hidden sm:inline">Enter sends · Shift+Enter newline</span>
          {#if !modelId.trim()}
            <span class="text-amber-600 dark:text-amber-400 font-medium">Select a model to start</span>
          {/if}
        </div>

        {#if streaming}
          <button
            type="button"
            onclick={stop}
            class="inline-flex h-8 items-center gap-1.5 rounded-lg bg-rose-600 px-3 text-xs font-semibold text-white shadow-xs transition-colors hover:bg-rose-700 cursor-pointer"
          >
            <Square class="size-3 fill-current" />
            <span>Stop</span>
          </button>
        {:else}
          <button
            type="button"
            onclick={() => void send()}
            disabled={!modelId.trim() || !prompt.trim()}
            class="inline-flex h-8 items-center gap-1.5 rounded-lg bg-brand-500 px-3.5 text-xs font-semibold text-white shadow-xs transition-colors hover:bg-brand-600 disabled:cursor-not-allowed disabled:opacity-45 cursor-pointer"
          >
            <Send class="size-3.5" />
            <span>Send</span>
          </button>
        {/if}
      </div>
    </div>
  </div>
</div>
