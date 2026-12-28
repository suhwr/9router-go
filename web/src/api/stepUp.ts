// Sensitive changes need a recent password check. The gateway refuses them with
// 403 `step_up_required`; this module asks the user once and repeats the
// request, so no caller has to know which routes are sensitive.

export interface Confirmation {
  /** How this gateway signs people in: with its password or through SSO. */
  method: 'password' | 'sso'
  totpRequired: boolean
}

type Asker = (what: Confirmation) => Promise<boolean>

let asker: Asker | null = null
let pending: Promise<boolean> | null = null

/** Registers the dialog that asks. It resolves true once the password was accepted. */
export function onConfirmationNeeded(next: Asker): () => void {
  asker = next
  return () => {
    if (asker === next) asker = null
  }
}

async function confirmationFrom(res: Response): Promise<Confirmation | null> {
  if (res.status !== 403) return null
  const body = await res
    .clone()
    .json()
    .catch(() => null)
  if (body?.code !== 'step_up_required') return null
  return { method: body.method === 'sso' ? 'sso' : 'password', totpRequired: body.totpRequired === true }
}

/** fetch() that asks for the password when the gateway wants it, then retries once. */
export async function fetchConfirmed(path: string, init?: RequestInit): Promise<Response> {
  const res = await fetch(path, init)
  const what = await confirmationFrom(res)
  if (!what || !asker) return res
  pending ??= asker(what).finally(() => {
    pending = null
  })
  return (await pending) ? fetch(path, init) : res
}
