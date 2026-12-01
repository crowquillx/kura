# shellcheck shell=bash
# Shared helpers for the scripts in this directory. Sourced, not run.

# tool PACKAGES COMMAND [ARGS...] runs COMMAND from PATH, or through
# `nix shell` when it is not installed. PACKAGES is a comma-separated list of
# nixpkgs attributes: the first provides COMMAND, the others are programs
# COMMAND itself needs on PATH (golangci-lint and govulncheck call `go`).
tool() {
  local pkgs=$1 pkg have=1 refs=()
  shift
  command -v "$1" >/dev/null 2>&1 || have=0
  IFS=, read -ra pkgs <<<"$pkgs"
  for pkg in "${pkgs[@]:1}"; do
    command -v "$pkg" >/dev/null 2>&1 || have=0
  done
  if ((have)); then
    "$@"
  elif command -v nix >/dev/null 2>&1; then
    for pkg in "${pkgs[@]}"; do refs+=("nixpkgs#${pkg}"); done
    nix shell "${refs[@]}" -c "$@"
  else
    echo "error: $1 is not installed and nix is not available to provide it" >&2
    return 127
  fi
}

# go_ runs the Go tool the same way.
go_() { tool go go "$@"; }

# repo_root prints the repository root, whatever the caller's directory.
repo_root() {
  local here
  here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
  dirname "$here"
}
