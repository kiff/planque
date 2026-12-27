#!/usr/bin/env bash
# Tests tools/worker-onward.sh and tools/on-main.sh: a roll goes to the live commit or a newer one on main, and to no other.
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/worker-onward.sh
fail=0
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
cd "$d"
git init -q . && git config user.name t && git config user.email t@example.invalid && git config commit.gpgsign false
commit() { git commit -q --allow-empty -m "$1"; git rev-parse HEAD; }
old=$(commit one)
new=$(commit two)
git checkout -q --detach "$old"
aside=$(commit aside)
git checkout -q --detach "$new"
unmerged=$(commit unmerged)
git update-ref refs/remotes/origin/main "$new"
want() { # want <name> <passes|refused> <commit> <live>
	local got=passes
	bash "$script" "$3" "$4" >/dev/null 2>&1 || got=refused
	if [[ "$got" != "$2" ]]; then echo "FAIL $1: $got, want $2"; fail=1; else echo "ok   $1"; fi
}
want "a newer one" passes "$new" "$old"
want "the live one again" passes "$new" "$new"
want "the live one by its short name" passes "$new" "${old:0:12}"
want "an older one" refused "$old" "$new"
want "a live one that's beside it" refused "$new" "$aside"
want "a worker that reports none" passes "$old" ""
want "a live commit that isn't here" refused "$new" 0123456789abcdef0123456789abcdef01234567
want "a live commit that isn't one" refused "$new" "main; true"
want "a commit that isn't one" refused main "$old"
want "a newer one that was never merged" refused "$unmerged" "$old"
want "one that was never merged, with no live commit to hold it against" refused "$unmerged" ""
git update-ref -d refs/remotes/origin/main
want "a checkout that has no main" refused "$new" "$old"
exit $fail
