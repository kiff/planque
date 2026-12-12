#!/usr/bin/env bash
# Tests tools/parts-left.sh: which changed parts fail the deploy job (left), which are only a warning
# (test), and which it doesn't name (lambda, worker).
set -euo pipefail
cd "$(dirname "$0")/.."
fail=0

# want <name> <expected output> <parts lines>
want() {
	local got
	got=$(printf '%s' "$3" | bash tools/parts-left.sh)
	if [[ "$got" != "$2" ]]; then printf 'FAIL %s:\n  got:  %s\n  want: %s\n' "$1" "$got" "$2"; fail=1; else echo "ok   $1"; fi
}

want "nothing changed" "" ""
want "planque's own code and the worker are never named" "" $'lambda internal/planque/a.go\nworker internal/browserworker/b.go\n'
want "a shared package changes the test services: a warning each, nothing left" \
	$'test fakeshop: FAKESHOP=1 bash deploy/aws.sh up, with its FAKESHOP_STRIPE_* kept\ntest fakevendor: FAKEVENDOR=1 bash deploy/aws.sh up, with its FAKEVENDOR_* kept' \
	$'lambda internal/connector/access.go\nfakeshop internal/connector/access.go\nfakevendor internal/connector/access.go\n'
want "the pay task is left" \
	"left pay: PAY_APPLY=1 bash deploy/pay/aws.sh up (the task and proxy images), then check" \
	$'pay internal/browserworker/tree.js\n'
want "planque's configuration is left" "left config: bash deploy/aws.sh up (planque's configuration)" $'config deploy/aws.sh\n'
want "a part with no known deploy is left, never skipped" \
	"left newpart: no deploy is known for this part; add it to tools/parts-left.sh" $'newpart x/y.go\n'

# Every part tools/parts.sh can print is one this script decides on by name, so a new part is added
# to both: the fallback above catches it in CI, this catches it here.
for part in $(sed -n 's/^PARTS=(\(.*\))$/\1/p' tools/parts.sh); do
	case "$part" in
	lambda | worker | pay | config | fakeshop | fakevendor) ;;
	*) echo "FAIL tools/parts.sh has a part parts-left.sh doesn't name: $part"; fail=1 ;;
	esac
done
# The deploy step's own block (.github/workflows/ci.yml, "Every part this push changed is live"), from
# its "The parts CI doesn't deploy" comment to the loop's end, run as GitHub runs it: a parts-left.sh
# that fails, or prints a line of no known kind, must leave the step red (qa-kiff: a process
# substitution's exit status is lost, so the loop read nothing and the step passed).
block=$(awk '/# The parts CI doesn.t deploy/{on=1} on{print} on&&/^ *done <<<"\$out"$/{exit}' .github/workflows/ci.yml | sed 's/^          //')
if [[ "$block" != *'done <<<"$out"'* ]]; then echo "FAIL the deploy step's parts-left block wasn't found in ci.yml"; fail=1; fi
# step <name> <want: red | left=N> <parts-left.sh body> <parts lines>
step() {
	local d got
	d=$(mktemp -d)
	mkdir -p "$d/tools"
	printf '%s\n' "$3" >"$d/tools/parts-left.sh"
	got=$(cd "$d" && GITHUB_SHA=0123456789abcdef bash --noprofile --norc -eo pipefail -c "left=(); parts=\$1; $block"$'\n''echo "left=${#left[@]}"' _ "$4" 2>/dev/null) || got=red
	got=${got##*$'\n'}
	rm -rf "$d"
	if [[ "$got" != "$2" ]]; then printf 'FAIL %s: got %s, want %s\n' "$1" "$got" "$2"; fail=1; else echo "ok   $1"; fi
}
real=$(cat tools/parts-left.sh)
step "the step: pay changed is left" "left=1" "$real" $'pay internal/browserworker/tree.js'
step "the step: only the test services changed, nothing left" "left=0" "$real" $'fakeshop internal/connector/a.go\nfakevendor internal/connector/a.go'
step "the step: nothing changed, nothing left" "left=0" "$real" ""
step "the step: a parts-left.sh that fails stops it" "red" 'exit 1' $'pay internal/browserworker/tree.js'
step "the step: a parts-left.sh that fails after a line stops it" "red" $'echo "test fakeshop: x"\nexit 3' $'pay x'
step "the step: a line of no known kind is left" "left=1" 'echo "pay: something"' $'pay x'
exit $fail
