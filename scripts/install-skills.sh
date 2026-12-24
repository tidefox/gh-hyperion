#!/usr/bin/env bash
# Make this checkout's agent skills usable in every project on this machine, for Claude Code,
# Codex and Antigravity: `hyp harness setup` for each, built from this checkout. Links follow
# the checkout, so a pull updates every harness. What each harness gets is declared by its
# driver (internal/driver/setup.go). Needs Go.
#
# Usage: scripts/install-skills.sh [--uninstall]
set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd -P)"
args=(--from "$repo")
[[ "${1:-}" == --uninstall ]] && args+=(--remove)

for harness in claude codex agy; do
  go -C "$repo" run ./cmd/gh-hyperion harness setup "$harness" "${args[@]}"
done
