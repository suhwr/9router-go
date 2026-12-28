<script lang="ts">
  import { api, type LoginLockout, type TotpSetupResponse, type TotpStatus } from '../../api/client'
  import { copyToClipboard } from '../../lib/clipboard'
  import { notifications as notify } from '../../lib/notifications'
  import Badge from '../../lib/ui/Badge.svelte'
  import Button from '../../lib/ui/Button.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import Input from '../../lib/ui/Input.svelte'
  import LoadState from './LoadState.svelte'
  import { errorText, formatWhen } from './securityTabs'

  let totp = $state<TotpStatus | null>(null)
  let totpError = $state('')
  // Shown once: the server never repeats the secret or the backup codes.
  let setup = $state<TotpSetupResponse | null>(null)
  let qr = $state('')
  let code = $state('')
  let codeError = $state('')
  let isBusy = $state(false)

  let lockouts = $state<LoginLockout[] | null>(null)
  let lockoutError = $state('')
  let unlocking = $state('')

  async function loadTotp() {
    totpError = ''
    try {
      totp = await api.totpStatus()
    } catch (err) {
      totpError = errorText(err)
    }
  }

  async function loadLockouts() {
    lockoutError = ''
    try {
      lockouts = (await api.getLoginLockouts()).lockouts ?? []
    } catch (err) {
      lockoutError = errorText(err)
    }
  }

  $effect(() => {
    loadTotp()
    loadLockouts()
  })

  async function act(action: 'setup' | 'enable' | 'disable') {
    if (isBusy) return
    isBusy = true
    codeError = ''
    try {
      const res = await api.totpAction(action, code.trim() || undefined)
      if (!res.success) {
        codeError = res.error || 'That did not work. Try again.'
        return
      }
      code = ''
      if (action === 'setup') {
        setup = res.setup ?? null
        qr = ''
        const { renderQRToDataURL } = await import('../../lib/qr')
        qr = await renderQRToDataURL(setup?.otpauthUrl ?? '').catch(() => '')
        return
      }
      setup = null
      notify.success(action === 'enable' ? 'Two-factor sign-in is on' : 'Two-factor sign-in is off')
      await loadTotp()
    } catch (err) {
      codeError = errorText(err)
    } finally {
      isBusy = false
    }
  }

  async function copy(text: string, what: string) {
    if (await copyToClipboard(text)) notify.success(`${what} copied`)
    else notify.error('Copying failed. Select the text and copy it by hand.')
  }

  async function unlock(ip: string) {
    unlocking = ip
    try {
      await api.unlockLoginLockout(ip)
      notify.success(`${ip} can sign in again`)
      await loadLockouts()
    } catch (err) {
      notify.error(errorText(err))
    } finally {
      unlocking = ''
    }
  }
</script>

<div class="grid grid-cols-1 items-start gap-5 lg:grid-cols-2">
  <Card title="Two-factor sign-in" subtitle="Ask for a code from your phone after the password">
    {#snippet action()}
      {#if totp}
        <Badge tone={totp.enabled ? 'success' : 'warning'} dot>{totp.enabled ? 'On' : 'Off'}</Badge>
      {/if}
    {/snippet}

    {#if !totp}
      <LoadState error={totpError} onretry={loadTotp} />
    {:else if setup}
      <form
        class="space-y-5"
        onsubmit={(e) => {
          e.preventDefault()
          act('enable')
        }}
      >
        <section class="space-y-2">
          <h4 class="text-sm font-semibold text-text-main">Scan with your authenticator app</h4>
          <div class="flex flex-col gap-4 sm:flex-row sm:items-center">
            {#if qr}
              <img src={qr} alt="QR code for the authenticator app" width="160" height="160" class="h-40 w-40 shrink-0 rounded-[10px] bg-white p-1" />
            {/if}
            <div class="min-w-0 space-y-2">
              <p class="text-xs text-text-muted">No camera? Type this key into the app instead:</p>
              <code class="block break-all rounded-[10px] bg-surface-2 px-3 py-2 text-xs text-text-main select-all">{setup.secret}</code>
              <Button variant="outline" size="sm" onclick={() => copy(setup?.secret ?? '', 'Key')}>Copy key</Button>
            </div>
          </div>
        </section>

        <section class="space-y-2">
          <h4 class="text-sm font-semibold text-text-main">Save the backup codes</h4>
          <p class="text-xs text-text-muted">Each one signs you in once if you lose the phone. They are not shown again.</p>
          <div class="grid grid-cols-2 gap-x-4 gap-y-1 rounded-[10px] bg-surface-2 px-3 py-2 font-code text-xs text-text-main select-text">
            {#each setup.backupCodes as backup (backup)}
              <span>{backup}</span>
            {/each}
          </div>
          <Button variant="outline" size="sm" onclick={() => copy(setup?.backupCodes.join('\n') ?? '', 'Backup codes')}>Copy codes</Button>
        </section>

        <Input id="totp-enable-code" label="Code from the app" placeholder="6 digits" bind:value={code} error={codeError} />
        <div class="flex gap-2">
          <Button type="submit" loading={isBusy} disabled={!code.trim() || isBusy}>Turn on</Button>
          <Button variant="ghost" disabled={isBusy} onclick={() => { setup = null; code = ''; codeError = '' }}>Cancel</Button>
        </div>
      </form>
    {:else if totp.enabled}
      <form
        class="space-y-4"
        onsubmit={(e) => {
          e.preventDefault()
          act('disable')
        }}
      >
        <p class="text-sm text-text-muted">
          {totp.backupCodesRemaining} backup {totp.backupCodesRemaining === 1 ? 'code' : 'codes'} left.
          {#if totp.backupCodesRemaining < 3}Turn it off and on again to get new ones.{/if}
        </p>
        <Input id="totp-disable-code" label="Code from the app, or a backup code" bind:value={code} error={codeError} />
        <Button type="submit" variant="danger" loading={isBusy} disabled={!code.trim() || isBusy}>Turn off</Button>
      </form>
    {:else}
      <div class="space-y-4">
        <p class="text-sm text-text-muted">
          Without it, anyone who learns the password controls this gateway.
        </p>
        {#if codeError}<p role="alert" class="text-sm text-red-700 dark:text-red-400">{codeError}</p>{/if}
        <Button loading={isBusy} disabled={isBusy} onclick={() => act('setup')}>Set up two-factor</Button>
      </div>
    {/if}
  </Card>

  <Card title="Locked-out addresses" subtitle="Too many wrong passwords in a row">
    {#if !lockouts}
      <LoadState error={lockoutError} onretry={loadLockouts} />
    {:else if lockouts.length === 0}
      <p class="text-sm text-text-muted">Nobody is locked out.</p>
    {:else}
      <ul class="divide-y divide-border-subtle">
        {#each lockouts as row (row.ip)}
          <li class="flex items-center justify-between gap-3 py-3 first:pt-0 last:pb-0">
            <div class="min-w-0">
              <p class="truncate font-code text-sm text-text-main">{row.ip}</p>
              <p class="text-xs text-text-muted">{row.fails} wrong tries, locked until {formatWhen(row.lockUntil)}</p>
            </div>
            <Button variant="outline" size="sm" loading={unlocking === row.ip} title={`Let ${row.ip} sign in again`} onclick={() => unlock(row.ip)}>
              Unlock
            </Button>
          </li>
        {/each}
      </ul>
    {/if}
  </Card>
</div>
