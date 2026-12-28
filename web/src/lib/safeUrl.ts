const HEX_COLOR_RE = /^#[0-9a-fA-F]{3,8}$/

/** Return raw only when it is an absolute https:// URL without credentials/control chars. */
export function safeHttpsUrl(raw: string | undefined | null): string | undefined {
  if (!raw) return undefined
  const trimmed = raw.trim()
  if (!trimmed || /[\r\n]/.test(trimmed)) return undefined
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol !== 'https:') return undefined
    return parsed.toString()
  } catch {
    return undefined
  }
}

/** Return raw only when it matches a strict CSS hex color token. */
export function safeHexColor(raw: string | undefined | null): string | undefined {
  if (!raw) return undefined
  const trimmed = raw.trim()
  return HEX_COLOR_RE.test(trimmed) ? trimmed : undefined
}
