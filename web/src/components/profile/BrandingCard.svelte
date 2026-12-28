<script lang="ts">
  import { Upload } from 'lucide-svelte'
  import Card from '../../lib/ui/Card.svelte'
  import Input from '../../lib/ui/Input.svelte'
  import Toggle from '../../lib/ui/Toggle.svelte'
  import { api } from '../../api/client'
  import { branding } from '../../lib/branding.svelte'
  import type { BrandForm } from '../../lib/brandForm'

  interface Props {
    brand: BrandForm
    onDirty: () => void
    onRefresh?: () => void
  }

  let { brand = $bindable(), onDirty, onRefresh }: Props = $props()

  type Asset = 'logo' | 'favicon' | 'background'
  const ASSET_FIELD = { logo: 'appLogoUrl', favicon: 'faviconUrl', background: 'loginBgUrl' } as const

  const ACCENT_PRESETS = [
    { id: 'terracotta', name: 'Terracotta', hex: '#e56a4a' },
    { id: 'emerald', name: 'Emerald', hex: '#10b981' },
    { id: 'blue', name: 'Ocean Blue', hex: '#3b82f6' },
    { id: 'indigo', name: 'Indigo', hex: '#6366f1' },
    { id: 'violet', name: 'Violet', hex: '#8b5cf6' },
    { id: 'crimson', name: 'Crimson', hex: '#f43f5e' },
    { id: 'amber', name: 'Amber Gold', hex: '#f59e0b' },
    { id: 'cyan', name: 'Cyber Cyan', hex: '#06b6d4' },
    { id: 'slate', name: 'Slate Gray', hex: '#64748b' },
  ]

  let uploading = $state<Asset | null>(null)
  let uploadErrors = $state<Record<Asset, string>>({ logo: '', favicon: '', background: '' })
  let inputs = $state<Record<Asset, HTMLInputElement | null>>({ logo: null, favicon: null, background: null })

  /** Uploads an image. The server stores its address as well, so the field
      takes the address from the answer. */
  async function uploadAsset(file: File, target: Asset) {
    uploading = target
    uploadErrors[target] = ''
    try {
      const field = ASSET_FIELD[target]
      const res = await api.uploadBrandAsset(file, target)
      brand[field] = res.url || res[field] || ''
      branding.setBranding({ [field]: brand[field] })
      onRefresh?.()
    } catch (err) {
      uploadErrors[target] = err instanceof Error ? err.message : String(err)
    } finally {
      uploading = null
    }
  }

  // The input is cleared so choosing the same file twice fires change again.
  function handleAssetFileSelected(e: Event, target: Asset) {
    const input = e.target as HTMLInputElement
    const file = input.files?.[0]
    input.value = ''
    if (file) uploadAsset(file, target)
  }

  function pickCardStyle(style: string) {
    brand.loginCardStyle = style
    onDirty()
  }

  function clearAsset(field: (typeof ASSET_FIELD)[Asset]) {
    brand[field] = ''
    onDirty()
  }

  function pickAccent(hex: string) {
    brand.accentColor = hex
    branding.setBranding({ accentColor: hex })
    onDirty()
  }
