<script lang="ts">
  // Global toast stack with opaque, high-contrast surfaces (WCAG AA+ in light and dark modes).
  import { notifications, type NotificationType } from '../notifications'

  function toastStyle(type: NotificationType): { accent: string; iconColor: string; icon: string } {
    if (type === 'success') {
      return {
        accent: 'border-l-emerald-600 dark:border-l-emerald-400',
        iconColor: 'text-emerald-700 dark:text-emerald-400',
        icon: 'check_circle',
      }
    }
    if (type === 'error') {
      return {
        accent: 'border-l-red-600 dark:border-l-red-400',
        iconColor: 'text-red-700 dark:text-red-400',
        icon: 'error',
      }
    }
    if (type === 'warning') {
      return {
        accent: 'border-l-amber-500 dark:border-l-amber-400',
        iconColor: 'text-amber-700 dark:text-amber-400',
        icon: 'warning',
      }
    }
    return {
      accent: 'border-l-blue-600 dark:border-l-blue-400',
      iconColor: 'text-blue-700 dark:text-blue-400',
      icon: 'info',
    }
  }
</script>

<div class="pointer-events-none fixed top-4 right-4 z-[80] flex w-[min(92vw,380px)] flex-col gap-2.5" aria-live="polite">
  {#each $notifications as n (n.id)}
    {@const style = toastStyle(n.type)}
    <div
      role={n.type === 'error' ? 'alert' : 'status'}
      class="pointer-events-auto rounded-[10px] border border-border border-l-4 bg-surface px-3.5 py-2.5 text-text-main shadow-lg {style.accent}"
    >
      <div class="flex items-start gap-2.5">
        <span class="material-symbols-outlined shrink-0 text-[18px] leading-5 {style.iconColor}" aria-hidden="true">{style.icon}</span>
        <div class="min-w-0 flex-1">
          {#if n.title}<p class="mb-0.5 text-xs font-semibold text-text-main">{n.title}</p>{/if}
          <p class="text-xs leading-5 text-text-main whitespace-pre-wrap break-words">{n.message}</p>
        </div>
        {#if n.dismissible}
          <button
            type="button"
            onclick={() => notifications.removeNotification(n.id)}
            class="-mr-1 -mt-0.5 flex min-h-7 min-w-7 shrink-0 items-center justify-center rounded-md text-text-muted hover:bg-surface-2 hover:text-text-main focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-brand-500 cursor-pointer"
            aria-label="Dismiss notification"
          >
            <span class="material-symbols-outlined text-[16px]" aria-hidden="true">close</span>
          </button>
        {/if}
      </div>
    </div>
  {/each}
</div>
