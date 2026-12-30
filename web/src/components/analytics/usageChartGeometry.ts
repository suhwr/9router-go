export interface StackedAreaPoint {
  cumulative: number[]
}

interface Point {
  x: number
  y: number
}

function fmt(n: number): string {
  return String(Math.round(n * 100) / 100)
}

/**
 * Monotone cubic Hermite segments through the points. Smooth enough to avoid
 * the sharp mountain peaks of straight segments, and monotone so a band never
 * overshoots its bucket values or crosses a neighbouring band.
 */
function smoothSegments(points: Point[]): string {
  const n = points.length
  if (n < 2) return ''
  const dx: number[] = []
  const slope: number[] = []
  for (let i = 0; i < n - 1; i++) {
    dx[i] = points[i + 1].x - points[i].x
    slope[i] = dx[i] !== 0 ? (points[i + 1].y - points[i].y) / dx[i] : 0
  }
  const m: number[] = new Array(n).fill(0)
  if (n === 2) {
    m[0] = slope[0]
    m[1] = slope[0]
  } else {
    m[0] = slope[0]
    m[n - 1] = slope[n - 2]
    for (let i = 1; i < n - 1; i++) {
      if (slope[i - 1] * slope[i] <= 0) {
        m[i] = 0
      } else {
        const h0 = Math.abs(dx[i - 1])
        const h1 = Math.abs(dx[i])
        const w1 = 2 * h1 + h0
        const w2 = h1 + 2 * h0
        m[i] = (w1 + w2) / (w1 / slope[i - 1] + w2 / slope[i])
      }
    }
  }
  const out: string[] = []
  for (let i = 0; i < n - 1; i++) {
    const h = dx[i]
    const cp1x = points[i].x + h / 3
    const cp1y = points[i].y + (m[i] * h) / 3
    const cp2x = points[i + 1].x - h / 3
    const cp2y = points[i + 1].y - (m[i + 1] * h) / 3
    out.push(
      `C ${fmt(cp1x)},${fmt(cp1y)} ${fmt(cp2x)},${fmt(cp2y)} ${fmt(points[i + 1].x)},${fmt(points[i + 1].y)}`,
    )
  }
  return out.join(' ')
}

/**
 * Builds one band of a stacked area chart with smooth monotone boundaries.
 *
 * The bottom edge walks the buckets in reverse, so it reads each bucket's own
 * previous cumulative value. Reading `points[i]` while x is `points[idx]`
 * twisted every band above the first into a self-crossing polygon.
 */
export function stackedAreaPath(
  points: StackedAreaPoint[],
  band: number,
  xAt: (index: number) => number,
  yAt: (value: number) => number,
): string {
  if (points.length === 0) return ''
  const topPoints: Point[] = points.map((p, i) => ({
    x: xAt(i),
    y: yAt(p.cumulative[band] || 0),
  }))
  const bottomPoints: Point[] = points.map((_, i) => {
    const idx = points.length - 1 - i
    const lower = band === 0 ? 0 : points[idx].cumulative[band - 1] || 0
    return { x: xAt(idx), y: yAt(lower) }
  })

  const topStart = topPoints[0]
  const topSegments = smoothSegments(topPoints)
  const bottomStart = bottomPoints[0]
  const bottomSegments = smoothSegments(bottomPoints)
  const top = `M ${fmt(topStart.x)},${fmt(topStart.y)}${topSegments ? ` ${topSegments}` : ''}`
  const bottom = `L ${fmt(bottomStart.x)},${fmt(bottomStart.y)}${bottomSegments ? ` ${bottomSegments}` : ''}`
  return `${top} ${bottom} Z`
}

export interface ChartBucketInput {
  label: string
  tokens: number
  cost: number
  byModel: Record<string, number>
}

export interface ChartSeries {
  family: string
  color: string
  total: number
}

/**
 * Ranks model families for the stacked chart, keeping at most `maxSeries`
 * named families and folding both any pre-aggregated `"other"` bucket from the
 * server and remaining tail families into a single `"other"` series.
 *
 * Separating `"other"` before slicing prevents duplicate `"other"` keys when
 * the server already includes `"other"` among the top totals (which otherwise
 * triggers Svelte's `each_key_duplicate` and stalls rendering).
 */
export function rankChartFamilies(
  buckets: ChartBucketInput[],
  viewMode: 'tokens' | 'costs',
  maxSeries: number,
  palette: readonly string[],
  otherColor: string,
): ChartSeries[] {
  const totals = new Map<string, number>()
  for (const b of buckets) {
    if (viewMode === 'costs') {
      const bTokens = b.tokens || 0
      const bCost = b.cost || 0
      for (const [family, tokens] of Object.entries(b.byModel || {})) {
        const famCost = bTokens > 0 ? ((tokens || 0) / bTokens) * bCost : 0
        totals.set(family, (totals.get(family) || 0) + famCost)
      }
    } else {
      for (const [family, tokens] of Object.entries(b.byModel || {})) {
        totals.set(family, (totals.get(family) || 0) + (tokens || 0))
      }
    }
  }
  const existingOther = totals.get('other') || 0
  totals.delete('other')

  const ranked = [...totals.entries()].sort((a, b) => b[1] - a[1])
  const kept = ranked.slice(0, maxSeries)
  const tail = ranked.slice(maxSeries)
  const series: ChartSeries[] = kept.map(([family, total], i) => ({
    family,
    total,
    color: palette[i % palette.length],
  }))
  const otherTotal = existingOther + tail.reduce((sum, [, t]) => sum + t, 0)
  if (otherTotal > 0) {
    series.push({
      family: 'other',
      total: otherTotal,
      color: otherColor,
    })
  }
  return series
}
