<script lang="ts">
  import { onMount } from 'svelte'
  import { createConnectionUpdates } from './components/connections/connectionUpdates'
  import { Loader2 } from 'lucide-svelte'
  import {
    api,
    onUnauthorized,
    type APIKey,
    type Combo,
    type ProviderConnection,
    type ProviderNode,
    type Settings,
    type SystemVersionInfo,
  } from './api/client'
  import { parseProviderShareHash, type ProviderShareLink } from './lib/providerShare'
  import { loadView } from './lib/lazyViews'
  import Sidebar from './components/Sidebar.svelte'
  import StepUpDialog from './components/StepUpDialog.svelte'
  import Toasts from './lib/ui/Toasts.svelte'
  import { notifications } from './lib/notifications'
  import TopBar from './components/TopBar.svelte'
  import {
    comboGroupPath,
    parseComboGroupSlug,
    parseMediaProvider,
    parseProviderId,
    pathToTab,
    providerPath,
    mediaProviderPath,
    TAB_ROUTES,
    type ActiveTab,
    type MediaProviderRoute,
  } from './lib/router'
  import { ALL_COMBOS_GROUP_SLUG, UNGROUPED_GROUP_SLUG } from './components/combos/groups'
  import { PROVIDER_CATALOG, loadProviderCatalog } from './lib/providers'
  import { getIconPath, syncProviderNodeIcons } from './components/connections/types'
  import { isNavHidden, NAV_ORDER, normalizeHiddenNav, normalizeNavOrder } from './lib/nav'
  import { setHiddenNavEntries } from './lib/navVisibility.svelte'
  import { loadPinnedNavEntries } from './lib/navFavorites.svelte'
  import { setDisplayCurrency } from './lib/currency.svelte'
  import { applyAnimationLevel } from './lib/displayPrefs'
  import { branding } from './lib/branding.svelte'

  let activeTab = $state<ActiveTab>(
    typeof window !== 'undefined' ? pathToTab(window.location.pathname) : 'endpoint'
  )
  let connections = $state<ProviderConnection[]>([])
  const connectionUpdates = createConnectionUpdates(
    () => connections,
    (id, isActive) => api.updateConnection(id, { isActive }),
  )
  let providerNodes = $state<ProviderNode[]>([])
  const iconDetectingIds = new Set<string>()
  const attemptedIconDetections = new Set<string>()

  async function autoDetectMissingNodeIcons(nodes: ProviderNode[]) {
    const queue = nodes.filter(
      (n) =>
        !!n.id &&
        !!n.baseUrl &&
        !n.iconUrl &&
        !n.iconCheckedAt &&
        !iconDetectingIds.has(n.id) &&
        !attemptedIconDetections.has(`${n.id}\n${n.baseUrl}`)
    )
    if (queue.length === 0) return

    const worker = async () => {
      while (queue.length > 0) {
        const next = queue.shift()
        if (!next) break
        iconDetectingIds.add(next.id)
        attemptedIconDetections.add(`${next.id}\n${next.baseUrl || ''}`)
        try {
          const res = await api.detectProviderNodeIcon(next.id)
          if (res?.node) {
            providerNodes = providerNodes.map((n) => (n.id === res.node.id ? res.node : n))
            syncProviderNodeIcons(providerNodes)
          }
        } catch {
          // non-fatal fallback keeps default icon
        } finally {
          iconDetectingIds.delete(next.id)
        }
      }
    }

    const workers = Array.from({ length: Math.min(2, queue.length) }, () => worker())
    await Promise.allSettled(workers)
  }
  let combos = $state<Combo[]>([])
  let apiKeys = $state<APIKey[]>([])
  let settings = $state<Settings>({})
  // True once the boot fetch has resolved, so the visibility guard can tell
  // "this deployment stores no hide list" from "the list has not arrived yet".
  let settingsLoaded = $state(false)

  // Feature Visibility: the entries the operator hid, and the arrangement they
  // moved them into. The sidebar and this guard read the same settings
  // (web/src/lib/nav.ts).
  let hiddenNav = $derived(normalizeHiddenNav(settings.navVisibility))
  let navOrder = $derived(normalizeNavOrder(settings.navVisibility))

  // Mirror the list for the components that read it outside the settings flow
  // (the API-key editor drops its Plan field with the entry).
  $effect(() => setHiddenNavEntries(hiddenNav))
  // The pinned entries are a per-operator localStorage preference, read once
  // against this build's ids so an entry removed from nav.ts leaves no pin
  // that renders nothing.
  $effect(() => loadPinnedNavEntries(NAV_ORDER))

  // A hidden tab must not stay reachable by its own URL: the panel promises the
  // entry is gone, and a bookmark or a back navigation would otherwise reopen
  // it. Endpoint & Key is never hideable, so the redirect always terminates.
  //
  // The guard waits for the boot fetch: until it resolves `settings` is empty,
  // so the fallback list would bounce a deep link to an entry the operator has
  // since made visible.
  $effect(() => {
    if (!settingsLoaded) return
    if (isNavHidden(activeTab, hiddenNav)) {
      navigate('endpoint', true)
    }
  })

  let isLoading = $state(true)
  // True once loadProviderCatalog() populates PROVIDER_CATALOG, because that
  // array is non-reactive and derived lookups would otherwise stick on empty.
  let catalogLoaded = $state(false)
  let isAuthChecking = $state(true)
  let isAuthenticatedState = $state(false)
  // A share link waiting to be reviewed, and the import surface that fills it.
  // The receiver modal is the only place a link is confirmed and written.
  let pendingAddLinks = $state<ProviderShareLink[]>([])
  let isImportOpen = $state(false)
  let requireLogin = $state(false)
  let isCreateComboOpen = $state(false)
  let isMobileMenuOpen = $state(false)
  // The global search palette. Ctrl+K / Cmd+K anywhere in the dashboard opens
  // it, which is why the listener lives here rather than in a component that
  // would have to be mounted first.
  let isPaletteOpen = $state(false)
  let selectedProviderId = $state<string | null>(
    typeof window !== 'undefined' ? parseProviderId(window.location.pathname) : null
  )
  let selectedComboGroupSlug = $state<string | null>(
    typeof window !== 'undefined' ? parseComboGroupSlug(window.location.pathname) : null
  )
  let selectedMedia = $state<MediaProviderRoute | null>(
    typeof window !== 'undefined' ? parseMediaProvider(window.location.pathname) : null
  )
  // OAuth callback tab (provider redirect target): standalone page, no login
  // gate — it only hands the code over to the dashboard tab via storage.
  let isOAuthCallback = $state(
    typeof window !== 'undefined' && window.location.pathname.replace(/\/+$/, '') === '/callback'
  )

  function navigate(tab: ActiveTab, replace = false, subId?: string | null) {
    activeTab = tab
    selectedMedia = null
    if (tab === 'connections') {
      selectedComboGroupSlug = null
      selectedProviderId = subId || null
      const path = subId ? providerPath(subId) : TAB_ROUTES.connections
      if (typeof window !== 'undefined' && window.location.pathname !== path) {
        const snapshot = { tab, providerId: subId ?? null }
        if (replace) {
          window.history.replaceState(snapshot, '', path)
        } else {
          window.history.pushState(snapshot, '', path)
        }
      }
      return
    }
    if (tab === 'combos') {
      selectedProviderId = null
      selectedComboGroupSlug = subId || null
      const path = subId ? comboGroupPath(subId) : TAB_ROUTES.combos
      if (typeof window !== 'undefined' && window.location.pathname !== path) {
        const snapshot = { tab, comboGroupSlug: subId ?? null }
        if (replace) {
          window.history.replaceState(snapshot, '', path)
        } else {
          window.history.pushState(snapshot, '', path)
        }
      }
      return
    }
    selectedProviderId = null
    selectedComboGroupSlug = null
    const path = TAB_ROUTES[tab]
    if (typeof window !== 'undefined' && window.location.pathname !== path) {
      const snapshot = { tab }
      if (replace) {
        window.history.replaceState(snapshot, '', path)
      } else {
        window.history.pushState(snapshot, '', path)
      }
    }
  }

  function navigateMediaProvider(kind: string, providerId: string, replace = false) {
    const path = mediaProviderPath(kind, providerId)
    activeTab = pathToTab(path)
    selectedMedia = { kind, providerId }
    selectedProviderId = null
    if (typeof window !== 'undefined' && window.location.pathname !== path) {
      const snapshot = { tab: activeTab, mediaKind: kind, mediaProviderId: providerId }
      if (replace) {
        window.history.replaceState(snapshot, '', path)
      } else {
        window.history.pushState(snapshot, '', path)
      }
    }
  }

  async function loadData() {
    // The provider catalog is the one input no provider view can render without:
    // every card reads its icon, colour and category from it. It is fetched
    // here, inside the authenticated branch, rather than at module scope,
    // because an unauthenticated fetch answers 401 and leaves the catalog empty
    // for the whole session — the login page does not need it, and a fresh
    // install would render an error where the login form belongs.
    try {
      await loadProviderCatalog()
      catalogLoaded = true
    } catch (err) {
      console.error('provider catalog failed to load', err)
    }
    try {
      const mergeConnections = connectionUpdates.beginRead()
      const [connsRes, nodesRes, combosRes, keysRes, settingsRes] = await Promise.all([
        api.getConnections().catch(() => null),
        api.getProviderNodes().catch(() => []),
        api.getCombos().catch(() => []),
        api.getApiKeys().catch(() => []),
        api.getSettings().catch((): Settings => ({})),
      ])
      if (connsRes) connections = mergeConnections(connsRes)
      providerNodes = nodesRes
      syncProviderNodeIcons(nodesRes)
      void autoDetectMissingNodeIcons(nodesRes)
      combos = combosRes
      apiKeys = keysRes
      settings = settingsRes
      branding.setBranding(settingsRes)
      // Every cost surface reads the display currency from the store, so it is
      // pushed in wherever the settings land.
      setDisplayCurrency(settingsRes.displayCurrency)
    } finally {
      settingsLoaded = true
      isLoading = false
    }
  }

  async function checkAuth() {
    try {
      const authStatus = await api.checkRequireLogin()
      branding.setBranding(authStatus)
      requireLogin = !!authStatus.requireLogin
      if (requireLogin) {
        // When login is required, only the server-verified session cookie is authoritative.
        isAuthenticatedState = !!authStatus.authenticated
        if (!isAuthenticatedState) {
          sessionStorage.removeItem('9router_auth')
          localStorage.removeItem('9router_auth')
        }
      } else {
        isAuthenticatedState = true
      }
    } catch {
      requireLogin = false
      isAuthenticatedState = true
    } finally {
      isAuthChecking = false
    }
  }

  onMount(() => {
    applyAnimationLevel()
    // A share link is read from the fragment on mount, and from the login stash
    // when the redirect to /login lost it. sessionStorage, not localStorage: a
    // pending link must not outlive the tab it was opened in.
    try {
      const stashed = sessionStorage.getItem('9router_pending_add')
      if (stashed) sessionStorage.removeItem('9router_pending_add')
      const rawHash = stashed || window.location.hash
      if (window.location.hash && rawHash) {
        window.history.replaceState(null, '', window.location.pathname + window.location.search)
      }
      const parsed = parseProviderShareHash(rawHash)
      if (Array.isArray(parsed)) pendingAddLinks = parsed
      else if (parsed) pendingAddLinks = [parsed]
    } catch {
      /* ignore malformed share hash */
    }
    // ?import=1 opens the paste surface directly. It is stashed for the same
    // reason the fragment is: navigate('login', true) drops the query string, so
    // an operator who arrives unauthenticated would otherwise land on the
    // dashboard instead of the paste surface.
    if (new URLSearchParams(window.location.search).get('import') === '1') {
      sessionStorage.setItem('9router_pending_import', '1')
    }
    if (sessionStorage.getItem('9router_pending_import') === '1') {
      sessionStorage.removeItem('9router_pending_import')
      isImportOpen = true
    }
    // Ctrl+K / Cmd+K opens the search palette from anywhere in the dashboard.
    // The guard on the modifier is what keeps a bare "k" from opening it while
    // the operator types in a field.
    function handlePaletteShortcut(event: KeyboardEvent) {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault()
        isPaletteOpen = !isPaletteOpen
      }
    }
    window.addEventListener('keydown', handlePaletteShortcut)
    const unsubscribeUnauthorized = onUnauthorized(() => {
      isAuthenticatedState = false
      requireLogin = true
      if (activeTab !== 'login') {
        navigate('login', true)
      }
    })

    checkAuth().then(() => {
      if (requireLogin && !isAuthenticatedState) {
        if (activeTab !== 'login') {
          navigate('login', true)
        }
      } else {
        if (activeTab === 'login') {
          navigate('endpoint', true)
        }
        loadData()
      }
    })

    const rawPath = window.location.pathname.replace(/\/+$/, '') || '/'
    if (isAuthenticatedState && (rawPath === '/' || rawPath === '/dashboard')) {
      window.history.replaceState({ tab: activeTab }, '', TAB_ROUTES[activeTab])
    }

    function handlePopState() {
      activeTab = pathToTab(window.location.pathname)
      selectedProviderId = parseProviderId(window.location.pathname)
      selectedComboGroupSlug = parseComboGroupSlug(window.location.pathname)
      selectedMedia = parseMediaProvider(window.location.pathname)
    }
    window.addEventListener('popstate', handlePopState)

    // Tabs whose own content is drawn from `connections` / `providerNodes`.
    // Every other tab (Usage, Quota, Token Saver, Settings, …) renders
    // nothing from these lists, so the poll below would be re-fetching 28 KB
    // every ten seconds for a page that cannot change.
    const READS_CONNECTIONS: ActiveTab[] = [
      'endpoint',
      'connections',
      'combos',
      'proxy-pools',
      'media-embedding',
      'media-image',
      'media-tts',
      'media-stt',
      'media-moderation',
      'media-video',
      'media-systemone',
      'media-web',
    ]
    const interval = setInterval(async () => {
      if (typeof document !== 'undefined' && document.hidden) return
      if (requireLogin && !isAuthenticatedState) return
      // A tab that does not draw these lists gets them from the navigation
      // that leaves it: `loadData()` runs on the way in, so the poll only has
      // to keep an already-visible list fresh.
      if (!READS_CONNECTIONS.includes(activeTab)) return
      try {
        const mergeConnections = connectionUpdates.beginRead()
        const [connsRes, nodesRes] = await Promise.all([
          api.getConnections().catch(() => null),
          api.getProviderNodes().catch(() => null)
        ])
        if (connsRes) connections = mergeConnections(connsRes)
        if (nodesRes) {
          providerNodes = nodesRes
          syncProviderNodeIcons(nodesRes)
          void autoDetectMissingNodeIcons(nodesRes)
        }
      } catch {
        // silent refresh error
      }
    }, 30000)

    return () => {
      clearInterval(interval)
      window.removeEventListener('popstate', handlePopState)
      window.removeEventListener('keydown', handlePaletteShortcut)
      unsubscribeUnauthorized()
    }
  })

  let activeConnectionsCount = $derived(connections.filter((c) => c.isActive === 1).length)
  // Connections whose last probe or request failed. `lastError` is what the
  // detail page reads, so the badge counts the same thing the operator would
  // see there rather than a second opinion about health.
  let failingConnections = $derived(
    connections.filter((c) => c.isActive === 1 && !!c.lastError).length
  )
  let selectedMediaCatalogItem = $derived.by(() => {
    if (!catalogLoaded || !selectedMedia) return null
    const cat = PROVIDER_CATALOG.find((p) => p.id === selectedMedia!.providerId)
    if (cat) return cat
    const node = providerNodes.find((n) => n.id === selectedMedia!.providerId)
    if (!node) return null
    return {
      id: node.id,
      name: node.name || node.id,
      category: 'custom' as const,
      alias: node.prefix || node.id,
      modelPrefix: node.prefix || node.id,
      color: '#6366F1',
      icon: node.type === 'custom-embedding' ? 'data_array' : 'hub',
      serviceKinds: [selectedMedia.kind],
      noAuth: node.type === 'custom-embedding',
      website: node.baseUrl,
    }
  })
  let selectedProviderMeta = $derived.by(() => {
    if (selectedMedia && selectedMediaCatalogItem) {
      const mediaNode = providerNodes.find((n) => n.id === selectedMedia!.providerId)
      return {
        id: selectedMedia.providerId,
        name: selectedMediaCatalogItem.name || selectedMedia.providerId,
        icon: getIconPath(selectedMedia.providerId, mediaNode?.apiType, mediaNode?.iconUrl)
      }
    }
    if (activeTab !== 'connections' || !selectedProviderId) return null
    const node = providerNodes.find((n) => n.id === selectedProviderId)
    const cat = catalogLoaded
      ? PROVIDER_CATALOG.find((p) => p.id === selectedProviderId)
      : undefined
    return {
      id: selectedProviderId,
      name: node?.name || cat?.name || selectedProviderId,
      icon: getIconPath(selectedProviderId, node?.apiType, node?.iconUrl)
    }
  })
  let selectedComboGroupMeta = $derived.by(() => {
    if (activeTab !== 'combos' || !selectedComboGroupSlug) return null
    if (selectedComboGroupSlug === UNGROUPED_GROUP_SLUG) {
      return { slug: UNGROUPED_GROUP_SLUG, name: 'Ungrouped' }
    }
    if (selectedComboGroupSlug === ALL_COMBOS_GROUP_SLUG) {
      return { slug: ALL_COMBOS_GROUP_SLUG, name: 'All Combos' }
    }
    const found = (settings.comboGroups || []).find((g) => g.slug === selectedComboGroupSlug)
    return {
      slug: selectedComboGroupSlug,
      name: found?.name || selectedComboGroupSlug,
    }
  })
  const pageMeta: Record<ActiveTab, { title: string; description: string }> = {
    login: { title: 'Login', description: 'Authenticate to access the dashboard' },
    endpoint: { title: 'Endpoint & Key', description: 'API endpoint and key configuration' },
    playground: { title: 'Playground', description: 'One chat turn through the gateway, no key needed' },
    chaos: { title: 'Chaos Mode', description: 'Send one task to many providers and compare the answers' },
    connections: { title: 'Providers & Endpoints', description: 'Manage your AI provider connections' },
    models: { title: 'Models', description: 'Choose which models /v1/models publishes' },
    combos: { title: 'Combo & Routing', description: 'Model combos and failover strategies' },
    // The two moved tabs are sections of the Usage page, so the TopBar keeps
    // the Usage title and the section's own header below it names the section.
    'usage-cache': { title: 'Usage & Analytics', description: 'Monitor your API usage, token consumption, and request logs' },
    'usage-compression': { title: 'Usage & Analytics', description: 'Monitor your API usage, token consumption, and request logs' },
    analytics: { title: 'Usage & Analytics', description: 'Monitor your API usage, token consumption, and request logs' },
    quota: { title: 'Quota Tracker', description: 'Track and manage your API quota limits' },
    'token-saver': { title: 'Token Saver', description: 'Compress prompts and outputs to save tokens' },
    'cli-tools': { title: 'CLI Tools', description: 'Configure CLI tools and API keys' },
    'media-embedding': { title: 'Embedding Models', description: 'Vector embeddings and semantic retrieval' },
    'media-image': { title: 'Text to Image', description: 'Image generation and transformation models' },
    'media-combos': { title: 'Media Combos', description: 'Ordered fallback chains for media endpoints' },
    'media-tts': { title: 'Text to Speech', description: 'Voice synthesis and audio generation models' },
    'media-stt': { title: 'Speech to Text', description: 'Audio transcription and speech recognition models' },
    'media-moderation': { title: 'Moderation', description: 'Content moderation and policy classification models' },
    'media-video': { title: 'Video', description: 'Manage your Video providers' },
    'media-systemone': { title: 'System One', description: 'Structured state evaluation models' },
    'media-web': { title: 'Web Fetch & Search', description: 'Configure web search and scrape tools' },
    'proxy-pools': { title: 'Proxy Pools', description: 'Manage your proxy pool configurations' },
    'model-breakers': { title: 'Model Breakers', description: 'Per-model circuit breakers — see which model is being held back and lift it' },
    skills: { title: 'Agent Skills', description: 'Copy a link and paste to your AI to use the gateway — no install needed' },
    'console-log': { title: 'Console Log', description: 'Live server console output' },
    terminal: { title: 'Console Log', description: 'Live server console output' },
    settings: { title: 'Settings', description: 'Manage your preferences and configuration' },
    security: {
      title: 'Security',
      description: 'Who can sign in, who can send requests, and what those requests may contain',
    },
    plans: { title: 'Plans', description: 'Per-key quota plans and policy resolution' },
    jailbreak: { title: 'Persona', description: 'Per-model system-prompt injection and Gemini safety bypass' },
    keys: { title: 'Endpoint & Key', description: 'API endpoint and key configuration' },
  }

  $effect(() => {
    document.title = branding.formatPageTitle(pageMeta[activeTab]?.title)
  })
  // The page arrives with the branding in it, so the operator's name and logo
  // are drawn from the first frame instead of replacing the project's own.
  const brand = $derived(branding.getBranding())
  let isUpdateModalOpen = $state(false)
  let systemUpdateInfo = $state<SystemVersionInfo | null>(null)
  let systemVersion = $state(typeof __APP_VERSION__ !== 'undefined' ? __APP_VERSION__ : '')
