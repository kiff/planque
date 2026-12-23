#!/usr/bin/env bash
# The re-pin (.github/workflows/kiff-classes.yml): planque's copy of KIFF's
# class tables made KIFF's own, as one pull request from repin/kiff-classes,
# opened or brought up to date. It never merges, approves or deploys: the pull
# request is read and merged as any other.
#
# It changes only internal/connector/kiffclasses/ and its file in changes/, pushes
# only to repin/kiff-classes, and never force-pushes: on an open pull request
# it merges main in and adds its commit, keeping any a person pushed there.
#
# Env: CLOUD (cloud's checkout, from tools/kiff-cloud-tables.sh), GH_TOKEN
# (the workflow's own token), GITHUB_REPOSITORY.
set -euo pipefail
branch=repin/kiff-classes
repo=${GITHUB_REPOSITORY:?}
cloud=${CLOUD:?}
commit=$(git -C "$cloud" rev-parse HEAD)
short=${commit:0:7}
from=$cloud/gateway/internal/gateway/classes
copy=internal/connector/kiffclasses
work=$(mktemp -d)
go build -o "$work/kiffrepin" ./cmd/kiffrepin

# The token goes to git's pushes alone, in the environment of that one command:
# never into .git/config or a command line, so the connector tests below, which
# run code from the branch, can't read it (they also run without GH_TOKEN).
push() {
  local auth
  auth=$(printf 'x-access-token:%s' "${GH_TOKEN:-}" | base64 -w0)
  GIT_CONFIG_COUNT=1 GIT_CONFIG_KEY_0="http.https://github.com/.extraheader" GIT_CONFIG_VALUE_0="AUTHORIZATION: basic $auth" \
    git push --quiet origin "$@"
}

git config user.name "github-actions[bot]"
git config user.email "41898282+github-actions[bot]@users.noreply.github.com"
git fetch --quiet origin main
mkdir -p "$work/base"
git archive origin/main "$copy" | tar -x -C "$work/base"
base=$work/base/$copy

open=$(gh api "repos/$repo/pulls?head=${repo%%/*}:$branch&state=open" --jq '.[0].number // empty')
if [ -n "$open" ]; then
  git fetch --quiet origin "$branch"
  git checkout --quiet -B "$branch" "origin/$branch"
  if ! git merge --quiet --no-edit origin/main; then
    git merge --abort
    echo "::error::main doesn't merge into $branch on its own: a person merges it there (#$open)"
    exit 1
  fi
else
  # A pull request closed unmerged for this very commit: a person said no to it.
  # It isn't opened again until KIFF's tables move on (the lag check stays red).
  closed=$(gh api "repos/$repo/pulls?head=${repo%%/*}:$branch&state=closed&per_page=1" --jq '.[0] | select(.merged_at == null) | .title // empty')
  if [ "$closed" = "Fix: re-pin KIFF's class tables to cloud $short" ]; then
    echo "::notice::the re-pin to cloud $short was closed unmerged; nothing opened again"
    exit 0
  fi
  # A branch left from a merged or closed pull request goes; the copy starts again from main.
  if git ls-remote --exit-code --heads origin "$branch" >/dev/null; then
    push --delete "$branch"
  fi
  git checkout --quiet -B "$branch" origin/main
fi

state=$("$work/kiffrepin" copy -from "$from" -to "$copy" -base "$base" -commit "$commit" -change "changes/repin-$short.md")
if [ "$state" = same ] && [ -z "$open" ]; then
  echo "planque's copy is KIFF's tables at cloud $short"
  exit 0
fi

# One entry for this pull request: an earlier commit's goes, and one main has is a re-pin that merged, and stays.
if [ "$state" = changed ]; then
  for f in changes/repin-*.md; do
    [ "$f" = "changes/repin-$short.md" ] || git cat-file -e "origin/main:$f" 2>/dev/null || rm "$f"
  done
fi

# Only the copy and its entry, ever.
if other=$(git status --porcelain | grep -vE "^.. ($copy/[a-z0-9-]+\.json|$copy/SOURCE|changes/repin-[0-9a-f]{7}\.md)$"); then
  echo "::error::the re-pin changed more than the copy: $other"
  exit 1
fi

# The connector tests on the copy: a failure is said in the pull request, and
# a person pushes the fix on the branch.
: > "$work/tests"
if ! env -u GH_TOKEN -u GITHUB_TOKEN go test ./internal/connector/ > "$work/out" 2>&1; then
  grep -E -- '^(--- FAIL|    .*_test\.go:[0-9]+:|FAIL)' "$work/out" | head -40 > "$work/tests"
fi
pinned=$(awk '{print $4}' "$base/SOURCE")
since=$(gh api "repos/kiff/cloud/commits/$pinned" --jq .commit.committer.date)
gh api "repos/kiff/cloud/commits?path=gateway/internal/gateway/classes&sha=$commit&since=$since&per_page=100" \
  --jq ".[] | select(.sha != \"$pinned\") | \"\(.sha[0:7]) \(.commit.message | split(\"\n\")[0])\"" > "$work/commits"
"$work/kiffrepin" body -from "$from" -base "$base" -commit "$commit" -commits "$work/commits" -tests "$work/tests" > "$work/body"

if [ "$state" = changed ]; then
  git add -A "$copy" changes
  git commit --quiet -m "Fix: re-pin KIFF's class tables to cloud $short"
fi
if [ -n "$open" ] && [ "$(git rev-parse HEAD)" = "$(git rev-parse "origin/$branch")" ]; then
  echo "#$open is already cloud $short's tables on main"
  exit 0
fi
push "HEAD:refs/heads/$branch"

title="Fix: re-pin KIFF's class tables to cloud $short"
if [ -n "$open" ]; then
  gh api -X PATCH "repos/$repo/pulls/$open" -f title="$title" -F body=@"$work/body" --jq '"updated #\(.number)"'
else
  gh api "repos/$repo/pulls" -f title="$title" -f head="$branch" -f base=main -F body=@"$work/body" --jq '"opened #\(.number)"'
fi
# A push or pull request made with the workflow's own token starts no run, so
# ci.yml is started on the branch by hand, as for a pull request.
gh api -X POST "repos/$repo/actions/workflows/ci.yml/dispatches" -f ref="$branch" -f 'inputs[base]=main'
