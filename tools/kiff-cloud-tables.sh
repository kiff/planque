#!/usr/bin/env bash
# KIFF's class tables from kiff/cloud, a public repository, into DIR: only
# gateway/internal/gateway/classes/*.json, at cloud's main or at COMMIT. Read
# with no token; nothing from it is run (cmd/kiffrepin reads each as JSON).
#
#   bash tools/kiff-cloud-tables.sh DIR [COMMIT]
#
# Prints the commit the tables are at.
set -euo pipefail
dir=${1:?usage: kiff-cloud-tables.sh DIR [COMMIT]}
commit=${2:-}
url=${KIFF_CLOUD_URL:-https://github.com/kiff/cloud}
rm -rf "$dir"
git init --quiet "$dir"
git -C "$dir" remote add origin "$url"
git -C "$dir" sparse-checkout set --no-cone '/gateway/internal/gateway/classes/*.json' >/dev/null
git -C "$dir" fetch --quiet --depth 1 --filter=blob:none origin "${commit:-main}"
git -C "$dir" -c advice.detachedHead=false checkout --quiet FETCH_HEAD
at=$(git -C "$dir" rev-parse HEAD)
if [ -n "$commit" ] && [ "$at" != "$commit" ]; then
  echo "::error::cloud answered $at for $commit" >&2
  exit 1
fi
echo "$at"
