<script lang="ts">
  // Share a provider as one link. The codec is web/src/lib/providerShare.ts; the
  // parameter contract is docs/superpowers/specs/2026-11-01-provider-share-url-design.md §5.
  //
  // A link describes this provider or several. It never carries a key: stored
  // keys do not leave the gateway, so the receiver adds their own.
  import Modal from '../../lib/ui/Modal.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import { copyToClipboard } from '../../lib/clipboard'
  import { api, type ProviderNode } from '../../api/client'
  import {
    buildProviderShareURL,
    encodeScheme,
    encodeSetPayload,
    encodeShareFile,
    shareLinkTier,
    type ModelSelection,
    type ProviderShareLink,
  } from '../../lib/providerShare'

  interface Props {
    isOpen: boolean
    providerId: string
    providerName: string
    /** A custom OpenAI/Anthropic-compatible node, which has endpoint fields to share. */
    isCompatibleNode?: boolean
    node?: ProviderNode | null
    /** Every provider the operator could add to a multi-provider set. */
    availableProviders?: Array<{ id: string; name: string; isCompatible: boolean }>
    onClose: () => void
  }

  let {
    isOpen,
    providerId,
    providerName,
    isCompatibleNode = false,
    node = null,
    availableProviders = [],
    onClose,
  }: Props = $props()

  type Scope = 'single' | 'set'
  let scope = $state<Scope>('single')
  let modelMode = $state<'auto' | 'ask' | 'none' | 'free' | 'filter' | 'specified'>('auto')
  let modelFilter = $state({ caps: '', ctxAtLeast: '', limit: '' })
  let modelIDs = $state('')
  let includeURL = $state(true)
  let includePrefix = $state(true)
  let includeName = $state(true)
  let note = $state('')
  let copied = $state(false)
  let customModels = $state<Array<{ id: string; providerAlias?: string }>>([])
  // Multi-provider set: which providers are checked, and their per-row overrides.
  let setSelection = $state<Record<string, boolean>>({})

  // Seed once per open. The dashboard polls and replaces the props,
  // so seeding on identity would reset the form mid-typing.
  let seededFor = $state<string | null>(null)
  $effect(() => {
    if (!isOpen || seededFor === providerId) return
    seededFor = providerId
    scope = 'single'
    modelMode = 'auto'
    modelFilter = { caps: '', ctxAtLeast: '', limit: '' }
    modelIDs = ''
    includeURL = isCompatibleNode
    includePrefix = isCompatibleNode
    includeName = true
    note = ''
    copied = false
    setSelection = {}
    if (isCompatibleNode) {
      api.getCustomModels()
        .then((res) => {
          customModels = (res.models || []).filter((m) => (m.providerAlias || '') === providerId)
          if (!modelIDs) modelIDs = customModels.map((m) => m.id).join(', ')
        })
        .catch(() => {
          customModels = []
        })
    }
  })

  const nodeType = $derived(node?.type || 'openai-compatible')
  const nodeApiType = $derived(node?.apiType || 'chat')

  /** The model selection the current controls describe. */
  const models = $derived.by<ModelSelection>(() => {
    if (modelMode === 'filter') {
      const filter: Record<string, string | number> = {}
      if (modelFilter.caps.trim()) filter.caps = modelFilter.caps.trim()
      if (modelFilter.ctxAtLeast.trim()) filter.ctxAtLeast = Number(modelFilter.ctxAtLeast.trim())
      if (modelFilter.limit.trim()) filter.limit = Number(modelFilter.limit.trim())
      return Object.keys(filter).length ? (filter as ModelSelection) : 'auto'
    }
    if (modelMode === 'specified') {
      const ids = modelIDs.split(/[,\n]/).map((s) => s.trim()).filter(Boolean)
      return ids.length ? ids : 'none'
    }
    return modelMode
  })

  const link = $derived.by<ProviderShareLink>(() => ({
    prov: providerId,
    url: includeURL && isCompatibleNode ? (node?.baseUrl || '') : '',
    api: [],
    keys: [],
    models,
    prefix: includePrefix && isCompatibleNode ? (node?.prefix || '') : '',
    name: includeName ? (providerName || providerId) : '',
    note: note.trim(),
    type: nodeType,
    apiType: nodeApiType,
  }))

  const builtURL = $derived.by(() => {
    try {
      return buildProviderShareURL(typeof window !== 'undefined' ? window.location.origin : '', link)
    } catch {
      return ''
    }
  })
  const buildError = $derived.by(() => {
    try {
      buildProviderShareURL(typeof window !== 'undefined' ? window.location.origin : '', link)
      return ''
    } catch (err) {
      return err instanceof Error ? err.message : String(err)
    }
  })

  /** A `set=` link: one entry per checked provider, each with its own overrides. */
  const setLinks = $derived.by<ProviderShareLink[]>(() =>
    availableProviders
      .filter((p) => setSelection[p.id])
      .map((p) => {
        // A node's endpoint has to travel: the receiver cannot create
        // "openai-compatible-chat-a" from an id alone, and a registry provider
        // has no endpoint to send. The current node's fields come from `node`;
        // the others are left empty and the receiver fills them in.
        const isCurrent = p.id === providerId
        return {
          prov: p.id,
          url: isCurrent && isCompatibleNode ? (node?.baseUrl || '') : '',
          api: [],
          keys: [],
          models: 'auto' as ModelSelection,
          prefix: isCurrent && isCompatibleNode ? (node?.prefix || '') : '',
          name: p.name,
          note: note.trim(),
          type: isCurrent ? nodeType : 'openai-compatible',
          apiType: isCurrent ? nodeApiType : 'chat',
        }
      })
  )
  const setURL = $derived.by(() => {
    if (scope !== 'set') return ''
    try {
      const encoded = encodeSetPayload(setLinks)
      const origin = typeof window !== 'undefined' ? window.location.origin : ''
      return `${origin.replace(/\/+$/, '')}/add#set=${encodeURIComponent(encoded)}`
    } catch (err) {
      return err instanceof Error ? err.message : ''
    }
  })
  const shownURL = $derived(scope === 'set' ? setURL : builtURL)
  const shownTier = $derived(shareLinkTier(shownURL.length))
  // Which output format the preview shows. The URL form stays the default so
  // nothing about the existing flow changes for an operator who never scrolls.
  let outputFormat = $state<'url' | 'scheme' | 'file'>('url')
  /** The links the current scope describes, for the scheme and file forms. */
  const currentLinks = $derived.by<ProviderShareLink[]>(() =>
    scope === 'set' ? setLinks : [link]
  )
  const schemeToken = $derived.by(() => {
    try {
      return encodeScheme(currentLinks)
    } catch (err) {
      return err instanceof Error ? err.message : ''
    }
  })
  const fileBody = $derived.by(() => {
    try {
      return encodeShareFile(currentLinks)
    } catch (err) {
      return err instanceof Error ? err.message : ''
    }
  })
  const shownOutput = $derived(
    outputFormat === 'scheme' ? schemeToken : outputFormat === 'file' ? fileBody : shownURL
  )
  const shownOutputTier = $derived(shareLinkTier(shownOutput.length))

  async function copyLink() {
    if (!shownOutput) return
    await copyToClipboard(shownOutput)
    copied = true
    setTimeout(() => (copied = false), 1500)
  }

  /** Downloads the current links as a `.9router.json` file. */
  function downloadFile() {
    if (!fileBody) return
    const blob = new Blob([fileBody], { type: 'application/json' })
    const url = URL.createObjectURL(blob)
    const a = document.createElement('a')
    a.href = url
    a.download = '9router-providers.json'
    a.click()
    URL.revokeObjectURL(url)
  }

  /**
   * Renders a QR code for the scheme token, lazily and without a dependency.
   *
   * The QR encoder is imported on first use: it is a few kilobytes of pure
   * logic, and a modal that is never switched to the 9router:// form should not
   * pay for it. Cached per token, so re-rendering the same token is free.
   */
  const qrCache = new Map<string, string>()
  async function qrDataURL(token: string): Promise<string> {
    const cached = qrCache.get(token)
    if (cached) return cached
    const { renderQRToDataURL } = await import('../../lib/qr')
    const dataURL = await renderQRToDataURL(token)
    qrCache.set(token, dataURL)
    return dataURL
  }