</script>

{#if isOAuthCallback}
  {#await loadView('oauth-callback') then { default: OAuthCallbackView }}
    <OAuthCallbackView />
  {/await}
{:else if isAuthChecking}
  <div class="min-h-screen flex items-center justify-center bg-bg p-4">
    <div class="text-center">
      <div class="inline-block animate-spin rounded-full h-8 w-8 border-b-2 border-primary"></div>
      <p class="text-text-muted mt-4">Loading...</p>
    </div>
  </div>
{:else if (requireLogin && !isAuthenticatedState) || activeTab === 'login'}
  {#await loadView('login')}
    <div class="min-h-screen flex items-center justify-center bg-bg p-4">
      <div class="inline-block animate-spin rounded-full h-8 w-8 border-b-2 border-primary"></div>
    </div>
  {:then { default: LoginView }}
    <LoginView
      onSuccess={() => {
        isAuthenticatedState = true
        loadData()
        if (activeTab === 'login') {
          navigate('endpoint')
        }
      }}
    />
  {/await}
{:else}
  <div class="flex h-screen w-full overflow-hidden bg-bg text-text-main font-body transition-colors duration-300">
    <Toasts />
    {#if isImportOpen}
      {#await loadView('modal-import-provider') then { default: ImportProviderModal }}
        <ImportProviderModal
          isOpen
          onClose={() => {
            isImportOpen = false
            // Drop ?import=1 so a reload does not reopen the modal.
            if (typeof window !== 'undefined' && window.location.search.includes('import=1')) {
              const url = new URL(window.location.href)
              url.searchParams.delete('import')
              window.history.replaceState({ tab: activeTab }, '', url.pathname + url.hash)
            }
          }}
          onImport={(links) => {
            isImportOpen = false
            pendingAddLinks = links
          }}
        />
      {/await}
    {/if}
    {#if pendingAddLinks.length}
      {#await loadView('modal-add-provider-link') then { default: AddProviderFromLinkModal }}
        <AddProviderFromLinkModal
          isOpen
          links={pendingAddLinks}
          onClose={() => (pendingAddLinks = [])}
          onDone={(prov, added, skipped) => {
            pendingAddLinks = []
            loadData()
            navigate('connections', false, prov)
            if (added > 0 || skipped > 0) {
              notifications.success(`${added} model(s) added to ${prov}${skipped ? `, ${skipped} skipped` : ''}`)
            } else {
              notifications.success(`Provider ${prov} added`)
            }
          }}
        />
      {/await}
    {/if}
    <!-- Mobile sidebar drawer backdrop -->
    {#if isMobileMenuOpen}
      <div
        class="fixed inset-0 z-40 bg-black/50 lg:hidden"
        onclick={() => (isMobileMenuOpen = false)}
        onkeydown={(e) => e.key === 'Escape' && (isMobileMenuOpen = false)}
        role="button"
        tabindex="-1"
        aria-label="Close menu backdrop"
      ></div>
    {/if}

    <!-- Left Sidebar -->
    <!-- z-50 is the mobile drawer's layer, above its backdrop at z-40. On
         desktop the wrapper returns to normal flow (lg:static), and an index
         there made it a sibling stacking context above the content column:
         every dialog opened inside <main> painted underneath the sidebar and
         lost its left edge (issue #729). lg:z-auto drops the index exactly
         where the drawer becomes the static column. -->
    <div
      class="fixed inset-y-0 left-0 z-50 lg:static lg:z-auto transition-transform duration-300 transform lg:transform-none {isMobileMenuOpen
        ? 'translate-x-0'
        : '-translate-x-full lg:translate-x-0 pointer-events-none lg:pointer-events-auto'}"
    >
      <Sidebar
        bind:activeTab
        navigate={(tab, replace) => {
          navigate(tab, replace, null)
        }}
        activeConnections={activeConnectionsCount}
        totalConnections={connections.length}
        comboCount={combos.length}
        apiKeyCount={apiKeys.length}
        failingConnections={failingConnections}
        onClose={() => (isMobileMenuOpen = false)}
        bind:showUpdateModal={isUpdateModalOpen}
        bind:updateInfo={systemUpdateInfo}
        hiddenNav={hiddenNav}
        navOrder={navOrder}
        brandName={brand.appName}
        brandLogo={brand.appLogoUrl}
        brandSubtitle={brand.appSubtitle}
        hideBrandFooter={brand.hideBrandFooter}
      />
    </div>

    <!-- Global Update Modal & Disconnected Overlay outside of transform containers -->
    {#if isUpdateModalOpen}
      {#await loadView('modal-update') then { default: UpdateModal }}
        <UpdateModal
          bind:isOpen={isUpdateModalOpen}
          updateInfo={systemUpdateInfo}
          currentVersion={systemVersion}
        />
      {/await}
    {/if}
    <!-- Global search: Ctrl+K / Cmd+K, or the button in the top bar. -->
    {#if isPaletteOpen}
      {#await loadView('modal-command-palette') then { default: CommandPalette }}
        <CommandPalette
          bind:isOpen={isPaletteOpen}
          onClose={() => (isPaletteOpen = false)}
          hiddenNav={hiddenNav}
          onNavigate={(route) => {
            // The palette hands back a route, not a tab: a model row points at the
            // endpoint page and a provider row at the providers page, so the route
            // is the only thing every row has in common.
            window.history.pushState({}, '', route)
            activeTab = pathToTab(route)
            selectedProviderId = parseProviderId(route)
            selectedComboGroupSlug = parseComboGroupSlug(route)
            selectedMedia = parseMediaProvider(route)
          }}
        />
      {/await}
    {/if}

    <!-- Main Viewport (TopBar + Scrollable Canvas) -->
    <div class="flex-1 flex flex-col min-w-0 h-full relative isolate">
      <!-- Faint grid background (upstream landing-grid) -->
      <div class="landing-grid absolute inset-0 pointer-events-none -z-10" aria-hidden="true"></div>

      <TopBar
        {activeTab}
        pageTitle={pageMeta[activeTab]?.title}
        pageDescription={pageMeta[activeTab]?.description}
        selectedProvider={selectedProviderMeta}
        onBackToProviders={() => navigate('connections', false, null)}
        selectedComboGroup={selectedComboGroupMeta}
        onBackToCombos={() => navigate('combos', false, null)}
        onMenuClick={() => (isMobileMenuOpen = !isMobileMenuOpen)}
        onLogout={() => {
          isAuthenticatedState = false
          navigate('login')
        }}
        onOpenSearch={() => (isPaletteOpen = true)}
        requireLogin={requireLogin}
        hideBrandFooter={settings.hideBrandFooter || false}
      />

      <!-- Canvas padding steps down on a phone: p-6/p-10 is a desktop
           register, a 390px viewport gets half of it, and the bottom inset
           keeps the iOS home indicator off the last control. -->
      <main
        class="flex-1 overflow-y-auto custom-scrollbar px-3 py-3 sm:px-5 sm:py-4 lg:px-6 lg:py-4 pb-safe {activeTab === 'models'
          ? 'flex flex-col overflow-hidden'
          : ''}"
      >
        <div class="mx-auto w-full {activeTab === 'console-log' || activeTab === 'terminal' ? '' : 'max-w-7xl'} {activeTab === 'models' ? 'flex min-h-0 flex-1 flex-col' : ''}">
          {#if isLoading}
            <div class="flex flex-col items-center justify-center h-[70vh] gap-3 text-text-muted">
              <Loader2 class="w-7 h-7 animate-spin text-brand-500" />
              <span class="font-code text-xs">Connecting to {brand.appName || 'Gateway'}{typeof window !== 'undefined' && window.location.port ? ' (:' + window.location.port + ')' : ''}...</span>
            </div>
          {:else}
            {#if activeTab === 'endpoint'}
              {#await loadView('endpoint') then { default: EndpointView }}
                <EndpointView {apiKeys} {settings} onRefresh={loadData} navigate={(tab) => navigate(tab)} />
              {/await}
            {:else if activeTab === 'playground'}
              {#await loadView('playground') then { default: PlaygroundView }}
                <PlaygroundView {connections} {providerNodes} />
              {/await}
            {:else if activeTab === 'chaos'}
              {#await loadView('chaos') then { default: ChaosView }}
                <ChaosView />
              {/await}
            {:else if activeTab === 'connections'}
              {#await loadView('connections') then { default: ConnectionsView }}
                <ConnectionsView
                  {connections}
                  onToggleConnection={connectionUpdates.toggle}
                  onSetConnectionsActive={connectionUpdates.setMany}
                  {providerNodes}
                  onRefresh={loadData}
                  bind:selectedProviderId
                  onSelectProvider={(id) => navigate('connections', false, id)}
                  onBackToOverview={() => navigate('connections', false, null)}
                  onImport={() => (isImportOpen = true)}
                />
              {/await}
            {:else if activeTab === 'models'}
              {#await loadView('models') then { default: ModelsView }}
                <ModelsView onOpenProviders={() => navigate('connections')} />
              {/await}
            {:else if activeTab === 'combos'}
              {#await loadView('combos') then { default: CombosView }}
                <CombosView
                  {combos}
                  {connections}
                  {providerNodes}
                  initialSettings={settings}
                  onRefresh={loadData}
                  bind:isCreatingOpen={isCreateComboOpen}
                  selectedGroupSlug={selectedComboGroupSlug}
                  onSelectGroup={(slug) => navigate('combos', false, slug)}
                  onBackToGroups={() => navigate('combos', false, null)}
                />
              {/await}
            {:else if activeTab === 'analytics' || activeTab === 'usage-cache' || activeTab === 'usage-compression'}
              <!-- Cache and Compression Analytics are Usage sections (#200);
                   AnalyticsView renders all four sections under one header. -->
              {#await loadView('analytics') then { default: AnalyticsView }}
                <AnalyticsView {connections} {providerNodes} tab={activeTab} onNavigate={(next) => navigate(next)} />
              {/await}
            {:else if activeTab === 'quota'}
              {#await loadView('quota') then { default: QuotaTrackerView }}
                <QuotaTrackerView
                  {connections}
                  onSelectProvider={(id) => navigate('connections', false, id)}
                  onRefresh={loadData}
                />
              {/await}
            {:else if activeTab === 'token-saver'}
              {#await loadView('token-saver') then { default: TokenSaverView }}
                <TokenSaverView {settings} onRefresh={loadData} />
              {/await}
            {:else if activeTab === 'cli-tools'}
              {#await loadView('cli-tools') then { default: CliToolsView }}
                <CliToolsView {apiKeys} onRefresh={loadData} />
              {/await}
            {:else if activeTab === 'media-embedding'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind="embedding"
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-embedding')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-kind') then { default: MediaKindView }}
                  <MediaKindView
                    kind="embedding"
                    {connections}
                    {providerNodes}
                    {apiKeys}
                    {settings}
                    {combos}
                    onRefresh={loadData}
                    onSelectProvider={(k, id) => navigateMediaProvider(k, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'media-combos'}
              {#await loadView('media-combos') then { default: MediaCombosView }}
                <MediaCombosView {combos} onRefresh={loadData} />
              {/await}
            {:else if activeTab === 'media-image'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind="image"
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-image')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-kind') then { default: MediaKindView }}
                  <MediaKindView
                    kind="image"
                    {connections}
                    {providerNodes}
                    {apiKeys}
                    {settings}
                    {combos}
                    onRefresh={loadData}
                    onSelectProvider={(k, id) => navigateMediaProvider(k, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'media-tts'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind="tts"
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-tts')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-kind') then { default: MediaKindView }}
                  <MediaKindView
                    kind="tts"
                    {connections}
                    {providerNodes}
                    {apiKeys}
                    {settings}
                    {combos}
                    onRefresh={loadData}
                    onSelectProvider={(k, id) => navigateMediaProvider(k, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'media-stt'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind="stt"
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-stt')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-kind') then { default: MediaKindView }}
                  <MediaKindView
                    kind="stt"
                    {connections}
                    {providerNodes}
                    {apiKeys}
                    {settings}
                    {combos}
                    onRefresh={loadData}
                    onSelectProvider={(k, id) => navigateMediaProvider(k, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'media-moderation'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind="moderation"
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-moderation')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-kind') then { default: MediaKindView }}
                  <MediaKindView
                    kind="moderation"
                    {connections}
                    {providerNodes}
                    {apiKeys}
                    {settings}
                    {combos}
                    onRefresh={loadData}
                    onSelectProvider={(k, id) => navigateMediaProvider(k, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'media-video'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind="video"
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-video')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-kind') then { default: MediaKindView }}
                  <MediaKindView
                    kind="video"
                    {connections}
                    {providerNodes}
                    {apiKeys}
                    {settings}
                    {combos}
                    onRefresh={loadData}
                    onSelectProvider={(k, id) => navigateMediaProvider(k, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'media-systemone'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind={selectedMedia.kind as any}
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-systemone')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-kind') then { default: MediaKindView }}
                  <MediaKindView
                    kind="systemone"
                    {connections}
                    {providerNodes}
                    {apiKeys}
                    {settings}
                    {combos}
                    onRefresh={loadData}
                    onSelectProvider={(k, id) => navigateMediaProvider(k, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'media-web'}
              {#if selectedMedia && selectedMediaCatalogItem}
                {#await loadView('media-detail') then { default: MediaProviderDetail }}
                  <MediaProviderDetail
                    provider={selectedMediaCatalogItem}
                    kind={selectedMedia.kind as any}
                    {connections}
                    {apiKeys}
                    {settings}
                    onBack={() => {
                      selectedMedia = null
                      navigate('media-web')
                    }}
                    onRefresh={loadData}
                  />
                {/await}
              {:else}
                {#await loadView('media-web') then { default: MediaWebView }}
                  <MediaWebView
                    {connections}
                    {combos}
                    {settings}
                    onRefresh={loadData}
                    onSelectProvider={(kind, id) => navigateMediaProvider(kind, id)}
                  />
                {/await}
              {/if}
            {:else if activeTab === 'proxy-pools'}
              {#await loadView('proxy-pools') then { default: ProxyPoolsView }}
                <ProxyPoolsView />
              {/await}
            {:else if activeTab === 'model-breakers'}
              {#await loadView('model-breakers') then { default: ModelBreakerView }}
                <ModelBreakerView />
              {/await}
            {:else if activeTab === 'skills'}
              {#await loadView('skills') then { default: SkillsView }}
                <SkillsView />
              {/await}
            {:else if activeTab === 'console-log' || activeTab === 'terminal'}
              {#await loadView('terminal') then { default: TerminalView }}
                <TerminalView />
              {/await}
            {:else if activeTab === 'settings'}
              {#await loadView('settings') then { default: ProfileSettingsView }}
                <ProfileSettingsView {settings} onRefresh={loadData} />
              {/await}
            {:else if activeTab === 'security'}
              {#await loadView('security') then { default: SecurityPanel }}
                <SecurityPanel />
              {/await}
            {:else if activeTab === 'plans'}
              {#await loadView('plans') then { default: PlansView }}
                <PlansView />
              {/await}
            {:else if activeTab === 'jailbreak'}
              {#await loadView('jailbreak') then { default: JailbreakView }}
                <JailbreakView />
              {/await}
            {/if}
          {/if}
        </div>
      </main>
    </div>
  </div>
{/if}

<StepUpDialog />
