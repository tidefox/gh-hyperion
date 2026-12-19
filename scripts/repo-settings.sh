#!/usr/bin/env bash
# Checks the GitHub settings that git cannot hold (docs/adr/0002-repo-governance.md).
# The main ruleset it expects is .github/rulesets/main.json. Reads only; changes nothing.
# Run it as the owner, in your own shell: most of these need admin to read, a setting that
# cannot be read counts as a failure, and an agent session's gh is not the owner.
#
#   HYPERION_APP_ID=... HYPERION_APP_KEY=... scripts/repo-settings.sh [owner/repo]
#
# Needs gh, jq and Go. Bots come from .github/hyperion-bots.txt
# (<id>+<login>@users.noreply.github.com); a GitHub App among them is checked with its key.
set -euo pipefail

root=$(git rev-parse --show-toplevel)
repo=${1:-$(gh repo view --json nameWithOwner -q .nameWithOwner)}
branch=main
checks=(test gitleaks attribution commits govulncheck zizmor)

failed=0
ok() { printf 'ok    %s\n' "$1"; }
bad() { printf 'FAIL  %s\n' "$1"; failed=1; }
# want <label> <jq filter that yields true when the setting is right> <json>
want() {
	if [ -n "$3" ] && jq -e "$2" <<<"$3" >/dev/null 2>&1; then ok "$1"; else bad "$1"; fi
}
get() { gh api "repos/$repo$1" 2>/dev/null || true; }

echo "repo-settings: $repo, read as $(gh api user --jq .login 2>/dev/null || echo '(no gh login)')"

r=$(get "")
want "merge: squash only" \
	'.allow_squash_merge == true and .allow_rebase_merge == false and .allow_merge_commit == false' "$r"
want "merge: squash commit uses pull request title and commit details (PR_TITLE + COMMIT_MESSAGES)" \
	'.squash_merge_commit_title == "PR_TITLE" and .squash_merge_commit_message == "COMMIT_MESSAGES"' "$r"
want "merge: head branch deleted after merge" '.delete_branch_on_merge == true' "$r"
want "secret scanning on" '.security_and_analysis.secret_scanning.status == "enabled"' "$r"
want "secret scanning push protection on" \
	'.security_and_analysis.secret_scanning_push_protection.status == "enabled"' "$r"
want "private vulnerability reporting on" '.enabled == true' "$(get /private-vulnerability-reporting)"

# Rules in force on main, from every ruleset that targets it.
rules=$(get "/rules/branches/$branch")
want "$branch: pull request required, 1+ approval, stale approvals dismissed, code owner review" \
	'any(.[]; .type == "pull_request" and .parameters.required_approving_review_count >= 1
		and .parameters.dismiss_stale_reviews_on_push and .parameters.require_code_owner_review)' "$rules"
want "$branch: pull request merged by squash only, threads resolved" \
	'any(.[]; .type == "pull_request" and .parameters.allowed_merge_methods == ["squash"]
		and .parameters.required_review_thread_resolution)' "$rules"
want "$branch: may merge behind $branch, without a rerun (ADR 0015)" \
	'any(.[]; .type == "required_status_checks" and .parameters.strict_required_status_checks_policy == false)' "$rules"
want "$branch: linear history" 'any(.[]; .type == "required_linear_history")' "$rules"
want "$branch: no force push" 'any(.[]; .type == "non_fast_forward")' "$rules"
want "$branch: no deletion" 'any(.[]; .type == "deletion")' "$rules"
for c in "${checks[@]}"; do
	# integration_id 15368 is GitHub Actions: a status the bot posts by hand does not count.
	want "$branch: required check $c, from GitHub Actions" \
		"any(.[]; .type == \"required_status_checks\"
			and any(.parameters.required_status_checks[]; .context == \"$c\" and .integration_id == 15368))" "$rules"
done

# Only the admin role (RepositoryRole 5) may bypass a ruleset on main.
ids=$(jq -r '[.[].ruleset_id] | unique | .[]' <<<"${rules:-[]}" 2>/dev/null || true)
if [ -z "$ids" ]; then
	bad "$branch: bypass list only the admin role (no ruleset)"
fi
for id in $ids; do
	want "ruleset $id: bypass list only the admin role" \
		'.bypass_actors != null and all(.bypass_actors[]; .actor_type == "RepositoryRole" and .actor_id == 5)' \
		"$(get "/rulesets/$id")"
done

# Actions.
want "actions: pinned SHAs required" '.sha_pinning_required == true' "$(get /actions/permissions)"
want "actions: GITHUB_TOKEN read-only by default, cannot approve PRs" \
	'.default_workflow_permissions == "read" and .can_approve_pull_request_reviews == false' \
	"$(get /actions/permissions/workflow)"
want "actions: fork PRs from all outside contributors need approval" \
	'.approval_policy == "all_external_contributors"' \
	"$(get /actions/permissions/fork-pr-contributor-approval)"

# Bots hold no more than they need (ADR 0003). A GitHub App (<slug>[bot]) is no collaborator,
# and only the App can read its own installation: `hyp app check` does, with the App's key
# (HYPERION_APP_ID, HYPERION_APP_KEY, as for hyp push). Selected repositories only, and
# neither workflows nor administration. A bot user holds the write role, never more.
logins=$(sed -n 's/#.*//; s/^[[:space:]]*[0-9]*+\([^@[:space:]]*\)@users\.noreply\.github\.com.*/\1/p' \
	"$root/.github/hyperion-bots.txt")
for login in $logins; do
	case $login in
	*'[bot]')
		(cd "$root" && go run ./cmd/gh-hyperion app check --slug "${login%'[bot]'}") || failed=1
		;;
	*)
		want "bot $login: role is write" '.role_name == "write"' "$(get "/collaborators/$login/permission")"
		;;
	esac
done
if [ "$failed" -ne 0 ]; then
	echo "repo-settings: FAILED" >&2
	exit 1
fi
echo "repo-settings: ok"
