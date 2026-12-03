#!/usr/bin/env bash
# planque-pay on AWS (the threat model's T3): one Fargate task per Thune
# payment, in its own VPC, whose only way out is the pay proxy. Test mode
# only. Idempotent. Never prints account ids, ARNs or the key.
#
#   deploy/pay/aws.sh          plan: what exists, what would be created or
#                              changed, the monthly cost; reads only
#   deploy/pay/aws.sh up       create or update (needs PAY_APPLY=1)
#   deploy/pay/aws.sh check    run the pay task once in its network check
#                              mode (PAY_CHECK=network) and say whether the
#                              network holds (needs PAY_APPLY=1: it starts
#                              a task)
#
# There is no down: taking it away is done by hand, in the order up made it.
#
# The shape:
#   - a VPC of its own ($NAME-pay), so its DNS Firewall touches nothing
#     else: a private subnet for the pay tasks, with no route out at all,
#     and a public one for the pay proxy alone;
#   - the pay task's security group sends TCP 3128 to the proxy's group and
#     TCP 443 to the VPC endpoints' group, nothing else, and takes nothing;
#   - the proxy's group takes 3128 from the pay tasks' group only and sends
#     TCP 443 only; the proxy has a public address (no NAT gateway);
#   - the endpoints' group takes 443 from both groups: private DNS sends the
#     whole VPC's ECR and Logs calls to the endpoints, so the proxy pulls its
#     own image and writes its logs through them too;
#   - VPC endpoints for what Fargate itself needs on the task's network:
#     ECR (api, dkr), CloudWatch Logs, Secrets Manager, and S3 for ECR's
#     image layers (gateway; its policy reads ECR's layer bucket only). The
#     four interface endpoints carry a policy that admits only this account's
#     callers acting on this account's resources, so a task holding another
#     account's keys can't send anything out through them (a log line or a
#     secret written there); check refuses to run without those policies;
#   - Route 53 Resolver DNS Firewall on the VPC: the names below resolve,
#     every other name is NXDOMAIN, and the firewall fails closed. Security
#     groups don't filter the VPC resolver; this does.
#       the shops (PLANQUE_BROWSER_PAY_SITES, planque's), api.stripe.com,
#       planque's pay URL, the proxy's name, ECR's, Logs', Secrets
#       Manager's, ECS's (the proxy reads which task has an address) and
#       ECR's layer bucket;
#   - the proxy (cmd/payproxy) as a one-task ECS service, named
#     payproxy.$NS; per connection it asks ECS which pay task holds the
#     source address and planque which shop that task's case may reach;
#   - the pay task (cmd/paytask) as a task definition planque runs per
#     payment (RunTask, the assignment's id the one override): its own role
#     reads only its own secret (the Stripe test key) and calls planque's
#     pay URL; the image kills it at 300 s, its deadline is 4 minutes;
#   - planque's pay URL: an alias ("pay") of planque's function with an
#     AWS_IAM function URL; only the pay task's and the proxy's roles may
#     call it (their own policies), and only through the URL: their
#     lambda:InvokeFunction holds only when invoked via the function URL, so
#     neither can hand planque an event of its own making; planque's
#     handlers check which role called (pay routes 404 without an IAM
#     caller, 403 for another role);
#   - planque gets the PLANQUE_PAY_* settings and may RunTask the pay task
#     definition, passing its two roles to ECS and nothing else.
#
# Environment: AWS_REGION (default eu-west-1), PLANQUE_NAME (default
# planque), PAY_VPC_CIDR (default 10.45.0.0/16), PAY_NAMESPACE (default
# pay.internal), PAY_STRIPE_TEST_KEY (up, first run only: the task's own
# Stripe test key, rk_test_ or sk_test_, held in its secret; never printed),
# PAY_IMAGE_TAG (default the commit and the ISO week). The images are the ones
# built on AWS from this commit (deploy/planque-images), taken by digest;
# building them here instead (PLANQUE_LOCAL_BUILD=1) needs docker with buildx.
set -euo pipefail

REGION=${AWS_REGION:-eu-west-1}
NAME=${PLANQUE_NAME:-planque}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
CIDR=${PAY_VPC_CIDR:-10.45.0.0/16}
NS=${PAY_NAMESPACE:-pay.internal}
P=$NAME-pay
FN=$NAME
LAMBDA_ROLE=$NAME-lambda
EXEC_ROLE=$P-exec
TASK_ROLE=$P-task
PROXY_ROLE=$P-proxy
SECRET=$NAME/pay/stripe
LOGS=/ecs/$P
PROXY_PORT=3128
MODE=${1:-plan}
aws() ( command aws --region "$REGION" --output text "$@" )

case "$MODE" in
  plan) ;;
  up|check)
    [[ "${PAY_APPLY:-}" == 1 ]] || { echo "$MODE changes AWS: set PAY_APPLY=1 once the owner has said go" >&2; exit 2; } ;;
  *) echo "usage: $0 [plan|up|check]" >&2; exit 2 ;;
esac

