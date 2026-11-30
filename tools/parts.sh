#!/usr/bin/env bash
# parts.sh <base> <head> prints the parts of planque that the commits base..head change, one per line,
# each with the paths that put it there:
#
#   lambda     planque itself (cmd/planque and what it imports). CI deploys its code.
#   config     deploy/aws.sh, which sets planque's configuration. Run by hand.
#   worker     the hosted browser worker (cmd/browserworker, its imports, deploy/browserworker/).
#   pay        the pay task and its proxy (cmd/paytask, cmd/payproxy, their imports, deploy/pay/).
#   fakeshop   the test shop (internal/fakes/cmd/fakeshop, its imports, and deploy/aws.sh, which
#              builds and deploys it with FAKESHOP=1: its role, policy and settings).
#   fakevendor the fake vendor (internal/fakes/cmd/fakevendor, its imports, and deploy/aws.sh with
#              FAKEVENDOR=1).
#
# internal/fakes/cmd/fakekiff isn't a part: FAKEKIFF=1 can deploy it, but no stand-in KIFF runs from
# main (the live check uses KIFF itself). Add it here the day one is deployed.
#
# A Go part is changed when a file in one of its packages' own directories changes (embedded files
# included), or go.mod or go.sum. Tests (*_test.go, testdata/) never ship, so they change no part.
# The package lists come from `go list -deps` at head, so a new import counts the day it lands.
#
# parts.sh --paths <part> prints the paths a part is built from, for `git log -- <paths>` (add
# ':(exclude)*_test.go' ':(exclude)**/testdata/**' there too).
set -euo pipefail
cd "$(dirname "$0")/.."

pkgdirs() {
	local root; root=$(pwd)
	go list -deps -f '{{if not .Standard}}{{.Dir}}{{end}}' "$@" | sed -n "s#^$root/##p" | sort -u
}

paths() {
	case "$1" in
	lambda) pkgdirs ./cmd/planque; printf '%s\n' go.mod go.sum ;;
	config) printf '%s\n' deploy/aws.sh ;;
	worker) pkgdirs ./cmd/browserworker; printf '%s\n' go.mod go.sum deploy/browserworker ;;
	pay) pkgdirs ./cmd/paytask ./cmd/payproxy; printf '%s\n' go.mod go.sum deploy/pay ;;
	fakeshop) pkgdirs ./internal/fakes/cmd/fakeshop; printf '%s\n' go.mod go.sum deploy/aws.sh ;;
	fakevendor) pkgdirs ./internal/fakes/cmd/fakevendor; printf '%s\n' go.mod go.sum deploy/aws.sh ;;
	*) echo "parts.sh: no part $1" >&2; return 2 ;;
	esac
}

PARTS=(lambda config worker pay fakeshop fakevendor)

if [[ "${1:-}" == --paths ]]; then
	paths "${2:?parts.sh --paths <part>}"
	exit 0
fi

base=${1:?usage: parts.sh <base> <head>}
head=${2:?usage: parts.sh <base> <head>}
changed=$(git diff --name-only "$base" "$head")
[[ -n "$changed" ]] || exit 0

# hits <part>: the changed files the part is built from. A package directory matches only the files
# directly in it (a sub-directory is its own package); a plain path matches itself or what's under it.
hits() {
	local p f
	local -a ps
	mapfile -t ps < <(paths "$1")
	while IFS= read -r f; do
		[[ "$f" == *_test.go || "$f" == */testdata/* ]] && continue
		for p in "${ps[@]}"; do
			if [[ "$f" == "$p" || "$f" == "$p"/* && ( -f "$p" || "$p" == deploy/* ) ]] ||
				[[ "$(dirname "$f")" == "$p" ]]; then
				echo "$f"
				break
			fi
		done
	done <<<"$changed"
}

for part in "${PARTS[@]}"; do
	h=$(hits "$part")
	[[ -z "$h" ]] || echo "$part $(echo "$h" | sort -u | tr '\n' ' ' | sed 's/ $//')"
done
