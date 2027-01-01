import { PROVIDER_CATALOG } from '../../lib/providers'

export type MainTab = 'overview' | 'details'
export type PeriodPreset =
  | '1h'
  | '3h'
  | '6h'
  | '12h'
  | '24h'
  | 'today'
  | '7d'
  | 'month'
  | '30d'
  | '60d'
  | 'all'
// A custom entry is "<n>d" or "<n>h"; the server parses both, so the selector is
// not limited to the presets below.
export type Period = PeriodPreset | (string & {})
export type TableView = 'kind' | 'model' | 'combo' | 'provider' | 'account' | 'apiKey' | 'endpoint'
export type ViewMode = 'costs' | 'tokens'

// ViewOption names one entry of a section's sub-view picker. The option carries
// its own icon so the closed control and the open list show the same mark.
export interface ViewOption {
  value: string
  label: string
  icon: string
}

export interface UsageItem {
  requests?: number
  errors?: number
  promptTokens?: number
  completionTokens?: number
  cachedTokens?: number
  cost?: number
  lastUsed?: string
  rawModel?: string
  accountName?: string
  keyName?: string
  endpoint?: string
  provider?: string
  key?: string
  avgTps?: number | null
  avgSpeed?: number | null
}

export interface RecentRequestItem {
  status?: string
  model?: string
  provider?: string
  requestedModel?: string
  comboName?: string
  /** How long the request took, for completed requests only. */
  latencyMs?: number
  /** Time to first token; generation speed excludes this when present. */
  ttftMs?: number
  promptTokens?: number
  cachedTokens?: number
  completionTokens?: number
  timestamp?: string
  /** Short failure message for an error/canceled row. */
  error?: string
  loopWarning?: string
}
export interface ActiveRequestItem {
  model?: string
  provider?: string
  account?: string
  count?: number
  /** What the client asked for: the combo name when a combo served it. */
  requestedModel?: string
  /** Set only when a combo served this request — the map animates on it. */
  comboName?: string
}


export interface FallbackAttemptItem {
  connectionId?: string
  account?: string
  provider?: string
  model?: string
  statusCode?: number | string
  error?: string
  latencyMs?: number
}

export interface LoopFindingItem {
  rule: string
  severity: 'warning' | 'critical'
  message: string
  tool?: string
  count?: number
}

export interface RequestDetailItem {
  id?: string
  status?: string
  timestamp?: string
  startedAt?: string
  endedAt?: string
  provider?: string
  model?: string
  requestedModel?: string
  connectionId?: string
  connName?: string
  connEmail?: string
  account?: string
  apiKey?: string
  combo?: string
  protocol?: string
  cacheSource?: string
  cost?: number
  error?: string
  loopWarning?: string
  anomalies?: LoopFindingItem[]
  attempts?: FallbackAttemptItem[]
  latency?: {
    total?: number
    ttft?: number
  }
  tokens?: {
    prompt_tokens?: number
    completion_tokens?: number
    cached_tokens?: number
    cache_read_input_tokens?: number
    // Translators store usage in either OpenAI field names or Claude field
    // names (input_tokens/output_tokens) — upstream issue #3890.
    input_tokens?: number
    output_tokens?: number
    cache_creation_input_tokens?: number
    // Anthropic reports the cache-write split per window; absent when the
    // upstream does not send the cache_creation object.
    cache_creation_5m_input_tokens?: number
    cache_creation_1h_input_tokens?: number
    reasoning_tokens?: number
    original_input_tokens?: number
    compressed_input_tokens?: number
    saved_tokens?: number
    saved_percent?: number
  }
  request?: {
    messages?: Array<{ role?: string; content?: unknown }>
  }
  response?: {
    content?: string
    error?: string
    status?: number
  }
  [key: string]: unknown
}

export interface StatsData {
  totalRequests?: number
  totalErrors?: number
  successRate?: number | null
  totalPromptTokens?: number
  totalCompletionTokens?: number
  totalCachedTokens?: number
  totalCost?: number
  byProvider?: Record<string, UsageItem>
  byKind?: Record<string, UsageItem>
  llmTotals?: UsageItem
  mediaTotals?: UsageItem
  byModel?: Record<string, UsageItem>
  byCombo?: Record<string, UsageItem>
  byAccount?: Record<string, UsageItem>
  byApiKey?: Record<string, UsageItem>
  byEndpoint?: Record<string, UsageItem>
  activeRequests?: ActiveRequestItem[]
  recentRequests?: RecentRequestItem[]
  errorProvider?: string
  pending?: unknown
}

export const HOUR_PERIODS: { value: PeriodPreset; label: string; short: string }[] = [
  { value: '1h', label: 'Last 1 hour', short: '1h' },
  { value: '3h', label: 'Last 3 hours', short: '3h' },
  { value: '6h', label: 'Last 6 hours', short: '6h' },
  { value: '12h', label: 'Last 12 hours', short: '12h' },
  { value: '24h', label: 'Last 24 hours', short: '24h' },
]

