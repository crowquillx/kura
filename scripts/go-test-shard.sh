#!/usr/bin/env bash
# Runs one part of `go test -race ./...`, so that CI can run the parts on
# several machines at once.
#
#   scripts/go-test-shard.sh NAME     # one shard
#   scripts/go-test-shard.sh --list   # the shard names, one per line
#
# The slowest packages have shards of their own, and internal/api is halved
# by test name. "rest" is every package that no other shard names, so a new
# package or test is always run by exactly one shard.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

shards=(api-1 api-2 app cli-importer rest)
api=./internal/api
app=./internal/app
cli_importer=(./cmd/kura ./internal/importer)

run() { go test -race -count=1 -timeout 15m "$@"; }

# half N PACKAGE: the tests whose position in the package is N modulo 2.
half() {
  local names pattern
  # Assigned first, so that a package that does not compile fails the script.
  names=$(go test -race -list '.*' "$2")
  pattern=$(grep -E '^(Test|Example|Fuzz)' <<<"$names" | awk -v n="$1" 'NR % 2 == n' | paste -sd '|')
  [[ -n $pattern ]] || { echo "no tests in this half of $2" >&2; return 1; }
  run -run "^($pattern)\$" "$2"
}

case "${1:-}" in
  --list) printf '%s\n' "${shards[@]}" ;;
  api-1) half 1 "$api" ;;
  api-2) half 0 "$api" ;;
  app) run "$app" ;;
  cli-importer) run "${cli_importer[@]}" ;;
  rest)
    named=$(go list "$api" "$app" "${cli_importer[@]}")
    all=$(go list ./...)
    mapfile -t packages < <(grep -vxF "$named" <<<"$all")
    run "${packages[@]}"
    ;;
  *) echo "usage: $0 --list | $(IFS='|'; echo "${shards[*]}")" >&2 && exit 2 ;;
esac
