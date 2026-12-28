<script lang="ts">
  import { untrack } from 'svelte'
  import { api, type GuardrailPolicy } from '../../api/client'
  import { notifications as notify } from '../../lib/notifications'
  import Button from '../../lib/ui/Button.svelte'
  import Input from '../../lib/ui/Input.svelte'
  import Modal from '../../lib/ui/Modal.svelte'
  import { ACTIONS, DETECTORS, parsePolicyConfig, SCOPES } from './guardrailPolicy'
  import { errorText } from './securityTabs'

  let {
    policy,
    keyNames,
    onclose,
    onsaved
  }: {
    policy: GuardrailPolicy | null
    keyNames: Record<string, string>
    onclose: () => void
    onsaved: () => Promise<void>
  } = $props()

  // The editor is mounted anew for every policy, so it only reads it once.
  const original = untrack(() => policy)
  const config = parsePolicyConfig(original?.config ?? '{"detectors":["pii"]}')

  let name = $state(original?.name ?? '')
  let scope = $state(original?.scope ?? 'global')
  let scopeId = $state(original?.scopeId ?? '')
  let detectors = $state(config.detectors)
  let action = $state(config.action)
  let patterns = $state(config.customPatterns)
  let draft = $state({ name: '', regex: '', replacement: '' })
  let error = $state('')
  let isSaving = $state(false)

  // Targets to choose from, by scope. A failed read leaves the field free text.
  let providers = $state<string[]>([])
  let models = $state<string[]>([])
  let combos = $state<string[]>([])

  $effect(() => {
    api.getConnections().then((list) => (providers = [...new Set(list.map((c) => c.provider))].sort())).catch(() => {})
    api.getRoutableModels().then((res) => (models = res.models ?? [])).catch(() => {})
    api.getCombos().then((list: { name: string }[]) => (combos = list.map((c) => c.name).sort())).catch(() => {})
  })

  const targets = $derived(
    scope === 'provider' ? providers
      : scope === 'chain' ? combos
      : scope === 'model' ? models.filter((id) => !combos.includes(id))
      : []
  )
  const actionHint = $derived(ACTIONS.find((option) => option.id === action)?.hint ?? '')

  const selectClass =
    'w-full rounded-[10px] border border-transparent bg-surface-2 px-3 py-2.5 text-[16px] sm:text-sm text-text-main focus:border-brand-500/40 focus:outline-none focus:ring-2 focus:ring-brand-500/30 cursor-pointer'

  function toggleDetector(id: string) {
    detectors = detectors.includes(id) ? detectors.filter((d) => d !== id) : [...detectors, id]
  }

  function addPattern() {
    if (!draft.regex.trim()) return
    patterns = [
      ...patterns,
      {
        name: draft.name.trim() || 'custom',
        regex: draft.regex.trim(),
        replacement: draft.replacement.trim() || undefined,
      },
    ]
    draft = { name: '', regex: '', replacement: '' }
  }

  function problem(): string {
    if (!name.trim()) return 'Give the policy a name.'
    if (scope !== 'global' && !scopeId.trim()) return 'Choose what the policy applies to.'
    if (detectors.length === 0) return 'Choose at least one thing to look for.'
    if (detectors.includes('custom') && patterns.length === 0) return 'Add at least one pattern, or switch Custom pattern off.'
    return ''
  }

  async function save() {
    if (detectors.includes('custom')) addPattern()
    error = problem()
    if (error) return
    isSaving = true
    const payload = {
      name: name.trim(),
      scope,
      scopeId: scope === 'global' ? '' : scopeId.trim(),
      enabled: original?.enabled ?? true,
      config: JSON.stringify({
        detectors,
        action,
        ...(detectors.includes('custom') ? { customPatterns: patterns } : {}),
      }),
    }
    try {
      if (original) await api.updateGuardrailPolicy(original.id, payload)
      else await api.createGuardrailPolicy(payload)
    } catch (err) {
      error = errorText(err)
      return
    } finally {
      isSaving = false
    }
    notify.success(original ? 'Policy saved' : 'Policy created')
    onclose()
    await onsaved()
  }
</script>

