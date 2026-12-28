<script lang="ts">
  import { copyToClipboard } from '../../lib/clipboard'

  interface Props {
    isOpen?: boolean
    providerId: string
    providerName: string
    onClose: () => void
  }

  let {
    isOpen = false,
    providerId,
    providerName,
    onClose,
  }: Props = $props()

  // Provider keys never travel to a browser: a stolen session would take them
  // all. The operator reads them on the gateway machine instead.
  const command = $derived(`9router-go export-keys ${providerId}`)
  let copied = $state(false)

  async function copyCommand() {
    await copyToClipboard(command)
    copied = true
    setTimeout(() => (copied = false), 1500)
  }
</script>

{#if isOpen}
  <div class="fixed inset-0 z-50 flex items-center justify-center p-4">
    <div
      class="fixed inset-0 bg-black/40 backdrop-blur-sm"
      role="button"
      tabindex="-1"
      aria-label="Close modal"
      onclick={onClose}
      onkeydown={(e) => {
        if (e.key === 'Escape') onClose()
      }}
    ></div>
    <div class="relative w-full max-w-lg rounded-2xl border border-border bg-surface p-6 shadow-xl max-h-[85vh] flex flex-col">
      <div class="flex items-center justify-between pb-4 border-b border-border">
        <h3 class="text-base font-semibold text-text-main">
          Export keys: {providerName || providerId}
        </h3>
        <button
          type="button"
          onclick={onClose}
          aria-label="Close"
          class="cursor-pointer rounded-lg p-1 text-text-muted hover:bg-surface-2 hover:text-text-main"
        >
          <span class="material-symbols-outlined text-[20px]">close</span>
        </button>
      </div>

      <div class="flex flex-col gap-3 pt-4">
        <p class="text-sm text-text-muted">
          Stored provider keys are not sent to the browser. To read them, run this command on the gateway machine:
        </p>
        <div class="flex items-center justify-between gap-3 rounded-lg border border-border-subtle bg-surface-2 px-3 py-2">
          <code class="min-w-0 break-all font-mono text-sm text-text-main">{command}</code>
          <button
            type="button"
            onclick={copyCommand}
            aria-label={copied ? 'Command copied' : 'Copy command'}
            class="shrink-0 cursor-pointer rounded p-1.5 hover:bg-black/5 dark:hover:bg-white/5 {copied ? 'text-green-500' : 'text-text-muted hover:text-brand-500'}"
          >
            <span class="material-symbols-outlined text-[18px]" aria-hidden="true">
              {copied ? 'check' : 'content_copy'}
            </span>
          </button>
        </div>
        <p class="text-xs text-text-muted">
          If credentials are encrypted, the command needs the same ROUTER_MASTER_KEY and DATA_DIR as the service.
        </p>
      </div>
    </div>
  </div>
{/if}
