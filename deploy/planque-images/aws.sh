#!/usr/bin/env bash
# planque-images: the hosted browser worker's and the pay task's images, built natively for linux/arm64 in CodeBuild
# from a commit on main, and pushed to their image repositories. It deploys nothing: the press (deploy/browserworker/
# aws.sh, deploy/pay/aws.sh) takes an image by its digest, once `verify` has read the build that made it.
#
#   deploy/planque-images/aws.sh up                          print what it would make or change (default)
#   PLANQUE_IMAGES_APPLY=1 deploy/planque-images/aws.sh up   make or update it all
#   deploy/planque-images/aws.sh start <40-hex sha>          build that commit of main (by hand; CI starts it too)
#   deploy/planque-images/aws.sh verify <40-hex sha>         the images built for it, checked, one per line
#   deploy/planque-images/aws.sh live <repository>@<digest>  tag a deployed image live-<time> (the press runs it)
#   deploy/planque-images/aws.sh status                      what exists
#
# What it makes, in one region:
# - The CodeBuild project `planque-images`: an ARM container (arm64, so nothing is emulated), privileged because it
#   builds with Docker (a stated choice for this project alone; AWS runs each build on its own host). No VPC, no
#   cache, no file system, no source: the buildspec fetches the commit itself, and only if it's on main. SHA is the
#   only variable it takes.
# - Its role, `planque-images-build`: it writes its own log group, and pushes to the three image repositories, nothing
#   else. It can't delete an image or change a repository's policy, and holds no ECS, IAM or secret right.
# - The role `planque-images-start`, for CI: only this repository's main branch may assume it (GitHub's OIDC token's
#   `sub` for a push to main, matched exactly), and it may only start builds of this project. A branch's copy of the
#   workflow can't start a build. The repository sends GitHub's immutable subject (its owner and name each with their
#   numeric id), not `repo:kiff/planque:ref:refs/heads/main`, so the `sub` is copied from the trust of the role CI's
#   deploy already assumes (`planque-github-deploy`), or given as PLANQUE_IMAGES_OIDC_SUB. Either way it must name
#   kiff/planque's main branch, or nothing is written.
# - The image repositories planque-browser, planque-pay-task and planque-pay-proxy (already made by the press): tags
#   immutable, scanned on push. Their lifecycle never expires what's live: an image the press deployed carries a
#   live-<time> tag, and the newest 10 so tagged are kept whatever else happens (ECR lets no lower rule expire an image
#   a higher rule matched); an untagged image goes after 7 days; of the rest, the newest 30 are kept.
# - The log group /aws/codebuild/planque-images, kept 14 days.
#
# The images: each is tagged <40-hex commit>-<ISO week>-b<build number>, so every build has its own tag on the
# immutable repositories (the week's rebuild of a commit, or a retry, never collides). Chromium isn't pinned: apt installs
# what Debian's trixie and trixie-security carry at build time, verified by their signed InRelease (no [trusted=yes],
# no --allow-unauthenticated: the build refuses either), so a weekly rebuild takes Chromium's security releases. Each
# image says which Chromium it holds, in the label org.kiff.chromium and in its build's record.
#
# verify reads the newest build of the commit that succeeded, and refuses unless it ran as this script defines it:
# this buildspec (by sha256), this image, compute and role, privileged, no debug session, no file system, no cache, no
# VPC, and SHA its only variable. Then each image's digest in its repository must be the one the build recorded, with
# its Chromium version. A build started with any override can't pass it, whoever could start one.
#
# Cost (eu-west-1 list prices): arm1.large is about $0.02 a build minute; a build of the three images takes 10 to 20
# minutes, so about $0.30. A few builds a week is $0.50 to $2 a month.
set -euo pipefail

