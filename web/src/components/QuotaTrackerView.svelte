<script lang="ts">
  // Port of Next.js ProviderLimits page logic for the Go dashboard quota page.
  // Matches upstream behavior: paginated provider fetch, per-connection quota
  // fetch + localStorage cache, auto-refresh w/ countdown + page visibility,
  // Claude throttling, provider/account filters, codex sort, expiring-first,
  // bulk turn off empty / on available, quota hide/show via settings,
  // and per-connection refresh/toggle/delete actions.
  import { onMount, untrack } from 'svelte'
  import { Loader2 } from 'lucide-svelte'
  import ClaudeCacheTtl from './quota/ClaudeCacheTtl.svelte'
  import {
    api,
    type AutoClawCheckinResult,
    type CodexResetCredit,
    type ConnectionUsageResponse,
    type GLMResetCard,
    type MiniMaxCheckinResult,
    type ProviderConnection,
  } from '../api/client'
  import {
    getCodexResetCreditExpiryLabel,
    getResetCreditConfirmation,
    getResetCreditWindowTitle,
    newResetCreditIdempotencyKey,
  } from '../lib/codexResetCredit'
  import { formatPlanExpiry, getPlanBadge, planLabel } from '../lib/planBadge'
  import { PROVIDER_CATALOG } from '../lib/providers'
  import { copyToClipboard } from '../lib/clipboard'
  import { emailPrivacy, formatEmailLabel } from '../lib/privacy'
  import { moveBeforeInList, moveInList } from '../lib/orderList'
  import Toggle from '../lib/ui/Toggle.svelte'
  import Menu from '../lib/ui/Menu.svelte'
  import MenuItem from '../lib/ui/MenuItem.svelte'
  import { maxPanelWidth, placePanel, placementStyle } from '../lib/ui/menuPosition'
  import { portal } from '../lib/ui/portal'
  import { getIconPath } from './connections/types'
  import EditConnectionModal, { type ConnectionUpdate } from './connections/EditConnectionModal.svelte'
  import QuotaTable from './quota/QuotaTable.svelte'
  import QuotaResetModals from './QuotaResetModals.svelte'
  import AddOAuthModal from './quota/AddOAuthModal.svelte'
  import AutoPingScheduleModal, {
    type AutoPingSaveResult,
    type AutoPingSchedule,
  } from './quota/AutoPingScheduleModal.svelte'
  import {
    ACCOUNT_FILTER_OPTIONS,
    ACCOUNT_PAGE_SIZE_MAX,
    ACCOUNT_PAGE_SIZE_OPTIONS,
    isConnectionEligibleForBulkEnable,
    AUTO_REFRESH_STORAGE_KEY,
    CLAUDE_REFRESH_INTERVAL_MS,
    DEPLETED_QUOTA_THRESHOLD,
    PROVIDER_ORDER_STORAGE_KEY,
    QUOTA_SORT_OPTIONS,
    REFRESH_INTERVAL_MS,
    buildLoadingState,
    calculatePercentage,
    filterQuotaStateByConnections,
    filterQuotasByVisibility,
    getConnectionsEmptyMessage,
    getConnectionsPaginationSummary,
    getConnectionLabel,
    getHiddenQuotaRows,
    groupConnectionsByProvider,
    orderProviderGroups,
    getProviderOptions,
    getQuotaCache,
    getQuotaVisibilityKey,
    getSafePagination,
    getSafeTotals,
    parseQuotaData,
    setQuotaCache,
    shouldResetPage,
    sortVisibleConnections,
    type Pagination,
    type ProviderConnectionLike,
    type QuotaEntry,
    type QuotaVisibility,
    type Totals,
  } from './quota/types'
  import {
    QUOTA_FETCH_CONCURRENCY,
    runQuotaFetchCycle,
    type QuotaFetchTarget,
  } from './quota/fetch'
  import {
    describeOffQuota,
    getOfflineQuotaView,
    isQuotaReadAllowed,
  } from './quota/connections'

  const CONNECTIONS_PAGE_SIZE = 20

  /**
   * The shape one provider's auto-ping settings key holds on the server.
   *
   * Two independent halves, exactly as upstream stores them
   * (src/shared/services/quotaAutoPing.js:289-290): `connections` says which
   * accounts opt into the reactive ping, `schedules` says when each account is
   * pinged on its own wall-clock slots. The dashboard only edits the first
   * half today, so the second is carried along verbatim on every write.
   */
  interface AutoPingSettings {
    connections?: Record<string, boolean>
    schedules?: Record<string, unknown>
    model?: string
  }

  interface Props {
    connections?: ProviderConnection[]
    onSelectProvider?: (id: string) => void
    onRefresh?: () => void
  }

  let {
    connections: initialConns = [],
    onSelectProvider,
  }: Props = $props()

  // ─── State ─────────────────────────────────────────────────────────────────
  let connections = $state<ProviderConnection[]>([])
  let quotaData = $state<Record<string, QuotaEntry>>({})
  let quotaCache = $state<Record<string, QuotaEntry>>({})
  function readQuotaCache(): Record<string, QuotaEntry> {
    try {
      return getQuotaCache()
    } catch {
      return {}
    }
  }
  let quotaLoading = $state<Record<string, boolean>>({})
  let quotaErrors = $state<Record<string, string>>({})
  // MiniMax Code daily check-in: last outcome per account + per-row busy flag.
  let minimaxCheckins = $state<Record<string, MiniMaxCheckinResult>>({})
  let minimaxCheckinBusy = $state<Record<string, boolean>>({})
  // AutoClaw daily sign-in: last manually-claimed outcome per account + busy flag.
  // Reactive, but written ONLY by the operator's own click below — never by a
  // mount-time load. The mount load's extra request disturbed the quota fetch
  // cycle and detached every card button (autoPingSchedule failed 5/5 with
  // it, passed 5/5 without); a click happens after the cycle settles, so
  // updating the label then is safe.
  let autoclawCheckins = $state<Record<string, AutoClawCheckinResult>>({})
  let autoclawCheckinBusy = $state<Record<string, boolean>>({})
  let autoRefresh = $state(true)
  let hasHydratedAutoRefresh = $state(false)
  let refreshingAll = $state(false)
  let countdown = $state(60)
  let connectionsLoading = $state(true)
  let deletingId = $state<string | null>(null)
  let togglingId = $state<string | null>(null)
  let bulkToggling = $state(false)

  // Layout mode: 'circle' (compact circular radial gauge) vs 'bar' (classic horizontal bar)
  // Default to 'circle' on mobile/Android or stored preference
  function initQuotaLayout(): 'circle' | 'bar' {
    if (typeof window === 'undefined') return 'circle'
    const stored = localStorage.getItem('quota_layout_mode')
    if (stored === 'bar' || stored === 'circle') return stored
    return 'circle'
  }
  let quotaLayout = $state<'circle' | 'bar'>(initQuotaLayout())

  function toggleQuotaLayout() {
    quotaLayout = quotaLayout === 'circle' ? 'bar' : 'circle'
    if (typeof window !== 'undefined') {
      localStorage.setItem('quota_layout_mode', quotaLayout)
    }
  }

  let showAddOAuthModal = $state(false)

  // Filters
  let providerFilter = $state('all')
  let providerOptions = $state<string[]>([])
  let providerMenuOpen = $state(false)
  // The provider panel is `position: fixed` so it cannot be clipped by the
  // page's scroll container; measuring it against the trigger keeps it on
  // screen at phone widths (issue #224).
  let providerDropdownRoot: HTMLDivElement | null = $state(null)
  let providerDropdownPanel: HTMLDivElement | null = $state(null)
  let providerPanelStyle = $state('')

  /** The panel's preferred width, capped against the viewport at placement. */
  const PROVIDER_PANEL_MIN_WIDTH = '16rem'

  function placeProviderPanel(): void {
    const trigger = providerDropdownRoot?.querySelector('button')
    if (!trigger || !providerDropdownPanel) return
    providerPanelStyle = `${placementStyle(
      placePanel({
        align: 'left',
        rect: trigger.getBoundingClientRect(),
        panelWidth: providerDropdownPanel.offsetWidth,
      }),
    )};max-width:${maxPanelWidth()};min-width:min(${PROVIDER_PANEL_MIN_WIDTH}, ${maxPanelWidth()})`
  }

  let accountFilter = $state('all')
  let quotaSortMode = $state('default')
  let expiringFirst = $state(false)

  // The panel's width is only known once it renders, so placement runs on the
  // render that opens it rather than on the click.
  $effect(() => {
    if (providerMenuOpen && providerDropdownPanel) placeProviderPanel()
  })

  // Pagination
  let page = $state(1)
  let pageSize = $state(CONNECTIONS_PAGE_SIZE)
  let customPageSizeInput = $state(String(CONNECTIONS_PAGE_SIZE))
  let pagination = $state<Pagination>({
    page: 1,
    pageSize: CONNECTIONS_PAGE_SIZE,
    total: 0,
    totalPages: 1,
  })
  let totals = $state<Totals>({ eligibleConnections: 0, providerFilteredConnections: 0 })

  // Quota visibility (hidden rows), persisted via /api/settings quotaVisibility
  let quotaVisibility = $state<QuotaVisibility>({})
  // Provider section order, kept per-browser: which provider the operator cares
  // about first is a reading preference for this screen, not a gateway policy.
  // Unknown ids are ignored at render time and new providers append, so a stale
  // list degrades instead of hiding a section.
  let providerOrder = $state<string[]>(readProviderOrder())
  let dragProvider = $state<string | null>(null)
  let dragTargetProvider = $state<{ id: string; before: boolean } | null>(null)
  type AutoPingProvider = 'claude' | 'codex' | 'commandcode-goat'
  type AutoPingScheduleEntry = AutoPingSchedule | { enabled: false } | unknown
  let autoPingMaps = $state<Record<AutoPingProvider, Record<string, boolean>>>({
    claude: {},
    codex: {},
    'commandcode-goat': {},
  })
  // The schedule half of the same settings key. It is kept apart from
  // autoPingMaps because the two are independent: the switch says "ping this
  // account when its window resets", the schedule says "ping it at 09:30 /
  // 14:30 / 19:30". Writing one must not delete the other.
  let autoPingSchedules = $state<Record<AutoPingProvider, Record<string, AutoPingScheduleEntry>>>({
    claude: {},
    codex: {},
    'commandcode-goat': {},
  })
  let autoPingModels = $state<Record<AutoPingProvider, string>>({
    claude: '',
    codex: '',
    'commandcode-goat': '',
  })

  // The connection whose auto-ping settings are being edited. Null closes the
  // modal; the modal seeds its own fields from the same two maps the row reads,
  // so opening it twice in a row cannot show a stale schedule.
  let autoPingEditing = $state<ProviderConnection | null>(null)

  // The operator's own zone for the schedule preview. The browser is the only
  // place that knows it, and it must not be the process default: the dashboard
  // and the scheduler can run in different zones (a container in UTC, a browser
  // in Asia/Ho_Chi_Minh), and a preview labelled with the wrong zone is worse
  // than no preview.
  const localTimezone = $derived(
    (() => {
      try {
        return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
      } catch {
        return 'UTC'
      }
    })()
  )

  // Edit modal state. The modal itself owns its fields and payload (issue #158).
  let editingConnection = $state<ProviderConnection | null>(null)
  let copiedArnId = $state<string | null>(null)

  // Timers
  let intervalTimer: ReturnType<typeof setInterval> | null = null
  let countdownTimer: ReturnType<typeof setInterval> | null = null
  let tickCount = 0
  let mounted = $state(false)

  // ─── Helpers ───────────────────────────────────────────────────────────────

  // One controller covers both the connection list and its quota requests.
  let quotaCycleController: AbortController | null = null

  async function fetchQuotasFor(
    targets: QuotaFetchTarget[],
    visible: ProviderConnection[],
    force: boolean,
    signal: AbortSignal,
  ): Promise<void> {
    const targetsToFetch = targets.filter((t) => isQuotaReadAllowed(t))
    quotaErrors = filterQuotaStateByConnections(quotaErrors, visible)
    quotaData = filterQuotaStateByConnections(quotaData, visible)
    quotaLoading = buildLoadingState(targetsToFetch)

    await runQuotaFetchCycle<ConnectionUsageResponse>({
      targets: targetsToFetch,
      signal,
      concurrency: QUOTA_FETCH_CONCURRENCY,
      force,
      fetch: (target, isForced) =>
        api.getConnectionUsage(target.id, isForced, signal),
      onResult: (target, data) => {
        const quotaEntry: QuotaEntry = {
          quotas: parseQuotaData(target.provider, data),
          plan: data?.plan || null,
          message: data?.message || null,
          raw: data,
        }
        quotaData = { ...quotaData, [target.id]: quotaEntry }
        quotaErrors = { ...quotaErrors, [target.id]: '' }
        quotaLoading = { ...quotaLoading, [target.id]: false }
        setQuotaCache(target.id, quotaEntry)
        quotaCache = readQuotaCache()
      },
      onError: (target, error) => {
        quotaLoading = { ...quotaLoading, [target.id]: false }
        const message = error instanceof Error ? error.message : String(error)
        // 404-style: the connection was deleted underneath the page, which is
        // not a failure worth showing on a row that is about to disappear.
        if (message.toLowerCase().includes('not found')) return
        // A turned-off connection is refused by the backend (PR #2538); that
        // is operator state, not a quota failure. Keep the retained reading.
        if (/turned off/i.test(message)) return
        quotaErrors = { ...quotaErrors, [target.id]: message || 'Failed to fetch quota' }
      },
    })
  }

  const KIRO_METHOD_LABELS: Record<string, string> = {
    'builder-id': 'AWS Builder ID',
    idc: 'IAM Identity Center',
    google: 'Google',
    github: 'GitHub',
    imported: 'Imported Token',
    api_key: 'API Key',
  }

  const AUTO_PING_SETTINGS_KEYS: Record<string, string> = {
    claude: 'claudeAutoPing',
    codex: 'codexAutoPing',
    'commandcode-goat': 'commandcode-goatAutoPing',
  }

  const AUTO_PING_TOOLTIPS: Record<string, string> = {
    claude: 'When your 5h quota runs out, auto-sends a request the moment it resets so a new window starts right away.',
    codex: 'Auto-starts the next 5h Codex window after reset by sending a tiny request. Consumes a small amount of quota.',
    'commandcode-goat':
      'Auto-starts the next 5h Command Code window after reset by sending a tiny request. Consumes a small amount of quota.',
  }

  // Antigravity names every account "Antigravity" in currentTier, so the label
  // comes from paidTier. Free and Plus share baseline quotas: when the provider
  // reports no paid tier the response cannot separate them, and the badge says
  // so instead of picking one.
  const ANTIGRAVITY_AMBIGUOUS_PLAN_TIP =
    'Antigravity reports Free or Plus; this response does not distinguish them.'

  // isAmbiguousPlan reads the server's own flag; the badge never re-derives the
  // uncertainty from the display text.
  function isAmbiguousPlan(raw: unknown): boolean {
    return (raw as { planAmbiguous?: unknown } | undefined)?.planAmbiguous === true
  }

  // Auto-ping was oauth-only because claude and codex are. Command Code
  // authenticates with a bearer key, so its row is eligible without oauth.
  function supportsAutoPing(conn: ProviderConnection): boolean {
    if (conn.provider === 'commandcode-goat') return true
    return (conn.provider === 'claude' || conn.provider === 'codex') && conn.authType === 'oauth'
  }

  function kiroMethodLabel(conn: ProviderConnectionLike): string {
    const m = (conn.providerSpecificData as Record<string, unknown> | undefined)?.authMethod as string | undefined
    if (m && KIRO_METHOD_LABELS[m]) return KIRO_METHOD_LABELS[m]
    return conn.authType === 'api_key' ? 'API Key' : 'OAuth'
  }

  function kiroRegion(conn: ProviderConnectionLike): string {
    const r = (conn.providerSpecificData as Record<string, unknown> | undefined)?.region as string | undefined
    if (r) return r
    const arn = (conn.providerSpecificData as Record<string, unknown> | undefined)?.profileArn
    const seg = typeof arn === 'string' ? arn.split(':')[3] : ''
    return seg || ''
  }

  function getConnectionSecondaryLabel(conn: ProviderConnectionLike): string | null {
    if (conn.name?.trim() && conn.email?.trim() && conn.name.trim() !== conn.email.trim()) {
      return conn.email.trim()
    }
    if (conn.name?.trim() && conn.displayName?.trim() && conn.name.trim() !== conn.displayName.trim()) {
      return conn.displayName.trim()
    }
    return null
  }

  // planBadgeOf reads the plan block off one connection's usage response. The
  // tier and, where the provider reports one, its end date are not quota
  // windows, so they are drawn as a badge in the card header rather than as a
  // row in the table. Only Codex carries an expiry: Anthropic's OAuth profile
  // reports the seat and never when it lapses.
  function planBadgeOf(connectionId: string) {
    return getPlanBadge(quotaData[connectionId]?.raw)
  }
  function getCodexResetCreditCount(quota?: QuotaEntry): number {
    const value = (quota?.raw as { resetCredits?: { availableCount?: unknown } } | undefined)?.resetCredits?.availableCount
    const count = typeof value === 'number' ? value : Number(value)
    return Number.isFinite(count) ? Math.max(0, count) : 0
  }

  // Codex reset credits. The counter on the row only says how many are left;
  // opening the chooser is what lists them, so the button costs nothing until
  // it is used.
  let resetCreditConn = $state<ProviderConnection | null>(null)
  let resetCreditList = $state<CodexResetCredit[]>([])
  let resetCreditSelected = $state('')
  let resetCreditLoading = $state(false)

  // ZCode campaign claims (upstream #2196) open through the shared
  // QuotaResetModals; the fork keeps its own inline Codex and GLM dialogs, so
  // only the 'zcode' kind is ever requested here.
  let resetRequest = $state<{ kind: 'codex' | 'glm' | 'zcode'; conn: ProviderConnection | null; n: number }>({
    kind: 'zcode',
    conn: null,
    n: 0,
  })
  let resetCreditConsuming = $state(false)
  let resetCreditError = $state('')
  // One key per open session, reused across a retry so a double submit or a
  // retried request cannot redeem the same credit twice.
  let resetCreditIdempotencyKey = $state('')
  // availableCount drives the empty-state wording: a positive count with an
  // empty list means the details could not be read, which is a different
  // situation from having no credits at all.
  let resetCreditCount = $state(0)
  let resetCreditConfirming = $state(false)
  let resetCreditPending = $state<CodexResetCredit | null>(null)

  // GLM Reset Cards (Z.ai international). Mirrors the Codex reset credits flow.
  let glmResetCardConn = $state<ProviderConnection | null>(null)
  let glmResetCardList = $state<GLMResetCard[]>([])
  let glmResetCardSelected = $state('')
  let glmResetCardLoading = $state(false)
  let glmResetCardConsuming = $state(false)
  let glmResetCardError = $state('')
  let glmResetCardCount = $state(0)
  let glmResetCardConfirming = $state(false)
  let glmResetCardPending = $state<GLMResetCard | null>(null)
  let zcodeClaimConsuming = $state(false)

  // Redeeming spends the credit for good, so the chooser is two-step: pick a
  // credit, then confirm the irreversible action. Ported from OmniRoute's
  // CodexResetCreditsModal.
  function requestResetCredit(credit: CodexResetCredit) {
    if (resetCreditConsuming) return
    resetCreditPending = credit
    resetCreditConfirming = true
    resetCreditError = ''
  }

  function backToResetCreditList() {
    if (resetCreditConsuming) return
    resetCreditConfirming = false
    resetCreditPending = null
    resetCreditError = ''
  }

  function openZcodeClaims(conn: ProviderConnection) {
    resetRequest = { kind: 'zcode', conn, n: resetRequest.n + 1 }
  }


  function closeResetCredits() {
    if (resetCreditConsuming) return
    resetCreditConn = null
    resetCreditList = []
    resetCreditSelected = ''
    resetCreditError = ''
    resetCreditCount = 0
    resetCreditConfirming = false
    resetCreditPending = null
    resetCreditIdempotencyKey = ''
  }

  async function openResetCredits(conn: ProviderConnection) {
    resetCreditConn = conn
    resetCreditList = []
    resetCreditSelected = ''
    resetCreditError = ''
    resetCreditCount = 0
    resetCreditConfirming = false
    resetCreditPending = null
    // Mint here, not at declare time: an empty key is not "no key", it is a
    // key the server replaces with a fresh one per request, which is exactly
    // the double-redeem this was meant to prevent. Every attempt within one
    // open session then shares a key, so a retried or double-submitted confirm
    // cannot spend a second credit.
    resetCreditIdempotencyKey = newResetCreditIdempotencyKey()
    resetCreditLoading = true
    try {
      const res = conn.provider === 'claude'
        ? await api.listClaudeResetCredits(conn.id)
        : await api.listCodexResetCredits(conn.id)
      if (res?.error) {
        resetCreditError = res.error
        resetCreditList = []
        return
      }
      resetCreditList = res?.credits ?? []
      resetCreditCount = res?.availableCount ?? 0
      // The server returns them soonest-expiry first, so the default choice is
      // the one that frees the quota soonest.
      resetCreditSelected = resetCreditList[0]?.selectionToken ?? ''
    } catch (err) {
      resetCreditError = err instanceof Error ? err.message : 'Failed to load reset credits.'
    } finally {
      resetCreditLoading = false
    }
  }

  async function confirmResetCredit() {
    const conn = resetCreditConn
    const credit = resetCreditPending
    // The token is carried from the confirm step, not the radio selection, so
    // exactly the credit the warning was shown for is the one that gets spent.
    // An empty key would let the server mint a fresh one per request, which is
    // the double-spend this guard exists to prevent — refuse rather than send one.
    if (!conn || !credit || resetCreditConsuming || !resetCreditIdempotencyKey) return
    resetCreditConsuming = true
    resetCreditError = ''
    try {
      const res = conn.provider === 'claude'
        ? await api.consumeClaudeResetCredit(conn.id, credit.selectionToken, resetCreditIdempotencyKey)
        : await api.consumeCodexResetCredit(conn.id, credit.selectionToken, resetCreditIdempotencyKey)
      if (res?.error) {
        resetCreditError = res.error
        return
      }
      resetCreditConn = null
      resetCreditList = []
      resetCreditSelected = ''
      // The quota windows are what the user reset, so re-read them rather than
      // leaving a stale reading on screen.
      await refreshProvider(conn.id, conn.provider)
    } catch (err) {
      resetCreditError = err instanceof Error ? err.message : 'Failed to redeem the reset credit.'
    } finally {
      resetCreditConsuming = false
    }
  }

  // GLM Reset Cards handlers
  function requestGlmResetCard(credit: GLMResetCard) {
    if (glmResetCardConsuming) return
    glmResetCardPending = credit
    glmResetCardConfirming = true
    glmResetCardError = ''
  }

  function backToGlmResetCardList() {
    if (glmResetCardConsuming) return
    glmResetCardConfirming = false
    glmResetCardPending = null
    glmResetCardError = ''
  }

  function closeGlmResetCards() {
    if (glmResetCardConsuming) return
    glmResetCardConn = null
    glmResetCardList = []
    glmResetCardSelected = ''
    glmResetCardError = ''
    glmResetCardCount = 0
    glmResetCardConfirming = false
    glmResetCardPending = null
  }

  async function openGlmResetCards(conn: ProviderConnection) {
    glmResetCardConn = conn
    glmResetCardList = []
    glmResetCardSelected = ''
    glmResetCardError = ''
    glmResetCardCount = 0
    glmResetCardConfirming = false
    glmResetCardPending = null
    glmResetCardLoading = true
    try {
      const res = await api.getGlmResetCards(conn.id)
      if (res?.error) {
        glmResetCardError = res.error
        glmResetCardList = []
        return
      }
      glmResetCardList = res?.cards ?? []
      glmResetCardCount = res?.availableCount ?? 0
      // The server returns them soonest-expiry first, so the default choice is
      // the one that frees the quota soonest.
      glmResetCardSelected = glmResetCardList[0]?.recordId ?? ''
    } catch (err) {
      glmResetCardError = err instanceof Error ? err.message : 'Failed to load GLM reset cards.'
    } finally {
      glmResetCardLoading = false
    }
  }

  async function confirmGlmResetCard() {
    const conn = glmResetCardConn
    const credit = glmResetCardPending
    if (!conn || !credit || glmResetCardConsuming) return
    glmResetCardConsuming = true
    glmResetCardError = ''
    try {
      const res = await api.redeemGlmResetCard(conn.id, { recordId: credit.recordId, type: credit.type })
      if (res?.error) {
        glmResetCardError = res.error
        return
      }
      if (!res?.reset) {
        glmResetCardError = res?.message || 'Failed to redeem the reset card.'
        return
      }
      glmResetCardConn = null
      glmResetCardList = []
      glmResetCardSelected = ''
      // The quota windows are what the user reset, so re-read them rather than
      // leaving a stale reading on screen.
      await refreshProvider(conn.id, conn.provider)
    } catch (err) {
      glmResetCardError = err instanceof Error ? err.message : 'Failed to redeem the GLM reset card.'
    } finally {
      glmResetCardConsuming = false
    }
  }

  async function toggleAutoPing(connId: string, provider: string, enabled: boolean) {
    const key = AUTO_PING_SETTINGS_KEYS[provider]
    if (!key) return

    const currentConnections = autoPingMaps[provider as AutoPingProvider] || {}
    const nextConnections = { ...currentConnections, [connId]: enabled }
    const nextSchedules = autoPingSchedules[provider as AutoPingProvider] || {}

    autoPingMaps = {
      ...autoPingMaps,
      [provider]: nextConnections,
    }

    // Nested shape, Node parity (upstream quotaAutoPing.js:289-290): the
    // connections switch and the schedule map are two independent halves of
    // one settings key. The schedule half is carried along verbatim so
    // flipping a switch never deletes the schedule configured for that
    // account — and the server merges the two halves the same way.
    const payload = {
      [key]: {
        connections: nextConnections,
        schedules: nextSchedules,
      },
    }

    try {
      await api.updateSettings(payload)
    } catch (err) {
      console.error('Failed to update autoPing:', err)
    }
  }

  // Saving the schedule modal writes BOTH halves in one payload: the mode radio
  // decides the reactive switch and the schedule entry together, so a save that
  // only sent `schedules` would leave the switch on and let the reactive ping
  // keep firing alongside the schedule the operator just chose.
  async function saveAutoPingSchedule(result: AutoPingSaveResult) {
    const conn = autoPingEditing
    autoPingEditing = null
    if (!conn) return

    const provider = conn.provider as AutoPingProvider
    const key = AUTO_PING_SETTINGS_KEYS[provider]
    if (!key) return

    const nextConnections = { ...(autoPingMaps[provider] || {}), [conn.id]: result.reactive }
    const nextSchedules = { ...(autoPingSchedules[provider] || {}), [conn.id]: result.schedule }
    const nextModel = result.model?.trim() ?? ''
    if (nextModel !== (autoPingModels[provider] ?? '')) {
      autoPingModels = { ...autoPingModels, [provider]: nextModel }
    }

    autoPingMaps = { ...autoPingMaps, [provider]: nextConnections }
    autoPingSchedules = { ...autoPingSchedules, [provider]: nextSchedules }

    try {
      await api.updateSettings({
        [key]: {
          connections: nextConnections,
          schedules: nextSchedules,
          model: nextModel,
        },
      })
    } catch (err) {
      console.error('Failed to update autoPing schedule:', err)
    }
  }

  // Edit modal. Fields, probe and payload live in EditConnectionModal (issue
  // #158); this only decides when it opens and who refreshes the list.
  function openEditModal(conn: ProviderConnection) {
    editingConnection = conn
  }

  async function saveEditingConnection(payload: ConnectionUpdate) {
    if (!editingConnection) return
    await api.updateConnection(editingConnection.id, payload)
    editingConnection = null
    await loadQuotaPage()
  }

  function copyArn(text?: string, id?: string) {
    if (!text || !id) return
    copyToClipboard(text)
    copiedArnId = id
    setTimeout(() => {
      if (copiedArnId === id) copiedArnId = null
    }, 2000)
  }

  function providerLabel(providerId: string): string {
    const cat = PROVIDER_CATALOG.find((p) => p.id === providerId || p.alias === providerId)
    return cat?.name || providerId
  }

  function isConnectionDepleted(conn: ProviderConnection): boolean {
    const quotas = quotaData[conn.id]?.quotas
    if (!quotas?.length) return false
    return quotas.some((q) => {
      if (!q.total || q.total <= 0) return false
      return calculatePercentage(q.used, q.total) <= DEPLETED_QUOTA_THRESHOLD
    })
  }

  function isActiveConn(conn: ProviderConnection): boolean {
    return conn.isActive === 1
  }
  // ─── Data loading ──────────────────────────────────────────────────────────
  async function fetchConnections(targetPage: number, signal: AbortSignal): Promise<ProviderConnection[]> {
    try {
      const params = new URLSearchParams({
        page: String(targetPage),
        pageSize: String(pageSize),
        accountStatus: accountFilter,
        sort: 'priority',
      })
      if (providerFilter !== 'all') {
        params.set('provider', providerFilter)
      }
      const data = await api.getProvidersClientPage(params.toString(), signal)
      if (signal.aborted) return []
      const connectionList = data.connections || []
      connections = connectionList
      providerOptions = getProviderOptions(data.providerOptions)
      pagination = getSafePagination(data.pagination, pageSize)
      totals = getSafeTotals(data.totals, connectionList.length, pagination.total)
      page = data.pagination?.page || targetPage
      return connectionList
    } catch (error) {
      if (signal.aborted) return []
      console.error('Error fetching connections:', error)
      connections = []
      providerOptions = []
      pagination = { page: 1, pageSize, total: 0, totalPages: 1 }
      totals = { eligibleConnections: 0, providerFilteredConnections: 0 }
      return []
    }
  }

  // Refreshes one connection on its own. The per-row button must not cancel the
  // page-wide pass still working through the other rows, so this read owns its
  // controller and nothing else aborts it.
  async function fetchQuota(
    connectionId: string,
    provider: string,
    { force = false }: { force?: boolean } = {},
  ): Promise<void> {
    const target = { id: connectionId, provider }
    const conn = connections.find((c) => c.id === connectionId)
    if (!conn || !isQuotaReadAllowed(conn)) {
      quotaLoading = { ...quotaLoading, [connectionId]: false }
      return
    }
    quotaLoading = { ...quotaLoading, [connectionId]: true }
    quotaErrors = { ...quotaErrors, [connectionId]: '' }
    const controller = new AbortController()

    await runQuotaFetchCycle<ConnectionUsageResponse>({
      targets: [target],
      signal: controller.signal,
      force,
      fetch: (target, isForced) =>
        api.getConnectionUsage(target.id, isForced, controller.signal),
      onResult: (target, data) => {
        const quotaEntry: QuotaEntry = {
          quotas: parseQuotaData(target.provider, data),
          plan: data?.plan || null,
          message: data?.message || null,
          raw: data,
        }
        quotaData = { ...quotaData, [target.id]: quotaEntry }
        quotaErrors = { ...quotaErrors, [target.id]: '' }
        quotaLoading = { ...quotaLoading, [target.id]: false }
        setQuotaCache(target.id, quotaEntry)
        quotaCache = readQuotaCache()
      },
      onError: (target, error) => {
        quotaLoading = { ...quotaLoading, [target.id]: false }
        const message = error instanceof Error ? error.message : String(error)
        if (message.toLowerCase().includes('not found')) return
        if (/turned off/i.test(message)) return
        quotaErrors = { ...quotaErrors, [target.id]: message || 'Failed to fetch quota' }
      },
    })
  }

  async function refreshProvider(connectionId: string, provider: string): Promise<void> {
    await fetchQuota(connectionId, provider, { force: true })
  }

  // MiniMax Code daily check-in (magpie's /checkin). The background loop claims
  // every 30 minutes when enabled; this reads the last outcome and lets the
  // operator claim one account right away.
  async function loadMiniMaxCheckins(): Promise<void> {
    try {
      const res = await api.getMiniMaxCheckins()
      minimaxCheckins = res.checkins || {}
    } catch {
      // The ledger is best-effort; a missing file just means no outcome yet.
    }
  }

  // AutoClaw daily sign-in claim. Manual by design (see the endpoints
  // comment): the operator claims one account with one click — no
  // background polling reaches the vendor, and no mount-time ledger read
  // either (it disturbed the quota cycle; see the state comment above).
  async function checkInAutoClawNow(conn: ProviderConnection): Promise<void> {
    if (autoclawCheckinBusy[conn.id]) return
    autoclawCheckinBusy = { ...autoclawCheckinBusy, [conn.id]: true }
    try {
      const result = await api.autoClawCheckinNow(conn.id)
      autoclawCheckins = { ...autoclawCheckins, [conn.id]: result }
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err)
      autoclawCheckins = {
        ...autoclawCheckins,
        [conn.id]: {
          outcome: 'failed',
          credit: 0,
          message,
          provider: conn.provider,
          account: conn.name || conn.email || conn.id,
          accountId: conn.id,
          checkedAt: new Date().toISOString(),
        },
      }
    } finally {
      autoclawCheckinBusy = { ...autoclawCheckinBusy, [conn.id]: false }
    }
  }

  async function checkInMiniMaxNow(conn: ProviderConnection): Promise<void> {
    if (minimaxCheckinBusy[conn.id]) return
    minimaxCheckinBusy = { ...minimaxCheckinBusy, [conn.id]: true }
    try {
      const result = await api.miniMaxCheckinNow(conn.id)
      minimaxCheckins = { ...minimaxCheckins, [conn.id]: result }
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err)
      minimaxCheckins = {
        ...minimaxCheckins,
        [conn.id]: {
          outcome: 'failed',
          credit: 0,
          streak: 0,
          message,
          provider: conn.provider,
          account: conn.name || conn.email || conn.id,
          accountId: conn.id,
          checkedAt: new Date().toISOString(),
        },
      }
    } finally {
      minimaxCheckinBusy = { ...minimaxCheckinBusy, [conn.id]: false }
    }
  }

  async function loadQuotaPage(
    force = false,
    shouldFetch?: (conn: ProviderConnection) => boolean,
  ): Promise<void> {
    quotaCycleController?.abort()
    const controller = new AbortController()
    quotaCycleController = controller
    const { signal } = controller

    try {
      const visible = await fetchConnections(page, signal)
      if (signal.aborted) return
      connectionsLoading = false
      const targets = shouldFetch ? visible.filter(shouldFetch) : visible
      await fetchQuotasFor(targets, visible, force, signal)
    } catch (error) {
      console.error('Error loading quota page:', error)
    } finally {
      if (quotaCycleController === controller) {
        quotaCycleController = null
        refreshingAll = false
      }
    }
  }

  async function refreshAll(force = false): Promise<void> {
    if (refreshingAll || (!force && quotaCycleController)) return
    refreshingAll = true
    countdown = REFRESH_INTERVAL_MS / 1000

    // Throttle Claude: poll its quota every Nth auto-tick (manual force bypasses)
    const tick = ++tickCount
    const claudeEvery = Math.round(CLAUDE_REFRESH_INTERVAL_MS / REFRESH_INTERVAL_MS)
    await loadQuotaPage(force, (conn) =>
      force || conn.provider !== 'claude' || tick % claudeEvery === 0,
    )
  }

  // ─── Connection actions ────────────────────────────────────────────────────
  async function handleDeleteConnection(id: string): Promise<void> {
    if (!window.confirm('Delete this connection?')) return
    deletingId = id
    try {
      await api.deleteConnection(id)
      const cache = getQuotaCache()
      if (cache[id]) {
        delete cache[id]
        try {
          window.localStorage.setItem('quotaCacheData', JSON.stringify(cache))
        } catch (e) {
          console.error('Error deleting cache entry:', e)
        }
      }
      // Reconcile page after delete (stay on page or move back if empty)
      await loadQuotaPage()
    } catch (error) {
      console.error('Error deleting connection:', error)
    } finally {
      deletingId = null
    }
  }

  async function handleToggleConnectionActive(id: string, nextActive: boolean): Promise<void> {
    togglingId = id
    try {
      await api.updateConnection(id, { isActive: nextActive ? 1 : 0 })
      connections = connections.map((c) =>
        c.id === id ? { ...c, isActive: nextActive ? 1 : 0 } : c,
      )
      // A toggle changes what the row's quota means: a newly enabled account
      // has no reading yet, and a disabled one stops spending. Refetch this
      // row now instead of leaving it empty or stale until auto-refresh
      // (9router-pro v0.5.109-pro.16).
      // Turned-off connections keep their last cached reading; nothing to
      // fetch. Turning back on: refetch immediately (force).
      if (nextActive) await fetchQuota(id, connections.find((c) => c.id === id)?.provider || '', { force: true })
    } catch (error) {
      console.error('Error updating connection status:', error)
    } finally {
      togglingId = null
    }
  }

  async function bulkSetActive(targetIds: string[], nextActive: boolean): Promise<void> {
    if (!targetIds.length || bulkToggling) return
    bulkToggling = true
    try {
      await Promise.allSettled(
        targetIds.map((id) =>
          api.updateConnection(id, { isActive: nextActive ? 1 : 0 }).then(() => {
            connections = connections.map((c) =>
              c.id === id ? { ...c, isActive: nextActive ? 1 : 0 } : c,
            )
          }),
        ),
      )
      // Refetch only connections that are active after the toggle; off rows
      // keep their retained reading and are never read while disabled.
      const activeIds = targetIds.filter(
        (id) => connections.find((c) => c.id === id)?.isActive === 1,
      )
      await Promise.all(
        activeIds.map((id) =>
          fetchQuota(id, connections.find((c) => c.id === id)?.provider || '', { force: true }),
        ),
      )
    } catch (error) {
      console.error('Error bulk toggling connections:', error)
    } finally {
      bulkToggling = false
    }
  }

  function handleDisableDepleted(): void {
    const ids = connections
      .filter((c) => isActiveConn(c) && isConnectionDepleted(c))
      .map((c) => c.id)
    void bulkSetActive(ids, false)
  }

  function handleEnableAvailable(): void {
    const ids = connections
      .filter((c) => !isActiveConn(c) && isConnectionEligibleForBulkEnable(c, quotaData))
      .map((c) => c.id)
    void bulkSetActive(ids, true)
  }

  // ─── Quota visibility ──────────────────────────────────────────────────────
  async function updateQuotaVisibility(
    nextVisibility: QuotaVisibility,
    previousVisibility: QuotaVisibility,
  ): Promise<void> {
    quotaVisibility = nextVisibility
    try {
      await api.patchSettings({ quotaVisibility: nextVisibility })
    } catch (error) {
      console.error('Error updating quota visibility:', error)
      quotaVisibility = previousVisibility
    }
  }

  function antigravityFamilyUnhide(hidden: Set<string>, key: string): void {
    // Hiding an antigravity family row unhides its member rows
    if (key === 'gemini') {
      for (const k of hidden) {
        if (k.startsWith('gemini-') && !k.includes('image')) hidden.delete(k)
      }
    } else if (key === 'claude') {
      for (const k of hidden) {
        if (k.startsWith('claude-')) hidden.delete(k)
      }
    }
  }

  function handleHideQuota(provider: string, quotaRow: { modelKey?: string; name?: string }): void {
    const key = getQuotaVisibilityKey(quotaRow)
    if (!provider || !key) return
    const previous = quotaVisibility
    const providerVisibility = previous[provider] || {}
    const hidden = new Set(providerVisibility.hidden || [])
    hidden.add(key)
    antigravityFamilyUnhide(hidden, key)
    const next: QuotaVisibility = {
      ...previous,
      [provider]: { ...providerVisibility, hidden: [...hidden] },
    }
    void updateQuotaVisibility(next, previous)
  }

  function handleShowQuota(provider: string, quotaRow: { modelKey?: string; name?: string }): void {
    const key = getQuotaVisibilityKey(quotaRow)
    if (!provider || !key) return
    const previous = quotaVisibility
    const providerVisibility = previous[provider] || {}
    const hidden = new Set(providerVisibility.hidden || [])
    hidden.delete(key)
    antigravityFamilyUnhide(hidden, key)
    const next: QuotaVisibility = {
      ...previous,
      [provider]: { ...providerVisibility, hidden: [...hidden] },
    }
    void updateQuotaVisibility(next, previous)
  }

  // ─── Derived ───────────────────────────────────────────────────────────────
  let sortedConnections = $derived.by<ProviderConnection[]>(() =>
    sortVisibleConnections(
      connections,
      quotaData,
      expiringFirst,
      providerFilter,
      quotaSortMode,
    ),
  )

  // Group the sorted rows by provider so the tracker reads as collapsible
  // sections instead of one long flat list. Until the operator toggles a
  // section, the first provider opens and the rest start collapsed.
  let groupedConnections = $derived(
    orderProviderGroups(groupConnectionsByProvider(sortedConnections), providerOrder),
  )
  let collapsedProviders = $state<Record<string, boolean> | null>(null)
  let groupCollapsed = $derived.by<Record<string, boolean>>(() => {
    if (collapsedProviders !== null) return collapsedProviders
    const initial: Record<string, boolean> = {}
    groupedConnections.forEach((group, index) => {
      initial[group.provider] = index !== 0
    })
    return initial
  })
  function toggleProviderGroup(provider: string): void {
    const base = groupCollapsed
    collapsedProviders = { ...base, [provider]: !base[provider] }
  }

  // ─── Provider section order ────────────────────────────────────────────────
  function readProviderOrder(): string[] {
    try {
      const raw = window.localStorage.getItem(PROVIDER_ORDER_STORAGE_KEY)
      const parsed: unknown = raw ? JSON.parse(raw) : null
      if (!Array.isArray(parsed)) return []
      return parsed.filter((id): id is string => typeof id === 'string')
    } catch {
      // A corrupt entry must not break the page: no saved order reads the same
      // as a never-arranged one.
      return []
    }
  }
  function saveProviderOrder(next: string[]): void {
    providerOrder = next
    try {
      window.localStorage.setItem(PROVIDER_ORDER_STORAGE_KEY, JSON.stringify(next))
    } catch {
      // Private mode or a full quota: the sections still reorder for this visit.
    }
  }
  // The rendered list is the arrangement's source of truth: it already carries
  // every provider on screen in the operator's saved order, so a move is one
  // step over the list they can see and the result is saved whole.
  function currentProviderList(): string[] {
    return groupedConnections.map((group) => group.provider)
  }
  function moveProvider(provider: string, delta: -1 | 1): void {
    const list = currentProviderList()
    if (list.indexOf(provider) < 0) return
    saveProviderOrder(moveInList(list, provider, delta))
  }
  function startProviderDrag(event: DragEvent, provider: string): void {
    dragProvider = provider
    dragTargetProvider = null
    if (event.dataTransfer) {
      event.dataTransfer.effectAllowed = 'move'
      event.dataTransfer.setData('text/plain', provider)
    }
  }
  // Which half of the header the pointer is over decides whether the section
  // lands above or below it, which is the only drop feedback the list needs.
  function trackProviderDrop(event: DragEvent, provider: string): void {
    if (!dragProvider || dragProvider === provider) return
    event.preventDefault()
    if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
    const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
    dragTargetProvider = { id: provider, before: event.clientY < rect.top + rect.height / 2 }
  }
  function leaveProviderDrop(event: DragEvent, provider: string): void {
    const row = event.currentTarget as HTMLElement
    if (dragTargetProvider?.id === provider && !row.contains(event.relatedTarget as Node | null)) {
      dragTargetProvider = null
    }
  }
  function dropOnProvider(event: DragEvent, provider: string): void {
    if (!dragProvider) return
    event.preventDefault()
    const before = dragTargetProvider?.id === provider ? dragTargetProvider.before : true
    saveProviderOrder(moveBeforeInList(currentProviderList(), dragProvider, provider, before))
    endProviderDrag()
  }
  function endProviderDrag(): void {
    dragProvider = null
    dragTargetProvider = null
  }

  let hasEligibleConnections = $derived(totals.eligibleConnections > 0)
  let hasVisibleConnections = $derived(sortedConnections.length > 0)
  let emptyState = $derived(getConnectionsEmptyMessage(totals, providerFilter, accountFilter))
  let connectionsPageSummary = $derived(getConnectionsPaginationSummary(pagination))
  let isCustomPageSize = $derived(!ACCOUNT_PAGE_SIZE_OPTIONS.includes(pageSize))
  let selectedProviderLabel = $derived(
    providerFilter === 'all' ? 'All providers' : providerLabel(providerFilter),
  )

  // ─── Auto-refresh lifecycle ────────────────────────────────────────────────
  function stopTimers(): void {
    if (intervalTimer) {
      clearInterval(intervalTimer)
      intervalTimer = null
    }
    if (countdownTimer) {
      clearInterval(countdownTimer)
      countdownTimer = null
    }
  }

  function startTimers(): void {
    stopTimers()
    intervalTimer = setInterval(() => {
      void refreshAll()
    }, REFRESH_INTERVAL_MS)
    countdownTimer = setInterval(() => {
      countdown = countdown <= 1 ? REFRESH_INTERVAL_MS / 1000 : countdown - 1
    }, 1000)
  }

  // Persist auto-refresh preference
  $effect(() => {
    if (!hasHydratedAutoRefresh) return
    window.localStorage.setItem(AUTO_REFRESH_STORAGE_KEY, String(autoRefresh))
  })

  // Start/stop timers on auto-refresh changes
  $effect(() => {
    if (!hasHydratedAutoRefresh) return
    if (autoRefresh) {
      startTimers()
    } else {
      stopTimers()
    }
    return () => stopTimers()
  })

  // Like upstream, load quotas for the visible accounts on mount and whenever
  // pagination or filters change.
  $effect(() => {
    if (!mounted) return
    void page
    void pageSize
    void accountFilter
    void providerFilter
    untrack(() => {
      void loadQuotaPage()
    })
  })

  // A filter is not navigation, so the URL is rewritten rather than pushed:
  // the back button must not walk through every provider the operator clicked
  // through. 'all' removes the parameter instead of pinning it.
  $effect(() => {
    void providerFilter
    if (!mounted) return
    const url = new URL(window.location.href)
    if (providerFilter && providerFilter !== 'all') {
      url.searchParams.set('provider', providerFilter)
    } else {
      url.searchParams.delete('provider')
    }
    if (url.href !== window.location.href) {
      window.history.replaceState(window.history.state, '', url)
    }
  })

  // An unknown provider yields an empty list and an empty dropdown, so the
  // deep link is released once the real option list is known.
  $effect(() => {
    if (!mounted || providerFilter === 'all') return
    if (providerOptions.length === 0) return
    if (providerOptions.includes(providerFilter)) return
    providerFilter = 'all'
  })

  // Hydrate quota cache so turned-off cards show the last known reading
  // instead of a stale empty state until the next fetch rewrites localStorage.
  quotaCache = readQuotaCache()

  onMount(() => {
    // Seed from props to avoid a flash of empty state
    if (initialConns.length > 0 && connections.length === 0) {
      connections = initialConns
    }

    // A ?provider= deep link must survive a reload and be shareable, so the
    // filter starts from the URL rather than always 'all'. An unknown value is
    // kept until the option list arrives, then dropped — ignoring it up front
    // would silently un-filter the page for anyone holding an old bookmark.
    const deepLinkProvider = new URLSearchParams(window.location.search).get('provider')
    if (deepLinkProvider) providerFilter = deepLinkProvider

    // Hydrate auto-refresh preference
    const stored = window.localStorage.getItem(AUTO_REFRESH_STORAGE_KEY)
    autoRefresh = stored === null ? true : stored === 'true'
    hasHydratedAutoRefresh = true

    // Load quota visibility settings
    api
      .getSettings()
      .then((s) => {
        const raw = s as unknown as Record<string, unknown>
        quotaVisibility = (raw?.quotaVisibility as QuotaVisibility) || {}
        // Nested shape from the server (Node parity): the settings key holds
        // two independent halves — the connections switch and the schedule map.
        const claudeConfig = raw?.claudeAutoPing as AutoPingSettings | undefined
        const codexConfig = raw?.codexAutoPing as AutoPingSettings | undefined
        const commandCodeConfig = raw?.['commandcode-goatAutoPing'] as AutoPingSettings | undefined

        autoPingMaps = {
          claude: claudeConfig?.connections || {},
          codex: codexConfig?.connections || {},
          'commandcode-goat': commandCodeConfig?.connections || {},
        }
        autoPingSchedules = {
          claude: claudeConfig?.schedules || {},
          codex: codexConfig?.schedules || {},
          'commandcode-goat': commandCodeConfig?.schedules || {},
        }
        autoPingModels = {
          claude: claudeConfig?.model || '',
          codex: codexConfig?.model || '',
          'commandcode-goat': commandCodeConfig?.model || '',
        }
      })
      .catch(() => {})

    mounted = true
    void loadMiniMaxCheckins()
    // No AutoClaw ledger load here: the extra request on mount disturbed the
    // quota fetch cycle enough to detach every card button (autoPingSchedule
    // failed 5/5 with it, 5/5 without). The Claim label starts idle and is
    // filled by the operator's own click result.

    // Pause auto-refresh when tab hidden (Page Visibility API)
    function handleVisibilityChange(): void {
      if (document.hidden) {
        stopTimers()
      } else if (autoRefresh && hasHydratedAutoRefresh) {
        startTimers()
      }
    }
    document.addEventListener('visibilitychange', handleVisibilityChange)

    // The provider filter closes when a click lands outside either the trigger
    // or the panel. The panel is `position: fixed` and detached from the
    // trigger's subtree, so `closest()` on an ancestor id would no longer
    // cover it (issue #224).
    function handleDocClick(e: MouseEvent): void {
      const target = e.target as HTMLElement | null
      if (
        !providerDropdownRoot?.contains(target) &&
        !providerDropdownPanel?.contains(target)
      ) {
        providerMenuOpen = false
      }
    }
    document.addEventListener('click', handleDocClick)

    function repositionProviderPanel(): void {
      placeProviderPanel()
    }
    window.addEventListener('resize', repositionProviderPanel)
    window.addEventListener('scroll', repositionProviderPanel, true)

    return () => {
      quotaCycleController?.abort()
      stopTimers()
      document.removeEventListener('visibilitychange', handleVisibilityChange)
      document.removeEventListener('click', handleDocClick)
      window.removeEventListener('resize', repositionProviderPanel)
      window.removeEventListener('scroll', repositionProviderPanel, true)
    }
  })

  // ─── Page-size handlers ────────────────────────────────────────────────────
  function handlePageSizeChange(nextPageSize: number): void {
    page = 1
    pageSize = nextPageSize
    customPageSizeInput = String(nextPageSize)
  }

  function commitCustomPageSize(): void {
    const parsed = Number.parseInt(customPageSizeInput, 10)
    if (!Number.isFinite(parsed)) {
      customPageSizeInput = String(pageSize)
      return
    }
    const next = Math.min(ACCOUNT_PAGE_SIZE_MAX, Math.max(1, parsed))
    page = 1
    pageSize = next
    customPageSizeInput = String(next)
  }

  function handleCustomPageSizeKeydown(event: KeyboardEvent): void {
    if (event.key !== 'Enter') return
    commitCustomPageSize()
  }

  function handleAccountFilterChange(): void {
    page = 1
  }

  function selectProviderFilter(next: string): void {
    if (shouldResetPage(providerFilter, next)) page = 1
    providerFilter = next
    providerMenuOpen = false
  }
