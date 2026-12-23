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
# included), or when go.mod changes a module that is in its program, or anything but a module: the Go
# version, a replace. A module that isn't in it (KIFF's contract, in planque alone) changes none of its
# bytes, and go.sum only checks what go.mod names. Tests (*_test.go, testdata/) never ship, so they
# change no part. The lists come from `go list -deps` at head, so a new import counts the day it lands.
set -euo pipefail
cd "$(dirname "$0")/.."

# programs <part>: the Go programs it is.
programs() {
	case "$1" in
	lambda) echo ./cmd/planque ;;
	worker) echo ./cmd/browserworker ;;
	pay) echo ./cmd/paytask ./cmd/payproxy ;;
	fakeshop) echo ./internal/fakes/cmd/fakeshop ;;
	fakevendor) echo ./internal/fakes/cmd/fakevendor ;;
	esac
}

pkgdirs() {
	local root; root=$(pwd)
	go list -deps -f '{{if not .Standard}}{{.Dir}}{{end}}' "$@" | sed -n "s#^$root/##p" | sort -u
}

paths() {
	case "$1" in
	lambda) pkgdirs $(programs lambda) ;;
	config) printf '%s\n' deploy/aws.sh ;;
	worker) pkgdirs $(programs worker) && printf '%s\n' deploy/browserworker ;;
	pay) pkgdirs $(programs pay) && printf '%s\n' deploy/pay ;;
	fakeshop) pkgdirs $(programs fakeshop) && printf '%s\n' deploy/aws.sh ;;
	fakevendor) pkgdirs $(programs fakevendor) && printf '%s\n' deploy/aws.sh ;;
	*) echo "parts.sh: no part $1" >&2; return 2 ;;
	esac
}

PARTS=(lambda config worker pay fakeshop fakevendor)

base=${1:?usage: parts.sh <base> <head>}
head=${2:?usage: parts.sh <base> <head>}
changed=$(git diff --name-only "$base" "$head")
[[ -n "$changed" ]] || exit 0

# modules: what go.mod changes, one per line: a module's path, or "all" for any line that isn't one module's.
modules=$(git diff -U0 "$base" "$head" -- go.mod | sed -n 's/^[+-]\([^+-].*\)$/\1/p' | awk '
	{ sub(/\/\/.*/, "") } $1 == "require" { sub(/^require[ \t]*/, "") } $1 == "(" || $1 == ")" || NF == 0 { next }
	NF == 2 && $1 ~ /^[a-z0-9.-]+\.[a-z]+\// && $2 ~ /^v[0-9]/ { print $1; next } { print "all" }' | sort -u)

# modhit <part>: whether go.mod changes the part.
modhit() {
	local progs in
	progs=$(programs "$1")
	[[ -n "$progs" && -n "$modules" ]] || return 1
	# shellcheck disable=SC2086 # one or two programs
	in=$(go list -deps -f '{{with .Module}}{{if not .Main}}{{.Path}}{{end}}{{end}}' $progs) || exit 1
	grep -qxF -e all -f <(printf '%s\n' "$in" | sed '/^$/d') <<<"$modules"
}

# hits <part>: the changed files the part is built from. A package directory matches only the files
# directly in it (a sub-directory is its own package); a plain path matches itself or what's under it.
hits() {
	local p f
	local -a ps
	p=$(paths "$1") || exit 1 # a list that can't be read is no answer: never "nothing changed"
	mapfile -t ps <<<"$p"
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
	if modhit "$1"; then echo go.mod; fi
}

for part in "${PARTS[@]}"; do
	h=$(hits "$part")
	[[ -z "$h" ]] || echo "$part $(echo "$h" | sort -u | tr '\n' ' ' | sed 's/ $//')"
done
