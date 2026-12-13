#!/usr/bin/env bash
# planque's copy of KIFF's class tables (internal/connector/kiffclasses) is
# KIFF's own, or behind it for under WINDOW_HOURS: red once a change to KIFF's
# tables on cloud's main has waited longer, so a missed re-pin can't sit
# quietly. The tables are compared byte for byte, not by commit: a later cloud
# commit that leaves them alone isn't a lag.
#
# On the re-pin's own branch (repin/kiff-classes) the copy is checked against
# cloud at the commit its SOURCE names instead: it is the fix, so it passes
# when it is that commit's tables exactly.
#
# Env: GH_TOKEN (read-only, for cloud's public commit list), HEAD_REF (the
# branch checked), WINDOW_HOURS (24), CLOUD (a checkout to use, for tests),
# NOW (seconds since the epoch, for tests).
set -euo pipefail
window=${WINDOW_HOURS:-24}
copy=internal/connector/kiffclasses
pinned=$(awk '{print $4}' "$copy/SOURCE")
bin=$(mktemp -d)/kiffrepin
go build -o "$bin" ./cmd/kiffrepin
tables() { "$bin" check -from "$1/gateway/internal/gateway/classes" -to "$copy"; }

if [ "${HEAD_REF:-}" = repin/kiff-classes ]; then
  dir=${CLOUD:-$(mktemp -d)/cloud}
  [ -n "${CLOUD:-}" ] || bash tools/kiff-cloud-tables.sh "$dir" "$pinned" >/dev/null
  if diff=$(tables "$dir"); then
    echo "the re-pin's copy is cloud $pinned's tables, byte for byte"
    exit 0
  fi
  echo "::error::the re-pin's copy differs from cloud $pinned's tables: $diff"
  exit 1
fi

dir=${CLOUD:-$(mktemp -d)/cloud}
[ -n "${CLOUD:-}" ] || bash tools/kiff-cloud-tables.sh "$dir" >/dev/null
if diff=$(tables "$dir"); then
  echo "planque's copy is KIFF's tables on cloud's main"
  exit 0
fi
# How long the copy has been behind: from the oldest change to KIFF's tables on
# cloud's main after the commit SOURCE names.
since=$(gh api "repos/kiff/cloud/commits/$pinned" --jq .commit.committer.date)
oldest=$(gh api "repos/kiff/cloud/commits?path=gateway/internal/gateway/classes&sha=main&since=$since&per_page=100" \
  --jq "[.[] | select(.sha != \"$pinned\")] | last | .commit.committer.date // empty")
if [ -z "$oldest" ]; then
  echo "::error::planque's copy differs from KIFF's tables ($diff), with no change to them on cloud's main since $pinned: SOURCE names the wrong commit"
  exit 1
fi
now=${NOW:-$(date -u +%s)}
age=$(( (now - $(date -u -d "$oldest" +%s)) / 3600 ))
if [ "$age" -ge "$window" ]; then
  echo "::error::planque's copy of KIFF's class tables is ${age} h behind cloud's main (since $oldest; $diff): merge the re-pin's pull request (repin/kiff-classes)"
  exit 1
fi
echo "::warning::planque's copy of KIFF's class tables is behind cloud's main since $oldest ($diff); red after ${window} h"
