#!/usr/bin/env bash
# Make this repository's agent skills usable in every project on this machine, in any
# harness that reads the Agent Skills format (a folder with SKILL.md: name and description
# in YAML frontmatter, then markdown).
#
# The skills live once, in .agents/skills/ here. This links each into the shared user
# folder ~/.agents/skills/, which Codex and other Agent Skills tools read, and points the
# harnesses with their own folder at it:
#   Claude Code   ~/.claude/skills/<name> -> ~/.agents/skills/<name>
#   Antigravity   ~/.gemini/config/skills.json gains an entry for ~/.agents/skills
#   Codex         reads ~/.agents/skills itself
# Links follow the checkout, so a pull updates every harness. It never replaces a file or a
# link it did not make; it says so and stops instead.
#
# Usage: scripts/install-skills.sh [--uninstall]
set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd -P)"
src="$repo/.agents/skills"
shared="${AGENT_SKILLS_HOME:-$HOME/.agents/skills}"
claude="${CLAUDE_CONFIG_DIR:-$HOME/.claude}/skills"
agy="$HOME/.gemini/config/skills.json"

link() { # link <path> <target>
  local path="$1" target="$2"
  if [[ -L "$path" ]]; then
    [[ "$(readlink "$path")" == "$target" ]] && { echo "ok      $path"; return; }
    echo "refuse  $path links to $(readlink "$path"), not $target; move it first" >&2
    exit 2
  fi
  [[ -e "$path" ]] && { echo "refuse  $path exists and is not a link; move it first" >&2; exit 2; }
  mkdir -p "$(dirname "$path")"
  ln -s "$target" "$path"
  echo "linked  $path -> $target"
}

unlink_ours() { # unlink_ours <path> <target>
  if [[ -L "$1" && "$(readlink "$1")" == "$2" ]]; then rm "$1" && echo "removed $1"; fi
}

agy_entry() { # agy_entry add|remove
  [[ "$1" == remove && ! -f "$agy" ]] && return
  mkdir -p "$(dirname "$agy")"
  python3 - "$agy" "$shared" "$1" <<'EOF'
import json, os, sys
path, shared, act = sys.argv[1:]
d = json.load(open(path)) if os.path.exists(path) else {}
entries = d.setdefault("entries", [])
have = [e for e in entries if os.path.expanduser(e.get("path", "")) == shared]
if act == "add" and not have:
    entries.append({"path": shared})
    print("added   " + shared + " to " + path)
elif act == "remove" and have:
    d["entries"] = [e for e in entries if e not in have]
    print("removed " + shared + " from " + path)
else:
    print("ok      " + path)
    sys.exit(0)
with open(path, "w") as f:
    json.dump(d, f, indent=2)
    f.write("\n")
EOF
}

for dir in "$src"/*/; do
  name="$(basename "$dir")"
  [[ -f "$dir/SKILL.md" ]] || continue
  if [[ "${1:-}" == --uninstall ]]; then
    unlink_ours "$claude/$name" "$shared/$name"
    unlink_ours "$shared/$name" "$src/$name"
  else
    link "$shared/$name" "$src/$name"
    link "$claude/$name" "$shared/$name"
  fi
done
if [[ "${1:-}" == --uninstall ]]; then agy_entry remove; else agy_entry add; fi
