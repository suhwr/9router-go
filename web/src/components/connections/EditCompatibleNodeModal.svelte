<script lang="ts">
  import Button from '../../lib/ui/Button.svelte'
  import Modal from '../../lib/ui/Modal.svelte'
  import { api, type ProviderNode, type ProviderNodeLimits, type ProviderNodeLimitsPatch } from '../../api/client'
  import { nodeFormSeed } from './nodeFormSeed'
  import ProviderIcon from './ProviderIcon.svelte'
  import ProviderNodeLimitsField from './ProviderNodeLimitsField.svelte'
  import { nodeLimitsDraftOf, nodeLimitsPatchOf, type NodeLimitsDraft } from '../../lib/node-limits'

  interface Props {
    isOpen: boolean
    node?: ProviderNode | null
    isAnthropic?: boolean
    onClose: () => void
    onSave: (data: {
      name: string
      prefix: string
      apiType?: string
      baseUrl: string
      urlSuffix: string
      customIconUrl: string
      rateLimitMode: string
      rateLimitMaxCooldownSec: number
      limits: ProviderNodeLimitsPatch
    }) => Promise<void> | void
    onLimitsSaved?: (limits: ProviderNodeLimits) => void
    onIconDetected?: (node: ProviderNode) => void
  }

  let { isOpen, node = null, isAnthropic = false, onClose, onSave, onLimitsSaved, onIconDetected }: Props = $props()

  let formName = $state('')
  let formPrefix = $state('')
  let formUrlSuffix = $state('')
  let formApiType = $state<'chat' | 'responses'>('chat')
  let formBaseUrl = $state('')
  let formCustomIconUrl = $state('')
  let formRateLimitMode = $state('')
  let formRateLimitMaxCooldownSec = $state<number>(0)
  let detectedIconUrl = $state<string | null>(null)
  let detectingIcon = $state(false)
  let iconDetectMsg = $state('')
  let checkKey = $state('')
  let checkModelId = $state('')
  let validating = $state(false)
  let validation = $state<'success' | 'failed' | null>(null)
  let saving = $state(false)
  let showAdvanced = $state(false)
  let limitsDraft = $state<NodeLimitsDraft>(nodeLimitsDraftOf(null))
  let limitsError = $state('')
  let limitsAfterReset = $state<ProviderNodeLimits | null>(null)

  let seededNodeId: string | null = null
  let wasOpen = false

  $effect(() => {
    const open = isOpen
    const id = node?.id ?? null
    const shouldSeed = open && !!node && (!wasOpen || id !== seededNodeId)
    wasOpen = open
    if (!shouldSeed || !node) return

    seededNodeId = id
    const seed = nodeFormSeed(node, isAnthropic)
    formName = seed.name
    formPrefix = seed.prefix
    formUrlSuffix = seed.urlSuffix
    formApiType = seed.apiType
    formBaseUrl = seed.baseUrl
    formCustomIconUrl = seed.customIconUrl
    formRateLimitMode = node.rateLimitMode || ''
    formRateLimitMaxCooldownSec = node.rateLimitMaxCooldownSec ?? 0
    detectedIconUrl = node.iconUrl || null
    detectingIcon = false
    iconDetectMsg = ''
    checkKey = ''
    checkModelId = ''
    validation = null
    saving = false
    showAdvanced = false
    limitsDraft = nodeLimitsDraftOf(node.limits ?? null)
    limitsError = ''
    limitsAfterReset = null
  })

  let previewIconUrl = $derived(formCustomIconUrl.trim() || detectedIconUrl || null)
  let baseUrlEdited = $derived(!!node && formBaseUrl.trim() !== (node.baseUrl || '').trim())
  let saveDisabled = $derived(saving || !formName.trim() || !formBaseUrl.trim())

  async function handleDetectIcon() {
    if (!node || detectingIcon) return
    detectingIcon = true
    iconDetectMsg = ''
    try {
      const res = await api.detectProviderNodeIcon(node.id)
      if (res?.node) {
        detectedIconUrl = res.node.iconUrl || null
        if (res.detected && formCustomIconUrl.trim()) {
          formCustomIconUrl = ''
        }
        onIconDetected?.(res.node)
      }
      if (res?.detected) {
        iconDetectMsg = res.source === 'catalog' ? 'Matched built-in HD brand icon' : 'Detected icon from endpoint website'
      } else {
        iconDetectMsg = 'No custom icon found; using default icon'
      }
    } catch (err) {
      iconDetectMsg = err instanceof Error ? err.message : 'Icon detection failed'
    } finally {
      detectingIcon = false
    }
  }

  async function handleValidate() {
    if (!formBaseUrl.trim()) return
    validating = true
    try {
      const res = await api.validateProviderNode({
        baseUrl: formBaseUrl.trim(),
        apiKey: checkKey.trim(),
        type: isAnthropic ? 'anthropic-compatible' : 'openai-compatible',
        modelId: checkModelId.trim() || undefined,
      })
      validation = res.valid ? 'success' : 'failed'
    } catch {
      validation = 'failed'
    } finally {
      validating = false
    }
  }

  async function handleSubmit() {
    if (saveDisabled) return
    saving = true
    limitsError = ''
    try {
      const payload: {
        name: string
        prefix: string
        apiType?: string
        baseUrl: string
        urlSuffix: string
        customIconUrl: string
        rateLimitMode: string
        rateLimitMaxCooldownSec: number
        limits: ProviderNodeLimitsPatch
      } = {
        name: formName.trim(),
        prefix: formPrefix.trim(),
        baseUrl: formBaseUrl.trim(),
        urlSuffix: formUrlSuffix.trim(),
        customIconUrl: formCustomIconUrl.trim(),
        rateLimitMode: formRateLimitMode,
        rateLimitMaxCooldownSec: Number(formRateLimitMaxCooldownSec) || 0,
        limits: nodeLimitsPatchOf(limitsDraft),
      }
      if (!isAnthropic) payload.apiType = formApiType
      await onSave(payload)
    } catch (err) {
      limitsError = err instanceof Error ? err.message : String(err)
    } finally {
      saving = false
    }
  }
