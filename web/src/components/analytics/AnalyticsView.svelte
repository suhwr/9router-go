<script lang="ts">
  import { api, getAuthHeaders, normalizeLastError, type ProviderConnection, type ProviderNode } from '../../api/client'
  import { PROVIDER_CATALOG } from '../../lib/providers'
  import { createStaleGuard } from '../../lib/staleGuard'
  import {
    USAGE_SECTION_BY_TAB,
    USAGE_SECTION_BY_VALUE,
    type ActiveTab,
    type UsageSection,
  } from '../../lib/router'
  import {
    cacheHitPercent,
    calculateTPSValue,
    fmt,
    legacyCompatibleProviderId,
    providerDisplayName,
    timeAgo,
    type Period,
    type StatsData,
    type RequestDetailItem,
    type ActiveRequestItem,
    type RecentRequestItem
  } from './types'
  import CacheAnalyticsView from '../CacheAnalyticsView.svelte'
  import CompressionAnalyticsView from '../CompressionAnalyticsView.svelte'
  import PeriodSelect from './PeriodSelect.svelte'
  import SectionMenu from './SectionMenu.svelte'
  import SummaryKpiCards from './SummaryKpiCards.svelte'
  import UsageBreakdownTable from './UsageBreakdownTable.svelte'
  import UsageByAPIKeyTable from './UsageByAPIKeyTable.svelte'
  import RequestDetailsTab from './RequestDetailsTab.svelte'
  import UsageChart from './UsageChart.svelte'
  import ProviderTopologyCard from './ProviderTopologyCard.svelte'
  import ComboFlowCard from './ComboFlowCard.svelte'
  import { usageBlocks, isPanelVisible } from '../../lib/usagePanel.svelte'
  import Card from '../../lib/ui/Card.svelte'
  import { emailPrivacy, formatEmailLabel } from '../../lib/privacy'
  interface Props {
    connections?: ProviderConnection[]
    providerNodes?: ProviderNode[]
    tab?: ActiveTab
    onNavigate?: (tab: ActiveTab) => void
  }

  let { connections = [], providerNodes = [], tab = 'analytics', onNavigate = () => {} }: Props = $props()

  // Cache and Compression Analytics became sections of this page (issue #200),
  // each with a tab of its own, so a reload on /dashboard/usage/cache restores
  // that section. Overview and Details share one path and keep their state
  // here instead.
  // The initial value is read once, on purpose: `tab` is the tab the router
  // resolved on mount, and re-reading it later would yank the user off a
  // section they picked after a browser-back navigation restored the old path.
  // svelte-ignore state_referenced_locally
  let section = $state<UsageSection>(USAGE_SECTION_BY_TAB[tab] ?? 'overview')
  let period = $state<Period>('today')
  let isFetching = $state(false)

  // The two optional Overview panels start collapsed and say so with a chevron,
  // the same affordance the Details panels use. Collapsed is a view state, not a
  // preference: the switch that hides a panel outright is the arrangement's own
  // visibility toggle, and that one also skips the combo query below.
  let comboFlowOpen = $state(false)
  let usageTrendOpen = $state(true)
  // The trend's metric switch lives in the panel header, and the header label
  // describes the active metric — so both the mode and the hourly fact the
  // label repeats are owned here (UsageChart reports the bucket shape back).
  let trendMode = $state<'tokens' | 'costs'>('tokens')
  let trendHourly = $state(false)
  const trendLabel = $derived(
    trendMode === 'costs'
      ? `Estimated cost per ${trendHourly ? 'hour' : 'day'}, stacked by model family.`
      : `Tokens per ${trendHourly ? 'hour' : 'day'}, stacked by model family.`
  )
  // The stats read and the live stream fill the Overview's data panels: KPI
  // cards, topology map, Recent Requests, the breakdown table, and Combo flow.
  // The Usage trend is not one of them — it reads its own chart endpoint, and
  // only while it is expanded — so a section that shows nothing but the trend
  // must not poll what none of its cards draw (issue #506).
  const OVERVIEW_LIVE_PANELS = [
    'overview.kpi',
    'overview.topology',
    'overview.recent',
    'overview.breakdown',
    'overview.comboFlow',
  ] as const
  const overviewLive = $derived(OVERVIEW_LIVE_PANELS.some((id) => isPanelVisible(id)))

  // Choosing a section has to move the URL when that section owns one, or the
  // next reload silently drops back to Overview.
  $effect(() => {
    const desired = USAGE_SECTION_BY_VALUE[section]
    if (desired && desired !== tab) onNavigate(desired)
  })

  let stats = $state<StatsData>({})
  let stats3d = $state<StatsData | null>(null)
  let activeRequests = $state<ActiveRequestItem[]>([])
  let pulseProvider = $state<string>('')
  let activePulseMap = $state<Record<string, number>>({})
  let lastProvider = $state<string>('')
  let errorProvider = $state<string>('')

  // A failed stats read leaves the previous period's numbers on screen, and
  // those read as live. Since #148 the server answers 500 instead of a zeroed
  // body, so the failure arrives here as a thrown error: keep the message, and
  // let the template show the stale data as stale rather than as current.
  let statsError = $state('')
  // Combo definitions for the live map. The SSE already reports which combo a
  // request asked for (requestedModel); these supply the members it resolved
  // to, so the card can list models and providers instead of guessing.
  let comboDefs = $state<{ name: string; members: string[]; strategy?: string }[]>([])
  let detailsError = $state('')
  let pulseTimer: ReturnType<typeof setTimeout> | null = null

  function triggerPulse(provider: string) {
    if (!provider) return
    const key = provider.toLowerCase().trim()
    pulseProvider = provider
    activePulseMap = { ...activePulseMap, [key]: Date.now() + 2500 }
    if (pulseTimer) clearTimeout(pulseTimer)
    pulseTimer = setTimeout(() => {
      pulseProvider = ''
      const now = Date.now()
      const nextMap: Record<string, number> = {}
      for (const [k, exp] of Object.entries(activePulseMap)) {
        if (now < exp) nextMap[k] = exp
      }
      activePulseMap = nextMap
    }, 2600)
  }

  async function loadTopology3dStats() {
    try {
      const res = await api.getUsageStats('3d', 'none')
      if (res && res.byProvider) {
        stats3d = res
      }
    } catch (err) {
      console.warn('Failed to load 3d stats for topology:', err)
    }
  }
  // mergeRecent unions an incoming SSE list with what is on screen. The SSE
  // stream carries only this process's in-memory ring, so a plain replace
  // collapses the DB-backed list (20 rows after a REST load) down to the few
  // rows seen since the last restart — the list visibly blinks and rows below
  // vanish. Union + dedupe + newest-first keeps rows the stream has not seen.
  function mergeRecent(
    prev: RecentRequestItem[] | undefined,
    next: RecentRequestItem[] | undefined,
  ): RecentRequestItem[] {
    const byKey = new Map<string, RecentRequestItem>()
    const keyOf = (r: RecentRequestItem) =>
      `${r.model}|${r.provider}|${r.promptTokens}|${r.completionTokens}|${r.cachedTokens ?? 0}|${r.timestamp || ''}`
    for (const r of prev || []) byKey.set(keyOf(r), r)
    for (const r of next || []) {
      const key = keyOf(r)
      const existing = byKey.get(key)
      // SSE and REST can carry the same request with different fields: the DB
      // recent row may lack latency while the live ring has it. Keep fields
      // the incoming row omits instead of blanking them.
      byKey.set(key, existing ? { ...existing, ...r } : r)
    }
    return [...byKey.values()]
      .sort((a, b) => (b.timestamp || '').localeCompare(a.timestamp || ''))
      .slice(0, 20)
  }
  // Request details tab state
  let details = $state<RequestDetailItem[]>([])
  let detailsTotal = $state(0)
  let detailsPage = $state(1)
  let detailsLoading = $state(false)
  /**
   * Reads the usage aggregates for a window.
   *
   * `views` names the breakdowns the server should build. The five-second poll
   * passes 'none' (totals, activeRequests and recentRequests only) because that
   * is all the KPI row and the live pulse draw, while the four per-model maps
   * are 98% of the payload — 415 KB at 411 models, every five seconds. The
   * breakdown table is refreshed on its own, slower schedule and keeps its
   * previous maps in between, so a poll that omits them must merge rather than
   * replace: replacing would blank the table for four seconds out of every
   * five.
   */
  // A period switch or a poll can overtake an in-flight read, and the older
  // response resolving last would merge a previous window's totals under the
  // new period's heading. Each loader takes a ticket and discards its writes
  // once a newer read has started.
  const statsGuard = createStaleGuard()
  async function loadStats(targetPeriod: Period, views?: string) {
    const seq = statsGuard.next()
    isFetching = true
    try {
      const res = await api.getUsageStats(targetPeriod, views)
      if (!statsGuard.isCurrent(seq)) return
      if (res) {
        statsError = ''
        // A totals-only poll carries empty breakdown maps, so only the fields
        // it actually fills are merged. A plain spread would blank the
        // breakdown table for four seconds out of every five.
        stats =
          views === 'none'
            ? {
                ...stats,
                totalRequests: res.totalRequests,
                totalPromptTokens: res.totalPromptTokens,
                totalCompletionTokens: res.totalCompletionTokens,
                totalCachedTokens: res.totalCachedTokens,
                totalCost: res.totalCost,
                totalErrors: res.totalErrors,
                successRate: res.successRate,
                byProvider: res.byProvider,
                activeRequests: res.activeRequests,
                recentRequests: mergeRecent(stats.recentRequests, res.recentRequests),
                errorProvider: res.errorProvider,
                pending: res.pending,
              }
            : res
        if (Array.isArray(res.activeRequests)) {
          activeRequests = res.activeRequests
        }
        if (!lastProvider) {
          if (Array.isArray(res.activeRequests) && res.activeRequests.length > 0 && res.activeRequests[0].provider) {
            lastProvider = res.activeRequests[0].provider
          } else if (Array.isArray(res.recentRequests) && res.recentRequests.length > 0) {
            lastProvider = res.recentRequests[0].provider || ''
          }
        }
        if (res.errorProvider) {
          errorProvider = res.errorProvider
        }
        if (!stats3d || views !== 'none') {
          loadTopology3dStats()
        }
      }
    } catch (err) {
      if (!statsGuard.isCurrent(seq)) return
      // A broken read used to arrive as a zeroed 200 and land on screen as
      // "no traffic this period". The server now answers 500, so the failure
      // has to be named here or it vanishes into the console while the
      // previous period's numbers keep being read as current.
      statsError = normalizeLastError(err) || 'Usage could not be loaded.'
      console.error('Failed to load usage stats:', err)
    } finally {
      if (statsGuard.isCurrent(seq)) isFetching = false
    }
  }

  // Same guard for the paged table: two quick page clicks resolve out of
  // order, and the older response would flip the pager back to its page.
  const detailsGuard = createStaleGuard()
  async function loadDetails(page = 1, window: Period = period) {
    const seq = detailsGuard.next()
    detailsLoading = true
    detailsError = ''
    try {
      const limit = 20
      const offset = (page - 1) * limit
      const res = await api.getRequestDetails(limit, offset, window)
      if (!detailsGuard.isCurrent(seq)) return
      if (res && Array.isArray(res.details)) {
        details = res.details
        detailsTotal = res.total || 0
        detailsPage = page
      }
    } catch (err) {
      if (!detailsGuard.isCurrent(seq)) return
      detailsError = normalizeLastError(err) || 'Request details could not be loaded.'
      console.error('Failed to load request details:', err)
    } finally {
      if (detailsGuard.isCurrent(seq)) detailsLoading = false
    }
  }

  // The usage and details fetches follow the Overview and Details sections.
  // The moved Cache and Compression sections load their own data, so the
  // Overview's read must not run behind them.
  $effect(() => {
    if (section === 'overview' && overviewLive) loadStats(period)
  })

  $effect(() => {
    // The paged request table is one of the panels the arrangement can hide.
    // With it hidden the section draws no rows, so the read would only cost a
    // request and the page weight of a table nobody sees (issue #506).
    if (section === 'details' && isPanelVisible('details.requests')) {
      loadDetails(detailsPage, period)
    }
  })

  // Loaded once: editing a combo is rare, and a reload picks up the change. The
  // query is skipped outright while the Combo flow panel is hidden — the panel
  // draws nothing then, so the definitions would only cost a request and memory
  // (upstream #429). `isPanelVisible` reads the arrangement, so turning the panel
  // back on in Settings refetches without a reload.
  $effect(() => {
    if (!isPanelVisible('overview.comboFlow')) {
      comboDefs = []
      return
    }
    let cancelled = false
    api
      .getCombos()
      .then((rows: any[]) => {
        if (cancelled) return
        comboDefs = (Array.isArray(rows) ? rows : [])
          .map((c: any) => {
            let members: string[] = []
            try {
              const raw = typeof c?.models === 'string' ? JSON.parse(c.models) : c?.models
              if (Array.isArray(raw)) members = raw.map((m: any) => String(m))
            } catch {
              members = []
            }
            return { name: String(c?.name ?? ''), members, strategy: String(c?.strategy ?? '') }
          })
          .filter((c: { name: string }) => c.name !== '')
      })
      .catch(() => {
        if (!cancelled) comboDefs = []
      })
    return () => {
      cancelled = true
    }
  })

  // SSE real-time updates for activeRequests, recentRequests and error notifications
  $effect(() => {
    // The live stream fills the Overview's data panels and nothing else. With
    // every one of them hidden, the connection would stream numbers into a
    // page that draws none of them (issue #506).
    if (!overviewLive) return
    let isCancelled = false
    let controller: AbortController | null = null
    let reconnectTimeout: ReturnType<typeof setTimeout> | null = null

    let streamInitialized = false
    const seenRecentSignatures = new Set<string>()
    const reqSig = (r: RecentRequestItem) =>
      `${r.timestamp || ''}|${r.model || ''}|${r.provider || ''}|${r.promptTokens || 0}|${r.completionTokens || 0}|${r.cachedTokens || 0}`

    const connectStream = async () => {
      if (isCancelled) return
      controller = new AbortController()

      try {
        // Authenticate via HttpOnly session cookie / Authorization header,
        // never a plaintext API key in the URL query string.
        const res = await fetch('/api/usage/stream', {
          headers: getAuthHeaders(),
          credentials: 'same-origin',
          signal: controller.signal,
        })

        if (!res.ok) {
          throw new Error(`usage stream failed: ${res.status}`)
        }

        const reader = res.body?.getReader()
        const decoder = new TextDecoder()
        if (!reader) return

        let buffer = ''
        while (!isCancelled) {
          const { done, value } = await reader.read()
          if (done) break

          buffer += decoder.decode(value, { stream: true })
          const lines = buffer.split('\n')
          buffer = lines.pop() || ''

          for (const line of lines) {
            const trimmed = line.trim()
            if (!trimmed || trimmed.startsWith(':')) continue
            if (!trimmed.startsWith('data: ')) continue

            try {
              const data = JSON.parse(trimmed.slice(6))
              let nextRecent = stats.recentRequests
              let hasRecentChange = false
              let nextActive = activeRequests
              let hasActiveChange = false

              if (Array.isArray(data.recentRequests) && data.recentRequests.length > 0) {
                if (streamInitialized) {
                  for (const r of data.recentRequests) {
                    if (!r) continue
                    const sig = reqSig(r)
                    if (!seenRecentSignatures.has(sig)) {
                      seenRecentSignatures.add(sig)
                      if (r.provider) {
                        lastProvider = r.provider
                        triggerPulse(r.provider)
                      }
                    }
                  }
                  if (seenRecentSignatures.size > 200) {
                    const arr = Array.from(seenRecentSignatures)
                    seenRecentSignatures.clear()
                    for (const s of arr.slice(arr.length - 100)) {
                      seenRecentSignatures.add(s)
                    }
                  }
                } else {
                  for (const r of data.recentRequests) {
                    if (r) seenRecentSignatures.add(reqSig(r))
                  }
                  if (!lastProvider && data.recentRequests[0]?.provider) {
                    lastProvider = data.recentRequests[0].provider
                  }
                  streamInitialized = true
                }
                nextRecent = mergeRecent(stats.recentRequests, data.recentRequests)
                hasRecentChange = true
              }

              if (Array.isArray(data.activeRequests)) {
                nextActive = data.activeRequests
                hasActiveChange = true
                if (data.activeRequests.length > 0 && data.activeRequests[0].provider) {
                  lastProvider = data.activeRequests[0].provider
                }
              }

              if (hasActiveChange) {
                activeRequests = nextActive
              }

              if (hasRecentChange || hasActiveChange) {
                stats = {
                  ...stats,
                  ...(hasRecentChange ? { recentRequests: nextRecent } : {}),
                  ...(hasActiveChange ? { activeRequests: nextActive } : {}),
                }
              }

              if (data.errorProvider) {
                errorProvider = data.errorProvider
              }
            } catch (err) {
              console.error('Failed to parse SSE usage stream:', err)
            }
          }
        }
      } catch (err) {
        if (!isCancelled) {
          reconnectTimeout = setTimeout(connectStream, 3000)
        }
      }
    }

    connectStream()

    // Auto-poll stats every 5s so KPI counters smoothly increment in real time.
    //
    // The poll asks for totals only. The four per-model breakdown maps are 98%
    // of the payload (415 KB at 411 models) and the breakdown table draws one
    // of them at a time, so rebuilding all four every five seconds was 29 MB a
    // minute of JSON nobody was looking at. They are refreshed below on a
    // slower tick, and on a period change (which reads everything).
    const pollTimer = setInterval(() => {
      if (section === 'overview' && (typeof document === 'undefined' || !document.hidden)) {
        loadStats(period, 'none')
      }
    }, 5000)

    // The breakdown maps change slowly enough that a table four seconds stale
    // reads the same as a fresh one, and this keeps them current without
    // paying the per-poll cost.
    const breakdownTimer = setInterval(() => {
      if (section === 'overview' && (typeof document === 'undefined' || !document.hidden)) {
        loadStats(period)
        loadTopology3dStats()
      }
    }, 30000)

    return () => {
      isCancelled = true
      if (controller) controller.abort()
      if (reconnectTimeout) clearTimeout(reconnectTimeout)
      if (pulseTimer) clearTimeout(pulseTimer)
      clearInterval(pollTimer)
      clearInterval(breakdownTimer)
    }
  })
  let nodeNameById = $derived.by(() => {
    const m = new Map<string, string>()
    for (const n of providerNodes || []) {
      if (n?.id && n?.name) {
        m.set(n.id, n.name)
        m.set(n.id.toLowerCase().trim(), n.name)
        if (n.urlSuffix) {
          m.set(n.urlSuffix.toLowerCase().trim(), n.name)
        }
        if (n.prefix) {
          m.set(n.prefix.toLowerCase().trim(), n.name)
        }
      }
    }
    return m
  })

  let catalogIndex = $derived.by(() => {
    const m = new Map<string, (typeof PROVIDER_CATALOG)[number]>()
    for (const p of PROVIDER_CATALOG) {
      m.set(p.id.toLowerCase(), p)
      if (p.alias) m.set(p.alias.toLowerCase(), p)
    }
    return m
  })

  function topologyName(providerId: string, fallbackName?: string): string {
    // The fallback is a connection name, and for OAuth connections that is
    // the account email — mask it the same way the connection lists do.
    const raw = (providerId || '').trim()
    const resolvedName = nodeNameById.get(raw) ?? nodeNameById.get(raw.toLowerCase())
    const nodeName = formatEmailLabel(resolvedName ?? '', $emailPrivacy)
    if (nodeName) return nodeName
    let cat = catalogIndex.get(raw.toLowerCase())
    if (!cat) {
      const legacyId = legacyCompatibleProviderId(raw, providerNodes)
      if (legacyId) cat = catalogIndex.get(legacyId.toLowerCase())
    }
    if (cat?.name) return cat.name
    // Only fall back to the connection label if it isn't a numeric ID (a
    // connection label like "12") and isn't an OAuth account email: an email
    // is the connection's identity, not the provider's name, so it must never
    // stand in as the topology node label even with privacy masking off.
    if (fallbackName && fallbackName !== providerId) {
      const trimmed = fallbackName.trim()
      if (!/^\d+$/.test(trimmed) && !trimmed.includes('@')) return formatEmailLabel(fallbackName, $emailPrivacy)
      return providerId
    }
    return providerId
  }

  let topologyProviders = $derived.by(() => {
    const seen = new Set<string>()
    const list: { id: string; alias?: string; name: string; color?: string; type: string; requests?: number }[] = []

    // The topology map displays the active routing network in the 3-day context
    const usage3d = stats3d?.byProvider || stats.byProvider || {}

    const has3dUsage = (provId: string) => {
      if (!provId) return false
      const raw = provId.trim()
      const canonical = raw.toLowerCase()
      const cat = catalogIndex.get(canonical)
      const keys = [raw, canonical, cat?.id, cat?.alias].filter(Boolean) as string[]
      return keys.some((k) => (usage3d[k]?.requests || 0) > 0)
    }

    const addProvider = (provId: string, type: string, customName?: string) => {
      if (!provId) return
      const raw = provId.trim()
      const canonical = raw.toLowerCase()
      let cat = catalogIndex.get(canonical)
      if (!cat) {
        // Historical usage under a deleted legacy compatible node (for example
        // openai-compatible-chat-nanogpt) resolves to the native catalog entry
        // so the topology keeps one "NanoGPT" node instead of a raw truncated id.
        const legacyId = legacyCompatibleProviderId(raw, providerNodes)
        if (legacyId) cat = catalogIndex.get(legacyId.toLowerCase())
      }
      if (cat?.hidden) return

      const targetId = cat?.id || raw
      if (seen.has(canonical) || seen.has(targetId)) return
      seen.add(targetId)
      seen.add(canonical)
      if (cat?.alias) seen.add(cat.alias.toLowerCase())

      const reqCount = (usage3d[targetId]?.requests || usage3d[canonical]?.requests || 0)
      list.push({
        id: targetId,
        alias: cat?.alias,
        name: topologyName(targetId, customName),
        color: cat?.color || '#3B82F6',
        type,
        requests: reqCount
      })
    }

    // 1. Live in-flight requests (highest priority)
    for (const r of activeRequests) {
      if (r?.provider) addProvider(r.provider, 'active')
    }

    // 2. Active recent pulses (requests completed in last 2.5s)
    const now = Date.now()
    for (const [prov, exp] of Object.entries(activePulseMap)) {
      if (now < exp) addProvider(prov, 'active')
    }
    if (pulseProvider) addProvider(pulseProvider, 'active')

    // 3. Recent requests list
    for (const r of stats.recentRequests || []) {
      if (r?.provider) addProvider(r.provider, 'recent')
    }

    // 4. All providers with requests in the 3-day context from usage3d
    for (const [provId, usage] of Object.entries(usage3d)) {
      if (usage && (usage.requests ?? 0) > 0) {
        addProvider(provId, 'stats')
      }
    }

    // 5. User-configured connections ONLY if used in the 3-day context
    for (const c of connections) {
      if (c?.provider && has3dUsage(c.provider)) {
        addProvider(c.provider, 'connection', c.name || undefined)
      }
    }

    // 6. Custom provider nodes ONLY if used in the 3-day context
    for (const n of providerNodes || []) {
      if (n?.id && (has3dUsage(n.id) || (n.prefix && has3dUsage(n.prefix)))) {
        addProvider(n.id, 'custom', n.name)
      }
    }

    // 7. Free/no-auth defaults if used in the 3-day context
    const FREE_DEFAULTS = ['antigravity', 'opencode', 'nvidia', 'openrouter', 'clinepass']
    for (const f of FREE_DEFAULTS) {
      if (has3dUsage(f)) addProvider(f, 'default')
    }

    // Deterministic sorting so node positions never jump or shuffle
    list.sort((a, b) => a.name.localeCompare(b.name, undefined, { sensitivity: 'base', numeric: true }))

    return list
  })
