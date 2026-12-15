#!/usr/bin/env bash
# Tests tools/chrome-builds-check.sh with no network: a small tafs of its own (a manifest at two versions and a
# packer that prints the builds line as chrome/store/package.py does), and a throwaway worktree of this checkout
# where each case adds one line to deploy/chrome-builds.txt on top of HEAD.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$(pwd)
tmp=$(mktemp -d)
wt="$tmp/wt"
git worktree add --quiet --detach "$wt" HEAD
trap 'git -C "$root" worktree remove --force "$wt" >/dev/null 2>&1; rm -rf "$tmp"' EXIT
start=$(git -C "$wt" rev-parse HEAD)
fail=0
g() { git -c user.name=t -c user.email=t@example.invalid "$@"; }

# The tafs: 0.9.1 with marks "look", 0.9.2 with "look full", then the fence, then 0.9.3 with "look full", then a
# packer that packs differently each time.
tafs="$tmp/tafs"
mkdir -p "$tafs/chrome/store"
git -C "$tafs" init --quiet --initial-branch=main
cat >"$tafs/chrome/store/package.py" <<'PY'
import hashlib, os, pathlib, sys, zipfile
root = pathlib.Path(__file__).resolve().parent.parent
out = pathlib.Path(sys.argv[sys.argv.index("--out") + 1])
out.mkdir(parents=True, exist_ok=True)
manifest = (root / "manifest.json").read_bytes()
noise = os.urandom(8) if (root / "store" / "NOISE").exists() else b""
with zipfile.ZipFile(out / "tafs-chrome.zip", "w") as z:
    z.writestr(zipfile.ZipInfo("manifest.json", (2020, 1, 1, 0, 0, 0)), manifest + noise)
marks = (root / "store" / "MARKS").read_text().strip()
version = __import__("json").loads(manifest)["version"]
print(f"builds line    {hashlib.sha256(manifest).hexdigest()} {version} {marks} (planque's deploy/chrome-builds.txt)")
PY
commit_version() { # <version> <marks>
	printf '{"version": "%s"}\n' "$1" >"$tafs/chrome/manifest.json"
	echo "$2" >"$tafs/chrome/store/MARKS"
	git -C "$tafs" add -A && g -C "$tafs" commit --quiet -m "$1"
}
commit_version 0.9.1 look
commit_version 0.9.2 "look full"
echo "the full scope's fence" >"$tafs/FENCE" && git -C "$tafs" add -A && g -C "$tafs" commit --quiet -m fence
fence=$(git -C "$tafs" rev-parse HEAD)
commit_version 0.9.3 "look full"
h1=$(printf '{"version": "0.9.1"}\n' | sha256sum | cut -d' ' -f1)
h2=$(printf '{"version": "0.9.2"}\n' | sha256sum | cut -d' ' -f1)
h3=$(printf '{"version": "0.9.3"}\n' | sha256sum | cut -d' ' -f1)

# want <0|1> <name> <line or "-" for a comment>: adds the line on top of the start and runs the check.
want() {
	git -C "$wt" checkout --quiet --detach "$start"
	if [[ "$3" == - ]]; then echo "# a comment only" >>"$wt/deploy/chrome-builds.txt"; else echo "$3" >>"$wt/deploy/chrome-builds.txt"; fi
	g -C "$wt" commit --quiet --no-verify -am "case: $2"
	local got=0
	(cd "$wt" && BASE="$start" TAFS="$tafs" FENCE="${use_fence:-$fence}" bash tools/chrome-builds-check.sh >"$tmp/out" 2>&1) || got=1
	# A refusal is the check's own, never a script that didn't run.
	if [[ "$got" == 1 ]] && ! grep -q "^::error::deploy/chrome-builds.txt: " "$tmp/out"; then got="1, with no refusal of its own"; fi
	if [[ "$got" != "$1" ]]; then echo "FAIL $2: exit $got, want $1"; sed 's/^/     /' "$tmp/out"; fail=1; else echo "ok   $2"; fi
}

want 0 "a comment only: nothing to check"                      -
want 0 "the build tafs packs for 0.9.1, with its mark"          "$h1 0.9.1 look"
want 0 "a build from after the fence, with full"                "$h3 0.9.3 look full"
want 0 "a build from before the fence, full left off"           "$h2 0.9.2 look"
want 1 "a build from before the fence kept full"                "$h2 0.9.2 look full"
want 1 "another hash for 0.9.3"                                 "${h1} 0.9.3 look full"
want 1 "a mark the build doesn't carry (full on 0.9.1)"         "$h1 0.9.1 look full"
want 1 "a mark left off (0.9.3 without full)"                   "$h3 0.9.3 look"
want 1 "a version no commit on tafs's main sets"                "$h2 0.9.9 look full"
want 1 "a line with no version"                                 "$h2"
use_fence=$(printf '%040d' 0) want 1 "a fence commit tafs's main doesn't have" "$h1 0.9.1 look"

# A packer that doesn't give the same bytes twice: the line it prints is right, and it's still refused.
touch "$tafs/chrome/store/NOISE"; printf '{"version": "0.9.4"}\n' >"$tafs/chrome/manifest.json"
git -C "$tafs" add -A && g -C "$tafs" commit --quiet -m 0.9.4
h4=$(printf '{"version": "0.9.4"}\n' | sha256sum | cut -d' ' -f1)
want 1 "a build that packs to different bytes twice"            "$h4 0.9.4 look full"

exit "$fail"