REGION=${PLANQUE_IMAGES_REGION:-eu-west-1}
APPLY=${PLANQUE_IMAGES_APPLY:-}
PROJECT=planque-images
BUILD_ROLE=planque-images-build
START_ROLE=planque-images-start
LOGS=/aws/codebuild/planque-images
OIDC_HOST=token.actions.githubusercontent.com
OIDC_SUB=${PLANQUE_IMAGES_OIDC_SUB:-}
DEPLOY_ROLE=planque-github-deploy
TAG="Key=Purpose,Value=$PROJECT"
IMAGE=aws/codebuild/amazonlinux-aarch64-standard:3.0
COMPUTE=BUILD_GENERAL1_LARGE
ENVTYPE=ARM_CONTAINER
# name repository Dockerfile chromium(yes|no)
IMAGES="browser planque-browser deploy/browserworker/Dockerfile yes
pay-task planque-pay-task deploy/pay/Dockerfile.task yes
pay-proxy planque-pay-proxy deploy/pay/Dockerfile.proxy no"
export AWS_PAGER=""
HERE=$(cd "$(dirname "$0")" && pwd)
AWS_BIN=$(command -v aws) || { echo "the AWS CLI isn't installed" >&2; exit 1; }
aws() { "$AWS_BIN" --region "$REGION" "$@"; }
log() { echo "$(date -u +%H:%M:%SZ) $*" >&2; }
die() { echo "$*" >&2; exit 1; }
TMP=$(mktemp -d); trap 'rm -rf "$TMP"' EXIT
# Run a change, or say what it would be.
do_() { if [ -n "$APPLY" ]; then "$@"; else log "would: ${*:1:4} …"; fi; }

# The build: the commit, only if it's on main; apt's sources checked; each image built, its Chromium read from it,
# labelled, and pushed; the digests and versions exported into the build's own record.
buildspec() {
  cat <<'EOF'
version: 0.2
env:
  shell: bash
  exported-variables:
    - IMAGE_TAG
    - DIGEST_BROWSER
    - DIGEST_PAY_TASK
    - DIGEST_PAY_PROXY
    - CHROMIUM_BROWSER
    - CHROMIUM_PAY_TASK
phases:
  build:
    commands:
      - |
        set -euo pipefail
        echo "$SHA" | grep -Eq '^[0-9a-f]{40}$' || { echo "SHA isn't a full commit"; exit 1; }
        git clone -q --filter=blob:none --no-checkout https://github.com/kiff/planque.git "$CODEBUILD_SRC_DIR/src"
        cd "$CODEBUILD_SRC_DIR/src"
        git merge-base --is-ancestor "$SHA" origin/main || { echo "$SHA isn't on main"; exit 1; }
        git checkout -q "$SHA"
        if grep -nE 'trusted=yes|allow-unauthenticated|AllowInsecureRepositories' deploy/browserworker/Dockerfile deploy/pay/Dockerfile.task deploy/pay/Dockerfile.proxy; then
          echo "a Dockerfile turns apt's verification off"; exit 1
        fi
        HOST=$(aws sts get-caller-identity --query Account --output text).dkr.ecr.$AWS_REGION.amazonaws.com
        aws ecr get-login-password | docker login --username AWS --password-stdin "$HOST" >/dev/null
        # The week, and this build's own number: a second build of a commit (the week's rebuild, a retry) gets its own
        # tag, as the repositories' tags are immutable.
        export IMAGE_TAG="$SHA-$(date -u +%G%V)-b$CODEBUILD_BUILD_NUMBER"
        one() { # name repository dockerfile chromium(yes|no)
          local name=$1 repo=$2 file=$3 chromium=$4 version=none var digest
          docker build --pull --build-arg COMMIT="$SHA" -f "$file" -t "$name" .
          if [ "$chromium" = yes ]; then
            version=$(docker run --rm --entrypoint chromium-headless-shell "$name" --version | tr -cd 'A-Za-z0-9 ._-' | head -c 80)
            [ -n "$version" ] || { echo "$name: no Chromium version"; exit 1; }
          fi
          # The same layers, from this build's own cache, with the commit and the Chromium version in the config.
          docker build --build-arg COMMIT="$SHA" --label org.kiff.commit="$SHA" --label org.kiff.chromium="$version" \
            -f "$file" -t "$HOST/$repo:$IMAGE_TAG" .
          docker push -q "$HOST/$repo:$IMAGE_TAG"
          digest=$(docker inspect --format '{{index .RepoDigests 0}}' "$HOST/$repo:$IMAGE_TAG" | sed 's/.*@//')
          var=$(echo "$name" | tr 'a-z-' 'A-Z_')
          export "DIGEST_$var=$digest"
          if [ "$chromium" = yes ]; then export "CHROMIUM_$var=$version"; fi
          echo "$name $repo:$IMAGE_TAG $digest chromium=$version"
        }
        one browser planque-browser deploy/browserworker/Dockerfile yes
        one pay-task planque-pay-task deploy/pay/Dockerfile.task yes
        one pay-proxy planque-pay-proxy deploy/pay/Dockerfile.proxy no
EOF
}

account() { aws sts get-caller-identity --query Account --output text; }

