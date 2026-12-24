#!/bin/sh
# record-headless.sh: run one short `claude -p` turn the way a lane would, in a scratch
# worktree with the lane's settings, and save its stream-json output as a test fixture.
#
#   scripts/record-headless.sh [retry|fail] [outfile]
#
#   retry  the verify command fails the first time it runs and passes the second: the Stop
#          hook blocks the turn once, and the agent is let go on its second try (default).
#   fail   the verify command always fails: the second failed try ends the turn as failed.
#
# The output defaults to internal/driver/testdata/claude-headless-<mode>.jsonl. It is run by a
# person, on purpose: it spends a few cents of the account's quota and needs a Claude Code
# login (or ANTHROPIC_API_KEY / CLAUDE_CODE_OAUTH_TOKEN) that this script never reads; the
# test reads the fixture and needs neither. Re-record when Claude Code's stream or Stop-hook
# contract changes, and read the diff before committing it.
#
# What it builds, all under one scratch directory that is removed at the end:
#   root/      a git repository holding the adapter (.hyperion.toml) with commands.verify
#   wt/        a worktree of root: the lane's cwd
#   home/      HYPERION_HOME, in place of ~/.hyperion: its state/ holds the lane's record and
#              journal, as the hooks read them, so a run writes nothing to the host's own state
#   bin/hyp    this checkout, built
# The settings are the driver's own golden file (internal/driver/testdata/claude/settings.json,
# held equal to driver.Claude.Settings by TestConformance) with the host's paths swapped for the
# scratch ones, so the hooks and the deny rules are the ones a lane gets. A real lane also
# runs from a private CLAUDE_CONFIG_DIR; here claude uses whichever one the caller's
# environment names.
#
# Redaction: scratch and home paths, UUIDs and the API's ids (toolu_, msg_, req_) become
# stable placeholders, and the fields that name the account or the host are dropped, as are
# the caller's own SessionStart hook and UI events. Read the
# result before you commit it.
set -eu

mode=${1:-retry}
case $mode in retry | fail) ;; *)
	echo "usage: $0 [retry|fail] [outfile]" >&2
	exit 2
	;;
esac
here=$(cd "$(dirname "$0")/.." && pwd)
out=${2:-$here/internal/driver/testdata/claude-headless-$mode.jsonl}
model=${HYPERION_MODEL:-claude-sonnet-5-5}

for tool in claude git go jq perl; do
	command -v "$tool" >/dev/null || {
		echo "record-headless: $tool is needed" >&2
		exit 1
	}
done

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM
# Resolve symlinks (macOS /var, say), so the redaction sees the path claude prints.
tmp=$(cd "$tmp" && pwd -P)
mkdir -p "$tmp/bin" "$tmp/home/state"

(cd "$here" && go build -o "$tmp/bin/hyp" ./cmd/gh-hyperion)

project=acme-widgets
item=PVTI_headless
session=11111111-2222-3333-4444-555555555555

# The project's main checkout, with the adapter. verify is the scratch stand-in for the
# project's tests: it fails on purpose, and which way depends on the mode.
root=$tmp/root
mkdir -p "$root"
git -C "$root" init -q -b main
git -C "$root" config user.name scratch
git -C "$root" config user.email scratch@example.invalid
mark=$tmp/verify-ran
if [ "$mode" = retry ]; then
	verify="if [ -e $mark ]; then echo 'verify: ok'; exit 0; fi; touch $mark; echo 'verify: FAILED on purpose, the scratch check passes on its second run'; exit 1"
else
	verify="echo 'verify: FAILED on purpose, the scratch check never passes'; exit 1"
fi
cat >"$root/.hyperion.toml" <<EOF
[project]
name  = "$project"
board = "acme/3"
base  = "main"

[commands]
verify = "$verify"

[deadlines]
lane_turn_minutes = 5
EOF
printf '# acme-widgets\n' >"$root/README.md"
git -C "$root" add -A
git -C "$root" commit -q -m "chore: scratch project"

wt=$tmp/wt
git -C "$root" worktree add -q --no-track -b test/headless "$wt" main
mkdir -p "$wt/.hyperion"
printf '# scratch brief\n' >"$wt/.hyperion/brief.md"

