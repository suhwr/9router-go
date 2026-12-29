---
section: Security
---
Add a lightweight non-LLM backend access & intrusion tracker alongside the tamper-evident audit log, and replace transparent notification toasts with opaque high-contrast cards:

- Track all non-LLM, non-static backend requests (`401`/`403` auth denials, `404` probing scans, blocked-IP hits, and dashboard endpoints) in a strictly bounded in-memory ring/map (`internal/middleware/access_tracker.go`) so Traffic & Blocking stays focused on LLM API usage while no other backend endpoint goes untracked.
- Close audit-log blind spots with anti-flood throttling: emit throttled `auth.denied` (`401` on `/api/*` and `/admin/*`) and `ip.blocked` entries into `audit_log` while keeping plain dashboard `GET` traffic off SQLite (tracked in memory by `AccessTracker`).
- Expose `GET /api/audit/access-summary` backed by an indexed `audit_log` aggregation (`SummarizeByIP` using `idx_audit_log_ts`) and display "Who accessed this gateway" + "Non-LLM backend & probing tracker" with 1-click IP blocking at the top of the **Audit log** tab.
- Replace transparent `bg-*-500/10` toast styling in `Toasts.svelte` with 100% opaque `bg-surface` cards, semantic `border-l-4` accents, and WCAG AA+ `text-text-main` contrast in both light and dark themes.
