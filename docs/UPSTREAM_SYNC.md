# Dual-Repo Upstream Reference Sync Ledger

This repository (`suhwr/9router-go`) is an **independent, security-hardened edition**.
Instead of blind `git merge upstream/main` syncs, we selectively mirror verified changes from two upstream reference repositories using the rules in [`AGENTS.md`](../AGENTS.md) (§1 and §7).

## Checkpoints

The markers below are read automatically by [`scripts/upstream-check.sh`](../scripts/upstream-check.sh):

```text
GO_REF_REPO=luqman-v1/9router-go
GO_REF_SHA=d82286775f58e6753c35592901f482d23d726bc9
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
| 2026-12-30 | `decolua/9router` | `e6214d74` (`v0.6.5`) | Baseline | Initial JS reference checkpoint recorded alongside independence cleanup. |
