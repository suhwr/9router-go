Splits the dashboard SPA into per-route chunks, removes low-end mobile crash triggers, and keeps the 2FA login step alive across browser tab reloads.

## User-visible effect

- Opening `/login` or any dashboard tab now loads only its own JavaScript chunk instead of the full ~2 MB dashboard bundle, removes heavy `backdrop-blur` overlays on mobile and modals, pauses background notification polling in hidden tabs, eases the background connection poll cadence, and narrows the icon `MutationObserver` to avoid renderer crashes on low-end phones.
- After entering the right password on a gateway with 2FA enabled, the server stores the verified first step in a 5-minute `HttpOnly` cookie (`9router_login_pending`). Switching to an authenticator app on a low-end device that closes or reloads the browser tab now resumes directly on the 2FA code step without re-typing the password, and spaces copied inside 6-digit codes are accepted.
