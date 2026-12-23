#!/bin/sh
# Writes THIRD_PARTY_NOTICES.md: every module built into gh-hyperion, on any platform it is built
# for, with its licence text (docs/adr/0033-ui-libraries.md). It fails on a module with no
# licence file, or one whose licence is not a permissive one. With --check it writes nothing and
# fails when the file is not up to date.
set -eu
export LC_ALL=C # one order on every machine
cd "$(dirname "$0")/.."
out=THIRD_PARTY_NOTICES.md
new=$(mktemp)
trap 'rm -f "$new" "$new.mods"' EXIT

for os in linux darwin windows; do
	GOOS=$os go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/gh-hyperion
done | sort -u >"$new.mods"

{
	echo "# Third-party notices"
	echo
	echo "The \`gh-hyperion\` binary contains these modules. \`scripts/notices.sh\` writes this file."
} >"$new"
while read -r path version dir; do
	file=$(find "$dir" -maxdepth 1 -type f \( -iname 'LICEN[SC]E*' -o -iname 'COPYING*' \) | sort | head -n 1)
	if [ -z "$file" ]; then
		echo "notices: $path has no licence file" >&2
		exit 1
	fi
	if grep -q 'Apache License' "$file"; then
		kind=Apache-2.0
	elif grep -q 'Permission is hereby granted, free of charge' "$file"; then
		kind=MIT
	elif grep -q 'Redistribution and use in source and binary forms' "$file"; then
		kind=BSD
	elif grep -q 'Permission to use, copy, modify, and/or distribute' "$file"; then
		kind=ISC
	else
		echo "notices: the licence of $path is not a known permissive one: $file" >&2
		exit 1
	fi
	printf '\n## %s %s (%s)\n\n```text\n' "$path" "$version" "$kind" >>"$new"
	sed 's/[[:space:]]*$//' "$file" >>"$new"
	printf '```\n' >>"$new"
done <"$new.mods"

if [ "${1:-}" = --check ]; then
	if ! cmp -s "$new" "$out"; then
		echo "notices: $out is not up to date; run scripts/notices.sh" >&2
		exit 1
	fi
	exit 0
fi
cat "$new" >"$out"
