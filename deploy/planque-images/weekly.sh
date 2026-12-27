#!/usr/bin/env bash
# weekly.sh: the updates of the browser worker and the pay task, as images.yml runs them after a build of main.
#
#   deploy/planque-images/weekly.sh wait <build id>            the week's build: wait for it to end, refuse unless it succeeded
#   deploy/planque-images/weekly.sh scan <40-hex sha> [part]   the part's image built from that commit, checked (aws.sh
#                                                              verify), its scan waited for: its digest, or a refusal
#                                                              when the scan found anything critical or gave no verdict.
#                                                              A part is worker (the default), pay-task or pay-proxy
#   deploy/planque-images/weekly.sh roll <40-hex sha> <digest> the worker onto that image, then read back; rolled back
#                                                              to the task it ran if it doesn't come up
#   deploy/planque-images/weekly.sh readback <40-hex sha> <digest>  the read-back alone
#   deploy/planque-images/weekly.sh age                        the live worker image's age: fails at 8 days or more
#   deploy/planque-images/weekly.sh paycommit                  the commit the live pay task was built from
#   deploy/planque-images/weekly.sh payroll <40-hex sha> <task digest> <proxy digest>  the pay task and its proxy onto those
#                                                              images, the pay network checked; both put back if it doesn't hold
#   deploy/planque-images/weekly.sh roles                      print the three roles CI needs (PLANQUE_IMAGES_APPLY=1 makes them)
#
# roll changes one thing: the worker's task definition gets a new revision with only its image changed, to the digest
# scan returned, and the service rolls onto it. Its key's hash, the agent's secret, CPU, memory and network are carried
# as they are, never read out or printed. It refuses a task definition that isn't the press's shape (one container
# named worker, the planque-browser-exec execution role, no task role, an image of planque-browser in this account), so
# a hand change is never carried forward without being seen. The image is tagged live-<time> (aws.sh live) so its
# repository keeps it. The read-back needs all of: the service's one deployment on the new revision with every task
# running; each task on that revision, running that digest; and planque's /healthz, which asks the worker, naming that commit as
# browser_commit with the worker current. When any fails, the service goes back to the revision it ran, and the job is
# red.
#
# payroll does the same for the pay task (deploy/pay/aws.sh makes the rest: its network, roles, secret and settings). The proxy
# goes first, with no payment cut (guarded, swap). Then the pay task's new image is registered under a family of its own,
# planque-pay-check, which nothing starts by itself, and the task's own network check (PAY_CHECK=network) runs on it, out
# through the new proxy. Only when that holds is it registered as planque-pay, whose newest revision planque starts for each
# payment. So no payment is ever made by an image that wasn't checked, also when a run is cancelled halfway. When any of it
# fails, the proxy goes back to the revision it ran, the same way.
#
# The roles, for GitHub's OIDC (the `sub` copied from the deploy role's trust, as aws.sh does, or PLANQUE_IMAGES_OIDC_SUB):
# - planque-worker-check, for main's CI (sub ...:ref:refs/heads/main): reads only. The image builds (CodeBuild's
#   planque-images), the three image repositories' images and their scan findings, and the worker's and the pay
#   proxy's services, their tasks and task definitions.
# - planque-worker-roll, for the `worker` environment only (sub ...:environment:worker): the reads, plus a new
#   revision of the worker's task definition, the worker service's update, passing planque-browser-exec to ECS tasks
#   and nothing else, and a live tag on a browser image already in its repository (BatchGetImage and PutImage there:
#   no layer upload, and tags are immutable, so it can't add an image or move a tag). The environment's own rules hold
#   who may approve a run and that only main deploys to it; the role trusts that environment's token alone.
# - planque-pay-roll, for the `pay` environment only (sub ...:environment:pay), so that a yes to a browser image is never
#   one to what pays: the reads, plus a new revision of the
#   pay parts' own task definitions, the proxy service's update, protecting and stopping a task of the pay cluster, one
#   run of the check's own family there, passing the pay parts' three roles to ECS tasks and nothing else, and a live tag
#   as above. It can't read the pay task's key itself, and it can start the task whose role does: whoever holds it decides
#   what code pays, which is why it has an approval of its own.
#
# Never prints account ids or ARNs: a revision is named by its number.
set -euo pipefail