</script>

  <Card padding="md" class="space-y-6">
    <div class="flex items-center justify-between pb-3 border-b border-border">
      <div class="flex items-center gap-2">
        <span class="material-symbols-outlined text-brand-500 text-lg">palette</span>
        <div>
          <h2 class="text-sm font-bold text-text-main">Rebranding & White-Labeling</h2>
          <p class="text-xs text-text-muted">Customize brand identity, favicon, stealth attribution, and login screen interface</p>
        </div>
      </div>
    </div>

    <!-- 1. Brand Identity -->
    <div class="space-y-4">
      <h3 class="text-xs font-bold uppercase tracking-wider text-text-subtle flex items-center gap-1.5">
        <span class="material-symbols-outlined text-sm text-brand-500">badge</span>
        Brand Identity
      </h3>

      <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Application Name</span>
          <Input bind:value={brand.appName} placeholder="9router-go" />
          <span class="text-[11px] text-text-subtle">Displayed in sidebar, title bar, and browser tab</span>
        </label>

        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Brand Subtitle / Tagline</span>
          <Input bind:value={brand.appSubtitle} placeholder="AI Gateway Platform" />
          <span class="text-[11px] text-text-subtle">Displayed directly under the brand name in the sidebar</span>
        </label>
      </div>

      <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
        <!-- Logo Asset -->
        <div class="space-y-2 p-3 rounded-xl bg-surface-2/60 border border-border-subtle">
          <div class="flex items-center justify-between">
            <span class="text-xs font-semibold text-text-main flex items-center gap-1.5">
              <span class="material-symbols-outlined text-sm text-text-muted">image</span>
              Brand Logo
            </span>
            {#if brand.appLogoUrl}
              <button
                type="button"
                class="text-[11px] text-error hover:underline inline-flex items-center gap-1 cursor-pointer"
                onclick={() => clearAsset('appLogoUrl')}
              >
                <span class="material-symbols-outlined text-xs">close</span>
                Remove
              </button>
            {/if}
          </div>
          <Input bind:value={brand.appLogoUrl} placeholder="https://example.com/logo.png" />
          <div class="flex items-center gap-2 pt-1">
            <input
              type="file"
              accept=".png,.svg,.webp,.jpg,.jpeg,image/png,image/svg+xml,image/webp,image/jpeg"
              bind:this={inputs.logo}
              onchange={(e) => handleAssetFileSelected(e, 'logo')}
              class="hidden"
            />
            <button
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg border border-border-subtle bg-surface px-2.5 py-1.5 text-xs font-medium text-text-main transition-colors hover:border-brand-500/40 disabled:opacity-50 cursor-pointer"
              disabled={uploading === 'logo'}
              onclick={() => inputs.logo?.click()}
            >
              <Upload class="h-3.5 w-3.5" />
              {uploading === 'logo' ? 'Uploading…' : 'Upload Logo'}
            </button>
            <span class="text-[11px] text-text-subtle">PNG, SVG, WebP, JPG · max 2 MB</span>
          </div>
          {#if uploadErrors.logo}
            <p class="text-[11px] font-medium text-error">{uploadErrors.logo}</p>
          {/if}
          {#if brand.appLogoUrl}
            <div class="flex items-center gap-3 rounded-lg bg-surface p-2 border border-border-subtle">
              <img src={brand.appLogoUrl} alt="Logo preview" class="h-8 w-8 rounded object-contain" />
              <span class="text-xs text-text-muted truncate font-mono text-[11px]">{brand.appLogoUrl}</span>
            </div>
          {/if}
        </div>

        <!-- Favicon Asset -->
        <div class="space-y-2 p-3 rounded-xl bg-surface-2/60 border border-border-subtle">
          <div class="flex items-center justify-between">
            <span class="text-xs font-semibold text-text-main flex items-center gap-1.5">
              <span class="material-symbols-outlined text-sm text-text-muted">tab</span>
              Browser Favicon
            </span>
            {#if brand.faviconUrl}
              <button
                type="button"
                class="text-[11px] text-error hover:underline inline-flex items-center gap-1 cursor-pointer"
                onclick={() => clearAsset('faviconUrl')}
              >
                <span class="material-symbols-outlined text-xs">close</span>
                Remove
              </button>
            {/if}
          </div>
          <Input bind:value={brand.faviconUrl} placeholder="/favicon.ico or https://.../favicon.png" />
          <div class="flex items-center gap-2 pt-1">
            <input
              type="file"
              accept=".ico,.png,.svg,.webp,image/x-icon,image/png,image/svg+xml,image/webp"
              bind:this={inputs.favicon}
              onchange={(e) => handleAssetFileSelected(e, 'favicon')}
              class="hidden"
            />
            <button
              type="button"
              class="inline-flex items-center gap-1.5 rounded-lg border border-border-subtle bg-surface px-2.5 py-1.5 text-xs font-medium text-text-main transition-colors hover:border-brand-500/40 disabled:opacity-50 cursor-pointer"
              disabled={uploading === 'favicon'}
              onclick={() => inputs.favicon?.click()}
            >
              <Upload class="h-3.5 w-3.5" />
              {uploading === 'favicon' ? 'Uploading…' : 'Upload Favicon'}
            </button>
            <span class="text-[11px] text-text-subtle">ICO, PNG, SVG · max 2 MB</span>
          </div>
          {#if uploadErrors.favicon}
            <p class="text-[11px] font-medium text-error">{uploadErrors.favicon}</p>
          {/if}
          {#if brand.faviconUrl}
            <div class="flex items-center gap-3 rounded-lg bg-surface p-2 border border-border-subtle">
              <img src={brand.faviconUrl} alt="Favicon preview" class="h-6 w-6 rounded object-contain" />
              <span class="text-xs text-text-muted truncate font-mono text-[11px]">{brand.faviconUrl}</span>
            </div>
          {/if}
        </div>
      </div>
    </div>

    <!-- 2. Theme & Accent Colors -->
    <div class="space-y-4 pt-2 border-t border-border-subtle">
      <h3 class="text-xs font-bold uppercase tracking-wider text-text-subtle flex items-center gap-1.5">
        <span class="material-symbols-outlined text-sm text-brand-500">format_paint</span>
        Theme & Accent Colors
      </h3>
      <p class="text-xs text-text-muted">
        Choose a primary accent color for buttons, badges, active tabs, and highlights across the entire dashboard and login screen.
      </p>

      <!-- Presets -->
      <div class="space-y-2">
        <span class="text-xs font-medium text-text-main">Preset Swatches</span>
        <div class="flex flex-wrap gap-2">
          {#each ACCENT_PRESETS as preset (preset.id)}
            {@const isSelected = (brand.accentColor.toLowerCase() === preset.hex.toLowerCase()) || (!brand.accentColor && preset.id === 'terracotta')}
            <button
              type="button"
              onclick={() => pickAccent(preset.hex)}
              class="flex items-center gap-2 px-3 py-1.5 rounded-lg border text-xs font-medium transition-all cursor-pointer {isSelected
                ? 'border-text-main bg-surface shadow-sm ring-2 ring-primary/30'
                : 'border-border-subtle bg-surface-2 hover:border-border'}"
            >
              <span class="size-3.5 rounded-full shadow-inner shrink-0" style:background-color={preset.hex}></span>
              <span class="text-text-main">{preset.name}</span>
              {#if isSelected}
                <span class="material-symbols-outlined text-xs text-primary">check</span>
              {/if}
            </button>
          {/each}
        </div>
      </div>

      <!-- Custom Color Picker -->
      <div class="grid grid-cols-1 md:grid-cols-2 gap-4 pt-1">
        <div class="flex items-center gap-3 p-3 rounded-xl bg-surface-2/60 border border-border-subtle">
          <input
            type="color"
            value={brand.accentColor || '#e56a4a'}
            oninput={(e) => pickAccent((e.target as HTMLInputElement).value)}
            class="size-9 rounded-lg border-0 cursor-pointer bg-transparent"
            title="Pick custom color"
          />
          <div class="flex-1 min-w-0">
            <span class="text-xs font-medium text-text-main block">Custom Hex Code</span>
            <Input
              bind:value={brand.accentColor}
              placeholder="#e56a4a"
              oninput={() => branding.setBranding({ accentColor: brand.accentColor })}
            />
          </div>
          {#if brand.accentColor}
            <button
              type="button"
              onclick={() => pickAccent('')}
              class="text-[11px] text-text-muted hover:text-text-main underline cursor-pointer shrink-0"
            >
              Reset
            </button>
          {/if}
        </div>

        <!-- Live Accent Preview Box -->
        <div class="flex items-center gap-3 p-3 rounded-xl bg-surface-2/60 border border-border-subtle">
          <div class="size-9 rounded-lg bg-primary flex items-center justify-center text-white shadow-sm shrink-0">
            <span class="material-symbols-outlined text-[20px]">palette</span>
          </div>
          <div class="min-w-0 flex-1">
            <span class="text-xs font-semibold text-text-main block">Live Accent Preview</span>
            <div class="flex items-center gap-2 mt-0.5">
              <span class="px-2 py-0.5 rounded text-[10px] font-semibold bg-primary text-white">Active Button</span>
              <span class="px-2 py-0.5 rounded text-[10px] font-semibold bg-primary/10 text-primary border border-primary/20">Badge</span>
              <span class="text-xs font-medium text-primary hover:underline cursor-pointer">Link</span>
            </div>
          </div>
        </div>
      </div>
    </div>

    <!-- 3. Login Page Customization (/login) -->
    <div class="space-y-4 pt-2 border-t border-border-subtle">
      <h3 class="text-xs font-bold uppercase tracking-wider text-text-subtle flex items-center gap-1.5">
        <span class="material-symbols-outlined text-sm text-brand-500">lock</span>
        Login Screen Interface (/login)
      </h3>

      <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Login Card Title</span>
          <Input bind:value={brand.loginTitle} placeholder="Sign In" />
          <span class="text-[11px] text-text-subtle">Defaults to Application Name if empty</span>
        </label>

        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Login Subtitle</span>
          <Input bind:value={brand.loginSubtitle} placeholder="Enter your master password to continue" />
          <span class="text-[11px] text-text-subtle">Custom welcome prompt under the title</span>
        </label>
      </div>

      <!-- Login Background Asset -->
      <div class="space-y-2 p-3 rounded-xl bg-surface-2/60 border border-border-subtle">
        <div class="flex items-center justify-between">
          <span class="text-xs font-semibold text-text-main flex items-center gap-1.5">
            <span class="material-symbols-outlined text-sm text-text-muted">wallpaper</span>
            Login Background Image
          </span>
          {#if brand.loginBgUrl}
            <button
              type="button"
              class="text-[11px] text-error hover:underline inline-flex items-center gap-1 cursor-pointer"
              onclick={() => clearAsset('loginBgUrl')}
            >
              <span class="material-symbols-outlined text-xs">close</span>
              Remove
            </button>
          {/if}
        </div>
        <Input bind:value={brand.loginBgUrl} placeholder="https://example.com/wallpaper.jpg or /uploads/login-bg.jpg" />
        <div class="flex items-center gap-2 pt-1">
          <input
            type="file"
            accept=".png,.webp,.jpg,.jpeg,image/png,image/webp,image/jpeg"
            bind:this={inputs.background}
            onchange={(e) => handleAssetFileSelected(e, 'background')}
            class="hidden"
          />
          <button
            type="button"
            class="inline-flex items-center gap-1.5 rounded-lg border border-border-subtle bg-surface px-2.5 py-1.5 text-xs font-medium text-text-main transition-colors hover:border-brand-500/40 disabled:opacity-50 cursor-pointer"
            disabled={uploading === 'background'}
            onclick={() => inputs.background?.click()}
          >
            <Upload class="h-3.5 w-3.5" />
            {uploading === 'background' ? 'Uploading…' : 'Upload Wallpaper'}
          </button>
          <span class="text-[11px] text-text-subtle">JPG, PNG, WebP · max 2 MB</span>
        </div>
        {#if uploadErrors.background}
          <p class="text-[11px] font-medium text-error">{uploadErrors.background}</p>
        {/if}
        {#if brand.loginBgUrl}
          <div class="relative w-full h-24 rounded-lg overflow-hidden border border-border-subtle bg-surface flex items-center justify-center">
            <img src={brand.loginBgUrl} alt="Background preview" class="w-full h-full object-cover" />
            <div class="absolute inset-0 bg-black/40 flex items-center justify-center">
              <span class="text-xs text-white font-medium px-2 py-1 rounded bg-black/50 backdrop-blur-sm">Wallpaper Preview</span>
            </div>
          </div>
        {/if}
      </div>

      <!-- Card Style options -->
      <div class="space-y-1.5 pt-1">
        <span class="text-xs font-medium text-text-main">Login Card Style</span>
        <div class="grid grid-cols-1 sm:grid-cols-3 gap-2">
          <button
            type="button"
            onclick={() => pickCardStyle('glass')}
            aria-pressed={brand.loginCardStyle === 'glass'}
            class="p-2.5 rounded-xl border text-left transition-all cursor-pointer {brand.loginCardStyle === 'glass' ? 'border-primary bg-primary/10 ring-1 ring-primary' : 'border-border-subtle bg-surface-2 hover:border-border'}"
          >
            <div class="text-xs font-semibold text-text-main flex items-center gap-1">
              <span class="material-symbols-outlined text-sm text-primary">blur_on</span>
              Frosted Glass
            </div>
            <p class="text-[10px] text-text-muted mt-0.5">Translucent with backdrop blur</p>
          </button>

          <button
            type="button"
            onclick={() => pickCardStyle('solid')}
            aria-pressed={brand.loginCardStyle === 'solid'}
            class="p-2.5 rounded-xl border text-left transition-all cursor-pointer {brand.loginCardStyle === 'solid' ? 'border-primary bg-primary/10 ring-1 ring-primary' : 'border-border-subtle bg-surface-2 hover:border-border'}"
          >
            <div class="text-xs font-semibold text-text-main flex items-center gap-1">
              <span class="material-symbols-outlined text-sm text-primary">square</span>
              Solid Modern
            </div>
            <p class="text-[10px] text-text-muted mt-0.5">Opaque card with crisp border</p>
          </button>

          <button
            type="button"
            onclick={() => pickCardStyle('bordered')}
            aria-pressed={brand.loginCardStyle === 'bordered'}
            class="p-2.5 rounded-xl border text-left transition-all cursor-pointer {brand.loginCardStyle === 'bordered' ? 'border-primary bg-primary/10 ring-1 ring-primary' : 'border-border-subtle bg-surface-2 hover:border-border'}"
          >
            <div class="text-xs font-semibold text-text-main flex items-center gap-1">
              <span class="material-symbols-outlined text-sm text-primary">border_outer</span>
              Bordered Glow
            </div>
            <p class="text-[10px] text-text-muted mt-0.5">Accent-tinted highlighted border</p>
          </button>
        </div>
      </div>

      <!-- Login Card Options -->
      <div class="space-y-3 pt-1">
        <div class="flex items-center justify-between gap-3 p-2.5 rounded-xl bg-surface-2/40 border border-border-subtle">
          <div class="min-w-0">
            <p class="text-xs font-semibold text-text-main">Glassmorphism Card Effect</p>
            <p class="text-[11px] text-text-subtle">Adds frosted glass blur effect (backdrop-blur-xl) over background</p>
          </div>
          <Toggle
            checked={brand.loginBgBlur}
            size="sm"
            label="Glassmorphism blur"
            onChange={(val: boolean) => { brand.loginBgBlur = val }}
          />
        </div>

        <div class="flex items-center justify-between gap-3 p-2.5 rounded-xl bg-surface-2/40 border border-border-subtle">
          <div class="min-w-0">
            <p class="text-xs font-semibold text-text-main">Hide Default Password Hint</p>
            <p class="text-[11px] text-text-subtle">Hides "Default password is 123456" prompt on login form for stealth</p>
          </div>
          <Toggle
            checked={brand.loginHideDefaultPasswordHint}
            size="sm"
            label="Hide default password hint"
            onChange={(val: boolean) => { brand.loginHideDefaultPasswordHint = val }}
          />
        </div>
      </div>
    </div>

    <!-- 3. Attribution & Footers -->
    <div class="space-y-4 pt-2 border-t border-border-subtle">
      <h3 class="text-xs font-bold uppercase tracking-wider text-text-subtle flex items-center gap-1.5">
        <span class="material-symbols-outlined text-sm text-brand-500">visibility_off</span>
        Attribution & Stealth
      </h3>

      <div class="space-y-3">
        <div class="flex items-center justify-between gap-3 p-2.5 rounded-xl bg-surface-2/40 border border-border-subtle">
          <div class="min-w-0">
            <p class="text-xs font-semibold text-text-main">Hide 9router Footers & Update Notices</p>
            <p class="text-[11px] text-text-subtle">
              Hides the update banner and the project name on the login page. The version stays in the sidebar, which only signed-in people see
            </p>
          </div>
          <Toggle
            checked={brand.hideBrandFooter}
            size="sm"
            label="Hide brand footer"
            onChange={(val: boolean) => { brand.hideBrandFooter = val }}
          />
        </div>

        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Custom Footer Copyright / Notice</span>
          <Input bind:value={brand.footerText} placeholder="© 2026 AI Gateway. All rights reserved." />
          <span class="text-[11px] text-text-subtle">Replaces default "Powered by 9router-go" footer with your custom text</span>
        </label>
      </div>
    </div>

    <!-- 4. Metadata & Desktop Companion -->
    <div class="space-y-4 pt-2 border-t border-border-subtle">
      <h3 class="text-xs font-bold uppercase tracking-wider text-text-subtle flex items-center gap-1.5">
        <span class="material-symbols-outlined text-sm text-brand-500">devices</span>
        Metadata & Companion App
      </h3>

      <label class="block space-y-1">
        <span class="text-xs font-medium text-text-main">Application description</span>
        <textarea
          bind:value={brand.appDescription}
          placeholder="A short description shown in the dashboard footer."
          rows="3"
          class="w-full px-3 py-2 rounded-lg bg-bg border border-border text-xs text-text-main focus:outline-none focus:border-brand-500"
        ></textarea>
      </label>

      <div class="grid grid-cols-1 md:grid-cols-2 gap-4">
        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Login Tagline</span>
          <Input bind:value={brand.appTagline} placeholder="Your gateway, your rules" />
          <span class="text-[11px] text-text-subtle">Shown on the login screen beneath the app name.</span>
        </label>
        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Login logo URL</span>
          <Input bind:value={brand.loginLogo} placeholder="https://example.com/login-logo.png" />
          <span class="text-[11px] text-text-subtle">An HTTPS URL, or a local absolute path such as /login-logo.png</span>
        </label>
        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Tray app name</span>
          <Input bind:value={brand.trayAppName} placeholder="9router-go" />
          <span class="text-[11px] text-text-subtle">Name shown in the system tray companion.</span>
        </label>
        <label class="block space-y-1">
          <span class="text-xs font-medium text-text-main">Tray icon URL</span>
          <Input bind:value={brand.trayIcon} placeholder="https://example.com/tray-icon.ico" />
          <span class="text-[11px] text-text-subtle">An HTTPS URL for the tray companion icon (.ico, .png).</span>
        </label>
      </div>
    </div>
  </Card>
