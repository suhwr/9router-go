<script lang="ts">
  import { PauseCircle } from 'lucide-svelte'
  import type { ProviderConnection } from '../../api/client'
  import type { ProviderCatalogItem } from '../../lib/providers'
  import Badge from '../../lib/ui/Badge.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import Toggle from '../../lib/ui/Toggle.svelte'
  import ProviderIcon from '../connections/ProviderIcon.svelte'

  interface Props {
    provider: ProviderCatalogItem
    kind: string
    connections: ProviderConnection[]
    isCustom?: boolean
    apiType?: string
    modelCount?: number
    onToggle?: (providerId: string, newActive: boolean) => void
    onSelect?: () => void
  }

  let {
    provider,
    kind,
    connections = [],
    isCustom = false,
    apiType = undefined,
    modelCount = undefined,
    onToggle,
    onSelect,
  }: Props = $props()

  function getEffectiveStatus(conn: ProviderConnection): string {
    const isCooldown = Object.entries(conn).some(
      ([k, v]) => k.startsWith('modelLock_') && v && new Date(v as string).getTime() > Date.now()
    )
    return conn.testStatus === 'unavailable' && !isCooldown ? 'active' : (conn.testStatus || 'active')
  }

  let isNoAuth = $derived(!!provider.noAuth)
  let providerConns = $derived(connections.filter((c) => c.provider === provider.id))
  let connected = $derived(
    providerConns.filter((c) => {
      if (c.isActive === 0) return false
      const s = getEffectiveStatus(c)
      return s === 'active' || s === 'success'
    }).length
  )
  let error = $derived(
    providerConns.filter((c) => {
      if (c.isActive === 0) return false
      const s = getEffectiveStatus(c)
      return s === 'error' || s === 'expired' || s === 'unavailable'
    }).length
  )
  let total = $derived(providerConns.length)
  let allDisabled = $derived(total > 0 && providerConns.every((c) => c.isActive === 0))

  function handleToggleClick(e: MouseEvent | KeyboardEvent) {
    e.preventDefault()
    e.stopPropagation()
    if (onToggle) onToggle(provider.id, allDisabled)
  }

  function handleClick(e: MouseEvent) {
    if (onSelect) {
      e.preventDefault()
      onSelect()
    }
  }
</script>

<a
  href={`/dashboard/media-providers/${kind}/${provider.id}`}
  onclick={handleClick}
  class="group block min-w-0 text-left focus:outline-none"
>
  <Card
    padding="xs"
    class="h-full p-3 rounded-xl border transition-colors cursor-pointer hover:bg-black/[0.02] dark:hover:bg-white/[0.02] {allDisabled
      ? 'border-border bg-surface opacity-50'
      : error > 0
        ? 'border-red-500/50 bg-red-500/[0.02]'
        : connected > 0 || isNoAuth
          ? 'border-emerald-500/40 bg-emerald-500/[0.02]'
          : 'border-border bg-surface'}"
  >
    <div class="flex min-w-0 items-center justify-between gap-3">
      <div class="flex min-w-0 items-center gap-3">
        <ProviderIcon id={provider.id} {apiType} size="md" />
        <div class="min-w-0">
          <h3 class="truncate font-semibold text-sm text-text-main group-hover:text-brand-500 transition-colors">
            {provider.name}
          </h3>
          <div class="mt-0.5 flex min-w-0 flex-wrap items-center gap-1.5 text-xs">
            {#if allDisabled}
              <Badge variant="default" size="sm">
                <span class="flex items-center gap-1">
                  <PauseCircle class="w-3 h-3" />
                  Disabled
                </span>
              </Badge>
            {:else if error > 0}
              <Badge variant="error" size="sm" dot>{error} Error</Badge>
              {#if connected > 0}
                <Badge variant="success" size="sm" dot>{connected} Connected</Badge>
              {/if}
            {:else if isNoAuth}
              <Badge variant="success" size="sm" dot>Ready</Badge>
            {:else if connected > 0}
              <Badge variant="success" size="sm" dot>{connected} Connected</Badge>
            {:else if total > 0}
              <Badge variant="default" size="sm">{total} Added</Badge>
            {:else}
              <span class="text-text-muted">No connections</span>
            {/if}

            {#if isCustom}
              <Badge variant="neutral" size="sm">Compatible</Badge>
            {/if}

            {#if modelCount !== undefined && modelCount > 0}
              <span class="rounded bg-surface-2 px-1.5 py-0.5 font-mono text-[10px] text-text-muted border border-border/50">
                {modelCount} {modelCount === 1 ? 'model' : 'models'}
              </span>
            {/if}
          </div>
        </div>
      </div>

      {#if total > 0}
        <div
          class="shrink-0 opacity-100 transition-opacity sm:opacity-70 sm:group-hover:opacity-100"
          onclick={handleToggleClick}
          onkeydown={(e) => {
            if (e.key === 'Enter' || e.key === ' ') handleToggleClick(e)
          }}
          role="button"
          tabindex="0"
          title={allDisabled ? 'Enable provider' : 'Disable provider'}
        >
          <Toggle
            size="sm"
            checked={!allDisabled}
            onChange={() => {}}
          />
        </div>
      {/if}
    </div>
  </Card>
</a>
