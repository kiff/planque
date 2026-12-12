#!/usr/bin/env bash
# Each line a change adds to deploy/chrome-builds.txt must be a build anyone can make again from kiff/tafs: the
# commit on tafs's main that set the line's version is packed twice (chrome/store/package.py), the two zips must
# be the same bytes, and the builds line the packing prints must be the added line, marks and all. A line that
# names no such commit, packs differently twice or prints another line is refused, so only a build that was
# reviewed and merged in tafs can pair.
#
# BASE is the ref the change is read against (origin/main for a pull request). TAFS is a clone of kiff/tafs with
# its main's history; when it's unset and a line was added, the public repository is cloned for it.
set -euo pipefail
cd "$(dirname "$0")/.."
base=${BASE:?BASE: the ref the change is read against}
list=deploy/chrome-builds.txt

added=$(git diff "$base" HEAD -- "$list" | sed -n 's/^+\([^+].*\)$/\1/p' | grep -v '^[[:space:]]*#' | grep -v '^[[:space:]]*$' || true)
if [[ -z "$added" ]]; then
	echo "no build added to $list"
	exit 0
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
tafs=${TAFS:-}
if [[ -z "$tafs" ]]; then
	tafs="$work/tafs"
	git clone --quiet --filter=blob:none --single-branch --branch main https://github.com/kiff/tafs "$tafs"
fi

# The commit on tafs's main that set <version> in chrome/manifest.json: the first, oldest first, whose manifest says it.
set_by() {
	local c
	for c in $(git -C "$tafs" log --reverse --format=%H main -- chrome/manifest.json); do
		if git -C "$tafs" show "$c:chrome/manifest.json" 2>/dev/null |
			python3 -c 'import json,sys; sys.exit(0 if json.load(sys.stdin).get("version") == sys.argv[1] else 1)' "$1"; then
			echo "$c"
			return 0
		fi
	done
	return 1
}

fail=0
while read -r line; do
	read -ra f <<<"$line"
	want="${f[*]}"
	version=${f[1]:-}
	if [[ ${#f[@]} -lt 2 ]]; then
		echo "::error::$list: \"$line\" isn't <hash> <version> [marks]"; fail=1; continue
	fi
	if ! commit=$(set_by "$version"); then
		echo "::error::$list: no commit on tafs's main sets version $version, so \"$want\" names no build anyone can make"; fail=1; continue
	fi
	src="$work/src-$version"
	mkdir -p "$src"
	git -C "$tafs" archive "$commit" chrome | tar -x -C "$src"
	if ! python3 "$src/chrome/store/package.py" --out "$work/one-$version" >"$work/one-$version.log" 2>&1 ||
		! python3 "$src/chrome/store/package.py" --out "$work/two-$version" >/dev/null 2>&1; then
		echo "::error::$list: tafs $commit doesn't pack: $(tail -1 "$work/one-$version.log")"; fail=1; continue
	fi
	if ! cmp -s "$work/one-$version"/*.zip "$work/two-$version"/*.zip; then
		echo "::error::$list: tafs $commit packs to different bytes twice, so version $version isn't a build anyone can make again"; fail=1; continue
	fi
	got=$(sed -n 's/^builds line[[:space:]]*\(.*\) (planque.*$/\1/p' "$work/one-$version.log")
	read -ra g <<<"$got"
	if [[ "${g[*]}" != "$want" ]]; then
		echo "::error::$list: \"$want\" isn't the build tafs $commit packs, which is \"${g[*]}\""; fail=1; continue
	fi
	echo "ok   $want (tafs $commit, packed twice, the same bytes: $(sha256sum "$work/one-$version"/*.zip | cut -c1-16)…)"
done <<<"$added"
exit "$fail"
