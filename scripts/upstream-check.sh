#!/usr/bin/env bash
# Read-only dual-repo reference checker for suhwr/9router-go.
# Inspects new merged commits in BOTH:
#   1. luqman-v1/9router-go (Go + Svelte reference, via read-only `upstream` remote)
#   2. decolua/9router      (Original JS / open-sse reference, via GitHub REST API)
#
# Never merges, never modifies the working tree, and never pushes.
#
# Usage:
#   ./scripts/upstream-check.sh
#   GO_REF_SHA=<sha> JS_REF_SHA=<sha> ./scripts/upstream-check.sh
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT_DIR"

SYNC_DOC="docs/UPSTREAM_SYNC.md"

read_marker() {
  local key="$1"
  if [[ -f "$SYNC_DOC" ]]; then
    sed -n "s/^${key}=\(.*\)$/\1/p" "$SYNC_DOC" | head -n 1 | tr -d '[:space:]'
  fi
}

GO_REF_REPO="${GO_REF_REPO:-$(read_marker GO_REF_REPO)}"
GO_REF_REPO="${GO_REF_REPO:-luqman-v1/9router-go}"
GO_REF_SHA="${GO_REF_SHA:-$(read_marker GO_REF_SHA)}"

JS_REF_REPO="${JS_REF_REPO:-$(read_marker JS_REF_REPO)}"
JS_REF_REPO="${JS_REF_REPO:-decolua/9router}"
JS_REF_SHA="${JS_REF_SHA:-$(read_marker JS_REF_SHA)}"

echo "======================================================================"
echo " 1. Go Reference: ${GO_REF_REPO} (checkpoint: ${GO_REF_SHA:-none})"
echo "======================================================================"

if ! git remote get-url upstream >/dev/null 2>&1; then
  echo "[info] Adding read-only remote 'upstream' -> https://github.com/${GO_REF_REPO}.git"
  git remote add upstream "https://github.com/${GO_REF_REPO}.git"
fi
git remote set-url --push upstream DISABLED

if git fetch --no-tags upstream main >/dev/null 2>&1; then
  if [[ -n "$GO_REF_SHA" ]] && git cat-file -e "${GO_REF_SHA}^{commit}" 2>/dev/null; then
    total_go="$(git rev-list --count "${GO_REF_SHA}..upstream/main")"
    echo "New merged commits on upstream/main: ${total_go}"
    echo ""
    echo "--- [GREEN ZONE] providers / translator / proxy / pricing ---"
    git log --oneline --no-merges "${GO_REF_SHA}..upstream/main" -- \
      internal/providers internal/translator internal/proxy internal/pricing || true
    echo ""
    echo "--- [YELLOW / RED ZONE] handlers / db / auth / web / ci (audit required) ---"
    git log --oneline --no-merges "${GO_REF_SHA}..upstream/main" -- \
      internal/handlers internal/db internal/auth internal/vault internal/middleware web/src || true
  else
    echo "[warn] GO_REF_SHA (${GO_REF_SHA:-empty}) not found locally; showing latest 15 commits:"
    git log --oneline -n 15 upstream/main
  fi
else
  echo "[warn] Could not fetch upstream/main (offline or remote unavailable)."
fi

echo ""
echo "======================================================================"
echo " 2. JS Reference: ${JS_REF_REPO} (checkpoint: ${JS_REF_SHA:-none})"
echo "======================================================================"

AUTH_ARGS=()
if [[ -n "${GITHUB_TOKEN:-}" ]]; then
  AUTH_ARGS=(-H "Authorization: Bearer ${GITHUB_TOKEN}")
fi

if api_json="$(curl -fsSL --max-time 10 "${AUTH_ARGS[@]}" \
  "https://api.github.com/repos/${JS_REF_REPO}/commits?per_page=25" 2>/dev/null)"; then
  python3 -c '
import json, sys

checkpoint = (sys.argv[1] or "").strip().lower()
commits = json.load(sys.stdin)
new_commits = []
for c in commits:
    sha = c.get("sha", "")
    if checkpoint and sha.lower().startswith(checkpoint):
        break
    date = (c.get("commit", {}).get("committer", {}).get("date") or "")[:10]
    msg = (c.get("commit", {}).get("message") or "").splitlines()[0]
    new_commits.append((sha[:8], date, msg))

print(f"New merged commits since checkpoint: {len(new_commits)}")
for sha, date, msg in new_commits:
    print(f"  {sha}  {date}  {msg}")
' "$JS_REF_SHA" <<<"$api_json"
else
  echo "[warn] Could not query GitHub API for ${JS_REF_REPO} (offline or rate-limited)."
fi

echo ""
echo "Reminder: Never run blind 'git merge upstream/main'."
echo "Follow AGENTS.md §1 (3-Zone Matrix & 7-Point Security Gate) and update ${SYNC_DOC}."
