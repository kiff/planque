#!/usr/bin/env bash
# test-services.sh <planque's function> <planque's URL> rolls the test shop and the fake vendor onto this commit, where
# tools/parts.sh's lines on stdin say that the push changes them: their code alone, built as deploy/aws.sh builds it, and
# read back by its hash. Their settings stay. Each one rolled is named in the step's output `rolled`.
#
# Only beside planque's own code: a run that didn't deploy, since main has moved on, must not put an older shop back, so
# planque's /healthz has to name this commit first.
set -euo pipefail
fn=${1:?usage: test-services.sh <function> <url>}
url=${2:?usage: test-services.sh <function> <url>}
parts=$(cat)
live=$(curl -sf --max-time 20 "$url/healthz" | jq -r '.commit // ""' || true)
if [[ "$live" != "$GITHUB_SHA" ]]; then
	echo "planque runs '${live:0:12}', not ${GITHUB_SHA:0:12}: the test services stay as they are"
	exit 0
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
rolled="" failed=0
roll() { # roll <part>
	local f="$fn-$1" want have
	mkdir -p "$tmp/$1"
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags=-s -o "$tmp/$1/bootstrap" "./internal/fakes/cmd/$1" || return 1
	(cd "$tmp/$1" && zip -q function.zip bootstrap) || return 1
	aws lambda update-function-code --function-name "$f" --zip-file "fileb://$tmp/$1/function.zip" --query FunctionName --output text >/dev/null || return 1
	aws lambda wait function-updated-v2 --function-name "$f" || return 1
	want=$(openssl dgst -sha256 -binary "$tmp/$1/function.zip" | base64) || return 1
	have=$(aws lambda get-function-configuration --function-name "$f" --query CodeSha256 --output text) || return 1
	[[ -n "$want" && "$have" == "$want" ]]
}
for part in fakeshop fakevendor; do
	grep -q "^$part " <<<"$parts" || continue
	if roll "$part"; then
		rolled="${rolled:+$rolled }$part"
		echo "$part runs ${GITHUB_SHA:0:12}"
	else
		echo "::warning::$part wasn't rolled to ${GITHUB_SHA:0:12}"
		failed=1
	fi
done
echo "rolled=$rolled" >>"$GITHUB_OUTPUT"
exit "$failed"
