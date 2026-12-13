import { describe, expect, it } from 'bun:test'
import { cacheRateLabel, cacheRateReported } from './cacheRate'

describe('cacheRateLabel', () => {
  it('reads "not reported" when the upstream sent no cache fields', () => {
    const row = { cachedRequests: 0, cachedTokens: 0, cacheCreationTokens: 0, rate: 0 }
    expect(cacheRateReported(row)).toBe(false)
    expect(cacheRateLabel(row)).toBe('not reported')
  })

  it('prints the rate once any cache activity was reported', () => {
    expect(cacheRateLabel({ cachedRequests: 3, cachedTokens: 900, cacheCreationTokens: 0, rate: 37.5 })).toBe('37.5%')
    // Writes but no reads yet: a real 0%, the cache is being built.
    expect(cacheRateLabel({ cachedRequests: 0, cachedTokens: 0, cacheCreationTokens: 4000, rate: 0 })).toBe('0.0%')
  })
})
