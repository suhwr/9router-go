/**
 * How a cache-analytics row's hit rate reads. A provider that never reports
 * cache fields in its usage looks exactly like one whose cache always misses:
 * zero cached requests, zero cached tokens, zero cache writes. Printing 0% for
 * it claims a miss the data cannot show, so such a row reads "not reported".
 */
export type CacheRateRow = { cachedRequests: number; cachedTokens: number; cacheCreationTokens: number; rate: number }

export const CACHE_NOT_REPORTED_HINT =
  'No cache fields in this upstream usage: either it has no prompt cache or it does not report one.'

export function cacheRateReported(row: CacheRateRow): boolean {
  return row.cachedRequests > 0 || row.cachedTokens > 0 || row.cacheCreationTokens > 0
}

export function cacheRateLabel(row: CacheRateRow): string {
  return cacheRateReported(row) ? `${row.rate.toFixed(1)}%` : 'not reported'
}