REGION=${PLANQUE_IMAGES_REGION:-eu-west-1}
APPLY=${PLANQUE_IMAGES_APPLY:-}
CLUSTER=planque-browser
SERVICE=worker
REPO=planque-browser
EXEC_ROLE=planque-browser-exec
PAY=planque-pay # the pay cluster, and the pay task's family
# How long payroll waits, in looks of 15 seconds. Its longest way is the proxy swapped, the check, and the proxy swapped back, and
# it has to end inside its job, its role's hour and the proxies' protection (weekly_test.py holds the sum).
PAY_UP=20      # 5 minutes: the new proxy comes up beside the old
PAY_QUIET=24   # 6: no payment runs (a pay task is killed at 300 s)
PAY_SETTLE=12  # 3, and 3 more for its tasks: the service on one revision again
PAY_CHECK=28   # 7: the network check (killed at 300 s, and it boots first)
PROJECT=planque-images
CHECK_ROLE=planque-worker-check
ROLL_ROLE=planque-worker-roll
PAY_ROLL_ROLE=planque-pay-roll
DEPLOY_ROLE=planque-github-deploy
OIDC_HOST=token.actions.githubusercontent.com
OIDC_SUB=${PLANQUE_IMAGES_OIDC_SUB:-}
PUBLIC_URL=${PLANQUE_PUBLIC_URL:-https://planque.kiff.dev}
TAG="Key=Purpose,Value=$PROJECT"
export AWS_PAGER=""
HERE=$(cd "$(dirname "$0")" && pwd)
AWS_BIN=$(command -v aws) || { echo "the AWS CLI isn't installed" >&2; exit 1; }
aws() { "$AWS_BIN" --region "$REGION" "$@"; }
log() { echo "$(date -u +%H:%M:%SZ) $*" >&2; }
die() { echo "$*" >&2; exit 1; }
py() { python3 "$HERE/weekly.py" "$@"; }
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
do_() { if [ -n "$APPLY" ]; then "$@"; else log "would: ${*:1:4} …"; fi; }

account() {
  local acct; acct=$(aws sts get-caller-identity --query Account --output text)
  # In a public repository's CI log, the account id is masked wherever a command prints it.
  if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::add-mask::$acct" >&2; fi
  echo "$acct"
}

wait_build() { # build id
  local id=${1:-} i state
  [[ $id =~ ^$PROJECT:[0-9a-f-]{36}$ ]] || die "usage: wait <$PROJECT:<uuid>>"
  for i in $(seq 1 80); do # 40 minutes: a build takes 10 to 20
    aws codebuild batch-get-builds --ids "$id" --output json > "$TMP/build"
    state=$(py build "$TMP/build") || die "the week's build didn't succeed: no update"
    if [ "$state" = succeeded ]; then log "the week's build succeeded"; return; fi
    sleep 30
  done
  die "the week's build still runs after 40 minutes: no update"
}

part() { # part: sets PART, and its cluster, service, repository and image's name in aws.sh verify
  PART=$1
  case "$1" in
    worker) P_CLUSTER=$CLUSTER P_SERVICE=$SERVICE P_REPO=$REPO P_IMAGE=browser ;;
    pay-task) P_CLUSTER=$PAY P_SERVICE="" P_REPO=$PAY-task P_IMAGE=pay-task ;;
    pay-proxy) P_CLUSTER=$PAY P_SERVICE=payproxy P_REPO=$PAY-proxy P_IMAGE=pay-proxy ;;
    *) die "no part '$1': worker, pay-task or pay-proxy" ;;
  esac
}