</script>

<!-- The section picker, defined once here and handed to the sections that put
     it in their own header row beside their own controls (issue #209). -->
{#snippet sectionMenu()}
  <SectionMenu {section} onSectionChange={(next) => (section = next)} />
{/snippet}

<!-- Both optional Overview panels are collapsed by default and say so with the
     same chevron the Details panels use, so a reader recognizes the affordance
     without learning a second one. -->
{#snippet panelToggle(open: boolean, label: string, onToggle: () => void)}
  <button
    type="button"
    aria-expanded={open}
    aria-label="Toggle {label}"
    onclick={onToggle}
    class="shrink-0 cursor-pointer self-start rounded-lg p-1 text-text-muted transition-colors hover:bg-surface-3 hover:text-text-main focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50 sm:self-auto"
  >
    <span
      class="material-symbols-outlined text-[18px] transition-transform duration-200"
      style:transform={open ? 'rotate(180deg)' : 'rotate(0deg)'}
    >
      expand_more
    </span>
  </button>
{/snippet}


<div class="flex min-w-0 flex-col gap-3">
  {#if section === 'overview' || section === 'details'}
    <div class="flex items-center justify-between gap-2">
      {@render sectionMenu()}

      <PeriodSelect value={period} busy={isFetching} onChange={(next) => (period = next)} />
    </div>
  {/if}

  <!-- A failed read leaves the previous period's numbers below, so say what
       happened and mark them stale rather than let them read as current. The
       retry is the same load the refresh button already calls. -->
  {#if section === 'overview' && statsError}
    <div
      role="alert"
      class="flex flex-col gap-2 rounded-[14px] border border-red-500/30 bg-surface px-4 py-3 sm:flex-row sm:items-center sm:justify-between"
    >
      <div class="flex min-w-0 items-start gap-2">
        <span class="material-symbols-outlined mt-px text-[18px] text-red-600 dark:text-red-400" aria-hidden="true">error</span>
        <div class="min-w-0">
          <p class="text-sm font-medium text-text-main">Usage could not be loaded. The figures below are from the last successful read.</p>
          <p class="mt-0.5 break-words text-[11px] text-text-muted">{statsError}</p>
        </div>
      </div>
      <button
        type="button"
        onclick={() => loadStats(period)}
        disabled={isFetching}
        class="shrink-0 self-start rounded-lg border border-border px-3 py-1.5 text-xs font-medium text-text-main transition-colors hover:bg-surface-2 focus:outline-none focus-visible:ring-2 focus-visible:ring-brand-500/50 disabled:opacity-50 sm:self-auto"
      >
        {isFetching ? 'Retrying…' : 'Retry'}
      </button>
    </div>
  {/if}

  {#if section === 'overview'}
    <!-- The panels of this section, in the arrangement Settings holds. A block
         is one panel, except for the map + Recent Requests row: those two share
         one grid row while both are visible and adjacent, and fall apart into
         full-width blocks once the arrangement separates them. -->
    {#each usageBlocks('overview') as block (block.key)}
      {#if block.key === 'overview.kpi'}
        <SummaryKpiCards {stats} />
      {:else if block.key === 'overview.comboFlow'}
        <!-- Combo flow: router -> combo -> members, only while a combo is in use
             (or just finished). The provider map keeps its own animation. The
             panel starts collapsed: the flow is only interesting while a request
             is moving, and an expanded empty tree reads as a broken panel. The
             header is the Details panels' own — same fonts, same chevron, with
             the panel's icon in front of the title. -->
        <Card padding="none" class="overflow-hidden border border-border">
          <div
            class="flex items-center justify-between gap-2 bg-surface-2 px-3.5 py-2 {comboFlowOpen
              ? 'border-b border-border'
              : ''}"
          >
            <div class="flex min-w-0 items-center gap-2">
              <span class="material-symbols-outlined text-[16px] text-text-muted" aria-hidden="true"
                >account_tree</span
              >
              <div class="min-w-0">
                <h2 class="font-headline text-xs font-bold text-text-main">Combo flow</h2>
                <p class="font-body text-[11px] text-text-muted truncate">Router → combo → members, live</p>
              </div>
            </div>
            {@render panelToggle(comboFlowOpen, 'Combo flow', () => (comboFlowOpen = !comboFlowOpen))}
          </div>
          {#if comboFlowOpen}
            <div class="p-3.5">
              <ComboFlowCard
                combos={comboDefs}
                {activeRequests}
                recentRequests={stats.recentRequests || []}
                {errorProvider}
              />
            </div>
          {/if}
        </Card>
      {:else if block.key === 'overview.topology+overview.recent'}
        <div class="grid min-w-0 grid-cols-1 items-stretch gap-3 xl:grid-cols-1 2xl:grid-cols-[minmax(0,1.55fr)_minmax(0,1fr)]">
          {@render topologyMap()}
          {@render recentRequestsCard()}
        </div>
      {:else if block.key === 'overview.topology'}
        {@render topologyMap()}
      {:else if block.key === 'overview.recent'}
        {@render recentRequestsCard()}
      {:else if block.key === 'overview.trend'}
        <!-- Usage trend: the same collapsed-by-default shape as Combo flow, so the
             two optional panels read alike. The metric switch lives here, in the
             header, beside the chevron — the label below it names what is drawn,
             so the two cannot disagree. -->
        <Card padding="none" class="overflow-hidden border border-border">
          <div
            class="flex flex-wrap items-center justify-between gap-2 bg-surface-2 px-3.5 py-2 {usageTrendOpen
              ? 'border-b border-border'
              : ''}"
          >
            <div class="flex min-w-0 items-center gap-2">
              <span class="material-symbols-outlined text-[16px] text-text-muted" aria-hidden="true"
                >monitoring</span
              >
              <div class="min-w-0">
                <h2 class="font-headline text-xs font-bold text-text-main">Usage trend</h2>
                <p class="font-body text-[11px] text-text-muted truncate">{trendLabel}</p>
              </div>
            </div>
            <div class="flex items-center gap-1.5 shrink-0">
              <div
                class="inline-flex rounded-lg bg-surface border border-border p-0.5"
                role="group"
                aria-label="Chart metric"
              >
                <button
                  type="button"
                  onclick={() => (trendMode = 'costs')}
                  class="rounded-md px-2.5 py-0.5 text-[11px] font-semibold transition-colors cursor-pointer {trendMode ===
                  'costs'
                    ? 'bg-brand-500 text-white'
                    : 'text-text-muted hover:text-text-main'}"
                >
                  Costs
                </button>
                <button
                  type="button"
                  onclick={() => (trendMode = 'tokens')}
                  class="rounded-md px-2.5 py-0.5 text-[11px] font-semibold transition-colors cursor-pointer {trendMode ===
                  'tokens'
                    ? 'bg-brand-500 text-white'
                    : 'text-text-muted hover:text-text-main'}"
                >
                  Tokens
                </button>
              </div>
              {@render panelToggle(usageTrendOpen, 'Usage trend', () => (usageTrendOpen = !usageTrendOpen))}
            </div>
          </div>
          {#if usageTrendOpen}
            <div class="p-3.5">
              <UsageChart {period} bind:viewMode={trendMode} bind:hourly={trendHourly} />
            </div>
          {/if}
        </Card>
      {:else if block.key === 'overview.breakdown'}
        <UsageBreakdownTable {stats} {providerNodes} />
      {:else if block.key === 'overview.byApiKey'}
        <UsageByAPIKeyTable {period} />
      {/if}
    {/each}
  {:else if section === 'cache'}
    <CacheAnalyticsView>
      {#snippet headerLeft()}
        {@render sectionMenu?.()}
      {/snippet}
    </CacheAnalyticsView>
  {:else if section === 'compression'}
    <CompressionAnalyticsView>
      {#snippet headerLeft()}
        {@render sectionMenu?.()}
      {/snippet}
    </CompressionAnalyticsView>
  {:else}
    <RequestDetailsTab
      {details}
      {detailsTotal}
      {detailsPage}
      {detailsLoading}
      {detailsError}
      onPageChange={loadDetails}
      onRefresh={() => loadDetails(detailsPage)}
      {providerNodes}
      {connections}
    />
  {/if}
</div>
{#snippet topologyMap()}
  <ProviderTopologyCard
    providers={topologyProviders}
    {activeRequests}
    {activePulseMap}
    {pulseProvider}
    {lastProvider}
    {errorProvider}
    onRefresh={() => {
      loadStats(period)
      loadTopology3dStats()
    }}
  />
{/snippet}

{#snippet recentRequestsCard()}
  <div
    class="flex min-w-0 flex-col overflow-hidden rounded-xl border border-border bg-surface h-[360px] sm:h-[390px]"
  >
    <div class="flex shrink-0 items-center justify-between gap-2 border-b border-border bg-surface-2/60 px-3.5 py-2">
      <div class="flex min-w-0 items-center gap-2">
        <span class="material-symbols-outlined text-[16px] text-text-muted shrink-0">history</span>
        <h2 class="truncate text-xs font-bold uppercase tracking-wider text-text-main">Recent Requests</h2>
      </div>
      <span class="shrink-0 rounded-full border border-border bg-surface px-2 py-0.5 text-[10px] font-medium text-text-muted tabular-nums">
        {stats.recentRequests?.length || 0} recent
      </span>
    </div>

    {#if !stats.recentRequests || stats.recentRequests.length === 0}
      <div class="flex flex-1 items-center justify-center p-6 text-xs text-text-muted">
        No requests recorded yet.
      </div>
    {:else}
      <div class="grid shrink-0 grid-cols-[minmax(0,1fr)_52px_52px_84px_54px] items-center gap-x-1.5 border-b border-border/60 bg-surface-2/30 px-3.5 py-1.5 font-mono text-[9px] font-semibold uppercase tracking-wider text-text-subtle">
        <span>Model</span>
        <span class="text-right">In</span>
        <span class="text-right">Out</span>
        <span class="text-right">Cache</span>
        <span class="text-right">tok/s</span>
      </div>
      <div class="flex-1 overflow-y-auto px-3 py-1">
        {#each stats.recentRequests as req, rIdx (`${req.timestamp}-${req.model}-${rIdx}`)}
          {@const tps = calculateTPSValue(req.completionTokens, req.latencyMs, req.ttftMs)}
          {@const hitPct = cacheHitPercent(req.cachedTokens, req.promptTokens)}
          {@const failed = Boolean(req.status && req.status !== 'ok' && req.status !== 'success')}
          <div class="grid grid-cols-[minmax(0,1fr)_52px_52px_84px_54px] items-center gap-x-1.5 rounded-lg px-1.5 py-1.5 text-xs transition-colors hover:bg-surface-2/40">
            <div class="flex min-w-0 items-center gap-2">
              <span
                class="size-1.5 shrink-0 rounded-full {failed
                  ? req.status === 'canceled'
                    ? 'bg-text-muted'
                    : 'bg-red-500'
                  : 'bg-success'}"
                title={req.status}
              ></span>
              <div class="min-w-0 flex-1">
                <div class="flex min-w-0 items-center gap-1" title={req.loopWarning ? `Warning: ${req.loopWarning} · ${req.model}` : req.model}>
                  {#if req.loopWarning}
                    <span class="material-symbols-outlined notranslate shrink-0 text-[13px] text-amber-500" translate="no">warning</span>
                  {/if}
                  <span class="truncate font-mono text-[11px] font-medium {failed ? 'text-red-500' : 'text-text-main'}">{req.model}</span>
                </div>
                <div class="flex min-w-0 items-center gap-1.5 text-[10px] text-text-muted">
                  {#if req.provider}
                    <span class="truncate">{providerDisplayName(req.provider, providerNodes)}</span>
                  {/if}
                  <span class="shrink-0 text-text-subtle">{timeAgo(req.timestamp)}</span>
                  {#if failed}
                    <span class="shrink-0 font-medium {req.status === 'canceled' ? 'text-text-muted' : 'text-red-500'}">
                      {req.status === 'canceled' ? 'Canceled' : 'Error'}
                    </span>
                  {/if}
                </div>
                {#if failed && req.error}
                  <div class="truncate text-[10px] text-red-500/90" title={req.error}>{req.error}</div>
                {/if}
              </div>
            </div>
            <span class="text-right font-mono text-[11px] font-medium text-primary tabular-nums" title={`Input tokens: ${(req.promptTokens ?? 0).toLocaleString()}`}>
              {fmt(req.promptTokens)}
            </span>
            <span class="text-right font-mono text-[11px] font-medium text-success tabular-nums" title={`Output tokens: ${(req.completionTokens ?? 0).toLocaleString()}`}>
              {fmt(req.completionTokens)}
            </span>
            <span
              class="flex flex-col items-end font-mono leading-tight tabular-nums"
              title={hitPct != null ? `Cache hit ${hitPct}% of input tokens` : 'Cache hit tokens'}
            >
              <span class="text-[11px] font-medium text-purple-400">{fmt(req.cachedTokens)}</span>
              {#if hitPct != null}
                <span class="text-[9px] text-text-subtle">{hitPct}%</span>
              {/if}
            </span>
            <span class="text-right font-mono text-[11px] tabular-nums {tps != null ? 'text-amber-500' : 'text-text-subtle'}" title="Output speed">
              {tps != null ? `${tps.toFixed(1)}/s` : '—'}
            </span>
          </div>
        {/each}
      </div>
    {/if}
  </div>
{/snippet}