</script>

<Modal {isOpen} {onClose} title="Share Provider" icon="link" size="lg">
  {#snippet children()}
    <div class="flex flex-col gap-4">
      <p class="text-sm text-text-muted">
        Build a link that adds {providerName || providerId} on another 9router-go instance.
      </p>

      <!-- Scope -->
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium text-text-main">What the link carries</span>
        <div class="flex flex-wrap gap-2">
          {#each [{ v: 'single', l: 'This provider' }, { v: 'set', l: 'Several providers' }] as opt (opt.v)}
            <button
              type="button"
              onclick={() => (scope = opt.v as Scope)}
              class="rounded-[8px] border px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer {scope === opt.v
                ? 'border-brand-500 bg-brand-500/10 text-brand-500'
                : 'border-border bg-surface-2 text-text-muted hover:text-text-main'}"
            >
              {opt.l}
            </button>
          {/each}
        </div>
      </div>

      {#if scope === 'single'}
        <!-- Models -->
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium text-text-main">Models</span>
          <div class="flex flex-wrap gap-2">
            {#each [{ v: 'auto', l: 'Auto-fetch' }, { v: 'ask', l: 'Ask receiver' }, { v: 'none', l: 'None' }, { v: 'free', l: 'Free only' }, { v: 'filter', l: 'Filter…' }, { v: 'specified', l: 'Specified…' }] as opt (opt.v)}
              <button
                type="button"
                onclick={() => (modelMode = opt.v as typeof modelMode)}
                class="rounded-[8px] border px-3 py-1.5 text-xs font-medium transition-colors cursor-pointer {modelMode === opt.v
                  ? 'border-brand-500 bg-brand-500/10 text-brand-500'
                  : 'border-border bg-surface-2 text-text-muted hover:text-text-main'}"
              >
                {opt.l}
              </button>
            {/each}
          </div>
          {#if modelMode === 'filter'}
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-3">
              <input
                bind:value={modelFilter.caps}
                placeholder="capability, e.g. vision"
                class="rounded-[8px] border border-transparent bg-surface-2 px-3 py-1.5 text-xs text-text-main placeholder:text-text-muted/70 focus:border-brand-500/40 focus:outline-none"
              />
              <input
                bind:value={modelFilter.ctxAtLeast}
                placeholder="min context, e.g. 128k"
                class="rounded-[8px] border border-transparent bg-surface-2 px-3 py-1.5 text-xs text-text-main placeholder:text-text-muted/70 focus:border-brand-500/40 focus:outline-none"
              />
              <input
                bind:value={modelFilter.limit}
                placeholder="limit, e.g. 50"
                class="rounded-[8px] border border-transparent bg-surface-2 px-3 py-1.5 text-xs text-text-main placeholder:text-text-muted/70 focus:border-brand-500/40 focus:outline-none"
              />
            </div>
          {/if}
          {#if modelMode === 'specified'}
            <textarea
              bind:value={modelIDs}
              rows={4}
              placeholder="model-id, model-id (one per line or comma-separated)"
              class="w-full rounded-[8px] border border-transparent bg-surface-2 px-3 py-2 font-mono text-xs text-text-main placeholder:text-text-muted/70 focus:border-brand-500/40 focus:outline-none"
            ></textarea>
          {/if}
        </div>

        <!-- Endpoint fields -->
        {#if isCompatibleNode}
          <div class="flex flex-col gap-1.5">
            <span class="text-sm font-medium text-text-main">Endpoint fields</span>
            <div class="flex flex-wrap gap-4">
              <label class="flex items-center gap-2 text-xs text-text-main">
                <input type="checkbox" bind:checked={includeURL} class="accent-brand-500" />
                Base URL
              </label>
              <label class="flex items-center gap-2 text-xs text-text-main">
                <input type="checkbox" bind:checked={includePrefix} class="accent-brand-500" />
                Prefix
              </label>
              <label class="flex items-center gap-2 text-xs text-text-main">
                <input type="checkbox" bind:checked={includeName} class="accent-brand-500" />
                Display name
              </label>
            </div>
          </div>
        {/if}
      {/if}

      {#if scope === 'set'}
        <div class="flex flex-col gap-1.5">
          <span class="text-sm font-medium text-text-main">Providers to include</span>
          {#if availableProviders.length === 0}
            <p class="text-xs text-text-muted">No providers available.</p>
          {:else}
            <div class="max-h-48 overflow-y-auto rounded-lg border border-border-subtle bg-surface-2/40 p-2">
              {#each availableProviders as p (p.id)}
                <label class="flex items-center gap-2 px-1 py-1 text-xs text-text-main">
                  <input type="checkbox" bind:checked={setSelection[p.id]} class="accent-brand-500" />
                  {p.name || p.id}
                  {#if p.id === providerId}<span class="text-text-muted">(current)</span>{/if}
                </label>
              {/each}
            </div>
          {/if}
          <p class="text-xs text-text-muted">
            Each checked provider is added on the receiver with its model catalogue auto-fetched. Credentials are not
            carried — the receiver pastes them.
          </p>
        </div>
      {/if}

      <!-- Note -->
      <div class="flex flex-col gap-1.5">
        <label class="text-sm font-medium text-text-main" for="share-note">Note to the receiver (optional)</label>
        <input
          id="share-note"
          bind:value={note}
          maxlength="200"
          placeholder="e.g. prod account, do not rotate"
          class="w-full rounded-[8px] border border-transparent bg-surface-2 px-3 py-1.5 text-xs text-text-main placeholder:text-text-muted/70 focus:border-brand-500/40 focus:outline-none"
        />
      </div>

      <!-- Warnings -->
      {#if scope === 'set'}
        <p class="rounded-lg border border-warning/40 bg-warning/10 p-3 text-xs text-text-main">
          A multi-provider link is encoded, not encrypted — anyone who obtains it can read everything in it.
        </p>
      {/if}
      {#if shownTier === 'split'}
        <p class="rounded-lg border border-warning/40 bg-warning/10 p-3 text-xs text-text-main">
          This link is {shownURL.length} characters, too long for many chat clients and browser history. Send the
          file instead.
        </p>
      {/if}
      {#if shownTier === 'refuse'}
        <p class="rounded-lg border border-error/40 bg-error/10 p-3 text-xs text-text-main">
          This link would be {shownURL.length} characters, which no client can carry reliably. Share the provider link
          without credentials and send the keys through <strong>Export Keys</strong> instead.
        </p>
      {/if}
      {#if buildError}<p class="text-xs text-error">{buildError}</p>{/if}

      <!-- Preview: three output forms, one codec -->
      <div class="flex flex-col gap-1.5">
        <div class="flex flex-wrap items-center gap-2">
          <span class="text-sm font-medium text-text-main">Share as</span>
          {#each [{ v: 'url', l: 'URL' }, { v: 'scheme', l: '9router://' }, { v: 'file', l: '.9router.json' }] as opt (opt.v)}
            <button
              type="button"
              onclick={() => (outputFormat = opt.v as typeof outputFormat)}
              class="rounded-[8px] border px-2 py-1 text-[11px] font-medium transition-colors cursor-pointer {outputFormat === opt.v
                ? 'border-brand-500 bg-brand-500/10 text-brand-500'
                : 'border-border bg-surface-2 text-text-muted hover:text-text-main'}"
            >
              {opt.l}
            </button>
          {/each}
        </div>
        {#if outputFormat === 'file'}
          <textarea
            readonly
            rows={5}
            value={fileBody}
            class="w-full rounded-[8px] border border-border-subtle bg-surface-2 px-3 py-2 font-mono text-xs text-text-main"
          ></textarea>
        {:else}
          <input
            readonly
            value={shownOutput}
            class="w-full rounded-[8px] border border-border-subtle bg-surface-2 px-3 py-2 font-mono text-xs text-text-main"
          />
        {/if}
        <div class="flex items-center justify-between gap-2">
          <p class="text-xs text-text-muted">{shownOutput.length} characters</p>
          {#if outputFormat === 'file'}
            <Button variant="secondary" onclick={downloadFile}>
              <span class="material-symbols-outlined text-[16px]">download</span>
              Download
            </Button>
          {/if}
        </div>
        {#if outputFormat === 'scheme' && schemeToken}
          <!-- The scheme token is short enough to scan; the URL form usually is not. -->
          <div class="flex flex-col items-center gap-1.5 rounded-lg border border-border-subtle bg-surface-2/40 p-3">
            {#await qrDataURL(schemeToken) then dataURL}
              {#if dataURL}
                <img src={dataURL} alt="QR code for this share link" width={168} height={168} class="rounded" />
              {/if}
            {:catch}
              <p class="text-xs text-text-muted">QR unavailable — copy the token instead.</p>
            {/await}
            <p class="text-xs text-text-muted">Scan to import on another device</p>
          </div>
        {/if}
        {#if shownOutputTier === 'refuse' && outputFormat === 'url'}
          <p class="rounded-lg border border-error/40 bg-error/10 p-3 text-xs text-text-main">
            This URL would be {shownOutput.length} characters, which no client can carry reliably. Use the
            <strong>9router://</strong> token or download a <strong>.9router.json</strong> file instead.
          </p>
        {/if}
      </div>
    </div>
  {/snippet}

  {#snippet footer()}
    <div class="flex items-center justify-end gap-2">
      <Button
        variant="primary"
        disabled={!shownURL || shownTier === 'refuse'}
        onclick={copyLink}
      >
        <span class="material-symbols-outlined text-[16px]">{copied ? 'check' : 'content_copy'}</span>
        {copied ? 'Copied' : 'Copy link'}
      </Button>
    </div>
  {/snippet}
</Modal>
