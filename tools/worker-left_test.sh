#!/usr/bin/env bash
# Tests tools/worker-left.sh on a small repository of its own: what the deploy says of the browser's worker, by what
# changed since the live commit, whether this push changed it, and whether the gate is on.
set -euo pipefail
cd "$(dirname "$0")/.."
fail=0
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
mkdir "$d/tools"
cp tools/worker-left.sh "$d/tools/"
# parts.sh, for this repository: worker.txt is what the worker is built from.
cat >"$d/tools/parts.sh" <<'STUB'
git diff --name-only "$1" "$2" | grep -qx worker.txt && echo "worker worker.txt"
[[ ! -f broken ]]
STUB
cd "$d"
git init -q . && git config user.name t && git config user.email t@example.invalid && git config commit.gpgsign false
commit() { echo "$2" >"$1"; git add "$1"; git commit -qm "$2"; git rev-parse HEAD; }
first=$(commit other.txt one)
worker=$(commit worker.txt two)
last=$(commit other.txt three)
# want <name> <the line's beginning, or empty> <live> <gate> <parts lines>
want() {
	local got
	got=$(bash tools/worker-left.sh "$3" "$4" <<<"$5" 2>/dev/null) || got="exit $?"
	if [[ -z "$2" && -n "$got" || "$got" != "$2"* ]]; then printf 'FAIL %s:\n  got:  %s\n  want: %s\n' "$1" "$got" "$2"; fail=1; else echo "ok   $1"; fi
}
changed="worker worker.txt"
want "the live worker is what this commit builds: nothing" "" "$worker" on ""
want "the live commit itself: nothing" "" "$last" off ""
want "this push changed it, and its gate is on: said with this commit" "gate worker: live at ${first:0:12}; this commit's, ${last:0:12}," "$first" on "$changed"
want "an earlier push changed it: its own run holds it" "gate worker: live at ${first:0:12}; an earlier push" "$first" on "lambda x"
want "the gate is off: left" "left worker: live at ${first:0:12}, and what it's built from changed" "$first" off "$changed"
want "a live commit that isn't here is left, gate or not" "left worker: live at 0123456789ab, a commit" 0123456789abcdef0123456789abcdef01234567 on "$changed"
want "no commit reported, and this push changed it: left" "left worker: reports no commit" "" on "$changed"
want "no commit reported, and this push didn't: nothing" "" "" on "lambda x"
touch broken
want "a list that can't be read stops it, never \"nothing changed\"" "exit " "$worker" on ""
exit $fail
