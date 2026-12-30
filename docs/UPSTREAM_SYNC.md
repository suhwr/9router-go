# Dual-Repo Upstream Reference Sync Ledger

This repository (`suhwr/9router-go`) is an **independent, security-hardened edition**.
Instead of blind `git merge upstream/main` syncs, we selectively mirror verified changes from two upstream reference repositories using the rules in [`AGENTS.md`](../AGENTS.md) (§1 and §7).

## Checkpoints

The markers below are read automatically by [`scripts/upstream-check.sh`](../scripts/upstream-check.sh):

```text
GO_REF_REPO=luqman-v1/9router-go
GO_REF_SHA=bf229cfbef21972c1fe3ffbd27817524b269374d
JS_REF_REPO=decolua/9router
JS_REF_SHA=e6214d74
```

## Quick Commands

```bash
# 1. Inspect new merged commits from BOTH reference repos (read-only)
./scripts/upstream-check.sh

# 2. Inspect a specific Go reference commit before porting
git show <sha>

# 3. Port a Green-Zone Go commit cleanly without committing yet
git cherry-pick --no-commit <sha>

# 4. Inspect JS reference (decolua/9router) without polluting this .git repo
git clone --depth 50 https://github.com/decolua/9router /tmp/ref-decolua
```

## Review Log

| Date (UTC) | Source Repo | Ref / Commit | Action | Summary & Security Notes |
| :--- | :--- | :--- | :--- | :--- |
| 2026-12-29 | `luqman-v1/9router-go` | `d8228677` (`v1.9.22`) | Baseline | Last full upstream sync (`77e1df38`) prior to declaring independent hardened edition. All post-sync security hardening (vault non-extractability, 4-tier step-up, IP auto-ban, non-LLM access tracker, SSRF/CSRF/CSP) stays authoritative. |
| 2026-12-30 | `decolua/9router` | `e6214d74` (`v0.6.5`) | Verified | Audited against `/tmp/ref-decolua`: Jina Search (`132c3b41`), Nvidia Nemotron 3.5 Lightning & DeepSeek V4 Pro (`1e690018`), Gemini imported tool history (`3d81a6f6`), and `v0.6.5` catalog/caps (`5d2e921c`) are already present in Go. Only Next.js-specific refactors (`2156c989`/`128e7a34` JS thinking repo, `36f6bdfd` React discovery) differ by design. |
| 2026-12-30 | `luqman-v1/9router-go` | `13e40682` (`#3122`) | Ported (skip CI) | OpenCode Go quota windows (`Rolling`/`Weekly`/`Monthly`) in dashboard; skipped Red-Zone `.github/workflows/ci.yml`. |
| 2026-12-30 | `luqman-v1/9router-go` | `97a97e0f` (`#3170`) | Ported | Guardrails fix: restore masked placeholders in streamed tool-call arguments. |
| 2026-12-30 | `luqman-v1/9router-go` | `2cf6c0e9`–`bf229cfb` (`#3154`, `#3159`–`#3168`) | Adapted & Hardened | Transactional bulk connection import, status-only writes, optimistic toggles, visible-only quota queue. **Local hardening added:** AAD-aware vault `OpenWithAAD` + nil-vault fail-closed in `internal/db/connections_bulk.go`, `requireStepUp` gate + whitespace-trimmed duplicate key check in `HandleBulkCreateConnections`, preserved lazy SPA view loader & rateLimit fields, skipped Red-Zone `.github/workflows/pg-smoke.yml`. |
| 2026-12-30 | `luqman-v1/9router-go` | `3df42937` | Rejected | Upstream experimental version bump (`1.9.23-exp.1`) — skipped per independent versioning policy. |
