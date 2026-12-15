<script lang="ts">
  import { api } from '../../api/client'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Modal from '../../lib/ui/Modal.svelte'
  import ProviderNodeLimitsField from './ProviderNodeLimitsField.svelte'
  import { EMPTY_NODE_LIMITS, nodeLimitsPatchOf, type NodeLimitsDraft } from '../../lib/node-limits'
  import { getReservedPrefixes } from '../../lib/providers'
  import { suggestPrefixFromName, suggestUrlSuffixFromName } from '../../lib/provider-name-slug'
  import type { ProviderNodeLimitsPatch } from '../../api/client'
  import { untrack } from 'svelte'

  export type CompatibleNodeType = 'openai-compatible' | 'anthropic-compatible' | 'custom-embedding'

  interface Props {
    isOpen: boolean
    /** Initial node type. The user can switch it inside the modal. */
    type?: CompatibleNodeType
    /** Types offered by the type switch; omit to offer all three. */
    allowedTypes?: CompatibleNodeType[]
    isSubmitting?: boolean
    onClose: () => void
    onSubmit: (data: {
      name: string
      prefix: string
      baseUrl: string
      apiType?: 'chat' | 'responses'
      type: string
      urlSuffix: string
      customIconUrl?: string
      rateLimitMode?: string
      rateLimitMaxCooldownSec?: number
      /** Capacity limits to apply once the node exists; all zero means unlimited. */
      limits: ProviderNodeLimitsPatch
    }) => Promise<void> | void
  }

  let {
    isOpen,
    type = 'openai-compatible',
    allowedTypes = ['openai-compatible', 'anthropic-compatible'],
    onClose,
    onSubmit,
  }: Props = $props()

  const PRESETS: Array<{
    label: string
    name: string
    type: CompatibleNodeType
    url: string
  }> = [
    { label: 'OpenAI (Official)', name: 'OpenAI', type: 'openai-compatible', url: 'https://api.openai.com/v1' },
    { label: 'Anthropic (Claude)', name: 'Anthropic', type: 'anthropic-compatible', url: 'https://api.anthropic.com/v1' },
    { label: 'DeepSeek', name: 'DeepSeek', type: 'openai-compatible', url: 'https://api.deepseek.com/v1' },
    { label: 'Ollama (Local)', name: 'Ollama', type: 'openai-compatible', url: 'http://localhost:11434/v1' },
    { label: 'vLLM / LM Studio', name: 'Local vLLM', type: 'openai-compatible', url: 'http://localhost:8000/v1' },
    { label: 'OpenRouter', name: 'OpenRouter', type: 'openai-compatible', url: 'https://openrouter.ai/api/v1' },
  ]

  const VARIANT_CONFIG: Record<CompatibleNodeType, {
    label: string
    summary: string
    title: string
    defaultBaseUrl: string
    namePlaceholder: string
    prefixPlaceholder: string
    baseUrlHint: string
    modelIdPlaceholder: string
    nameHint: string
    prefixHint: string
    /** A blank prefix is legal for chat providers, not for embeddings. */
    prefixRequired: boolean
    modelIdHint: string
    hasApiType: boolean
  }> = {
    'openai-compatible': {
      label: 'OpenAI Compatible',
      summary: 'Chat Completions or Responses endpoints',
      title: 'Add Custom Provider',
      defaultBaseUrl: 'https://api.openai.com/v1',
      namePlaceholder: 'OpenAI Compatible (Prod)',
      prefixPlaceholder: 'oc-prod',
      baseUrlHint: 'Use the base URL (ending in /v1) for your OpenAI-compatible API.',
      modelIdPlaceholder: 'e.g. gpt-4, claude-3-opus',
      nameHint: 'Required. A friendly label for this node.',
      prefixHint:
        'Optional. Follows the name you type (spaces become dashes, capitals lowercase) until you edit it. Left blank it reuses this provider’s URL suffix, or a short token when the suffix is generated.',
      prefixRequired: false,
      modelIdHint: 'If provider lacks /models endpoint, enter a model ID to validate via chat/completions instead.',
      hasApiType: true,
    },
    'anthropic-compatible': {
      label: 'Anthropic Compatible',
      summary: 'Endpoints speaking the Anthropic Messages API',
      title: 'Add Custom Provider',
      defaultBaseUrl: 'https://api.anthropic.com/v1',
      namePlaceholder: 'Anthropic Compatible (Prod)',
      prefixPlaceholder: 'ac-prod',
      baseUrlHint: 'Use the base URL (ending in /v1) for your Anthropic-compatible API. The system will append /messages.',
      modelIdPlaceholder: 'e.g. claude-3-opus',
      nameHint: 'Required. A friendly label for this node.',
      prefixHint:
        'Optional. Follows the name you type (spaces become dashes, capitals lowercase) until you edit it. Left blank it reuses this provider’s URL suffix, or a short token when the suffix is generated.',
      prefixRequired: false,
      modelIdHint: 'If provider lacks /models endpoint, enter a model ID to validate via messages instead.',
      hasApiType: false,
    },
    'custom-embedding': {
      label: 'Custom Embedding',
      summary: 'OpenAI-compatible /embeddings endpoints',
      title: 'Add Custom Embedding',
      defaultBaseUrl: 'https://api.openai.com/v1',
      namePlaceholder: 'Voyage AI',
      prefixPlaceholder: 'voyage',
      baseUrlHint: 'Most embedding APIs are OpenAI-compatible: Voyage, Cohere, Jina, Mistral, Together...',
      modelIdPlaceholder: 'e.g. voyage-3, embed-english-v3.0, text-embedding-3-small',
      nameHint: 'Required. A friendly label for this embedding provider.',
      prefixHint: 'Required. Used as the provider prefix for model IDs (e.g. voyage/voyage-3).',
      prefixRequired: true,
      modelIdHint: 'Required for validation. Will send a test embeddings request.',
      hasApiType: false,
    },
  }

  let selectedType = $state<CompatibleNodeType>('openai-compatible')
  let formName = $state('')
  let formPrefix = $state('')
  let userEditedPrefix = $state(false)
  let formBaseUrl = $state('https://api.openai.com/v1')
  let checkKey = $state('')
  let checkModelId = $state('')
  let validating = $state(false)
  let validationResult = $state<{ valid: boolean; error?: string; method?: string; dimensions?: number } | null>(null)
  let submitting = $state(false)

  // Advanced settings (collapsed by default to prevent UI overwhelm)
  let showAdvanced = $state(false)
  let formUrlSuffix = $state('')
  let formApiType = $state<'chat' | 'responses'>('chat')
  let formCustomIconUrl = $state('')
  let formRateLimitMode = $state('')
  let formRateLimitMaxCooldownSec = $state<number>(0)
  let limitsDraft = $state<NodeLimitsDraft>({ ...EMPTY_NODE_LIMITS })

  function handleNameChange(val: string) {
    formName = val
    if (!userEditedPrefix) {
      const slug = val
        .toLowerCase()
        .trim()
        .replace(/[^a-z0-9]+/g, '-')
        .replace(/^-|-$/g, '')
      formPrefix = slug
    }
  }

  function applyPreset(preset: typeof PRESETS[0]) {
    selectedType = preset.type
    formName = preset.name
    formPrefix = preset.name.toLowerCase().replace(/[^a-z0-9]+/g, '-')
    userEditedPrefix = false
    formBaseUrl = preset.url
    validationResult = null
  }

  // Both fields follow the Name until the operator types in them, then stop.
  let prefixTouched = $state(false)
  let suffixTouched = $state(false)

  function takeOverPrefix() {
    prefixTouched = true
  }
  function takeOverSuffix() {
    suffixTouched = true
  }
  let availability = $state<import('../../api/client').ProviderNodeAvailability | null>(null)
  let availabilityError = $state('')
  let availabilityLoading = $state(false)
  let availabilitySequence = 0

  let config = $derived(VARIANT_CONFIG[selectedType])

  // One rule for the button and the submit handler: a blank prefix blocks the
  // create only for the node types that still require one.
  let canSubmit = $derived(
    !!formName.trim() && !(config.prefixRequired && !formPrefix.trim()) && !!formBaseUrl.trim()
  )

  // The literal the backend pins in front of the suffix, so the field can show
  // the provider id the user is about to create instead of a bare "suffix".
  let idLiteral = $derived(
    selectedType === 'anthropic-compatible'
      ? 'anthropic-compatible'
      : selectedType === 'custom-embedding'
        ? 'custom-embedding'
        : `openai-compatible-${formApiType}`
  )
  let composedID = $derived(formUrlSuffix.trim() ? `${idLiteral}-${formUrlSuffix.trim()}` : '')

  function selectType(next: CompatibleNodeType) {
    if (next === selectedType) return
    selectedType = next
    validationResult = null
    if (next === 'anthropic-compatible' && (formBaseUrl === 'https://api.openai.com/v1' || !formBaseUrl)) {
      formBaseUrl = 'https://api.anthropic.com/v1'
    } else if (next === 'openai-compatible' && (formBaseUrl === 'https://api.anthropic.com/v1' || !formBaseUrl)) {
      formBaseUrl = 'https://api.openai.com/v1'
    }
  }

  // Reset form when modal opens
  $effect(() => {
    if (isOpen) {
      selectedType = type
      formName = ''
      formPrefix = ''
      userEditedPrefix = false
      formUrlSuffix = ''
      prefixTouched = false
      suffixTouched = false
      formApiType = 'chat'
      formCustomIconUrl = ''
      formRateLimitMode = ''
      formRateLimitMaxCooldownSec = 0
      checkKey = ''
      checkModelId = ''
      validationResult = null
      submitting = false
      showAdvanced = false
      formBaseUrl = type === 'anthropic-compatible' ? 'https://api.anthropic.com/v1' : 'https://api.openai.com/v1'
    }
  })

  $effect(() => {
    if (!isOpen) return
    const name = formName
    if (selectedType === 'custom-embedding') return
    untrack(() => {
      if (!prefixTouched) formPrefix = suggestPrefixFromName(name, getReservedPrefixes())
      if (!suffixTouched) formUrlSuffix = suggestUrlSuffixFromName(name)
    })
  })

  $effect(() => {
    if (!isOpen || selectedType === 'custom-embedding') return
    const prefix = formPrefix.trim()
    const urlSuffix = formUrlSuffix.trim()
    const nodeType = selectedType
    const apiType = formApiType
    const sequence = ++availabilitySequence
    availability = null
    availabilityError = ''
    if (!prefix && !urlSuffix) {
      availabilityLoading = false
      return
    }
    availabilityLoading = true
    const timer = setTimeout(() => {
      void api.checkProviderNodeAvailability({ prefix, urlSuffix, type: nodeType, apiType })
        .then((result) => {
          if (sequence !== availabilitySequence) return
          availability = result
          availabilityError = ''
        })
        .catch((err) => {
          if (sequence !== availabilitySequence) return
          availability = null
          availabilityError = err instanceof Error ? err.message : String(err)
        })
        .finally(() => {
          if (sequence === availabilitySequence) availabilityLoading = false
        })
    }, 250)
    return () => clearTimeout(timer)
  })

  async function handleCheck() {
    if (!formBaseUrl.trim()) return
    validating = true
    try {
      validationResult = await api.validateProviderNode({
        baseUrl: formBaseUrl.trim(),
        apiKey: checkKey.trim(),
        type: selectedType,
        modelId: checkModelId.trim() || undefined,
      })
    } catch (err) {
      validationResult = {
        valid: false,
        error: err instanceof Error ? err.message : String(err),
      }
    } finally {
      validating = false
    }
  }

  function handleSubmit() {
    if (!canSubmit || submitting) return
    submitting = true
    Promise.resolve(onSubmit({
      name: formName.trim(),
      prefix: formPrefix.trim(),
      baseUrl: formBaseUrl.trim(),
      apiType: selectedType === 'openai-compatible' ? formApiType : undefined,
      type: selectedType,
      urlSuffix: formUrlSuffix.trim(),
      customIconUrl: formCustomIconUrl.trim() || undefined,
      rateLimitMode: formRateLimitMode || undefined,
      rateLimitMaxCooldownSec: Number(formRateLimitMaxCooldownSec) || 0,
      limits: nodeLimitsPatchOf(limitsDraft),
    })).finally(() => {
      submitting = false
    })
  }
