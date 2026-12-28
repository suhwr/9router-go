<script lang="ts">
  import { api, type GuardrailLog, type GuardrailPolicy } from '../../api/client'
  import { notifications as notify } from '../../lib/notifications'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import ConfirmModal from '../../lib/ui/ConfirmModal.svelte'
  import Toggle from '../../lib/ui/Toggle.svelte'
  import GuardrailEditor from './GuardrailEditor.svelte'
  import { ACTIONS, detectorLabel, parsePolicyConfig, SCOPES } from './guardrailPolicy'
  import LoadState from './LoadState.svelte'
  import { errorText, formatWhen } from './securityTabs'

  let policies = $state<GuardrailPolicy[] | null>(null)
  let error = $state('')
  let isOn = $state(true)
  let isSwitching = $state(false)
  let busyPolicy = $state('')
  let logs = $state<GuardrailLog[] | null>(null)
  let logError = $state('')
  // Names for the ids a policy or a log entry carries.
  let keyNames = $state<Record<string, string>>({})

  let isEditorOpen = $state(false)
  let editing = $state<GuardrailPolicy | null>(null)
  let pendingDelete = $state<GuardrailPolicy | null>(null)
  let isDeleting = $state(false)

  async function load() {
    error = ''
    try {
      const [list, settings] = await Promise.all([api.getGuardrailPolicies(), api.getSettings()])
      isOn = (settings as Record<string, unknown>).guardrailsEnabled !== false
      policies = list
    } catch (err) {
      error = errorText(err)
    }
  }

  async function loadLogs() {
    logError = ''
    try {
      logs = (await api.getGuardrailLogs(50)) ?? []
    } catch (err) {
      logError = errorText(err)
    }
  }

  $effect(() => {
    load()
    loadLogs()
    api
      .getApiKeys()
      .then((keys) => (keyNames = Object.fromEntries(keys.map((key) => [key.id, key.name]))))
      // Without the names the ids themselves are shown.
      .catch(() => {})
  })

  async function switchAll(next: boolean) {
    isSwitching = true
    try {
      await api.updateSettings({ guardrailsEnabled: next })
      isOn = next
      notify.success(next ? 'Guardrails are on' : 'Guardrails are paused')
    } catch (err) {
      notify.error(errorText(err))
    } finally {
      isSwitching = false
    }
  }

  async function switchPolicy(policy: GuardrailPolicy, enabled: boolean) {
    busyPolicy = policy.id
    try {
      await api.updateGuardrailPolicy(policy.id, {
        name: policy.name,
        scope: policy.scope,
        scopeId: policy.scopeId,
        config: policy.config,
        enabled,
      })
      await load()
    } catch (err) {
      notify.error(errorText(err))
    } finally {
      busyPolicy = ''
    }
  }

  async function remove() {
    if (!pendingDelete) return
    isDeleting = true
    try {
      await api.deleteGuardrailPolicy(pendingDelete.id)
      notify.success(`${pendingDelete.name} was deleted`)
      await load()
    } catch (err) {
      notify.error(errorText(err))
    } finally {
      pendingDelete = null
      isDeleting = false
    }
  }

  function openEditor(policy: GuardrailPolicy | null) {
    editing = policy
    isEditorOpen = true
  }

  function appliesTo(policy: GuardrailPolicy): string {
    if (policy.scope === 'global') return 'Every request'
    const name = policy.scope === 'apikey' ? (keyNames[policy.scopeId] ?? policy.scopeId) : policy.scopeId
    return `${SCOPES.find((scope) => scope.id === policy.scope)?.label ?? policy.scope}: ${name}`
  }

  const actionOf = (id: string) => ACTIONS.find((action) => action.id === id)

  /** What the matched detectors were, e.g. "pii, secrets". */
  function detectorNames(ids: string): string {
    return ids.split(',').map((id) => detectorLabel(id.trim())).join(', ')
  }
</script>

