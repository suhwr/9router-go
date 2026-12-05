<script module lang="ts">
  import { subscribeProviderNodeIcons } from '../connections/types'

  let sharedRegistryRev = $state(0)
  let sharedFailedRev = $state(0)
  const sharedFailedUrls = new Set<string>()
  let subscribed = false

  function ensureRegistrySubscription() {
    if (subscribed) return
    subscribed = true
    subscribeProviderNodeIcons(() => {
      sharedRegistryRev += 1
    })
  }

  function markUrlFailed(url: string) {
    if (!url || sharedFailedUrls.has(url)) return
    if (sharedFailedUrls.size > 512) {
      sharedFailedUrls.clear()
    }
    sharedFailedUrls.add(url)
    sharedFailedRev += 1
  }
</script>

<script lang="ts">
  // Provider artwork, with a fallback that never costs a request.
  //
  // Shared module-level reactive state keeps mounting hundreds of icons across
  // model pickers and tables nearly zero-cost: one subscription for the whole
  // app instead of an $effect + reactive Map per instance.

  import {
    getDefaultIconPath,
    getIconPath,
    getProviderGlyph,
  } from '../connections/types'

  interface Props {
    /** Provider id or alias; falls back to the glyph when absent. */
    id?: string | null
    /** apiType picks between the OpenAI chat and Responses glyphs. */
    apiType?: string
    /** Optional resolved or custom icon URL override. */
    iconUrl?: string | null
    /** Alt text; the provider's display name when omitted. */
    alt?: string
    class?: string
    /** Inline style forwarded to the image, for per-surface sizing. */
    style?: string
  }

  let { id, apiType, iconUrl = null, alt, class: klass = '', style }: Props = $props()

  ensureRegistrySubscription()

  const primarySrc = $derived(
    sharedRegistryRev >= 0 ? getIconPath(id, apiType, iconUrl) : getDefaultIconPath(id, apiType)
  )
  const defaultSrc = $derived(getDefaultIconPath(id, apiType))
  const glyph = $derived(getProviderGlyph(id))
  const label = $derived(alt ?? glyph.name)

  const src = $derived.by(() => {
    void sharedFailedRev
    return sharedFailedUrls.has(primarySrc) && defaultSrc !== primarySrc ? defaultSrc : primarySrc
  })
  const showImage = $derived.by(() => {
    void sharedFailedRev
    return !sharedFailedUrls.has(src)
  })

  function handleError() {
    markUrlFailed(src)
  }
</script>

{#if showImage}
  <img
    {src}
    alt={label}
    class={klass}
    {style}
    loading="lazy"
    decoding="async"
    onerror={handleError}
  />
{:else}
  <span
    class={klass}
    style={style}
    role="img"
    aria-label={label}
    title={label}
  >{glyph.initials}</span>
{/if}