scan() { # sha [part]
  local sha=${1:-} line digest i state
  [[ $sha =~ ^[0-9a-f]{40}$ ]] || die "usage: scan <40-hex sha> [worker|pay-task|pay-proxy]"
  part "${2:-worker}"
  account >/dev/null
  line=$(PLANQUE_IMAGES_REGION=$REGION bash "$HERE/aws.sh" verify "$sha" | awk -v n="$P_IMAGE" '$1 == n') && [ -n "$line" ] ||
    die "no checked $P_IMAGE image of ${sha:0:12}: no update"
  digest=$(awk '{print $2}' <<<"$line" | sed 's/.*@//')
  [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "the $P_IMAGE image has no digest: no update"
  log "$P_IMAGE image $P_REPO@$digest, $(awk '{print $3}' <<<"$line")"
  for i in $(seq 1 40); do # 20 minutes
    aws ecr describe-image-scan-findings --repository-name "$P_REPO" --image-id imageDigest="$digest" \
      --max-results 1 --output json > "$TMP/scan" 2>/dev/null || echo '{}' > "$TMP/scan"
    state=$(py scan "$TMP/scan") || exit 1
    if [ "$state" = clean ]; then log "its scan found nothing critical"; echo "$digest"; return; fi
    sleep 30
  done
  die "the image's scan gave no verdict in 20 minutes: no update"
}

current() { # the revision the part's service runs now, as its ARN, into $TMP
  aws ecs describe-services --cluster "$P_CLUSTER" --services "$P_SERVICE" --output json > "$TMP/service"
  py service "$TMP/service" "$PART"
}

settled() { # digest arn [looks] [looks]: the part's service runs that revision alone, every task of it on that image
  local digest=$1 arn=$2 i state arns
  for i in $(seq 1 "${3:-60}"); do # 15 minutes, for the worker
    aws ecs describe-services --cluster "$P_CLUSTER" --services "$P_SERVICE" --output json > "$TMP/service"
    state=$(py rolled "$TMP/service" "$arn" "$PART") || return 1
    [ "$state" = done ] && break
    sleep 15
  done
  [ "$state" = done ] || { log "the service didn't settle on revision ${arn##*:} in time"; return 1; }
  log "the service runs revision ${arn##*:} alone"
  state=""
  for i in $(seq 1 "${4:-24}"); do # 6 minutes: a task ends with its session, and the next one takes a while to start
    arns=$(aws ecs list-tasks --cluster "$P_CLUSTER" --service-name "$P_SERVICE" --desired-status RUNNING --query taskArns --output text)
    [ -n "$arns" ] && [ "$arns" != None ] || { sleep 15; continue; }
    # shellcheck disable=SC2086 # the task ARNs, one word each
    aws ecs describe-tasks --cluster "$P_CLUSTER" --tasks $arns --output json > "$TMP/tasks"
    state=$(py tasks "$TMP/tasks" "$arn" "$digest" "$PART") || return 1
    [ "$state" = ok ] && break
    sleep 15
  done
  [ "$state" = ok ] || { log "no task of the $PART ran in time"; return 1; }
  log "every task runs $digest"
}

readback() { # sha digest arn
  local sha=$1 digest=$2 arn=$3 i live
  settled "$digest" "$arn" || return 1
  for i in $(seq 1 20); do # 5 minutes: planque reads the worker's build at most once a minute
    live=$(curl -sf --max-time 20 "$PUBLIC_URL/healthz" | jq -r '[.browser // "none", .browser_commit // ""] | join(" ")' || true)
    if [ "$live" = "current $sha" ]; then log "planque's /healthz: browser current, browser_commit ${sha:0:12}"; return 0; fi
    sleep 15
  done
  log "planque's /healthz says '${live:-nothing}', not 'current ${sha:0:12}…'"
  return 1
}

# register <arn> <image> [family]: a new revision of that task definition, only its image changed; its ARN. With a family, the
# same under that name, where nothing starts it by itself. Registering is the last
# thing it does: when it fails, there is no new revision. Each step says so itself, since it's also called in an if.
register() {
  aws ecs describe-task-definition --task-definition "$1" --output json > "$TMP/taskdef" || return 1
  py taskdef "$TMP/taskdef" "$2" "$PART" ${3:+"$3"} > "$TMP/new.json" || return 1
  aws ecs register-task-definition --cli-input-json "file://$TMP/new.json" --query taskDefinition.taskDefinitionArn --output text > "$TMP/new" || return 1
  log "$PART: revision $(sed 's/.*://' "$TMP/new") of ${3:-its family} registered, with the image ${2##*/} and nothing else changed"
  cat "$TMP/new"
}

# next <arn> <image>: the same for an image that goes live now: tagged first, so that its repository keeps it.
next() { PLANQUE_IMAGES_REGION=$REGION bash "$HERE/aws.sh" live "$2" && register "$1" "$2"; }

onto() { # arn: the part's service onto that revision
  aws ecs update-service --cluster "$P_CLUSTER" --service "$P_SERVICE" --task-definition "$1" --query service.status --output text >/dev/null
}

roll() { # sha digest
  local sha=${1:-} digest=${2:-} acct img old new
  [[ $sha =~ ^[0-9a-f]{40}$ && $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "usage: roll <40-hex sha> <sha256:digest>"
  part worker
  acct=$(account)
  img=$acct.dkr.ecr.$REGION.amazonaws.com/$REPO@$digest
  old=$(current) || die "no worker service to update"
  new=$(next "$old" "$img") || exit 1
  onto "$new"
  log "the worker rolls from revision ${old##*:} to ${new##*:}"
  if ! readback "$sha" "$digest" "$new"; then
    log "rolling the worker back to revision ${old##*:}"
    onto "$old"
    aws ecs wait services-stable --cluster "$CLUSTER" --services "$SERVICE" || log "it isn't stable yet: look at the service"
    die "the worker didn't come up on $REPO@$digest: it's back on revision ${old##*:}"
  fi
  log "the worker runs ${sha:0:12} ($REPO@$digest)"
}

paycommit() {
  local digest
  account >/dev/null
  digest=$(aws ecs describe-task-definition --task-definition "$PAY" --query 'taskDefinition.containerDefinitions[0].image' --output text | sed -n 's/.*@\(sha256:[0-9a-f]\{64\}\)$/\1/p')
  [ -n "$digest" ] || die "the live pay task doesn't name its image by a digest"
  aws ecr describe-images --repository-name "$PAY-task" --image-ids imageDigest="$digest" --output json > "$TMP/image"
  py commit "$TMP/image"
}

paynetwork() { # the pay tasks' own subnet and security group, as deploy/pay/aws.sh tags them
  local net sg
  net=$(aws ec2 describe-subnets --filters "Name=tag:Name,Values=$PAY-tasks" --query 'Subnets[].SubnetId' --output text)
  sg=$(aws ec2 describe-security-groups --filters "Name=tag:Name,Values=$PAY-task" --query 'SecurityGroups[].GroupId' --output text)
  [[ $net =~ ^subnet-[0-9a-f]+$ && $sg =~ ^sg-[0-9a-f]+$ ]] || die "no one pay network: run deploy/pay/aws.sh"
  echo "awsvpcConfiguration={subnets=[$net],securityGroups=[$sg],assignPublicIp=DISABLED}"
}

holds() { # digest arn network: the pay task's network check, run once on that revision
  local t i
  t=$(aws ecs run-task --cluster "$PAY" --task-definition "$2" --launch-type FARGATE --count 1 --started-by check --network-configuration "$3" \
    --overrides '{"containerOverrides":[{"name":"pay","environment":[{"name":"PAY_CHECK","value":"network"}]}]}' --query 'tasks[0].taskArn' --output text) || return 1
  [[ $t == arn:* ]] || { log "the network check didn't start"; return 1; }
  for i in $(seq 1 "$PAY_CHECK"); do
    aws ecs describe-tasks --cluster "$PAY" --tasks "$t" --output json > "$TMP/check" || return 1
    [ "$(jq -r '.tasks[0].lastStatus // ""' "$TMP/check")" = STOPPED ] && break
    sleep 15
  done
  py checked "$TMP/check" "$2" "$1" >/dev/null
}

# A payment goes out through one proxy from its start to its end, and that proxy closes the moment ECS stops it. So a swap
# never leaves the stopping to ECS: guarded protects the running proxies from the deployment, the new one comes up beside
# them, and they're stopped once no payment runs. A payment can still begin in the second between that look and the stop.
# It should find the new proxy, since it boots for longer than the old ones take to end; that's no hold, so begun reads which
# ones there were, and the run names each.
guarded() { # the pay proxies that run now, protected for an hour; refused if one of them isn't
  local old failed
  old=$(aws ecs list-tasks --cluster "$PAY" --service-name payproxy --desired-status RUNNING --query taskArns --output text) || return 1
  [ -n "$old" ] && [ "$old" != None ] || return 0
  # shellcheck disable=SC2086 # the task ARNs, one word each
  failed=$(aws ecs update-task-protection --cluster "$PAY" --tasks $old --protection-enabled --expires-in-minutes 60 --query 'length(failures)' --output text) || return 1
  [ "$failed" = 0 ] || return 1
  echo "$old"
}

begun() { # since (epoch seconds): the pay tasks begun since then, running or ended, one line each: its id and when
  local ids="" more state
  for state in RUNNING STOPPED; do # ECS lists an ended task for an hour
    more=$(aws ecs list-tasks --cluster "$PAY" --family "$PAY" --desired-status "$state" --query taskArns --output text) || return 1
    [ "$more" = None ] || ids="$ids $more"
  done
  [ -n "${ids// /}" ] || return 0
  # shellcheck disable=SC2086 # the task ARNs, one word each
  aws ecs describe-tasks --cluster "$PAY" --tasks $ids --output json > "$TMP/begun" || return 1
  py begun "$TMP/begun" "$1"
}

swap() { # digest arn the guarded proxies: the pay proxy onto that revision
  local digest=$1 arn=$2 old=$3 i state="" t paying="" looked during
  onto "$arn" || return 1
  for i in $(seq 1 "$PAY_UP"); do
    aws ecs describe-services --cluster "$PAY" --services payproxy --output json > "$TMP/service" || return 1
    state=$(py up "$TMP/service" "$arn" pay-proxy) || return 1
    [ "$state" = up ] && break
    sleep 15
  done
  [ "$state" = up ] || { log "the pay proxy didn't come up in 5 minutes"; return 1; }
  for i in $(seq 1 "$PAY_QUIET"); do
    looked=$(date +%s)
    paying=$(aws ecs list-tasks --cluster "$PAY" --family "$PAY" --desired-status RUNNING --query 'length(taskArns)' --output text) || return 1
    [ "$paying" = 0 ] && break
    log "a payment is under way: the proxy it goes out through stays"
    sleep 15
  done
  [ "$paying" = 0 ] || { log "payments ran for 6 minutes on end: the proxies they may go out through stay, protected for the hour"; return 1; }
  for t in $old; do
    aws ecs stop-task --cluster "$PAY" --task "$t" --reason "replaced, with no payment under way" --query task.desiredStatus --output text >/dev/null || return 1
  done
  # Nothing is done to one that's found: it goes on, or it has ended. It isn't tried again by anybody before the shop's order
  # and planque's record of its charge are read.
  during=$(begun "$looked") || { log "WHICH PAYMENTS BEGAN DURING THE SWAP COULDN'T BE READ: read them by hand before any is tried again"; return 1; }
  if [ -n "$during" ]; then
    while read -r t; do
      log "A PAYMENT BEGAN DURING THE SWAP: $t. Read the shop's order and its charge record before it's tried again or reported"
      if [ -n "${GITHUB_ACTIONS:-}" ]; then echo "::warning::a payment began while the pay proxy was swapped: $t. Read the shop's order and its charge record first" >&2; fi
    done <<<"$during"
  fi
  settled "$digest" "$arn" "$PAY_SETTLE" "$PAY_SETTLE"
}

payroll() { # sha, the pay task's digest, the pay proxy's
  local sha=${1:-} task=${2:-} proxy=${3:-} host net old_proxy new_proxy old candidate digest
  [[ $sha =~ ^[0-9a-f]{40}$ && $task =~ ^sha256:[0-9a-f]{64}$ && $proxy =~ ^sha256:[0-9a-f]{64}$ ]] ||
    die "usage: payroll <40-hex sha> <the task's sha256:digest> <the proxy's sha256:digest>"
  host=$(account).dkr.ecr.$REGION.amazonaws.com
  net=$(paynetwork) || exit 1
  part pay-proxy
  old_proxy=$(current) || die "no pay proxy to update"
  new_proxy=$(next "$old_proxy" "$host/$P_REPO@$proxy") || exit 1
  old=$(guarded) || die "the running pay proxy can't be kept for a payment under way: nothing was replaced"
  # In ifs, so that a failure still puts the proxy back.
  if swap "$proxy" "$new_proxy" "$old"; then
    part pay-task
    if candidate=$(register "$PAY" "$host/$P_REPO@$task" "$PAY-check") && holds "$task" "$candidate" "$net" &&
      next "$PAY" "$host/$P_REPO@$task" >/dev/null; then
      log "the pay task runs ${sha:0:12} ($P_REPO@$task), its proxy $PAY-proxy@$proxy, and the pay network holds"
      return
    fi
  fi
  part pay-proxy
  digest=$(aws ecs describe-task-definition --task-definition "$old_proxy" --query 'taskDefinition.containerDefinitions[0].image' --output text | sed 's/.*@//') || digest=""
  old=$(guarded) || die "the pay task is as it was, and ITS PROXY STAYS ON THE NEW REVISION ${new_proxy##*:}: it can't be put back without cutting a payment"
  swap "$digest" "$old_proxy" "$old" || die "the pay task is as it was, and ITS PROXY ISN'T BACK on revision ${old_proxy##*:}: look at the service"
  die "the pay task didn't come up on ${sha:0:12}: it and its proxy (revision ${old_proxy##*:}) are as they were"
}

readback_now() { # sha digest
  local sha=${1:-} digest=${2:-} arn
  part worker
  [[ $sha =~ ^[0-9a-f]{40}$ && $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "usage: readback <40-hex sha> <sha256:digest>"
  arn=$(current) || die "no worker service"
  readback "$sha" "$digest" "$arn" || die "the read-back failed"
}

age() {
  local arns digest days
  part worker
  account >/dev/null
  current >/dev/null || die "no worker service"
  if [ "$(jq -r '.services[0].desiredCount' "$TMP/service")" = 0 ]; then log "the worker is scaled to 0: no live image"; return; fi
  arns=$(aws ecs list-tasks --cluster "$CLUSTER" --service-name "$SERVICE" --desired-status RUNNING --query taskArns --output text)
  [ -n "$arns" ] && [ "$arns" != None ] || die "the worker should run, and no task of it does"
  # shellcheck disable=SC2086 # the task ARNs, one word each
  aws ecs describe-tasks --cluster "$CLUSTER" --tasks $arns --output json > "$TMP/tasks"
  digest=$(py image "$TMP/tasks") || exit 1
  aws ecr describe-images --repository-name "$REPO" --image-ids imageDigest="$digest" --output json > "$TMP/image"
  if days=$(py age "$TMP/image" "$(date -u +%s)"); then
    echo "the live worker image ($REPO@$digest) is $days days old"
  else
    [ -n "$days" ] || exit 1
    echo "::error::the live worker image ($REPO@$digest) is $days days old: the weekly update didn't run or wasn't approved (images.yml)"
    exit 1
  fi
}

# The `sub` main's CI sends, as aws.sh reads it: PLANQUE_IMAGES_OIDC_SUB, else the deploy role's trust.
oidc_sub() {
  local sub=$OIDC_SUB
  if [ -z "$sub" ]; then
    sub=$(aws iam get-role --role-name $DEPLOY_ROLE --output text \
      --query "Role.AssumeRolePolicyDocument.Statement[].Condition.StringEquals.\"$OIDC_HOST:sub\"" 2>/dev/null) ||
      die "can't read $DEPLOY_ROLE's trust: give the sub as PLANQUE_IMAGES_OIDC_SUB"
  fi
  [[ "$sub" =~ ^repo:kiff(@[0-9]+)?/planque(@[0-9]+)?:ref:refs/heads/main$ ]] ||
    die "the OIDC sub '$sub' isn't kiff/planque's main branch: refused"
  echo "$sub"
}

trust() { # acct sub
  echo "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"Federated\":\"arn:aws:iam::$1:oidc-provider/$OIDC_HOST\"},\"Action\":\"sts:AssumeRoleWithWebIdentity\",\"Condition\":{\"StringEquals\":{\"$OIDC_HOST:aud\":\"sts.amazonaws.com\",\"$OIDC_HOST:sub\":\"$2\"}}}]}"
}

reads() { # acct: the statements both roles hold
  local a=$1 r=$REGION
  cat <<EOF
{"Effect": "Allow", "Action": ["codebuild:BatchGetBuilds", "codebuild:ListBuildsForProject"],
 "Resource": "arn:aws:codebuild:$r:$a:project/$PROJECT"},
{"Effect": "Allow", "Action": "ecr:DescribeImages",
 "Resource": ["arn:aws:ecr:$r:$a:repository/planque-browser", "arn:aws:ecr:$r:$a:repository/planque-pay-task", "arn:aws:ecr:$r:$a:repository/planque-pay-proxy"]},
{"Effect": "Allow", "Action": "ecr:DescribeImageScanFindings",
 "Resource": ["arn:aws:ecr:$r:$a:repository/$REPO", "arn:aws:ecr:$r:$a:repository/$PAY-task", "arn:aws:ecr:$r:$a:repository/$PAY-proxy"]},
{"Effect": "Allow", "Action": "ecs:DescribeServices",
 "Resource": ["arn:aws:ecs:$r:$a:service/$CLUSTER/$SERVICE", "arn:aws:ecs:$r:$a:service/$PAY/payproxy"]},
{"Effect": "Allow", "Action": "ecs:ListTasks", "Resource": "*",
 "Condition": {"ArnEquals": {"ecs:cluster": ["arn:aws:ecs:$r:$a:cluster/$CLUSTER", "arn:aws:ecs:$r:$a:cluster/$PAY"]}}},
{"Effect": "Allow", "Action": "ecs:DescribeTasks", "Resource": ["arn:aws:ecs:$r:$a:task/$CLUSTER/*", "arn:aws:ecs:$r:$a:task/$PAY/*"]},
{"Effect": "Allow", "Action": "ecs:DescribeTaskDefinition", "Resource": "*"}
EOF
}

role() { # name trust policy-name policy
  if aws iam get-role --role-name "$1" >/dev/null 2>&1; then
    do_ aws iam update-assume-role-policy --role-name "$1" --policy-document "$2"
  else
    do_ aws iam create-role --role-name "$1" --tags "$TAG" --max-session-duration 3600 --assume-role-policy-document "$2" >/dev/null
  fi
  do_ aws iam put-role-policy --role-name "$1" --policy-name "$3" --policy-document "$4"
}

roles() {
  local acct sub env_sub pay_sub a r=$REGION
  acct=$(account); a=$acct
  sub=$(oidc_sub)
  env_sub=$(py rollsub "$sub" worker)
  pay_sub=$(py rollsub "$sub" pay)
  [ -n "$APPLY" ] || log "dry run: nothing is changed (PLANQUE_IMAGES_APPLY=1 applies)"
  aws iam get-open-id-connect-provider --open-id-connect-provider-arn "arn:aws:iam::$a:oidc-provider/$OIDC_HOST" >/dev/null 2>&1 ||
    die "no GitHub OIDC provider yet: run deploy/planque-images/aws.sh up first"
  role "$CHECK_ROLE" "$(trust "$a" "$sub")" read-only "{\"Version\": \"2012-10-17\", \"Statement\": [$(reads "$a")]}"
  role "$ROLL_ROLE" "$(trust "$a" "$env_sub")" roll-the-worker "{\"Version\": \"2012-10-17\", \"Statement\": [$(reads "$a"),
{\"Effect\": \"Allow\", \"Action\": \"ecs:RegisterTaskDefinition\", \"Resource\": \"arn:aws:ecs:$r:$a:task-definition/$CLUSTER:*\"},
{\"Effect\": \"Allow\", \"Action\": \"ecs:UpdateService\", \"Resource\": \"arn:aws:ecs:$r:$a:service/$CLUSTER/$SERVICE\"},
{\"Effect\": \"Allow\", \"Action\": \"iam:PassRole\", \"Resource\": \"arn:aws:iam::$a:role/$EXEC_ROLE\",
 \"Condition\": {\"StringEquals\": {\"iam:PassedToService\": \"ecs-tasks.amazonaws.com\"}}},
{\"Effect\": \"Allow\", \"Action\": [\"ecr:BatchGetImage\", \"ecr:PutImage\"], \"Resource\": \"arn:aws:ecr:$r:$a:repository/$REPO\"}]}"
  role "$PAY_ROLL_ROLE" "$(trust "$a" "$pay_sub")" roll-the-pay-task "{\"Version\": \"2012-10-17\", \"Statement\": [$(reads "$a"),
{\"Effect\": \"Allow\", \"Action\": \"ecs:RegisterTaskDefinition\",
 \"Resource\": [\"arn:aws:ecs:$r:$a:task-definition/$PAY:*\", \"arn:aws:ecs:$r:$a:task-definition/$PAY-check:*\", \"arn:aws:ecs:$r:$a:task-definition/$PAY-proxy:*\"]},
{\"Effect\": \"Allow\", \"Action\": [\"ec2:DescribeSubnets\", \"ec2:DescribeSecurityGroups\"], \"Resource\": \"*\"},
{\"Effect\": \"Allow\", \"Action\": \"ecs:UpdateService\", \"Resource\": \"arn:aws:ecs:$r:$a:service/$PAY/payproxy\"},
{\"Effect\": \"Allow\", \"Action\": [\"ecs:UpdateTaskProtection\", \"ecs:StopTask\"], \"Resource\": \"arn:aws:ecs:$r:$a:task/$PAY/*\"},
{\"Effect\": \"Allow\", \"Action\": \"ecs:RunTask\", \"Resource\": \"arn:aws:ecs:$r:$a:task-definition/$PAY-check:*\",
 \"Condition\": {\"ArnEquals\": {\"ecs:cluster\": \"arn:aws:ecs:$r:$a:cluster/$PAY\"}}},
{\"Effect\": \"Allow\", \"Action\": \"iam:PassRole\",
 \"Resource\": [\"arn:aws:iam::$a:role/$PAY-exec\", \"arn:aws:iam::$a:role/$PAY-task\", \"arn:aws:iam::$a:role/$PAY-proxy\"],
 \"Condition\": {\"StringEquals\": {\"iam:PassedToService\": \"ecs-tasks.amazonaws.com\"}}},
{\"Effect\": \"Allow\", \"Action\": [\"ecr:BatchGetImage\", \"ecr:PutImage\"],
 \"Resource\": [\"arn:aws:ecr:$r:$a:repository/$PAY-task\", \"arn:aws:ecr:$r:$a:repository/$PAY-proxy\"]}]}"
  log "roles $CHECK_ROLE (main's CI, reads only), $ROLL_ROLE (the worker environment's job only) and $PAY_ROLL_ROLE (the pay environment's job only)"
  log "then: the repository's secrets AWS_WORKER_CHECK_ROLE and AWS_WORKER_ROLL_ROLE (their ARNs) and the variable PLANQUE_WORKER_WEEKLY=on"
  log "and for the pay task, in this order: the environment pay with its reviewer and main alone (GitHub makes a missing one with no reviewer), its secret AWS_PAY_ROLL_ROLE, then the variable PLANQUE_PAY_GATE=on"
}

case "${1:-}" in
  wait) shift; wait_build "$@" ;;
  scan) shift; scan "$@" ;;
  roll) shift; roll "$@" ;;
  paycommit) paycommit ;;
  payroll) shift; payroll "$@" ;;
  readback) shift; readback_now "$@" ;;
  age) age ;;
  roles) roles ;;
  *) sed -n '2,20p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