export const DAY_PERIODS: { value: PeriodPreset; label: string; short: string }[] = [
  { value: 'today', label: 'Today', short: 'Today' },
  { value: '7d', label: 'Last 7 days', short: '7d' },
  { value: 'month', label: 'This month', short: 'Month' },
  { value: '30d', label: 'Last 30 days', short: '30d' },
  { value: '60d', label: 'Last 60 days', short: '60d' },
  { value: 'all', label: 'All time', short: 'All' },
]

export const PERIODS: { value: PeriodPreset; label: string; short?: string }[] = [
  ...HOUR_PERIODS,
  ...DAY_PERIODS,
]

const PERIOD_PATTERN = /^(\d{1,5})([dh])$/

// periodLabel names any window the server accepts, including a custom one. A
// value that is neither preset nor custom is still shown verbatim rather than
// blank, so the control can never render an empty selection.
export function periodLabel(period: Period): string {
  const preset = PERIODS.find((p) => p.value === period)
  if (preset) return preset.label
  const match = PERIOD_PATTERN.exec(period)
  if (!match) return period
  return match[2] === 'd' ? `Last ${match[1]} days` : `Last ${match[1]} hours`
}

// normalizeCustomPeriod turns free text into the <n>d / <n>h form the server
// understands. Returns null when the text is not a usable window, so the caller
// can reject the input instead of sending a period that silently means 7 days.
export function normalizeCustomPeriod(input: string): PeriodPreset | null {
  const text = input.trim().toLowerCase().replace(/^\s+/, '')
  if (!text) return null
  const match = PERIOD_PATTERN.exec(text)
  if (match && Number(match[1]) > 0) return `${Number(match[1])}${match[2]}` as PeriodPreset
  if (text === 'all') return 'all'
  if (text === 'month') return 'month'
  return null
}

export const TABLE_OPTIONS: { value: TableView; label: string }[] = [
  { value: 'kind', label: 'By Kind (LLM / Media)' },
  { value: 'combo', label: 'By Combo' },
  { value: 'model', label: 'Usage by Model' },
  { value: 'provider', label: 'Usage by Provider' },
  { value: 'account', label: 'Usage by Account' },
  { value: 'apiKey', label: 'Usage by API Key' },
  { value: 'endpoint', label: 'Usage by Endpoint' },
]

function findCatalogProvider(providerId: string) {
  const id = providerId.trim()
  const lower = id.toLowerCase()
  return PROVIDER_CATALOG.find(
    (p) => p.id === id || p.alias === id || p.id.toLowerCase() === lower || p.alias?.toLowerCase() === lower
  )
}

/**
 * The legacy NanoGPT setup stored traffic under the synthetic compatible-node
 * id ("openai-compatible-chat-nanogpt"). After the native migration deletes that
 * node, historical usage rows still carry the old id; unless resolved they show
 * up as a raw truncated "openai-compatible-..." topology node. Resolve such an
 * id to its catalog provider only when no live custom node owns the id, so a
 * real operator-defined node keeps its configured name.
 */
export function legacyCompatibleProviderId(
  providerId?: string | null,
  nodes?: { id: string; name?: string }[]
): string | null {
  const id = (providerId || '').trim()
  if (!id) return null
  const lower = id.toLowerCase()
  const node = nodes?.find((n) => n?.id === id || n?.id?.toLowerCase().trim() === lower)
  if (node) return null
  if (!lower.startsWith('openai-compatible-') && !lower.startsWith('anthropic-compatible-')) return null
  const suffix = lower.replace(/^(openai|anthropic)-compatible-(?:chat-|responses-)?/, '')
  if (!suffix || suffix === lower) return null
  return findCatalogProvider(suffix)?.id ?? null
}

// providerDisplayName resolves a stored provider id to the label the dashboard
// shows. Custom compatible nodes persist under a synthetic id
// ("openai-compatible-chat-<suffix>") whose suffix can be mixed-case ("Wildy"),
// while the catalog carries the display name for everything else. Lookups fold
// case so a lowercased caller key ("...-wildy") still matches the stored node
// row. Unknown ids pass through unchanged.
export function providerDisplayName(
  providerId?: string | null,
  nodes?: { id: string; name?: string }[]
): string {
  const id = (providerId || '').trim()
  if (!id) return 'unknown'
  const lower = id.toLowerCase()
  const node = nodes?.find((n) => n?.id === id || n?.id?.toLowerCase().trim() === lower)
  if (node?.name) return node.name
  const cat = findCatalogProvider(id)
  if (cat?.name) return cat.name
  const legacy = legacyCompatibleProviderId(id, nodes)
  if (legacy) {
    const legacyCat = findCatalogProvider(legacy)
    if (legacyCat?.name) return legacyCat.name
  }
  return id
}

export function fmt(n?: number): string {
  return (n || 0).toLocaleString()
}

