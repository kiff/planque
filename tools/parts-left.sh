#!/usr/bin/env bash
# parts-left.sh reads tools/parts.sh's lines on stdin (the parts a push changed) and prints, for each
# part that CI doesn't deploy, one line naming the deploy to run from this commit:
#
#   left <part>: <deploy>   a production part deployed by hand (pay, config): the deploy job fails
#                           until it's live.
#   test <part>: <deploy>   a test service (fakeshop, fakevendor) that tools/test-services.sh didn't roll
#                           (ROLLED names those it did): said as a warning, never a failure.
#                           They import planque's shared packages, so most pushes change them, and
#                           nobody's data or money runs on them; a red deploy on every push would hide
#                           a real one.
#
# lambda is CI's own deploy, and the worker is checked against the commit it reports, so neither is
# printed here (tools/worker-left.sh says the worker's). An unknown part is left, so a new one is never skipped by default.
set -euo pipefail
while read -r part _; do
	if [[ "$part" == fake* && " ${ROLLED:-} " == *" $part "* ]]; then continue; fi
	case "$part" in
	"" | lambda | worker) ;;
	pay) echo "left pay: PAY_APPLY=1 bash deploy/pay/aws.sh up (the task and proxy images), then check" ;;
	config) echo "left config: bash deploy/aws.sh up (planque's configuration)" ;;
	fakeshop) echo "test fakeshop: FAKESHOP=1 bash deploy/aws.sh up, with its FAKESHOP_STRIPE_* kept" ;;
	fakevendor) echo "test fakevendor: FAKEVENDOR=1 bash deploy/aws.sh up, with its FAKEVENDOR_* kept" ;;
	*) echo "left $part: no deploy is known for this part; add it to tools/parts-left.sh" ;;
	esac
done
