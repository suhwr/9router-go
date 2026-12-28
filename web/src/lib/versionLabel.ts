import type { SystemVersionInfo } from '../api/client'

/** `v1.9.21 · 4a75695c`: the release and the commit it was built from. */
export function versionLabel(info: Pick<SystemVersionInfo, 'currentVersion' | 'commit'>): string {
  if (!info.currentVersion) return ''
  return `v${info.currentVersion}${info.commit ? ` · ${info.commit}` : ''}`
}
