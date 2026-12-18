/**
 * Provider colors are tuned for borders and glows, and several are near-black
 * (NanoGPT's #111827). Used as text on the topology's dark canvas they vanish,
 * so the active label keeps its provider color only when it is bright enough
 * to read; dark colors fall back to the card's light text color.
 */
export function readableTopologyText(color?: string | null): string {
  const hex = (color || '').trim()
  const match = /^#([0-9a-f]{6})$/i.exec(hex)
  if (!match) return '#f1f5f9'
  const value = parseInt(match[1], 16)
  const r = (value >> 16) & 255
  const g = (value >> 8) & 255
  const b = value & 255
  const luminance = 0.2126 * r + 0.7152 * g + 0.0722 * b
  return luminance < 120 ? '#f1f5f9' : hex
}
