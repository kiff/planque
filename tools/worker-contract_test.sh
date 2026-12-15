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
# A sleep of its own: it logs how long it was asked to wait and returns at once, so the defaults run without waiting.
cat >"$tmp/bin/sleep" <<'SLEEP'
#!/usr/bin/env bash
if [[ -n "${SLEEPS:-}" ]]; then echo "$1" >>"$SLEEPS"; fi
exit 0
SLEEP
chmod +x "$tmp/bin/sleep"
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

# defaults <0|1> <name> <answers> <sleeps wanted, one a line>: the check as the deploy runs it, with no TRIES or WAIT, so
# the defaults are what's read: 8 reads, 20 s apart.
defaults() {
	printf '%s\n' "$3" >"$tmp/answers"
	rm -f "$tmp/answers.n" "$tmp/sleeps"
	touch "$tmp/sleeps"
	local got=0
	PATH="$tmp/bin:$PATH" ANSWERS="$tmp/answers" SLEEPS="$tmp/sleeps" bash tools/worker-contract.sh https://planque.example >"$tmp/out" 2>&1 || got=1
	local slept
	slept=$(cat "$tmp/sleeps")
	if [[ "$got" != "$1" || "$slept" != "$4" ]]; then
		echo "FAIL $2: exit $got, want $1; slept [$(tr '\n' ' ' <"$tmp/sleeps")], want [$(printf '%s' "$4" | tr '\n' ' ')]"
		sed 's/^/     /' "$tmp/out"
		fail=1
	else
		echo "ok   $2"
	fi
}

u='{"ok":true,"browser":"unreachable"}'
c='{"ok":true,"browser":"current"}'
defaults 0 "by default: seven unreachable reads, 20 s apart, then current" \
	"$(printf '%s\n' "$u" "$u" "$u" "$u" "$u" "$u" "$u" "$c")" "$(printf '20\n%.0s' 1 2 3 4 5 6 7 | head -c -1)"
defaults 1 "by default: eight unreachable reads fail, with no wait after the last" \
	"$u" "$(printf '20\n%.0s' 1 2 3 4 5 6 7 | head -c -1)"
exit "$fail"
