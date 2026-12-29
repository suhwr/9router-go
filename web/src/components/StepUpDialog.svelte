<script lang="ts">
  import { onMount, tick } from 'svelte'
  import { formatApiError } from '../api/runtime'
  import { onConfirmationNeeded, type Confirmation } from '../api/stepUp'
  import Button from '../lib/ui/Button.svelte'
  import Modal from '../lib/ui/Modal.svelte'

  let what = $state<Confirmation | null>(null)
  let password = $state('')
  let totpCode = $state('')
  let totpRequired = $state(false)
  let errorMessage = $state('')
  let isChecking = $state(false)
  let answer: ((confirmed: boolean) => void) | null = null

  onMount(() =>
    onConfirmationNeeded((needed) => {
      password = ''
      totpCode = ''
      errorMessage = ''
      totpRequired = needed.totpRequired
      what = needed
      tick().then(() => document.querySelector<HTMLElement>('#step-up-password')?.focus())
      return new Promise((resolve) => (answer = resolve))
    })
  )

  function finish(confirmed: boolean) {
    what = null
    password = ''
    totpCode = ''
    answer?.(confirmed)
    answer = null
  }

  async function submit(e: SubmitEvent) {
    e.preventDefault()
    if (isChecking) return
    isChecking = true
    errorMessage = ''
    try {
      const res = await fetch('/api/auth/step-up', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          password,
          totpCode: totpCode.trim().replace(/\s+/g, ''),
          requireTotp: totpRequired,
        }),
      })
      if (res.ok) {
        finish(true)
        return
      }
      const body = await res.json().catch(() => null)
      if (body?.totpRequired === true) totpRequired = true
      errorMessage = formatApiError(body, 'The password could not be checked. Try again.')
    } catch {
      errorMessage = 'The gateway did not answer. Check the connection and try again.'
    } finally {
      isChecking = false
    }
  }

  async function signInAgain() {
    isChecking = true
    await fetch('/api/auth/logout', { method: 'POST' }).catch(() => null)
    window.location.assign('/login')
  }

  const TITLES = { password: 'Confirm your password', sso: 'Sign in again', server: 'Allow this on the server' }

  const fieldClass =
    'w-full min-h-11 rounded-[10px] border border-border bg-surface-2 px-3 text-sm text-text-main focus:border-brand-500 focus:outline-none focus:ring-2 focus:ring-brand-500/30'
</script>

<Modal
  isOpen={what !== null}
  onClose={() => finish(false)}
  closeOnOverlay={false}
  size="sm"
  title={what ? TITLES[what.method] : ''}
>
  {#if what?.method === 'server'}
    <p class="text-sm text-text-muted">
      This change could hand over your keys or the gateway, so the password is not enough. Run this on the server:
    </p>
    <code class="mt-3 block overflow-x-auto rounded-[10px] bg-surface-2 px-3 py-2.5 text-sm text-text-main select-all">9router-go allow-web-changes</code>
    <p class="mt-3 text-sm text-text-muted">It allows such changes for 15 minutes.</p>
    <div class="mt-5 flex flex-wrap justify-end gap-3">
      <Button variant="ghost" size="lg" onclick={() => finish(false)}>Cancel</Button>
      <Button size="lg" onclick={() => finish(true)}>Try again</Button>
    </div>
  {:else if what?.method === 'sso'}
    <p class="text-sm text-text-muted">
      This change needs a recent sign-in. Sign in with your SSO provider, then repeat the change. Unsaved edits on this
      page are lost.
    </p>
    <div class="mt-5 flex flex-wrap justify-end gap-3">
      <Button variant="ghost" size="lg" onclick={() => finish(false)}>Cancel</Button>
      <Button size="lg" loading={isChecking} onclick={signInAgain}>Go to sign-in</Button>
    </div>
  {:else}
    <form onsubmit={submit} class="flex flex-col gap-4">
      <p class="text-sm text-text-muted">
        {#if totpRequired}
          Sensitive changes need your password and authenticator code once every 30 minutes.
        {:else}
          This change needs your password once every 60 minutes.
        {/if}
      </p>
      <div class="flex flex-col gap-2">
        <label for="step-up-password" class="text-sm font-medium text-text-main">Dashboard password</label>
        <input
          id="step-up-password"
          type="password"
          autocomplete="current-password"
          required
          bind:value={password}
          aria-describedby={errorMessage ? 'step-up-error' : undefined}
          class={fieldClass}
        />
      </div>
      {#if totpRequired}
        <div class="flex flex-col gap-2">
          <label for="step-up-totp" class="text-sm font-medium text-text-main">Authenticator or backup code</label>
          <input
            id="step-up-totp"
            type="text"
            autocomplete="one-time-code"
            autocapitalize="off"
            autocorrect="off"
            spellcheck={false}
            placeholder="6-digit code or backup code"
            required
            bind:value={totpCode}
            class={fieldClass}
          />
        </div>
      {/if}
      {#if errorMessage}
        <p id="step-up-error" role="alert" class="text-sm text-red-700 dark:text-red-400">{errorMessage}</p>
      {/if}
      <div class="flex flex-wrap justify-end gap-3">
        <Button variant="ghost" size="lg" onclick={() => finish(false)}>Cancel</Button>
        <Button type="submit" size="lg" loading={isChecking}>Confirm password</Button>
      </div>
    </form>
  {/if}
</Modal>
