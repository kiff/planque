#!/usr/bin/env bash
# environ-check.sh IMAGE: no process in the running worker image holds the agent's seeds in its
# environment.
#
# A process's /proc/<pid>/environ keeps the environment it was started with for its whole life,
# and any process of the same user may read it: Chromium runs as the worker's user. The container
# is started as the task starts it, with synthetic seeds in PLANQUE_AGENT_KEYS, a read-only root
# and /tmp its own. Once the worker listens, a session is started, so Chromium and its own
# processes run, and every process's environ is read: as the worker's
# user, as Chromium would, and as root with every capability, which also reads the worker's own
# (non-dumpable) one and must read them all. None may hold a seed. The reader starts under
# `env -i`: docker exec hands a process the container's configured environment, seeds included,
# which no process of the task itself would have. Nothing here prints an environment. PID 1 must
# be readable as the worker's user, so the check can't pass by reading nothing, and it must be
# tini, which reaps what Chromium leaves.
set -euo pipefail

image=${1:?usage: environ-check.sh IMAGE}
seed() { head -c 32 /dev/urandom | base64 | tr '+/' '-_' | tr -d '=\n'; }
one=$(seed)
two=$(seed)
key=$(seed)
name=environ-check-$$
cleanup() { docker rm -f "$name" >/dev/null 2>&1 || true; }
trap cleanup EXIT

docker run -d --name "$name" --read-only --tmpfs /tmp:mode=1777 -p 127.0.0.1::8787 \
  -e PLANQUE_WORKER_KEY_SHA256="$(printf '%s' "$key" | sha256sum | cut -d' ' -f1)" \
  -e PLANQUE_AGENT_ORIGIN=https://agent.example \
  -e PLANQUE_AGENT_KEYS="$one,$two" \
  "$image" >/dev/null

# logged LINE: the worker's log so far holds LINE. The log is read whole first: piped into
# `grep -q`, which stops at the first match, a docker logs still writing gets SIGPIPE, and
# under pipefail the pipeline fails though the line is there.
logged() {
  local logs
  logs=$(docker logs "$name" 2>&1) || true
  grep -qF -- "$1" <<<"$logs"
}

up=""
for _ in $(seq 1 60); do
  if logged '"browser worker listening"'; then up=1; break; fi
  if [[ "$(docker inspect -f '{{.State.Running}}' "$name")" != true ]]; then break; fi
  sleep 1
done
if [[ -z "$up" ]]; then
  echo "the worker didn't start:" >&2
  docker logs "$name" >&2 || true
  exit 1
fi
if ! logged '"web bot auth on"'; then
  echo "the seeds didn't reach the worker:" >&2
  docker logs "$name" >&2
  exit 1
fi

# A session, so Chromium runs: its processes are read too.
port=$(docker port "$name" 8787/tcp | head -n1 | sed 's/.*://')
if ! curl -sf --max-time 60 -H "Planque-Worker-Key: $key" -H 'Content-Type: application/json' \
    -d '{"grant":"g-environ-check"}' "http://127.0.0.1:$port/sessions" >/dev/null; then
  echo "no session could be started:" >&2
  docker logs "$name" >&2
  exit 1
fi

# One line per process: its pid, its command, then its environ (or "unreadable"). A process that
# ended while the list was read (the reader's own subshells) is left out.
read_all='for p in /proc/[0-9]*; do
  pid=${p#/proc/}
  cmd=$(tr "\0\n" "  " < "$p/cmdline" 2>/dev/null || true)
  if env=$(tr "\0\n" "  " < "$p/environ" 2>/dev/null); then
    printf "%s|%s|%s\n" "$pid" "$cmd" "$env"
  elif [ -d "$p" ]; then
    printf "%s|%s|unreadable\n" "$pid" "$cmd"
  fi
done'

as() {
  if [[ $1 == 0 ]]; then docker exec --privileged -u 0 "$name" env -i /bin/sh -c "$read_all" 2>/dev/null
  else docker exec -u "$1" "$name" env -i /bin/sh -c "$read_all" 2>/dev/null; fi
}
fail=0
for user in worker 0; do
  seen=$(as "$user")
  procs=$(grep -c '' <<<"$seen")
  if grep -qe "$one" -e "$two" -e 'PLANQUE_AGENT_KEYS=' <<<"$seen"; then
    echo "as user $user, a process holds the agent's seeds in its environment:" >&2
    grep -e "$one" -e "$two" -e 'PLANQUE_AGENT_KEYS=' <<<"$seen" | cut -d'|' -f1,2 >&2
    fail=1
  fi
  first=$(grep '^1|' <<<"$seen" || true)
  if [[ "$first" != "1|/usr/bin/tini -- /usr/local/bin/browserworker"* ]]; then
    echo "as user $user, PID 1 isn't tini starting the worker: ${first%%|*}|$(cut -d'|' -f2 <<<"$first")" >&2
    fail=1
  fi
  if [[ "$first" == *'|unreadable' ]] || [[ "$first" != *PLANQUE_WORKER_LISTEN=* ]]; then
    echo "as user $user, PID 1's environment couldn't be read, so the check proves nothing" >&2
    fail=1
  fi
  if [[ $user == 0 ]] && grep -q '|unreadable$' <<<"$seen"; then
    echo "as root, some processes' environments couldn't be read:" >&2
    grep '|unreadable$' <<<"$seen" | cut -d'|' -f1,2 >&2
    fail=1
  fi
  chrome=$(grep -c '^[0-9]*|[^|]*chromium' <<<"$seen" || true)
  if [[ $chrome == 0 ]]; then
    echo "as user $user, no Chromium process was read" >&2
    fail=1
  fi
  if [[ $fail == 0 ]]; then echo "as user $user: $procs processes read ($chrome Chromium's), none holds a seed"
  else echo "as user $user: $procs processes read ($chrome Chromium's): FAILED"; fi
done
if [[ $fail != 0 ]]; then exit 1; fi
# The worker under tini was started with the seeds' pipe, and reads them from it: in memory only.
below=$(as 0 | grep -v '^1|')
if ! grep -q 'PLANQUE_AGENT_KEYS_FD=' <<<"$below"; then
  echo "the worker wasn't started with the seeds' pipe" >&2
  exit 1
fi
echo "no process in $image holds the agent's seeds in its environment"

# The browser ran above without Perl, which the image leaves out (the Dockerfile says why). Read
# inside, so a container that can't answer fails the check.
if ! docker exec -u 0 "$name" env -i PATH=/usr/bin:/bin /bin/sh -c '
    ! command -v perl && ! dpkg-query -W -f "\${db:Status-Status}\n" perl-base 2>/dev/null | grep -qx installed'; then
  echo "$image has Perl in it, which nothing there runs, or couldn't be read" >&2
  exit 1
fi
echo "$image has no Perl"
