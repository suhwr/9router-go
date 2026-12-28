// Changes need a recent password check, and a few also a permission given on the
// server. The gateway refuses with 403 `step_up_required` or
// `server_approval_required`; this module asks the user and repeats the request,
// so no caller has to know which routes are sensitive.

export interface Confirmation {
  /** What is missing: the password, a new SSO sign-in, or the command on the server. */
  method: 'password' | 'sso' | 'server'
  totpRequired: boolean
}

type Asker = (what: Confirmation) => Promise<boolean>

let asker: Asker | null = null
let pending: Promise<boolean> | null = null

/** Registers the dialog that asks. It resolves true when the request is worth repeating. */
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
  if (body?.code === 'server_approval_required') return { method: 'server', totpRequired: false }
  if (body?.code !== 'step_up_required') return null
  return { method: body.method === 'sso' ? 'sso' : 'password', totpRequired: body.totpRequired === true }
}

/** fetch() that asks for what the gateway wants, and retries for as long as the user does. */
export async function fetchConfirmed(path: string, init?: RequestInit): Promise<Response> {
  for (;;) {
    const res = await fetch(path, init)
    const what = await confirmationFrom(res)
    if (!what || !asker) return res
    pending ??= asker(what).finally(() => {
      pending = null
    })
    if (!(await pending)) return res
  }
}
