#!/usr/bin/env bash
# Tests tools/worker-contract.sh with a curl of its own on PATH: each call answers the next line of a list, one
# /healthz body a line ("down" for no answer at all).
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/bin"
cat >"$tmp/bin/curl" <<'CURL'
#!/usr/bin/env bash
n=$(cat "$ANSWERS.n" 2>/dev/null || echo 0)
echo $((n + 1)) >"$ANSWERS.n"
line=$(sed -n "$((n + 1))p" "$ANSWERS")
[[ -z "$line" ]] && line=$(tail -n 1 "$ANSWERS")
[[ "$line" == down ]] && exit 7
printf '%s\n' "$line"
CURL
chmod +x "$tmp/bin/curl"
fail=0

# want <0|1> <name> <answers, one a line>: runs the check against those answers, with no wait between tries.
want() {
	printf '%s\n' "$3" >"$tmp/answers"
	rm -f "$tmp/answers.n"
	local got=0
	PATH="$tmp/bin:$PATH" ANSWERS="$tmp/answers" WAIT=0 TRIES=4 bash tools/worker-contract.sh https://planque.example >"$tmp/out" 2>&1 || got=1
	if [[ "$got" != "$1" ]]; then echo "FAIL $2: exit $got, want $1"; sed 's/^/     /' "$tmp/out"; fail=1; else echo "ok   $2"; fi
}

want 0 "the worker speaks the contract"                    '{"ok":true,"browser":"current"}'
want 0 "no worker configured"                              '{"ok":true}'
want 1 "an older worker fails at once"                     $'{"ok":true,"browser":"older"}\n{"ok":true,"browser":"current"}'
want 0 "a worker restarting between sessions, then back"   $'{"ok":true,"browser":"unreachable"}\n{"ok":true,"browser":"unreachable"}\n{"ok":true,"browser":"current"}'
want 0 "planque not answering for a try, then current"     $'down\n{"ok":true,"browser":"current"}'
want 1 "a worker unreachable on every try"                 '{"ok":true,"browser":"unreachable"}'
want 1 "planque never answering"                           'down'
want 1 "a state it doesn't know"                           '{"ok":true,"browser":"sideways"}'
exit "$fail"
