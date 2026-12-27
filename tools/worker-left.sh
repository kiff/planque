#!/usr/bin/env bash
# worker-left.sh <live commit> <on|off> says what the deploy job is to say of the hosted browser's worker, which CI
# never rolls by itself. It reads tools/parts.sh's lines for this push on stdin, and prints one line or none:
#
#   gate worker: …   it changed since the live commit, and waits for a person's approval in a run of its own
#                    (images.yml): a warning, with its commit. Only where that gate is on (the second argument).
#   left worker: …   it changed and nothing holds it for anybody, or what's live can't be told: the job fails.
#
# The live commit is the one the worker reports on planque's /healthz, empty when it reports none.
set -euo pipefail
live=${1-}
gated=${2:?usage: worker-left.sh <live commit> <on|off>}
here=$(cd "$(dirname "$0")" && pwd)
deploy="BROWSER_WORKER_APPLY=1 bash deploy/browserworker/aws.sh up"
parts=$(cat)
pushed=no
if grep -q '^worker ' <<<"$parts"; then pushed=yes; fi
if [[ -z "$live" ]]; then
	if [[ "$pushed" == yes ]]; then
		echo "left worker: reports no commit, so this push's change can't be confirmed live: $deploy"
	else
		echo "browser worker: no commit reported (this push doesn't change it)" >&2
	fi
	exit 0
fi
if ! git cat-file -e "$live^{commit}" 2>/dev/null; then
	echo "left worker: live at ${live:0:12}, a commit this checkout doesn't have: $deploy"
	exit 0
fi
since=$(bash "$here/parts.sh" "$live" HEAD)
if ! grep '^worker ' <<<"$since" >&2; then
	echo "browser worker: ${live:0:12} is what this commit would build" >&2
	exit 0
fi
if [[ "$gated" != on ]]; then
	echo "left worker: live at ${live:0:12}, and what it's built from changed since: $deploy"
elif [[ "$pushed" == yes ]]; then
	echo "gate worker: live at ${live:0:12}; this commit's, $(git rev-parse --short=12 HEAD), is built, scanned and left at its gate by its own run (images)"
else
	echo "gate worker: live at ${live:0:12}; an earlier push changed it, and its own run (images) holds that image at the gate"
fi
