### Security

- **No request returns a stored key.** `GET /api/providers/{id}/export-keys` always answers 403, the key list never carries a secret, and share links no longer include keys. Read provider keys on the gateway machine with `9router-go export-keys <provider>`.
- **Downloaded backups are encrypted as a whole** and only good for restoring with the same master key. `9router-go open-backup` reads one on the gateway machine. Older readable backups can still be imported.
- **Sign-ins found on the gateway machine** (its browser, the Kiro cache, the Command Code file) reach the form encrypted, and the Pi settings route no longer relays the keys in `models.json`, nor the Hermes route the one in `config.yaml`.

### Fixed

- **Regenerating a key shows the new secret.** It was discarded, which left the key unusable.
- **The settings page has its tabs back,** along with the login background, favicon, accent color, login card and footer settings that an upstream merge had dropped.
- **The configured name and logo are drawn from the first frame** instead of replacing `9router-go` after loading.

### Changed

- CLI tool cards say where to put a saved key instead of claiming that no key exists.
- The sidebar shows the commit next to the version, and keeps showing both when the project name is hidden.
