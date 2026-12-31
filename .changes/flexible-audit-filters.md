### Flexible Audit & Access Log Filtering

- **Backend (`internal/db/audit.go`, `internal/handlers/dashboard/audit.go`)**:
  - Extended `AuditFilter` and `GET /api/audit` + `GET /api/audit/export` with combinable parameterized filters: comma-separated `action` (exact, `prefix.*`, or `prefix*`), `exclude_action` (e.g. `ip.blocked`), `ip`/`client_ip` (exact or subnet prefix ending in `.`, `:`, or `*`), `method` (allowlisted HTTP verbs), `status` (exact `100–599` or class `1xx–5xx`), `route` substring, and optional `period` shorthand (`24h`/`7d`/`30d`/`all`).
  - Expanded free-text `q` search to match `user_agent` and `request_id` alongside `action`, `target`, `actor`, `http_route`, and `client_ip`, keeping `LIKE`/`ILIKE` wildcard escaping (`ESCAPE '\'`) for SQLite and PostgreSQL.
- **Dashboard UI (`web/src/components/security/SecurityAudit.svelte`)**:
  - Added quick-filter presets (`All`, `Threats & Denied`, `Auth & Login`, `Blocked & Auto-Ban`, `DB & Sensitive`), a `Hide blocked IP noise` toggle, combinable IP/category/result/status/method/period controls, click-to-filter IP on all summary and log rows, per-row `METHOD route · status` badges, and a filtered `Export JSONL` link.
  - Added readable labels for `blocked-ips.create`, `blocked-ips.delete`, `vault.status`, and `audit.export`.
- **Bug fix (`internal/handlers/dashboard/audit.go`)**: fixed `HandleAuditAccessSummary` (and the new `period` filter) passing `db.SpamPeriodWindow`'s microsecond result to `time.Unix` instead of `time.UnixMicro`, which overflowed `int64` on `UnixMicro()` and caused `24h`/`7d`/`30d` windows to return all historical rows.