</script>

{#if node}
  <Modal {isOpen} title={`Edit ${isAnthropic ? 'Anthropic' : 'OpenAI'} Compatible`} {onClose}>
    <div class="flex flex-col gap-4">
      <!-- 1. Core Fields -->
      <div class="space-y-3">
        <div class="flex items-center justify-between gap-3 p-2.5 rounded-xl border border-border/70 bg-surface-2/40">
          <div class="flex items-center gap-2.5 min-w-0">
            <ProviderIcon id={node.id} apiType={formApiType} iconUrl={previewIconUrl} size="md" />
            <div class="min-w-0">
              <div class="text-xs font-semibold text-text-main">Provider Icon</div>
              <p class="text-[10px] text-text-muted truncate">
                {iconDetectMsg || (baseUrlEdited ? 'Save changes to detect icon for new Base URL' : formCustomIconUrl.trim() ? 'Using custom icon URL' : previewIconUrl ? 'Auto-detected icon active' : 'Using default fallback icon')}
              </p>
            </div>
          </div>
          <Button
            size="sm"
            variant="secondary"
            onclick={handleDetectIcon}
            disabled={detectingIcon || !formBaseUrl.trim() || baseUrlEdited}
          >
            {detectingIcon ? 'Detecting...' : 'Detect Icon'}
          </Button>
        </div>

        <div>
          <label for="edit-node-name" class="block text-xs font-semibold text-text-main mb-1">
            Provider Name <span class="text-red-500">*</span>
          </label>
          <input
            id="edit-node-name"
            type="text"
            bind:value={formName}
            placeholder={`${isAnthropic ? 'Anthropic' : 'OpenAI'} Endpoint`}
            class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500"
            required
          />
        </div>

        <div>
          <label for="edit-node-baseurl" class="block text-xs font-semibold text-text-main mb-1">
            Base URL <span class="text-red-500">*</span>
          </label>
          <input
            id="edit-node-baseurl"
            type="text"
            bind:value={formBaseUrl}
            placeholder={isAnthropic ? 'https://api.anthropic.com/v1' : 'https://api.openai.com/v1'}
            class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main focus:outline-none focus:border-brand-500"
            required
          />
        </div>
      </div>

      <!-- 2. Test Connection Box -->
      <div class="p-3 rounded-xl border border-border/70 bg-surface-2/40 space-y-2.5">
        <div class="flex items-center justify-between">
          <span class="text-xs font-semibold text-text-main flex items-center gap-1.5">
            <span class="material-symbols-outlined text-[15px] text-brand-500">verified</span>
            <span>Test Connection</span>
          </span>
          <span class="text-[10px] text-text-muted">Test new endpoint settings</span>
        </div>

        <div class="grid grid-cols-1 sm:grid-cols-2 gap-2">
          <div>
            <label for="edit-check-key" class="block text-[10px] font-medium text-text-muted mb-0.5">API Key</label>
            <input
              id="edit-check-key"
              type="password"
              bind:value={checkKey}
              placeholder="sk-..."
              class="w-full px-2.5 py-1.5 text-xs rounded-lg border border-border bg-surface font-mono text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500"
            />
          </div>
          <div>
            <label for="edit-check-model" class="block text-[10px] font-medium text-text-muted mb-0.5">Model ID</label>
            <input
              id="edit-check-model"
              type="text"
              bind:value={checkModelId}
              placeholder={isAnthropic ? 'claude-3-5-sonnet-20241022' : 'gpt-4o'}
              class="w-full px-2.5 py-1.5 text-xs rounded-lg border border-border bg-surface text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500"
            />
          </div>
        </div>

        <div class="flex items-center gap-2">
          <Button
            size="sm"
            variant="secondary"
            onclick={handleValidate}
            disabled={!formBaseUrl.trim() || validating}
          >
            {validating ? 'Testing...' : 'Test Connection'}
          </Button>

          {#if validation}
            {#if validation === 'success'}
              <span class="inline-flex items-center gap-1 text-xs font-semibold text-emerald-600 dark:text-emerald-400">
                <span class="material-symbols-outlined text-[16px]">check_circle</span>
                <span>Connection Verified!</span>
              </span>
            {:else}
              <span class="inline-flex items-center gap-1 text-xs text-red-500">
                <span class="material-symbols-outlined text-[16px]">error</span>
                <span>Connection Failed</span>
              </span>
            {/if}
          {/if}
        </div>
      </div>

      <!-- 3. Advanced Settings (Collapsible) -->
      <div class="border-t border-border/70 pt-2">
        <button
          type="button"
          onclick={() => (showAdvanced = !showAdvanced)}
          class="flex items-center justify-between w-full text-xs font-semibold text-text-muted hover:text-text-main py-1 cursor-pointer"
        >
          <span class="flex items-center gap-1.5">
            <span class="material-symbols-outlined text-[16px]">settings</span>
            <span>Advanced Settings (Prefix, URL Suffix, Limits)</span>
          </span>
          <span class="material-symbols-outlined text-[16px] transition-transform duration-200 {showAdvanced ? 'rotate-180' : ''}">
            expand_more
          </span>
        </button>

        {#if showAdvanced}
          <div class="pt-3 space-y-3">
            <div>
              <label for="edit-node-prefix" class="block text-xs font-semibold text-text-main mb-1">
                Model Routing Prefix
              </label>
              <input
                id="edit-node-prefix"
                type="text"
                bind:value={formPrefix}
                placeholder={isAnthropic ? 'ac-prod' : 'oc-prod'}
                class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main focus:outline-none focus:border-brand-500"
              />
              <p class="text-[10px] text-text-muted mt-0.5">
                Prefix for model IDs (e.g. <code>{formPrefix}/model-name</code>).
              </p>
            </div>

            <div>
              <label for="edit-node-suffix" class="block text-xs font-semibold text-text-main mb-1">
                Provider ID Suffix
              </label>
              <input
                id="edit-node-suffix"
                type="text"
                bind:value={formUrlSuffix}
                placeholder="e.g. prod, backup"
                class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main focus:outline-none focus:border-brand-500"
              />
            </div>

            {#if !isAnthropic}
              <div>
                <label for="edit-node-apitype" class="block text-xs font-semibold text-text-main mb-1">API Type</label>
                <select
                  id="edit-node-apitype"
                  bind:value={formApiType}
                  class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500 cursor-pointer"
                >
                  <option value="chat">Chat Completions (/v1/chat/completions)</option>
                  <option value="responses">Responses API (/v1/responses)</option>
                </select>
              </div>
            {/if}

            <div>
              <div class="flex items-center justify-between mb-1">
                <label for="edit-node-iconurl" class="block text-xs font-semibold text-text-main">
                  Custom Icon URL (Optional)
                </label>
                {#if formCustomIconUrl.trim()}
                  <button
                    type="button"
                    onclick={() => (formCustomIconUrl = '')}
                    class="text-[10px] font-medium text-brand-500 hover:underline cursor-pointer"
                  >
                    Reset to Auto
                  </button>
                {/if}
              </div>
              <input
                id="edit-node-iconurl"
                type="text"
                bind:value={formCustomIconUrl}
                placeholder="Leave blank to auto-detect HD/favicon from Base URL"
                class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface font-mono text-text-main placeholder:text-text-muted focus:outline-none focus:border-brand-500"
              />
            </div>

            <div class="space-y-2">
              <div>
                <label for="edit-node-rate-limit-mode" class="block text-xs font-semibold text-text-main mb-1">
                  Rate limit cooldown
                </label>
                <select
                  id="edit-node-rate-limit-mode"
                  bind:value={formRateLimitMode}
                  class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500 cursor-pointer"
                >
                  <option value="">Default (provider)</option>
                  <option value="account">Account-wide</option>
                  <option value="model">Per model</option>
                  <option value="off">Off (no cooldown)</option>
                </select>
                <p class="text-[10px] text-text-muted mt-0.5">
                  Applied to attached keys; per model avoids freezing sibling models.
                </p>
              </div>
              <div>
                <label for="edit-node-rate-limit-max" class="block text-xs font-semibold text-text-main mb-1">
                  Max cooldown (seconds, 0 = default)
                </label>
                <input
                  id="edit-node-rate-limit-max"
                  type="number"
                  min="0"
                  max="3600"
                  bind:value={formRateLimitMaxCooldownSec}
                  class="w-full px-3 py-2 text-xs rounded-lg border border-border bg-surface text-text-main focus:outline-none focus:border-brand-500"
                />
              </div>
            </div>

            <div class="pt-1">
              <ProviderNodeLimitsField
                bind:draft={limitsDraft}
                usage={limitsAfterReset ?? node.limits ?? null}
                nodeId={node.id}
                onReset={(limits) => {
                  limitsAfterReset = limits
                  onLimitsSaved?.(limits)
                }}
              />
            </div>
          </div>
        {/if}
      </div>

      {#if limitsError}
        <p class="text-xs text-red-500" role="alert">{limitsError}</p>
      {/if}

      <!-- Modal Footer -->
      <div class="flex items-center justify-end gap-2 pt-2 border-t border-border/70">
        <Button onclick={onClose} variant="ghost">Cancel</Button>
        <Button onclick={handleSubmit} disabled={saveDisabled}>
          {saving ? 'Saving...' : 'Save Changes'}
        </Button>
      </div>
    </div>
  </Modal>
{/if}
