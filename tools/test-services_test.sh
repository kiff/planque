#!/usr/bin/env bash
# Tests tools/test-services.sh with stand-ins for aws, curl, go and zip: what is rolled, what is named, and that nothing
# is touched where planque itself doesn't run this commit.
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/test-services.sh
fail=0
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
mkdir "$d/bin"
cat >"$d/bin/curl" <<'STUB'
#!/usr/bin/env bash
[[ -z "$LIVE" ]] && exit 22
echo "{\"commit\":\"$LIVE\"}"
STUB
cat >"$d/bin/go" <<'STUB'
#!/usr/bin/env bash
while [[ "$1" != -o ]]; do shift; done
echo "code of $3" >"$2"
STUB
cat >"$d/bin/zip" <<'STUB'
#!/usr/bin/env bash
cat "$3" >"$2"
STUB
cat >"$d/bin/aws" <<'STUB'
#!/usr/bin/env bash
echo "$2 $4" >>"$CALLS"
[[ "$2 $4" == "update-function-code planque-$REFUSED" ]] && exit 254
if [[ "$2" == update-function-code ]]; then cp "${6#fileb://}" "$STATE/$4"; fi
if [[ "$2" == get-function-configuration ]]; then
	if [[ "$4" == "planque-$STALE" ]]; then echo other; else openssl dgst -sha256 -binary "$STATE/$4" | base64; fi
fi
exit 0
STUB
chmod +x "$d"/bin/*
sha=0123456789abcdef0123456789abcdef01234567
# want <name> <exit> <rolled, or none for no output> <functions updated> <live> <refused> <stale> <parts lines>
want() {
	local rc=0 rolled updated
	: >"$d/out"; : >"$d/calls"; rm -rf "$d/state"; mkdir "$d/state"
	PATH="$d/bin:$PATH" GITHUB_SHA=$sha GITHUB_OUTPUT="$d/out" CALLS="$d/calls" STATE="$d/state" LIVE=$5 REFUSED=$6 STALE=$7 \
		bash "$script" planque https://planque.example <<<"$8" >/dev/null 2>&1 || rc=$?
	rolled=$(sed -n 's/^rolled=//p' "$d/out"); [[ -s "$d/out" ]] || rolled=none
	updated=$(sed -n 's/^update-function-code planque-//p' "$d/calls" | paste -sd' ' -)
	if [[ "$rc|$rolled|$updated" != "$2|$3|$4" ]]; then echo "FAIL $1: got $rc|$rolled|$updated, want $2|$3|$4"; fail=1; else echo "ok   $1"; fi
}
both=$'lambda a\nfakeshop a\nfakevendor a'
want "both changed, both rolled" 0 "fakeshop fakevendor" "fakeshop fakevendor" $sha - - "$both"
want "one changed, that one alone" 0 fakeshop fakeshop $sha - - $'lambda a\nfakeshop a'
want "none changed, none touched" 0 "" "" $sha - - "lambda a"
want "planque runs another commit: none touched" 0 none "" 89abcdef0123456789abcdef0123456789abcdef - - "$both"
want "planque doesn't answer: none touched" 0 none "" "" - - "$both"
want "one refused: the other is rolled, and named alone" 1 fakevendor "fakeshop fakevendor" $sha fakeshop - "$both"
want "code that isn't what was sent isn't called rolled" 1 fakeshop "fakeshop fakevendor" $sha - fakevendor "$both"
exit $fail
