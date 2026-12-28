import type { Settings } from '../api/client'
import type { BrandConfig } from './branding.svelte'

/** What the Brand & Appearance tab edits. Every field is stored as typed. */
export interface BrandForm extends Required<BrandConfig> {
  appDescription: string
  appTagline: string
  loginLogo: string
  trayAppName: string
  trayIcon: string
}

const EMPTY: BrandForm = {
  appName: '',
  appSubtitle: '',
  appLogoUrl: '',
  faviconUrl: '',
  accentColor: '',
  loginTitle: '',
  loginSubtitle: '',
  loginBgUrl: '',
  loginBgBlur: false,
  loginCardStyle: 'glass',
  loginHideDefaultPasswordHint: false,
  hideBrandFooter: false,
  footerText: '',
  appDescription: '',
  appTagline: '',
  loginLogo: '',
  trayAppName: '',
  trayIcon: '',
}

/** The stored branding over `current`. A value of the wrong type is ignored. */
export function readBrandForm(settings: Settings, current: BrandForm = EMPTY): BrandForm {
  const stored = settings as Record<string, unknown>
  const valid = Object.entries(EMPTY).filter(([key, empty]) => typeof stored[key] === typeof empty)
  return { ...current, ...Object.fromEntries(valid.map(([key]) => [key, stored[key]])) }
}

/** The form as it is saved: text without stray spaces. */
export function brandPayload(form: BrandForm): BrandForm {
  const trimmed = Object.entries(form).map(([key, value]) => [key, typeof value === 'string' ? value.trim() : value])
  return Object.fromEntries(trimmed) as BrandForm
}
