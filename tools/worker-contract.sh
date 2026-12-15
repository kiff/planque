#!/usr/bin/env bash
# The deploy's check that planque's browser worker speaks this planque's contract, as /healthz says ("browser":
# current, older or unreachable; none when no worker is configured). The worker is deployed on its own
# (deploy/browserworker/aws.sh): one older than planque refuses what planque sends, and every browser call fails,
# silently from the outside (28 Nov), so "older" fails at once and names the redeploy.
#
# "unreachable" is tried again: a worker ends after its one session and a fresh one starts about 55 s later, and
# planque keeps a worker check for a minute (workerCheckFor), so one read can fall in that gap (planque's deploy
# of 15 Dec). TRIES reads, WAIT seconds apart (8 × 20 s by default, past the check's minute and a restart);
# unreachable on every one fails.
set -euo pipefail
url=${1:?the planque URL}
tries=${TRIES:-8}
wait=${WAIT:-20}
for ((try = 1; try <= tries; try++)); do
	state=$(curl -sf --max-time 20 "$url/healthz" | jq -r '.browser // "none"') || state=unanswered
	case "$state" in
		current | none)
			echo "browser worker: $state"
			exit 0
			;;
		unreachable | unanswered)
			echo "browser worker: $state on try $try of $tries"
			if ((try < tries)); then sleep "$wait"; fi
			;;
		*)
			echo "::error::planque's browser worker is $state: redeploy it from this commit (bash deploy/browserworker/aws.sh up)"
			exit 1
			;;
	esac
done
echo "::error::planque's browser worker is $state after $tries tries, $wait s apart: read its service's events, then redeploy it from this commit if it's down (bash deploy/browserworker/aws.sh up)"
exit 1
