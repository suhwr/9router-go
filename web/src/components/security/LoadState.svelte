<script lang="ts">
  // What a section shows instead of its content: loading, or why it failed.
  import Button from '../../lib/ui/Button.svelte'

  let { error, onretry }: { error: string; onretry: () => void } = $props()
</script>

{#if error}
  <div role="alert" class="flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-red-500/40 bg-red-500/10 px-4 py-3 text-sm text-red-700 dark:text-red-400">
    <span class="min-w-0 break-words">{error}</span>
    <Button variant="outline" size="sm" onclick={onretry}>Try again</Button>
  </div>
{:else}
  <p role="status" class="py-6 text-sm text-text-muted">Loading…</p>
{/if}
