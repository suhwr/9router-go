---
section: Security
---
Add automatic temporary IP banning (`internal/middleware/autoban.go`) for repeat unauthenticated attackers:

- Immediately auto-bans any non-loopback client IP (normalized to `/64` for IPv6) for 1 hour (escalating to 6 hours on repeat strikes within 24 hours) when it hits a login brute-force lockout (`429`) or sends 8 unauthorized `401` requests to `/api/*` or `/admin/*` within 5 minutes.
- Enforced inside `EnforceBlockedIP` (with loopback and authenticated operator self-ban recovery preserved), logged as `ip.auto_banned` in `audit_log`, surfaced in `GET /api/audit/access-summary` and the **Audit log** tab, and liftable in one click via `DELETE /api/blocked-ips`.
