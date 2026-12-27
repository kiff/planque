#!/usr/bin/env bash
# on-main.sh <commit> refuses a commit that isn't on main, as origin/main has it in this checkout: only what was reviewed
# and merged is built and rolled, whoever starts the run and whatever commit they name.
set -euo pipefail
sha=${1:?usage: on-main.sh <commit>}
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "::error::'$sha' isn't a commit"; exit 1; }
git rev-parse -q --verify 'origin/main^{commit}' >/dev/null || { echo "::error::this checkout has no origin/main to hold ${sha:0:12} against"; exit 1; }
git merge-base --is-ancestor "$sha" origin/main 2>/dev/null || { echo "::error::${sha:0:12} isn't on main"; exit 1; }
echo "${sha:0:12} is on main"
