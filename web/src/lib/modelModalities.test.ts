import { describe, expect, it } from 'bun:test'
import { getModelModalities } from './modelModalities'
import { effectiveModelKind, inferModelKind, modelMatchesMediaKind } from './modelKindInference'

describe('getModelModalities', () => {
  it('resolves Gemini multimodal inputs and text output', () => {
    const m = getModelModalities('gemini-2.5-pro')
    expect(m.input.text).toBe(true)
    expect(m.input.doc).toBe(true)
    expect(m.input.image).toBe(true)
    expect(m.input.video).toBe(true)
    expect(m.input.audio).toBe(true)
    expect(m.output.text).toBe(true)
    expect(m.output.image).toBe(false)
  })

  it('resolves image, video, tts, stt, and embedding output modalities', () => {
    const img = getModelModalities('seedream-5.0-pro')
    expect(img.kind).toBe('image')
    expect(img.input.text).toBe(true)
    expect(img.output.image).toBe(true)
    expect(img.output.text).toBe(false)

    const vid = getModelModalities('wan3.0-video')
    expect(vid.kind).toBe('video')
    expect(vid.input.text).toBe(true)
    expect(vid.output.video).toBe(true)

    const tts = getModelModalities('wz/kokoro-tts')
    expect(tts.kind).toBe('tts')
    expect(tts.input.text).toBe(true)
    expect(tts.output.audio).toBe(true)

    const stt = getModelModalities('whisper-large-v3')
    expect(stt.kind).toBe('stt')
    expect(stt.input.audio).toBe(true)
    expect(stt.input.text).toBe(false)
    expect(stt.output.text).toBe(true)

    const emb = getModelModalities('text-embedding-3-large')
    expect(emb.kind).toBe('embedding')
    expect(emb.input.text).toBe(true)
    expect(emb.output.embedding).toBe(true)
  })

  it('honors explicit server and custom output modality flags on compatible models', () => {
    const custom = { id: 'custom-multimodal', type: 'llm', caps: { vision: true, imageOutput: true } }
    expect(modelMatchesMediaKind(custom, 'image')).toBe(true)
    const m = getModelModalities('custom-multimodal', custom)
    expect(m.input.image).toBe(true)
    expect(m.output.image).toBe(true)
    expect(m.output.text).toBe(true)
  })

  it('keeps kling-image in image and kling video in video', () => {
    expect(inferModelKind('kling-image-4.0')).toBe('image')
    expect(inferModelKind('kling-v2')).toBe('video')
    expect(effectiveModelKind({ id: 'midjourney', type: 'llm' })).toBe('image')
    expect(effectiveModelKind({ id: 'grok-imagine-video-1.5', type: 'llm' })).toBe('video')
    expect(effectiveModelKind({ id: 'wz/elevenlabs-turbo-tts', type: 'llm' })).toBe('tts')
  })

  it('memoizes plain and simple-caps modality lookups without leaking overrides', () => {
    const plain1 = getModelModalities('openai/gpt-4o')
    const plain2 = getModelModalities('openai/gpt-4o')
    expect(plain1).toBe(plain2)

    const forcedNoVision = getModelModalities('openai/gpt-4o', undefined, { vision: false, reasoning: true })
    expect(forcedNoVision.input.image).toBe(false)
    expect(forcedNoVision.reasoning).toBe(true)
    expect(getModelModalities('openai/gpt-4o').input.image).toBe(true)
  })
})
