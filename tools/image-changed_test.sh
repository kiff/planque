#!/usr/bin/env bash
# Tests tools/image-changed.sh in a throwaway worktree of this checkout: each case commits one change
# on top of HEAD and checks the build=yes or build=no the script writes for a push from HEAD, or for a pull
# request whose target is a ref of this repository, fetched from "." (no network, and it works in a shallow clone).
set -euo pipefail
cd "$(dirname "$0")/.."
root=$(pwd)
tmp=$(mktemp -d)
wt="$tmp/wt"
git worktree add --quiet --detach "$wt" HEAD
trap 'git -C "$root" worktree remove --force "$wt" >/dev/null 2>&1; git -C "$root" update-ref -d "$tref" 2>/dev/null; rm -rf "$tmp"' EXIT
start=$(git -C "$wt" rev-parse HEAD)
tref="refs/worker-image-test/target-$$"
fail=0

# want <yes|no> <name> <event> <before> [base_ref]: runs the script in the worktree and checks its answer, for the
# worker unless PART says pay.
want() {
	local got
	: >"$tmp/out"
	(cd "$wt" && GITHUB_OUTPUT="$tmp/out" EVENT="$3" BEFORE="$4" BASE_REF="${5:-}" REMOTE=. bash tools/image-changed.sh "${PART:-worker}" >/dev/null)
	got=$(sed -n 's/^build=//p' "$tmp/out")
	if [[ "$got" != "$1" ]]; then echo "FAIL $2: build=$got, want $1"; fail=1; else echo "ok   $2"; fi
}

# target [path]: the pull request's target ($tref): the case's start, or the start with
# one change of its own to <path> (a target that moved on after the branch was cut).
target() {
	if [[ -z "${1:-}" ]]; then git -C "$wt" update-ref "$tref" "$start"; return; fi
	git -C "$wt" checkout --quiet --detach "$start"
	mkdir -p "$wt/$(dirname "$1")"; echo "// the target's change" >>"$wt/$1"; git -C "$wt" add "$1"
	git -C "$wt" -c user.name=t -c user.email=t@example.invalid commit --quiet --no-verify -m "target: $1"
	git -C "$wt" update-ref "$tref" HEAD
}

# change <path> [delete]: commits one change on top of the case's start, and leaves the worktree there.
change() {
	git -C "$wt" checkout --quiet --detach "$start"
	if [[ "${2:-}" == delete ]]; then git -C "$wt" rm --quiet "$1"
	elif [[ "$1" == *.go && ! -e "$wt/$1" ]]; then
		mkdir -p "$wt/$(dirname "$1")"; echo "package $(basename "$(dirname "$1")")" >"$wt/$1"; git -C "$wt" add "$1"
	elif [[ "$1" == *.sh ]]; then echo "# a change" >>"$wt/$1"; git -C "$wt" add "$1"
	else mkdir -p "$wt/$(dirname "$1")"; echo "// a change" >>"$wt/$1"; git -C "$wt" add "$1"; fi
	git -C "$wt" -c user.name=t -c user.email=t@example.invalid commit --quiet --no-verify -m "case: $1"
}

# module <sed expression>: go.mod was otherwise in the commit before ($old), and is as it stands in the worktree, so
# `go list` only ever reads the real one.
module() {
	git -C "$wt" checkout --quiet --detach "$start"
	sed -i.bak "$1" "$wt/go.mod" && rm "$wt/go.mod.bak"
	git -C "$wt" -c user.name=t -c user.email=t@example.invalid commit --quiet --no-verify -am "before: go.mod"
	old=$(git -C "$wt" rev-parse HEAD)
	git -C "$wt" checkout --quiet "$start" -- go.mod
	git -C "$wt" -c user.name=t -c user.email=t@example.invalid commit --quiet --no-verify -am "case: go.mod"
}

change README.md;                                 want no  "a change the worker isn't built from"        push "$start"
change internal/browserworker/zz_case.go;         want yes "a new file in a worker package"               push "$start"
change internal/browserworker/zz_case_test.go;    want no  "a test file in a worker package"              push "$start"
change internal/browser/browser.go;               want yes "a package the worker imports"                 push "$start"
change deploy/browserworker/Dockerfile;           want yes "the image's Dockerfile"                       push "$start"
change deploy/pay/Dockerfile.task;                PART=pay want yes "pay: the task image's Dockerfile"       push "$start"
change internal/payproxy/zz_case.go;              PART=pay want yes "pay: a new file in a package of the proxy"  push "$start"
change deploy/browserworker/Dockerfile;           PART=pay want no  "pay: the worker's Dockerfile"           push "$start"
change deploy/pay/Dockerfile.task;                want no  "the pay task's Dockerfile"                      push "$start"
change go.sum;                                    want no  "go.sum alone"                                   push "$start"
module 's#^\(.*golang.org/x/net\) v.*#\1 v0.1.0#';  want yes "a module in the worker's program"            push "$old"
module 's#^\(.*kiff/cloud/contract\) v.*#\1 v0.0.1#'; want no  "a module that is in planque alone"           push "$old"
module 's#^go 1.*#go 1.25.1#';                    want yes "the Go version"                               push "$old"
change internal/browserworker/tree.go delete;     want yes "a worker file deleted"                        push "$start"
broken="$tmp/broken"; mkdir "$broken"; printf '#!/bin/sh\nexit 1\n' >"$broken/go"; chmod +x "$broken/go"
change README.md;  PATH="$broken:$PATH"            want yes "a package list that can't be read"            push "$start"
halfway="$tmp/halfway"; mkdir "$halfway"; printf '#!/bin/sh\ncase "$*" in *.Module*) exit 1 ;; esac\nexec "%s" "$@"\n' "$(command -v go)" >"$halfway/go"; chmod +x "$halfway/go"
module 's#^\(.*kiff/cloud/contract\) v.*#\1 v0.0.1#'; PATH="$halfway:$PATH" want yes "a module list that can't be read" push "$old"
change .github/workflows/ci.yml;                  want yes "the workflow itself"                          push "$start"
change tools/image-changed.sh;             want yes "this script"                                  push "$start"
change tools/parts.sh;                            want yes "the script that lists what the worker is built from" push "$start"
change README.md;                                 want yes "a push with no previous commit"               push 0000000000000000000000000000000000000000
change README.md;                                 want yes "a push with no BEFORE"                        push ""
change README.md;                                 want yes "a base this checkout doesn't have"            push 1111111111111111111111111111111111111111
change README.md;                                 want yes "an event with no base"                        schedule "$start"
change README.md;                                 want yes "a target branch that can't be fetched"        pull_request "" no-such-branch-for-this-test
# A pull request: compared with its merge base with the target, never with HEAD or with the target's tip.
target;                                   change internal/browserworker/zz_case.go; want yes "a pull request touching the worker"              pull_request "" "$tref"
target;                                   change README.md;                         want no  "a pull request the worker isn't built from"      pull_request "" "$tref"
target internal/browserworker/zz_case.go; change README.md;                         want no  "its target moved on in the worker"                pull_request "" "$tref"
target README.md;                         change internal/browserworker/zz_case.go; want yes "a worker change, its target moved on elsewhere"  pull_request "" "$tref"
exit $fail
