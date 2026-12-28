export type SecurityTab = 'sign-in' | 'traffic' | 'guardrails' | 'audit' | 'vault'

export const SECURITY_TABS: { id: SecurityTab; label: string; icon: string }[] = [
  { id: 'sign-in', label: 'Sign-in', icon: 'key' },
  { id: 'traffic', label: 'Traffic & Blocking', icon: 'lan' },
  { id: 'guardrails', label: 'Guardrails', icon: 'shield' },
  { id: 'audit', label: 'Audit log', icon: 'history' },
  { id: 'vault', label: 'Encryption', icon: 'lock' },
]

/** The tab named by the address (`/dashboard/security#traffic`), else the first. */
export function securityTabFromHash(hash: string): SecurityTab {
  return SECURITY_TABS.find((tab) => `#${tab.id}` === hash)?.id ?? 'sign-in'
}

export function errorText(err: unknown): string {
  return err instanceof Error ? err.message : String(err)
}

export function formatWhen(iso: string): string {
  const date = new Date(iso)
  if (!iso || Number.isNaN(date.getTime())) return iso
  return date.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit' })
}

/** Requests from programs on the gateway's own machine. They cannot be blocked. */
export function isThisServer(ip: string): boolean {
  return ip === '::1' || ip.startsWith('127.')
}
