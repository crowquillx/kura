#!/usr/bin/env bash
# Runs what CI runs (.github/workflows/ci.yml), locally. A tool that is not
# on PATH is taken from nixpkgs through `nix shell`.
#
#   scripts/check.sh                 # every step
#   scripts/check.sh go web          # only these groups
#   scripts/check.sh --skip e2e,docker
#   scripts/check.sh --list
#
# Groups, in order:
#   meta    actionlint on the workflows, shellcheck on scripts/
#   go      gofmt, go mod tidy -diff, go vet, go test -race, golangci-lint, sqlc diff and vet,
#           govulncheck (govulncheck needs the network), a strict YAML parse of
#           api/openapi.yaml (python3 with PyYAML; skipped with a notice without it)
#   web     pnpm install, gen:api drift, typecheck, lint, unit tests, build
#   e2e     Playwright on the synthetic seed, Chromium only
#   docker  image build, then scripts/smoke.sh on it
#
# Every step runs even after a failure; the summary lists what failed and
# the exit code is the number of failed steps.
set -uo pipefail

# shellcheck source=scripts/lib.sh
source "$(dirname "${BASH_SOURCE[0]}")/lib.sh"
cd "$(repo_root)" || exit 1

all_groups=(meta go web e2e docker)
skip=""
groups=()
while (($#)); do
  case $1 in
    --skip) skip=",${2:-}," && shift ;;
    --skip=*) skip=",${1#--skip=}," ;;
    --list) printf '%s\n' "${all_groups[@]}" && exit 0 ;;
    -h | --help) sed -n '2,/^set /{/^set /d;s/^# \{0,1\}//;p}' "$0" && exit 0 ;;
    -*) echo "unknown option: $1" >&2 && exit 2 ;;
    *) groups+=("$1") ;;
  esac
  shift
done
((${#groups[@]})) || groups=("${all_groups[@]}")

failed=()
passed=0

# step NAME COMMAND...: run one step, record the outcome, keep going.
step() {
  local name=$1
  shift
  printf '\n==> %s\n' "$name"
  if "$@"; then
    passed=$((passed + 1))
  else
    failed+=("$name")
    printf '!!! %s failed\n' "$name" >&2
  fi
}

# shellcheck disable=SC2329 # called through step
check_gofmt() {
  local out
  out=$(tool go gofmt -l cmd internal api web/embed.go) || return 1
  if [[ -n $out ]]; then
    echo "not formatted (run gofmt -w):" >&2
    echo "$out" >&2
    return 1
  fi
}

# The generated API types must match api/openapi.yaml.
# shellcheck disable=SC2329 # called through step
check_gen_api() {
  (cd web && pnpm gen:api) || return 1
  git diff --exit-code -- web/src/api/schema.d.ts ||
    {
      echo "web/src/api/schema.d.ts is stale: commit the result of 'pnpm gen:api'" >&2
      return 1
    }
}

run_meta() {
  step "actionlint" tool actionlint actionlint
  step "shellcheck" tool shellcheck shellcheck -x scripts/*.sh
}

run_go() {
  step "gofmt" check_gofmt
  step "go mod tidy -diff" go_ mod tidy -diff
  step "go vet" go_ vet ./...
  # The synthetic performance test skips itself under -race.
  step "go test -race" go_ test -race -timeout 15m ./...
  step "golangci-lint" tool golangci-lint,go golangci-lint run ./...
  step "sqlc diff" tool sqlc sqlc diff
  step "sqlc vet" tool sqlc sqlc vet
  step "govulncheck" tool govulncheck,go govulncheck ./...
  step "openapi.yaml strict parse" python3 scripts/check-openapi.py
}

run_web() {
  step "pnpm install" bash -c 'cd web && pnpm install --frozen-lockfile'
  step "gen:api drift" check_gen_api
  step "web typecheck" bash -c 'cd web && pnpm typecheck'
  step "web lint" bash -c 'cd web && pnpm lint'
  step "web unit tests" bash -c 'cd web && pnpm test'
  step "web build" bash -c 'cd web && pnpm build'
}

run_e2e() {
  # global-setup builds the interface and the binary that embeds it.
  step "playwright (synthetic seed)" bash -c 'cd web && pnpm exec playwright test --project=synthetic'
}

run_docker() {
  step "docker build" docker build --build-arg VERSION=check -t kura:check .
  step "smoke" scripts/smoke.sh kura:check
}

for g in "${groups[@]}"; do
  if [[ $skip == *",$g,"* ]]; then
    printf '\n--- %s: skipped\n' "$g"
    continue
  fi
  case $g in
    meta) run_meta ;;
    go) run_go ;;
    web) run_web ;;
    e2e) run_e2e ;;
    docker) run_docker ;;
    *) echo "unknown group: $g (see --list)" >&2 && exit 2 ;;
  esac
done

printf '\n%d passed, %d failed\n' "$passed" "${#failed[@]}"
if ((${#failed[@]})); then
  printf '  failed: %s\n' "${failed[@]}"
fi
exit "${#failed[@]}"
