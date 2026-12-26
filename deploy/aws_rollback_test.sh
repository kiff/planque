#!/usr/bin/env bash
# aws_rollback_test.sh: deploy/aws.sh's rollback, and what it holds the version it goes back to against: the links that
# each version's code leaves out of an app's answer, by the list each carries. The functions are taken from aws.sh as
# they are, with a fake aws that logs every call and a fake curl that brings a version's zip.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
cat >"$bin/aws" <<'SH'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_DIR/log"
case "$*" in
  *"update-alias"*) sed 's/.*--function-version \([0-9]*\).*/\1/' <<<"$*" >"$FAKE_DIR/live" ;;
  *"get-alias"*) cat "$FAKE_DIR/live" ;;
  *"list-versions-by-function"*) printf '$LATEST\t41\t42\n' ;;
  *"get-function-configuration"*) if [[ "$*" == *"--qualifier 41"* ]]; then echo "$FAKE_THEN"; else echo '{"A":"1"}'; fi ;;
  *"get-function"*) sed 's/.*--qualifier \([0-9]*\).*/\1/' <<<"$*" ;;
esac
SH
cat >"$bin/curl" <<'SH'
#!/usr/bin/env bash
# curl -sf --max-time 60 <version> -o <file>
cp "$FAKE_DIR/$4.zip" "$6"
SH
chmod +x "$bin/aws" "$bin/curl"

fns=""
for f in version_env config_diff version_code links_fewer rollback; do
  fn=$(sed -n "/^$f() {\$/,/^}\$/p" "$here/aws.sh")
  [[ -n $fn ]] || { echo "aws.sh has no $f" >&2; exit 1; }
  fns+="$fn"$'\n'
done

# code VERSION [line...]: that version's zip, its list holding these lines; with "none", it carries no list.
code() {
  python3 -I - "$bin/$1.zip" "${@:2}" <<'PY'
import sys, zipfile
with zipfile.ZipFile(sys.argv[1], "w") as z:
    z.writestr("bootstrap", "code")
    if sys.argv[2:] != ["none"]:
        z.writestr("links-left-out.tsv", "\n".join(["# app\ttool\twhere", *sys.argv[2:]]) + "\n")
PY
}
# back [arg...]: rollback's status, from version 42; what it said is in $bin/said.
back() {
  : >"$bin/log"; echo 42 >"$bin/live"
  PATH="$bin:$PATH" FAKE_DIR=$bin FAKE_THEN=${THEN:-'{"A":"1"}'} FN=planque LIVE=live \
    bash -c "set -euo pipefail; $fns"$'\nrollback "$@"' aws.sh "$@" >"$bin/said" 2>&1
}
moved() { [[ "$(cat "$bin/live")" == 41 ]]; }
fail=0
bad() { echo "FAIL: $1" >&2; sed 's/^/  /' "$bin/said" >&2; fail=1; }

pay=$'shop\tGET_ORDER\tin pay_url' file=$'drive\tGET_FILE\tsigned' both=$'drive\tGET_FILE\tsigned, in view_url'
code 42 "$pay" "$file"
code 41 "$file" "$pay"
if ! back || ! moved; then bad "the same links left out, and it didn't go back"; fi
code 41 "$pay" "$file" $'crm\tGET_CALL\tin video_url'
if ! back 41 || ! moved; then bad "more links left out then, and it didn't go back"; fi
code 41 "$file"
if back || moved || ! grep -q 'GET_ORDER' "$bin/said" || grep -q 'GET_FILE' "$bin/said"; then bad "one link fewer left out: it has to refuse, and name that one alone"; fi
if ! back --with-links || ! moved || ! grep -q 'GET_ORDER' "$bin/said"; then bad "KIFF asks for that look again, and it didn't go back"; fi
code 42 "$pay" "$both"; code 41 "$pay" "$file"
if back || moved || ! grep -q 'view_url' "$bin/said"; then bad "one place fewer in the same answer has to be refused"; fi
code 41 none
if back || moved || ! grep -q "can't be compared" "$bin/said"; then bad "a version with no list has to be refused, and said so"; fi
code 41 "$pay" "$both"; code 42 none
if back || moved; then bad "the live version with no list has to be refused"; fi
code 42 "$pay"; rm "$bin/41.zip"
if back --with-links --with-config || moved; then bad "code that can't be read is never compared, whatever is said beside it"; fi
echo "no zip" >"$bin/41.zip"
if back --with-links || moved; then bad "code that isn't a zip is never compared"; fi
code 41 "$pay"
if THEN='{"A":"2"}' back --with-links || moved; then bad "other settings are still refused with --with-links"; fi

# CI packs what aws.sh packs, so a version it publishes carries its list too.
packs() { grep -o 'zip -q function.zip bootstrap server-apps.json.*)' "$1" | tr ' )' '\n\n' | sort; }
if [[ "$(packs "$here/aws.sh")" != "$(packs "$here/../.github/workflows/ci.yml")" ]] || ! packs "$here/aws.sh" | grep -qx 'links-left-out.tsv'; then
  echo "FAIL: aws.sh and ci.yml don't pack the same files, the list among them" >&2; fail=1
fi
exit $fail