repos_arns() { # acct: the three repositories' ARNs, as a JSON list
  local acct=$1
  echo "$IMAGES" | awk -v a="$acct" -v r="$REGION" 'BEGIN{printf "["} {printf "%s\"arn:aws:ecr:%s:%s:repository/%s\"", (NR>1?",":""), r, a, $2} END{printf "]"}'
}

# The `sub` main's CI sends: PLANQUE_IMAGES_OIDC_SUB, else the one the deploy role trusts, which CI assumes on every
# push to main. Only kiff/planque's main branch, in either form, is taken.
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

roles() {
  local acct=$1
  local sub
  sub=$(oidc_sub)
  local build_trust="{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"Service\":\"codebuild.amazonaws.com\"},\"Action\":\"sts:AssumeRole\",\"Condition\":{\"StringEquals\":{\"aws:SourceAccount\":\"$acct\"}}}]}"
  if ! aws iam get-role --role-name $BUILD_ROLE >/dev/null 2>&1; then
    do_ aws iam create-role --role-name $BUILD_ROLE --tags "$TAG" --assume-role-policy-document "$build_trust" >/dev/null
  fi
  do_ aws iam put-role-policy --role-name $BUILD_ROLE --policy-name logs-and-push --policy-document "{
    \"Version\": \"2012-10-17\",
    \"Statement\": [
      {\"Effect\": \"Allow\", \"Action\": [\"logs:CreateLogStream\", \"logs:PutLogEvents\"],
       \"Resource\": \"arn:aws:logs:$REGION:$acct:log-group:$LOGS:*\"},
      {\"Effect\": \"Allow\", \"Action\": \"ecr:GetAuthorizationToken\", \"Resource\": \"*\"},
      {\"Effect\": \"Allow\", \"Action\": [\"ecr:BatchCheckLayerAvailability\", \"ecr:InitiateLayerUpload\", \"ecr:UploadLayerPart\",
        \"ecr:CompleteLayerUpload\", \"ecr:PutImage\", \"ecr:BatchGetImage\"],
       \"Resource\": $(repos_arns "$acct")}
    ]
  }"
  local provider="arn:aws:iam::$acct:oidc-provider/$OIDC_HOST"
  if ! aws iam get-open-id-connect-provider --open-id-connect-provider-arn "$provider" >/dev/null 2>&1; then
    do_ aws iam create-open-id-connect-provider --url "https://$OIDC_HOST" --client-id-list sts.amazonaws.com >/dev/null
  fi
  local start_trust="{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"Federated\":\"$provider\"},\"Action\":\"sts:AssumeRoleWithWebIdentity\",\"Condition\":{\"StringEquals\":{\"$OIDC_HOST:aud\":\"sts.amazonaws.com\",\"$OIDC_HOST:sub\":\"$sub\"}}}]}"
  if aws iam get-role --role-name $START_ROLE >/dev/null 2>&1; then
    do_ aws iam update-assume-role-policy --role-name $START_ROLE --policy-document "$start_trust"
  else
    do_ aws iam create-role --role-name $START_ROLE --tags "$TAG" --max-session-duration 3600 --assume-role-policy-document "$start_trust" >/dev/null
  fi
  # StartBuild on this project only, and only as the project defines it: every override refused but the SHA variable
  # (start_policy.py), so no workflow on main starts a build with its own buildspec, source, image or role.
  do_ aws iam put-role-policy --role-name $START_ROLE --policy-name start-only --policy-document \
    "$(python3 -I "$HERE/start_policy.py" "arn:aws:codebuild:$REGION:$acct:project/$PROJECT")"
  log "roles $BUILD_ROLE (logs, push to 3 repositories) and $START_ROLE (main's CI as $sub, StartBuild on $PROJECT, no override but SHA)"
}

# The lifecycle: live-tagged images kept (the newest 10), untagged gone after 7 days, the rest by count (30).
LIFECYCLE='{"rules":[
 {"rulePriority":1,"description":"what the press deployed: the newest 10 live tags are kept","selection":{"tagStatus":"tagged","tagPatternList":["live-*"],"countType":"imageCountMoreThan","countNumber":10},"action":{"type":"expire"}},
 {"rulePriority":2,"description":"untagged layers of a rebuilt tag","selection":{"tagStatus":"untagged","countType":"sinceImagePushed","countUnit":"days","countNumber":7},"action":{"type":"expire"}},
 {"rulePriority":3,"description":"the rest: the newest 30","selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":30},"action":{"type":"expire"}}]}'

