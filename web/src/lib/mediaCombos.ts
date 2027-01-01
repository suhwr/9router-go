import type { Combo } from '../api/client'
import { getComboModels } from '../components/combos/types'

/** Media combo kinds shown on the dedicated Media Combos page. */
export const MEDIA_COMBO_KINDS = ['stt', 'tts', 'image', 'embedding', 'moderation', 'video', 'systemone'] as const
export type MediaComboKind = (typeof MEDIA_COMBO_KINDS)[number]

export interface MediaComboKindMeta {
  kind: MediaComboKind
  label: string
  singular: string
  description: string
  icon: string
}

export const MEDIA_COMBO_KIND_META: Record<MediaComboKind, MediaComboKindMeta> = {
  stt: {
    kind: 'stt',
    label: 'Speech to Text',
    singular: 'STT',
    description: 'Ordered transcription and speech-recognition fallback chains.',
    icon: 'mic',
  },
  tts: {
    kind: 'tts',
    label: 'Text to Speech',
    singular: 'TTS',
    description: 'Ordered voice synthesis and audio-generation fallback chains.',
    icon: 'record_voice_over',
  },
  image: {
    kind: 'image',
    label: 'Text to Image',
    singular: 'Image',
    description: 'Ordered image-generation fallback chains.',
    icon: 'brush',
  },
  moderation: {
    kind: 'moderation',
    label: 'Moderation',
    singular: 'Moderation',
    description: 'Ordered content-moderation fallback chains.',
    icon: 'shield',
  },
  embedding: {
    kind: 'embedding',
    label: 'Embedding',
    singular: 'Embedding',
    description: 'Ordered embedding fallback chains.',
    icon: 'data_array',
  },
  video: {
    kind: 'video',
    label: 'Video',
    singular: 'Video',
    description: 'Ordered video-generation fallback chains.',
    icon: 'movie',
  },
  systemone: {
    kind: 'systemone',
    label: 'System One',
    singular: 'System One',
    description: 'Ordered structured state evaluation fallback chains.',
    icon: 'psychology',
  },
}

export function normalizeMediaComboKind(kind: string | null | undefined): MediaComboKind | null {
  const normalized = (kind || '').trim().toLowerCase()
  return (MEDIA_COMBO_KINDS as readonly string[]).includes(normalized)
    ? (normalized as MediaComboKind)
    : null
}

export function mediaComboKind(combo: Combo): MediaComboKind | null {
  return normalizeMediaComboKind(combo.kind)
}

export function isMediaCombo(combo: Combo): boolean {
  return mediaComboKind(combo) !== null
}

export interface MediaComboEntry {
  combo: Combo
  kind: MediaComboKind
  models: string[]
}

export function mediaComboEntries(combos: Combo[]): MediaComboEntry[] {
  const out: MediaComboEntry[] = []
  for (const combo of combos) {
    const kind = mediaComboKind(combo)
    if (!kind) continue
    out.push({ combo, kind, models: getComboModels(combo) })
  }
  return out
}

export function matchesMediaCombo(entry: MediaComboEntry, query: string): boolean {
  const q = query.trim().toLowerCase()
  if (!q) return true
  const meta = MEDIA_COMBO_KIND_META[entry.kind]
  return (
    entry.combo.name.toLowerCase().includes(q) ||
    meta.label.toLowerCase().includes(q) ||
    meta.singular.toLowerCase().includes(q) ||
    entry.models.some((model) => model.toLowerCase().includes(q))
  )
}