</script>

<div class="space-y-6">
  <!-- Header Controls -->
  <!-- Header Controls: what the operator filters by stays visible, and every
       verb moves into one menu. Email masking, expiring-first ordering, both
       bulk toggles, auto-refresh and refresh were six more controls in this
       row, which is what made it wrap onto a second line (issue #224). -->
  <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-end">
    <div class="flex flex-wrap items-center gap-1.5">
      <!-- Provider filter dropdown -->
      <div class="relative" bind:this={providerDropdownRoot}>
        <button
          type="button"
          onclick={() => (providerMenuOpen = !providerMenuOpen)}
          class="flex h-8 items-center justify-between gap-1 rounded-lg border border-border-subtle bg-surface-2 px-2 text-xs text-text-main transition-colors hover:bg-surface-3 cursor-pointer"
          aria-haspopup="menu"
          aria-expanded={providerMenuOpen}
          title="Filter quota providers"
        >
          <span class="flex min-w-0 items-center gap-1.5">
            {#if providerFilter === 'all'}
              <span class="material-symbols-outlined text-[14px] text-text-muted">apps</span>
            {:else}
              <img
                src={getIconPath(providerFilter)}
                alt={providerFilter}
                class="size-[16px] rounded object-contain"
                onerror={(e) => {
                  ;(e.currentTarget as HTMLImageElement).style.display = 'none'
                }}
              />
            {/if}
            <span class="truncate max-w-[130px] sm:max-w-[200px] font-medium">{selectedProviderLabel}</span>
          </span>
          <span class="material-symbols-outlined text-[14px] text-text-muted">expand_more</span>
        </button>

        {#if providerMenuOpen}
          <div
            use:portal
            bind:this={providerDropdownPanel}
            role="menu"
            aria-label="Filter quota providers"
            tabindex="-1"
            style={providerPanelStyle}
            class="fixed z-50 w-[280px] max-w-[90vw] rounded-xl border border-border bg-surface p-1.5 shadow-[var(--shadow-elev)]"
          >
            <button
              type="button"
              onclick={() => selectProviderFilter('all')}
              class="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm transition-colors {providerFilter ===
              'all'
                ? 'bg-brand-500/10 text-brand-500'
                : 'text-text-main hover:bg-surface-2'}"
            >
              <span class="material-symbols-outlined text-[22px]">apps</span>
              <span class="font-medium">All providers</span>
              {#if providerFilter === 'all'}
                <span class="material-symbols-outlined ml-auto text-[20px]">check</span>
              {/if}
            </button>
            <div class="my-1 h-px bg-border-subtle"></div>
            <div class="max-h-72 overflow-y-auto pr-1">
              {#each providerOptions as prov (prov)}
                <button
                  type="button"
                  onclick={() => selectProviderFilter(prov)}
                  class="flex w-full items-center gap-3 rounded-xl px-3 py-2.5 text-left text-sm transition-colors {providerFilter ===
                  prov
                    ? 'bg-brand-500/10 text-brand-500'
                    : 'text-text-main hover:bg-surface-2'}"
                >
                  <img
                    src={getIconPath(prov)}
                    alt={prov}
                    class="size-6 rounded-md object-contain"
                    onerror={(e) => {
                      ;(e.currentTarget as HTMLImageElement).style.display = 'none'
                    }}
                  />
                  <span class="font-medium">{providerLabel(prov)}</span>
                  {#if providerFilter === prov}
                    <span class="material-symbols-outlined ml-auto text-[20px]">check</span>
                  {/if}
                </button>
              {/each}
            </div>
          </div>
        {/if}
      </div>

      <!-- Account status filter -->
      <select
        bind:value={accountFilter}
        onchange={handleAccountFilterChange}
        class="h-8 rounded-lg border border-border-subtle bg-surface-2 px-2 text-xs text-text-main outline-none transition-colors hover:bg-surface-3 cursor-pointer"
        aria-label="Filter accounts by status"
      >
        {#each ACCOUNT_FILTER_OPTIONS as option (option.value)}
          <option value={option.value}>{option.label}</option>
        {/each}
      </select>

      <!-- Codex quota sort -->
      {#if providerFilter === 'codex'}
        <select
          bind:value={quotaSortMode}
          class="h-8 rounded-lg border border-border-subtle bg-surface-2 px-2 text-xs text-text-main outline-none transition-colors hover:bg-surface-3 cursor-pointer"
          aria-label="Sort Codex quotas by remaining"
        >
          {#each QUOTA_SORT_OPTIONS as option (option.value)}
            <option value={option.value}>{option.label}</option>
          {/each}
        </select>
      {/if}

      <!-- Layout Mode Toggle (Circle / Compact vs Bar / Classic) -->
      <button
        type="button"
        onclick={toggleQuotaLayout}
        class="flex h-8 items-center gap-1.5 rounded-lg border border-border-subtle bg-surface-2 px-2 text-xs text-text-main transition-colors hover:bg-surface-3 cursor-pointer"
        title="Switch quota view (current: {quotaLayout === 'circle' ? 'Compact Circle' : 'Classic Bar'})"
        aria-label="Switch quota layout"
      >
        <span class="material-symbols-outlined notranslate text-[16px] {quotaLayout === 'circle' ? 'text-brand-500' : 'text-text-muted'}" translate="no">
          {quotaLayout === 'circle' ? 'donut_large' : 'view_stream'}
        </span>
        <span class="hidden sm:inline font-medium">{quotaLayout === 'circle' ? 'Circle' : 'Bar'}</span>
      </button>

      <!-- Add OAuth Button -->
      <button
        type="button"
        onclick={() => (showAddOAuthModal = true)}
        class="flex h-8 items-center gap-1.5 rounded-lg border border-brand-500/30 bg-brand-500/10 px-2.5 text-xs font-semibold text-brand-600 dark:text-brand-400 transition-colors hover:bg-brand-500/20 cursor-pointer shadow-2xs"
        title="Add OAuth Account"
      >
        <span class="material-symbols-outlined notranslate text-[16px]" translate="no">add_circle</span>
        <span>Add OAuth</span>
      </button>

      <Menu label="Quota tracker actions" triggerIcon="tune" minWidth="17rem">
        <MenuItem
          label="Add OAuth account"
          icon="add_circle"
          onSelect={() => (showAddOAuthModal = true)}
        />
        <MenuItem
          label={quotaLayout === 'circle' ? 'Switch to Bar layout' : 'Switch to Circle layout'}
          icon={quotaLayout === 'circle' ? 'view_stream' : 'donut_large'}
          onSelect={toggleQuotaLayout}
        />

        <div class="my-1 border-t border-border-subtle" role="separator"></div>

        <MenuItem
          label={$emailPrivacy ? 'Show full emails' : 'Mask emails'}
          icon={$emailPrivacy ? 'visibility' : 'visibility_off'}
          onSelect={() => emailPrivacy.toggle()}
        />
        <MenuItem
          label="Expiring first"
          icon="hourglass_top"
          checkbox
          pressed={expiringFirst}
          onSelect={() => (expiringFirst = !expiringFirst)}
        />

        <div class="my-1 border-t border-border-subtle" role="separator"></div>

        <MenuItem
          label="Disable depleted accounts"
          icon="block"
          disabled={bulkToggling}
          onSelect={handleDisableDepleted}
        />
        <MenuItem
          label="Enable accounts with quota"
          icon="check_circle"
          disabled={bulkToggling}
          onSelect={handleEnableAvailable}
        />

        <div class="my-1 border-t border-border-subtle" role="separator"></div>

        <MenuItem
          label="Auto-refresh"
          icon="sync"
          checkbox
          pressed={autoRefresh}
          note={autoRefresh ? `${countdown}s` : ''}
          onSelect={() => (autoRefresh = !autoRefresh)}
        />
        <MenuItem
          label="Refresh all"
          icon="refresh"
          disabled={refreshingAll}
          onSelect={() => refreshAll(true)}
        />
      </Menu>
    </div>
  </div>

  <!-- Expiring-first notice -->
  {#if expiringFirst}
    <div
      class="rounded-xl border border-amber-500/20 bg-amber-500/10 px-3 py-2 text-xs text-amber-700 dark:text-amber-300"
    >
      Expiring-first currently reorders accounts inside the current page. Cross-page ordering still
      follows backend pagination.
    </div>
  {/if}

  <!-- Empty states -->
  {#if !connectionsLoading && !hasEligibleConnections}
    <div
      class="rounded-xl border border-border-subtle bg-surface p-12 text-center shadow-[var(--shadow-soft)]"
    >
      <span class="material-symbols-outlined text-[64px] text-text-muted opacity-20">
        {emptyState.icon}
      </span>
      <h3 class="mt-4 text-lg font-semibold text-text-main">{emptyState.title}</h3>
      <p class="mx-auto mt-2 max-w-md text-sm text-text-muted">{emptyState.description}</p>
    </div>
  {:else if !connectionsLoading && !hasVisibleConnections}
    <div
      class="rounded-xl border border-border-subtle bg-surface p-12 text-center shadow-[var(--shadow-soft)]"
    >
      <span class="material-symbols-outlined text-[64px] text-text-muted opacity-20">
        {emptyState.icon}
      </span>
      <h3 class="mt-4 text-lg font-semibold text-text-main">{emptyState.title}</h3>
      <p class="mx-auto mt-2 max-w-md text-sm text-text-muted">{emptyState.description}</p>
    </div>
  {:else}
    <!-- Provider groups: collapsible sections, two columns per section -->
    <div class="space-y-4">
      {#each groupedConnections as group, groupIndex (group.provider)}
        <section class="space-y-2">
          <!-- The section header is both the collapse toggle and the drag target:
               the handle on the left starts a drag, the rest of the row toggles.
               A drop lands the dragged section above or below this one. -->
          <div
            class="group/header relative flex w-full items-center justify-between gap-1 rounded-lg border border-border-subtle/70 bg-surface-2/60 px-3 py-1.5 transition-all hover:bg-surface-2 hover:border-border shadow-2xs {dragProvider ===
            group.provider
              ? 'opacity-40'
              : ''}"
            data-provider={group.provider}
            ondragover={(event) => trackProviderDrop(event, group.provider)}
            ondragleave={(event) => leaveProviderDrop(event, group.provider)}
            ondrop={(event) => dropOnProvider(event, group.provider)}
          >
            {#if dragTargetProvider?.id === group.provider && dragProvider !== group.provider}
              <div
                class="pointer-events-none absolute inset-x-0 h-0.5 bg-primary {dragTargetProvider?.before
                  ? 'top-0'
                  : 'bottom-0'}"
              ></div>
            {/if}
            <span
              class="material-symbols-outlined notranslate cursor-grab text-[15px] text-text-subtle active:cursor-grabbing"
              title="Drag to reorder"
              aria-hidden="true"
              translate="no"
              draggable="true"
              ondragstart={(event) => startProviderDrag(event, group.provider)}
              ondragend={endProviderDrag}>drag_indicator</span
            >
            <button
              type="button"
              onclick={() => toggleProviderGroup(group.provider)}
              aria-expanded={!groupCollapsed[group.provider]}
              class="flex items-center gap-2 min-w-0 flex-1 text-left cursor-pointer"
            >
              <span
                class="material-symbols-outlined notranslate text-base text-text-muted transition-transform duration-200 {groupCollapsed[
                  group.provider
                ]
                  ? ''
                  : 'rotate-90'}"
                translate="no"
              >
                chevron_right
              </span>
              <img src={getIconPath(group.provider)} alt="" class="size-4.5 rounded object-contain shrink-0" />
              <span class="text-xs sm:text-sm font-semibold text-text-main truncate">{providerLabel(group.provider)}</span>
              <span
                class="rounded-full bg-surface-3 px-1.5 py-0.2 text-[10px] font-medium text-text-muted shrink-0"
              >
                {group.connections.length} {group.connections.length === 1 ? 'account' : 'accounts'}
              </span>
            </button>

            <div class="flex items-center gap-2 shrink-0">
              <!-- Arrow buttons are the keyboard path: a drag is mouse-only. -->
              <div
                class="flex items-center gap-0.5 opacity-0 transition-opacity group-hover/header:opacity-100 focus-within:opacity-100"
              >
                <button
                  type="button"
                  title="Move {providerLabel(group.provider)} up"
                  aria-label="Move {providerLabel(group.provider)} up"
                  disabled={groupIndex === 0}
                  onclick={() => moveProvider(group.provider, -1)}
                  class="rounded p-0.5 text-text-subtle transition-colors hover:text-primary disabled:cursor-default disabled:opacity-30 disabled:hover:text-text-subtle"
                >
                  <span class="material-symbols-outlined notranslate text-[16px]" translate="no">arrow_upward</span>
                </button>
                <button
                  type="button"
                  title="Move {providerLabel(group.provider)} down"
                  aria-label="Move {providerLabel(group.provider)} down"
                  disabled={groupIndex === groupedConnections.length - 1}
                  onclick={() => moveProvider(group.provider, 1)}
                  class="rounded p-0.5 text-text-subtle transition-colors hover:text-primary disabled:cursor-default disabled:opacity-30 disabled:hover:text-text-subtle"
                >
                  <span class="material-symbols-outlined notranslate text-[16px]" translate="no">arrow_downward</span>
                </button>
              </div>
              {#if onSelectProvider}
                <button
                  type="button"
                  onclick={() => onSelectProvider?.(group.provider)}
                  class="flex items-center gap-1 rounded-md border border-brand-500/30 bg-brand-500/10 px-2 py-0.5 text-[11px] font-medium text-brand-600 dark:text-brand-400 hover:bg-brand-500/20 transition-colors cursor-pointer"
                  title="Add or connect another account for {providerLabel(group.provider)}"
                >
                  <span class="material-symbols-outlined notranslate text-[13px]" translate="no">add</span>
                  <span>Connect</span>
                </button>
              {/if}
              <button
                type="button"
                onclick={() => toggleProviderGroup(group.provider)}
                class="text-[11px] text-text-muted/70 hidden sm:inline hover:text-text-main cursor-pointer"
              >
                {groupCollapsed[group.provider] ? 'Expand' : 'Collapse'}
              </button>
            </div>
          </div>
          {#if !groupCollapsed[group.provider]}
            {#if group.provider === 'claude'}
              <div class="mb-2">
                <ClaudeCacheTtl />
              </div>
            {/if}
            <div class="grid grid-cols-1 gap-2 md:grid-cols-2">
              {#each group.connections as conn (conn.id)}
        {@const isActive = isActiveConn(conn)}
        {@const quota = quotaData[conn.id]}
        {@const isLoading = quotaLoading[conn.id]}
        {@const error = quotaErrors[conn.id]}
        {@const rowBusy = deletingId === conn.id || togglingId === conn.id}
        {@const offlineQuota = !isActive ? getOfflineQuotaView(conn, quotaCache, Date.now()) : null}
        {@const offDescription = offlineQuota ? describeOffQuota(offlineQuota, Date.now()) : null}
        {@const cachedRawQuotas = offlineQuota?.quotaEntry?.quotas || []}
        {@const cachedVisibleQuotas = filterQuotasByVisibility(conn.provider, cachedRawQuotas, quotaVisibility)}
        {@const cachedHiddenQuotaRows = getHiddenQuotaRows(conn.provider, cachedRawQuotas, quotaVisibility)}
        {@const rawQuotas = quota?.quotas || []}
        {@const visibleQuotas = filterQuotasByVisibility(conn.provider, rawQuotas, quotaVisibility)}
        {@const hiddenQuotaRows = getHiddenQuotaRows(conn.provider, rawQuotas, quotaVisibility)}

        <div
          class="flex min-w-0 flex-col overflow-hidden rounded-xl border border-border/70 bg-surface shadow-2xs transition-all hover:border-border/90 {isActive
            ? ''
            : 'opacity-65 bg-surface/50'}"
        >
          <!-- Card header: Mobile responsive layout -->
          <div class="border-b border-border-subtle/80 bg-surface-2/30 px-2.5 py-1.5">
            <div class="flex flex-col gap-1.5 sm:flex-row sm:items-center sm:justify-between">
              <!-- Identity Left -->
              <div class="flex min-w-0 items-center justify-between gap-2">
                <div class="flex min-w-0 items-center gap-2">
                  <div
                    class="flex size-6.5 sm:size-7 shrink-0 items-center justify-center overflow-hidden rounded-md bg-surface-2 border border-border-subtle/50 p-0.5"
                  >
                    <img
                      src={getIconPath(conn.provider)}
                      alt={conn.provider}
                      class="size-5 object-contain"
                      onerror={(e) => {
                        ;(e.currentTarget as HTMLImageElement).style.display = 'none'
                      }}
                    />
                  </div>
                  <div class="min-w-0">
                    <div class="flex items-center gap-1.5 flex-wrap">
                      <h3 class="truncate text-xs font-semibold text-text-main">
                        {providerLabel(conn.provider)}
                      </h3>
                      <span
                        class="rounded-full px-1.5 py-0.2 text-[9px] font-semibold {!isActive
                          ? 'bg-surface-3 text-text-muted'
                          : conn.testStatus === 'active' || conn.testStatus === 'success'
                            ? 'bg-emerald-500/10 text-emerald-600 dark:text-emerald-400 border border-emerald-500/20'
                            : conn.testStatus === 'error' ||
                                conn.testStatus === 'expired' ||
                                conn.testStatus === 'unavailable'
                              ? 'bg-red-500/10 text-red-600 dark:text-red-400 border border-red-500/20'
                              : 'bg-surface-3 text-text-muted'}"
                      >
                        {!isActive ? 'disabled' : conn.testStatus || 'active'}
                      </span>
                    </div>
                    {#if getConnectionLabel(conn)}
                      <p class="truncate text-[11px] text-text-muted font-mono leading-tight">{formatEmailLabel(getConnectionLabel(conn), $emailPrivacy)}</p>
                    {/if}
                    {#if getConnectionSecondaryLabel(conn)}
                      <p class="truncate text-[10px] text-text-muted/80 leading-tight">{formatEmailLabel(getConnectionSecondaryLabel(conn), $emailPrivacy)}</p>
                    {/if}
                    {#if conn.provider === 'codex' || conn.provider === 'claude' || conn.provider === 'antigravity' || conn.provider === 'agy-acp'}
                      {@const badge = planBadgeOf(conn.id)}
                      {@const tierLabel = planLabel(badge?.plan)}
                      {@const expiry = formatPlanExpiry(badge?.expiresAt)}
                      {@const tierAmbiguous = isAmbiguousPlan(quotaData[conn.id]?.raw)}
                      {#if tierLabel || expiry.absolute}
                        <p
                          data-plan-badge
                          class="mt-0.5 flex flex-wrap items-center gap-x-1.5 text-[10px] text-text-muted/80"
                        >
                          {#if tierLabel}
                            {#if tierAmbiguous}
                              <button
                                type="button"
                                class="rounded-full bg-violet-500/10 px-1.5 py-0.2 text-[9px] font-semibold text-violet-600 dark:text-violet-300 transition-colors hover:bg-violet-500/20 focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50"
                                title={ANTIGRAVITY_AMBIGUOUS_PLAN_TIP}
                                data-plan-ambiguous
                                aria-describedby="agy-plan-tip-{conn.id}"
                              >
                                {tierLabel}
                              </button>
                              <span id="agy-plan-tip-{conn.id}" role="tooltip" class="sr-only">
                                {ANTIGRAVITY_AMBIGUOUS_PLAN_TIP}
                              </span>
                            {:else}
                              <span
                                class="rounded-full bg-violet-500/10 px-1.5 py-0.2 text-[9px] font-semibold text-violet-600 dark:text-violet-300"
                                title="Plan tier"
                              >
                                {tierLabel}
                              </span>
                            {/if}
                          {/if}
                          {#if expiry.absolute}
                            <span title={expiry.expired ? 'This plan has ended' : 'Plan end date'}>
                              {expiry.expired ? 'Ended' : 'Renews by'} {expiry.absolute}
                              {#if expiry.relative}
                                <span class="text-text-muted/60">· in {expiry.relative}</span>
                              {/if}
                            </span>
                          {/if}
                        </p>
                      {/if}
                    {/if}
                    {#if conn.provider === 'kiro'}
                      <div class="mt-0.5 flex flex-wrap items-center gap-1">
                        <span class="rounded-full bg-brand-500/10 px-1.5 py-0.2 text-[9px] font-semibold text-brand-600 dark:text-brand-300">
                          {kiroMethodLabel(conn)}
                        </span>
                        {#if kiroRegion(conn)}
                          <span class="rounded-full bg-blue-500/10 px-1.5 py-0.2 text-[9px] font-semibold text-blue-600 dark:text-blue-400">
                            {kiroRegion(conn)}
                          </span>
                        {/if}
                        {#if (conn.providerSpecificData as Record<string, unknown> | undefined)?.profileArn}
                          {@const profileArn = String((conn.providerSpecificData as Record<string, unknown>).profileArn)}
                          <button
                            type="button"
                            onclick={() => copyArn(profileArn, conn.id)}
                            title={profileArn}
                            class="inline-flex max-w-full items-center gap-1 rounded-full border border-border-subtle px-2 py-0.2 text-[9px] text-text-muted transition-colors hover:text-primary cursor-pointer"
                          >
                            <span class="material-symbols-outlined notranslate text-[11px]" translate="no">
                              {copiedArnId === conn.id ? 'check' : 'content_copy'}
                            </span>
                            <code class="truncate font-mono">{profileArn}</code>
                          </button>
                        {/if}
                      </div>
                    {/if}
                  </div>
                </div>

                <!-- On mobile: Active toggle placed in header right -->
                <div
                  class="sm:hidden inline-flex items-center shrink-0 pl-1"
                  title={isActive ? 'Disable connection' : 'Enable connection'}
                >
                  <Toggle
                    size="sm"
                    checked={isActive}
                    disabled={rowBusy}
                    onChange={(nextActive) => handleToggleConnectionActive(conn.id, nextActive)}
                  />
                </div>
              </div>

              <!-- Action buttons row -->
              <div class="flex shrink-0 items-center justify-end gap-1 pt-1 sm:pt-0 border-t border-border-subtle/40 sm:border-0 flex-wrap">
                {#if conn.provider === 'codex' || conn.provider === 'claude' || conn.provider === 'antigravity' || conn.provider === 'agy-acp'}
                  {@const resetCreditCount = getCodexResetCreditCount(quota)}
                  <button
                    type="button"
                    disabled={isLoading || rowBusy || resetCreditConsuming}
                    onclick={() => openResetCredits(conn)}
                    aria-label="Redeem a {conn.provider === 'claude' ? 'Claude' : 'Codex'} reset credit"
                    title={resetCreditCount > 0
                      ? `Redeem a ${conn.provider === 'claude' ? 'Claude' : 'Codex'} reset credit (${resetCreditCount} available)`
                      : `Check ${conn.provider === 'claude' ? 'Claude' : 'Codex'} reset credits`}
                    class="flex h-6.5 min-w-7.5 items-center justify-center gap-0.5 rounded-md border px-1.5 text-[10px] font-medium tabular-nums transition-colors disabled:cursor-not-allowed disabled:opacity-60 {resetCreditCount > 0 ? 'border-primary/30 bg-primary/5 text-primary hover:bg-primary/10' : 'border-border-subtle bg-surface-2 text-text-muted'}"
                  >
                    <span class="material-symbols-outlined notranslate text-[13px]" translate="no">restart_alt</span>
                    <span>{resetCreditCount}</span>
                  </button>
                {/if}

                {#if conn.provider === 'glm'}
                  {@const resetCardsObj = (quota?.raw as { resetCards?: { availableCount?: number } } | undefined)?.resetCards}
                  {@const resetCardCount = resetCardsObj?.availableCount ?? 0}
                  <button
                    type="button"
                    disabled={isLoading || rowBusy || glmResetCardConsuming}
                    onclick={() => openGlmResetCards(conn)}
                    aria-label="Redeem a GLM reset card"
                    title={resetCardCount > 0
                      ? `Redeem a GLM reset card (${resetCardCount} available)`
                      : 'Check GLM reset cards'}
                    class="flex h-6.5 min-w-7.5 items-center justify-center gap-0.5 rounded-md border px-1.5 text-[10px] font-medium tabular-nums transition-colors disabled:cursor-not-allowed disabled:opacity-60 {resetCardCount > 0 ? 'border-primary/30 bg-primary/5 text-primary hover:bg-primary/10' : 'border-border-subtle bg-surface-2 text-text-muted'}"
                  >
                    <span class="material-symbols-outlined notranslate text-[13px]" translate="no">restart_alt</span>
                    <span>{resetCardCount}</span>
                  </button>
                {/if}

                {#if conn.provider === 'zcode'}
                  {@const claimableObj = (quota?.raw as { claimable?: { planId: string; name: string }[] } | undefined)?.claimable}
                  {@const claimableCount = claimableObj?.length ?? 0}
                  <button
                    type="button"
                    disabled={isLoading || rowBusy || zcodeClaimConsuming}
                    onclick={() => openZcodeClaims(conn)}
                    aria-label="Claim a ZCode plan"
                    title={claimableCount > 0
                      ? `Claim a ZCode plan (${claimableCount} available)`
                      : 'Check claimable ZCode plans'}
                    class="flex h-11 sm:h-8 min-w-10 items-center justify-center gap-1 rounded-lg border px-2 text-[11px] font-medium tabular-nums transition-colors disabled:cursor-not-allowed disabled:opacity-60 {claimableCount > 0 ? 'border-primary/30 bg-primary/5 text-primary hover:bg-primary/10' : 'border-border-subtle bg-surface-2 text-text-muted'}"
                  >
                    <span class="material-symbols-outlined text-[15px]">redeem</span>
                    <span>{claimableCount}</span>
                  </button>
                {/if}

                {#if (conn.provider === 'minimax-code' || conn.provider === 'minimax-code-global') && conn.authType === 'oauth'}
                  {@const ci = minimaxCheckins[conn.id]}
                  {@const ciBusy = minimaxCheckinBusy[conn.id] === true}
                  {@const ciLabel = ci
                    ? ci.outcome === 'claimed' || ci.outcome === 'done'
                      ? `+${ci.credit}`
                      : ci.outcome
                    : 'Check in'}
                  <button
                    type="button"
                    disabled={isLoading || rowBusy || ciBusy}
                    onclick={() => checkInMiniMaxNow(conn)}
                    aria-label="MiniMax Code daily check-in"
                    title={ci
                      ? `Daily check-in: ${ci.outcome}${ci.streak ? `, streak ${ci.streak}` : ''}${ci.message ? ` — ${ci.message}` : ''}`
                      : "Claim today's MiniMax Code check-in"}
                    class="flex h-11 sm:h-8 min-w-10 items-center justify-center gap-1 rounded-lg border px-2 text-[11px] font-medium tabular-nums transition-colors disabled:cursor-not-allowed disabled:opacity-60 {ci && (ci.outcome === 'claimed' || ci.outcome === 'done')
                      ? 'border-primary/30 bg-primary/5 text-primary hover:bg-primary/10'
                      : ci && ci.outcome === 'failed'
                        ? 'border-red-500/30 bg-red-500/5 text-red-600 dark:text-red-400'
                        : 'border-border-subtle bg-surface-2 text-text-muted'}"
                  >
                    <span class="material-symbols-outlined text-[15px] {ciBusy ? 'animate-spin' : ''}">
                      {ciBusy ? 'progress_activity' : 'event_available'}
                    </span>
                    <span>{ciLabel}</span>
                  </button>
                {/if}

                {#if conn.provider === 'autoclaw' && conn.authType === 'oauth'}
                  {@const aci = autoclawCheckins[conn.id]}
                  {@const aciBusy = autoclawCheckinBusy[conn.id] === true}
                  {@const aciLabel = aci
                    ? aci.outcome === 'claimed' || aci.outcome === 'done'
                      ? `+${aci.credit}`
                      : aci.outcome
                    : 'Claim'}
                  <button
                    type="button"
                    disabled={isLoading || rowBusy || aciBusy}
                    onclick={() => checkInAutoClawNow(conn)}
                    aria-label="AutoClaw daily sign-in claim"
                    title={aci
                      ? `Daily sign-in: ${aci.outcome}${aci.message ? ` — ${aci.message}` : ''}`
                      : "Claim today's AutoClaw sign-in credits"}
                    class="flex h-11 sm:h-8 min-w-10 items-center justify-center gap-1 rounded-lg border px-2 text-[11px] font-medium tabular-nums transition-colors disabled:cursor-not-allowed disabled:opacity-60 {aci && (aci.outcome === 'claimed' || aci.outcome === 'done')
                      ? 'border-primary/30 bg-primary/5 text-primary hover:bg-primary/10'
                      : aci && aci.outcome === 'failed'
                        ? 'border-red-500/30 bg-red-500/5 text-red-600 dark:text-red-400'
                        : 'border-border-subtle bg-surface-2 text-text-muted'}"
                  >
                    <span class="material-symbols-outlined text-[15px] {aciBusy ? 'animate-spin' : ''}">
                      {aciBusy ? 'progress_activity' : 'event_available'}
                    </span>
                    <span>{aciLabel}</span>
                  </button>
                {/if}

                {#if supportsAutoPing(conn)}
                  {@const autoPingProvider = conn.provider as AutoPingProvider}
                  {@const isAutoPingActive = autoPingMaps[autoPingProvider]?.[conn.id] === true}
                  {@const hasSchedule =
                    (
                      autoPingSchedules[autoPingProvider]?.[conn.id] as
                        | { enabled?: boolean }
                        | undefined
                    )?.enabled === true}
                  <button
                    type="button"
                    onclick={() => toggleAutoPing(conn.id, conn.provider, !isAutoPingActive)}
                    title={AUTO_PING_TOOLTIPS[conn.provider]}
                    aria-label="Toggle auto-ping"
                    class="flex h-6.5 w-6.5 items-center justify-center rounded-md transition-colors hover:bg-surface-3 cursor-pointer {isAutoPingActive ? 'text-primary bg-primary/10' : 'text-text-muted hover:text-text-main'}"
                  >
                    <span class="material-symbols-outlined notranslate text-[14px]" translate="no">bolt</span>
                  </button>
                  <button
                    type="button"
                    onclick={() => (autoPingEditing = conn)}
                    title="Auto-ping schedule"
                    aria-label="Configure auto-ping schedule"
                    class="flex h-6.5 w-6.5 items-center justify-center rounded-md transition-colors hover:bg-surface-3 cursor-pointer {hasSchedule
                      ? 'text-primary bg-primary/10'
                      : 'text-text-muted hover:text-text-main'}"
                  >
                    <span class="material-symbols-outlined notranslate text-[14px]" translate="no">schedule</span>
                  </button>
                {/if}

                <!-- Refresh quota -->
                <button
                  type="button"
                  onclick={() => refreshProvider(conn.id, conn.provider)}
                  disabled={isLoading || rowBusy}
                  aria-label="Refresh quota"
                  title="Refresh quota"
                  class="flex h-6.5 w-6.5 items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-3 hover:text-text-main disabled:opacity-50 cursor-pointer"
                >
                  <span
                    class="material-symbols-outlined notranslate text-[14px] {isLoading
                      ? 'animate-spin'
                      : ''}" translate="no">refresh</span
                  >
                </button>

                <!-- Edit connection -->
                <button
                  type="button"
                  onclick={() => openEditModal(conn)}
                  disabled={rowBusy}
                  aria-label="Edit connection"
                  title="Edit connection"
                  class="flex h-6.5 w-6.5 items-center justify-center rounded-md text-text-muted transition-colors hover:bg-surface-3 hover:text-primary disabled:opacity-50 cursor-pointer"
                >
                  <span class="material-symbols-outlined notranslate text-[14px]" translate="no">edit</span>
                </button>

                <!-- Delete connection -->
                <button
                  type="button"
                  onclick={() => handleDeleteConnection(conn.id)}
                  disabled={rowBusy}
                  aria-label="Delete connection"
                  title="Delete connection"
                  class="flex h-6.5 w-6.5 items-center justify-center rounded-md text-text-muted transition-colors hover:bg-red-500/10 hover:text-red-500 disabled:opacity-50 cursor-pointer"
                >
                  <span
                    class="material-symbols-outlined notranslate text-[14px] {deletingId === conn.id
                      ? 'animate-pulse'
                      : ''}" translate="no">delete</span
                  >
                </button>

                <!-- On desktop: Active toggle placed at end of buttons -->
                <div
                  class="hidden sm:inline-flex items-center pl-1"
                  title={isActive ? 'Disable connection' : 'Enable connection'}
                >
                  <Toggle
                    size="sm"
                    checked={isActive}
                    disabled={rowBusy}
                    onChange={(nextActive) => handleToggleConnectionActive(conn.id, nextActive)}
                  />
                </div>
              </div>
            </div>
          </div>

          <!-- Card body: quota rows -->
          <div class="px-2 py-1.5">
            {#if !isActive && offlineQuota && offDescription}
              <div class="flex items-center gap-2 mb-1">
                <span class="material-symbols-outlined notranslate shrink-0 text-[14px] text-text-muted/60" translate="no">pause</span>
                <span class="text-xs font-medium text-text-muted">{offDescription.status}</span>
              </div>
              <p class="text-[10px] text-text-muted/70 leading-tight">{offDescription.detail}</p>
              {#if offlineQuota.quotaEntry}
                <QuotaTable
                  quotas={cachedVisibleQuotas}
                  compact
                  layoutMode={quotaLayout}
                  sortMode={conn.provider === 'codex' && quotaSortMode !== 'default'
                    ? (quotaSortMode as 'remaining-asc' | 'remaining-desc')
                    : 'default'}
                  showSortLabel={conn.provider === 'codex' && quotaSortMode !== 'default'}
                  onHideQuota={(quotaRow) => handleHideQuota(conn.provider, quotaRow)}
                />
                {#if offDescription.staleReset}
                  <p class="text-[10px] text-text-warning/80 leading-tight mt-1">This reading is stale — the account is turned off, so it can't be refreshed until turned back on.</p>
                {/if}
              {/if}
            {:else}
              {#if isLoading}
                <div class="py-5 flex items-center justify-center text-text-muted">
                  <Loader2 class="size-6 text-brand-500 animate-spin" />
                </div>
              {:else if error}
                <div class="py-5 text-center">
                  <p class="text-xs text-text-muted">{error}</p>
                </div>
              {:else if quota?.message}
                <div class="py-5 text-center">
                  <p class="text-xs text-text-muted">{quota.message}</p>
                </div>
              {:else}
                <QuotaTable
                  quotas={visibleQuotas}
                  compact
                  layoutMode={quotaLayout}
                  sortMode={conn.provider === 'codex' && quotaSortMode !== 'default'
                    ? (quotaSortMode as 'remaining-asc' | 'remaining-desc')
                    : 'default'}
                  showSortLabel={conn.provider === 'codex' && quotaSortMode !== 'default'}
                  onHideQuota={(quotaRow) => handleHideQuota(conn.provider, quotaRow)}
                />
                {#if visibleQuotas.length === 0 && rawQuotas.length === 0}
                  <div class="py-3 text-center text-xs text-text-muted">
                    Account active. No quota limits tracked.
                  </div>
                {/if}
              {/if}
            {/if}
            {#if (offlineQuota?.quotaEntry ? cachedHiddenQuotaRows : hiddenQuotaRows).length > 0}
              <div
                class="mt-2 flex min-w-0 items-center gap-1 border-t border-border-subtle/60 pt-2 text-[10px] text-text-muted"
              >
                <span class="material-symbols-outlined notranslate shrink-0 text-[14px]" translate="no">visibility_off</span>
                <span class="shrink-0">Hidden:</span>
                <div
                  class="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto whitespace-nowrap pb-2"
                >
                  {#each hiddenQuotaRows as quotaRow (getQuotaVisibilityKey(quotaRow))}
                    <button
                      type="button"
                      onclick={() => handleShowQuota(conn.provider, quotaRow)}
                      class="shrink-0 rounded-md border border-border-subtle px-1.5 py-0.5 transition-colors hover:bg-surface-3 hover:text-text-main"
                      title="Show this quota row"
                    >
                      {quotaRow.name}
                    </button>
                  {/each}
                </div>
              </div>
            {/if}
          </div>
        </div>
              {/each}
            </div>
          {/if}
        </section>
      {/each}
    </div>

    <!-- Pagination footer -->
    <div class="rounded-xl border border-border-subtle bg-surface-2/60 px-3 py-2">
      <div class="flex flex-wrap items-center justify-between gap-2">
        <span class="text-xs text-text-muted">{connectionsPageSummary}</span>
        <div class="flex flex-wrap items-center gap-2">
          <select
            value={isCustomPageSize ? 'custom' : String(pageSize)}
            onchange={(e) => {
              const nextValue = (e.currentTarget as HTMLSelectElement).value
              if (nextValue === 'custom') return
              const nextPageSize = Number.parseInt(nextValue, 10)
              if (Number.isFinite(nextPageSize)) handlePageSizeChange(nextPageSize)
            }}
            class="h-8 rounded-lg border border-border-subtle bg-surface-2 px-2 text-xs text-text-main outline-none transition-colors hover:bg-surface-3"
            aria-label="Accounts per page"
          >
            {#each ACCOUNT_PAGE_SIZE_OPTIONS as option (option)}
              <option value={String(option)}>{option} / page</option>
            {/each}
            <option value="custom">Custom</option>
          </select>
          <input
            type="number"
            min="1"
            max={String(ACCOUNT_PAGE_SIZE_MAX)}
            inputmode="numeric"
            bind:value={customPageSizeInput}
            onblur={commitCustomPageSize}
            onkeydown={handleCustomPageSizeKeydown}
            class="h-8 w-20 rounded-lg border border-border-subtle bg-surface-2 px-2 text-xs text-text-main outline-none transition-colors hover:bg-surface-3"
            aria-label="Custom accounts per page"
            placeholder="Custom"
          />
          <span class="text-xs text-text-muted">
            Page {pagination.page} / {pagination.totalPages}
          </span>
        </div>
        <div class="flex items-center gap-1.5">
          <button
            type="button"
            onclick={() => (page = 1)}
            disabled={pagination.page <= 1 || connectionsLoading || refreshingAll}
            class="flex h-11 sm:h-8 items-center rounded-lg border border-border-subtle px-3 text-xs text-text-main transition-colors hover:bg-surface-3 disabled:cursor-not-allowed disabled:opacity-40"
          >
            First Page
          </button>
          <button
            type="button"
            onclick={() => (page = Math.max(1, page - 1))}
            disabled={pagination.page <= 1 || connectionsLoading || refreshingAll}
            aria-label="Previous accounts page"
            class="tap-target flex h-11 sm:h-8 w-8 items-center justify-center rounded-lg border border-border-subtle text-text-main transition-colors hover:bg-surface-3 disabled:cursor-not-allowed disabled:opacity-40"
          >
            <span class="material-symbols-outlined text-[16px]">chevron_left</span>
          </button>
          <button
            type="button"
            onclick={() => (page = Math.min(pagination.totalPages, page + 1))}
            disabled={pagination.page >= pagination.totalPages || connectionsLoading || refreshingAll}
            aria-label="Next accounts page"
            class="tap-target flex h-11 sm:h-8 w-8 items-center justify-center rounded-lg border border-border-subtle text-text-main transition-colors hover:bg-surface-3 disabled:cursor-not-allowed disabled:opacity-40"
          >
            <span class="material-symbols-outlined text-[16px]">chevron_right</span>
          </button>
          <button
            type="button"
            onclick={() => (page = pagination.totalPages)}
            disabled={pagination.page >= pagination.totalPages || connectionsLoading || refreshingAll}
            class="flex h-11 sm:h-8 items-center rounded-lg border border-border-subtle px-3 text-xs text-text-main transition-colors hover:bg-surface-3 disabled:cursor-not-allowed disabled:opacity-40"
          >
            Last Page
          </button>
        </div>
      </div>
    </div>
  {/if}
</div>

{#if editingConnection}
  <EditConnectionModal
    connection={editingConnection}
    onClose={() => (editingConnection = null)}
    onSave={saveEditingConnection}
    onSaveError={(message) => alert(message)}
    testLabel="Test"
  />
{/if}

{#if autoPingEditing}
  <AutoPingScheduleModal
    open
    connectionName={autoPingEditing.name ?? undefined}
    reactive={autoPingMaps[autoPingEditing.provider as AutoPingProvider]?.[autoPingEditing.id] ===
      true}
    schedule={(autoPingSchedules[autoPingEditing.provider as AutoPingProvider]?.[
      autoPingEditing.id
    ] as AutoPingSchedule | null) ?? null}
    model={autoPingModels[autoPingEditing.provider as AutoPingProvider] || ''}
    timezone={localTimezone}
    onClose={() => (autoPingEditing = null)}
    onSave={saveAutoPingSchedule}
  />
{/if}

{#if resetCreditConn}
  <div class="fixed inset-0 z-50 flex items-center justify-center p-4">
    <div
      class="absolute inset-0 bg-black/50 backdrop-blur-[2px]"
      onclick={closeResetCredits}
      role="presentation"
    ></div>
    <div class="relative w-full max-w-md bg-surface border border-border-subtle rounded-[14px] shadow-[var(--shadow-elev)] p-6">
      <div class="flex items-center justify-between pb-3 border-b border-border-subtle mb-4">
        <h2 class="text-lg font-semibold text-text-main">Redeem a {resetCreditConn?.provider === 'claude' ? 'Claude' : 'Codex'} reset credit</h2>
        <button
          type="button"
          onclick={closeResetCredits}
          disabled={resetCreditConsuming}
          class="text-text-muted hover:text-text-main transition-colors disabled:opacity-50 cursor-pointer"
          aria-label="Close"
        >
          <span class="material-symbols-outlined">close</span>
        </button>
      </div>

      {#if resetCreditConfirming && resetCreditPending}
        <div class="rounded-lg border border-amber-500/30 bg-amber-500/10 p-4">
          <div class="flex items-start gap-3">
            <span class="material-symbols-outlined text-amber-500">warning</span>
            <div class="min-w-0">
              <p class="font-semibold text-text-main">Redeem this reset credit?</p>
              <p class="mt-1 text-sm text-text-muted">{getResetCreditConfirmation(resetCreditPending)}</p>
            </div>
          </div>
        </div>
        <div class="mt-3 rounded-lg border border-border-subtle px-3 py-2.5">
          <p class="text-sm font-medium text-text-main">{getResetCreditWindowTitle(resetCreditPending)}</p>
          {#if getCodexResetCreditExpiryLabel(resetCreditPending.expiresAt).relative}
            <p class="mt-0.5 text-[11px] text-text-muted">
              Expires in {getCodexResetCreditExpiryLabel(resetCreditPending.expiresAt).relative}
            </p>
          {/if}
        </div>
        {#if resetCreditError}
          <p class="mt-3 text-xs text-red-500">{resetCreditError}</p>
        {/if}
      {:else}
      <p class="text-xs text-text-muted mb-4">
        Redeeming a credit resets the {resetCreditConn?.provider === 'claude' ? 'Claude' : 'Codex'} usage window immediately instead of waiting for the
        countdown to run out.
      </p>

      {#if resetCreditLoading}
        <p class="text-sm text-text-muted py-4 text-center">Loading reset credits…</p>
      {:else if resetCreditError && resetCreditList.length === 0}
        <p class="text-sm text-red-500 py-4 text-center">{resetCreditError}</p>
      {:else if resetCreditList.length === 0 && resetCreditCount > 0}
        <p class="text-sm text-text-muted py-4 text-center">
          Credit details are currently unavailable. Refresh and try again.
        </p>
      {:else if resetCreditList.length === 0}
        <p class="text-sm text-text-muted py-4 text-center">No reset credits are available on this account.</p>
      {:else}
        <div class="space-y-2 max-h-64 overflow-y-auto">
          {#each resetCreditList as credit, index (credit.selectionToken)}
            <div
              class="flex flex-col gap-3 rounded-lg border px-3 py-2.5 sm:flex-row sm:items-center {resetCreditSelected ===
              credit.selectionToken
                ? 'border-primary/40 bg-primary/5'
                : 'border-border-subtle'}"
            >
              <span class="min-w-0 flex-1">
                <span class="block text-sm font-medium text-text-main">
                  {getResetCreditWindowTitle(credit)}
                  {#if index === 0}
                    <span class="ml-1 text-[10px] font-semibold text-primary">recommended</span>
                  {/if}
                </span>
                {#if getCodexResetCreditExpiryLabel(credit.expiresAt).relative}
                  <span class="block text-[11px] text-text-muted">
                    Expires in {getCodexResetCreditExpiryLabel(credit.expiresAt).relative} · {getCodexResetCreditExpiryLabel(credit.expiresAt).absolute}
                  </span>
                {:else}
                  <span class="block text-[11px] text-text-muted">No expiry date</span>
                {/if}
                {#if credit.description}
                  <span class="block text-[11px] text-text-subtle mt-0.5">{credit.description}</span>
                {/if}
              </span>
              <button
                type="button"
                onclick={() => requestResetCredit(credit)}
                disabled={resetCreditConsuming}
                class="shrink-0 px-2.5 py-1.5 rounded-lg bg-primary text-[11px] font-semibold text-white hover:bg-primary-hover transition-colors disabled:opacity-50 cursor-pointer"
              >
                Redeem
              </button>
            </div>
          {/each}
        </div>

        {#if resetCreditError}
          <p class="mt-3 text-xs text-red-500">{resetCreditError}</p>
        {/if}
      {/if}
      {/if}

      <div class="flex justify-end gap-2 mt-5">
        {#if resetCreditConfirming && resetCreditPending}
          <button
            type="button"
            onclick={backToResetCreditList}
            disabled={resetCreditConsuming}
            class="px-3 py-2 rounded-lg border border-border text-xs font-semibold text-text-main hover:bg-surface-2 transition-colors disabled:opacity-50 cursor-pointer"
          >
            Back
          </button>
          <button
            type="button"
            onclick={confirmResetCredit}
            disabled={resetCreditConsuming}
            class="px-3 py-2 rounded-lg bg-primary text-xs font-semibold text-white hover:bg-primary-hover transition-colors disabled:opacity-50 cursor-pointer"
          >
            {resetCreditConsuming ? 'Redeeming…' : 'Redeem credit'}
          </button>
        {:else}
          <button
            type="button"
            onclick={closeResetCredits}
            disabled={resetCreditConsuming}
            class="px-3 py-2 rounded-lg border border-border text-xs font-semibold text-text-main hover:bg-surface-2 transition-colors disabled:opacity-50 cursor-pointer"
          >
            Close
          </button>
        {/if}
      </div>
    </div>
  </div>
{/if}

{#if glmResetCardConn}
  <div class="fixed inset-0 z-50 flex items-center justify-center p-4">
    <div
      class="absolute inset-0 bg-black/50 backdrop-blur-[2px]"
      onclick={closeGlmResetCards}
      role="presentation"
    ></div>
    <div class="relative w-full max-w-md bg-surface border border-border-subtle rounded-[14px] shadow-[var(--shadow-elev)] p-6">
      <div class="flex items-center justify-between pb-3 border-b border-border-subtle mb-4">
        <h2 class="text-lg font-semibold text-text-main">Redeem a GLM reset card</h2>
        <button
          type="button"
          onclick={closeGlmResetCards}
          disabled={glmResetCardConsuming}
          class="text-text-muted hover:text-text-main transition-colors disabled:opacity-50 cursor-pointer"
          aria-label="Close"
        >
          <span class="material-symbols-outlined">close</span>
        </button>
      </div>

      {#if glmResetCardConfirming && glmResetCardPending}
        <div class="rounded-lg border border-amber-500/30 bg-amber-500/10 p-4">
          <div class="flex items-start gap-3">
            <span class="material-symbols-outlined text-amber-500">warning</span>
            <div class="min-w-0">
              <p class="font-semibold text-text-main">Redeem this reset card?</p>
              <p class="mt-1 text-sm text-text-muted">
                This will immediately reset your GLM quota window. The card will be consumed permanently.
              </p>
            </div>
          </div>
        </div>
        <div class="mt-3 rounded-lg border border-border-subtle px-3 py-2.5">
          <p class="text-sm font-medium text-text-main">
            {glmResetCardPending.type === 'FIVE_HOUR' ? '5-Hour Reset' : 'Weekly Reset'}
          </p>
          <p class="mt-0.5 text-[11px] text-text-muted">
            Expires {new Date(glmResetCardPending.expiresAt).toLocaleString()}
          </p>
        </div>
        {#if glmResetCardError}
          <p class="mt-3 text-xs text-red-500">{glmResetCardError}</p>
        {/if}
      {:else}
      <p class="text-xs text-text-muted mb-4">
        Redeeming a card resets the GLM usage window immediately instead of waiting for the
        countdown to run out. FIVE_HOUR cards reset the 5-hour window; WEEK cards reset the weekly quota.
      </p>

      {#if glmResetCardLoading}
        <p class="text-sm text-text-muted py-4 text-center">Loading reset cards…</p>
      {:else if glmResetCardError && glmResetCardList.length === 0}
        <p class="text-sm text-red-500 py-4 text-center">{glmResetCardError}</p>
      {:else if glmResetCardList.length === 0 && glmResetCardCount > 0}
        <p class="text-sm text-text-muted py-4 text-center">
          Card details are currently unavailable. Refresh and try again.
        </p>
      {:else if glmResetCardList.length === 0}
        <p class="text-sm text-text-muted py-4 text-center">No reset cards are available on this account.</p>
      {:else}
        <div class="space-y-2 max-h-64 overflow-y-auto">
          {#each glmResetCardList as credit, index (credit.recordId)}
            <div
              class="flex flex-col gap-3 rounded-lg border px-3 py-2.5 sm:flex-row sm:items-center {glmResetCardSelected ===
              credit.recordId
                ? 'border-primary/40 bg-primary/5'
                : 'border-border-subtle'}"
            >
              <span class="min-w-0 flex-1">
                <span class="block text-sm font-medium text-text-main">
                  {credit.type === 'FIVE_HOUR' ? '5-Hour Reset' : 'Weekly Reset'}
                  {#if index === 0}
                    <span class="ml-1 text-[10px] font-semibold text-primary">recommended</span>
                  {/if}
                </span>
                <span class="block text-[11px] text-text-muted">
                  Expires {new Date(credit.expiresAt).toLocaleString()}
                </span>
              </span>
              <button
                type="button"
                onclick={() => requestGlmResetCard(credit)}
                disabled={glmResetCardConsuming}
                class="shrink-0 px-2.5 py-1.5 rounded-lg bg-primary text-[11px] font-semibold text-white hover:bg-primary-hover transition-colors disabled:opacity-50 cursor-pointer"
              >
                Redeem
              </button>
            </div>
          {/each}
        </div>

        {#if glmResetCardError}
          <p class="mt-3 text-xs text-red-500">{glmResetCardError}</p>
        {/if}
      {/if}
      {/if}

      <div class="flex justify-end gap-2 mt-5">
        {#if glmResetCardConfirming && glmResetCardPending}
          <button
            type="button"
            onclick={backToGlmResetCardList}
            disabled={glmResetCardConsuming}
            class="px-3 py-2 rounded-lg border border-border text-xs font-semibold text-text-main hover:bg-surface-2 transition-colors disabled:opacity-50 cursor-pointer"
          >
            Back
          </button>
          <button
            type="button"
            onclick={confirmGlmResetCard}
            disabled={glmResetCardConsuming}
            class="px-3 py-2 rounded-lg bg-primary text-xs font-semibold text-white hover:bg-primary-hover transition-colors disabled:opacity-50 cursor-pointer"
          >
            {glmResetCardConsuming ? 'Redeeming…' : 'Redeem card'}
          </button>
        {:else}
          <button
            type="button"
            onclick={closeGlmResetCards}
            disabled={glmResetCardConsuming}
            class="px-3 py-2 rounded-lg border border-border text-xs font-semibold text-text-main hover:bg-surface-2 transition-colors disabled:opacity-50 cursor-pointer"
          >
            Close
          </button>
        {/if}
      </div>
    </div>
  </div>
{/if}

<AddOAuthModal
  open={showAddOAuthModal}
  onClose={() => (showAddOAuthModal = false)}
  {onSelectProvider}
/>

<QuotaResetModals
  request={resetRequest}
  onQuotaRefresh={refreshProvider}
  bind:resetCreditConsuming
  bind:glmResetCardConsuming
  bind:zcodeClaimConsuming
/>