repositories() { # made by the press already; here the same, so the build never pushes to a repository with mutable tags
  echo "$IMAGES" | while read -r _ repo _ _; do
    if aws ecr describe-repositories --repository-names "$repo" >/dev/null 2>&1; then
      do_ aws ecr put-image-tag-mutability --repository-name "$repo" --image-tag-mutability IMMUTABLE >/dev/null
      do_ aws ecr put-image-scanning-configuration --repository-name "$repo" --image-scanning-configuration scanOnPush=true >/dev/null
    else
      do_ aws ecr create-repository --repository-name "$repo" --image-scanning-configuration scanOnPush=true \
        --image-tag-mutability IMMUTABLE --tags "$TAG" >/dev/null
    fi
    do_ aws ecr put-lifecycle-policy --repository-name "$repo" --lifecycle-policy-text "$LIFECYCLE" >/dev/null
    log "repository $repo: tags immutable, scanned on push, live images kept"
  done
}

project() { # acct
  local acct=$1 src env logs role
  buildspec > "$TMP/spec"
  src=$(python3 -c 'import json,sys;print(json.dumps({"type":"NO_SOURCE","buildspec":open(sys.argv[1]).read()}))' "$TMP/spec")
  env="{\"type\":\"$ENVTYPE\",\"image\":\"$IMAGE\",\"computeType\":\"$COMPUTE\",\"privilegedMode\":true}"
  logs="{\"cloudWatchLogs\":{\"status\":\"ENABLED\",\"groupName\":\"$LOGS\",\"streamName\":\"$PROJECT\"}}"
  role="arn:aws:iam::$acct:role/$BUILD_ROLE"
  if aws codebuild batch-get-projects --names "$PROJECT" --query 'projects[0].name' --output text 2>/dev/null | grep -qx "$PROJECT"; then
    do_ aws codebuild update-project --name "$PROJECT" --source "$src" --environment "$env" --logs-config "$logs" \
      --service-role "$role" --timeout-in-minutes 60 --artifacts type=NO_ARTIFACTS --cache type=NO_CACHE >/dev/null
  else
    do_ aws codebuild create-project --name "$PROJECT" --source "$src" --environment "$env" --logs-config "$logs" \
      --service-role "$role" --timeout-in-minutes 60 --artifacts type=NO_ARTIFACTS --cache type=NO_CACHE \
      --tags "key=Purpose,value=$PROJECT" >/dev/null
  fi
  log "project $PROJECT ($ENVTYPE, $COMPUTE, privileged for Docker)"
}

loggroup() {
  if ! aws logs describe-log-groups --log-group-name-prefix "$LOGS" --query 'logGroups[].logGroupName' --output text | tr '\t' '\n' | grep -qx "$LOGS"; then
    do_ aws logs create-log-group --log-group-name "$LOGS" --tags Purpose=$PROJECT
  fi
  do_ aws logs put-retention-policy --log-group-name "$LOGS" --retention-in-days 14
  log "log group $LOGS, kept 14 days"
}

up() {
  local acct; acct=$(account)
  [ -n "$APPLY" ] || log "dry run: nothing is changed (PLANQUE_IMAGES_APPLY=1 applies)"
  loggroup
  repositories
  roles "$acct"
  [ -z "$APPLY" ] || sleep 10 # new roles become assumable
  project "$acct"
  [ -z "$APPLY" ] || status
}

start() { # sha
  local sha=${1:-}
  [[ $sha =~ ^[0-9a-f]{40}$ ]] || die "usage: start <40-hex sha of a commit on main>"
  aws codebuild start-build --project-name "$PROJECT" \
    --environment-variables-override "name=SHA,value=$sha,type=PLAINTEXT" --query 'build.[id,buildStatus]' --output text
}

