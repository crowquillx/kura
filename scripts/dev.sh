#!/usr/bin/env bash
# Builds the web interface and the binary, then runs the server on a
# temporary data directory with the scheduler off (no dataset download, no
# scheduled scan). The directory is removed when the server stops.
#
#   scripts/dev.sh                 # build everything, listen on 127.0.0.1:8484
#   KURA_LISTEN=127.0.0.1:9000 scripts/dev.sh
#   SKIP_UI=1 scripts/dev.sh       # reuse web/dist as it is
#   KEEP_DATA=1 scripts/dev.sh     # leave the data directory behind
#
# Anything after `--` is passed to `kura serve`.
set -euo pipefail

# shellcheck source=scripts/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$(repo_root)"

if [[ ${1:-} == "--" ]]; then shift; fi

if [[ -z ${SKIP_UI:-} ]]; then
  (cd web && pnpm install --frozen-lockfile && pnpm build)
fi

go_ build -o bin/kura ./cmd/kura

data=$(mktemp -d "${TMPDIR:-/tmp}/kura-dev.XXXXXX")
cleanup() {
  if [[ -n ${KEEP_DATA:-} ]]; then
    echo "data directory kept: $data" >&2
  else
    rm -rf "$data"
  fi
}
trap cleanup EXIT

listen=${KURA_LISTEN:-127.0.0.1:8484}
echo "data directory: $data" >&2
echo "open http://${listen}/ and create the administrator; from this machine no setup token is needed" >&2

# Not exec: the trap must run after the server stops.
bin/kura --data-dir "$data" serve --listen "$listen" --no-scheduler "$@"
