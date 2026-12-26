#!/usr/bin/env bash
# image-check.sh TASK PROXY: the pay task's image and its proxy's start as they are, before anybody pays with them. The task's
# Chromium opens a page, its program runs under tini and timeout and ends by itself with no payment to make, the proxy listens, and
# neither image has Perl, which nothing there runs. Each is asked inside the image, so one that can't be read fails. Nothing here
# reaches a network, and no key is given.
set -euo pipefail
task=${1:?usage: image-check.sh TASK PROXY} proxy=${2:?usage: image-check.sh TASK PROXY}
name=pay-image-check-$$
trap 'docker rm -f "$name" >/dev/null 2>&1 || true' EXIT
fail() { echo "$1" >&2; exit 1; }

for image in "$task" "$proxy"; do
  docker run --rm --network none --entrypoint /bin/sh "$image" -c '
    ! command -v perl && ! dpkg-query -W -f "\${db:Status-Status}\n" perl-base 2>/dev/null | grep -qx installed' ||
    fail "$image has Perl in it, or couldn't be read"
done

# The flags are the pay task's own (internal/browserworker/cdp.go).
page=$(docker run --rm --network none --entrypoint /usr/bin/chromium-headless-shell "$task" \
  --no-sandbox --disable-gpu --disable-dev-shm-usage --dump-dom 'data:text/html,<p>opened</p>' 2>/dev/null) || fail "the task's Chromium doesn't start"
[[ $page == *'<p>opened</p>'* ]] || fail "the task's Chromium opened no page"

# With no assignment the task has nothing to pay: it says so, and ends with 1.
code=0
said=$(docker run --rm --network none "$task" 2>&1) || code=$?
[[ $code == 1 && $said == *'"paytask ended"'* ]] || fail "the task's program doesn't start: it ended with $code"

docker run -d --name "$name" --network none -e PAY_CLUSTER=none -e AWS_REGION=eu-west-1 -e PLANQUE_PAY_URL=https://pay.example "$proxy" >/dev/null
for _ in $(seq 1 30); do
  said=$(docker logs "$name" 2>&1) || true
  if [[ $said == *'"payproxy listening"'* ]]; then
    echo "the pay task's image opens a page and runs its program, its proxy listens, and neither has Perl"
    exit 0
  fi
  sleep 1
done
fail "the pay proxy doesn't listen"
