#!/usr/bin/env bash
# The cases of tools/kiff-repin.sh against a local origin, with cloud's tables
# as a fixture and GitHub answered by a stand-in gh that logs each call: no
# network, nothing pushed anywhere but the local origin.
set -euo pipefail
here=$(cd "$(dirname "$0")/.." && pwd)
t=$(mktemp -d)
trap 'rm -rf "$t"' EXIT
copy=internal/connector/kiffclasses
fails=0
fail() { echo "FAIL: $*"; fails=$((fails + 1)); }

# The origin: this tree as main.
git -C "$here" ls-files -z --cached --others --exclude-standard | (cd "$here" && tar --null -T - -cf -) | (mkdir -p "$t/src" && tar -x -C "$t/src")
# Without the re-pins that wait here to be gathered, this one's own among them: each case below makes its own.
rm -f "$t/src"/changes/repin-*.md
git -C "$t/src" init --quiet -b main
git -C "$t/src" add -A
git -C "$t/src" -c user.name=t -c user.email=t@t commit --quiet -m main
git clone --quiet --bare "$t/src" "$t/origin.git"
git clone --quiet "$t/origin.git" "$t/work"

# cloud: planque's tables at a commit, then one more table.
cloud() { # commit message, then a table to add (name, body) or none
  mkdir -p "$t/cloud/gateway/internal/gateway/classes"
  cp "$here/$copy"/*.json "$t/cloud/gateway/internal/gateway/classes/"
  [ -z "${2:-}" ] || echo "$3" > "$t/cloud/gateway/internal/gateway/classes/$2"
  [ -d "$t/cloud/.git" ] || git -C "$t/cloud" init --quiet
  git -C "$t/cloud" add -A
  git -C "$t/cloud" -c user.name=t -c user.email=t@t commit --quiet --allow-empty -m "$1"
}

mkdir -p "$t/bin"
cat > "$t/bin/gh" <<'GH'
#!/usr/bin/env bash
echo "$*" >> "$GH_LOG"
case "$*" in
  *"state=open"*) cat "$OPEN" 2>/dev/null || true ;;
  *"state=closed"*) cat "$CLOSED" 2>/dev/null || true ;;
  *"repos/kiff/cloud/commits/"*) echo "2026-12-01T00:00:00Z" ;;
  *"repos/kiff/cloud/commits?"*) echo "abc1234 Fix: a table" ;;
  *"-X PATCH"*) echo "updated #7" ;;
  *"repos/o/planque/pulls "*|*"repos/o/planque/pulls -f"*) echo "opened #7"; echo 7 > "$OPEN" ;;
  *dispatches*) ;;
  *) echo "unexpected gh $*" >&2; exit 2 ;;
esac
GH
chmod +x "$t/bin/gh"
# go, as itself, noting whether a test run sees the token.
real_go=$(command -v go)
cat > "$t/bin/go" <<GO
#!/usr/bin/env bash
[ "\$1" = test ] && echo "token:\${GH_TOKEN:-}\${GITHUB_TOKEN:-}" >> "$t/go.log"
exec "$real_go" "\$@"
GO
chmod +x "$t/bin/go"
run() {
  (cd "$t/work" && git fetch --quiet origin && git checkout --quiet -f main && git reset --quiet --hard origin/main &&
    env PATH="$t/bin:$PATH" GH_TOKEN=t0ken GITHUB_TOKEN=t0ken CLOUD="$t/cloud" GITHUB_REPOSITORY=o/planque GH_LOG="$t/gh.log" OPEN="$t/open" CLOSED="$t/closed" \
      bash tools/kiff-repin.sh) > "$t/out" 2>&1
}
branch=repin/kiff-classes

# 1. KIFF's tables are planque's: nothing pushed, no pull request.
cloud "the same"
: > "$t/gh.log"
run || { fail "same: the run failed"; cat "$t/out"; }
git -C "$t/origin.git" rev-parse --verify --quiet "refs/heads/$branch" >/dev/null && fail "same: a branch pushed"
grep -q "pulls -f" "$t/gh.log" && fail "same: a pull request opened"

# 2. A new table: one commit on the branch, only the copy and its entry, a pull request, CI started.
cloud "a new table" new-app.json '{"app":"new-app","tools":[{"name":"NEW_APP_GET_LINK","hands_out":"link"}]}'
: > "$t/gh.log"
run || { fail "new: the run failed"; cat "$t/out"; }
first=$(git -C "$t/origin.git" rev-parse "refs/heads/$branch")
changed=$(git -C "$t/origin.git" diff --name-only main "$first" | sort | tr '\n' ' ')
[ "$changed" = "changes/repin-$(git -C "$t/cloud" rev-parse --short=7 HEAD).md $copy/SOURCE $copy/new-app.json " ] || fail "new: changed $changed"
grep -q "at $(git -C "$t/cloud" rev-parse HEAD)" <(git -C "$t/origin.git" show "$first:$copy/SOURCE") || fail "new: SOURCE not the cloud commit"
grep -q "1 tool now asks first (new-app)" <(git -C "$t/origin.git" show "$first:changes/repin-$(git -C "$t/cloud" rev-parse --short=7 HEAD).md") || fail "new: no entry"
grep -q "pulls -f title=Fix: re-pin KIFF's class tables to cloud" "$t/gh.log" || fail "new: no pull request opened"
grep -q "workflows/ci.yml/dispatches -f ref=$branch" "$t/gh.log" || fail "new: CI not started on the branch"
grep -qE "/merge|approve|/reviews" "$t/gh.log" && fail "new: a merge or a review asked"
grep -qx "token:" "$t/go.log" || fail "new: the connector tests didn't run"
grep -q "t0ken" "$t/go.log" && fail "new: the connector tests saw the token"

# 3. Nothing new since: the open pull request is left as it is.
: > "$t/gh.log"
run || { fail "again: the run failed"; cat "$t/out"; }
[ "$(git -C "$t/origin.git" rev-parse "refs/heads/$branch")" = "$first" ] || fail "again: the branch moved"

# A re-pin that merged and waits on main to be gathered.
merged=changes/repin-0000000.md
echo "- **An earlier one.**" > "$t/src/$merged"
git -C "$t/src" add -A && git -C "$t/src" -c user.name=t -c user.email=t@t commit --quiet -m "an earlier re-pin"
git -C "$t/src" push --quiet "$t/origin.git" main

# 4. A person's fix on the branch, then KIFF moves again: a new commit on top, theirs kept, no force-push.
git -C "$t/work" fetch --quiet origin && git -C "$t/work" checkout --quiet -B "$branch" "origin/$branch"
echo "// a person's fix" >> "$t/work/internal/connector/connector.go"
git -C "$t/work" -c user.name=p -c user.email=p@p commit --quiet -am "a person's fix"
git -C "$t/work" push --quiet origin "$branch"
fix=$(git -C "$t/work" rev-parse HEAD)
cloud "another table" other-app.json '{"app":"other-app","tools":[{"name":"OTHER_APP_LIST","class":"read"}]}'
: > "$t/gh.log"
run || { fail "moved: the run failed"; cat "$t/out"; }
now=$(git -C "$t/origin.git" rev-parse "refs/heads/$branch")
git -C "$t/origin.git" merge-base --is-ancestor "$fix" "$now" || fail "moved: the person's fix rewritten"
git -C "$t/origin.git" show "$now:$copy/other-app.json" >/dev/null 2>&1 || fail "moved: the new table not copied"
# Its own entry replaced, and a merged re-pin's on main kept.
entries=$(git -C "$t/origin.git" ls-tree --name-only "$now" changes/ | grep repin- | tr '\n' ' ')
[ "$entries" = "$merged changes/repin-$(git -C "$t/cloud" rev-parse --short=7 HEAD).md " ] || fail "moved: entries $entries"
grep -q "X PATCH repos/o/planque/pulls/7" "$t/gh.log" || fail "moved: the pull request not updated"

# 5. Closed unmerged for this very commit: not opened again.
rm -f "$t/open"
echo "Fix: re-pin KIFF's class tables to cloud $(git -C "$t/cloud" rev-parse --short=7 HEAD)" > "$t/closed"
: > "$t/gh.log"
run || { fail "closed: the run failed"; cat "$t/out"; }
grep -q "pulls -f" "$t/gh.log" && fail "closed: opened again"

# 6. The copy step leaves another file changed, on the open pull request's branch: the run stops before any push, test or
# pull request update.
echo 7 > "$t/open"
cloud "a fourth table" fourth-app.json '{"app":"fourth-app","tools":[{"name":"FOURTH_APP_LIST","class":"read"}]}'
tip() { git -C "$t/origin.git" rev-parse --verify --quiet "refs/heads/$branch" || echo none; }
before=$(tip)
echo "not the copy" > "$t/work/stray.txt"
: > "$t/gh.log"
run && fail "stray: the run passed"
grep -q "the re-pin changed more than the copy" "$t/out" || { fail "stray: not refused for the stray file"; cat "$t/out"; }
[ "$(tip)" = "$before" ] || fail "stray: the branch moved"
grep -qE "pulls -f|X PATCH|dispatches" "$t/gh.log" && fail "stray: a pull request or CI touched"
rm -f "$t/work/stray.txt"

[ "$fails" = 0 ] || { echo "$fails failed"; exit 1; }
echo "all kiff-repin cases pass"