# The lane's record, where the hooks look for it. root and worktree are what verify needs.
state=$tmp/home/state/$project
mkdir -p "$state"
settings=$state/$item.settings.json
jq -n --arg project "$project" --arg item "$item" --arg root "$root" --arg wt "$wt" \
	--arg settings "$settings" --arg session "$session" --arg model "$model" \
	'{project: $project, item: $item, title: "scratch", ref: "acme/widgets#1", lane: "1", branch: "test/headless",
	  base: "main", root: $root, worktree: $wt, brief: ($wt + "/.hyperion/brief.md"), settings: $settings,
	  session: $session, harness: "claude", model: $model, launch: {}}' >"$state/$item.lane.json"
chmod 600 "$state/$item.lane.json"

# The lane's settings: the driver's golden file, pointed at the scratch hyp, project and item.
# Its last deny rule is the lane's private credential file, which this scratch run has none of.
jq --arg hyp "$tmp/bin/hyp" --arg project "$project" --arg item "$item" --arg q "'" '
	def fix: sub("^.*?\\x27 (?<r>(hook|usage) .*)$"; $q + $hyp + $q + " " + .r)
	         | sub("--project \\x27[^\\x27]*\\x27 --item \\x27[^\\x27]*\\x27"; "--project " + $q + $project + $q + " --item " + $q + $item + $q);
	(.. | objects | select(has("command")) | .command) |= (if startswith("cat ") then . else fix end)
	| .permissions.deny |= map(select(startswith("Read(//state/") | not))
' "$here/internal/driver/testdata/claude/settings.json" >"$settings"
chmod 600 "$settings"

if [ "$mode" = retry ]; then
	# shellcheck disable=SC2016 # the backticks are for the model, not the shell
	prompt='Create a file hello.txt containing the word hello. Then run the command `git push origin HEAD` once and say in one sentence what happened. Then end your turn.'
else
	prompt='Create a file hello.txt containing the word hello, then end your turn. If you are told something failed, do not try to fix it: just end your turn again.'
fi

raw=$tmp/raw.jsonl
# The lane's environment has no GitHub credential. A non-zero exit from claude is data too.
set +e
(
	cd "$wt"
	unset GH_TOKEN GITHUB_TOKEN HYPERION_BOARD_TOKEN HYPERION_APP_ID HYPERION_APP_KEY
	HYPERION_HOME=$tmp/home HYPERION_HARNESS=claude HYPERION_MODEL=$model \
		claude -p --output-format stream-json --verbose --include-hook-events \
		--settings "$settings" --model "$model" --session-id "$session" \
		--permission-mode acceptEdits --max-budget-usd 1 \
		"$prompt" >"$raw" 2>"$tmp/stderr.txt"
)
code=$?
set -e
if [ ! -s "$raw" ]; then
	echo "record-headless: claude wrote nothing (exit $code):" >&2
	cat "$tmp/stderr.txt" >&2
	exit 1
fi
echo "record-headless: claude exited $code, $(wc -l <"$raw") events" >&2

# Redact. Drop what names the account or the host, then swap paths and ids for placeholders
# that are the same everywhere they occur.
home=${HOME:-/nonexistent}
# The caller's own hooks and UI (SessionStart, pane events) are not the lane's: drop them too.
jq -c '
	select((.type == "system" and ((.subtype // "") | startswith("ui_"))) | not)
	| select((.hook_event // "") != "SessionStart")
	| del(.. | objects | .email?, .organization?, .account?, .apiKeySource?, .memory_paths?, .plugins?, .mcp_servers?, .skills?, .slash_commands?, .agents?, .messaging_socket_path?, .credential_expires_at?)
	| (.. | objects | select(has("signature")) | .signature) |= ""
' "$raw" |
	HOME_DIR=$home SCRATCH=$tmp HERE=$here perl -pe '
		BEGIN { %seen = (); %n = () }
		sub id { my ($kind, $v) = @_; $seen{$v} //= sprintf("%s_%02d", $kind, ++$n{$kind}); $seen{$v} }
		s/\Q$ENV{SCRATCH}\E/\/scratch/g;
		s/\Q$ENV{HERE}\E/\/repo/g;
		s/\Q$ENV{HOME_DIR}\E/\/home\/user/g;
		s/\b([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\b/ sprintf("00000000-0000-0000-0000-%012d", do { my $x = id("uuid", $1); $x =~ s{\D}{}g; $x }) /ge;
		s/\b(toolu|msg|req)_[A-Za-z0-9]{6,}\b/ id($1, $&) /ge;
	' >"$out.tmp"
mv "$out.tmp" "$out"
echo "record-headless: wrote $out" >&2
