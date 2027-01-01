// Memoized dynamic loaders for dashboard views and heavy modals.
//
// Caching each Promise by key guarantees two things:
// 1. Each route ships in its own chunk, so opening /login or a single tab on a
//    low-end phone never parses the full ~2 MB dashboard bundle.
// 2. Returning the same Promise reference across prop updates keeps Svelte's
//    {#await} block from unmounting the active view when connections/settings
//    refresh in the background.

const loaders = {
  analytics: () => import('../components/analytics/AnalyticsView.svelte'),
  chaos: () => import('../components/ChaosView.svelte'),
  'cli-tools': () => import('../components/CliToolsView.svelte'),
  combos: () => import('../components/combos/CombosView.svelte'),
  connections: () => import('../components/connections/ConnectionsView.svelte'),
  endpoint: () => import('../components/EndpointView.svelte'),
  jailbreak: () => import('../components/JailbreakView.svelte'),
  login: () => import('../components/LoginView.svelte'),
  'media-detail': () => import('../components/media/MediaProviderDetail.svelte'),
  'media-combos': () => import('../components/media/MediaCombosView.svelte'),
  'media-kind': () => import('../components/media/MediaKindView.svelte'),
  'media-web': () => import('../components/media/MediaWebView.svelte'),
  'model-breakers': () => import('../components/ModelBreakerView.svelte'),
  models: () => import('../components/ModelsView.svelte'),
  'oauth-callback': () => import('../components/connections/OAuthCallbackView.svelte'),
  plans: () => import('../components/plans/PlansView.svelte'),
  playground: () => import('../components/PlaygroundView.svelte'),
  'proxy-pools': () => import('../components/ProxyPoolsView.svelte'),
  quota: () => import('../components/QuotaTrackerView.svelte'),
  security: () => import('../components/security/SecurityPanel.svelte'),
  settings: () => import('../components/ProfileSettingsView.svelte'),
  skills: () => import('../components/SkillsView.svelte'),
  terminal: () => import('../components/TerminalView.svelte'),
  'token-saver': () => import('../components/TokenSaverView.svelte'),
  'modal-command-palette': () => import('../components/CommandPalette.svelte'),
  'modal-update': () => import('../components/UpdateModal.svelte'),
  'modal-import-provider': () => import('../components/connections/ImportProviderModal.svelte'),
  'modal-add-provider-link': () => import('../components/connections/AddProviderFromLinkModal.svelte'),
} as const

export type LazyViewKey = keyof typeof loaders

const cache = new Map<LazyViewKey, Promise<unknown>>()

export function loadView<K extends LazyViewKey>(key: K): ReturnType<(typeof loaders)[K]> {
  let pending = cache.get(key)
  if (!pending) {
    pending = loaders[key]().catch((err) => {
      cache.delete(key)
      throw err
    })
    cache.set(key, pending)
  }
  return pending as ReturnType<(typeof loaders)[K]>
}
