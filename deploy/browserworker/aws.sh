#!/usr/bin/env bash
# The browser worker on AWS (kiff/planque#86), next to planque in the same
# region: one Fargate task on a private address, reachable only by planque,
# out to the web only on TCP 443. Idempotent. Never prints account ids, ARNs
# or the key.
#
#   deploy/browserworker/aws.sh            plan: what exists, what would be
#                                          created or changed, the monthly
#                                          cost; reads only, changes nothing
#   deploy/browserworker/aws.sh up         create or update (needs
#                                          BROWSER_WORKER_APPLY=1)
#   deploy/browserworker/aws.sh down       take planque off the worker and
#                                          remove it all (needs
#                                          BROWSER_WORKER_APPLY=1)
#
# The shape:
#   - a VPC with two private subnets (two zones) and one public subnet that
#     holds the NAT gateway; nothing comes in from the internet;
#   - the worker as an ECS Fargate service (arm64, 1 vCPU, 2 GB, one task),
#     no public IP, named worker.<namespace> in a private Cloud Map namespace;
#   - planque's Lambda joins the private subnets: it reaches the worker by
#     that name, and everything else it calls (KIFF, vendors, KMS, Secrets
#     Manager) through the NAT; DynamoDB through a gateway endpoint;
#   - security groups: the worker takes 8787 from planque's group only and
#     sends TCP 443 only. No UDP leaves it: the VPC resolver (its DNS) isn't
#     filtered by security groups, and nothing else is allowed. planque's
#     group sends TCP 443 anywhere and 8787 to the worker.
#   - a network ACL on the private subnets, the second line under the
#     session proxy: inside the VPC only planque's 8787 and its replies; out
#     of it TCP 443 to public addresses only. Private, link-local and
#     shared ranges (10/8, 172.16/12, 192.168/16, 169.254/16, 100.64/10)
#     are denied, so a page that breaks out of Chromium can't reach anything
#     in the VPC but planque's port. (AWS doesn't filter the VPC resolver or
#     the task metadata endpoint with ACLs; the worker has no task role.)
#   - one browser session per task, in the task's whole life: Chromium runs
#     without its sandbox in the container, so a renderer exploit owns the
#     task. The worker (PLANQUE_WORKER_ONE_SESSION=1) serves one session, a
#     health check included, then exits, and ECS starts a fresh task for the
#     next; so a page that broke out never meets another account's session.
#     A fresh task waits out the longest spacing the agent keeps (a minute)
#     before its session, so a site's spacing holds from task to task. The
#     service stops the old task before it starts a new one, on a deploy too
#     (maximumPercent 100). BROWSER_MAX_SESSIONS is 1, nothing else.
#   - the task's root filesystem is read-only: only /tmp, a volume of the
#     task's own that ends with it, is written (the profiles).
#   - no container health check: ECS would run it as a process of its own,
#     beside Chromium as the same user and with the task's environment, the
#     agent's seeds included, readable in its /proc/<pid>/environ. A worker
#     that fails ends, and ECS replaces a stopped task; planque asks the
#     worker's /healthz itself.
#   - the agent's seeds come in as ECS puts a secret, in the environment, and
#     the worker starts itself again without them at once (they're read from
#     a pipe), and Chromium is given only a few variables by name: no process
#     a page can reach reads them from /proc.
#   - the image is rebuilt each ISO week: its tag is the commit plus the
#     week, and the base and Chromium are pulled fresh, so Debian's security
#     updates land by the next `up` (run it weekly).
#   - the key: generated here once (or kept from planque's configuration),
#     held in a variable; planque gets PLANQUE_BROWSER_KEY, the worker only
#     its SHA-256 (PLANQUE_WORKER_KEY_SHA256). planque's other settings are
#     kept as they are.
#   - the agent's identity (Web Bot Auth), only with PLANQUE_AGENT_ORIGIN
#     set (or already on planque): an Ed25519 key made here once and kept in
#     Secrets Manager as <name>/agent-keys ({"keys": "<seeds>"}), never
#     printed and never read by this script. The task reads it through ECS
#     secrets (its execution role may read that one secret, and the task
#     definition carries only its ARN); planque reads it by reference
#     (PLANQUE_AGENT_KEYS_SECRET, with GetSecretValue on that one secret), so
#     the key is in no function's environment. Rotating: put "<new>,<old>"
#     in the secret's "keys", roll, then "<new>" alone.
#
#   - the task setter, with BROWSER_SCALER=on (docs/browser-scale-out.md,
#     section 2): a Lambda (<name>-browser-scaler) behind an AWS_IAM URL that
#     sets the service's count between BROWSER_MIN_TASKS and
#     BROWSER_MAX_TASKS and protects a task a session runs on from scale-in.
#     It holds the only ECS actions on the service; planque's role may only
#     invoke its URL; the worker's task has no role at all. Each policy is
#     read back after it's written, and a run stops on any difference. A
#     rule runs the setter's check at each task start: past the maximum,
#     the count goes back to the minimum.
#
# Environment: AWS_REGION (default eu-west-1), PLANQUE_NAME (default
# planque), BROWSER_VPC_CIDR (default 10.42.0.0/16), BROWSER_NAMESPACE
# (default planque.internal), BROWSER_CPU / BROWSER_MEMORY (default 1024 /
# 2048), BROWSER_MAX_SESSIONS (default 1; see above), BROWSER_TASKS (how
# many tasks run, default 1), BROWSER_SCALER (on: planque sets the count,
# between BROWSER_MIN_TASKS, default 1, and BROWSER_MAX_TASKS, which has no
# default; default off), BROWSER_IMAGE_TAG (default the commit and the
# ISO week, e.g. 1e0c04c12345-202648). The image is the one built on AWS
# from this commit (deploy/planque-images), taken by its digest; building it
# here instead (PLANQUE_LOCAL_BUILD=1) needs docker with buildx (linux/arm64).
set -euo pipefail

REGION=${AWS_REGION:-eu-west-1}
NAME=${PLANQUE_NAME:-planque}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
CIDR=${BROWSER_VPC_CIDR:-10.42.0.0/16}
NS=${BROWSER_NAMESPACE:-planque.internal}
CPU=${BROWSER_CPU:-1024}
MEM=${BROWSER_MEMORY:-2048}
MAX=${BROWSER_MAX_SESSIONS:-1}
[[ "$MAX" == 1 ]] || { echo "BROWSER_MAX_SESSIONS is 1: the worker serves one session in its life, so one at a time" >&2; exit 2; }
TASKS=${BROWSER_TASKS:-1}
# The worker keeps each site's spacing and robots.txt in a task's memory, so
# the agent page's "one page at a time on a site, and its crawl-delay" holds
# across tasks only through planque: with its warm browser on
# (PLANQUE_BROWSER_WARM=on), a hosted session leases each of its sites for
# its life, starts from its hosts' spacing in planque's store and writes it
# back at its close (docs/browser-scale-out.md, section 1), whichever task
# serves it. So more than one task is taken only when planque has it on
# (checked below, by that one setting's name), and at most TASKS_MOST until
# planque sets the count itself (the design's section 2).
TASKS_MOST=10
[[ "$TASKS" =~ ^[0-9]+$ && "$TASKS" -le "$TASKS_MOST" ]] || { echo "BROWSER_TASKS is 0 to $TASKS_MOST: more waits for planque to set the count itself, between a minimum and a maximum" >&2; exit 2; }
# The task setter (docs/browser-scale-out.md, section 2): with
# BROWSER_SCALER=on, planque sets the count itself through it, between
# BROWSER_MIN_TASKS (default 1) and BROWSER_MAX_TASKS (no default: the most
# tasks is a monthly cost, said each time), and BROWSER_TASKS isn't used.
SCALER_ON=${BROWSER_SCALER:-off}
[[ "$SCALER_ON" == on || "$SCALER_ON" == off ]] || { echo "BROWSER_SCALER is on or off" >&2; exit 2; }
LOW=$TASKS HIGH=$TASKS
if [[ "$SCALER_ON" == on ]]; then
  LOW=${BROWSER_MIN_TASKS:-1} HIGH=${BROWSER_MAX_TASKS:-}
  [[ "$LOW" =~ ^[0-9]+$ && "$HIGH" =~ ^[0-9]+$ && "$HIGH" -ge 1 && "$LOW" -le "$HIGH" && "$HIGH" -le "$TASKS_MOST" ]] || {
    echo "BROWSER_SCALER=on needs 0 <= BROWSER_MIN_TASKS <= BROWSER_MAX_TASKS <= $TASKS_MOST, with BROWSER_MAX_TASKS set and at least 1" >&2; exit 2; }
