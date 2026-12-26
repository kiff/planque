#!/usr/bin/env bash
# image-changed.sh <worker|pay>: whether CI builds and checks that part's images for this change: the browser
# worker's, or the pay task's and its proxy's. It writes build=yes or build=no to $GITHUB_OUTPUT (stdout when unset) and prints why.
#
# The base: a pull request's merge base with its target (BASE_REF), a push's previous main (BEFORE), or,
# for a run by hand, the merge base with BASE_REF. It builds when the change touches a path the part is
# built from (tools/parts.sh: its packages, the modules in its programs, its folder in deploy/), this script, or
# the workflow that runs it. It fails closed: no base, a base it can't read, or a diff that fails, builds.
# REMOTE names where the target is fetched from (origin; the tests fetch a ref of this repository, ".").
set -uo pipefail
cd "$(dirname "$0")/.."
part=${1:-}
[[ "$part" == worker || "$part" == pay ]] || { echo "usage: image-changed.sh <worker|pay>" >&2; exit 2; }

out=${GITHUB_OUTPUT:-/dev/stdout}
build() { echo "build=yes" >>"$out"; echo "$part: its images are built: $1"; exit 0; }

base=""
case "${EVENT:-}" in
push)
	base=${BEFORE:-}
	if [[ -z "$base" || "$base" =~ ^0+$ ]]; then build "no previous commit for this push"; fi
	;;
pull_request | workflow_dispatch)
	ref=${BASE_REF:-main} remote=${REMOTE:-origin}
	git fetch --quiet --no-tags "$remote" "$ref" 2>/dev/null || build "$remote/$ref couldn't be fetched"
	base=$(git merge-base HEAD FETCH_HEAD 2>/dev/null) || build "no merge base with $remote/$ref"
	;;
*) build "event ${EVENT:-none}: no base to compare" ;;
esac
git cat-file -e "$base^{commit}" 2>/dev/null || build "base ${base:0:7} isn't in this checkout"

changed=$(git diff --name-only "$base" HEAD) || build "the diff from ${base:0:7} failed"
if grep -qxE '\.github/workflows/ci\.yml|tools/image-changed\.sh|tools/parts\.sh' <<<"$changed"; then
	build "the workflow or the scripts that decide it changed"
fi
parts=$(bash tools/parts.sh "$base" HEAD) || build "tools/parts.sh failed"
if grep -q "^$part " <<<"$parts"; then
	build "$(grep "^$part " <<<"$parts")"
fi
echo "build=no" >>"$out"
echo "$part: its images aren't built: nothing they're built from changed since ${base:0:7}"
