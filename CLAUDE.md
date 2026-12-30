# 9router-go — Agent & Developer Guide

> **Independent Hardened Edition**: This repository (`suhwr/9router-go`) is an independent, security-hardened Go + Svelte 5 LLM gateway originally derived from [`luqman-v1/9router-go`](https://github.com/luqman-v1/9router-go) and [**decolua/9router**](https://github.com/decolua/9router).
> For full architecture mapping, Go/Svelte standards, security invariants, and testing gates, **ALWAYS READ [`AGENTS.md`](AGENTS.md)**.

## Dual-Repo Selective Reference Mirroring

This repository does **NOT** run blind `git merge upstream/main`. Instead, it mirrors improvements selectively from **two reference repositories** while keeping our local security model authoritative:

1. **`luqman-v1/9router-go`** (Go + Svelte reference) — tracked via read-only remote `upstream` (`push = DISABLED`).
2. **`decolua/9router`** (Original Next.js / `open-sse` reference) — tracked via GitHub API / temporary shallow clone (`/tmp/ref-decolua`) when upstream lands a provider, OAuth, or protocol fix first.

### Quick Sync Routine

1. Check new merged commits from **both** reference repos since the last checkpoint in [`docs/UPSTREAM_SYNC.md`](docs/UPSTREAM_SYNC.md):
   ```bash
   ./scripts/upstream-check.sh
   ```
2. Classify each candidate change by path zone (full matrix in `AGENTS.md §1`):
   - **Green Zone** (`internal/providers/`, `internal/translator/`, `internal/proxy/executor/`, `internal/proxy/oauth/`, `internal/pricing/`): cherry-pick or port after a security check.
   - **Yellow Zone** (`internal/handlers/chat/`, `internal/handlers/media/`, `internal/handlers/dashboard/`, `internal/db/`, `web/src/`): port contract/behavior only after full security audit.
   - **Red Zone** (`internal/auth/`, `internal/vault/`, `internal/middleware/`, `internal/updater/`, `internal/tunnel/`, `internal/netguard/`, `.github/workflows/`, `SECURITY.md`, `AGENTS.md`, `README.md`, `LICENSE`): **never port raw upstream code**; local security invariants always win.
3. Pass the **7-Point Security Gate** (`AGENTS.md §1`), verify (`go test`, `go vet`, `cd web && bun run lint && bun run build`, `go build`), cite `ref: luqman-v1/9router-go#<n>` or `ref: decolua/9router#<n>`, and update [`docs/UPSTREAM_SYNC.md`](docs/UPSTREAM_SYNC.md).

## Security Invariants (Non-Negotiable)

Never weaken any of the following to match an upstream commit:
- Loopback-only default (`127.0.0.1`) and strict remote password policy.
- Encrypted vault (`ROUTER_MASTER_KEY`) with **non-extractable raw provider keys** across all API/UI routes.
- 4-tier step-up password + 2FA confirmation for sensitive dashboard mutations.
- Strict SSRF, TLS (`STRICT_SSL=true`, `ALLOW_PRIVATE_NETWORKING=false`), CSRF, CSP, body-size limits, and automatic IP ban.
- Full non-LLM backend access tracking and tamper-evident audit logging.

## Sanitation Law

Every change must be **sanitary** — minimal diff, no needless comments, no speculative code, and no unrequested abstractions. The full rule and `make sanitation` gate live in `AGENTS.md §10`.
