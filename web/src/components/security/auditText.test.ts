import { describe, expect, test } from 'bun:test'

import { actionName, deviceName } from './auditText'

describe('audit log wording', () => {
  test('known actions get a plain name, others keep their code', () => {
    expect(actionName('settings.database.read')).toBe('Backup downloaded')
    expect(actionName('blocked-ips.create')).toBe('IP blocked')
    expect(actionName('blocked-ips.delete')).toBe('IP unblocked')
    expect(actionName('vault.status')).toBe('Viewed vault status')
    expect(actionName('audit.export')).toBe('Audit log exported')
    expect(actionName('oauth.device.start')).toBe('oauth.device.start')
  })

  test('a script is told apart from a browser', () => {
    expect(deviceName('curl/8.24.0')).toBe('curl/8.24.0')
    expect(deviceName('Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/143.0.0.0 Mobile Safari/537.36')).toBe('Chrome on Android')
    expect(deviceName('Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) Version/18.0 Mobile Safari/604.1')).toBe('Safari on iOS')
    expect(deviceName('')).toBe('Unknown program')
  })
})
