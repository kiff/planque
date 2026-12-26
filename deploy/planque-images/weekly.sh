#!/usr/bin/env bash
# weekly.sh: the browser worker's weekly update, as images.yml runs it after the week's build of main.
#
#   deploy/planque-images/weekly.sh wait <build id>            the week's build: wait for it to end, refuse unless it succeeded
#   deploy/planque-images/weekly.sh scan <40-hex sha>          the browser image built from that commit, checked (aws.sh
#                                                              verify), its scan waited for: its digest, or a refusal
#                                                              when the scan found anything critical or gave no verdict
#   deploy/planque-images/weekly.sh roll <40-hex sha> <digest> the worker onto that image, then read back; rolled back
#                                                              to the task it ran if it doesn't come up
#   deploy/planque-images/weekly.sh readback <40-hex sha> <digest>  the read-back alone
#   deploy/planque-images/weekly.sh age                        the live worker image's age: fails at 8 days or more
#   deploy/planque-images/weekly.sh roles                      print the two roles CI needs (PLANQUE_IMAGES_APPLY=1 makes them)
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
# The roles, for GitHub's OIDC (the `sub` copied from the deploy role's trust, as aws.sh does, or PLANQUE_IMAGES_OIDC_SUB):
# - planque-worker-check, for main's CI (sub ...:ref:refs/heads/main): reads only. The image builds (CodeBuild's
#   planque-images), the three image repositories' images and the browser repository's scan findings, and the
#   worker service, its tasks and its task definitions.
# - planque-worker-roll, for the `worker` environment only (sub ...:environment:worker): the reads, plus a new
#   revision of the worker's task definition, the worker service's update, passing planque-browser-exec to ECS tasks
#   and nothing else, and a live tag on a browser image already in its repository (BatchGetImage and PutImage there:
#   no layer upload, and tags are immutable, so it can't add an image or move a tag). The environment's own rules hold
#   who may approve a run and that only main deploys to it; the role trusts that environment's token alone.
#
# Never prints account ids or ARNs: a revision is named by its number.
set -euo pipefail

REGION=${PLANQUE_IMAGES_REGION:-eu-west-1}
APPLY=${PLANQUE_IMAGES_APPLY:-}
CLUSTER=planque-browser
SERVICE=worker
REPO=planque-browser
EXEC_ROLE=planque-browser-exec
PROJECT=planque-images
CHECK_ROLE=planque-worker-check
ROLL_ROLE=planque-worker-roll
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

