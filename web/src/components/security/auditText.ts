/** Plain names for the actions an owner most wants to recognise. */
const ACTIONS: Record<string, string> = {
  'auth.login': 'Sign in',
  'auth.logout': 'Sign out',
  'auth.denied': 'Unauthorized request',
  'ip.blocked': 'Blocked IP attempt',
  'ip.auto_banned': 'IP auto-banned',
  'auth.step-up': 'Password confirmed',
  'auth.totp': 'Two-factor settings',
  'keys.read': 'Viewed gateway keys',
  'connections.read': 'Viewed accounts',
  'providers.read': 'Viewed accounts',
  'settings.read': 'Viewed settings',
  'settings.database.read': 'Backup downloaded',
  'settings.database': 'Backup restored',
  'settings.update': 'Settings changed',
  'providers.create': 'Account added',
  'connections.create': 'Account added',
  'providers.update': 'Account changed',
  'connections.update': 'Account changed',
  'providers.delete': 'Account deleted',
  'connections.delete': 'Account deleted',
  'provider-nodes.create': 'Provider added',
  'provider-nodes.update': 'Provider changed',
  'provider-nodes.delete': 'Provider deleted',
  'proxy-pools.create': 'Proxy added',
  'proxy-pools.update': 'Proxy changed',
  'proxy-pools.delete': 'Proxy deleted',
  'keys.create': 'Gateway key created',
  'keys.rotate': 'Gateway key regenerated',
  'keys.update': 'Gateway key changed',
  'keys.delete': 'Gateway key deleted',
  'providers.export-keys.read': 'Provider keys exported',
  'combos.create': 'Combo created',
  'combos.update': 'Combo changed',
  'combos.delete': 'Combo deleted',
  'combos.test-models': 'Combo tested',
  'models.test': 'Model tested',
  'guardrails.policies': 'Guardrail policy created',
  'guardrails.policies.update': 'Guardrail policy changed',
  'guardrails.policies.delete': 'Guardrail policy deleted',
  'blocked-ips.create': 'IP blocked',
  'blocked-ips.delete': 'IP unblocked',
  'vault.status': 'Viewed vault status',
  'audit.export': 'Audit log exported',
  'system.restart': 'Gateway restarted',
}

export function actionName(action: string): string {
  return ACTIONS[action] ?? action
}

const BROWSERS: [RegExp, string][] = [
  [/Edg\//, 'Edge'],
  [/OPR\//, 'Opera'],
  [/Firefox\//, 'Firefox'],
  [/Chrome\//, 'Chrome'],
  [/Safari\//, 'Safari'],
]
const SYSTEMS: [RegExp, string][] = [
  [/Android/, 'Android'],
  [/iPhone|iPad/, 'iOS'],
  [/Windows/, 'Windows'],
  [/Mac OS X/, 'macOS'],
  [/Linux/, 'Linux'],
]

/** "Chrome on Android", or the program's own name, such as "curl/8.24.0". */
export function deviceName(userAgent: string): string {
  const find = (list: [RegExp, string][]) => list.find(([pattern]) => pattern.test(userAgent))?.[1]
  const browser = find(BROWSERS)
  const system = find(SYSTEMS)
  if (browser) return system ? `${browser} on ${system}` : browser
  return userAgent.split(' ')[0] || 'Unknown program'
}
