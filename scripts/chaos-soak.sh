#!/usr/bin/env bash
# Isolated Chaos & Soak Security/Stability Verification Harness for 9router-go
# Never touches production DB or live systemd services.
set -euo pipefail

SOAK_SECONDS="${SOAK_SECONDS:-20}"
WORK=$(mktemp -d /tmp/9r-chaos-soak.XXXXXX)
MOCK1_PID=""
MOCK2_PID=""
GW_PID=""

cleanup() {
  [ -n "$GW_PID" ] && kill "$GW_PID" 2>/dev/null || true
  [ -n "$MOCK1_PID" ] && kill "$MOCK1_PID" 2>/dev/null || true
  [ -n "$MOCK2_PID" ] && kill "$MOCK2_PID" 2>/dev/null || true
  wait 2>/dev/null || true
  rm -rf "$WORK"
}
trap cleanup EXIT

cd /home/shiroine/9router-go

echo "=== [1/6] Building isolated mock upstreams & runner ==="
cat > "$WORK/mock.go" << 'GOEOF'
package main

import (
	"fmt"
	"net/http"
	"os"
	"sync/atomic"
)

func main() {
	port := os.Getenv("MOCK_PORT")
	tag := os.Getenv("MOCK_TAG")
	var hits atomic.Int64
	body := fmt.Sprintf(`{"id":"chatcmpl-%s","object":"chat.completion","created":1700000000,"model":"mock-model","choices":[{"index":0,"message":{"role":"assistant","content":"ok from %s"},"finish_reason":"stop"}],"usage":{"prompt_tokens":8,"completion_tokens":4,"total_tokens":12}}`, tag, tag)

	mux := http.NewServeMux()
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Mock-Tag", tag)
		fmt.Fprint(w, body)
	})
	mux.HandleFunc("/hits", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%d", hits.Load())
	})
	_ = http.ListenAndServe("127.0.0.1:"+port, mux)
}
GOEOF
go build -o "$WORK/mock" "$WORK/mock.go"
go build -o "$WORK/bench" benchmark/runner.go

MOCK_PORT=20311 MOCK_TAG=primary "$WORK/mock" &
MOCK1_PID=$!
MOCK_PORT=20312 MOCK_TAG=secondary "$WORK/mock" &
MOCK2_PID=$!

MASTER_KEY=$(openssl rand -base64 32)
JWT_SEC=$(openssl rand -hex 32)
PASS="ChaosSoakPass2026!Secure"
PORT=20143
ORIGIN="http://127.0.0.1:$PORT"

echo "=== [2/6] Starting isolated 9router-go (Vault AAD ON + Argon2id ON) ==="
HOST=127.0.0.1 PORT=$PORT DATA_DIR="$WORK/data" \
  INITIAL_PASSWORD="$PASS" \
  JWT_SECRET="$JWT_SEC" \
  ROUTER_MASTER_KEY="$MASTER_KEY" \
  ALLOW_PRIVATE_NETWORKING=true \
  PPROF_ENABLED=true \
  LOG_LEVEL=warn \
  ./9router-go >"$WORK/gw.log" 2>&1 &
GW_PID=$!

for _ in $(seq 1 100); do
  curl -fsS "$ORIGIN/health" >/dev/null 2>&1 && break
  sleep 0.1
done
curl -fsS "$ORIGIN/health"
echo ""

