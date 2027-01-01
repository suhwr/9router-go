import { describe, expect, it } from 'bun:test'
import type { Combo } from '../api/client'
import {
  MEDIA_COMBO_KINDS,
  isMediaCombo,
  matchesMediaCombo,
  mediaComboEntries,
  normalizeMediaComboKind,
} from './mediaCombos'

const combo = (id: string, name: string, kind: string | null, models: string[] = []): Combo => ({
  id,
  name,
  kind,
  models: JSON.stringify(models),
  strategy: 'fallback',
  createdAt: '',
  updatedAt: '',
})

describe('media combos', () => {
  it('recognizes only media kinds', () => {
    for (const kind of MEDIA_COMBO_KINDS) {
      expect(isMediaCombo(combo(kind, kind, kind))).toBe(true)
    }
    for (const kind of ['llm', 'auto-llm', 'webSearch', 'webFetch', '', null]) {
      expect(isMediaCombo(combo('x', 'x', kind))).toBe(false)
    }
    expect(normalizeMediaComboKind(' STT ')).toBe('stt')
    expect(normalizeMediaComboKind('unknown')).toBeNull()
  })

  it('builds ordered entries with parsed models', () => {
    const entries = mediaComboEntries([
      combo('c1', 'shrn-transcribe', 'stt', [
        'requesty/deepinfra/openai/whisper-large-v3',
        'requesty/scaleway/whisper-large-v3',
      ]),
      combo('c2', 'shrn-gpt', 'llm', ['openai/gpt-5']),
      combo('c3', 'search-combo', 'webSearch', []),
    ])
    expect(entries.length).toBe(1)
    expect(entries[0].kind).toBe('stt')
    expect(entries[0].models).toEqual([
      'requesty/deepinfra/openai/whisper-large-v3',
      'requesty/scaleway/whisper-large-v3',
    ])
  })

  it('searches safely by name, kind label, and model id', () => {
    const [entry] = mediaComboEntries([combo('c1', 'shrn-whisper', 'stt', ['requesty/deepinfra/openai/whisper-large-v3-turbo'])])
    expect(matchesMediaCombo(entry, '')).toBe(true)
    expect(matchesMediaCombo(entry, 'whisper')).toBe(true)
    expect(matchesMediaCombo(entry, 'speech to text')).toBe(true)
    expect(matchesMediaCombo(entry, 'deepinfra')).toBe(true)
    expect(matchesMediaCombo(entry, 'not-present')).toBe(false)
  })
})
