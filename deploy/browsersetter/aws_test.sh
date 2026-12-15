#!/usr/bin/env bash
# deploy/browsersetter/aws.sh against a stub aws: plan changes nothing, up needs its go and its settings, and the
# read-back refuses a role with any ECS action beyond the setter's grants.
set -uo pipefail
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
T=$(mktemp -d); trap 'rm -rf "$T"' EXIT
mkdir -p "$T/bin"
cat >"$T/bin/aws" <<'STUB'
#!/usr/bin/env bash
echo "$*" >>"$STUB_LOG"
args=" $* "
case "$args" in
  *" sts get-caller-identity "*) echo 111122223333 ;;
  *"PLANQUE_BROWSER_WARM"*) echo "${STUB_WARM:-on}" ;;
  *" ecs describe-services "*"services[0].status"*) echo ACTIVE ;;
  *" ecs describe-services "*"taskDefinition"*) echo td-1 ;;
  *" ecs describe-task-definition "*) echo "${STUB_TASK_ROLE:-None}" ;;
  *" ecs describe-clusters "*) echo disabled ;;
  *" iam get-role "*"planque-lambda"*) echo planque-lambda ;;
  *" iam get-role "*) exit 254 ;;
  *" iam list-role-policies "*) echo planque-lambda ;;
  *" iam get-role-policy "*) echo "$STUB_PLANQUE_POLICY" ;;
  *" iam list-attached-role-policies "*) echo "" ;;
  *" lambda get-function "*) exit 254 ;;
  *) echo "" ;;
esac
STUB
chmod +x "$T/bin/aws"
export STUB_PLANQUE_POLICY='{"Statement":[{"Effect":"Allow","Action":"dynamodb:GetItem","Resource":"*"}]}'
fail=0
run() { STUB_LOG="$T/log" PATH="$T/bin:$PATH" bash "$ROOT/deploy/browsersetter/aws.sh" "$@" >"$T/out" 2>&1; }
writes() { grep -E ' (create|put|update|add|attach|delete|remove)-' "$T/log" || true; }
check() { if [[ "$1" != "$2" ]]; then echo "FAIL: $3 (exit $1, want $2)"; sed 's/^/    /' "$T/out"; fail=1; else echo "ok: $3"; fi; }

: >"$T/log"; run plan; check "$?" 0 "plan passes the read-back"
[[ -z "$(writes)" ]] && echo "ok: plan writes nothing" || { echo "FAIL: plan wrote: $(writes)"; fail=1; }

: >"$T/log"; BROWSER_ALERT_TOPIC=arn:aws:sns:eu-west-1:1:t BROWSER_BUDGET_USD=50 run up; check "$?" 2 "up without BROWSER_SETTER_APPLY is refused, with every other setting given"
[[ -z "$(writes)" ]] || { echo "FAIL: a refused up wrote: $(writes)"; fail=1; }
: >"$T/log"; BROWSER_SETTER_APPLY=1 run up; check "$?" 2 "up without the alert topic is refused"
: >"$T/log"; BROWSER_SETTER_APPLY=1 BROWSER_ALERT_TOPIC=arn:aws:sns:eu-west-1:1:t run up; check "$?" 2 "up without the budget is refused"

: >"$T/log"; STUB_PLANQUE_POLICY='{"Statement":[{"Effect":"Allow","Action":"ecs:UpdateService","Resource":"*"}]}' run plan
check "$?" 1 "planque's role with an ECS action fails the read-back"
: >"$T/log"; STUB_TASK_ROLE=arn:aws:iam::1:role/worker run plan; check "$?" 1 "a worker task role fails the read-back"
: >"$T/log"; STUB_WARM=off run plan; check "$?" 2 "the warm browser off is refused"
: >"$T/log"; BROWSER_MAX_TASKS=11 run plan; check "$?" 2 "a maximum past 10 is refused"
: >"$T/log"; BROWSER_MIN_TASKS=3 BROWSER_MAX_TASKS=2 run plan; check "$?" 2 "a minimum above the maximum is refused"
exit "$fail"
