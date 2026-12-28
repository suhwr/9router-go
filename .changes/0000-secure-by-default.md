### Security

- **A copied data directory or backup no longer gives the secrets away.** Settings secrets, proxy passwords, authenticator data, uploads, request and response bodies, cached answers and database backups are encrypted with the master key. Existing data and backups are encrypted on the first start. Keep `ROUTER_MASTER_KEY` outside the data directory: a wrong or missing key stops the start instead of creating a new one.
- **A stolen session cookie is not enough to take over the gateway.** Exports, new keys and accounts, changed destinations, sign-in settings, tunnels, installs and updates ask for the password again, once every 10 minutes. The dashboard shows one dialog and repeats the request.
- **SSO admits only listed people.** An empty `Allowed users` list means nobody. The gateway's own authenticator code also applies to SSO logins.
- **Careless values stay safe.** Passwords need 12 characters, guessable `JWT_SECRET` and `INITIAL_PASSWORD` values are ignored, built-in shared secrets are gone, cookies are `Secure` except on localhost, and `TRUST_PROXY=true` trusts loopback only.
- **Updates come from this repository and must be signed to install unattended.** See `scripts/sign-release.sh`. cloudflared downloads are pinned to a known checksum.
- **Child processes no longer inherit the gateway's secrets,** files and folders are created for the owner only, cloud metadata addresses are refused even with private networking on, an unreadable block list no longer lets everyone in, and visitors no longer learn the version or tunnel address.
- **Saving settings no longer turns the login requirement off.** On an install where nobody had touched that switch, the settings page showed it as off and stored that with any other change. Turning it off now also asks for the password.
- **One gateway key can store at most 1 GiB of uploaded files.**

### Changed

- Everyone has to sign in again after a password change or reset, and the old CLI token stops working with it.
- Docker Compose builds from the checkout and requires `ROUTER_MASTER_KEY`.
- New commands: `reset-password`, `disable-totp`, `open-backup`, `export-keys`. See `docs/SECURITY_HARDENING.md`.
