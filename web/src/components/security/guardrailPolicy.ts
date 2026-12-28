export const SCOPES = [
  { id: 'global', label: 'Every request' },
  { id: 'provider', label: 'Provider' },
  { id: 'model', label: 'Model' },
  { id: 'chain', label: 'Combo' },
  { id: 'apikey', label: 'API key' },
] as const

export const DETECTORS = [
  { id: 'pii', label: 'PII', hint: 'Email, IP address, NIK, card number, IBAN' },
  { id: 'secrets', label: 'Secrets', hint: 'API keys, bearer tokens, credentials' },
  { id: 'injection', label: 'Prompt injection', hint: 'Attempts to override the instructions' },
  { id: 'custom', label: 'Custom pattern', hint: 'Your own regular expressions' },
] as const

export const ACTIONS = [
  { id: 'log_only', label: 'Record', done: 'Recorded', tone: 'neutral', hint: 'Lets the request through and lists the match below.' },
  { id: 'warn', label: 'Warn', done: 'Warned', tone: 'info', hint: 'Lets the request through and marks the match as a warning.' },
  { id: 'mask', label: 'Mask', done: 'Masked', tone: 'warning', hint: 'Replaces the match, so the provider never sees it.' },
  { id: 'block', label: 'Block', done: 'Blocked', tone: 'danger', hint: 'Refuses the request with an error.' },
  { id: 'allow', label: 'Exempt', done: 'Allowed', tone: 'success', hint: 'Does nothing. Use it as an exception to a broader policy.' },
] as const

export interface CustomPattern {
  name: string
  regex: string
  replacement?: string
}

export interface PolicyConfig {
  detectors: string[]
  action: string
  customPatterns: CustomPattern[]
}

export function parsePolicyConfig(raw: string): PolicyConfig {
  try {
    const cfg = JSON.parse(raw)
    return {
      detectors: Array.isArray(cfg.detectors) ? cfg.detectors.map(String) : [],
      action: typeof cfg.action === 'string' ? cfg.action : 'log_only',
      customPatterns: Array.isArray(cfg.customPatterns) ? cfg.customPatterns : [],
    }
  } catch {
    return { detectors: [], action: 'log_only', customPatterns: [] }
  }
}

export function detectorLabel(id: string): string {
  return DETECTORS.find((detector) => detector.id === id)?.label ?? id
}
