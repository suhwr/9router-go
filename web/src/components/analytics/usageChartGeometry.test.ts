import { describe, expect, it } from 'bun:test'
import { stackedAreaPath } from './usageChartGeometry'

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
