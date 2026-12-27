#!/usr/bin/env bash
# plan_aws_test.sh: deploy/aws.sh plan sends no call that writes, says what each would move by name and never by value,
# and stops where a part isn't there. aws.sh's own aws, plan and unset are taken from it as they are, with a fake aws.
set -euo pipefail

here=$(cd "$(dirname "$0")" && pwd)
bin=$(mktemp -d)
trap 'rm -rf "$bin"' EXIT
cat >"$bin/aws" <<'SH'
#!/usr/bin/env bash
echo "$*" >>"$FAKE_LOG"
case "$*" in
  *get-function-configuration*) echo '{"KEPT":"sv-kept","GOES":"sv-goes","CHANGES":"sv-old"}' ;;
  *get-role-policy*) echo '{"PolicyDocument":{"Statement":[{"Sid":"Table","Action":"dynamodb:GetItem","Resource":"sv-table"}]}}' ;;
  *get-alias*) echo 424 ;;
  *get-role*) exit 254 ;;
esac
SH
chmod +x "$bin/aws"

door=$(sed -n '/^unset PLAN/,/^aws() /p' "$here/aws.sh")
plan=$(sed -n '/^plan() {$/,/^}$/p' "$here/aws.sh")
[[ -n $door && -n $plan ]] || { echo "aws.sh has no plan, or no door for its calls" >&2; exit 1; }

# run WORD UP: aws.sh's WORD (plan or up) with UP as up's own steps. What it says is in $bin/out, its calls in $bin/log.
run() {
  : >"$bin/log"
  PATH="$bin:$PATH" FAKE_LOG="$bin/log" PLAN="${LEFT:-}" bash -c "set -euo pipefail; REGION=r; ROOT='$here/..'; $door"$'\n'"up() {
$2
}"$'\n'"$plan"$'\n'"$1" >"$bin/out" 2>&1
}
fail=0
bad() { echo "FAIL: $1" >&2; sed 's/^/  /' "$bin/out" >&2; fail=1; }
says() { grep -qF -- "$1" "$bin/out" || bad "$2: it doesn't say \"$1\""; }
wrote() { grep -qvE ' (get|describe|list|head|wait)-?' "$bin/log"; }

env='aws lambda update-function-configuration --function-name planque --environment "{\"Variables\":{\"KEPT\":\"sv-kept\",\"CHANGES\":\"sv-new\",\"COMES\":\"sv-comes\"}}" --query FunctionName >/dev/null'
run plan "$env" || bad "a plan of settings"
wrote && bad "a plan sent a call that writes"
for w in "settings: 3 now, 3 then" "comes: COMES" "goes: GOES" "changes: CHANGES"; do says "$w" "settings"; done
grep -q 'KEPT' "$bin/out" && bad "a setting that stays is named as one that moves"
grep -q 'sv-' "$bin/out" && bad "a value is in the plan"

pol() { echo "aws iam put-role-policy --role-name r --policy-name p --policy-document '{\"Statement\":[{\"Sid\":\"Table\",\"Action\":\"$1\",\"Resource\":\"sv-table\"}]}'"; }
run plan "$(pol dynamodb:GetItem)" || bad "a plan of a policy"; says "policy p, as it is" "the same policy"
run plan "$(pol dynamodb:DeleteItem)" || bad "a plan of a policy"; says "comes: Table (dynamodb:DeleteItem)" "a wider policy"; says "goes: Table (dynamodb:GetItem)" "a wider policy"
wrote && bad "a policy was put"

run plan 'aws lambda update-alias --function-name planque --name live --function-version sv-9 >/dev/null; aws secretsmanager get-secret-value --secret-id sv-id >/dev/null' || bad "other calls"
says "lambda update-alias: function-name, function-version, name" "another call"; says "secretsmanager get-secret-value: secret-id" "a secret's read"
[[ -s "$bin/log" ]] && bad "a call that isn't a plain read was sent"
for c in "secretsmanager batch-get-secret-value" "ssm get-parameter" "ssm get-parameters" "ssm get-parameters-by-path" "sts get-session-token" "sts get-federation-token" \
  "ecr get-login-password" "ecr get-authorization-token" "sso get-role-credentials"; do
  run plan "aws $c >/dev/null" || bad "$c"; says "$c" "a read that answers a secret"; [[ -s "$bin/log" ]] && bad "$c was sent"
done
grep -q 'sv-' "$bin/out" && bad "a value is in the plan"

run plan 'v=$(aws lambda get-alias --query FunctionVersion); aws lambda tag-resource --"v$v" x' || bad "a read"; says "lambda tag-resource: v424" "a read's own answer"

if run plan 'aws iam get-role --role-name none >/dev/null; aws iam create-role --role-name none'; then bad "a part that isn't there, and the plan went on"; fi
says "the plan stops here" "a part that isn't there"; grep -q 'create-role' "$bin/out" && bad "it went on past what isn't there"

LEFT="$bin/left" run up 'aws lambda update-alias --name live' || bad "up"
grep -q 'update-alias' "$bin/log" || bad "a PLAN left in the shell kept up from its work"
exit $fail
