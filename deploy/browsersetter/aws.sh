#!/usr/bin/env bash
# The hosted browser's pool setter on AWS (docs/browser-scale-out.md, sections 2 and 8): the one function that sets
# how many worker tasks run, and protects a task holding a session from scale-in. planque may only invoke it.
# Idempotent. Never prints account ids, ARNs or a key.
#
#   deploy/browsersetter/aws.sh       plan: what exists, what would be made or changed, and the read-back of the
#                                     roles; reads only, changes nothing
#   deploy/browsersetter/aws.sh up    make or update it all (needs BROWSER_SETTER_APPLY=1, once the owner has said
#                                     go: it is new AWS resources and a new monthly cost)
#
# What it makes:
#   - the setter function (cmd/browsersetter, arm64, 128 MB, 10 s, at most 2 at once), invoked directly only: no
#     function URL; its settings BROWSER_CLUSTER, BROWSER_SERVICE, BROWSER_MIN_TASKS, BROWSER_MAX_TASKS and
#     PLANQUE_TABLE, set here and never by planque;
#   - its role: ecs:UpdateService on the worker's one service; ecs:UpdateTaskProtection and ecs:DescribeTasks on
#     the worker cluster's tasks; ecs:ListTasks in that cluster only; dynamodb:GetItem on planque's table, the
#     pool's key (BROWSERPOOL) only; its own log group. Nothing else;
#   - planque's grant: lambda:InvokeFunction on the setter, and nothing on ECS;
#   - the backstop outside both: Container Insights on the worker cluster, an alarm on the service's running task
#     count above the maximum (to BROWSER_ALERT_TOPIC), and a rule that may only invoke the setter with the
#     minimum when it fires; a monthly budget alert on ECS at BROWSER_BUDGET_USD, to the same topic.
#   - the read-back (cmd/browsersetter check-roles): the setter's, planque's and the worker's role policies, refused
#     on any ECS action beyond these. It runs in plan and after up.
#
# It doesn't set PLANQUE_BROWSER_SETTER: that's planque's configuration (deploy/aws.sh up), once it's approved, after
# this is up and read back. Until then planque asks nothing and the worker keeps its deployed count.
#
# Environment: AWS_REGION (default eu-west-1), PLANQUE_NAME (default planque), PLANQUE_TABLE (default the name),
# BROWSER_MIN_TASKS (default 1), BROWSER_MAX_TASKS (default 10, at most MAX_MOST), BROWSER_ALERT_TOPIC (an SNS
# topic's ARN, for up), BROWSER_BUDGET_USD (the month's approved cost, for up).
set -euo pipefail

REGION=${AWS_REGION:-eu-west-1}
NAME=${PLANQUE_NAME:-planque}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
W=$NAME-browser
SERVICE=worker
FN=$NAME
LAMBDA_ROLE=$NAME-lambda
SETTER=$NAME-browser-setter
ROLE=$SETTER
TABLE=${PLANQUE_TABLE:-$NAME}
MIN=${BROWSER_MIN_TASKS:-1}
MAX=${BROWSER_MAX_TASKS:-10}
# Each raise of the maximum is the owner's, with its monthly cost (section 6): raising past this is an edit here,
# reviewed, never a setting.
MAX_MOST=10
MODE=${1:-plan}
aws() ( command aws --region "$REGION" --output text "$@" )

say() { echo "$*" >&2; }
step() { if [[ "$MODE" == plan ]]; then say "  would: $1"; return 1; fi; say "  $1"; }
have() { say "  exists: $1"; }

case "$MODE" in
  plan) ;;
  up)
    [[ "${BROWSER_SETTER_APPLY:-}" == 1 ]] || { say "up changes AWS: set BROWSER_SETTER_APPLY=1 once the owner has said go"; exit 2; }
    [[ "${BROWSER_ALERT_TOPIC:-}" == arn:aws:sns:* ]] || { say "up needs BROWSER_ALERT_TOPIC, the SNS topic the alarm and the budget alert go to"; exit 2; }
    [[ "${BROWSER_BUDGET_USD:-}" =~ ^[1-9][0-9]*$ ]] || { say "up needs BROWSER_BUDGET_USD, the month's approved cost in whole dollars"; exit 2; } ;;
  *) say "usage: $0 [plan|up]"; exit 2 ;;
