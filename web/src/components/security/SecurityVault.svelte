<script lang="ts">
  import { api, type VaultStatus } from '../../api/client'
  import Badge from '../../lib/ui/Badge.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import LoadState from './LoadState.svelte'
  import { errorText } from './securityTabs'

  let vault = $state<VaultStatus | null>(null)
  let error = $state('')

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

  <Card title="Changes made on the server" subtitle="The dashboard cannot do these, whoever is signed in">
    <dl class="space-y-4 text-sm">
      <div>
        <dt class="font-medium text-text-main">Replace the master key</dt>
        <dd class="mt-1 text-text-muted">
          Stop the gateway, then run
          <code class="mt-1.5 block overflow-x-auto rounded-[10px] bg-surface-2 px-3 py-2 text-xs text-text-main select-all">9router-go rotate-key{vault && !vault.keyInFile ? ' --env-file <file with ROUTER_MASTER_KEY>' : ''}</code>
        </dd>
      </div>
      <div>
        <dt class="font-medium text-text-main">Send stored keys to a new address, change who may sign in, or restore a readable backup</dt>
        <dd class="mt-1 text-text-muted">
          This command lets the dashboard do it for 15 minutes
          <code class="mt-1.5 block overflow-x-auto rounded-[10px] bg-surface-2 px-3 py-2 text-xs text-text-main select-all">9router-go allow-web-changes</code>
        </dd>
      </div>
    </dl>
  </Card>
</div>