fi
W=$NAME-browser
FN=$NAME
TABLE=$NAME
SCALER=$W-scaler
LAMBDA_ROLE=$NAME-lambda
EXEC_ROLE=$W-exec
LOGS=/ecs/$W
PORT=8787
MODE=${1:-plan}
aws() ( command aws --region "$REGION" --output text "$@" )

case "$MODE" in
  plan) ;;
  up|down)
    [[ "${BROWSER_WORKER_APPLY:-}" == 1 ]] || { echo "$MODE changes AWS: set BROWSER_WORKER_APPLY=1 once the owner has said go" >&2; exit 2; } ;;
  *) echo "usage: $0 [plan|up|down]" >&2; exit 2 ;;
esac

if [[ "$HIGH" -ge 2 ]]; then
  WARM=$(command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" \
    --query 'Environment.Variables.PLANQUE_BROWSER_WARM' --output text 2>/dev/null || true)
  [[ "$WARM" == on ]] || { echo "$HIGH tasks need planque's warm browser on (PLANQUE_BROWSER_WARM=on, read: ${WARM:-none}): without it a second task would open pages on a site before its spacing has passed" >&2; exit 2; }
fi

ACCOUNT=$(aws sts get-caller-identity --query Account)
BASE=${CIDR%/*}; BASE=${BASE%.*.*}
ZONES=("${REGION}a" "${REGION}b")

say() { echo "$*" >&2; }
# step names a change: plan prints it, up and down make it.
step() { if [[ "$MODE" == plan ]]; then say "  would: $1"; return 1; fi; say "  $1"; }
have() { say "  exists: $1"; }

tagged() { # the id of a resource of kind $1 tagged Name=$2, or nothing
  local q
  case "$1" in
    vpc) q=Vpcs[0].VpcId ;; subnet) q=Subnets[0].SubnetId ;; network-acl) q=NetworkAcls[0].NetworkAclId ;;
    internet-gateway) q=InternetGateways[0].InternetGatewayId ;;
    route-table) q=RouteTables[0].RouteTableId ;; nat-gateway) q=NatGateways[0].NatGatewayId ;;
    security-group) q=SecurityGroups[0].GroupId ;; address) q=Addresses[0].AllocationId ;;
  esac
  local filters=(Name=tag:Name,Values="$2")
  [[ "$1" == nat-gateway ]] && filters+=(Name=state,Values=pending,available)
  # describe-nat-gateways names its option --filter; every other describe here takes --filters.
  local opt=--filters; [[ "$1" == nat-gateway ]] && opt=--filter
  # Elastic IPs are listed by describe-addresses; "describe-${1}s" would make describe-addresss.
  local cmd="describe-${1}s"; [[ "$1" == address ]] && cmd=describe-addresses
  local v; v=$(aws ec2 "$cmd" "$opt" "${filters[@]}" --query "$q" 2>/dev/null || true)
  [[ "$v" == None ]] && v=""
  echo "$v"
}
nametag() { echo "ResourceType=$1,Tags=[{Key=Name,Value=$2},{Key=planque,Value=browser}]"; }

# --- the network ---------------------------------------------------------

VPC="" PUB="" PRIV_A="" PRIV_B="" IGW="" NAT="" RT_PUB="" RT_PRIV="" SG_W="" SG_P=""

network() {
  VPC=$(tagged vpc "$W")
  if [[ -n "$VPC" ]]; then have "VPC $W"; elif step "create VPC $W ($CIDR)"; then
    VPC=$(aws ec2 create-vpc --cidr-block "$CIDR" --tag-specifications "$(nametag vpc "$W")" --query Vpc.VpcId)
    aws ec2 wait vpc-available --vpc-ids "$VPC"
    aws ec2 modify-vpc-attribute --vpc-id "$VPC" --enable-dns-support '{"Value":true}'
    aws ec2 modify-vpc-attribute --vpc-id "$VPC" --enable-dns-hostnames '{"Value":true}'
  fi
  subnet PUB "$W-public" "$BASE.0.0/24" "${ZONES[0]}"
  subnet PRIV_A "$W-private-a" "$BASE.1.0/24" "${ZONES[0]}"
  subnet PRIV_B "$W-private-b" "$BASE.2.0/24" "${ZONES[1]}"

  IGW=$(tagged internet-gateway "$W")
  if [[ -n "$IGW" ]]; then have "internet gateway (for the NAT only)"; elif step "create the internet gateway, for the NAT only"; then
    IGW=$(aws ec2 create-internet-gateway --tag-specifications "$(nametag internet-gateway "$W")" --query InternetGateway.InternetGatewayId)
    aws ec2 attach-internet-gateway --internet-gateway-id "$IGW" --vpc-id "$VPC"
  fi
  RT_PUB=$(tagged route-table "$W-public")
  if [[ -n "$RT_PUB" ]]; then have "public route table"; elif step "route the public subnet to the internet gateway"; then
    RT_PUB=$(aws ec2 create-route-table --vpc-id "$VPC" --tag-specifications "$(nametag route-table "$W-public")" --query RouteTable.RouteTableId)
    aws ec2 create-route --route-table-id "$RT_PUB" --destination-cidr-block 0.0.0.0/0 --gateway-id "$IGW" >/dev/null
    aws ec2 associate-route-table --route-table-id "$RT_PUB" --subnet-id "$PUB" >/dev/null
  fi

  NAT=$(tagged nat-gateway "$W")
  if [[ -n "$NAT" ]]; then have "NAT gateway"; elif step "create one NAT gateway (and its Elastic IP) in the public subnet"; then
    local eip; eip=$(tagged address "$W")
    [[ -n "$eip" ]] || eip=$(aws ec2 allocate-address --domain vpc --tag-specifications "$(nametag elastic-ip "$W")" --query AllocationId)
    NAT=$(aws ec2 create-nat-gateway --subnet-id "$PUB" --allocation-id "$eip" --tag-specifications "$(nametag natgateway "$W")" --query NatGateway.NatGatewayId)
    aws ec2 wait nat-gateway-available --nat-gateway-ids "$NAT"
  fi
  RT_PRIV=$(tagged route-table "$W-private")
  if [[ -n "$RT_PRIV" ]]; then have "private route table"; elif step "route the private subnets out through the NAT, DynamoDB through a gateway endpoint"; then
    RT_PRIV=$(aws ec2 create-route-table --vpc-id "$VPC" --tag-specifications "$(nametag route-table "$W-private")" --query RouteTable.RouteTableId)
    aws ec2 create-route --route-table-id "$RT_PRIV" --destination-cidr-block 0.0.0.0/0 --nat-gateway-id "$NAT" >/dev/null
    aws ec2 associate-route-table --route-table-id "$RT_PRIV" --subnet-id "$PRIV_A" >/dev/null
    aws ec2 associate-route-table --route-table-id "$RT_PRIV" --subnet-id "$PRIV_B" >/dev/null
    aws ec2 create-vpc-endpoint --vpc-id "$VPC" --vpc-endpoint-type Gateway --service-name "com.amazonaws.$REGION.dynamodb" \
      --route-table-ids "$RT_PRIV" --tag-specifications "$(nametag vpc-endpoint "$W-dynamodb")" --query VpcEndpoint.State >/dev/null
  fi
  groups
}

subnet() { # subnet VAR name cidr zone
  local id; id=$(tagged subnet "$2")
  if [[ -n "$id" ]]; then have "subnet $2"; elif step "create subnet $2 ($3, $4)"; then
    id=$(aws ec2 create-subnet --vpc-id "$VPC" --cidr-block "$3" --availability-zone "$4" \
      --tag-specifications "$(nametag subnet "$2")" --query Subnet.SubnetId)
  fi
  printf -v "$1" %s "$id"
}

# acl gives the private subnets their own network ACL and sets its entries
# exactly (ACLs are stateless: each direction is listed). Entries are
# evaluated lowest number first; the default deny-all closes each list.
#
# The entries change in place, never through an empty list: each listed one
# is replaced if its number exists, else created, and only then are the
# numbers that aren't listed deleted. planque's Lambda runs in these subnets
# too, so a list emptied mid-roll cut its route out (DynamoDB's endpoint
# included) until the entries came back.
acl() {
  local id; id=$(tagged network-acl "$W-private")
  if [[ -n "$id" ]]; then have "private subnets' network ACL (entries set to the listed ones, in place)"; fi
  if ! step "network ACL on the private subnets: in the VPC only 8787 and replies; out TCP 443 to public addresses only, private ranges denied"; then return 0; fi
  [[ -n "$id" ]] || id=$(aws ec2 create-network-acl --vpc-id "$VPC" --tag-specifications "$(nametag network-acl "$W-private")" --query NetworkAcl.NetworkAclId)
  local had_egress had_ingress listed_egress=" " listed_ingress=" "
  # shellcheck disable=SC2046,SC2005
  had_egress=" $(echo $(aws ec2 describe-network-acls --network-acl-ids "$id" --query "NetworkAcls[0].Entries[?Egress==\`true\` && RuleNumber<\`32767\`].RuleNumber")) "
  # shellcheck disable=SC2046,SC2005
  had_ingress=" $(echo $(aws ec2 describe-network-acls --network-acl-ids "$id" --query "NetworkAcls[0].Entries[?Egress==\`false\` && RuleNumber<\`32767\`].RuleNumber")) "
  entry() { # entry egress|ingress number allow|deny proto cidr [from to]
    local had=$had_ingress verb=create-network-acl-entry
    [[ $1 == egress ]] && had=$had_egress
    [[ "$had" == *" $2 "* ]] && verb=replace-network-acl-entry
    local args=(--network-acl-id "$id" "--$1" --rule-number "$2" --rule-action "$3" --protocol "$4" --cidr-block "$5")
    [[ -z "${6:-}" ]] || args+=(--port-range "From=$6,To=$7")
    aws ec2 "$verb" "${args[@]}"
    if [[ $1 == egress ]]; then listed_egress+="$2 "; else listed_ingress+="$2 "; fi
  }
  entry egress 100 allow 6 "$CIDR" "$PORT" "$PORT"   # planque to the worker
  entry egress 110 allow 6 "$CIDR" 1024 65535         # replies inside the VPC
  entry egress 120 deny -1 10.0.0.0/8
  entry egress 130 deny -1 172.16.0.0/12
  entry egress 140 deny -1 192.168.0.0/16
  entry egress 150 deny -1 169.254.0.0/16
  entry egress 160 deny -1 100.64.0.0/10
  entry egress 200 allow 6 0.0.0.0/0 443 443          # the web, over the NAT
  entry ingress 100 allow 6 "$CIDR" "$PORT" "$PORT"  # the worker's port, from the VPC
  entry ingress 110 allow 6 0.0.0.0/0 1024 65535      # replies: the web's, the worker's to planque
  # Only now, with every listed entry in place: the ones that aren't listed.
  local n
  for n in $had_egress; do
    [[ "$listed_egress" == *" $n "* ]] || aws ec2 delete-network-acl-entry --network-acl-id "$id" --rule-number "$n" --egress
  done
  for n in $had_ingress; do
    [[ "$listed_ingress" == *" $n "* ]] || aws ec2 delete-network-acl-entry --network-acl-id "$id" --rule-number "$n" --ingress
  done
  local sn assoc
  for sn in "$PRIV_A" "$PRIV_B"; do
    assoc=$(aws ec2 describe-network-acls --filters Name=association.subnet-id,Values="$sn" \
      --query "NetworkAcls[0].Associations[?SubnetId=='$sn'].NetworkAclAssociationId | [0]")
    aws ec2 replace-network-acl-association --association-id "$assoc" --network-acl-id "$id" --query NewAssociationId >/dev/null
  done
}

# groups makes both security groups and sets their rules exactly: each
# group's default allow-all egress is removed, so what's listed is all.
#
# Like the ACL, never through an empty group: the listed rules are added
# first (one already there stays as it is), and only then are the rules that
# aren't listed revoked. planque's Lambda sends through its group, so a group
# emptied mid-roll cut its calls.
groups() {
  SG_W=$(tagged security-group "$W-worker")
  SG_P=$(tagged security-group "$W-planque")
  if [[ -n "$SG_W" && -n "$SG_P" ]]; then have "security groups (rules set to the listed ones, added before any is removed)"; fi
  if ! step "security groups: worker in 8787 from planque only, out TCP 443 only; planque out TCP 443 and 8787 to the worker"; then return 0; fi
  [[ -n "$SG_W" ]] || SG_W=$(aws ec2 create-security-group --vpc-id "$VPC" --group-name "$W-worker" \
    --description "planque browser worker" --tag-specifications "$(nametag security-group "$W-worker")" --query GroupId)
  [[ -n "$SG_P" ]] || SG_P=$(aws ec2 create-security-group --vpc-id "$VPC" --group-name "$W-planque" \
    --description "planque Lambda, browser side" --tag-specifications "$(nametag security-group "$W-planque")" --query GroupId)
  allow() { # allow ingress|egress group permission: added, or already there
    local err
    if ! err=$(aws ec2 "authorize-security-group-$1" --group-id "$2" --ip-permissions "$3" 2>&1 >/dev/null); then
      [[ "$err" == *InvalidPermission.Duplicate* ]] || { echo "$err" >&2; return 1; }
    fi
  }
  allow ingress "$SG_W" "IpProtocol=tcp,FromPort=$PORT,ToPort=$PORT,UserIdGroupPairs=[{GroupId=$SG_P}]"
  allow egress "$SG_W" "IpProtocol=tcp,FromPort=443,ToPort=443,IpRanges=[{CidrIp=0.0.0.0/0}]"
  allow egress "$SG_P" "IpProtocol=tcp,FromPort=443,ToPort=443,IpRanges=[{CidrIp=0.0.0.0/0}]"
  allow egress "$SG_P" "IpProtocol=tcp,FromPort=$PORT,ToPort=$PORT,UserIdGroupPairs=[{GroupId=$SG_W}]"
  # Only now, with every listed rule in place: the ones that aren't listed.
  local g
  for g in "$SG_W" "$SG_P"; do
    local rules out in
    rules=$(command aws --region "$REGION" ec2 describe-security-group-rules --filters Name=group-id,Values="$g" --output json)
    out=$(stale_rules true "$g" <<<"$rules")
    in=$(stale_rules false "$g" <<<"$rules")
    # shellcheck disable=SC2086
    [[ -z "$out" ]] || aws ec2 revoke-security-group-egress --group-id "$g" --security-group-rule-ids $out >/dev/null
    # shellcheck disable=SC2086
    [[ -z "$in" ]] || aws ec2 revoke-security-group-ingress --group-id "$g" --security-group-rule-ids $in >/dev/null
  done
}

# stale_rules egress(true|false) group, the group's rules as JSON on stdin:
# the ids of the rules in that direction that groups() doesn't list.
stale_rules() {
  python3 -c '
import json, sys
egress, g, w, p, port = sys.argv[1] == "true", sys.argv[2], sys.argv[3], sys.argv[4], int(sys.argv[5])
listed = {
    (w, False, "tcp", port, port, p),
    (w, True, "tcp", 443, 443, "0.0.0.0/0"),
    (p, True, "tcp", 443, 443, "0.0.0.0/0"),
    (p, True, "tcp", port, port, w),
    }
for r in json.load(sys.stdin)["SecurityGroupRules"]:
    if r["IsEgress"] != egress:
        continue
    to = r.get("CidrIpv4") or r.get("CidrIpv6") or r.get("PrefixListId") or (r.get("ReferencedGroupInfo") or {}).get("GroupId")
    if (g, egress, r.get("IpProtocol"), r.get("FromPort"), r.get("ToPort"), to) not in listed:
        print(r["SecurityGroupRuleId"])
' "$1" "$2" "$SG_W" "$SG_P" "$PORT" | tr '\n' ' '
}

# --- the worker ----------------------------------------------------------

IMAGE=""

# An image taken from deploy/planque-images by its digest is tagged live-<time> once a task names it, so that
# repository's lifecycle keeps it. One built here is tagged by its commit and week, as before.
live() { if [[ "$1" == *@sha256:* ]]; then PLANQUE_IMAGES_REGION=$REGION bash "$ROOT/deploy/planque-images/aws.sh" live "$1"; fi; }

image() {
  local repo=$W tag=${BROWSER_IMAGE_TAG:-$(git -C "$ROOT" rev-parse --short=12 HEAD)-$(date -u +%G%V)}
  local host=$ACCOUNT.dkr.ecr.$REGION.amazonaws.com
  IMAGE=$host/$repo:$tag
  if aws ecr describe-repositories --repository-names "$repo" --query 'repositories[0].repositoryName' >/dev/null 2>&1; then
    have "image repository $repo"
  elif step "create image repository $repo (scan on push, tags immutable)"; then
    aws ecr create-repository --repository-name "$repo" --image-scanning-configuration scanOnPush=true \
      --image-tag-mutability IMMUTABLE --query repository.repositoryName >/dev/null
    aws ecr put-lifecycle-policy --repository-name "$repo" --lifecycle-policy-text \
      '{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":5},"action":{"type":"expire"}}]}' >/dev/null
  fi
  # The image built on AWS from this commit (deploy/planque-images), taken by its digest once its build is read and
  # checked: a build that ran other than as defined, or whose image has no Chromium version, is refused. Built here
  # only with PLANQUE_LOCAL_BUILD=1, or with BROWSER_IMAGE_TAG naming an image.
  if [[ -z "${PLANQUE_LOCAL_BUILD:-}" && -z "${BROWSER_IMAGE_TAG:-}" ]]; then
    if [[ -n "$(git -C "$ROOT" status --porcelain)" ]]; then
      echo "the tree has changes that aren't in $(git -C "$ROOT" rev-parse --short=12 HEAD): the image built on AWS is that commit's alone" >&2
      return 1
    fi
    local sha line
    sha=$(git -C "$ROOT" rev-parse HEAD)
    if ! line=$(PLANQUE_IMAGES_REGION=$REGION bash "$ROOT/deploy/planque-images/aws.sh" verify "$sha" | awk '$1 == "browser"') || [[ -z "$line" ]]; then
      echo "no checked image of $sha: build it (bash deploy/planque-images/aws.sh start $sha), or set PLANQUE_LOCAL_BUILD=1" >&2
      return 1
    fi
    IMAGE=$(awk '{print $2}' <<<"$line")
    have "image $IMAGE, $(awk '{print $3 ", " $4}' <<<"$line")"
    return
  fi
  if aws ecr describe-images --repository-name "$repo" --image-ids imageTag="$tag" --query 'imageDetails[0].imageTags[0]' >/dev/null 2>&1; then
    have "image $repo:$tag"
  elif step "build deploy/browserworker/Dockerfile for linux/arm64 and push it as $repo:$tag"; then
    # The image names its commit (its tag, and the worker's /contract), so
    # it's built from that commit alone: a change not committed, or a file
    # git doesn't track, would be in the image and in no commit.
    if [[ -n "$(git -C "$ROOT" status --porcelain)" ]]; then
      echo "the tree has changes that aren't in $(git -C "$ROOT" rev-parse --short=12 HEAD): commit them or set them aside, so the image is the commit it names" >&2
      return 1
    fi
    aws ecr get-login-password | docker login --username AWS --password-stdin "$host" >/dev/null
    docker buildx build --pull --no-cache --platform linux/arm64 -f "$ROOT/deploy/browserworker/Dockerfile" \
      --build-arg COMMIT="$(git -C "$ROOT" rev-parse HEAD)" -t "$IMAGE" --push "$ROOT" >&2
  fi
}

KEY="" KEY_SUM=""

# key keeps planque's key when it has one, otherwise makes one. Never printed.
key() {
  KEY=$(command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" --output json \
    | python3 -c 'import json,sys; print((json.load(sys.stdin).get("Environment") or {}).get("Variables",{}).get("PLANQUE_BROWSER_KEY",""))')
  if [[ -n "$KEY" ]]; then have "planque's browser key (kept)"; elif step "make planque's browser key (32 random bytes)"; then
    KEY=$(openssl rand -hex 32)
  fi
  if [[ -n "$KEY" ]]; then KEY_SUM=$(printf %s "$KEY" | shasum -a 256 | cut -d' ' -f1); fi
}

AGENT_ORIGIN="" AGENT_ARN=""

# agent keeps the agent's key when planque has one, otherwise makes one,
# only when the agent's origin is set. Never printed.
agent() {
  local now; now=$(command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" --output json 2>/dev/null || echo '{}')
  AGENT_ORIGIN=${PLANQUE_AGENT_ORIGIN:-$(printf %s "$now" | python3 -c 'import json,sys; print((json.load(sys.stdin).get("Environment") or {}).get("Variables",{}).get("PLANQUE_AGENT_ORIGIN",""))')}
  if [[ -z "$AGENT_ORIGIN" ]]; then
    # Without the agent, the worker reads no robots.txt and keeps no pace:
    # planque would count every host a session opened as lost, so a second
    # task would only wait.
    [[ "$TASKS" -lt 2 ]] || { echo "BROWSER_TASKS=$TASKS needs the agent's identity (PLANQUE_AGENT_ORIGIN): without it the worker keeps no site's spacing to hand on" >&2; exit 2; }
    have "no agent identity (PLANQUE_AGENT_ORIGIN unset): requests go unsigned"; return 0
  fi
  [[ "$AGENT_ORIGIN" =~ ^https://[a-z0-9.-]+$ ]] || { echo "PLANQUE_AGENT_ORIGIN is an https origin, such as https://agent.example" >&2; exit 2; }
  AGENT_ARN=$(aws secretsmanager describe-secret --secret-id "$NAME/agent-keys" --query ARN 2>/dev/null || true)
  if [[ -n "$AGENT_ARN" && "$AGENT_ARN" != None ]]; then have "the agent's key, in Secrets Manager ($NAME/agent-keys)"
  elif step "make the agent's Ed25519 key (32 random bytes) and keep it in Secrets Manager as $NAME/agent-keys"; then
    AGENT_ARN=$(python3 -c 'import base64,json,secrets; print(json.dumps({"keys": base64.urlsafe_b64encode(secrets.token_bytes(32)).rstrip(b"=").decode()}))' \
      | aws secretsmanager create-secret --name "$NAME/agent-keys" --secret-string file:///dev/stdin --query ARN)
  fi
  if [[ "$AGENT_ARN" == None ]]; then AGENT_ARN=""; fi
}

TLS_ARN="" TLS_PIN=""

# workertls keeps the worker's TLS key when Secrets Manager has one, otherwise
# makes one (ECDSA P-256, self-signed: planque trusts it by its pin alone),
# and with BROWSER_TLS_ROTATE=1 replaces it, giving planque the new pin
# (pinfirst) before the secret holds the new key. The key goes from openssl into
# the secret through a private temporary folder, never into a variable, an
# argument or the output; the pin (the public key's SPKI SHA-256, hex) is the
# secret's tag "pin", so it's read without reading the key.
workertls() {
  TLS_ARN=$(aws secretsmanager describe-secret --secret-id "$NAME/worker-tls" --query ARN 2>/dev/null || true)
  [[ "$TLS_ARN" == None ]] && TLS_ARN=""
  local verb=""
  if [[ -z "$TLS_ARN" ]]; then
    step "make the worker's TLS key (ECDSA P-256, self-signed) and keep it in Secrets Manager as $NAME/worker-tls, its pin as a tag" && verb=create
  elif [[ "${BROWSER_TLS_ROTATE:-}" == 1 ]]; then
    step "replace the worker's TLS key in $NAME/worker-tls (planque takes the new pin before the worker rolls)" && verb=rotate
  fi
  if [[ -n "$verb" ]]; then
    local d; d=$(umask 077; mktemp -d)
    openssl ecparam -name prime256v1 -genkey -noout -out "$d/key" 2>/dev/null
    openssl req -new -x509 -key "$d/key" -out "$d/cert" -days 3650 -subj "/CN=worker.$NS" 2>/dev/null
    TLS_PIN=$(openssl x509 -in "$d/cert" -pubkey -noout | openssl pkey -pubin -outform DER | shasum -a 256 | cut -d' ' -f1)
    cat "$d/cert" "$d/key" | python3 -c 'import json,sys; print(json.dumps({"tls": sys.stdin.read()}))' > "$d/secret"
    if [[ "$verb" == create ]]; then
      TLS_ARN=$(aws secretsmanager create-secret --name "$NAME/worker-tls" --secret-string "file://$d/secret" --tags "Key=pin,Value=$TLS_PIN" --query ARN)
    else
      # planque takes the new pin before the secret holds the new key: every
      # hosted session gets a fresh task, and one started after the write
      # presents the new key, which planque must already know.
      pinfirst
      aws secretsmanager put-secret-value --secret-id "$NAME/worker-tls" --secret-string "file://$d/secret" --query ARN >/dev/null
      aws secretsmanager tag-resource --secret-id "$NAME/worker-tls" --tags "Key=pin,Value=$TLS_PIN"
    fi
    rm -rf "$d"
  elif [[ -n "$TLS_ARN" ]]; then
    TLS_PIN=$(aws secretsmanager describe-secret --secret-id "$NAME/worker-tls" --query "Tags[?Key=='pin']|[0].Value")
    have "the worker's TLS key, in Secrets Manager ($NAME/worker-tls), pin $TLS_PIN"
  fi
  [[ "$TLS_PIN" == None ]] && TLS_PIN=""
  if [[ -n "$TLS_ARN" && ! "$TLS_PIN" =~ ^[0-9a-f]{64}$ ]]; then
    echo "$NAME/worker-tls has no pin tag of 64 hex characters: planque couldn't check the worker" >&2; exit 2
  fi
}

# pinfirst gives planque the worker's new pin beside the one it holds, before
# the worker rolls onto the new key, when planque already reaches the worker
# over TLS: no request goes to a worker planque can't check, and none fails
# for a key planque doesn't know yet. planque() keeps only the new pin.
pinfirst() {
  [[ -n "$TLS_PIN" ]] || return 0
  local now; now=$(command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" --output json 2>/dev/null || echo '{}')
  local held; held=$(printf %s "$now" | python3 -c 'import json,sys
v=(json.load(sys.stdin).get("Environment") or {}).get("Variables",{})
print(v.get("PLANQUE_BROWSER_PIN","") if v.get("PLANQUE_BROWSER_URL","").startswith("https://") else "")')
  [[ -n "$held" && ",$held," != *",$TLS_PIN,"* ]] || return 0
  step "give planque the worker's new pin beside the one it holds, before the worker rolls" || return 0
  local env; env=$(printf %s "$now" | PIN="$TLS_PIN" python3 -c 'import json,os,sys
v=(json.load(sys.stdin).get("Environment") or {}).get("Variables",{})
v["PLANQUE_BROWSER_PIN"]=v["PLANQUE_BROWSER_PIN"].split(",")[0]+","+os.environ["PIN"]
print(json.dumps({"Variables":v}))')
  aws lambda update-function-configuration --function-name "$FN" --environment "$env" --query FunctionName >/dev/null
  aws lambda wait function-updated-v2 --function-name "$FN"
}

NS_ID="" SVC_REG=""

discovery() {
  NS_ID=$(aws servicediscovery list-namespaces --filters Name=NAME,Values="$NS",Condition=EQ --query 'Namespaces[0].Id' 2>/dev/null || true)
  [[ "$NS_ID" == None ]] && NS_ID=""
  if [[ -n "$NS_ID" ]]; then have "private namespace $NS"; elif step "create the private DNS namespace $NS in the VPC"; then
    local op; op=$(aws servicediscovery create-private-dns-namespace --name "$NS" --vpc "$VPC" --query OperationId)
    until [[ "$(aws servicediscovery get-operation --operation-id "$op" --query Operation.Status)" == SUCCESS ]]; do sleep 5; done
    NS_ID=$(aws servicediscovery list-namespaces --filters Name=NAME,Values="$NS",Condition=EQ --query 'Namespaces[0].Id')
  fi
  SVC_REG=$(aws servicediscovery list-services --filters Name=NAMESPACE_ID,Values="${NS_ID:-none}",Condition=EQ \
    --query "Services[?Name=='worker']|[0].Arn" 2>/dev/null || true)
  [[ "$SVC_REG" == None ]] && SVC_REG=""
  if [[ -n "$SVC_REG" ]]; then have "name worker.$NS"; elif step "register the name worker.$NS (A record, 10 s)"; then
    SVC_REG=$(aws servicediscovery create-service --name worker --namespace-id "$NS_ID" \
      --dns-config 'RoutingPolicy=MULTIVALUE,DnsRecords=[{Type=A,TTL=10}]' \
      --health-check-custom-config FailureThreshold=1 --query Service.Arn)
  fi
}

worker() {
  if aws iam get-role --role-name "$EXEC_ROLE" --query Role.RoleName >/dev/null 2>&1; then
    have "task execution role (pull the image, write its logs)"
  elif step "create the task execution role (pull the image, write its logs; nothing else)"; then
    aws iam create-role --role-name "$EXEC_ROLE" --query Role.RoleName --assume-role-policy-document \
      '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ecs-tasks.amazonaws.com"},"Action":"sts:AssumeRole"}]}' >/dev/null
    aws iam attach-role-policy --role-name "$EXEC_ROLE" --policy-arn arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy
    sleep 10 # IAM is eventually consistent
  fi
  if [[ -n "$AGENT_ARN" ]] && step "let the task execution role read $NAME/agent-keys (that secret only)"; then
    aws iam put-role-policy --role-name "$EXEC_ROLE" --policy-name agent-keys --policy-document \
      "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"secretsmanager:GetSecretValue\",\"Resource\":\"$AGENT_ARN\"}]}"
  fi
  if [[ -n "$TLS_ARN" ]] && step "let the task execution role read $NAME/worker-tls (that secret only; planque never can)"; then
    aws iam put-role-policy --role-name "$EXEC_ROLE" --policy-name worker-tls --policy-document \
      "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"secretsmanager:GetSecretValue\",\"Resource\":\"$TLS_ARN\"}]}"
  fi
  if step "keep the worker's logs 30 days in $LOGS"; then
    aws logs create-log-group --log-group-name "$LOGS" >/dev/null 2>&1 || true
    aws logs put-retention-policy --log-group-name "$LOGS" --retention-in-days 30
  fi
  if [[ "$(aws ecs describe-clusters --clusters "$W" --query 'clusters[0].status' 2>/dev/null || true)" == ACTIVE ]]; then
    have "ECS cluster $W"
  elif step "create the ECS cluster $W"; then
    aws ecs create-cluster --cluster-name "$W" --query cluster.status >/dev/null
  fi
  local td=""
  if step "register the task: arm64, $CPU CPU units, $MEM MB, one session in its life, a read-only root with /tmp its own, no task role (it calls nothing in AWS), PLANQUE_WORKER_KEY_SHA256"; then
    td=$(python3 -c 'import json,sys
img,logs,region,cpu,mem,port,ks,role,fam,mx,origin,arn,tls=sys.argv[1:]
env=[{"name":"PLANQUE_WORKER_KEY_SHA256","value":ks},{"name":"PLANQUE_WORKER_MAX_SESSIONS","value":mx},{"name":"PLANQUE_WORKER_ONE_SESSION","value":"1"},{"name":"PLANQUE_WORKER_DRAIN","value":"95"}]
secrets=[]
if origin and arn:
  env.append({"name":"PLANQUE_AGENT_ORIGIN","value":origin}); secrets.append({"name":"PLANQUE_AGENT_KEYS","valueFrom":arn+":keys::"})
if tls:
  secrets.append({"name":"PLANQUE_WORKER_TLS","valueFrom":tls+":tls::"})
print(json.dumps({"family":fam,"requiresCompatibilities":["FARGATE"],"networkMode":"awsvpc","cpu":cpu,"memory":mem,
 "runtimePlatform":{"cpuArchitecture":"ARM64","operatingSystemFamily":"LINUX"},"executionRoleArn":role,
 "volumes":[{"name":"tmp"}],
 "containerDefinitions":[{"name":"worker","image":img,"essential":True,"stopTimeout":120,
  "readonlyRootFilesystem":True,"mountPoints":[{"sourceVolume":"tmp","containerPath":"/tmp","readOnly":False}],
  "portMappings":[{"containerPort":int(port),"protocol":"tcp"}],
  "environment":env,"secrets":secrets,
  "logConfiguration":{"logDriver":"awslogs","options":{"awslogs-group":logs,"awslogs-region":region,"awslogs-stream-prefix":"worker"}}}]}))' \
      "$IMAGE" "$LOGS" "$REGION" "$CPU" "$MEM" "$PORT" "$KEY_SUM" \
      "$(aws iam get-role --role-name "$EXEC_ROLE" --query Role.Arn)" "$W" "$MAX" "$AGENT_ORIGIN" "$AGENT_ARN" "$TLS_ARN")
    td=$(aws ecs register-task-definition --cli-input-json "$td" --query taskDefinition.taskDefinitionArn)
    live "$IMAGE"
  fi
  local net="awsvpcConfiguration={subnets=[$PRIV_A,$PRIV_B],securityGroups=[$SG_W],assignPublicIp=DISABLED}"
  # The old task stops before a new one starts, on a deploy as after a
  # session: two tasks never run at once, so each fresh task's wait keeps a
  # site's spacing. ECS refuses that (maximumPercent 100) on a service that
  # rebalances its tasks across zones, which a service is made with by
  # default: each call that sets it turns rebalancing off with it. With one
  # task there is nothing to rebalance.
  local DEPLOY="maximumPercent=100,minimumHealthyPercent=0"
  if [[ "$(aws ecs describe-services --cluster "$W" --services worker --query 'services[0].status' 2>/dev/null || true)" == ACTIVE ]]; then
    have "ECS service worker"
    # With the setter on, a roll keeps the count it set.
    # (A word list, not an array: an empty one fails under set -u in bash 3.2.)
    local count="--desired-count $TASKS"; [[ "$SCALER_ON" == off ]] || count=""
    if step "roll the service onto the new task"; then
      aws ecs update-service --cluster "$W" --service worker --task-definition "$td" $count --network-configuration "$net" \
        --deployment-configuration "$DEPLOY" --availability-zone-rebalancing DISABLED --query service.status >/dev/null
    fi
  elif step "create the ECS service worker: $LOW task(s), private subnets, no public IP, named worker.$NS"; then
    aws ecs create-service --cluster "$W" --service-name worker --task-definition "$td" --desired-count "$LOW" \
      --deployment-configuration "$DEPLOY" --availability-zone-rebalancing DISABLED --launch-type FARGATE --platform-version LATEST --network-configuration "$net" \
      --service-registries "registryArn=$SVC_REG" --query service.status >/dev/null
  fi
  if [[ "$MODE" == up ]]; then aws ecs wait services-stable --cluster "$W" --services worker; fi
}

# --- the task setter -----------------------------------------------------

# scaler_policy is the setter role's one policy: the count on the worker's
# service (and reading it, for the alarm's check), protection on the
# worker's tasks and finding one by its address, and planque's task records
# alone (GetItem, its BROWSERTASK partition). Its own logs, nothing else.
scaler_policy() {
  local ecs="arn:aws:ecs:$REGION:$ACCOUNT"
  printf '%s' "{\"Version\":\"2012-10-17\",\"Statement\":[\
{\"Effect\":\"Allow\",\"Action\":[\"logs:CreateLogStream\",\"logs:PutLogEvents\"],\"Resource\":\"arn:aws:logs:$REGION:$ACCOUNT:log-group:/aws/lambda/$SCALER:*\"},\
{\"Effect\":\"Allow\",\"Action\":[\"ecs:UpdateService\",\"ecs:DescribeServices\"],\"Resource\":\"$ecs:service/$W/worker\"},\
{\"Effect\":\"Allow\",\"Action\":[\"ecs:UpdateTaskProtection\",\"ecs:DescribeTasks\"],\"Resource\":\"$ecs:task/$W/*\"},\
{\"Effect\":\"Allow\",\"Action\":\"ecs:ListTasks\",\"Resource\":\"*\",\"Condition\":{\"ArnEquals\":{\"ecs:cluster\":\"$ecs:cluster/$W\"}}},\
{\"Effect\":\"Allow\",\"Action\":\"dynamodb:GetItem\",\"Resource\":\"arn:aws:dynamodb:$REGION:$ACCOUNT:table/$TABLE\",\"Condition\":{\"ForAllValues:StringEquals\":{\"dynamodb:LeadingKeys\":[\"BROWSERTASK\"]}}}]}"
}

# invoke_policy is planque's one grant on the setter: its AWS_IAM URL, and
# the function only through that URL, so planque can't invoke it directly
# with the alarm's own event.
invoke_policy() {
  local fn="arn:aws:lambda:$REGION:$ACCOUNT:function:$SCALER"
  printf '%s' "{\"Version\":\"2012-10-17\",\"Statement\":[\
{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunctionUrl\",\"Resource\":\"$fn\",\"Condition\":{\"StringEquals\":{\"lambda:FunctionUrlAuthType\":\"AWS_IAM\"}}},\
{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunction\",\"Resource\":\"$fn\",\"Condition\":{\"Bool\":{\"lambda:InvokedViaFunctionUrl\":\"true\"}}}]}"
}

# The alarm's rule: each worker task that starts in the cluster.
alarm_pattern() {
  printf '%s' "{\"source\":[\"aws.ecs\"],\"detail-type\":[\"ECS Task State Change\"],\"detail\":{\"clusterArn\":[\"arn:aws:ecs:$REGION:$ACCOUNT:cluster/$W\"],\"lastStatus\":[\"RUNNING\"]}}"
}

# POLICY_SAME compares a policy IAM hands back (stdin) with the one sent
# (argv[1]) as policies: keys' order, a lone value or a list of one, and
# statements' order and Sids aside. Anything else is a difference.
POLICY_SAME='import json,sys
def norm(x):
  if isinstance(x,dict): return {k:norm(v) for k,v in x.items() if k!="Sid"}
  if isinstance(x,list):
    v=[norm(i) for i in x]
    return v[0] if len(v)==1 and not isinstance(v[0],dict) else sorted(v,key=lambda i:json.dumps(i,sort_keys=True))
  return x
try: have=json.loads(sys.stdin.read())
except Exception: sys.exit(1)
sys.exit(0 if norm(have)==norm(json.loads(sys.argv[1])) else 1)'

# put_policy role name policy: writes an inline policy and reads it back;
# anything but what was sent ends the run.
put_policy() {
  aws iam put-role-policy --role-name "$1" --policy-name "$2" --policy-document "$3"
  if ! command aws --region "$REGION" --output json iam get-role-policy --role-name "$1" --policy-name "$2" --query PolicyDocument \
    | python3 -c "$POLICY_SAME" "$3"; then
    echo "$1's $2 policy reads back other than it was written: stopping" >&2
    exit 1
  fi
}

# no_ecs_for_worker: the worker's task has no role to call AWS with, and its
# execution role (which ECS uses to start it, not the task) holds no ECS
# action: only the setter changes the count or protects a task.
no_ecs_for_worker() {
  local role
  role=$(aws ecs describe-task-definition --task-definition "$W" --query taskDefinition.taskRoleArn 2>/dev/null || true)
  if [[ -n "$role" && "$role" != None ]]; then echo "the worker's task has a role: stopping" >&2; exit 1; fi
  local p
  for p in $(aws iam list-role-policies --role-name "$EXEC_ROLE" --query PolicyNames); do
    if command aws --region "$REGION" --output json iam get-role-policy --role-name "$EXEC_ROLE" --policy-name "$p" --query PolicyDocument | grep -q '"ecs:'; then
      echo "the worker's execution role's $p policy names an ECS action: stopping" >&2; exit 1
    fi
  done
  for p in $(aws iam list-attached-role-policies --role-name "$EXEC_ROLE" --query 'AttachedPolicies[].PolicyArn'); do
    [[ "$p" == arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy ]] && continue
    echo "the worker's execution role has $p attached: stopping" >&2; exit 1
  done
}

scaler() {
  if [[ "$SCALER_ON" == off ]]; then
    if aws lambda get-function --function-name "$SCALER" --query Configuration.FunctionName >/dev/null 2>&1; then
      say "  the setter is there and BROWSER_SCALER is off: planque is taken off it below; down removes it"
    fi
    return 0
  fi
  if ! step "the task setter $SCALER: sets the worker's count between $LOW and $HIGH and protects a busy task; an AWS_IAM URL only planque's role may invoke; a rule that runs its check at each task start"; then return 0; fi
  local srole=$SCALER
  if ! aws iam get-role --role-name "$srole" --query Role.RoleName >/dev/null 2>&1; then
    aws iam create-role --role-name "$srole" --query Role.RoleName --assume-role-policy-document \
      '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}' >/dev/null
    sleep 10 # IAM is eventually consistent
  fi
  put_policy "$srole" "$srole" "$(scaler_policy)"
  no_ecs_for_worker
  aws logs create-log-group --log-group-name "/aws/lambda/$SCALER" >/dev/null 2>&1 || true
  aws logs put-retention-policy --log-group-name "/aws/lambda/$SCALER" --retention-in-days 30
  local out; out=$(mktemp -d)
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags=-s -o "$out/bootstrap" ./cmd/browserscaler)
  (cd "$out" && zip -q function.zip bootstrap)
  local env="Variables={BROWSER_CLUSTER=$W,BROWSER_SERVICE=worker,BROWSER_MIN_TASKS=$LOW,BROWSER_MAX_TASKS=$HIGH,PLANQUE_TABLE=$TABLE,PLANQUE_ROLE=$LAMBDA_ROLE}"
  if aws lambda get-function --function-name "$SCALER" --query Configuration.FunctionName >/dev/null 2>&1; then
    aws lambda update-function-code --function-name "$SCALER" --zip-file "fileb://$out/function.zip" --query FunctionName >/dev/null
    aws lambda wait function-updated-v2 --function-name "$SCALER"
    aws lambda update-function-configuration --function-name "$SCALER" --environment "$env" --query FunctionName >/dev/null
    aws lambda wait function-updated-v2 --function-name "$SCALER"
  else
    local srole_arn; srole_arn=$(aws iam get-role --role-name "$srole" --query Role.Arn)
    local i
    for i in 1 2 3 4 5; do # a new role takes a moment to be assumable
      if aws lambda create-function --function-name "$SCALER" --runtime provided.al2023 --architectures arm64 \
        --handler bootstrap --role "$srole_arn" --zip-file "fileb://$out/function.zip" --timeout 15 --memory-size 128 \
        --environment "$env" --query FunctionName >/dev/null 2>&1; then break; fi
      sleep 5
    done
    aws lambda wait function-active-v2 --function-name "$SCALER"
  fi
  # One at a time: two counts never race.
  aws lambda put-function-concurrency --function-name "$SCALER" --reserved-concurrent-executions 1 >/dev/null
  if ! aws lambda get-function-url-config --function-name "$SCALER" --query FunctionUrl >/dev/null 2>&1; then
    aws lambda create-function-url-config --function-name "$SCALER" --auth-type AWS_IAM --query FunctionUrl >/dev/null
  fi
  [[ "$(aws lambda get-function-url-config --function-name "$SCALER" --query AuthType)" == AWS_IAM ]] || {
    echo "the setter's URL isn't AWS_IAM: stopping" >&2; exit 1; }
  put_policy "$LAMBDA_ROLE" browser-scaler "$(invoke_policy)"
  # The alarm's rule: its one target is the setter, with the scheduled
  # event's fixed body; the setter's permission names this rule alone.
  local rule=$W-tasks fn_arn
  fn_arn=$(aws lambda get-function --function-name "$SCALER" --query Configuration.FunctionArn)
  local rule_arn; rule_arn=$(aws events put-rule --name "$rule" --event-pattern "$(alarm_pattern)" --state ENABLED --query RuleArn)
  local target; target=$(python3 -c 'import json,sys; print(json.dumps([{"Id": "setter", "Arn": sys.argv[1], "Input": json.dumps({"rawPath": "/v1/count", "headers": {}, "body": "{}", "requestContext": {"domainName": "schedule.internal", "http": {"method": "POST", "sourceIp": "127.0.0.1"}}})}]))' "$fn_arn")
  aws events put-targets --rule "$rule" --targets "$target" --query FailedEntryCount >/dev/null
  local t; for t in $(aws events list-targets-by-rule --rule "$rule" --query 'Targets[].Id'); do
    [[ "$t" == setter ]] || aws events remove-targets --rule "$rule" --ids "$t" --query FailedEntryCount >/dev/null
  done
  if ! out=$(aws lambda add-permission --function-name "$SCALER" --statement-id tasks-rule --principal events.amazonaws.com \
    --action lambda:InvokeFunction --source-arn "$rule_arn" 2>&1 >/dev/null); then
    grep -q ResourceConflictException <<<"$out" || { echo "the rule's permission couldn't be added: $out" >&2; exit 1; }
  fi
}

# --- planque -------------------------------------------------------------

planque() {
  # The worker's address for planque: https once it has a TLS key.
  local url="http://worker.$NS:$PORT"; [[ -z "${TLS_PIN:-}" ]] || url="https://worker.$NS:$PORT"
  if ! step "planque's Lambda: may manage its network interfaces, joins the private subnets with group $W-planque, gets PLANQUE_BROWSER_URL=$url (with the worker's pin when https), PLANQUE_BROWSER_KEY, and the setter's URL with BROWSER_SCALER=on (other settings kept: with PLANQUE_BROWSER_OFFER unset, no account is offered the browser)"; then return 0; fi
  aws iam attach-role-policy --role-name "$LAMBDA_ROLE" --policy-arn arn:aws:iam::aws:policy/service-role/AWSLambdaVPCAccessExecutionRole
  if [[ -n "$AGENT_ARN" ]]; then
    # planque reads the agent's key by reference, that one secret only.
    aws iam put-role-policy --role-name "$LAMBDA_ROLE" --policy-name agent-keys --policy-document \
      "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"secretsmanager:GetSecretValue\",\"Resource\":\"$AGENT_ARN\"}]}"
  fi
  # The setter's URL with it on; without it, planque's off it (the deploy's count stands).
  local surl=""
  if [[ "$SCALER_ON" == on ]]; then surl=$(aws lambda get-function-url-config --function-name "$SCALER" --query FunctionUrl); surl=${surl%/}; fi
  if [[ "$SCALER_ON" == off ]] && aws iam get-role-policy --role-name "$LAMBDA_ROLE" --policy-name browser-scaler --query PolicyName >/dev/null 2>&1; then
    aws iam delete-role-policy --role-name "$LAMBDA_ROLE" --policy-name browser-scaler
  fi
  local env; env=$(command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" --output json \
    | PLANQUE_BROWSER_KEY="$KEY" AGENT_ORIGIN="$AGENT_ORIGIN" AGENT_ARN="$AGENT_ARN" PIN="${TLS_PIN:-}" SCALER_URL="$surl" python3 -c 'import json,os,sys
v=(json.load(sys.stdin).get("Environment") or {}).get("Variables",{})
v["PLANQUE_BROWSER_URL"]=sys.argv[1]; v["PLANQUE_BROWSER_KEY"]=os.environ["PLANQUE_BROWSER_KEY"]
if os.environ.get("SCALER_URL"):
  v["PLANQUE_BROWSER_SCALER_URL"]=os.environ["SCALER_URL"]
else:
  v.pop("PLANQUE_BROWSER_SCALER_URL", None)
if os.environ.get("PIN"):
  v["PLANQUE_BROWSER_PIN"]=os.environ["PIN"]
else:
  v.pop("PLANQUE_BROWSER_PIN", None)
v.pop("PLANQUE_AGENT_KEYS", None)
if os.environ.get("AGENT_ORIGIN") and os.environ.get("AGENT_ARN"):
  v["PLANQUE_AGENT_ORIGIN"]=os.environ["AGENT_ORIGIN"]; v["PLANQUE_AGENT_KEYS_SECRET"]=os.environ["AGENT_ARN"]
print(json.dumps({"Variables":v}))' "$url")
  aws lambda update-function-configuration --function-name "$FN" --environment "$env" \
    --vpc-config "SubnetIds=$PRIV_A,$PRIV_B,SecurityGroupIds=$SG_P" --query FunctionName >/dev/null
  aws lambda wait function-updated-v2 --function-name "$FN"
}

cost() {
  python3 - "$CPU" "$MEM" "$HIGH" "$SCALER_ON" <<'EOF' >&2
import sys
cpu, mem = int(sys.argv[1]) / 1024, int(sys.argv[2]) / 1024
tasks = int(sys.argv[3])
# With the setter, the most it may run, always on: the ceiling, not the bill.
label = f"Fargate worker x{tasks}, " + ("at most" if sys.argv[4] == "on" else "always on")
h = 730  # hours in a month
# eu-west-1 on-demand list prices; check them before quoting.
fargate = tasks * (cpu * 0.03238 + mem * 0.00356) * h  # Fargate, Linux/ARM, per task
nat = 0.048 * h                                        # one NAT gateway
ip = 0.005 * h                                         # its public IPv4 address
dns = 0.50 + 1.00                                      # private hosted zone, Cloud Map
ecr = 0.10 * 1.0                                       # about 1 GB of images
print("\nmonthly, before traffic (USD, eu-west-1, on-demand):")
for k, v in ((label, fargate), ("NAT gateway", nat), ("NAT public IPv4", ip),
             ("private DNS, Cloud Map", dns), ("image storage", ecr)):
    print(f"  {k:<30} {v:7.2f}")
print(f"  {'total':<30} {fargate + nat + ip + dns + ecr:7.2f}")
print("plus per GB: NAT processing 0.048 (what planque and the browser fetch), logs 0.57 ingested")
print("DynamoDB goes through its free gateway endpoint, not the NAT.")
EOF
}

# --- down ----------------------------------------------------------------

down() {
  say "taking planque off the worker first"
  local env; env=$(command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" --output json \
    | python3 -c 'import json,sys
v=(json.load(sys.stdin).get("Environment") or {}).get("Variables",{})
v.pop("PLANQUE_BROWSER_URL",None); v.pop("PLANQUE_BROWSER_KEY",None); v.pop("PLANQUE_BROWSER_PIN",None); v.pop("PLANQUE_BROWSER_SCALER_URL",None)
print(json.dumps({"Variables":v}))')
  aws lambda update-function-configuration --function-name "$FN" --environment "$env" \
    --vpc-config SubnetIds=[],SecurityGroupIds=[] --query FunctionName >/dev/null
  aws lambda wait function-updated-v2 --function-name "$FN"
  aws iam detach-role-policy --role-name "$LAMBDA_ROLE" --policy-arn arn:aws:iam::aws:policy/service-role/AWSLambdaVPCAccessExecutionRole 2>/dev/null || true

  aws iam delete-role-policy --role-name "$LAMBDA_ROLE" --policy-name browser-scaler 2>/dev/null || true
  # The setter before the service, so nothing sets a count while it goes.
  aws events remove-targets --rule "$W-tasks" --ids setter --query FailedEntryCount >/dev/null 2>&1 || true
  aws events delete-rule --name "$W-tasks" 2>/dev/null || true
  aws lambda delete-function --function-name "$SCALER" 2>/dev/null || true
  command aws --region "$REGION" logs delete-log-group --log-group-name "/aws/lambda/$SCALER" 2>/dev/null || true
  aws iam delete-role-policy --role-name "$SCALER" --policy-name "$SCALER" 2>/dev/null || true
  aws iam delete-role --role-name "$SCALER" 2>/dev/null || true

  aws ecs update-service --cluster "$W" --service worker --desired-count 0 --query service.status >/dev/null 2>&1 || true
  aws ecs delete-service --cluster "$W" --service worker --force --query service.status >/dev/null 2>&1 || true
  aws ecs wait services-inactive --cluster "$W" --services worker 2>/dev/null || true
  aws ecs delete-cluster --cluster "$W" --query cluster.status >/dev/null 2>&1 || true
  local td
  for td in $(aws ecs list-task-definitions --family-prefix "$W" --query taskDefinitionArns 2>/dev/null || true); do
    aws ecs deregister-task-definition --task-definition "$td" --query taskDefinition.status >/dev/null || true
  done
  NS_ID=$(aws servicediscovery list-namespaces --filters Name=NAME,Values="$NS",Condition=EQ --query 'Namespaces[0].Id' 2>/dev/null || true)
  if [[ -n "$NS_ID" && "$NS_ID" != None ]]; then
    local s; for s in $(aws servicediscovery list-services --filters Name=NAMESPACE_ID,Values="$NS_ID",Condition=EQ --query 'Services[].Id'); do
      aws servicediscovery delete-service --id "$s" || true
    done
    aws servicediscovery delete-namespace --id "$NS_ID" --query OperationId >/dev/null || true
  fi
  aws ecr delete-repository --repository-name "$W" --force --query repository.repositoryName >/dev/null 2>&1 || true
  command aws --region "$REGION" logs delete-log-group --log-group-name "$LOGS" 2>/dev/null || true
  aws iam detach-role-policy --role-name "$EXEC_ROLE" --policy-arn arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy 2>/dev/null || true
  aws iam delete-role --role-name "$EXEC_ROLE" 2>/dev/null || true

  VPC=$(tagged vpc "$W")
  if [[ -n "$VPC" ]]; then
    local e
    for e in $(aws ec2 describe-vpc-endpoints --filters Name=vpc-id,Values="$VPC" --query 'VpcEndpoints[].VpcEndpointId'); do
      aws ec2 delete-vpc-endpoints --vpc-endpoint-ids "$e" >/dev/null || true
    done
    NAT=$(tagged nat-gateway "$W")
    if [[ -n "$NAT" ]]; then aws ec2 delete-nat-gateway --nat-gateway-id "$NAT" >/dev/null; aws ec2 wait nat-gateway-deleted --nat-gateway-ids "$NAT"; fi
    e=$(tagged address "$W"); [[ -z "$e" ]] || aws ec2 release-address --allocation-id "$e"
    # Lambda's interfaces linger a while after it leaves the VPC.
    local g; for g in "$W-worker" "$W-planque"; do
      local id; id=$(tagged security-group "$g")
      [[ -z "$id" ]] && continue
      for _ in $(seq 1 60); do aws ec2 delete-security-group --group-id "$id" 2>/dev/null && break; sleep 30; done
    done
    for g in "$W-public" "$W-private"; do
      local rt; rt=$(tagged route-table "$g"); [[ -z "$rt" ]] && continue
      local a; for a in $(aws ec2 describe-route-tables --route-table-ids "$rt" --query 'RouteTables[0].Associations[].RouteTableAssociationId'); do
        aws ec2 disassociate-route-table --association-id "$a"
      done
      aws ec2 delete-route-table --route-table-id "$rt"
    done
    IGW=$(tagged internet-gateway "$W")
    if [[ -n "$IGW" ]]; then aws ec2 detach-internet-gateway --internet-gateway-id "$IGW" --vpc-id "$VPC"; aws ec2 delete-internet-gateway --internet-gateway-id "$IGW"; fi
    for g in "$W-public" "$W-private-a" "$W-private-b"; do
      local sn; sn=$(tagged subnet "$g"); [[ -z "$sn" ]] || aws ec2 delete-subnet --subnet-id "$sn"
    done
    e=$(tagged network-acl "$W-private"); [[ -z "$e" ]] || aws ec2 delete-network-acl --network-acl-id "$e"
    aws ec2 delete-vpc --vpc-id "$VPC"
  fi
  say "removed the browser worker; planque runs without a browser"
}

if [[ "$MODE" == down ]]; then down; exit 0; fi
say "browser worker, $REGION ($MODE):"
network
acl
image
key
agent
workertls
pinfirst
discovery
worker
scaler
planque
cost
if [[ "$MODE" == up ]]; then say "worker.$NS:$PORT is up; planque offers the browser"; fi
