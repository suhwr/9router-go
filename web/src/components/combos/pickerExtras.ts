import { parseCustomModelsResponse, parseDisabledModelsMap, type CustomModelEntry } from '../../lib/customModels'

export interface PickerExtrasSource {
  getModelAliases: () => Promise<{ aliases?: Record<string, string> } | null>
  getCustomModels: () => Promise<unknown>
  getDisabledModels: () => Promise<unknown>
  getModelDeprecations: () => Promise<{ deprecations?: Record<string, unknown> } | null>
}

export interface ResolvedPickerExtras {
  modelAliases: Record<string, string>
  customModels: CustomModelEntry[]
  disabledModels: Record<string, string[]>
  /** Models the gateway saw refuse with a 410, keyed "<provider>/<model>". */
  deprecations: Record<string, unknown>
}

export const EMPTY_PICKER_EXTRAS: ResolvedPickerExtras = {
  modelAliases: {},
  customModels: [],
  disabledModels: {},
  deprecations: {},
}

/**
 * Fetch the three model-metadata endpoints in one batch and hand back one
 * object, so the picker can publish it in a single state write.
 *
 * The modal used to chain three independent `.then()` callbacks, each writing
 * its own `$state`. Every settle re-ran `resolveModelPickerGroups` and
 * re-rendered the whole pill list — three full passes per open even when the
 * payload had not changed, which is most of the cost behind issue #61.
 *
 * Each endpoint catches on its own: one failing request must not discard the
 * two that succeeded.
 */
export async function loadPickerExtras(source: PickerExtrasSource): Promise<ResolvedPickerExtras> {
  const [aliasRes, customRes, disabledRes, deprecationRes] = await Promise.all([
    source.getModelAliases().catch(() => null),
    source.getCustomModels().catch(() => null),
    source.getDisabledModels().catch(() => null),
    source.getModelDeprecations().catch(() => null),
  ])

  return {
    modelAliases: aliasRes?.aliases || {},
    customModels: parseCustomModelsResponse(customRes),
    disabledModels: parseDisabledModelsMap(disabledRes),
    deprecations: deprecationRes?.deprecations || {},
  }
}
const EXTRAS_TTL_MS = 30_000
let extrasCache: ResolvedPickerExtras | null = null
let extrasCachedAt = 0
let extrasInflight: Promise<ResolvedPickerExtras> | null = null

export function peekPickerExtras(): ResolvedPickerExtras | null {
  return extrasCache
}

export function pickerExtrasFresh(): boolean {
  return Boolean(extrasCache) && Date.now() - extrasCachedAt < EXTRAS_TTL_MS
}

/** Warm the cache from the app shell so the first modal open renders complete. */
export function prefetchPickerExtras(source: PickerExtrasSource): void {
  if (pickerExtrasFresh() || extrasInflight) return
  void loadPickerExtrasCached(source).catch(() => {})
}

/** Shared, de-duplicated load used by both the prefetch and the modal. */
export function loadPickerExtrasCached(source: PickerExtrasSource): Promise<ResolvedPickerExtras> {
  if (pickerExtrasFresh() && extrasCache) return Promise.resolve(extrasCache)
  if (extrasInflight) return extrasInflight
  extrasInflight = loadPickerExtras(source)
    .then((extras) => {
      extrasCache = extras
      extrasCachedAt = Date.now()
      return extras
    })
    .finally(() => {
      extrasInflight = null
    })
  return extrasInflight
}
