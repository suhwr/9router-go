import { describe, expect, it } from 'bun:test'
import { readableTopologyText } from './topologyColor'

describe('readableTopologyText', () => {
  it('keeps a dark provider color from disappearing as active node text', () => {
    // NanoGPT's catalog color is near-black; it used to paint the active label
    // on the dark topology card and the name vanished while a request ran.
    expect(readableTopologyText('#111827')).toBe('#f1f5f9')
  })
  it('keeps bright provider colors unchanged', () => {
    expect(readableTopologyText('#f59e0b')).toBe('#f59e0b')
    expect(readableTopologyText('#3b82f6')).toBe('#3b82f6')
  })
  it('falls back to light text when the color is missing or malformed', () => {
    expect(readableTopologyText(undefined)).toBe('#f1f5f9')
    expect(readableTopologyText('not-a-color')).toBe('#f1f5f9')
  })
})