<Card title="Guardrails" subtitle="Check prompts and answers for personal data, secrets and prompt injection">
  {#snippet action()}
    <Toggle checked={isOn} disabled={isSwitching || !policies} label="Guardrails on" onChange={switchAll} />
  {/snippet}
  {#if !isOn}
    <p class="text-sm text-amber-700 dark:text-amber-400">Paused. No policy is applied until you switch this on.</p>
  {:else if policies?.length === 0}
    <p class="text-sm text-text-muted">Nothing is checked yet, because there is no policy.</p>
  {:else}
    <p class="text-sm text-text-muted">When several policies match a request, only the most specific one applies.</p>
  {/if}
</Card>

<Card title="Policies" subtitle="What to look for, where, and what to do about it">
  {#snippet action()}
    <Button onclick={() => openEditor(null)}>New policy</Button>
  {/snippet}

  {#if !policies}
    <LoadState {error} onretry={load} />
  {:else if policies.length === 0}
    <p class="text-sm text-text-muted">No policies. Create one to start checking requests.</p>
  {:else}
    <ul class="divide-y divide-border-subtle" class:opacity-60={!isOn}>
      {#each policies as policy (policy.id)}
        {@const config = parsePolicyConfig(policy.config)}
        <li class="flex flex-col gap-3 py-4 first:pt-0 last:pb-0 sm:flex-row sm:items-center sm:justify-between">
          <div class="flex min-w-0 items-start gap-3">
            <Toggle
              size="sm"
              checked={policy.enabled}
              disabled={busyPolicy === policy.id}
              label={`${policy.name} on`}
              onChange={(next) => switchPolicy(policy, next)}
            />
            <div class="min-w-0">
              <p class="break-words text-sm font-medium text-text-main">{policy.name}</p>
              <p class="mt-0.5 break-words text-xs text-text-muted">{appliesTo(policy)}</p>
              <p class="mt-0.5 text-xs text-text-muted">Looks for: {config.detectors.map(detectorLabel).join(', ')}</p>
            </div>
          </div>
          <div class="flex shrink-0 items-center gap-2 pl-12 sm:pl-0">
            <Badge tone={actionOf(config.action)?.tone}>{actionOf(config.action)?.label ?? config.action}</Badge>
            <Button variant="outline" size="sm" title={`Edit ${policy.name}`} onclick={() => openEditor(policy)}>Edit</Button>
            <Button variant="ghost" size="sm" title={`Delete ${policy.name}`} onclick={() => (pendingDelete = policy)}>Delete</Button>
          </div>
        </li>
      {/each}
    </ul>
  {/if}
</Card>

<Card title="Recent matches" subtitle="The matched text itself is never stored">
  {#snippet action()}
    <Button variant="outline" size="sm" onclick={loadLogs}>Refresh</Button>
  {/snippet}
  {#if !logs}
    <LoadState error={logError} onretry={loadLogs} />
  {:else if logs.length === 0}
    <p class="text-sm text-text-muted">No policy has matched anything yet.</p>
  {:else}
    <ul class="max-h-[28rem] divide-y divide-border-subtle overflow-y-auto custom-scrollbar">
      {#each logs as log (log.id)}
        <li class="flex items-start justify-between gap-3 py-3 pr-2">
          <div class="min-w-0">
            <p class="text-sm text-text-main">
              {detectorNames(log.detector)} in {log.direction === 'outbound' ? 'an answer' : 'a prompt'}
            </p>
            <p class="mt-0.5 break-words text-xs text-text-muted">
              {[formatWhen(log.createdAt), log.model, log.provider, log.apiKeyId && (keyNames[log.apiKeyId] ?? log.apiKeyId)]
                .filter(Boolean)
                .join(', ')}
            </p>
          </div>
          <Badge size="sm" tone={actionOf(log.action)?.tone}>{actionOf(log.action)?.done ?? log.action}</Badge>
        </li>
      {/each}
    </ul>
  {/if}
</Card>

{#if isEditorOpen}
  <GuardrailEditor policy={editing} {keyNames} onclose={() => (isEditorOpen = false)} onsaved={load} />
{/if}

<ConfirmModal
  isOpen={!!pendingDelete}
  title="Delete this policy?"
  message={`"${pendingDelete?.name ?? ''}" stops applying at once. To keep it for later, switch it off instead.`}
  confirmText="Delete policy"
  loading={isDeleting}
  onClose={() => (pendingDelete = null)}
  onConfirm={remove}
/>