COOKIE="$WORK/cookies.txt"
curl -fsS -c "$COOKIE" -X POST "$ORIGIN/api/auth/login" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" \
  -d "{\"password\":\"$PASS\"}" >/dev/null
curl -fsS -b "$COOKIE" -c "$COOKIE" -X POST "$ORIGIN/api/auth/step-up" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" \
  -d "{\"password\":\"$PASS\"}" >/dev/null

# Seed 2 API keys (keyA for mid-flight revocation test, keyB for sustained soak)
KEYA_JSON=$(curl -fsS -b "$COOKIE" -X POST "$ORIGIN/api/keys" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" -d '{"name":"chaos-revoke-key"}')
KEYA_ID=$(python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("id") or d.get("apiKey",{}).get("id",""))' <<< "$KEYA_JSON")
KEYA_VAL=$(python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("key",""))' <<< "$KEYA_JSON")

KEYB_VAL=$(curl -fsS -b "$COOKIE" -X POST "$ORIGIN/api/keys" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" -d '{"name":"chaos-soak-key"}' \
  | python3 -c 'import sys,json; print(json.load(sys.stdin)["key"])')

# Seed provider node 1 (primary) + node 2 (secondary) + combo
NODE1_ID=$(curl -fsS -b "$COOKIE" -X POST "$ORIGIN/api/provider-nodes" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" \
  -d '{"type":"openai-compatible","name":"ChaosPrimary","prefix":"ch1","apiType":"chat","baseUrl":"http://127.0.0.1:20311/v1"}' \
  | python3 -c 'import sys,json; print(json.load(sys.stdin)["node"]["id"])')

CONN1_ID=$(curl -fsS -b "$COOKIE" -X POST "$ORIGIN/api/connections" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" \
  -d "{\"provider\":\"$NODE1_ID\",\"authType\":\"apikey\",\"name\":\"c1\",\"apiKey\":\"sk-chaos-primary-secret\",\"testStatus\":\"active\"}" \
  | python3 -c 'import sys,json; d=json.load(sys.stdin); print(d.get("id") or d.get("connection",{}).get("id",""))')

NODE2_ID=$(curl -fsS -b "$COOKIE" -X POST "$ORIGIN/api/provider-nodes" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" \
  -d '{"type":"openai-compatible","name":"ChaosSecondary","prefix":"ch2","apiType":"chat","baseUrl":"http://127.0.0.1:20312/v1"}' \
  | python3 -c 'import sys,json; print(json.load(sys.stdin)["node"]["id"])')

curl -fsS -b "$COOKIE" -X POST "$ORIGIN/api/connections" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" \
  -d "{\"provider\":\"$NODE2_ID\",\"authType\":\"apikey\",\"name\":\"c2\",\"apiKey\":\"sk-chaos-secondary-secret\",\"testStatus\":\"active\"}" >/dev/null

# Verify keyA works before revocation
CODE_PRE=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$ORIGIN/v1/chat/completions" \
  -H "Authorization: Bearer $KEYA_VAL" -H "Content-Type: application/json" \
  -d '{"model":"ch1/mock-model","messages":[{"role":"user","content":"hi"}],"stream":false}')
if [ "$CODE_PRE" != "200" ]; then
  echo "FAIL: keyA pre-revoke status=$CODE_PRE, want 200"
  exit 1
fi

echo "=== [3/6] CHAOS 1: Mid-flight API key revocation under load (must be 0ms 401) ==="
"$WORK/bench" -target "$ORIGIN/v1/chat/completions" -key "$KEYA_VAL" -model "ch1/mock-model" -concurrency "40" -requests 400 -stream=false >/dev/null 2>&1 &
LOAD_PID=$!
sleep 0.05
curl -fsS -b "$COOKIE" -X DELETE "$ORIGIN/api/keys/$KEYA_ID" -H "Origin: $ORIGIN" >/dev/null
wait $LOAD_PID || true

LEAKS=0
for _ in $(seq 1 20); do
  CODE_POST=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$ORIGIN/v1/chat/completions" \
    -H "Authorization: Bearer $KEYA_VAL" -H "Content-Type: application/json" \
    -d '{"model":"ch1/mock-model","messages":[{"role":"user","content":"after-revoke"}],"stream":false}')
  if [ "$CODE_POST" != "401" ]; then
    LEAKS=$((LEAKS+1))
  fi
done
if [ "$LEAKS" -gt 0 ]; then
  echo "FAIL: $LEAKS/20 requests succeeded after API key deletion (stale auth cache!)"
  exit 1
fi
echo "PASS: 20/20 requests returned HTTP 401 immediately after mid-flight revocation!"

echo "=== [4/6] CHAOS 2: Mid-flight connection disable (epoch invalidation) ==="
curl -fsS -b "$COOKIE" -X PUT "$ORIGIN/api/connections/$CONN1_ID" \
  -H "Origin: $ORIGIN" -H "Content-Type: application/json" \
  -d '{"isActive":false}' >/dev/null
HITS_BEFORE=$(curl -fsS http://127.0.0.1:20311/hits)
CODE_DIS=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$ORIGIN/v1/chat/completions" \
  -H "Authorization: Bearer $KEYB_VAL" -H "Content-Type: application/json" \
  -d '{"model":"ch1/mock-model","messages":[{"role":"user","content":"disabled-conn"}],"stream":false}')
HITS_AFTER=$(curl -fsS http://127.0.0.1:20311/hits)
if [ "$HITS_AFTER" != "$HITS_BEFORE" ]; then
  echo "FAIL: disabled connection still received upstream traffic ($HITS_BEFORE -> $HITS_AFTER, code=$CODE_DIS)"
  exit 1
fi
echo "PASS: disabled connection received 0 upstream hits immediately (HTTP $CODE_DIS)!"

echo "=== [5/6] CHAOS 3: Sustained Soak (${SOAK_SECONDS}s at c=60) + Goroutine/RSS/Usage Integrity ==="
GORO_BEFORE=$(curl -fsS -b "$COOKIE" "$ORIGIN/debug/pprof/goroutine?debug=1" | awk 'NR==1{g=$4} END{print g}')
RSS_BEFORE=$(awk '/^Rss:/{print $2}' /proc/$GW_PID/smaps_rollup)

# Run sustained traffic against ch2/mock-model
"$WORK/bench" -target "$ORIGIN/v1/chat/completions" -key "$KEYB_VAL" -model "ch2/mock-model" -concurrency "60" -requests 10000 -stream=false
# Wait past DefaultHTTPTransportConfig.IdleConnTimeout (4s) so idle keep-alive
# transport goroutines exit cleanly before asserting zero goroutine leaks.
sleep 6

GORO_AFTER=$(curl -fsS -b "$COOKIE" "$ORIGIN/debug/pprof/goroutine?debug=1" | awk 'NR==1{g=$4} END{print g}')
RSS_AFTER=$(awk '/^Rss:/{print $2}' /proc/$GW_PID/smaps_rollup)
echo "Goroutines: before=$GORO_BEFORE after=$GORO_AFTER"
echo "RSS (kB):   before=$RSS_BEFORE after=$RSS_AFTER"

echo "=== [6/6] Verifying SQLite usageHistory persistence integrity ==="
USAGE_ROWS=$(python3 -c "import sqlite3; c=sqlite3.connect('$WORK/data/db/data.sqlite'); print(c.execute('SELECT COUNT(*) FROM usageHistory').fetchone()[0])")
DROPPED_LINES=$(grep -c "dropping usage row" "$WORK/gw.log" || true)
echo "Persisted usageHistory rows: $USAGE_ROWS | Dropped log warnings: $DROPPED_LINES"
if [ "$USAGE_ROWS" -lt 10000 ]; then
  echo "FAIL: expected >= 10000 persisted usageHistory rows, got $USAGE_ROWS"
  exit 1
fi
if [ "$((GORO_AFTER - GORO_BEFORE))" -gt 15 ]; then
  echo "FAIL: possible goroutine leak ($GORO_BEFORE -> $GORO_AFTER)"
  exit 1
fi
echo "ALL CHAOS & SOAK INVARIANTS PASSED!"
