import { describe, expect, it } from 'bun:test'
import { rankChartFamilies, stackedAreaPath } from './usageChartGeometry'

const points = [
  { cumulative: [100, 150] },
  { cumulative: [50, 100] },
  { cumulative: [200, 250] },
]
const xAt = (i: number) => i * 10
const yAt = (v: number) => 300 - v

describe('stackedAreaPath', () => {
  it('draws the first band with smooth boundaries and closes on the baseline', () => {
    expect(stackedAreaPath(points, 0, xAt, yAt)).toBe(
      'M 0,200 C 3.33,216.67 6.67,250 10,250 C 13.33,250 16.67,150 20,100 L 20,300 C 16.67,300 13.33,300 10,300 C 6.67,300 3.33,300 0,300 Z',
    )
  })
  it('meets the first band boundary on the reversed bottom edge', () => {
    // Band 1 bottom at x=20 must be points[2].cumulative[0] (200), not
    // points[0].cumulative[0] (100), and it must share band 0's curve.
    expect(stackedAreaPath(points, 1, xAt, yAt)).toBe(
      'M 0,150 C 3.33,166.67 6.67,200 10,200 C 13.33,200 16.67,100 20,50 L 20,100 C 16.67,150 13.33,250 10,250 C 6.67,250 3.33,216.67 0,200 Z',
    )
  })
  it('returns an empty path for an empty chart', () => {
    expect(stackedAreaPath([], 0, xAt, yAt)).toBe('')
  })
})

describe('rankChartFamilies', () => {
  const palette = ['#1', '#2', '#3', '#4', '#5', '#6']
  const otherColor = '#other'

  it('folds pre-existing server "other" and tail families into one unique "other" series', () => {
    // Reproduces the live production payload where the server returns 7 named
    // families plus "other" and "other" outranks the 6th named family.
    const buckets = [
      {
        label: '00:00',
        tokens: 1000,
        cost: 1.0,
        byModel: {
          agnes: 400,
          deepseek: 200,
          solar: 120,
          other: 100,
          muse: 80,
          nemotron: 50,
          qwen: 30,
          whisper: 20,
        },
      },
    ]
    const series = rankChartFamilies(buckets, 'tokens', 6, palette, otherColor)
    const names = series.map((s) => s.family)
    expect(new Set(names).size).toBe(names.length)
    expect(names).toEqual(['agnes', 'deepseek', 'solar', 'muse', 'nemotron', 'qwen', 'other'])
    expect(series.find((s) => s.family === 'other')?.total).toBe(120) // 100 existing + 20 whisper
  })

  it('keeps unique keys in costs mode as well', () => {
    const buckets = [
      {
        label: '00:00',
        tokens: 100,
        cost: 10,
        byModel: { a: 30, b: 25, other: 20, c: 10, d: 8, e: 4, f: 2, g: 1 },
      },
    ]
    const series = rankChartFamilies(buckets, 'costs', 4, palette, otherColor)
    const names = series.map((s) => s.family)
    expect(names).toEqual(['a', 'b', 'c', 'd', 'other'])
    expect(series.find((s) => s.family === 'other')?.total).toBeCloseTo(2.7, 6) // (20+4+2+1)/100 * 10
  })
})
