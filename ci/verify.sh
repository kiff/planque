#!/usr/bin/env bash
# kiff-verify's run of this commit: the same commands as ci.yml's `checks` job and each of its `shard` jobs, in
# turn, and nothing else. The build holds no secret.
set -euo pipefail
cd "$(dirname "$0")/.."
bash tools/public-text.sh
pattern='kiff-cloud''#|kiff/kiff''-cloud'
if git grep -nE "$pattern" -- .; then echo "a private reference is in the tree" >&2; exit 1; fi
test -z "$(gofmt -l .)" || { gofmt -l .; exit 1; }
go vet ./... && go vet -tags live ./live
for s in planque/0/3 planque/1/3 planque/2/3; do bash tools/test-shard.sh --list "$s"; done | sort > "${TMPDIR:-/tmp}/shards.txt"
go test -list . ./internal/planque | grep -E '^(Test|Example|Fuzz)' | sort > "${TMPDIR:-/tmp}/all.txt"
diff "${TMPDIR:-/tmp}/all.txt" "${TMPDIR:-/tmp}/shards.txt" || { echo "the planque shards don't run every test exactly once" >&2; exit 1; }
for shard in planque/0/3 planque/1/3 planque/2/3 browserworker rest; do
  echo "== $shard"
  bash tools/test-shard.sh "$shard"
done
echo "verified: $(git rev-parse HEAD)"
