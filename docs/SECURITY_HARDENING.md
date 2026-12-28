# Security defaults and recovery

The gateway starts in its strictest mode. Nothing has to be configured for that,
and careless values (a short password, a guessable `JWT_SECRET`, a missing key)
are refused or replaced instead of used.

## What a copied file is worth

Provider credentials, secret settings, proxy passwords, authenticator data,
uploaded files, stored request and response bodies, cached answers, and database
backups are encrypted with the master key (AES-256-GCM). Without that key a copy of the
data directory or of a backup does not reveal them.

| Where the key lives | What a copied data directory gives away |
|---|---|
| `ROUTER_MASTER_KEY`, kept outside the data directory | the encrypted parts stay unreadable |
| `DATA_DIR/master.key` (generated when nothing is set) | everything, because the key is next to the data |

Set `ROUTER_MASTER_KEY` on a server: `openssl rand -base64 32`, stored in the
service manager or a secret store. Keep a copy elsewhere. Without it the
encrypted data cannot be recovered by anybody.

Limits worth knowing:

- The gateway has to use its keys, so root on the machine, or a program running
  as the same user, can read them from the running process.
- Not encrypted: usage counts, account names, prompt templates, evaluation
  cases, guardrail findings, and the configuration files other programs read
  (CLI tools, agy, opencode, the MITM certificate key). They are readable by the
  service user only.

## What the web interface gives away

No request returns a stored provider key, gateway key, or proxy password,
whatever it signs in with. A gateway key is shown once, when it is created or
regenerated. A sign-in found on the gateway machine (its browser, Kiro, Command
Code) reaches the form encrypted. Share links carry no keys.

A downloaded backup is encrypted as a whole. It restores on this gateway, or on
another one started with the same `ROUTER_MASTER_KEY`, and shows nothing else.

## What a stolen session or password can change

**A session cookie alone** can read pages and run tests. Every other change asks
for the password (and the authenticator code, if enabled) once every 10 minutes.
A route added later asks too, unless it is listed as harmless in
`internal/handlers/dashboard/stepup.go`. Scripts send the `x-9r-password` and
`x-9r-totp` headers.

**The password** is not enough for a change that hands over the gateway or its
keys: sending stored keys to another address or through a relay, changing who
may sign in, publishing a tunnel, turning protection off, or restoring a backup
this gateway did not make. Those also need `9router-go allow-web-changes` on the
server, which permits them for 15 minutes. Requests from the machine itself are
exempt only when they carry its CLI token or when no password is set.

**Nobody** can change the master key from the web. Use `9router-go rotate-key`.

**Programs:** no request can make the gateway start one. Features built on a
program (tunnels, headroom, agy, opencode, video frames, reading a browser
sign-in, updating from the dashboard) stay off until the service names what they
run, for example:

```ini
[Service]
Environment=ALLOW_PROGRAMS=cloudflared,ffmpeg,ffprobe
```

`Security > Audit log` lists sign-ins, backups, changes and refused attempts.

Somebody who has both the password and the authenticator code can still use the
gateway, add accounts and combos of their own, delete things, and change the
password. `reset-password` ends their session.

## Single sign-on

SSO admits nobody until `Settings > Single Sign-On > Allowed users` lists them:
an address, a domain (`@example.com`), or a provider account id (`sub:...`).
Everyone listed administers the gateway.

## Commands for the machine's owner

Run these on the machine itself, as the user that runs the gateway.

| Command | Use |
|---|---|
| `9router-go reset-password` | prints a new password (or reads yours with `--stdin`) and ends every session |
| `9router-go disable-totp` | lost authenticator, or damaged authenticator data |
| `9router-go allow-web-changes` | permit the changes above for 15 minutes (`--minutes`, at most 60; `--stop` ends it) |
| `9router-go rotate-key --env-file <file>` | replace the master key. Stop the gateway first and name the file that sets `ROUTER_MASTER_KEY`; without one the key in the data directory is replaced |
| `9router-go open-backup <file> <output>` | decrypt a backup with the master key |
| `9router-go export-keys <provider>` | print the stored credentials of one provider |

## Updates

Unattended updates need signed releases. `scripts/sign-release.sh` explains how
to create the key pair: the private half becomes the `RELEASE_SIGNING_KEY`
secret of the repository, the public half the `RELEASE_PUBLIC_KEY` variable.
Until then only a manual `9router-go update` installs anything, checked against
the published checksums.
