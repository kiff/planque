#!/usr/bin/env bash
# worker-onward.sh <commit> <live commit> refuses to roll the browser's worker onto a commit older than the live one: a
# run can wait days for its approval, and a newer one may have been approved first. The live commit again is fine (the
# weekly rebuild takes Chromium's releases with no code change), and so is a worker that reports none: a roll is how it
# comes back. A live commit this checkout doesn't have can't be compared, so it's refused.
set -euo pipefail
sha=${1:?usage: worker-onward.sh <commit> <live commit>}
live=${2-}
[[ "$sha" =~ ^[0-9a-f]{40}$ ]] || { echo "::error::'$sha' isn't a commit"; exit 1; }
if [[ -z "$live" ]]; then echo "the live worker reports no commit: nothing newer to keep"; exit 0; fi
[[ "$live" =~ ^[0-9a-f]{7,40}$ ]] || { echo "::error::the live worker reports a commit that isn't one"; exit 1; }
for c in "$sha" "$live"; do
	git cat-file -e "$c^{commit}" 2>/dev/null || { echo "::error::${c:0:12} isn't in this checkout: which is newer can't be told"; exit 1; }
done
if git merge-base --is-ancestor "$live" "$sha"; then
	echo "${sha:0:12} is the live worker's commit or newer (${live:0:12})"
else
	echo "::error::the live worker, ${live:0:12}, isn't behind ${sha:0:12}: this run is out of date, and nothing was changed"
	exit 1
fi
