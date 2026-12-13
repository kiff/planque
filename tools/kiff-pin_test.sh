#!/usr/bin/env bash
# The cases of tools/kiff-pin.sh, with cloud's tables as a fixture and cloud's
# commit list answered by a stand-in gh: no network.
set -euo pipefail
cd "$(dirname "$0")/.."
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
copy=internal/connector/kiffclasses
pinned=$(awk '{print $4}' "$copy/SOURCE")
fails=0

# cloud's checkout: planque's copy, then changed or not.
cloud() {
  rm -rf "$t/cloud"
  mkdir -p "$t/cloud/gateway/internal/gateway/classes"
  cp "$copy"/*.json "$t/cloud/gateway/internal/gateway/classes/"
}
# gh answers the pinned commit's date and the oldest change since ($OLDEST, or none).
mkdir -p "$t/bin"
cat > "$t/bin/gh" <<'GH'
#!/usr/bin/env bash
case "$2" in
  repos/kiff/cloud/compare/*...main) echo "${ON_MAIN:-ahead}" ;;
  repos/kiff/cloud/compare/*) echo "${FROM_PIN:-ahead}" ;;
  repos/kiff/planque/contents/*) cat internal/connector/kiffclasses/SOURCE ;;
  repos/kiff/cloud/commits/*) echo "2026-12-01T00:00:00Z" ;;
  repos/kiff/cloud/commits\?*) echo "${OLDEST:-}" ;;
  *) echo "unexpected gh $*" >&2; exit 2 ;;
esac
GH
chmod +x "$t/bin/gh"
now=$(date -u -d 2026-12-10T12:00:00Z +%s)

check() { # name, want (pass|fail), env…
  local name=$1 want=$2 got=pass
  shift 2
  env PATH="$t/bin:$PATH" CLOUD="$t/cloud" NOW="$now" "$@" bash tools/kiff-pin.sh > "$t/out" 2>&1 || got=fail
  if [ "$got" != "$want" ]; then
    echo "FAIL: $name: $got, want $want"; cat "$t/out"; fails=$((fails + 1))
  else
    echo "ok: $name"
  fi
}

cloud
check "the same tables" pass
check "the re-pin's branch, its copy cloud's at SOURCE" pass HEAD_REF=repin/kiff-classes HEAD_REPO=kiff/planque
check "the re-pin's branch, SOURCE's commit on no branch of cloud's main: red" fail HEAD_REF=repin/kiff-classes HEAD_REPO=kiff/planque ON_MAIN=diverged
check "the re-pin's branch, SOURCE older than main's pin: red" fail HEAD_REF=repin/kiff-classes HEAD_REPO=kiff/planque FROM_PIN=behind
# cloud at SOURCE is planque's copy; cloud's main has moved on, with no change since SOURCE on record.
rm -rf "$t/source"; cp -r "$t/cloud" "$t/source"
echo '{"app":"other-app","tools":[{"name":"OTHER_APP_GET_LINK","hands_out":"link"}]}' > "$t/cloud/gateway/internal/gateway/classes/other-app.json"
check "the re-pin's branch, at SOURCE: passes" pass HEAD_REF=repin/kiff-classes HEAD_REPO=kiff/planque CLOUD_SOURCE="$t/source"
check "a branch of that name from another repository: checked as any branch, red" fail HEAD_REF=repin/kiff-classes HEAD_REPO=someone/planque CLOUD_SOURCE="$t/source"
check "the re-pin's branch with no repository named: checked as any branch, red" fail HEAD_REF=repin/kiff-classes CLOUD_SOURCE="$t/source"

cloud
echo '{"app":"new-app","tools":[{"name":"NEW_APP_GET_LINK","hands_out":"link"}]}' > "$t/cloud/gateway/internal/gateway/classes/new-app.json"
check "behind for 2 hours: a warning" pass OLDEST=2026-12-10T10:00:00Z
check "behind for 30 hours: red" fail OLDEST=2026-12-09T06:00:00Z
check "behind for exactly the window: red" fail OLDEST=2026-12-09T12:00:00Z
check "a shorter window" fail OLDEST=2026-12-10T10:00:00Z WINDOW_HOURS=1
check "different, with no change on cloud since SOURCE: red" fail
check "the re-pin's branch, its copy not cloud's at SOURCE: red" fail HEAD_REF=repin/kiff-classes HEAD_REPO=kiff/planque

grep -q "::error::planque's copy of KIFF's class tables is 30 h behind" <(env PATH="$t/bin:$PATH" CLOUD="$t/cloud" NOW="$now" OLDEST=2026-12-09T06:00:00Z bash tools/kiff-pin.sh 2>&1 || true) \
  || { echo "FAIL: the red line doesn't say how far behind"; fails=$((fails + 1)); }
[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
echo "all kiff-pin cases pass (copy at $pinned)"
