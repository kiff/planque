#!/usr/bin/env bash
# aws_code_keep_test.sh: deploy/aws.sh's CODE=keep. With the function's current code the live alias's, up uploads
# nothing; with any other code, or no alias, it refuses and changes nothing; without CODE=keep it uploads as before.
# upload_code is taken from aws.sh as it is, with a fake aws that logs every call. So is set_function, for the memory.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
cat >"$bin/aws" <<'SH'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_LOG"
case "$*" in
  *"get-function-configuration"*"--qualifier"*) echo "$FAKE_LIVE_SHA" ;;
  *"get-function-configuration"*) echo "$FAKE_NOW_SHA" ;;
esac
SH
chmod +x "$bin/aws"

fn=$(sed -n '/^upload_code() {$/,/^}$/p' "$here/aws.sh")
[[ -n $fn ]] || { echo "aws.sh has no upload_code" >&2; exit 1; }

# run CODE LIVE NOW_SHA LIVE_SHA: upload_code's status; the calls it made are in $bin/log.
run() {
  : >"$bin/log"
  PATH="$bin:$PATH" FAKE_LOG="$bin/log" CODE=$1 LIVE=$2 FAKE_NOW_SHA=$3 FAKE_LIVE_SHA=$4 FN=planque \
    bash -c "set -euo pipefail; $fn"$'\n'"upload_code /tmp/function.zip" 2>/dev/null
}
uploaded() { grep -q 'update-function-code' "$bin/log"; }

fail=0
if ! run keep live abc abc || uploaded; then echo "FAIL: the same code live, and CODE=keep uploaded or refused" >&2; fail=1; fi
if run keep live abc xyz || uploaded; then echo "FAIL: other code than live's, and CODE=keep went on" >&2; fail=1; fi
if run keep live "" "" || uploaded; then echo "FAIL: no code read, and CODE=keep went on" >&2; fail=1; fi
if run keep "" abc abc || uploaded; then echo "FAIL: no alias, and CODE=keep went on" >&2; fail=1; fi
if ! run "" live abc xyz || ! uploaded; then echo "FAIL: without CODE=keep, nothing was uploaded" >&2; fail=1; fi

# The memory goes with the settings: planque's own size, and a fake's.
fn=$(sed -n '/^MEMORY=/,/^if .*MEMORY=/p;/^set_function() {$/,/^}$/p' "$here/aws.sh")
sized() { # FAKE SIZE
  : >"$bin/log"
  PATH="$bin:$PATH" FAKE_LOG="$bin/log" FAKE=$1 FN=planque bash -c "set -euo pipefail; function_env() { echo env; }; $fn"$'\n'"set_function https://x" &&
    grep -q -- "update-function-configuration .*--memory-size $2 .*--environment env" "$bin/log"
}
if ! sized "" 1024; then echo "FAIL: planque's settings go without its memory" >&2; fail=1; fi
if ! sized shop 256; then echo "FAIL: a fake's settings go without its memory" >&2; fail=1; fi
exit $fail