<Modal isOpen title={original ? 'Edit guardrail policy' : 'New guardrail policy'} size="lg" onClose={onclose}>
  <form
    id="guardrail-policy-form"
    class="space-y-5"
    onsubmit={(e) => {
      e.preventDefault()
      save()
    }}
  >
    <Input id="policy-name" label="Name" placeholder="Mask personal data" bind:value={name} />

    <div class="grid grid-cols-1 gap-4 sm:grid-cols-2">
      <div class="flex flex-col gap-1.5">
        <label for="policy-scope" class="text-sm font-medium text-text-main">Applies to</label>
        <select id="policy-scope" bind:value={scope} onchange={() => (scopeId = '')} class={selectClass}>
          {#each SCOPES as option (option.id)}
            <option value={option.id}>{option.label}</option>
          {/each}
        </select>
      </div>
      {#if scope === 'apikey'}
        <div class="flex flex-col gap-1.5">
          <label for="policy-scope-id" class="text-sm font-medium text-text-main">Which key</label>
          <select id="policy-scope-id" bind:value={scopeId} class={selectClass}>
            <option value="" disabled>Choose a key</option>
            {#if scopeId && !keyNames[scopeId]}<option value={scopeId}>{scopeId}</option>{/if}
            {#each Object.entries(keyNames) as [id, label] (id)}
              <option value={id}>{label}</option>
            {/each}
          </select>
        </div>
      {:else if scope !== 'global'}
        <div class="flex flex-col gap-1.5">
          <label for="policy-scope-id" class="text-sm font-medium text-text-main">
            Which {scope === 'chain' ? 'combo' : scope}
          </label>
          <input
            id="policy-scope-id"
            list="policy-targets"
            autocomplete="off"
            placeholder="Type or choose from the list"
            bind:value={scopeId}
            class="{selectClass} cursor-text"
          />
          <datalist id="policy-targets">
            {#each targets as target (target)}<option value={target}></option>{/each}
          </datalist>
        </div>
      {/if}
    </div>

    <fieldset>
      <legend class="mb-1.5 text-sm font-medium text-text-main">Look for</legend>
      <div class="flex flex-wrap gap-2">
        {#each DETECTORS as detector (detector.id)}
          <button
            type="button"
            onclick={() => toggleDetector(detector.id)}
            title={detector.hint}
            aria-pressed={detectors.includes(detector.id)}
            class="min-h-11 rounded-[10px] border px-3 py-1.5 text-sm transition-colors cursor-pointer sm:min-h-0 {detectors.includes(detector.id)
              ? 'border-brand-500/50 bg-brand-500/10 text-brand-600 dark:text-brand-400'
              : 'border-border bg-surface-2 text-text-muted hover:text-text-main'}"
          >
            {detector.label}
          </button>
        {/each}
      </div>
    </fieldset>

    {#if detectors.includes('custom')}
      <div class="space-y-3">
        {#if patterns.length}
          <ul class="divide-y divide-border-subtle">
            {#each patterns as pattern, index (index)}
              <li class="flex items-center justify-between gap-3 py-2">
                <div class="min-w-0">
                  <p class="truncate text-sm text-text-main">{pattern.name}</p>
                  <p class="truncate font-code text-xs text-text-muted" title={pattern.regex}>{pattern.regex}</p>
                </div>
                <Button variant="ghost" size="sm" title={`Remove ${pattern.name}`} onclick={() => (patterns = patterns.filter((_, i) => i !== index))}>
                  Remove
                </Button>
              </li>
            {/each}
          </ul>
        {/if}
        <Input id="custom-regex" label="Regular expression" placeholder={'EMP-[0-9]{6}'} bind:value={draft.regex} inputClass="font-code" />
        <div class="grid grid-cols-1 gap-3 sm:grid-cols-2">
          <Input id="custom-name" label="Pattern name" placeholder="Employee number" bind:value={draft.name} />
          <Input id="custom-replacement" label="Replace with (optional)" placeholder="[REDACTED]" bind:value={draft.replacement} />
        </div>
        <Button variant="outline" size="sm" disabled={!draft.regex.trim()} onclick={addPattern}>Add pattern</Button>
      </div>
    {/if}

    <div class="flex flex-col gap-1.5">
      <label for="policy-action" class="text-sm font-medium text-text-main">When found</label>
      <select id="policy-action" bind:value={action} class={selectClass}>
        {#each ACTIONS as option (option.id)}
          <option value={option.id}>{option.label}</option>
        {/each}
      </select>
      <p class="text-xs text-text-muted">{actionHint}</p>
    </div>
  </form>

  {#snippet footer()}
    <!-- Next to the button that caused it: the form above may be scrolled away. -->
    {#if error}<p role="alert" class="mr-auto text-sm text-red-700 dark:text-red-400">{error}</p>{/if}
    <Button variant="ghost" onclick={onclose} disabled={isSaving}>Cancel</Button>
    <Button loading={isSaving} disabled={isSaving} onclick={save}>{original ? 'Save changes' : 'Create policy'}</Button>
  {/snippet}
</Modal>
