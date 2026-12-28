export type SettingsTab = 'rebranding' | 'general' | 'routing' | 'security' | 'database'

export const SETTINGS_TABS: { id: SettingsTab; label: string; icon: string }[] = [
  { id: 'rebranding', label: 'Brand & Appearance', icon: 'palette' },
  { id: 'general', label: 'Display & Navigation', icon: 'tune' },
  { id: 'routing', label: 'Routing & Prompts', icon: 'alt_route' },
  { id: 'security', label: 'Security & Access', icon: 'shield' },
  { id: 'database', label: 'Storage & Database', icon: 'database' },
]

/** The tab named by the address (`/dashboard/profile#security`), else the first. */
export function settingsTabFromHash(hash: string): SettingsTab {
  return SETTINGS_TABS.find((tab) => `#${tab.id}` === hash)?.id ?? 'rebranding'
}

/** Opens the settings page on one tab. */
export function openSettings(navigate: (tab: 'settings') => void, tab: SettingsTab): void {
  navigate('settings')
  window.history.replaceState(window.history.state, '', `#${tab}`)
}
