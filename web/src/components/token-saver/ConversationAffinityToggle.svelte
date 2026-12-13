<script lang="ts">
  // Conversation affinity keeps every turn of one conversation on the same
  // combo member and provider account, so the provider's prompt cache built by
  // turn N is read back on turn N+1. It is on by default; the server treats a
  // missing setting as on.
  import { onMount } from 'svelte'
  import Toggle from '../../lib/ui/Toggle.svelte'
  import { api } from '../../api/client'

  let enabled = $state(true)
  let error = $state('')

  onMount(async () => {
    try {
      const settings = await api.getSettings()
      if (typeof settings.conversationAffinity === 'boolean') enabled = settings.conversationAffinity
    } catch {
      // Unreadable settings: the server default (on) is what is shown.
    }
  })

  async function toggle() {
    const next = !enabled
    enabled = next
    error = ''
    try {
      await api.updateSettings({ conversationAffinity: next })
    } catch (e) {
      enabled = !next
      error = e instanceof Error ? e.message : 'Failed to save'
    }
  }
</script>

<div class="flex items-center justify-between pt-4 mt-4 border-t border-border gap-4 flex-wrap">
  <div class="min-w-0 flex-1">
    <div class="flex items-center gap-2 flex-wrap">
      <p class="font-medium">Conversation affinity</p>
      <span
        class="text-xs px-2 py-0.5 rounded font-medium {enabled
          ? 'bg-success/15 text-success'
          : 'bg-surface-3 text-text-muted'}"
      >
        {enabled ? 'Active' : 'Disabled'}
      </span>
    </div>
    <p class="text-xs text-text-muted mt-1">
      Keeps every turn of a conversation on the combo member and account that served it, so the
      provider's prompt cache is read back instead of rebuilt. Round-robin still spreads new
      conversations; a failing member is left and the conversation re-pins where it lands.
    </p>
    {#if error}
      <p class="mt-1 text-[11px] text-red-500">{error}</p>
    {/if}
  </div>
  <div class="flex items-center gap-2 shrink-0">
    <Toggle checked={enabled} label="Conversation affinity" onChange={toggle} />
  </div>
</div>
