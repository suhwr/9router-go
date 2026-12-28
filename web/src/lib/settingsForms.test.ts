import { describe, expect, it } from 'bun:test'

import { brandPayload, readBrandForm } from './brandForm'
import { settingsTabFromHash } from './settingsTabs'
import { versionLabel } from './versionLabel'

describe('settings page helpers', () => {
  it('opens the tab in the address, and the first tab for anything else', () => {
    expect(settingsTabFromHash('#security')).toBe('security')
    expect(settingsTabFromHash('#nope')).toBe('rebranding')
    expect(settingsTabFromHash('')).toBe('rebranding')
  })

  it('keeps the stored branding and ignores values of the wrong type', () => {
    const form = readBrandForm({ loginBgUrl: '/uploads/login-bg.jpg', loginBgBlur: true, appName: 7 } as never)
    expect(form).toMatchObject({ loginBgUrl: '/uploads/login-bg.jpg', loginBgBlur: true, appName: '', loginCardStyle: 'glass' })
    expect(brandPayload({ ...form, appName: ' Mine ' }).appName).toBe('Mine')
  })

  it('shows the commit next to the version, and nothing before the answer', () => {
    expect(versionLabel({ currentVersion: '1.9.21', commit: '4a75695c' })).toBe('v1.9.21 · 4a75695c')
    expect(versionLabel({ currentVersion: '1.9.21' })).toBe('v1.9.21')
    expect(versionLabel({ currentVersion: '' })).toBe('')
  })
})
