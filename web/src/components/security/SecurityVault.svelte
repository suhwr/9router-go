<script lang="ts">
  import { api, type VaultStatus } from '../../api/client'
  import { copyToClipboard } from '../../lib/clipboard'
  import { notifications as notify } from '../../lib/notifications'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import ConfirmModal from '../../lib/ui/ConfirmModal.svelte'
  import Input from '../../lib/ui/Input.svelte'
  import LoadState from './LoadState.svelte'
  import { errorText } from './securityTabs'

  let vault = $state<VaultStatus | null>(null)
  let error = $state('')
  let newKey = $state('')
  let rotateError = $state('')
  let isRotating = $state(false)
  let isConfirming = $state(false)
  // The key a rotation just applied, kept on screen until it is saved.
  let rotatedKey = $state('')

  async function load() {
    error = ''
    try {
      vault = await api.getVaultStatus()
    } catch (err) {
      error = errorText(err)
    }
  }

  $effect(() => {
    load()
  })

  function generate() {
    newKey = btoa(String.fromCharCode(...crypto.getRandomValues(new Uint8Array(32))))
    rotateError = ''
  }

  async function rotate() {
    isRotating = true
    rotateError = ''
    try {
      await api.rotateVault(newKey.trim())
      rotatedKey = newKey.trim()
      newKey = ''
      notify.success('The master key was changed')
      await load()
    } catch (err) {
      rotateError = errorText(err)
    } finally {
      isRotating = false
      isConfirming = false
    }
  }

  async function copy(text: string) {
    if (await copyToClipboard(text)) notify.success('Master key copied')
    else notify.error('Copying failed. Select the key and copy it by hand.')
  }
</script>

<div class="grid grid-cols-1 items-start gap-5 lg:grid-cols-2">
  <Card title="Stored credentials" subtitle="Provider keys and tokens in the database">
    {#snippet action()}
      {#if vault}
        <Badge tone={vault.enabled ? 'success' : 'danger'} dot>{vault.enabled ? 'Encrypted' : 'Not encrypted'}</Badge>
      {/if}
    {/snippet}

    {#if !vault}
      <LoadState {error} onretry={load} />
    {:else}
      <dl class="space-y-3 text-sm">
        <div class="flex justify-between gap-4">
          <dt class="text-text-muted">Encrypted accounts</dt>
          <dd class="font-semibold tabular-nums text-text-main">{vault.sealedCount}</dd>
        </div>
        <div class="flex justify-between gap-4">
          <dt class="text-text-muted">Still readable</dt>
          <dd class="font-semibold tabular-nums {vault.plaintextCount ? 'text-amber-700 dark:text-amber-400' : 'text-text-main'}">{vault.plaintextCount}</dd>
        </div>
        <div class="flex justify-between gap-4">
          <dt class="text-text-muted">Master key</dt>
          <dd class="text-right text-text-main">
            {#if !vault.enabled}Not set{:else if vault.keyInFile}In the data folder{:else}In <code>ROUTER_MASTER_KEY</code>{/if}
          </dd>
        </div>
      </dl>
      {#if !vault.enabled}
        <p class="mt-4 text-sm text-amber-700 dark:text-amber-400">
          Set <code>ROUTER_MASTER_KEY</code> to a base64 key of 32 bytes and restart the gateway.
        </p>
      {:else if vault.keyInFile}
        <p class="mt-4 text-sm text-text-muted">
          A copy of the data folder contains the key too. Move it to <code>ROUTER_MASTER_KEY</code> to keep them apart.
        </p>
      {/if}
    {/if}
  </Card>

  {#if vault?.enabled}
    <Card title="Change the master key" subtitle="Needed when somebody else may have seen it">
      {#if rotatedKey}
        <div class="space-y-3">
          {#if vault.keyInFile}
            <p class="text-sm text-text-muted">The new key is saved in the data folder. Keep a copy somewhere else.</p>
          {:else}
            <p role="alert" class="text-sm font-medium text-amber-700 dark:text-amber-400">
              Before the next restart, put this key in ROUTER_MASTER_KEY. With the old one the gateway cannot open any credential.
            </p>
          {/if}
          <code class="block break-all rounded-[10px] bg-surface-2 px-3 py-2 text-xs text-text-main select-all">{rotatedKey}</code>
          <div class="flex gap-2">
            <Button variant="outline" onclick={() => copy(rotatedKey)}>Copy key</Button>
            <Button variant="ghost" onclick={() => (rotatedKey = '')}>I saved it</Button>
          </div>
        </div>
      {:else}
        <form
          class="space-y-4"
          onsubmit={(e) => {
            e.preventDefault()
            if (newKey.trim()) isConfirming = true
          }}
        >
          <Input id="rotate-key" label="New key" placeholder="base64, 32 bytes" bind:value={newKey} error={rotateError} inputClass="font-code" />
          <div class="flex flex-wrap gap-2">
            <Button variant="outline" onclick={generate}>Generate</Button>
            <Button type="submit" disabled={!newKey.trim()}>Change key</Button>
          </div>
        </form>
      {/if}
    </Card>
  {/if}
</div>

<ConfirmModal
  isOpen={isConfirming}
  title="Change the master key?"
  message={vault?.keyInFile
    ? 'Every stored credential and backup moves to the new key.'
    : 'Every stored credential and backup moves to the new key. You must then update ROUTER_MASTER_KEY on the server before it restarts.'}
  confirmText="Change key"
  loading={isRotating}
  onClose={() => (isConfirming = false)}
  onConfirm={rotate}
/>
