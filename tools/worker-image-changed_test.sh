#!/usr/bin/env bash
# Tests tools/worker-image-changed.sh in a throwaway worktree of this checkout: each case commits one change
# on top of HEAD and checks the build=yes or build=no the script writes for a push from HEAD.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$(pwd)
tmp=$(mktemp -d)
wt="$tmp/wt"
git worktree add --quiet --detach "$wt" HEAD
trap 'git -C "$root" worktree remove --force "$wt" >/dev/null 2>&1; rm -rf "$tmp"' EXIT
start=$(git -C "$wt" rev-parse HEAD)
fail=0

# want <yes|no> <name> <event> <before> [base_ref]: runs the script in the worktree and checks its answer.
want() {
	local got
	: >"$tmp/out"
	(cd "$wt" && GITHUB_OUTPUT="$tmp/out" EVENT="$3" BEFORE="$4" BASE_REF="${5:-}" bash tools/worker-image-changed.sh >/dev/null)
	got=$(sed -n 's/^build=//p' "$tmp/out")
	if [[ "$got" != "$1" ]]; then echo "FAIL $2: build=$got, want $1"; fail=1; else echo "ok   $2"; fi
}

# change <path> [delete]: commits one change on top of the case's start, and leaves the worktree there.
change() {
	git -C "$wt" checkout --quiet --detach "$start"
	if [[ "${2:-}" == delete ]]; then git -C "$wt" rm --quiet "$1"
	elif [[ "$1" == *.go && ! -e "$wt/$1" ]]; then
		mkdir -p "$wt/$(dirname "$1")"; echo "package $(basename "$(dirname "$1")")" >"$wt/$1"; git -C "$wt" add "$1"
	else mkdir -p "$wt/$(dirname "$1")"; echo "// a change" >>"$wt/$1"; git -C "$wt" add "$1"; fi
	git -C "$wt" -c user.name=t -c user.email=t@example.invalid commit --quiet --no-verify -m "case: $1"
}

change README.md;                                 want no  "a change the worker isn't built from"        push "$start"
change internal/browserworker/zz_case.go;         want yes "a new file in a worker package"               push "$start"
change internal/browserworker/zz_case_test.go;    want no  "a test file in a worker package"              push "$start"
change internal/browser/browser.go;               want yes "a package the worker imports"                 push "$start"
change deploy/browserworker/Dockerfile;           want yes "the image's Dockerfile"                       push "$start"
change go.sum;                                    want yes "go.sum"                                       push "$start"
change internal/browserworker/tree.go delete;     want yes "a worker file deleted"                        push "$start"
change .github/workflows/ci.yml;                  want yes "the workflow itself"                          push "$start"
change tools/worker-image-changed.sh;             want yes "this script"                                  push "$start"
change README.md;                                 want yes "a push with no previous commit"               push 0000000000000000000000000000000000000000
change README.md;                                 want yes "a push with no BEFORE"                        push ""
change README.md;                                 want yes "a base this checkout doesn't have"            push 1111111111111111111111111111111111111111
change README.md;                                 want yes "an event with no base"                        schedule "$start"
change README.md;                                 want yes "a target branch that can't be fetched"        pull_request "" no-such-branch-for-this-test
exit $fail
