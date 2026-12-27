#!/usr/bin/env bash
# test-shard.sh [--list] <shard> runs one of CI's test shards, with -race (but for the timed tests of rest, below):
#
#   planque/<i>/<n>  internal/planque's tests whose place in `go test -list` is i, counting modulo n
#   browserworker    internal/browserworker
#   rest             every other package
#
# Together the shards run every test once: internal/planque, the slowest package by far, is split
# by place, and both lists come from `go list` at this commit, so a new test or package lands in a
# shard the day it's added. --list prints what a shard runs (test names, or packages) and runs
# nothing; CI's checks compare the planque shards' lists with the whole one.
set -euo pipefail

list=""
if [[ "${1:-}" == --list ]]; then list=1; shift; fi
shard=${1:-}
mod=$(go list -m)
planque="$mod/internal/planque"
worker="$mod/internal/browserworker"

case "$shard" in
  planque/*/*)
    IFS=/ read -r _ i n <<<"$shard"
    if [[ ! "$i" =~ ^[0-9]+$ || ! "$n" =~ ^[1-9][0-9]*$ ]] || (( i >= n )); then
      echo "not a shard: $shard (planque/<i>/<n>, with i below n)" >&2; exit 2
    fi
    names=$(go test -list . "$planque" | grep -E '^(Test|Example|Fuzz)' | awk -v i="$i" -v n="$n" '(NR - 1) % n == i')
    if [[ -z "$names" ]]; then echo "shard $shard has no tests" >&2; exit 1; fi
    if [[ -n "$list" ]]; then printf '%s\n' "$names"; exit 0; fi
    go test -race -run "^($(paste -sd'|' <<<"$names"))\$" "$planque"
    ;;
  browserworker)
    if [[ -n "$list" ]]; then echo "$worker"; exit 0; fi
    go test -race "$worker"
    ;;
  rest)
    pkgs=$(go list ./... | grep -vxF -e "$planque" -e "$worker")
    if [[ -n "$list" ]]; then printf '%s\n' "$pkgs"; exit 0; fi
    # The tests named "…Linear…" time one pass over a million characters. That pass runs on one goroutine, so -race can
    # find nothing in it and takes ten times as long: they run without it, and every other test with it. Which packages
    # have one is read here, so a new one is run the day it's added.
    linear='^Test.*Linear'
    timed=$(for p in $pkgs; do
      if grep -qsE '^func Test[A-Za-z0-9_]*Linear' "$(go list -f '{{.Dir}}' "$p")"/*_test.go; then echo "$p"; fi
    done)
    # shellcheck disable=SC2086 # one package a word
    go test -race -skip "$linear" $pkgs
    # shellcheck disable=SC2086 # one package a word
    if [[ -n "$timed" ]]; then go test -run "$linear" $timed; fi
    ;;
  *)
    echo "usage: tools/test-shard.sh [--list] planque/<i>/<n>|browserworker|rest" >&2; exit 2 ;;
esac
