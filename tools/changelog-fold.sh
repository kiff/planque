#!/usr/bin/env bash
# Gathers changes/*.md into CHANGELOG.md, under Unreleased, newest first, and removes them (changes/README.md).
set -euo pipefail
cd "${1:-$(dirname "$0")/..}"
grep -qx '## Unreleased' CHANGELOG.md || { echo "CHANGELOG.md has no '## Unreleased' heading" >&2; exit 1; }
new=$(mktemp)
trap 'rm -f "$new"' EXIT
files=$(git ls-files 'changes/*.md' | grep -vx 'changes/README.md' || true)
[ -n "$files" ] || { echo "nothing to gather"; exit 0; }
while read -r f; do
  echo "$(git log --diff-filter=A --format=%ct -1 -- "$f") $f"
done <<< "$files" | sort -k1,1nr -k2 | cut -d' ' -f2- | while read -r f; do
  sed -e '/^[[:space:]]*$/d' "$f"
done > "$new"
awk -v new="$new" '{ print } $0 == "## Unreleased" && !done { print ""; while ((getline l < new) > 0) print l; getline; if ($0 != "") print; done = 1 }' CHANGELOG.md > "$new.log"
while read -r f; do git rm -q -- "$f"; done <<< "$files"
mv "$new.log" CHANGELOG.md
echo "gathered $(wc -l <<< "$files")"
