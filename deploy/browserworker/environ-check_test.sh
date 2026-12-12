#!/usr/bin/env bash
# environ-check_test.sh: environ-check.sh's log check holds under pipefail. A docker logs that
# goes on writing after the line it's asked for (as a running worker's does) must still read as
# the line being there, and a log without it must read as not there. The check is taken from the
# script as it is, so the test reads what CI runs.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT

# A docker whose logs carry the line first, then keep writing: once its reader stops, it gets
# SIGPIPE, as a real docker logs still writing does.
cat >"$bin/docker" <<'SH'
#!/usr/bin/env bash
[[ $1 == logs ]] || exit 2
[[ ${FAKE_LINE:-} ]] && echo "{\"msg\":\"$FAKE_LINE\"}"
yes '{"msg":"noise"}' | head -n 200000
SH
chmod +x "$bin/docker"

check=$(sed -n '/^logged() {$/,/^}$/p' "$here/environ-check.sh")
[[ -n $check ]] || { echo "environ-check.sh has no logged()" >&2; exit 1; }

run() { PATH="$bin:$PATH" FAKE_LINE=$1 bash -c "set -euo pipefail; name=x; $check"$'\n'"logged '\"$2\"'"; }

fail=0
if ! run "web bot auth on" "web bot auth on"; then
  echo "FAIL: the line is in a log still being written, and the check said it isn't" >&2; fail=1
fi
if run "" "web bot auth on"; then
  echo "FAIL: the line isn't in the log, and the check said it is" >&2; fail=1
fi
if ! run "browser worker listening" "browser worker listening"; then
  echo "FAIL: the listening line wasn't found" >&2; fail=1
fi
exit $fail