# verify <sha>: the newest successful build of that commit, checked against this script, then each image's digest
# against its repository. Prints "<name> <repository>@<digest> chromium=<version> build=<id>" per image.
verify() {
  local sha=${1:-} acct ids
  [[ $sha =~ ^[0-9a-f]{40}$ ]] || die "usage: verify <40-hex sha>"
  acct=$(account)
  buildspec > "$TMP/spec"
  ids=$(aws codebuild list-builds-for-project --project-name "$PROJECT" --sort-order DESCENDING --query 'ids[:100]' --output json)
  [ "$ids" != "[]" ] || die "no build of $PROJECT yet"
  aws codebuild batch-get-builds --ids $(echo "$ids" | python3 -c 'import json,sys;print(" ".join(json.load(sys.stdin)))') --output json > "$TMP/builds"
  python3 "$HERE/verify.py" "$TMP/builds" "$TMP/spec" "$sha" "$IMAGE" "$COMPUTE" "$ENVTYPE" "arn:aws:iam::$acct:role/$BUILD_ROLE" > "$TMP/verified"
  local host="$acct.dkr.ecr.$REGION.amazonaws.com"
  echo "$IMAGES" | while read -r name repo _ _; do
    local key digest chromium build tag have
    key=$(echo "$name" | tr 'a-z-' 'A-Z_')
    read -r build tag digest chromium < <(python3 -c 'import json,sys;d=json.load(open(sys.argv[1]));k=sys.argv[2];print(d["build"],d["tag"],d["digests"][k],d["chromium"][k].replace(" ","_"))' "$TMP/verified" "$key")
    have=$(aws ecr describe-images --repository-name "$repo" --image-ids imageTag="$tag" --query 'imageDetails[0].imageDigest' --output text 2>/dev/null || true)
    [ "$have" = "$digest" ] || die "$repo:$tag is $have in its repository, not $digest as built: refused"
    echo "$name $host/$repo@$digest chromium=$chromium build=$build"
  done
}

# live <host>/<repository>@sha256:<digest>: the press deployed this image, so it gets a live-<UTC time> tag and the
# lifecycle keeps it (the newest 10 live images, by when they were pushed, so an image pushed before 10 others that went
# live is expired even if a rollback tagged it again). Only one of the three repositories, in this
# account and region. The image's own manifest is put back under the new tag, with its digest checked by ECR, so the
# tag names exactly that image; an immutable repository allows a new tag, never a moved one.
live() {
  local ref=${1:-} acct ref_acct ref_region repo digest tag
  [[ $ref =~ ^([0-9]{12})\.dkr\.ecr\.([a-z0-9-]+)\.amazonaws\.com/([a-z0-9-]+)@(sha256:[0-9a-f]{64})$ ]] ||
    die "usage: live <account>.dkr.ecr.<region>.amazonaws.com/<repository>@sha256:<digest>"
  ref_acct=${BASH_REMATCH[1]} ref_region=${BASH_REMATCH[2]} repo=${BASH_REMATCH[3]} digest=${BASH_REMATCH[4]}
  echo "$IMAGES" | awk '{print $2}' | grep -qx -- "$repo" || die "$repo isn't one of this project's repositories"
  acct=$(account)
  [[ $ref_acct == "$acct" && $ref_region == "$REGION" ]] || die "$ref isn't in this account's $REGION repositories"
  aws ecr batch-get-image --repository-name "$repo" --image-ids imageDigest="$digest" --output json > "$TMP/image"
  python3 -c 'import json,sys
d=json.load(open(sys.argv[1]))
if d.get("failures") or len(d.get("images",[]))!=1: sys.exit("no such image: "+json.dumps(d.get("failures")))
i=d["images"][0]
open(sys.argv[2],"w",newline="").write(i["imageManifest"])
print(i.get("imageManifestMediaType") or json.loads(i["imageManifest"])["mediaType"])' "$TMP/image" "$TMP/manifest" > "$TMP/media" ||
    die "$repo@$digest isn't in its repository"
  tag=live-$(date -u +%Y%m%dT%H%M%SZ)
  aws ecr put-image --repository-name "$repo" --image-tag "$tag" --image-digest "$digest" \
    --image-manifest "file://$TMP/manifest" --image-manifest-media-type "$(cat "$TMP/media")" --query 'image.imageId.imageTag' --output text >/dev/null
  log "$repo@$digest tagged $tag"
}

status() {
  aws codebuild batch-get-projects --names $PROJECT --query 'projects[].[name,environment.type,environment.computeType,environment.privilegedMode]' --output text
  aws iam get-role --role-name $START_ROLE --query 'Role.AssumeRolePolicyDocument.Statement[0].Condition' --output json 2>/dev/null || echo "start role: none"
  aws codebuild list-builds-for-project --project-name $PROJECT --sort-order DESCENDING --query 'ids[:3]' --output text 2>/dev/null || true
}

case "${1:-up}" in
  up) up ;;
  start) shift; start "$@" ;;
  verify) shift; verify "$@" ;;
  live) shift; live "$@" ;;
  status) status ;;
  *) sed -n '2,13p' "$0" | sed 's/^# \{0,1\}//'; exit 2 ;;
esac
