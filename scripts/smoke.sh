#!/usr/bin/env bash
# Smoke test of a built image: start it, wait for the health check, request
# /api/v1/health and /, check the Content-Security-Policy header, stop it.
#
#   scripts/smoke.sh                       # image kura:local
#   scripts/smoke.sh ghcr.io/crowquillx/kura:nightly
#   SMOKE_USER=99:100 scripts/smoke.sh     # see the note on SMOKE_USER
#
# The container runs as it should in production: a UID that is not the
# image's own, a bind-mounted /data, a read-only root filesystem, no
# capabilities. It publishes a random loopback port.
#
# SMOKE_USER defaults to the calling user, so that the data directory can be
# removed afterwards. With another UID the directory is made world-writable
# and its contents are left for you to remove (the script says where).
set -euo pipefail

image=${1:-kura:local}
user=${SMOKE_USER:-$(id -u):$(id -g)}
timeout_s=${SMOKE_TIMEOUT:-60}
name="kura-smoke-$$"

data=$(mktemp -d "${TMPDIR:-/tmp}/kura-smoke.XXXXXX")
if [[ $user != "$(id -u):$(id -g)" ]]; then chmod 0777 "$data"; fi

fail() {
  echo "smoke: FAIL: $*" >&2
  echo "--- container log ---" >&2
  docker logs "$name" >&2 2>&1 || true
  exit 1
}

cleanup() {
  docker rm -f "$name" >/dev/null 2>&1 || true
  rm -rf "$data" 2>/dev/null || echo "smoke: could not remove $data (owned by $user); remove it yourself" >&2
}
trap cleanup EXIT

docker run -d --name "$name" \
  --user "$user" \
  --read-only --tmpfs /tmp \
  --cap-drop ALL --security-opt no-new-privileges:true \
  --memory 512m \
  -v "$data:/data" \
  -p 127.0.0.1::8484 \
  "$image" >/dev/null

# 1. The image's own HEALTHCHECK (`kura healthcheck`) must turn healthy.
status=starting
for ((i = 0; i < timeout_s; i++)); do
  status=$(docker inspect -f '{{.State.Health.Status}}' "$name" 2>/dev/null || echo gone)
  running=$(docker inspect -f '{{.State.Running}}' "$name" 2>/dev/null || echo false)
  [[ $running == true ]] || fail "the container stopped"
  # The first HEALTHCHECK probe comes after its interval; ask the binary
  # directly meanwhile so the wait is short.
  if [[ $status == healthy ]] || docker exec "$name" /usr/local/bin/kura healthcheck >/dev/null 2>&1; then
    status=healthy
    break
  fi
  sleep 1
done
[[ $status == healthy ]] || fail "not healthy after ${timeout_s}s (status: $status)"

port=$(docker port "$name" 8484/tcp | head -n 1)
port=${port##*:}
base="http://127.0.0.1:${port}"

# 2. The health endpoint, from outside the container.
health=$(curl -fsS --max-time 10 "$base/api/v1/health") || fail "GET /api/v1/health"
echo "smoke: health: $health"

# 3. The entry page, with its security headers.
headers=$(mktemp)
body=$(curl -fsS --max-time 10 -D "$headers" "$base/") || fail "GET /"
csp=$(grep -i '^content-security-policy:' "$headers" | tr -d '\r' || true)
rm -f "$headers"
[[ -n $csp ]] || fail "GET / has no Content-Security-Policy header"
for directive in "default-src 'self'" "script-src 'self'" "frame-ancestors 'none'"; do
  [[ $csp == *"$directive"* ]] || fail "the Content-Security-Policy lacks \"$directive\": $csp"
done
[[ $csp != *"script-src 'self' 'unsafe-inline'"* ]] || fail "the Content-Security-Policy allows inline scripts"
if [[ $body == *'<div id="root">'* ]]; then
  echo "smoke: / serves the embedded interface"
else
  fail "/ does not serve the interface (the image was built without it?)"
fi

# 4. Without --allowed-host the server answers to any name, so a phone can
# open http://kura (ADR 0025). The strict allow-list is tested in Go
# (cmd/kura TestServe, internal/api TestHostAllowList).
code=$(curl -s -o /dev/null --max-time 10 -w '%{http_code}' -H 'Host: kura' "$base/api/v1/health")
[[ $code == 200 ]] || fail "a request for the host name kura got $code, expected 200"

# 5. The setup token exists and only its owner can read it.
[[ -f $data/setup-token ]] || fail "no setup-token file in the data directory"
mode=$(stat -c '%a' "$data/setup-token")
[[ $mode == 600 ]] || fail "setup-token has mode $mode, expected 600"

# 6. A clean stop.
docker stop -t 30 "$name" >/dev/null
exit_code=$(docker inspect -f '{{.State.ExitCode}}' "$name")
[[ $exit_code == 0 ]] || fail "exit code $exit_code after SIGTERM"

size=$(docker image inspect -f '{{.Size}}' "$image")
echo "smoke: OK ($image as $user, image $((size / 1000000)) MB)"