</script>

<Modal {isOpen} title="Add Compatible Provider" {onClose}>
  <div class="flex flex-col gap-4">
    <!-- 1. Protocol Selector: Big, clear visual cards -->
    <div class="space-y-1.5">
      <label class="text-xs font-semibold text-text-muted uppercase tracking-wider block">
        API Protocol Format
      </label>
      <div class="grid grid-cols-1 sm:grid-cols-2 gap-2.5" role="radiogroup" aria-label="API Protocol Format">
        {#if allowedTypes.includes('openai-compatible')}
          <button
            type="button"
            role="radio"
            aria-checked={selectedType === 'openai-compatible'}
            onclick={() => selectType('openai-compatible')}
            class="flex items-center gap-3 p-3 rounded-xl border text-left transition-all cursor-pointer {selectedType === 'openai-compatible'
              ? 'border-emerald-500 bg-emerald-500/10 shadow-xs'
              : 'border-border bg-surface hover:bg-surface-2'}"
          >
            <div class="size-8 rounded-lg bg-emerald-500/15 text-emerald-600 dark:text-emerald-400 flex items-center justify-center shrink-0">
              <span class="material-symbols-outlined text-[18px]">neurology</span>
            </div>
            <div class="min-w-0 flex-1">
              <div class="flex items-center justify-between">
                <span class="text-xs font-bold text-text-main">OpenAI Compatible</span>
                {#if selectedType === 'openai-compatible'}
                  <span class="material-symbols-outlined text-[16px] text-emerald-500">check_circle</span>
                {/if}
              </div>
              <p class="text-[11px] text-text-muted truncate">OpenAI, DeepSeek, vLLM, Ollama, Groq</p>
            </div>
          </button>
        {/if}

        {#if allowedTypes.includes('anthropic-compatible')}
          <button
            type="button"
            role="radio"
            aria-checked={selectedType === 'anthropic-compatible'}
            onclick={() => selectType('anthropic-compatible')}
            class="flex items-center gap-3 p-3 rounded-xl border text-left transition-all cursor-pointer {selectedType === 'anthropic-compatible'
              ? 'border-purple-500 bg-purple-500/10 shadow-xs'
              : 'border-border bg-surface hover:bg-surface-2'}"
          >
            <div class="size-8 rounded-lg bg-purple-500/15 text-purple-600 dark:text-purple-400 flex items-center justify-center shrink-0">
              <span class="material-symbols-outlined text-[18px]">psychology</span>
            </div>
            <div class="min-w-0 flex-1">
              <div class="flex items-center justify-between">
                <span class="text-xs font-bold text-text-main">Anthropic Compatible</span>
                {#if selectedType === 'anthropic-compatible'}
                  <span class="material-symbols-outlined text-[16px] text-purple-500">check_circle</span>
                {/if}
              </div>
              <p class="text-[11px] text-text-muted truncate">Claude, Anthropic Messages API</p>
            </div>
          </button>
        {/if}

        {#if allowedTypes.includes('custom-embedding')}
          <button
            type="button"
            role="radio"
            aria-checked={selectedType === 'custom-embedding'}
            onclick={() => selectType('custom-embedding')}
            class="flex items-center gap-3 p-3 rounded-xl border text-left transition-all cursor-pointer {selectedType === 'custom-embedding'
              ? 'border-brand-500 bg-brand-500/10 shadow-xs'
              : 'border-border bg-surface hover:bg-surface-2'}"
          >
            <div class="size-8 rounded-lg bg-brand-500/15 text-brand-500 flex items-center justify-center shrink-0">
              <span class="material-symbols-outlined text-[18px]">hub</span>
            </div>
            <div class="min-w-0 flex-1">
              <div class="flex items-center justify-between">
                <span class="text-xs font-bold text-text-main">Custom Embedding</span>
                {#if selectedType === 'custom-embedding'}
                  <span class="material-symbols-outlined text-[16px] text-brand-500">check_circle</span>
                {/if}
              </div>
              <p class="text-[11px] text-text-muted truncate">OpenAI-compatible /embeddings endpoints</p>
            </div>
          </button>
        {/if}
      </div>
    </div>

    <!-- 2. Quick Presets -->
    <div class="space-y-1.5">
      <span class="text-[11px] font-medium text-text-muted">Quick Presets:</span>
      <div class="flex flex-wrap gap-1.5">
        {#each PRESETS as preset}
          <button
            type="button"
            onclick={() => applyPreset(preset)}
            class="px-2.5 py-1 rounded-lg text-[11px] font-medium border border-border/80 bg-surface hover:bg-surface-2 text-text-main transition-colors cursor-pointer"
          >
            {preset.label}
          </button>
        {/each}
      </div>
    </div>

    <!-- 3. Primary Fields: Name & Base URL -->
    <div class="space-y-3 pt-1">
      <div>
        <label for="compat-node-name" class="block text-xs font-semibold text-text-main mb-1">
          Provider Name <span class="text-red-500">*</span>
        </label>
        <input
          id="compat-node-name"
          type="text"
          value={formName}
          oninput={(e) => handleNameChange((e.target as HTMLInputElement).value)}
          placeholder="e.g. OpenAI (Official), DeepSeek, Local vLLM"
          class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500 transition-colors"
          required
        />
        <p class="text-[10px] text-text-muted mt-0.5">{config.nameHint}</p>
      </div>

      {#if config.prefixRequired}
        <div>
          <label for="compat-node-required-prefix" class="block text-xs font-semibold text-text-main mb-1">
            Prefix <span class="text-red-500">*</span>
          </label>
          <input
            id="compat-node-required-prefix"
            type="text"
            bind:value={formPrefix}
            oninput={() => { userEditedPrefix = true; takeOverPrefix() }}
            placeholder={config.prefixPlaceholder}
            class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500 transition-colors"
            required
          />
          <p class="text-[10px] text-text-muted mt-0.5">{config.prefixHint}</p>
        </div>
      {/if}

      {#if selectedType !== 'custom-embedding' && (availabilityLoading || availabilityError || availability)}
        <div>
          {#if availabilityLoading}
            <p class="text-[11px] text-text-muted" role="status">Checking availability…</p>
          {:else if availabilityError}
            <p class="text-[11px] text-error" role="alert">{availabilityError}</p>
          {:else if availability}
            <ul class="flex flex-wrap gap-2 text-[11px]" aria-label="Name availability">
              {#each [availability.prefix, availability.urlSuffix] as field, i (i)}
                {#if field.value !== '' || field.status === 'automatic' || field.status === 'random'}
                  <li class="flex items-center gap-1.5">
                    {#if field.status === 'available'}
                      <Badge tone="success">{field.value}</Badge>
                      <span class="text-text-muted">available</span>
                    {:else if field.status === 'taken' || field.status === 'invalid'}
                      <Badge tone="error">{field.value}</Badge>
                      <span class="text-text-muted">{field.reason}</span>
                    {:else if field.status === 'automatic' || field.status === 'random'}
                      <span class="text-text-muted">{field.reason}</span>
                    {/if}
                  </li>
                {/if}
              {/each}
            </ul>
          {/if}
        </div>
      {/if}

      <div>
        <label for="compat-node-url" class="block text-xs font-semibold text-text-main mb-1">
          Base URL <span class="text-red-500">*</span>
        </label>
        <input
          id="compat-node-url"
          type="text"
          bind:value={formBaseUrl}
          placeholder="https://api.openai.com/v1"
          class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500 transition-colors"
          required
        />
        <p class="text-[10px] text-text-muted mt-0.5">Endpoint URL ending in <code>/v1</code> (e.g. <code>https://api.openai.com/v1</code> or <code>http://localhost:11434/v1</code>).</p>
      </div>
    </div>

    <!-- 4. Test & Verification (Optional) -->
    <div class="p-3 rounded-xl border border-border/70 bg-surface-2/40 space-y-2.5">
      <div class="flex items-center justify-between">
        <span class="text-xs font-semibold text-text-main flex items-center gap-1.5">
          <span class="material-symbols-outlined text-[15px] text-brand-500">verified</span>
          <span>Test Connection (Optional)</span>
        </span>
        <span class="text-[10px] text-text-muted">Verify before saving</span>
      </div>

      <div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
        <div>
          <label for="compat-check-key" class="block text-[10px] font-medium text-text-muted mb-0.5">API Key</label>
          <input
            id="compat-check-key"
            type="password"
            bind:value={checkKey}
            placeholder="sk-..."
            class="w-full px-2.5 py-1.5 text-xs rounded-lg border border-border bg-surface font-mono text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500"
          />
        </div>
        <div>
          <label for="compat-check-model" class="block text-[10px] font-medium text-text-muted mb-0.5">Model ID</label>
          <input
            id="compat-check-model"
            type="text"
            bind:value={checkModelId}
            placeholder={selectedType === 'anthropic-compatible' ? 'claude-3-5-sonnet-20241022' : 'gpt-4o'}
            class="w-full px-2.5 py-1.5 text-xs rounded-lg border border-border bg-surface text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500"
          />
        </div>
      </div>

      <div class="flex items-center gap-2">
        <Button
          size="sm"
          variant="secondary"
          onclick={handleCheck}
          disabled={!formBaseUrl.trim() || validating}
        >
          {validating ? 'Testing...' : 'Test Connection'}
        </Button>

        {#if validationResult}
          {#if validationResult.valid}
            <span class="inline-flex items-center gap-1 text-xs font-semibold text-emerald-600 dark:text-emerald-400">
              <span class="material-symbols-outlined text-[16px]">check_circle</span>
              <span>Connection Verified!</span>
            </span>
          {:else}
            <span class="inline-flex items-center gap-1 text-xs text-red-500 max-w-[200px] truncate" title={validationResult.error}>
              <span class="material-symbols-outlined text-[16px]">error</span>
              <span class="truncate">{validationResult.error || 'Connection Failed'}</span>
            </span>
          {/if}
        {/if}
      </div>
    </div>

    <!-- 5. Advanced Settings (Collapsible) -->
    <div class="border-t border-border/70 pt-2">
      <button
        type="button"
        onclick={() => (showAdvanced = !showAdvanced)}
        class="flex items-center justify-between w-full text-xs font-semibold text-text-muted hover:text-text-main py-1 cursor-pointer"
      >
        <span class="flex items-center gap-1.5">
          <span class="material-symbols-outlined text-[16px]">settings</span>
          <span>Advanced Settings (Model Prefix, API Type, Limits)</span>
        </span>
        <span class="material-symbols-outlined text-[16px] transition-transform duration-200 {showAdvanced ? 'rotate-180' : ''}">
          expand_more
        </span>
      </button>

      {#if showAdvanced}
        <div class="pt-3 space-y-3">
          <div>
            <label for="compat-node-prefix" class="block text-xs font-semibold text-text-main mb-1">
              Model Routing Prefix
            </label>
            <input
              id="compat-node-prefix"
              type="text"
              bind:value={formPrefix}
              oninput={() => { userEditedPrefix = true; takeOverPrefix() }}
              placeholder="e.g. openai, deepseek"
              class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main focus:outline-none focus:border-brand-500"
            />
            <p class="text-[10px] text-text-muted mt-0.5">
              Used in model strings (e.g. <code>{formPrefix || 'provider'}/model-id</code>). Auto-filled from name.
            </p>
          </div>

          <div>
            <label for="compat-node-suffix" class="block text-xs font-semibold text-text-main mb-1">
              Custom Provider ID Suffix (Optional)
            </label>
            <input
              id="compat-node-suffix"
              type="text"
              bind:value={formUrlSuffix}
              oninput={takeOverSuffix}
              placeholder="e.g. prod, backup"
              class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main focus:outline-none focus:border-brand-500"
            />
            <p class="text-[10px] text-text-muted mt-0.5">
              {composedID
                ? `Provider ID preview: ${composedID}`
                : `Optional. Leave blank to keep a randomized suffix for '${idLiteral}-<suffix>'.`}
            </p>
          </div>

          {#if selectedType === 'openai-compatible'}
            <div>
              <label for="compat-api-type" class="block text-xs font-semibold text-text-main mb-1">API Type</label>
              <select
                id="compat-api-type"
                bind:value={formApiType}
                class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500 cursor-pointer"
              >
                <option value="chat">Chat Completions (/v1/chat/completions)</option>
                <option value="responses">Responses API (/v1/responses)</option>
              </select>
            </div>
          {/if}

          <div>
            <label for="compat-custom-icon" class="block text-xs font-semibold text-text-main mb-1">
              Custom Icon URL (Optional)
            </label>
            <input
              id="compat-custom-icon"
              type="text"
              bind:value={formCustomIconUrl}
              placeholder="Leave blank to auto-detect HD/favicon from Base URL"
              class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500"
            />
            <p class="text-[10px] text-text-muted mt-0.5">
              Accepts https://... or /providers/... asset paths. Auto-detects when empty.
            </p>
          </div>

          <div class="space-y-2">
            <div>
              <label for="compat-rate-limit-mode" class="block text-xs font-semibold text-text-main mb-1">
                Rate limit cooldown
              </label>
              <select
                id="compat-rate-limit-mode"
                bind:value={formRateLimitMode}
                class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500 cursor-pointer"
              >
                <option value="">Default (provider)</option>
                <option value="account">Account-wide</option>
                <option value="model">Per model</option>
                <option value="off">Off (no cooldown)</option>
              </select>
              <p class="text-[10px] text-text-muted mt-0.5">
                Applied to this node's keys; per model avoids freezing sibling models.
              </p>
            </div>
            <div>
              <label for="compat-rate-limit-max" class="block text-xs font-semibold text-text-main mb-1">
                Max cooldown (seconds, 0 = default)
              </label>
              <input
                id="compat-rate-limit-max"
                type="number"
                min="0"
                max="3600"
                bind:value={formRateLimitMaxCooldownSec}
                class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500"
              />
            </div>
          </div>

          <div class="pt-1">
            <ProviderNodeLimitsField bind:draft={limitsDraft} />
          </div>
        </div>
      {/if}
    </div>

    <!-- Modal Footer Actions -->
    <div class="flex items-center justify-end gap-2 pt-2 border-t border-border/70">
      <Button onclick={onClose} variant="ghost">
        Cancel
      </Button>
      <Button
        type="button"
        onclick={handleSubmit}
        disabled={!canSubmit || submitting}
      >
        {submitting ? 'Creating Endpoint...' : 'Create Endpoint'}
      </Button>
    </div>
  </div>
</Modal>