scan() { # sha
  local sha=${1:-} line digest i state
  [[ $sha =~ ^[0-9a-f]{40}$ ]] || die "usage: scan <40-hex sha>"
  account >/dev/null
  line=$(PLANQUE_IMAGES_REGION=$REGION bash "$HERE/aws.sh" verify "$sha" | awk '$1 == "browser"') && [ -n "$line" ] ||
    die "no checked browser image of ${sha:0:12}: no update"
  digest=$(awk '{print $2}' <<<"$line" | sed 's/.*@//')
  [[ $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "the browser image has no digest: no update"
  log "browser image $REPO@$digest, $(awk '{print $3}' <<<"$line")"
  for i in $(seq 1 40); do # 20 minutes
    aws ecr describe-image-scan-findings --repository-name "$REPO" --image-id imageDigest="$digest" \
      --max-results 1 --output json > "$TMP/scan" 2>/dev/null || echo '{}' > "$TMP/scan"
    state=$(py scan "$TMP/scan") || exit 1
    if [ "$state" = clean ]; then log "its scan found nothing critical"; echo "$digest"; return; fi
    sleep 30
  done
  die "the image's scan gave no verdict in 20 minutes: no update"
}

current() { # the revision the worker service runs now, as its ARN, into $TMP
  aws ecs describe-services --cluster "$CLUSTER" --services "$SERVICE" --output json > "$TMP/service"
  py service "$TMP/service"
}

readback() { # sha digest arn
  local sha=$1 digest=$2 arn=$3 i state arns live
  for i in $(seq 1 60); do # 15 minutes
    aws ecs describe-services --cluster "$CLUSTER" --services "$SERVICE" --output json > "$TMP/service"
    state=$(py rolled "$TMP/service" "$arn") || return 1
    [ "$state" = done ] && break
    sleep 15
  done
  [ "$state" = done ] || { log "the service didn't settle on revision ${arn##*:} in 15 minutes"; return 1; }
  log "the service runs revision ${arn##*:} alone"
  state=""
  for i in $(seq 1 24); do # 6 minutes: a task ends with its session, and the next one takes a while to start
    arns=$(aws ecs list-tasks --cluster "$CLUSTER" --service-name "$SERVICE" --desired-status RUNNING --query taskArns --output text)
    [ -n "$arns" ] && [ "$arns" != None ] || { sleep 15; continue; }
    # shellcheck disable=SC2086 # the task ARNs, one word each
    aws ecs describe-tasks --cluster "$CLUSTER" --tasks $arns --output json > "$TMP/tasks"
    state=$(py tasks "$TMP/tasks" "$arn" "$digest") || return 1
    [ "$state" = ok ] && break
    sleep 15
  done
  [ "$state" = ok ] || { log "no task of the worker ran in 6 minutes"; return 1; }
  log "every task runs $digest"
  for i in $(seq 1 20); do # 5 minutes: planque reads the worker's build at most once a minute
    live=$(curl -sf --max-time 20 "$PUBLIC_URL/healthz" | jq -r '[.browser // "none", .browser_commit // ""] | join(" ")' || true)
    if [ "$live" = "current $sha" ]; then log "planque's /healthz: browser current, browser_commit ${sha:0:12}"; return 0; fi
    sleep 15
  done
  log "planque's /healthz says '${live:-nothing}', not 'current ${sha:0:12}…'"
  return 1
}

roll() { # sha digest
  local sha=${1:-} digest=${2:-} acct img old new
  [[ $sha =~ ^[0-9a-f]{40}$ && $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "usage: roll <40-hex sha> <sha256:digest>"
  acct=$(account)
  img=$acct.dkr.ecr.$REGION.amazonaws.com/$REPO@$digest
  old=$(current) || die "no worker service to update"
  aws ecs describe-task-definition --task-definition "$old" --output json > "$TMP/taskdef"
  py taskdef "$TMP/taskdef" "$img" > "$TMP/new.json" || exit 1
  new=$(aws ecs register-task-definition --cli-input-json "file://$TMP/new.json" --query taskDefinition.taskDefinitionArn --output text)
  log "revision ${new##*:} registered: revision ${old##*:}, with the image $REPO@$digest"
  PLANQUE_IMAGES_REGION=$REGION bash "$HERE/aws.sh" live "$img"
  aws ecs update-service --cluster "$CLUSTER" --service "$SERVICE" --task-definition "$new" --query service.status --output text >/dev/null
  log "the worker rolls from revision ${old##*:} to ${new##*:}"
  if ! readback "$sha" "$digest" "$new"; then
    log "rolling the worker back to revision ${old##*:}"
    aws ecs update-service --cluster "$CLUSTER" --service "$SERVICE" --task-definition "$old" --query service.status --output text >/dev/null
    aws ecs wait services-stable --cluster "$CLUSTER" --services "$SERVICE" || log "it isn't stable yet: look at the service"
    die "the worker didn't come up on $REPO@$digest: it's back on revision ${old##*:}"
  fi
  log "the worker runs ${sha:0:12} ($REPO@$digest)"
}

readback_now() { # sha digest
  local sha=${1:-} digest=${2:-} arn
  [[ $sha =~ ^[0-9a-f]{40}$ && $digest =~ ^sha256:[0-9a-f]{64}$ ]] || die "usage: readback <40-hex sha> <sha256:digest>"
  arn=$(current) || die "no worker service"
  readback "$sha" "$digest" "$arn" || die "the read-back failed"
}

age() {
  local arns digest days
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
{"Effect": "Allow", "Action": "ecr:DescribeImageScanFindings", "Resource": "arn:aws:ecr:$r:$a:repository/$REPO"},
{"Effect": "Allow", "Action": "ecs:DescribeServices", "Resource": "arn:aws:ecs:$r:$a:service/$CLUSTER/$SERVICE"},
{"Effect": "Allow", "Action": "ecs:ListTasks", "Resource": "*", "Condition": {"ArnEquals": {"ecs:cluster": "arn:aws:ecs:$r:$a:cluster/$CLUSTER"}}},
{"Effect": "Allow", "Action": "ecs:DescribeTasks", "Resource": "arn:aws:ecs:$r:$a:task/$CLUSTER/*"},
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
  local acct sub env_sub a r=$REGION
  acct=$(account); a=$acct
  sub=$(oidc_sub)
  env_sub=$(py rollsub "$sub")
  [ -n "$APPLY" ] || log "dry run: nothing is changed (PLANQUE_IMAGES_APPLY=1 applies)"
  aws iam get-open-id-connect-provider --open-id-connect-provider-arn "arn:aws:iam::$a:oidc-provider/$OIDC_HOST" >/dev/null 2>&1 ||
    die "no GitHub OIDC provider yet: run deploy/planque-images/aws.sh up first"
  role "$CHECK_ROLE" "$(trust "$a" "$sub")" read-only "{\"Version\": \"2012-10-17\", \"Statement\": [$(reads "$a")]}"
  role "$ROLL_ROLE" "$(trust "$a" "$env_sub")" roll-the-worker "{\"Version\": \"2012-10-17\", \"Statement\": [$(reads "$a"),
{\"Effect\": \"Allow\", \"Action\": \"ecs:RegisterTaskDefinition\", \"Resource\": \"*\"},
{\"Effect\": \"Allow\", \"Action\": \"ecs:UpdateService\", \"Resource\": \"arn:aws:ecs:$r:$a:service/$CLUSTER/$SERVICE\"},
{\"Effect\": \"Allow\", \"Action\": \"iam:PassRole\", \"Resource\": \"arn:aws:iam::$a:role/$EXEC_ROLE\",
 \"Condition\": {\"StringEquals\": {\"iam:PassedToService\": \"ecs-tasks.amazonaws.com\"}}},
{\"Effect\": \"Allow\", \"Action\": [\"ecr:BatchGetImage\", \"ecr:PutImage\"], \"Resource\": \"arn:aws:ecr:$r:$a:repository/$REPO\"}]}"
  log "roles $CHECK_ROLE (main's CI, reads only) and $ROLL_ROLE (the worker environment's jobs only: the worker's image)"
  log "then: the repository's secrets AWS_WORKER_CHECK_ROLE and AWS_WORKER_ROLL_ROLE (their ARNs), the variable PLANQUE_WORKER_WEEKLY=on"
}

case "${1:-}" in
  wait) shift; wait_build "$@" ;;
  scan) shift; scan "$@" ;;
  roll) shift; roll "$@" ;;
  readback) shift; readback_now "$@" ;;
  age) age ;;
  roles) roles ;;
  *) sed -n '2,12p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