esac
[[ "$MIN" =~ ^[0-9]+$ && "$MAX" =~ ^[0-9]+$ && "$MIN" -le "$MAX" && "$MAX" -ge 1 && "$MAX" -le "$MAX_MOST" ]] \
  || { say "BROWSER_MIN_TASKS and BROWSER_MAX_TASKS are $MIN and $MAX: 0 <= min <= max, 1 <= max <= $MAX_MOST"; exit 2; }

# More than one task keeps a site's spacing only through planque's warm browser (as deploy/browserworker checks).
WARM=$(aws lambda get-function-configuration --function-name "$FN" --query 'Environment.Variables.PLANQUE_BROWSER_WARM' 2>/dev/null || true)
[[ "$WARM" == on ]] || { say "the setter needs planque's warm browser on (PLANQUE_BROWSER_WARM=on, read: ${WARM:-none})"; exit 2; }
[[ "$(aws ecs describe-services --cluster "$W" --services "$SERVICE" --query 'services[0].status' 2>/dev/null || true)" == ACTIVE ]] \
  || { say "the worker's service isn't up: deploy/browserworker/aws.sh up first"; exit 2; }

ACCOUNT=$(aws sts get-caller-identity --query Account)
CLUSTER_ARN=arn:aws:ecs:$REGION:$ACCOUNT:cluster/$W
SERVICE_ARN=arn:aws:ecs:$REGION:$ACCOUNT:service/$W/$SERVICE
TASKS_ARN=arn:aws:ecs:$REGION:$ACCOUNT:task/$W/*
TABLE_ARN=arn:aws:dynamodb:$REGION:$ACCOUNT:table/$TABLE
SETTER_ARN=arn:aws:lambda:$REGION:$ACCOUNT:function:$SETTER
LOG_ARN=arn:aws:logs:$REGION:$ACCOUNT:log-group:/aws/lambda/$SETTER:*
ALARM=$SETTER-ceiling
WORK=$(mktemp -d); trap 'rm -rf "$WORK"' EXIT

role() {
  if aws iam get-role --role-name "$ROLE" --query Role.RoleName >/dev/null 2>&1; then have "role $ROLE"
  elif step "create role $ROLE, assumed by Lambda in this account only"; then
    aws iam create-role --role-name "$ROLE" --query Role.RoleName --assume-role-policy-document \
      "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Principal\":{\"Service\":\"lambda.amazonaws.com\"},\"Action\":\"sts:AssumeRole\",\"Condition\":{\"StringEquals\":{\"aws:SourceAccount\":\"$ACCOUNT\"}}}]}" >/dev/null
    sleep 10 # a new role takes a moment before Lambda may assume it
  fi
  if step "set $ROLE's own policy: the worker service's count, its tasks' protection and list, the pool's key, its logs"; then
    aws iam put-role-policy --role-name "$ROLE" --policy-name "$ROLE" --policy-document "{\"Version\":\"2012-10-17\",\"Statement\":[
{\"Effect\":\"Allow\",\"Action\":\"ecs:UpdateService\",\"Resource\":\"$SERVICE_ARN\"},
{\"Effect\":\"Allow\",\"Action\":[\"ecs:UpdateTaskProtection\",\"ecs:DescribeTasks\"],\"Resource\":\"$TASKS_ARN\"},
{\"Effect\":\"Allow\",\"Action\":\"ecs:ListTasks\",\"Resource\":\"*\",\"Condition\":{\"ArnEquals\":{\"ecs:cluster\":\"$CLUSTER_ARN\"}}},
{\"Effect\":\"Allow\",\"Action\":\"dynamodb:GetItem\",\"Resource\":\"$TABLE_ARN\",\"Condition\":{\"ForAllValues:StringEquals\":{\"dynamodb:LeadingKeys\":[\"BROWSERPOOL\"]}}},
{\"Effect\":\"Allow\",\"Action\":[\"logs:CreateLogGroup\",\"logs:CreateLogStream\",\"logs:PutLogEvents\"],\"Resource\":\"$LOG_ARN\"}]}"
  fi
}

function_() {
  local env="Variables={BROWSER_CLUSTER=$W,BROWSER_SERVICE=$SERVICE,BROWSER_MIN_TASKS=$MIN,BROWSER_MAX_TASKS=$MAX,PLANQUE_TABLE=$TABLE}"
  if [[ "$MODE" == up ]]; then
    (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o "$WORK/bootstrap" ./cmd/browsersetter)
    (cd "$WORK" && zip -q setter.zip bootstrap)
  fi
  if aws lambda get-function --function-name "$SETTER" --query Configuration.FunctionName >/dev/null 2>&1; then
    have "function $SETTER"
    if step "update $SETTER's code from this commit, and its bounds ($MIN to $MAX tasks)"; then
      aws lambda update-function-code --function-name "$SETTER" --zip-file "fileb://$WORK/setter.zip" --query FunctionName >/dev/null
      aws lambda wait function-updated-v2 --function-name "$SETTER"
      aws lambda update-function-configuration --function-name "$SETTER" --environment "$env" --query FunctionName >/dev/null
      aws lambda wait function-updated-v2 --function-name "$SETTER"
    fi
  elif step "create function $SETTER: arm64, 128 MB, 10 s, invoked directly only, $MIN to $MAX tasks"; then
    aws lambda create-function --function-name "$SETTER" --runtime provided.al2023 --architectures arm64 --handler bootstrap \
      --memory-size 128 --timeout 10 --role "arn:aws:iam::$ACCOUNT:role/$ROLE" --zip-file "fileb://$WORK/setter.zip" \
      --environment "$env" --query FunctionName >/dev/null
    aws lambda wait function-active-v2 --function-name "$SETTER"
  fi
  if step "let $SETTER run at most 2 at once"; then
    aws lambda put-function-concurrency --function-name "$SETTER" --reserved-concurrent-executions 2 >/dev/null
  fi
}

grant() {
  if step "let planque invoke $SETTER, and nothing on ECS"; then
    aws iam put-role-policy --role-name "$LAMBDA_ROLE" --policy-name "$SETTER-invoke" --policy-document \
      "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunction\",\"Resource\":\"$SETTER_ARN\"}]}"
  fi
}

backstop() {
  local insights; insights=$(aws ecs describe-clusters --clusters "$W" --include SETTINGS --query 'clusters[0].settings[?name==`containerInsights`].value | [0]' 2>/dev/null || true)
  if [[ "$insights" == enabled ]]; then have "Container Insights on the worker cluster"
  elif step "turn Container Insights on for the worker cluster (its running task count, for the alarm)"; then
    aws ecs update-cluster-settings --cluster "$W" --settings name=containerInsights,value=enabled --query cluster.status >/dev/null
  fi
  if step "alarm $ALARM: the worker service's running tasks above $MAX for 2 minutes, to the alert topic"; then
    aws cloudwatch put-metric-alarm --alarm-name "$ALARM" --namespace ECS/ContainerInsights --metric-name RunningTaskCount \
      --dimensions "Name=ClusterName,Value=$W" "Name=ServiceName,Value=$SERVICE" --statistic Maximum --period 60 \
      --evaluation-periods 2 --threshold "$MAX" --comparison-operator GreaterThanThreshold --treat-missing-data notBreaching \
      --alarm-actions "$BROWSER_ALERT_TOPIC"
  fi
  local alarm_arn=arn:aws:cloudwatch:$REGION:$ACCOUNT:alarm:$ALARM
  if step "rule $ALARM: when the alarm fires, invoke $SETTER with the minimum ($MIN), and nothing else"; then
    aws events put-rule --name "$ALARM" --event-pattern \
      "{\"source\":[\"aws.cloudwatch\"],\"detail-type\":[\"CloudWatch Alarm State Change\"],\"resources\":[\"$alarm_arn\"],\"detail\":{\"state\":{\"value\":[\"ALARM\"]}}}" \
      --query RuleArn >/dev/null
    aws events put-targets --rule "$ALARM" --targets "Id=setter,Arn=$SETTER_ARN,Input='{\"count\":$MIN}'" >/dev/null
    aws lambda remove-permission --function-name "$SETTER" --statement-id ceiling >/dev/null 2>&1 || true
    aws lambda add-permission --function-name "$SETTER" --statement-id ceiling --action lambda:InvokeFunction \
      --principal events.amazonaws.com --source-arn "arn:aws:events:$REGION:$ACCOUNT:rule/$ALARM" --source-account "$ACCOUNT" >/dev/null
  fi
  if step "budget $SETTER: ECS's cost this month past \$${BROWSER_BUDGET_USD:-?}, to the alert topic"; then
    local had; had=$(aws budgets describe-budget --account-id "$ACCOUNT" --budget-name "$SETTER" --query 'Budget.BudgetLimit.Amount' 2>/dev/null || true)
    if [[ -n "$had" && "$had" != None && "${had%.*}" != "$BROWSER_BUDGET_USD" ]]; then
      # A new approved amount replaces the old one, never kept silently.
      aws budgets update-budget --account-id "$ACCOUNT" --new-budget \
        "{\"BudgetName\":\"$SETTER\",\"BudgetLimit\":{\"Amount\":\"$BROWSER_BUDGET_USD\",\"Unit\":\"USD\"},\"TimeUnit\":\"MONTHLY\",\"BudgetType\":\"COST\",\"CostFilters\":{\"Service\":[\"Amazon Elastic Container Service\"]}}"
    fi
    if [[ -z "$had" || "$had" == None ]]; then
      aws budgets create-budget --account-id "$ACCOUNT" --budget \
        "{\"BudgetName\":\"$SETTER\",\"BudgetLimit\":{\"Amount\":\"$BROWSER_BUDGET_USD\",\"Unit\":\"USD\"},\"TimeUnit\":\"MONTHLY\",\"BudgetType\":\"COST\",\"CostFilters\":{\"Service\":[\"Amazon Elastic Container Service\"]}}" \
        --notifications-with-subscribers \
        "[{\"Notification\":{\"NotificationType\":\"ACTUAL\",\"ComparisonOperator\":\"GREATER_THAN\",\"Threshold\":100,\"ThresholdType\":\"PERCENTAGE\"},\"Subscribers\":[{\"SubscriptionType\":\"SNS\",\"Address\":\"$BROWSER_ALERT_TOPIC\"}]}]"
    fi
  fi
}

# readback checks the three roles: the setter's (once it exists), planque's and the worker's task role (it has none
# today). Any ECS action beyond the setter's grants refuses the deploy.
readback() {
  local args=("$REGION" "$ACCOUNT" "$W" "$SERVICE" "$TABLE" "$SETTER" "$NAME-pay") n=0 r p
  for r in "$ROLE" "$LAMBDA_ROLE"; do
    local tag=setter; [[ "$r" == "$LAMBDA_ROLE" ]] && tag=planque
    aws iam get-role --role-name "$r" --query Role.RoleName >/dev/null 2>&1 || continue
    for p in $(aws iam list-role-policies --role-name "$r" --query 'PolicyNames[]'); do
      n=$((n+1)); command aws iam get-role-policy --role-name "$r" --policy-name "$p" --query PolicyDocument --output json >"$WORK/p$n.json"
      args+=("$tag=$WORK/p$n.json")
    done
    for p in $(aws iam list-attached-role-policies --role-name "$r" --query 'AttachedPolicies[].PolicyArn'); do
      local v; v=$(aws iam get-policy --policy-arn "$p" --query Policy.DefaultVersionId)
      n=$((n+1)); command aws iam get-policy-version --policy-arn "$p" --version-id "$v" --query PolicyVersion.Document --output json >"$WORK/p$n.json"
      args+=("$tag=$WORK/p$n.json")
    done
  done
  local td task_role
  td=$(aws ecs describe-services --cluster "$W" --services "$SERVICE" --query 'services[0].taskDefinition')
  task_role=$(aws ecs describe-task-definition --task-definition "$td" --query 'taskDefinition.taskRoleArn')
  if [[ -n "$task_role" && "$task_role" != None ]]; then
    say "the worker's task has a role: it must have none (deploy/browserworker gives it none)"; exit 1
  fi
  if ! aws iam get-role --role-name "$ROLE" --query Role.RoleName >/dev/null 2>&1; then
    say "  read back: the setter's role isn't there yet; planque's role checked below"
    args+=("setter=$WORK/none.json")
    echo '{"Statement":[]}' >"$WORK/none.json"
  fi
  (cd "$ROOT" && go run ./cmd/browsersetter check-roles "${args[@]}") >&2
}

say "The pool setter ($SETTER), $MIN to $MAX worker tasks, in $REGION:"
role
function_
grant
backstop
readback
if [[ "$MODE" == up ]]; then
  say "Up. planque asks it once PLANQUE_BROWSER_SETTER=$SETTER is set (deploy/aws.sh up), once it's approved, after this read-back."
fi