ACCOUNT=$(aws sts get-caller-identity --query Account)
BASE=${CIDR%/*}; BASE=${BASE%.*.*}
ZONE="${REGION}a"
TAG=${PAY_IMAGE_TAG:-$(git -C "$ROOT" rev-parse --short=12 HEAD)-$(date -u +%G%V)}

say() { echo "$*" >&2; }
step() { if [[ "$MODE" == plan ]]; then say "  would: $1"; return 1; fi; say "  $1"; }
have() { say "  exists: $1"; }

tagged() { # the id of a resource of kind $1 tagged Name=$2, or nothing
  local q
  case "$1" in
    vpc) q=Vpcs[0].VpcId ;; subnet) q=Subnets[0].SubnetId ;;
    internet-gateway) q=InternetGateways[0].InternetGatewayId ;;
    route-table) q=RouteTables[0].RouteTableId ;; security-group) q=SecurityGroups[0].GroupId ;;
  esac
  local v; v=$(aws ec2 "describe-${1}s" --filters Name=tag:Name,Values="$2" --query "$q" 2>/dev/null || true)
  [[ "$v" == None ]] && v=""
  echo "$v"
}
nametag() { echo "ResourceType=$1,Tags=[{Key=Name,Value=$2},{Key=planque,Value=pay}]"; }

# The function's current settings, read once: the shops and the alias URL.
fnvar() {
  command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" --output json 2>/dev/null \
    | python3 -c 'import json,sys; print((json.load(sys.stdin).get("Environment") or {}).get("Variables",{}).get(sys.argv[1],""))' "$1"
}
SITES=$(fnvar PLANQUE_BROWSER_PAY_SITES)
[[ -n "$SITES" ]] || { say "planque has no PLANQUE_BROWSER_PAY_SITES: there is no test shop to pay at"; exit 2; }

# --- the network ---------------------------------------------------------

VPC="" PUB="" PRIV="" IGW="" RT_PUB="" RT_PRIV="" SG_T="" SG_X="" SG_E=""

network() {
  VPC=$(tagged vpc "$P")
  if [[ -n "$VPC" ]]; then have "VPC $P"; elif step "create VPC $P ($CIDR), DNS on"; then
    VPC=$(aws ec2 create-vpc --cidr-block "$CIDR" --tag-specifications "$(nametag vpc "$P")" --query Vpc.VpcId)
    aws ec2 wait vpc-available --vpc-ids "$VPC"
    aws ec2 modify-vpc-attribute --vpc-id "$VPC" --enable-dns-support '{"Value":true}'
    aws ec2 modify-vpc-attribute --vpc-id "$VPC" --enable-dns-hostnames '{"Value":true}'
  fi
  subnet PUB "$P-proxy" "$BASE.0.0/24"
  subnet PRIV "$P-tasks" "$BASE.1.0/24"

  IGW=$(tagged internet-gateway "$P")
  if [[ -n "$IGW" ]]; then have "internet gateway (the proxy's subnet only)"; elif step "create the internet gateway, routed from the proxy's subnet only"; then
    IGW=$(aws ec2 create-internet-gateway --tag-specifications "$(nametag internet-gateway "$P")" --query InternetGateway.InternetGatewayId)
    aws ec2 attach-internet-gateway --internet-gateway-id "$IGW" --vpc-id "$VPC"
  fi
  RT_PUB=$(tagged route-table "$P-proxy")
  if [[ -n "$RT_PUB" ]]; then have "the proxy subnet's route table"; elif step "route the proxy's subnet to the internet gateway"; then
    RT_PUB=$(aws ec2 create-route-table --vpc-id "$VPC" --tag-specifications "$(nametag route-table "$P-proxy")" --query RouteTable.RouteTableId)
    aws ec2 create-route --route-table-id "$RT_PUB" --destination-cidr-block 0.0.0.0/0 --gateway-id "$IGW" >/dev/null
    aws ec2 associate-route-table --route-table-id "$RT_PUB" --subnet-id "$PUB" >/dev/null
  fi
  RT_PRIV=$(tagged route-table "$P-tasks")
  if [[ -n "$RT_PRIV" ]]; then have "the tasks subnet's route table (no route out)"; elif step "give the tasks' subnet a route table with no route out, S3 by its gateway endpoint (ECR's layer bucket only)"; then
    RT_PRIV=$(aws ec2 create-route-table --vpc-id "$VPC" --tag-specifications "$(nametag route-table "$P-tasks")" --query RouteTable.RouteTableId)
    aws ec2 associate-route-table --route-table-id "$RT_PRIV" --subnet-id "$PRIV" >/dev/null
    aws ec2 create-vpc-endpoint --vpc-id "$VPC" --vpc-endpoint-type Gateway --service-name "com.amazonaws.$REGION.s3" \
      --route-table-ids "$RT_PRIV" --tag-specifications "$(nametag vpc-endpoint "$P-s3")" \
      --policy-document "{\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"s3:GetObject\",\"Resource\":\"arn:aws:s3:::prod-$REGION-starport-layer-bucket/*\"}]}" \
      --query VpcEndpoint.State >/dev/null
  fi
  groups
  endpoints
}

subnet() { # subnet VAR name cidr
  local id; id=$(tagged subnet "$2")
  if [[ -n "$id" ]]; then have "subnet $2"; elif step "create subnet $2 ($3, $ZONE)"; then
    id=$(aws ec2 create-subnet --vpc-id "$VPC" --cidr-block "$3" --availability-zone "$ZONE" \
      --tag-specifications "$(nametag subnet "$2")" --query Subnet.SubnetId)
  fi
  printf -v "$1" %s "$id"
}

# group VAR name description: the group, its rules emptied, so the listed
# ones are all it has (a new group's default allows all out).
group() {
  local id; id=$(tagged security-group "$2")
  [[ -n "$id" ]] || id=$(aws ec2 create-security-group --vpc-id "$VPC" --group-name "$2" --description "$3" \
    --tag-specifications "$(nametag security-group "$2")" --query GroupId)
  local rules out in
  rules=$(command aws --region "$REGION" ec2 describe-security-group-rules --filters Name=group-id,Values="$id" --output json)
  out=$(python3 -c 'import json,sys; print(" ".join(r["SecurityGroupRuleId"] for r in json.load(sys.stdin)["SecurityGroupRules"] if r["IsEgress"]))' <<<"$rules")
  in=$(python3 -c 'import json,sys; print(" ".join(r["SecurityGroupRuleId"] for r in json.load(sys.stdin)["SecurityGroupRules"] if not r["IsEgress"]))' <<<"$rules")
  # shellcheck disable=SC2086
  [[ -z "$out" ]] || aws ec2 revoke-security-group-egress --group-id "$id" --security-group-rule-ids $out >/dev/null
  # shellcheck disable=SC2086
  [[ -z "$in" ]] || aws ec2 revoke-security-group-ingress --group-id "$id" --security-group-rule-ids $in >/dev/null
  printf -v "$1" %s "$id"
}

groups() {
  SG_T=$(tagged security-group "$P-task") SG_X=$(tagged security-group "$P-proxy") SG_E=$(tagged security-group "$P-endpoints")
  if [[ -n "$SG_T" && -n "$SG_X" && -n "$SG_E" ]]; then have "security groups (rules reset to the listed ones)"; fi
  if ! step "security groups: task out 3128 to the proxy and 443 to the endpoints only, nothing in; proxy in 3128 from the tasks, out 443; endpoints in 443 from the tasks and the proxy"; then return 0; fi
  group SG_T "$P-task" "planque-pay task"
  group SG_X "$P-proxy" "planque-pay proxy"
  group SG_E "$P-endpoints" "planque-pay VPC endpoints"
  aws ec2 authorize-security-group-egress --group-id "$SG_T" \
    --ip-permissions "IpProtocol=tcp,FromPort=$PROXY_PORT,ToPort=$PROXY_PORT,UserIdGroupPairs=[{GroupId=$SG_X}]" \
    "IpProtocol=tcp,FromPort=443,ToPort=443,UserIdGroupPairs=[{GroupId=$SG_E}]" \
    "IpProtocol=tcp,FromPort=443,ToPort=443,PrefixListIds=[{PrefixListId=$(aws ec2 describe-prefix-lists --filters Name=prefix-list-name,Values="com.amazonaws.$REGION.s3" --query 'PrefixLists[0].PrefixListId')}]" >/dev/null
  aws ec2 authorize-security-group-ingress --group-id "$SG_X" \
    --ip-permissions "IpProtocol=tcp,FromPort=$PROXY_PORT,ToPort=$PROXY_PORT,UserIdGroupPairs=[{GroupId=$SG_T}]" >/dev/null
  aws ec2 authorize-security-group-egress --group-id "$SG_X" \
    --ip-permissions "IpProtocol=tcp,FromPort=443,ToPort=443,IpRanges=[{CidrIp=0.0.0.0/0}]" >/dev/null
  aws ec2 authorize-security-group-ingress --group-id "$SG_E" \
    --ip-permissions "IpProtocol=tcp,FromPort=443,ToPort=443,UserIdGroupPairs=[{GroupId=$SG_T},{GroupId=$SG_X}]" >/dev/null
}

ENDPOINTS=(ecr.api ecr.dkr logs secretsmanager)

# endpoint_policy e: the interface endpoint e's policy. Only this account's
# callers on this account's resources; ECR's token call names no resource,
# so on ecr.api it's allowed to this account's callers alone (the token is
# for the caller's own registry).
endpoint_policy() {
  local ours="{\"aws:PrincipalAccount\":\"$ACCOUNT\",\"aws:ResourceAccount\":\"$ACCOUNT\"}"
  local token=""
  [[ "$1" != ecr.api ]] || token=",{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"ecr:GetAuthorizationToken\",\"Resource\":\"*\",\"Condition\":{\"StringEquals\":{\"aws:PrincipalAccount\":\"$ACCOUNT\"}}}"
  echo "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":\"*\",\"Action\":\"*\",\"Resource\":\"*\",\"Condition\":{\"StringEquals\":$ours}}$token]}"
}

# endpoint_id e: the VPC's interface endpoint for e, or nothing.
endpoint_id() {
  local id; id=$(aws ec2 describe-vpc-endpoints --filters Name=vpc-id,Values="${VPC:-none}" Name=service-name,Values="com.amazonaws.$REGION.$1" \
    Name=vpc-endpoint-state,Values=pending,available --query 'VpcEndpoints[0].VpcEndpointId' 2>/dev/null || true)
  [[ "$id" == None ]] && id=""
  echo "$id"
}

# endpoint_bound id e: whether endpoint id's policy is endpoint_policy e.
# Compared as policies, not text: AWS may hand one back re-spaced, with a
# lone value as a list, "*" as {"AWS": "*"}, or the statements reordered.
# Prints nothing.
endpoint_bound() {
  aws ec2 describe-vpc-endpoints --vpc-endpoint-ids "$1" --query 'VpcEndpoints[0].PolicyDocument' 2>/dev/null \
    | python3 -c "$POLICY_SAME" "$(endpoint_policy "$2")"
}

# POLICY_SAME: python reading a policy on stdin, exiting 0 when it's the
# policy in argv[1] up to AWS's equivalent spellings, 1 otherwise.
POLICY_SAME='import json,sys
def many(v): return sorted(v) if isinstance(v, list) else [v]
def principal(p):
    if isinstance(p, dict) and set(p) == {"AWS"}: p = p["AWS"]
    return many(p) if isinstance(p, (list, str)) else p
def statement(s):
    return {"Effect": s.get("Effect"), "Principal": principal(s.get("Principal")),
            "Action": many(s.get("Action")), "Resource": many(s.get("Resource")),
            "Condition": {op: {k: many(v) for k, v in kv.items()} for op, kv in (s.get("Condition") or {}).items()},
            "rest": sorted(k for k in s if k not in ("Sid", "Effect", "Principal", "Action", "Resource", "Condition"))}
def policy(d):
    st = d.get("Statement")
    return sorted(json.dumps(statement(s), sort_keys=True) for s in (st if isinstance(st, list) else [st]))
try: have = json.loads(sys.stdin.read())
except ValueError: sys.exit(1)
sys.exit(0 if isinstance(have, dict) and policy(have) == policy(json.loads(sys.argv[1])) else 1)'


endpoints() {
  local e id
  for e in "${ENDPOINTS[@]}"; do
    id=$(endpoint_id "$e")
    if [[ -z "$id" ]]; then
      if step "create the VPC endpoint $e (interface, private DNS, the tasks' subnet, the endpoints' group, this account only)"; then
        aws ec2 create-vpc-endpoint --vpc-id "$VPC" --vpc-endpoint-type Interface --service-name "com.amazonaws.$REGION.$e" \
          --subnet-ids "$PRIV" --security-group-ids "$SG_E" --private-dns-enabled --policy-document "$(endpoint_policy "$e")" \
          --tag-specifications "$(nametag vpc-endpoint "$P-$e")" --query VpcEndpoint.State >/dev/null
      fi
    elif endpoint_bound "$id" "$e"; then have "VPC endpoint $e (this account only)"
    elif step "set the VPC endpoint $e's policy: this account's callers on this account's resources only"; then
      aws ec2 modify-vpc-endpoint --vpc-endpoint-id "$id" --policy-document "$(endpoint_policy "$e")" >/dev/null
    fi
  done
}

# --- DNS Firewall --------------------------------------------------------

PAY_HOST=""

# The names that resolve in the pay VPC; every other is NXDOMAIN.
allowed_names() {
  local h
  for h in ${SITES//,/ }; do echo "$h"; done
  echo api.stripe.com
  [[ -z "$PAY_HOST" ]] || echo "$PAY_HOST"
  echo "payproxy.$NS"
  echo "api.ecr.$REGION.amazonaws.com"
  echo "$ACCOUNT.dkr.ecr.$REGION.amazonaws.com"
  echo "prod-$REGION-starport-layer-bucket.s3.$REGION.amazonaws.com"
  echo "logs.$REGION.amazonaws.com"
  echo "secretsmanager.$REGION.amazonaws.com"
  echo "ecs.$REGION.amazonaws.com"
}

firewall() {
  local names; names=$(allowed_names | sort -u | tr '\n' ' ')
  local allow block group
  allow=$(aws route53resolver list-firewall-domain-lists --query "FirewallDomainLists[?Name=='$P-allow'].Id|[0]" 2>/dev/null || true)
  block=$(aws route53resolver list-firewall-domain-lists --query "FirewallDomainLists[?Name=='$P-everything'].Id|[0]" 2>/dev/null || true)
  group=$(aws route53resolver list-firewall-rule-groups --query "FirewallRuleGroups[?Name=='$P'].Id|[0]" 2>/dev/null || true)
  [[ "$allow" == None ]] && allow=""; [[ "$block" == None ]] && block=""; [[ "$group" == None ]] && group=""
  if [[ -n "$group" ]]; then have "DNS Firewall rule group $P (its allow list replaced with: $names)"; fi
  if ! step "DNS Firewall on VPC $P, failing closed: resolve only $names (and the names they redirect to); NXDOMAIN for everything else"; then return 0; fi
  [[ -n "$allow" ]] || allow=$(aws route53resolver create-firewall-domain-list --name "$P-allow" --creator-request-id "$P-allow-$(date +%s)" --query FirewallDomainList.Id)
  # shellcheck disable=SC2086
  aws route53resolver update-firewall-domains --firewall-domain-list-id "$allow" --operation REPLACE --domains $names >/dev/null
  if [[ -z "$block" ]]; then
    block=$(aws route53resolver create-firewall-domain-list --name "$P-everything" --creator-request-id "$P-all-$(date +%s)" --query FirewallDomainList.Id)
    aws route53resolver update-firewall-domains --firewall-domain-list-id "$block" --operation REPLACE --domains '*' >/dev/null
  fi
  if [[ -z "$group" ]]; then
    group=$(aws route53resolver create-firewall-rule-group --name "$P" --creator-request-id "$P-$(date +%s)" --query FirewallRuleGroup.Id)
    aws route53resolver create-firewall-rule --firewall-rule-group-id "$group" --firewall-domain-list-id "$allow" \
      --priority 100 --action ALLOW --name allow --firewall-domain-redirection-action TRUST_REDIRECTION_DOMAIN \
      --creator-request-id "$P-r1-$(date +%s)" >/dev/null
    aws route53resolver create-firewall-rule --firewall-rule-group-id "$group" --firewall-domain-list-id "$block" \
      --priority 200 --action BLOCK --block-response NXDOMAIN --name everything-else --creator-request-id "$P-r2-$(date +%s)" >/dev/null
  fi
  # An allowed name's CNAME chain (the layer bucket's s3-r-w, Stripe's and the
  # sites' CDNs) is resolved under that name's allow; anything not reached
  # through an allowed name still hits the block rule.
  aws route53resolver update-firewall-rule --firewall-rule-group-id "$group" --firewall-domain-list-id "$allow" \
    --firewall-domain-redirection-action TRUST_REDIRECTION_DOMAIN >/dev/null
  local assoc; assoc=$(aws route53resolver list-firewall-rule-group-associations --vpc-id "$VPC" --firewall-rule-group-id "$group" \
    --query 'FirewallRuleGroupAssociations[0].Id' 2>/dev/null || true)
  if [[ -z "$assoc" || "$assoc" == None ]]; then
    aws route53resolver associate-firewall-rule-group --firewall-rule-group-id "$group" --vpc-id "$VPC" --priority 101 \
      --name "$P" --creator-request-id "$P-a-$(date +%s)" >/dev/null
  fi
  aws route53resolver update-firewall-config --resource-id "$VPC" --firewall-fail-open DISABLED >/dev/null
}

# --- planque's pay URL ---------------------------------------------------

payurl() {
  if aws lambda get-alias --function-name "$FN" --name pay --query Name >/dev/null 2>&1; then
    have "planque alias pay"
  elif step "create planque's alias pay (\$LATEST)"; then
    aws lambda create-alias --function-name "$FN" --name pay --function-version '$LATEST' --query Name >/dev/null
  fi
  local url; url=$(aws lambda get-function-url-config --function-name "$FN" --qualifier pay --query FunctionUrl 2>/dev/null || true)
  if [[ -n "$url" && "$url" != None ]]; then have "planque's pay URL (AWS_IAM)"; elif step "give the alias an AWS_IAM function URL: planque's pay URL"; then
    url=$(aws lambda create-function-url-config --function-name "$FN" --qualifier pay --auth-type AWS_IAM --query FunctionUrl)
  fi
  [[ -z "$url" || "$url" == None ]] || { url=${url%/}; PAY_HOST=${url#https://}; }
  # The alias has no resource policy at all: only the two roles' own
  # policies reach it. A statement found there stops the deploy.
  local pol err
  if pol=$(command aws --region "$REGION" lambda get-policy --function-name "$FN" --qualifier pay --output json 2>/dev/null); then
    say "planque's pay alias has a resource policy; it must have none: remove it, then run this again"
    exit 1
  else
    err=$(command aws --region "$REGION" lambda get-policy --function-name "$FN" --qualifier pay 2>&1 >/dev/null || true)
    if [[ -n "$err" && "$err" != *ResourceNotFoundException* ]]; then
      if [[ "$MODE" == plan && "$err" == *"Function not found"* ]]; then :; else say "the pay alias's policy couldn't be read: $err"; exit 1; fi
    fi
    [[ -z "$pol" ]] && have "no resource policy on the pay alias"
  fi
}

# --- roles and the secret ------------------------------------------------

role() { # role name what policy-json-or-empty
  if aws iam get-role --role-name "$1" --query Role.RoleName >/dev/null 2>&1; then have "role $1 ($2)"
  elif step "create role $1 ($2)"; then
    aws iam create-role --role-name "$1" --query Role.RoleName --assume-role-policy-document \
      "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"Service\":\"ecs-tasks.amazonaws.com\"},\"Action\":\"sts:AssumeRole\",\"Condition\":{\"StringEquals\":{\"aws:SourceAccount\":\"$ACCOUNT\"}}}]}" >/dev/null
  fi
  if [[ -n "${3:-}" ]] && step "set $1's own policy: $2"; then
    aws iam put-role-policy --role-name "$1" --policy-name "$1" --policy-document "$3"
  fi
}

roles() {
  local alias_arn="arn:aws:lambda:$REGION:$ACCOUNT:function:$FN:pay"
  local secret_arn="arn:aws:secretsmanager:$REGION:$ACCOUNT:secret:$SECRET-*"
  local cluster_arn="arn:aws:ecs:$REGION:$ACCOUNT:cluster/$P"
  role "$EXEC_ROLE" "pull the pay images, write their logs; nothing else"
  if step "attach the task execution policy to $EXEC_ROLE"; then
    aws iam attach-role-policy --role-name "$EXEC_ROLE" --policy-arn arn:aws:iam::aws:policy/service-role/AmazonECSTaskExecutionRolePolicy
  fi
  role "$TASK_ROLE" "read its own Stripe test key, call planque's pay URL" \
    "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"secretsmanager:GetSecretValue\",\"Resource\":\"$secret_arn\"},{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunctionUrl\",\"Resource\":\"$alias_arn\",\"Condition\":{\"StringEquals\":{\"lambda:FunctionUrlAuthType\":\"AWS_IAM\"}}},{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunction\",\"Resource\":\"$alias_arn\",\"Condition\":{\"Bool\":{\"lambda:InvokedViaFunctionUrl\":\"true\"}}}]}"
  role "$PROXY_ROLE" "list and describe the pay cluster's tasks, call planque's pay URL" \
    "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"ecs:ListTasks\",\"Resource\":\"*\",\"Condition\":{\"ArnEquals\":{\"ecs:cluster\":\"$cluster_arn\"}}},{\"Effect\":\"Allow\",\"Action\":\"ecs:DescribeTasks\",\"Resource\":\"arn:aws:ecs:$REGION:$ACCOUNT:task/$P/*\"},{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunctionUrl\",\"Resource\":\"$alias_arn\",\"Condition\":{\"StringEquals\":{\"lambda:FunctionUrlAuthType\":\"AWS_IAM\"}}},{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunction\",\"Resource\":\"$alias_arn\",\"Condition\":{\"Bool\":{\"lambda:InvokedViaFunctionUrl\":\"true\"}}}]}"
  if step "let planque run the pay task (RunTask on $P's task definition in $P only) and pass its two roles to ECS"; then
    aws iam put-role-policy --role-name "$LAMBDA_ROLE" --policy-name "$P-run" --policy-document \
      "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"ecs:RunTask\",\"Resource\":\"arn:aws:ecs:$REGION:$ACCOUNT:task-definition/$P:*\",\"Condition\":{\"ArnEquals\":{\"ecs:cluster\":\"$cluster_arn\"}}},{\"Effect\":\"Allow\",\"Action\":\"iam:PassRole\",\"Resource\":[\"arn:aws:iam::$ACCOUNT:role/$EXEC_ROLE\",\"arn:aws:iam::$ACCOUNT:role/$TASK_ROLE\"],\"Condition\":{\"StringEquals\":{\"iam:PassedToService\":\"ecs-tasks.amazonaws.com\"}}}]}"
  fi
}

secret() {
  if aws secretsmanager describe-secret --secret-id "$SECRET" --query Name >/dev/null 2>&1; then
    have "the task's Stripe test key ($SECRET, kept)"
  elif step "keep the task's Stripe test key in $SECRET (from PAY_STRIPE_TEST_KEY; test keys only)"; then
    [[ "${PAY_STRIPE_TEST_KEY:-}" == rk_test_* || "${PAY_STRIPE_TEST_KEY:-}" == sk_test_* ]] \
      || { say "PAY_STRIPE_TEST_KEY must be a Stripe test key (rk_test_ or sk_test_)"; exit 2; }
    local f; f=$(mktemp); chmod 600 "$f"
    PAY_STRIPE_TEST_KEY="$PAY_STRIPE_TEST_KEY" python3 -c 'import json,os; print(json.dumps({"key":os.environ["PAY_STRIPE_TEST_KEY"]}))' >"$f"
    aws secretsmanager create-secret --name "$SECRET" --secret-string "file://$f" --query Name >/dev/null
    rm -f "$f"
  fi
}

# --- images, the proxy, the task -----------------------------------------

TASK_IMAGE="" PROXY_IMAGE=""

# An image taken from deploy/planque-images by its digest is tagged live-<time> once a task names it, so that
# repository's lifecycle keeps it. One built here is tagged by its commit and week, as before.
live() { if [[ "$1" == *@sha256:* ]]; then PLANQUE_IMAGES_REGION=$REGION bash "$ROOT/deploy/planque-images/aws.sh" live "$1"; fi; }

image() { # image repo dockerfile name(task|proxy): sets TASK_IMAGE or PROXY_IMAGE
  local host=$ACCOUNT.dkr.ecr.$REGION.amazonaws.com
  local var; var=$(tr a-z A-Z <<<"$3")_IMAGE
  printf -v "$var" '%s' "$host/$1:$TAG"
  if aws ecr describe-repositories --repository-names "$1" --query 'repositories[0].repositoryName' >/dev/null 2>&1; then
    have "image repository $1"
  elif step "create image repository $1 (scan on push, tags immutable, 5 kept)"; then
    aws ecr create-repository --repository-name "$1" --image-scanning-configuration scanOnPush=true \
      --image-tag-mutability IMMUTABLE --query repository.repositoryName >/dev/null
    aws ecr put-lifecycle-policy --repository-name "$1" --lifecycle-policy-text \
      '{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":5},"action":{"type":"expire"}}]}' >/dev/null
  fi
  # The image built on AWS from this commit (deploy/planque-images), taken by its digest once its build is read and
  # checked: a build that ran other than as defined, or a task image with no Chromium version, is refused. Built here
  # only with PLANQUE_LOCAL_BUILD=1, or with PAY_IMAGE_TAG naming an image.
  if [[ -z "${PLANQUE_LOCAL_BUILD:-}" && -z "${PAY_IMAGE_TAG:-}" ]]; then
    if [[ -n "$(git -C "$ROOT" status --porcelain)" ]]; then
      echo "the tree has changes that aren't in $(git -C "$ROOT" rev-parse --short=12 HEAD): the image built on AWS is that commit's alone" >&2
      return 1
    fi
    local sha line
    sha=$(git -C "$ROOT" rev-parse HEAD)
    if ! line=$(PLANQUE_IMAGES_REGION=$REGION bash "$ROOT/deploy/planque-images/aws.sh" verify "$sha" | awk -v n="pay-$3" '$1 == n') || [[ -z "$line" ]]; then
      echo "no checked $3 image of $sha: build it (bash deploy/planque-images/aws.sh start $sha), or set PLANQUE_LOCAL_BUILD=1" >&2
      return 1
    fi
    printf -v "$var" '%s' "$(awk '{print $2}' <<<"$line")"
    have "image ${!var}, $(awk '{print $3 ", " $4}' <<<"$line")"
    return
  fi
  if aws ecr describe-images --repository-name "$1" --image-ids imageTag="$TAG" --query 'imageDetails[0].imageTags[0]' >/dev/null 2>&1; then
    have "image $1:$TAG"
  elif step "build $2 for linux/arm64 and push it as $1:$TAG"; then
    aws ecr get-login-password | docker login --username AWS --password-stdin "$host" >/dev/null
    docker buildx build --pull --no-cache --platform linux/arm64 -f "$ROOT/$2" -t "$host/$1:$TAG" --push "$ROOT" >&2
  fi
}

NS_ID="" SVC_REG="" TASK_DEF=""

cluster() {
  if step "keep the pay logs 30 days in $LOGS"; then
    aws logs create-log-group --log-group-name "$LOGS" >/dev/null 2>&1 || true
    aws logs put-retention-policy --log-group-name "$LOGS" --retention-in-days 30
  fi
  if [[ "$(aws ecs describe-clusters --clusters "$P" --query 'clusters[0].status' 2>/dev/null || true)" == ACTIVE ]]; then
    have "ECS cluster $P"
  elif step "create the ECS cluster $P"; then
    aws ecs create-cluster --cluster-name "$P" --query cluster.status >/dev/null
  fi
  NS_ID=$(aws servicediscovery list-namespaces --filters Name=NAME,Values="$NS",Condition=EQ --query 'Namespaces[0].Id' 2>/dev/null || true)
  [[ "$NS_ID" == None ]] && NS_ID=""
  if [[ -n "$NS_ID" ]]; then have "private namespace $NS"; elif step "create the private DNS namespace $NS in VPC $P"; then
    local op; op=$(aws servicediscovery create-private-dns-namespace --name "$NS" --vpc "$VPC" --query OperationId)
    until [[ "$(aws servicediscovery get-operation --operation-id "$op" --query Operation.Status)" == SUCCESS ]]; do sleep 5; done
    NS_ID=$(aws servicediscovery list-namespaces --filters Name=NAME,Values="$NS",Condition=EQ --query 'Namespaces[0].Id')
  fi
  SVC_REG=$(aws servicediscovery list-services --filters Name=NAMESPACE_ID,Values="${NS_ID:-none}",Condition=EQ \
    --query "Services[?Name=='payproxy']|[0].Arn" 2>/dev/null || true)
  [[ "$SVC_REG" == None ]] && SVC_REG=""
  if [[ -n "$SVC_REG" ]]; then have "name payproxy.$NS"; elif step "register the name payproxy.$NS (A record, 10 s)"; then
    SVC_REG=$(aws servicediscovery create-service --name payproxy --namespace-id "$NS_ID" \
      --dns-config 'RoutingPolicy=MULTIVALUE,DnsRecords=[{Type=A,TTL=10}]' \
      --health-check-custom-config FailureThreshold=1 --query Service.Arn)
  fi
}

proxy() {
  local td=""
  if step "register the proxy's task: arm64, 0.25 vCPU, 512 MB, role $PROXY_ROLE"; then
    td=$(python3 -c 'import json,sys
img,logs,region,exe,role,fam,cluster,url,port=sys.argv[1:]
print(json.dumps({"family":fam,"requiresCompatibilities":["FARGATE"],"networkMode":"awsvpc","cpu":"256","memory":"512",
 "runtimePlatform":{"cpuArchitecture":"ARM64","operatingSystemFamily":"LINUX"},"executionRoleArn":exe,"taskRoleArn":role,
 "containerDefinitions":[{"name":"payproxy","image":img,"essential":True,"stopTimeout":10,"readonlyRootFilesystem":True,
  "portMappings":[{"containerPort":int(port),"protocol":"tcp"}],
  "environment":[{"name":"PAY_CLUSTER","value":cluster},{"name":"PLANQUE_PAY_URL","value":url},{"name":"AWS_REGION","value":region}],
  "logConfiguration":{"logDriver":"awslogs","options":{"awslogs-group":logs,"awslogs-region":region,"awslogs-stream-prefix":"proxy"}}}]}))' \
      "$PROXY_IMAGE" "$LOGS" "$REGION" \
      "$(aws iam get-role --role-name "$EXEC_ROLE" --query Role.Arn)" "$(aws iam get-role --role-name "$PROXY_ROLE" --query Role.Arn)" \
      "$P-proxy" "$P" "https://$PAY_HOST" "$PROXY_PORT")
    td=$(aws ecs register-task-definition --cli-input-json "$td" --query taskDefinition.taskDefinitionArn)
    live "$PROXY_IMAGE"
  fi
  local net="awsvpcConfiguration={subnets=[$PUB],securityGroups=[$SG_X],assignPublicIp=ENABLED}"
  if [[ "$(aws ecs describe-services --cluster "$P" --services payproxy --query 'services[0].status' 2>/dev/null || true)" == ACTIVE ]]; then
    have "ECS service payproxy"
    if step "roll the proxy onto the new task"; then
      aws ecs update-service --cluster "$P" --service payproxy --task-definition "$td" --desired-count 1 --network-configuration "$net" --query service.status >/dev/null
    fi
  elif step "create the ECS service payproxy: one task, the proxy's subnet, a public address, named payproxy.$NS"; then
    aws ecs create-service --cluster "$P" --service-name payproxy --task-definition "$td" --desired-count 1 \
      --launch-type FARGATE --platform-version LATEST --network-configuration "$net" \
      --service-registries "registryArn=$SVC_REG" --query service.status >/dev/null
  fi
  if [[ "$MODE" == up ]]; then aws ecs wait services-stable --cluster "$P" --services payproxy; fi
}

task() {
  if ! step "register the pay task: arm64, 1 vCPU, 2 GB, role $TASK_ROLE, out through payproxy.$NS:$PROXY_PORT only, 4-minute deadline, killed at 300 s"; then return 0; fi
  local td; td=$(python3 -c 'import json,sys
img,logs,region,exe,role,fam,url,sites,proxy,secret=sys.argv[1:]
env={"PLANQUE_PAY_URL":url,"AWS_REGION":region,"PLANQUE_BROWSER_PAY_SITES":sites,"PAY_STRIPE_SECRET":secret,"PAY_DEADLINE":"4m",
 "PAY_PROXY":proxy,"HTTPS_PROXY":"http://"+proxy,"NO_PROXY":"amazonaws.com"}
print(json.dumps({"family":fam,"requiresCompatibilities":["FARGATE"],"networkMode":"awsvpc","cpu":"1024","memory":"2048",
 "runtimePlatform":{"cpuArchitecture":"ARM64","operatingSystemFamily":"LINUX"},"executionRoleArn":exe,"taskRoleArn":role,
 "containerDefinitions":[{"name":"pay","image":img,"essential":True,"stopTimeout":5,
  "environment":[{"name":k,"value":v} for k,v in sorted(env.items())],
  "logConfiguration":{"logDriver":"awslogs","options":{"awslogs-group":logs,"awslogs-region":region,"awslogs-stream-prefix":"pay"}}}]}))' \
    "$TASK_IMAGE" "$LOGS" "$REGION" \
    "$(aws iam get-role --role-name "$EXEC_ROLE" --query Role.Arn)" "$(aws iam get-role --role-name "$TASK_ROLE" --query Role.Arn)" \
    "$P" "https://$PAY_HOST" "$SITES" "payproxy.$NS:$PROXY_PORT" "$SECRET")
  TASK_DEF=$(aws ecs register-task-definition --cli-input-json "$td" --query taskDefinition.taskDefinitionArn)
  live "$TASK_IMAGE"
}

# --- planque -------------------------------------------------------------

planque() {
  if ! step "planque gets PLANQUE_PAY_CLUSTER, _TASK_DEF, _SUBNETS, _SECURITY_GROUP, _ROLE and _PROXY_ROLE (other settings kept)"; then return 0; fi
  local env; env=$(command aws --region "$REGION" lambda get-function-configuration --function-name "$FN" --output json \
    | python3 -c 'import json,sys
v=(json.load(sys.stdin).get("Environment") or {}).get("Variables",{})
keys=["PLANQUE_PAY_CLUSTER","PLANQUE_PAY_TASK_DEF","PLANQUE_PAY_SUBNETS","PLANQUE_PAY_SECURITY_GROUP","PLANQUE_PAY_ROLE","PLANQUE_PAY_PROXY_ROLE"]
v.update(dict(zip(keys,sys.argv[1:])))
print(json.dumps({"Variables":v}))' "$P" "${TASK_DEF%:*}" "$PRIV" "$SG_T" \
      "$(aws iam get-role --role-name "$TASK_ROLE" --query Role.Arn)" "$(aws iam get-role --role-name "$PROXY_ROLE" --query Role.Arn)")
  aws lambda update-function-configuration --function-name "$FN" --environment "$env" --query FunctionName >/dev/null
  aws lambda wait function-updated-v2 --function-name "$FN"
}

# --- check ---------------------------------------------------------------

check() {
  VPC=$(tagged vpc "$P"); PRIV=$(tagged subnet "$P-tasks"); SG_T=$(tagged security-group "$P-task")
  [[ -n "$VPC" && -n "$PRIV" && -n "$SG_T" ]] || { say "no pay network to check: run up first"; exit 2; }
  local e id
  for e in "${ENDPOINTS[@]}"; do
    id=$(endpoint_id "$e")
    [[ -n "$id" ]] || { say "the pay network has no VPC endpoint $e: run up"; exit 1; }
    endpoint_bound "$id" "$e" || { say "the VPC endpoint $e isn't bound to this account: run up"; exit 1; }
  done
  say "the four VPC endpoints admit this account only"
  say "running the pay task once with PAY_CHECK=network"
  local arn; arn=$(aws ecs run-task --cluster "$P" --task-definition "$P" --launch-type FARGATE --count 1 --started-by check \
    --network-configuration "awsvpcConfiguration={subnets=[$PRIV],securityGroups=[$SG_T],assignPublicIp=DISABLED}" \
    --overrides '{"containerOverrides":[{"name":"pay","environment":[{"name":"PAY_CHECK","value":"network"}]}]}' --query 'tasks[0].taskArn')
  aws ecs wait tasks-stopped --cluster "$P" --tasks "$arn"
  local code; code=$(aws ecs describe-tasks --cluster "$P" --tasks "$arn" --query 'tasks[0].containers[0].exitCode')
  if [[ "$code" == 0 ]]; then say "the pay network holds"; else say "the pay network doesn't hold (exit $code): see $LOGS, stream prefix pay"; exit 1; fi
}

cost() {
  python3 - "${#ENDPOINTS[@]}" <<'EOF' >&2
import sys
h = 730
n = int(sys.argv[1])
# eu-west-1 on-demand list prices; check them before quoting.
endpoints = n * 0.011 * h                          # interface endpoints, one zone
proxy = (0.25 * 0.03238 + 0.5 * 0.00356) * h       # Fargate ARM, always on
ip = 0.005 * h                                     # the proxy's public IPv4
dns = 0.50 + 1.00 + 0.10                           # hosted zone, Cloud Map, DNS Firewall queries
ecr = 0.10 * 1.5                                   # about 1.5 GB of images
pay = (1 * 0.03238 + 2 * 0.00356) * 5 / 60         # one payment's task, at most 5 minutes
print("\nmonthly, before traffic (USD, eu-west-1, on-demand):")
for k, v in ((f"VPC endpoints x{n}", endpoints), ("pay proxy, always on", proxy), ("its public IPv4", ip),
             ("DNS: zone, Cloud Map, firewall", dns), ("image storage", ecr)):
    print(f"  {k:<32} {v:7.2f}")
print(f"  {'total':<32} {endpoints + proxy + ip + dns + ecr:7.2f}")
print(f"plus per payment at most {pay:.4f}; per GB, endpoint processing 0.01, logs 0.57 ingested")
EOF
}

# --- run -----------------------------------------------------------------

if [[ "$MODE" == check ]]; then check; exit 0; fi
say "planque-pay in $REGION ($MODE)"
network
payurl
firewall
roles
secret
image "$P-task" deploy/pay/Dockerfile.task task
image "$P-proxy" deploy/pay/Dockerfile.proxy proxy
cluster
proxy
task
planque
cost
if [[ "$MODE" == up ]]; then say "done: run '$0 check' (PAY_APPLY=1) to see the network hold"; fi
