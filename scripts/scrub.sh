#!/usr/bin/env bash
# Run before every push, by hand or as the pre-push hook:
#   ln -s ../../scripts/scrub.sh .git/hooks/pre-push
#
# Checks the working tree and the commits not yet on the remote:
#   1. gitleaks: secrets.
#   2. The private deny list: words from other projects that must never land here. The list
#      lives outside the repo (it holds the very words it blocks), so this step runs only
#      locally; CI never has it. A missing or empty list fails, it does not skip. A sandbox
#      never shows the list, so there this step is left to `hyp push`, which checks it on
#      the host.
#   3. Attribution and commit form: the same checks CI runs on a pull request.
#
# The base is SCRUB_BASE, else the branch's upstream, else origin/main.
set -euo pipefail

root=$(git rev-parse --show-toplevel)
cd "$root"

base=${SCRUB_BASE:-$(git rev-parse -q --verify '@{u}' || git rev-parse -q --verify origin/main || true)}
if [ -z "$base" ]; then
	echo "scrub: no base to compare with; set SCRUB_BASE" >&2
	exit 1
fi
range="$base..HEAD"
failed=0
fail() { echo "scrub: $*" >&2; failed=1; }

echo "scrub: checking $range"

# 1. Secrets.
gitleaks dir --no-banner --redact . || fail "gitleaks found a secret in the working tree"
gitleaks git --no-banner --redact --log-opts="$range" . || fail "gitleaks found a secret in $range"

# 2. Deny list.
deny_list() {
	# The list is HYPERION_DENY; else deny.txt in ~/.hyperion (or HYPERION_HOME) when it is
	# there; else in the old config directory.
	local deny=${HYPERION_DENY:-} missing home
	missing=$deny
	if [ -z "$deny" ]; then
		home=${HYPERION_HOME:-$HOME/.hyperion}
		# A relative one would take the list from the checkout being checked.
		case $home in /*) ;; *)
			fail "HYPERION_HOME must be an absolute path, not $home"
			return
			;;
		esac
		deny=$home/deny.txt
		missing=$deny
		# Anything there under that name is the list, so a broken one fails instead of the old
		# one being read in its place.
		if [ ! -e "$deny" ] && [ ! -L "$deny" ]; then
			deny=${XDG_CONFIG_HOME:-$HOME/.config}/hyperion/deny.txt
			missing="$missing or $deny"
		fi
	fi
	if [ ! -f "$deny" ]; then
		fail "no deny list at $missing (one word per line, # for comments)"
		return
	fi
	grep -v -e '^[[:space:]]*$' -e '^[[:space:]]*#' "$deny" >"$words" || true
	if [ ! -s "$words" ]; then
		fail "deny list $deny is empty"
		return
	fi
	if git grep -n -I -i -F --untracked -f "$words" -- .; then
		fail "a denied word is in the working tree (above)"
	fi
	if git log -p --format='commit %H%n%an <%ae>%n%B' "$range" | grep -n -i -F -f "$words"; then
		fail "a denied word is in a commit in $range (above)"
	fi
	if git rev-parse --abbrev-ref HEAD | grep -i -F -f "$words"; then
		fail "a denied word is in the branch name"
	fi
}
words=$(mktemp)
trap 'rm -f "$words"' EXIT
# A sandbox never shows the list (ADR 0038), and says it is one.
if [ "${HYPERION_SANDBOX:-}" = bubblewrap ]; then
	echo "scrub: in a sandbox, so the deny list is left to hyp push, which checks it on the host"
else
	deny_list
fi

# 3. Attribution and commit form.
go run ./cmd/gh-hyperion attribution check --bots-file .github/hyperion-bots.txt "$base" HEAD ||
	fail "attribution check failed (see docs/adr/0001-ai-attribution.md)"
go run ./cmd/gh-hyperion commits check "$base" HEAD ||
	fail "commit message check failed (see AGENTS.md, Working here)"

if [ "$failed" -ne 0 ]; then
	echo "scrub: FAILED; do not push" >&2
	exit 1
fi
echo "scrub: ok"
