#!/usr/bin/env bash
# worker-image-changed.sh: whether CI builds and checks the browser worker's image for this change. It
# writes build=yes or build=no to $GITHUB_OUTPUT (stdout when unset) and prints why.
#
# The base: a pull request's merge base with its target (BASE_REF), a push's previous main (BEFORE), or,
# for a run by hand, the merge base with BASE_REF. It builds when the change touches a path the worker is
# built from (tools/parts.sh worker: its packages, the modules in its program, deploy/browserworker/), this script, or
# the workflow that runs it. It fails closed: no base, a base it can't read, or a diff that fails, builds.
# REMOTE names where the target is fetched from (origin; the tests fetch a ref of this repository, ".").
set -uo pipefail
cd "$(dirname "$0")/.."

out=${GITHUB_OUTPUT:-/dev/stdout}
build() { echo "build=yes" >>"$out"; echo "the worker's image is built: $1"; exit 0; }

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
if grep -qxE '\.github/workflows/ci\.yml|tools/worker-image-changed\.sh|tools/parts\.sh' <<<"$changed"; then
	build "the workflow or the scripts that decide it changed"
fi
parts=$(bash tools/parts.sh "$base" HEAD) || build "tools/parts.sh failed"
if grep -q '^worker ' <<<"$parts"; then
	build "$(grep '^worker ' <<<"$parts")"
fi
echo "build=no" >>"$out"
echo "the worker's image isn't built: nothing it's built from changed since ${base:0:7}"