/** Share of input tokens served from the prompt cache, as a percentage. */
export function cacheHitPercent(cachedTokens?: number, inputTokens?: number): number | null {
  const cached = cachedTokens ?? 0
  const input = inputTokens ?? 0
  if (input <= 0) return null
  return Math.min(100, Math.max(0, Math.round((cached / input) * 1000) / 10))
}

export function cachedTokensFor(detail: RequestDetailItem): number {
  return detail.tokens?.cached_tokens ?? detail.tokens?.cache_read_input_tokens ?? 0
}

// Legacy Claude rows store 0 in the canonical columns, so a truthy `||`
// (matching upstream tokenDisplay.js) falls through to the Claude pair instead
// of rendering 0 for a request that did report usage. Upstream then reports the
// larger of prompt and cache-read, because a cache hit is already counted in
// prompt_tokens and reporting only that would understate the request.
export function getInputTokens(tokens?: RequestDetailItem['tokens']): number {
  const prompt = (tokens?.prompt_tokens || tokens?.input_tokens) || 0
  const cache = (tokens?.cached_tokens ?? tokens?.cache_read_input_tokens) || 0
  return prompt < cache ? cache : prompt
}

export function getOutputTokens(tokens?: RequestDetailItem['tokens']): number {
  return (tokens?.completion_tokens || tokens?.output_tokens) ?? 0
}

export function timeAgo(timestamp?: string): string {
  if (!timestamp) return 'just now'
  const diff = Math.floor((Date.now() - new Date(timestamp).getTime()) / 1000)
  if (diff < 60) return `${Math.max(1, diff)}s ago`
  if (diff < 3600) return `${Math.floor(diff / 60)}m ago`
  if (diff < 86400) return `${Math.floor(diff / 3600)}h ago`
  return `${Math.floor(diff / 86400)}d ago`
}

export function formatDuration(ms?: number | null): string {
  if (ms == null || isNaN(ms)) return '—'
  if (ms < 1000) return `${ms}ms`
  return `${(ms / 1000).toFixed(1)}s`
}

export function calculateTPSValue(
  completionTokens?: number | null,
  durationMs?: number | null,
  ttftMs?: number | null
): number | null {
  if (!completionTokens || completionTokens <= 0 || !durationMs || durationMs <= 0) return null
  const genTimeMs = ttftMs && ttftMs > 0 && ttftMs < durationMs ? durationMs - ttftMs : durationMs
  if (genTimeMs <= 0) return null
  return Number((completionTokens / (genTimeMs / 1000)).toFixed(1))
}

export function calculateTPS(
  completionTokens?: number | null,
  durationMs?: number | null,
  ttftMs?: number | null
): string | null {
  const tps = calculateTPSValue(completionTokens, durationMs, ttftMs)
  return tps != null ? `${tps.toFixed(1)} tps` : null
}

export function formatLocalTimestamp(ts?: string | null): string {
  if (!ts) return '—'
  try {
    const d = new Date(ts)
    if (isNaN(d.getTime())) return ts
    const dateStr = d.toLocaleDateString()
    const timeStr = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit', second: '2-digit' })
    return `${dateStr} ${timeStr}`
  } catch {
    return ts
  }
}

export function formatDetailStatus(detail: RequestDetailItem | null | undefined): string {
  if (!detail) return '—'
  if (detail.status === 'success' || detail.status === 'ok') return '200 OK'
  const code = detail.response?.status ?? (detail.attempts?.length ? detail.attempts[detail.attempts.length - 1]?.statusCode : undefined)
  if (code != null) {
    const num = typeof code === 'string' ? parseInt(code, 10) : code
    if (!Number.isNaN(num)) {
      const reasons: Record<number, string> = {
        400: 'Bad Request',
        401: 'Unauthorized',
        402: 'Payment Required',
        403: 'Forbidden',
        404: 'Not Found',
        408: 'Request Timeout',
        409: 'Conflict',
        422: 'Unprocessable Entity',
        429: 'Too Many Requests',
        499: 'Client Closed',
        500: 'Internal Error',
        502: 'Bad Gateway',
        503: 'Service Unavailable',
        504: 'Gateway Timeout',
      }
      return reasons[num] ? `${num} ${reasons[num]}` : `${num} Error`
    }
  }
  return detail.status ? (detail.status.charAt(0).toUpperCase() + detail.status.slice(1)) : 'Error'
}

export function extractDetailError(detail: RequestDetailItem | null | undefined): { status?: number | string; message?: string } | null {
  if (!detail || detail.status === 'success' || detail.status === 'ok') return null
  const status = detail.response?.status ?? (detail.attempts?.length ? detail.attempts[detail.attempts.length - 1]?.statusCode : undefined)
  let lastAttemptErr: string | undefined
  if (detail.attempts?.length) {
    for (let i = detail.attempts.length - 1; i >= 0; i--) {
      if (detail.attempts[i]?.error) {
        lastAttemptErr = detail.attempts[i].error
        break
      }
    }
  }
  const message = detail.response?.error || detail.error || lastAttemptErr || detail.response?.content
  if (!status && !message) return null
  return { status, message }
}
