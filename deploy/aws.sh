#!/usr/bin/env bash
# planque on AWS: one Lambda behind a function URL, one DynamoDB table,
# one KMS key. Idempotent. Never prints account ids or ARNs. The table keeps
# point-in-time recovery on. The key is rotated yearly, and its policy lets
# only planque's role seal and open with it (keypolicy).
#
#   deploy/aws.sh up      create or update; prints the function URL
#   deploy/aws.sh plan    what up would move, with the same variables, and
#                         nothing is changed: the settings and the policies
#                         held against what stands, by name and never a
#                         value, and each other call by its arguments' names.
#                         It reads a planque that's up: at a part that isn't
#                         made yet it stops there and says so
#   deploy/aws.sh health-alarm  set the four alarms, an app began to fail or
#                         works again, the list of connections comes late,
#                         a sign-in its person ended isn't given back,
#                         and an app is new on the provider's list,
#                         to PLANQUE_ALERT_TOPIC (an SNS topic's
#                         ARN), and nothing else; up sets them too when
#                         that's given
#   deploy/aws.sh hand-key  make the hand-note key (once); prints its public half
#   deploy/aws.sh down    remove everything (the KMS key is scheduled
#                         for deletion after 7 days, AWS's minimum)
#   deploy/aws.sh rollback [version] [--with-config] [--with-links]
#                         with PLANQUE_ALIAS: point the live alias back at
#                         version (by default the newest published one
#                         older than the one live), in a second, and read
#                         /healthz's commit back. A version keeps its
#                         settings as well as its code: when the two
#                         versions' settings differ, it names them (never a
#                         value) and refuses, unless --with-config.
#                         When version takes fewer ways in out of an app's
#                         answers, it names them and refuses, unless
#                         --with-links
#
# CODE=keep (with PLANQUE_ALIAS): up sets the settings and moves the alias
# without uploading code, for a settings change after CI's deploy put the
# code live. It refuses unless the function's current code is exactly the
# live alias's (the same CodeSha256): then the version it publishes runs the
# code CI tested, with the new settings, and nothing large leaves this machine.
#
# PLANQUE_ALIAS (e.g. live) puts planque behind a Lambda alias: up publishes
# each version and points the alias at it, and the function URL, its
# permissions, the relay's WebSocket API and the hourly sweep all call the
# alias, never the unpublished code. A rollback is then the alias moved back,
# not a redeploy. Unset, everything calls the function as before. Moving an
# existing planque onto it gives the function URL a new address (the alias's):
# the CDN in front of it is pointed there by hand, then PLANQUE_ALIAS stays set
# for every later run (docs/maintaining.md, "Rollback in a second").
#
# Environment: AWS_REGION (default eu-west-1), PLANQUE_NAME (default
# planque), and for the function: PLANQUE_APP_RETURN (required: the owner's
# app, which confirms each sign-in), KIFF_API, KIFF_GATEWAY, KIFF_ISSUER.
#
# PLANQUE_PUBLIC_URL is planque's public name when it has one in front of
# the function URL (e.g. https://planque.kiff.dev through CloudFront); the
# signatures, the relay audience and the vendor redirect all use it.
# PLANQUE_COMPOSIO_SECRET optionally enables managed connections. It names an
# existing Secrets Manager secret; deployment resolves its exact ARN for the
# runtime policy and never reads or prints its value. PLANQUE_DOOR_SECRET
# similarly names the {secret} handoff credential; PLANQUE_DOOR_URL is the
# fixed HTTPS event receiver, and PLANQUE_EVENT_URL the fixed HTTPS receiver
# of app events, signed with the same handoff credential. Each configured
# secret gets its own exact resource. PLANQUE_KIFF_EVENT_URL is KIFF's fixed
# HTTPS receiver of the refund events a profile's case block names, and
# PLANQUE_KIFF_EVENT_SECRET names the Secrets Manager secret they're signed
# with: both or neither, and the function may read that one secret only.
# Without them, no event goes to KIFF.
# PLANQUE_FILE_HOST is the one host the connection service keeps the files its
# tools answer on, its name alone; kept from the function when not given.
# Without it no file is opened, and the log says which host one named.
# PLANQUE_EVAL_CONNECTOR_URL (the fake vendor's https origin) and
# PLANQUE_EVAL_CONNECTOR_TENANTS (tenants:<id>[,<id>], the test accounts
# only) turn on the slow-tools Eval's fake managed connector for those
# tenants alone: both or neither. Its key is the one secret's
# eval_connector_key, or PLANQUE_EVAL_CONNECTOR_SECRET's {key}; that secret,
# too, gets its own exact resource. They're kept from the function on a
# rerun, as PLANQUE_MANAGED_TEST_TENANTS is.
# PLANQUE_PICTURES_URL is tafs cloud's fixed HTTPS read of an account's
# picture yes, and PLANQUE_PICTURES_KEY names the Secrets Manager secret
# holding {key}, the read-only key for that one route (or PLANQUE_SECRET's
# pictures_key): both or neither, and the function may read that one secret
# only. Without them no account has the yes, so no picture is taken.
# PLANQUE_GPC_URL is tafs cloud's fixed HTTPS read of whether an account's
# hosted browser sends Global Privacy Control, read with the picture read's
# key (PLANQUE_PICTURES_KEY or PLANQUE_SECRET's pictures_key), so it needs
# one of them. Without it, no hosted session sends the signal.
# PLANQUE_SECRET names planque's one secret, a JSON of composio_api_key,
# door_secret, kiff_event_secret, proof_state_token and apps ({id: {client_id,
# client_secret}}),
# read first; a value it lacks is still read from its own secret above, so
# those go only once it's proven live. It gets its own exact resource too, is
# kept on a rerun like the rest (kept_settings, resolved once for the checks,
# the grants and the function), and stands in for PLANQUE_KIFF_EVENT_SECRET
# beside PLANQUE_KIFF_EVENT_URL.
#
# deploy/server-apps.json, the reviewed list of which app a vendor's own
# server is, ships with the function and is read at start
# (PLANQUE_SERVER_APPS_FILE).
#
# deploy/apps.json, the reviewed definitions of the apps planque signs in to
# with KIFF's own OAuth client (PLANQUE_APPS_FILE), ships the same way. Each
# app's client is the Secrets Manager secret planque/apps/<its id>
# (PLANQUE_APP_SECRET_PREFIX), and the function may read secrets under that
# prefix alone: a new app needs its definition row and its secret, nothing
# here.
#
# deploy/catalog.json, the reviewed vendor catalog (connections an agent asks
# for by entry, such as Pipedrive by key), ships with it too and is read at start
# (PLANQUE_CATALOG_FILE). Each key entry pins its description's SHA-256; the
# descriptions it names live in deploy/specs.
#
# deploy/aws.sh hand-key makes planque's hand-note key, once, on the owner's
# word: an asymmetric KMS key (alias/$PLANQUE_NAME-hand-notes, ECC P-256,
# sign and verify only) apart from the Chrome step key, whose policy lets
# the account's administrators administer it but never sign, and planque's
# role alone sign with it and read its public half. It prints that public
# half, SPKI DER base64url, for kiff/agents' PLANQUE_HAND_KEYS: read back
# there before planque sends a note. Run after up (the role must exist).
# PLANQUE_HANDS_URL (tafs cloud's https URL for the notes) then turns the
# notes on: the role may sign with the hand key, and the function gets
# PLANQUE_HAND_KEY and PLANQUE_HANDS_URL. PLANQUE_HANDS_URL=off drops both
# settings and the role's statement, and keeps the key; unset, a rerun keeps
# what the function has.
#
# PLANQUE_CHROME_RELAY=on sets up the relay to the owner's own Chrome: an
# asymmetric KMS key that signs each step (alias/$PLANQUE_NAME-chrome-steps,
# ECC P-256, sign and verify only; planque's role may sign with it and read
# its public half, nothing else), and a WebSocket API ($PLANQUE_NAME-chrome,
# stage v1) whose $connect, $disconnect and $default routes invoke the
# function, which may post to and drop its connections only. The function
# gets PLANQUE_CHROME_STEP_KEY and PLANQUE_CHROME_WS_ENDPOINT, and up prints
# the wss:// address the extension connects to. PLANQUE_CHROME_RELAY=off
# drops both settings (the relay refuses every connect) and keeps the key and
# the API; unset, a rerun keeps what the function has: when its settings name
# the relay's WebSocket endpoint, the run is PLANQUE_CHROME_RELAY=on, so the
# role keeps the statements the relay needs (a rerun that left them out kept
# the settings and lost the right to post to the Chrome).
#
# Which accounts the owner's Chrome is offered to is its own setting:
# PLANQUE_CHROME_OFFER=on (every account), test (only the accounts in
# PLANQUE_CHROME_TENANTS, tenants:<id>[,<id>]) or off. Unset, it's offered to
# none, whatever deploy/chrome-builds.txt lists. A rerun keeps both as the
# function has them. The full scope under the Card's limits is its own
# switch, PLANQUE_CHROME_FULL=on (offered to the accounts the Chrome is
# offered to); unset or anything else, a full-scope grant's calls are
# refused. A rerun keeps it.
#
# Which accounts planque's hosted browser is offered to is the same:
# PLANQUE_BROWSER_OFFER=on, test (only PLANQUE_BROWSER_TENANTS) or off. Unset,
# it's offered to none, whatever PLANQUE_BROWSER_URL says. A rerun keeps both.
# Paying in it is PLANQUE_BROWSER_PAY=on, and only at the shops
# PLANQUE_BROWSER_PAY_SITES lists (test merchants); both are taken from the
# environment when given, else kept from the function.
# PLANQUE_WATCH=on lets the owner watch a hosted run's covered pictures
# (Coach 4b); taken from the environment when given, else kept.
# PLANQUE_ISSUING=test turns on Thune's single-use cards (test mode only),
# for the test cardholder PLANQUE_ISSUING_CARDHOLDER names; the key is
# issuing_test_key in PLANQUE_SECRET, else PLANQUE_ISSUING_SECRET's "key".
# All three are taken from the environment when given, else kept.
# planque-pay's settings (PLANQUE_PAY_CLUSTER, _TASK_DEF, _SUBNETS,
# _SECURITY_GROUP, _ROLE, _PROXY_ROLE) are set by deploy/pay/aws.sh and kept.
#
# FAKEKIFF=1 deploys the KIFF stand-in used by the live check instead,
# named $PLANQUE_NAME-fakekiff, configured from FAKEKIFF_ENV (JSON).
# FAKEVENDOR=1 deploys the fake vendor (an MCP server behind its own OAuth,
# which consents on its own) for the live check and kiff/agents' nightly
# test, named $PLANQUE_NAME-fakevendor; FAKEVENDOR_TOKEN guards /fake/calls.
# FAKEVENDOR_TOKEN, FAKEVENDOR_REDIRECTS and FAKEVENDOR_DESK_KEY, the desk's
# and billing's key, are kept from the function when not given; a first
# deploy needs the token.
# Its state is in its own table of that name, so any instance answers.
# FAKEVENDOR_REDIRECTS (default https://planque.kiff.dev/oauth/callback) is
# the only redirect a client may register: it consents on its own.
# FAKEVENDOR_CONNECT_KEY and FAKEVENDOR_CONNECT_CALLBACKS turn on its connect
# API (the Eval's managed connector): planque's key for it, and the https
# prefixes a sign-in may return to. Both are kept from the function when not
# given.
# FAKEVENDOR_MESSAGES=on has it list a tool that writes to a customer, and
# keeps what it was sent for 7 days: for the test stack alone. It's kept from
# the function too, until it's off.
# FAKESHOP=1 deploys the test shop (internal/fakes, Shop), named
# $PLANQUE_NAME-fakeshop: a test merchant on its own host, the one
# PLANQUE_BROWSER_PAY_SITES lists for Thune's proof. Its state is in memory,
# so it runs as one instance. It charges nothing unless
# FAKESHOP_STRIPE_SECRET names its own secret (field "key": a restricted
# Stripe test key, read on Issuing cards and test authorizations only) and
# FAKESHOP_STRIPE_ACCOUNTS the
# connected test accounts its cards are on, or "platform" for the
# platform's own Issuing; then "Place order" charges through Stripe's test
# helpers. The secret is
# given by name or ARN, never its value, and the shop's role may read that
# one secret alone. Both are kept from the function when neither is given;
# set both to "off" to turn the charge off.
set -euo pipefail

REGION=${AWS_REGION:-eu-west-1}
NAME=${PLANQUE_NAME:-planque}
ROOT=$(cd "$(dirname "$0")/.." && pwd)
# Every call goes by here. In a plan, one that only reads is sent and any other is written down (deploy/plan_aws.py).
unset PLAN # plan's own word, and never one left in the caller's shell: up would change nothing and say nothing
aws() ( if [[ -n "${PLAN:-}" ]]; then python3 "$ROOT/deploy/plan_aws.py" "$REGION" "$@"; else command aws --region "$REGION" --output text "$@"; fi )

ACCOUNT=$(aws sts get-caller-identity --query Account)
TABLE=$NAME
ALIAS=alias/$NAME
STEP_ALIAS=alias/$NAME-chrome-steps
HAND_ALIAS=alias/$NAME-hand-notes
HANDS=${PLANQUE_HANDS_URL:-}
[[ -z "$HANDS" || "$HANDS" == off || "$HANDS" =~ ^https://[^[:space:]]+$ ]] || { echo "PLANQUE_HANDS_URL is tafs cloud's https URL, or off" >&2; exit 2; }
WSAPI=$NAME-chrome
WS_STAGE=v1
RELAY=${PLANQUE_CHROME_RELAY:-}
[[ -z "$RELAY" || "$RELAY" == on || "$RELAY" == off ]] || { echo "PLANQUE_CHROME_RELAY is on or off" >&2; exit 2; }
LIVE=${PLANQUE_ALIAS:-}
[[ -z "$LIVE" || "$LIVE" =~ ^[A-Za-z][A-Za-z0-9_-]{0,63}$ ]] || { echo "PLANQUE_ALIAS is a Lambda alias name: letters, digits, - and _" >&2; exit 2; }
ROLE=$NAME-lambda
FN=$NAME
PKG=./cmd/planque
FAKE=""
if [[ "${FAKEKIFF:-}" == 1 ]]; then FAKE=kiff; fi
if [[ "${FAKEVENDOR:-}" == 1 ]]; then FAKE=vendor; fi
if [[ "${FAKESHOP:-}" == 1 ]]; then FAKE=shop; fi
# A fake is one test Lambda: it runs unpublished, whatever PLANQUE_ALIAS says.
if [[ -n "$FAKE" ]]; then LIVE=""; fi
if [[ "$FAKE" == vendor ]]; then
  FN=$NAME-fakevendor ROLE=$NAME-fakevendor-lambda PKG=./internal/fakes/cmd/fakevendor TABLE=$NAME-fakevendor
fi
if [[ "$FAKE" == kiff ]]; then
  FN=$NAME-fakekiff ROLE=$NAME-fakekiff-lambda PKG=./internal/fakes/cmd/fakekiff
fi
if [[ "$FAKE" == shop ]]; then
  FN=$NAME-fakeshop ROLE=$NAME-fakeshop-lambda PKG=./internal/fakes/cmd/fakeshop
fi

build() {
  local out; out=$(mktemp -d)
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags=-s -o "$out/bootstrap" "$PKG")
  if [[ -z "$FAKE" ]]; then
    # The reviewed list of which app a vendor's own server is, read at start.
    cp "$ROOT/deploy/server-apps.json" "$out/server-apps.json"
    # The reviewed vendor catalog, read at start too.
    cp "$ROOT/deploy/catalog.json" "$out/catalog.json"
    cp "$ROOT/deploy/chrome-builds.txt" "$out/chrome-builds.txt"
    # The reviewed apps planque signs in to with KIFF's own client.
    cp "$ROOT/deploy/apps.json" "$out/apps.json"
    # Where this code takes a way in out of an app's answer: a rollback compares it, nothing reads it at start.
    cp "$ROOT/internal/connector/testdata/links-left-out.tsv" "$out/links-left-out.tsv"
    (cd "$out" && zip -q function.zip bootstrap server-apps.json catalog.json apps.json chrome-builds.txt links-left-out.tsv)
  else
    (cd "$out" && zip -q function.zip bootstrap)
  fi
  echo "$out/function.zip"
}

role() {
  if ! aws iam get-role --role-name "$ROLE" --query Role.RoleName >/dev/null 2>&1; then
    aws iam create-role --role-name "$ROLE" --query Role.RoleName --assume-role-policy-document \
      '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}' >/dev/null
    sleep 10 # IAM is eventually consistent
  fi
  local logs="{\"Effect\":\"Allow\",\"Action\":[\"logs:CreateLogGroup\",\"logs:CreateLogStream\",\"logs:PutLogEvents\"],\"Resource\":\"arn:aws:logs:$REGION:$ACCOUNT:log-group:/aws/lambda/$FN:*\"}"
  local stmts="$logs"
  if [[ "$FAKE" == vendor ]]; then
    stmts="$logs,{\"Effect\":\"Allow\",\"Action\":[\"dynamodb:GetItem\",\"dynamodb:PutItem\",\"dynamodb:DeleteItem\",\"dynamodb:Query\"],\"Resource\":\"arn:aws:dynamodb:$REGION:$ACCOUNT:table/$TABLE\"}"
  fi
  if [[ "$FAKE" == shop ]] && [[ -n "${FAKESHOP_STRIPE_SECRET:-}" && -z "${FAKESHOP_STRIPE_ACCOUNTS:-}" || -z "${FAKESHOP_STRIPE_SECRET:-}" && -n "${FAKESHOP_STRIPE_ACCOUNTS:-}" ]]; then
    # Refused before anything changes: half of the shop's charge settings.
    echo "FAKESHOP_STRIPE_SECRET and FAKESHOP_STRIPE_ACCOUNTS go together: set both, or neither" >&2
    return 1
  fi
  if [[ "$FAKE" == shop && -n "${FAKESHOP_STRIPE_SECRET:-}" ]]; then
    # The shop's own test key: that one secret, read only, nothing else.
    local shop_secret
    shop_secret=$(aws secretsmanager describe-secret --secret-id "$FAKESHOP_STRIPE_SECRET" --query ARN)
    [[ "$shop_secret" == arn:aws:secretsmanager:"$REGION":"$ACCOUNT":secret:* ]] || { echo "FAKESHOP_STRIPE_SECRET could not be resolved" >&2; return 1; }
    stmts="$logs,{\"Effect\":\"Allow\",\"Action\":[\"secretsmanager:GetSecretValue\"],\"Resource\":\"$shop_secret\"}"
  fi
  if [[ -z "$FAKE" ]]; then
    local key; key=$(aws kms describe-key --key-id "$ALIAS" --query KeyMetadata.Arn)
    stmts="$logs,{\"Effect\":\"Allow\",\"Action\":[\"dynamodb:GetItem\",\"dynamodb:PutItem\",\"dynamodb:DeleteItem\",\"dynamodb:Query\",\"dynamodb:Scan\"],\"Resource\":\"arn:aws:dynamodb:$REGION:$ACCOUNT:table/$TABLE\"},{\"Effect\":\"Allow\",\"Action\":[\"kms:GenerateDataKey\",\"kms:Decrypt\"],\"Resource\":\"$key\"}"
    # The live index: read only (store.QueryLive), the table's own index alone.
    stmts="$stmts,{\"Effect\":\"Allow\",\"Action\":[\"dynamodb:Query\"],\"Resource\":\"arn:aws:dynamodb:$REGION:$ACCOUNT:table/$TABLE/index/live\"}"
    # KIFF's own OAuth clients, one secret per app, under planque/apps/ alone.
    stmts="$stmts,{\"Effect\":\"Allow\",\"Action\":[\"secretsmanager:GetSecretValue\"],\"Resource\":\"arn:aws:secretsmanager:$REGION:$ACCOUNT:secret:planque/apps/*\"}"
    # The Chrome relay: sign steps with its own key, and post to or drop the
    # WebSocket API's connections, nothing else on either.
    # Hand notes: sign with the hand key alone (hand-key made it, with its own policy).
    if [[ "${HAND:-}" == on ]]; then
      local hand_key; hand_key=$(aws kms describe-key --key-id "$HAND_ALIAS" --query KeyMetadata.Arn) ||
        { echo "PLANQUE_HANDS_URL needs the hand key: run deploy/aws.sh hand-key first, and read its public half back" >&2; return 1; }
      stmts="$stmts,{\"Effect\":\"Allow\",\"Action\":[\"kms:Sign\",\"kms:GetPublicKey\"],\"Resource\":\"$hand_key\"}"
    fi
    if [[ "${RELAY:-}" == on ]]; then
      local step_key api; step_key=$(aws kms describe-key --key-id "$STEP_ALIAS" --query KeyMetadata.Arn); api=$(wsapi_id)
      stmts="$stmts,{\"Effect\":\"Allow\",\"Action\":[\"kms:Sign\",\"kms:GetPublicKey\"],\"Resource\":\"$step_key\"}"
      stmts="$stmts,{\"Effect\":\"Allow\",\"Action\":[\"execute-api:ManageConnections\"],\"Resource\":\"arn:aws:execute-api:$REGION:$ACCOUNT:$api/$WS_STAGE/*/@connections/*\"}"
    fi
    # KIFF's receiver and its signing secret go together, as planque checks
    # at start: half of the pair is refused here, before anything changes.
    if [[ -n "${PLANQUE_KIFF_EVENT_URL:-}" && -z "${PLANQUE_KIFF_EVENT_SECRET:-}" && -z "${PLANQUE_SECRET:-}" ]] || [[ -z "${PLANQUE_KIFF_EVENT_URL:-}" && -n "${PLANQUE_KIFF_EVENT_SECRET:-}" ]]; then
      echo "PLANQUE_KIFF_EVENT_URL and PLANQUE_KIFF_EVENT_SECRET go together: set both, or neither" >&2
      return 1
    fi
    # So do tafs cloud's picture read and its key.
    if [[ -n "${PLANQUE_PICTURES_URL:-}" && -z "${PLANQUE_PICTURES_KEY:-}" && -z "${PLANQUE_SECRET:-}" ]] || [[ -z "${PLANQUE_PICTURES_URL:-}" && -n "${PLANQUE_PICTURES_KEY:-}" ]]; then
      echo "PLANQUE_PICTURES_URL and PLANQUE_PICTURES_KEY go together: set both, or neither" >&2
      return 1
    fi
    # The hosted browser's GPC read takes the picture read's key.
    if [[ -n "${PLANQUE_GPC_URL:-}" && -z "${PLANQUE_PICTURES_KEY:-}" && -z "${PLANQUE_SECRET:-}" ]]; then
      echo "PLANQUE_GPC_URL needs the picture read's key: set PLANQUE_PICTURES_KEY (or PLANQUE_SECRET)" >&2
      return 1
    fi
    # So do the Eval connector's address and its tenants; planque refuses
    # to start on the address alone.
    # KIFF's classing key (PLANQUE_KIFF_CLASSIFY_SECRET) is for a planque with no
    # KIFF event secret: the test stack. planque refuses both; so does the deploy.
    if [[ -n "${PLANQUE_KIFF_CLASSIFY_SECRET:-}" && ( -n "${PLANQUE_KIFF_EVENT_SECRET:-}" || -n "${PLANQUE_SECRET:-}" ) ]]; then
      echo "PLANQUE_KIFF_CLASSIFY_SECRET is for a planque with no KIFF event secret: unset it, or PLANQUE_KIFF_EVENT_SECRET and PLANQUE_SECRET" >&2
      exit 1
    fi
    if [[ -n "${PLANQUE_EVAL_CONNECTOR_URL:-}" && -z "${PLANQUE_EVAL_CONNECTOR_TENANTS:-}" ]] || [[ -z "${PLANQUE_EVAL_CONNECTOR_URL:-}" && -n "${PLANQUE_EVAL_CONNECTOR_TENANTS:-}" ]]; then
      echo "PLANQUE_EVAL_CONNECTOR_URL and PLANQUE_EVAL_CONNECTOR_TENANTS go together: set both, or neither" >&2
      return 1
    fi
    if [[ -n "${PLANQUE_EVAL_CONNECTOR_URL:-}" && -z "${PLANQUE_EVAL_CONNECTOR_SECRET:-}" && -z "${PLANQUE_SECRET:-}" ]]; then
      echo "PLANQUE_EVAL_CONNECTOR_URL needs its key: PLANQUE_EVAL_CONNECTOR_SECRET, or the one secret (PLANQUE_SECRET)" >&2
      return 1
    fi
    # Every setting secret_settings names, the same list kept_settings keeps
    # and check_secrets checks: a rerun grants what the function reads.
    local secret_name secret_reference
    for secret_name in $(secret_settings); do
      secret_reference=${!secret_name:-}
      [[ -z "$secret_reference" || "$secret_reference" == off ]] && continue
      local connector_secret
      connector_secret=$(aws secretsmanager describe-secret --secret-id "$secret_reference" --query ARN)
      [[ "$connector_secret" == arn:aws:secretsmanager:"$REGION":"$ACCOUNT":secret:* ]] || { echo "the configured connector secret could not be resolved" >&2; return 1; }
      stmts="$stmts,{\"Effect\":\"Allow\",\"Action\":[\"secretsmanager:GetSecretValue\"],\"Resource\":\"$connector_secret\"}"
    done
  fi
  aws iam put-role-policy --role-name "$ROLE" --policy-name "$ROLE" \
    --policy-document "{\"Version\":\"2012-10-17\",\"Statement\":[$stmts]}"
}

table() {
  if ! aws dynamodb describe-table --table-name "$TABLE" --query Table.TableName >/dev/null 2>&1; then
    aws dynamodb create-table --table-name "$TABLE" --billing-mode PAY_PER_REQUEST \
      --attribute-definitions AttributeName=pk,AttributeType=S AttributeName=sk,AttributeType=S \
      --key-schema AttributeName=pk,KeyType=HASH AttributeName=sk,KeyType=RANGE \
      --sse-specification Enabled=true --query TableDescription.TableName >/dev/null
    aws dynamodb wait table-exists --table-name "$TABLE"
    aws dynamodb update-time-to-live --table-name "$TABLE" \
      --time-to-live-specification Enabled=true,AttributeName=ttl --query TimeToLiveSpecification.Enabled >/dev/null
  fi
  # Deletion protection, checked on every run, so a table rebuilt or changed
  # by hand gets it back: planque's records can't be dropped by one command.
  # The fake vendor's test table goes without.
  if [[ -z "$FAKE" && "$(aws dynamodb describe-table --table-name "$TABLE" --query Table.DeletionProtectionEnabled)" != "True" ]]; then
    aws dynamodb update-table --table-name "$TABLE" --deletion-protection-enabled --query TableDescription.TableName >/dev/null
  fi
  # The live index (store.LiveIndex): a grant record carries "live" only while
  # an owner's list shows it, so the index holds no ended one, kept by DynamoDB
  # in the same write. Added once, before the code that reads it (docs/maintaining.md, "The live index").
  if [[ -z "$FAKE" ]] && [[ "$(aws dynamodb describe-table --table-name "$TABLE" --query "length(Table.GlobalSecondaryIndexes[?IndexName=='live'] || \`[]\`)")" == 0 ]]; then
    aws dynamodb update-table --table-name "$TABLE" --attribute-definitions AttributeName=live,AttributeType=S \
      --global-secondary-index-updates '[{"Create":{"IndexName":"live","KeySchema":[{"AttributeName":"live","KeyType":"HASH"}],"Projection":{"ProjectionType":"ALL"}}}]' \
      --query TableDescription.TableName >/dev/null
  fi
  # planque reads by it and has no other way, so nothing goes on before it's active.
  if [[ -z "$FAKE" ]]; then
    local at="" n
    for n in $(seq 1 120); do
      at=$(aws dynamodb describe-table --table-name "$TABLE" --query "Table.GlobalSecondaryIndexes[?IndexName=='live'].IndexStatus|[0]" --output text)
      [[ "$at" == ACTIVE ]] && break
      sleep "${INDEX_RETRY_SECONDS:-10}"
    done
    [[ "$at" == ACTIVE ]] || { echo "the table's live index isn't active yet ($at): nothing was deployed" >&2; exit 1; }
  fi
  # Point-in-time recovery, asked for on every run, so a table rebuilt or
  # changed by hand gets it back: without it, a bad write can't be undone.
  # A table created seconds ago may refuse it for a short while
  # (ContinuousBackupsUnavailableException), so it's asked again.
  local try
  for try in 1 2 3 4 5 6; do
    if aws dynamodb update-continuous-backups --table-name "$TABLE" \
      --point-in-time-recovery-specification PointInTimeRecoveryEnabled=true \
      --query ContinuousBackupsDescription.ContinuousBackupsStatus >/dev/null; then
      return 0
    fi
    [[ $try == 6 ]] && return 1
    sleep "${PITR_RETRY_SECONDS:-10}"
  done
}

kmskey() {
  if ! aws kms describe-key --key-id "$ALIAS" --query KeyMetadata.KeyId >/dev/null 2>&1; then
    local id; id=$(aws kms create-key --description "planque envelope encryption" --query KeyMetadata.KeyId)
    aws kms create-alias --alias-name "$ALIAS" --target-key-id "$id"
  fi
  # Rotated yearly by KMS: old versions stay for opening what they sealed, so
  # nothing is sealed again.
  aws kms enable-key-rotation --key-id "$(aws kms describe-key --key-id "$ALIAS" --query KeyMetadata.KeyId)"
}

# keypolicy: only planque's role seals and opens with the key. The account's
# administrators administer it (describe, rotate, disable, schedule deletion,
# change this policy) but can't use it, and no grant can be made on it, so no
# IAM policy, however broad, opens a stored secret. Changing this policy is
# the break-glass, and CloudTrail records it. Run after role(): the policy
# names the role, and KMS refuses a principal that doesn't exist yet.
keypolicy() {
  local id role_arn
  id=$(aws kms describe-key --key-id "$ALIAS" --query KeyMetadata.KeyId)
  role_arn=$(aws iam get-role --role-name "$ROLE" --query Role.Arn)
  local admin='"kms:DescribeKey","kms:GetKeyPolicy","kms:PutKeyPolicy","kms:ListKeyPolicies","kms:GetKeyRotationStatus","kms:EnableKeyRotation","kms:DisableKeyRotation","kms:ListKeyRotations","kms:RotateKeyOnDemand","kms:EnableKey","kms:DisableKey","kms:ListAliases","kms:CreateAlias","kms:UpdateAlias","kms:DeleteAlias","kms:UpdateKeyDescription","kms:ListGrants","kms:RevokeGrant","kms:RetireGrant","kms:ListResourceTags","kms:TagResource","kms:UntagResource","kms:ScheduleKeyDeletion","kms:CancelKeyDeletion"'
  local policy="{\"Version\":\"2012-10-17\",\"Statement\":[{\"Sid\":\"AdministerNeverUse\",\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"arn:aws:iam::$ACCOUNT:root\"},\"Action\":[$admin],\"Resource\":\"*\"},{\"Sid\":\"PlanqueSealsAndOpens\",\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"$role_arn\"},\"Action\":[\"kms:GenerateDataKey\",\"kms:Decrypt\"],\"Resource\":\"*\"}]}"
  aws kms put-key-policy --key-id "$id" --policy-name default --policy "$policy"
}

# relay_setting is what PLANQUE_CHROME_RELAY means for this run: as given
# when it's given; unset, "on" when the function's settings name the relay's
# WebSocket endpoint, else nothing. A function confirmed missing has no relay;
# any other failure to read it stops the run, since read as none the role
# would lose the relay's statements.
relay_setting() {
  if [[ -n "$RELAY" || -n "$FAKE" ]]; then echo "$RELAY"; return; fi
  local ws errs
  # Its errors apart from its answer: a warning on a read that worked is
  # never taken for an endpoint.
  errs=$(mktemp)
  if ! ws=$(aws lambda get-function-configuration --function-name "$FN" \
    --query Environment.Variables.PLANQUE_CHROME_WS_ENDPOINT --output text 2>"$errs"); then
    if grep -q ResourceNotFoundException "$errs"; then rm -f "$errs"; return; fi
    rm -f "$errs"
    echo "whether the function has the Chrome relay couldn't be read; nothing was changed" >&2
    return 1
  fi
  rm -f "$errs"
  if [[ -n "$ws" && "$ws" != None ]]; then
    echo "the function has the Chrome relay: kept (PLANQUE_CHROME_RELAY=on)" >&2
    echo on
  fi
}

# stepkey makes the relay's signing key: ECC P-256, sign and verify only. An
# asymmetric key can't rotate on its own; a new key is a new pairing of trust
# (the extension reads planque's public half at each welcome).
stepkey() {
  if ! aws kms describe-key --key-id "$STEP_ALIAS" --query KeyMetadata.KeyId >/dev/null 2>&1; then
    local id; id=$(aws kms create-key --description "planque Chrome step signing" --key-spec ECC_NIST_P256 \
      --key-usage SIGN_VERIFY --query KeyMetadata.KeyId)
    aws kms create-alias --alias-name "$STEP_ALIAS" --target-key-id "$id"
  fi
}

# stepkeypolicy: as keypolicy, the account's administrators administer the
# step key but can't sign with it; only planque's role signs and reads its
# public half. Run after role().
stepkeypolicy() {
  local id role_arn
  id=$(aws kms describe-key --key-id "$STEP_ALIAS" --query KeyMetadata.KeyId)
  role_arn=$(aws iam get-role --role-name "$ROLE" --query Role.Arn)
  local admin='"kms:DescribeKey","kms:GetKeyPolicy","kms:PutKeyPolicy","kms:ListKeyPolicies","kms:EnableKey","kms:DisableKey","kms:ListAliases","kms:CreateAlias","kms:UpdateAlias","kms:DeleteAlias","kms:UpdateKeyDescription","kms:ListGrants","kms:RevokeGrant","kms:RetireGrant","kms:ListResourceTags","kms:TagResource","kms:UntagResource","kms:ScheduleKeyDeletion","kms:CancelKeyDeletion"'
  local policy="{\"Version\":\"2012-10-17\",\"Statement\":[{\"Sid\":\"AdministerNeverSign\",\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"arn:aws:iam::$ACCOUNT:root\"},\"Action\":[$admin],\"Resource\":\"*\"},{\"Sid\":\"PlanqueSignsSteps\",\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"$role_arn\"},\"Action\":[\"kms:Sign\",\"kms:GetPublicKey\"],\"Resource\":\"*\"}]}"
  aws kms put-key-policy --key-id "$id" --policy-name default --policy "$policy"
}

# hand_setting is what PLANQUE_HANDS_URL means for this run: "on" for an
# https URL, "off" for off; unset, "on" when the function's settings have
# one, else nothing. A function confirmed missing has none; any other failure
# to read it stops the run, as relay_setting.
hand_setting() {
  if [[ -n "$FAKE" ]]; then return; fi
  if [[ "$HANDS" == off ]]; then echo off; return; fi
  if [[ -n "$HANDS" ]]; then echo on; return; fi
  local url errs; errs=$(mktemp)
  if ! url=$(aws lambda get-function-configuration --function-name "$FN" \
    --query Environment.Variables.PLANQUE_HANDS_URL --output text 2>"$errs"); then
    if grep -q ResourceNotFoundException "$errs"; then rm -f "$errs"; return; fi
    rm -f "$errs"
    echo "whether the function sends hand notes couldn't be read; nothing was changed" >&2
    return 1
  fi
  rm -f "$errs"
  if [[ "$url" == https://* ]]; then echo "the function sends hand notes: kept" >&2; echo on; fi
}

# handkey makes the hand-note key: ECC P-256, sign and verify only, never the
# step key. Its policy (handkeypolicy): the account's administrators
# administer it but can't sign; planque's role signs and reads its public
# half, nothing else.
handkey() {
  if ! aws kms describe-key --key-id "$HAND_ALIAS" --query KeyMetadata.KeyId >/dev/null 2>&1; then
    local id; id=$(aws kms create-key --description "planque hand-over notes signing" --key-spec ECC_NIST_P256 \
      --key-usage SIGN_VERIFY --query KeyMetadata.KeyId)
    aws kms create-alias --alias-name "$HAND_ALIAS" --target-key-id "$id"
  fi
}

handkeypolicy() {
  local id role_arn
  id=$(aws kms describe-key --key-id "$HAND_ALIAS" --query KeyMetadata.KeyId)
  role_arn=$(aws iam get-role --role-name "$ROLE" --query Role.Arn)
  local admin='"kms:DescribeKey","kms:GetKeyPolicy","kms:PutKeyPolicy","kms:ListKeyPolicies","kms:EnableKey","kms:DisableKey","kms:ListAliases","kms:CreateAlias","kms:UpdateAlias","kms:DeleteAlias","kms:UpdateKeyDescription","kms:ListGrants","kms:RevokeGrant","kms:RetireGrant","kms:ListResourceTags","kms:TagResource","kms:UntagResource","kms:ScheduleKeyDeletion","kms:CancelKeyDeletion"'
  local policy="{\"Version\":\"2012-10-17\",\"Statement\":[{\"Sid\":\"AdministerNeverSign\",\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"arn:aws:iam::$ACCOUNT:root\"},\"Action\":[$admin],\"Resource\":\"*\"},{\"Sid\":\"PlanqueSignsHandNotes\",\"Effect\":\"Allow\",\"Principal\":{\"AWS\":\"$role_arn\"},\"Action\":[\"kms:Sign\",\"kms:GetPublicKey\"],\"Resource\":\"*\"}]}"
  aws kms put-key-policy --key-id "$id" --policy-name default --policy "$policy"
}

# hand_key makes the hand-note key and its policy, and prints its public
# half as kiff/agents pins it: SPKI DER, base64url without padding.
hand_key() {
  if [[ -n "$FAKE" ]]; then echo "the hand key is for planque itself, not a fake" >&2; exit 2; fi
  aws iam get-role --role-name "$ROLE" --query Role.RoleName >/dev/null || { echo "run deploy/aws.sh up first: the key's policy names planque's role" >&2; exit 1; }
  handkey
  handkeypolicy
  aws kms get-public-key --key-id "$HAND_ALIAS" --query PublicKey | tr '+/' '-_' | tr -d '=\n'
  echo
}

# wsapi_id is the relay's WebSocket API's id, empty when there's none.
wsapi_id() {
  local id; id=$(aws apigatewayv2 get-apis --query "Items[?Name=='$WSAPI'].ApiId | [0]")
  [[ "$id" == None ]] && id=""
  echo "$id"
}

# wsapi makes the relay's WebSocket API. Every message goes to $default: the
# function reads the message's own type.
wsapi() {
  if [[ -z "$(wsapi_id)" ]]; then
    aws apigatewayv2 create-api --name "$WSAPI" --protocol-type WEBSOCKET \
      --route-selection-expression '$request.body.action' --query ApiId >/dev/null
  fi
}

# url_permissions makes sure the public function URL can be called, and the
# function can't be called any other way: since late 2025 AWS wants two
# statements on the function, lambda:InvokeFunctionUrl (url) and
# lambda:InvokeFunction through the URL (url-invoke). Without the second,
# every path answers 403; without its condition, any AWS account invokes the
# function directly, around the URL. Each missing one is added; a failure
# says why and stops the deploy (an AWS CLI too old for
# --invoked-via-function-url among them). Then the policy is read back and
# checked by what it grants (url_policy_check), not by name, and the deploy
# stops on a wrong one. A rerun mends a function a past run left without one.
url_permissions() {
  local policy sid out
  policy=$(lambda_q get-policy --function-name "$FN" --query Policy --output text 2>/dev/null || true)
  for sid in url url-invoke; do
    if grep -Eq "\"Sid\" *: *\"$sid\"" <<<"$policy"; then continue; fi
    local how=(--action lambda:InvokeFunctionUrl --function-url-auth-type NONE)
    [[ "$sid" == url-invoke ]] && how=(--action lambda:InvokeFunction --invoked-via-function-url)
    if ! out=$(lambda_q add-permission --function-name "$FN" --statement-id "$sid" --principal '*' "${how[@]}" 2>&1 >/dev/null); then
      grep -q ResourceConflictException <<<"$out" && continue
      echo "the function URL's $sid permission couldn't be added: $out" >&2
      if grep -qi "invoked-via-function-url" <<<"$out"; then
        echo "this AWS CLI doesn't know --invoked-via-function-url: update it (aws --version), then run again" >&2
      fi
      exit 1
    fi
  done
  policy=$(lambda_q get-policy --function-name "$FN" --query Policy --output text)
  if ! out=$(url_policy_check <<<"$policy" 2>&1); then
    echo "$FN's policy isn't what its public URL needs: $out" >&2
    exit 1
  fi
}

# lambda_q runs an aws lambda command on what callers invoke: with the live
# alias (--qualifier) when there is one (PLANQUE_ALIAS), else the function.
# (No arrays: the script runs on macOS's bash 3.2 too.)
lambda_q() {
  if [[ -n "$LIVE" ]]; then aws lambda "$@" --qualifier "$LIVE"; else aws lambda "$@"; fi
}

# target_arn is the ARN callers invoke: the live alias's when there is one.
target_arn() {
  local arn; arn=$(aws lambda get-function --function-name "$FN" --query Configuration.FunctionArn)
  if [[ -n "$LIVE" ]]; then arn="$arn:$LIVE"; fi
  echo "$arn"
}

# publish_live publishes the function's current code and settings as a version
# and points the live alias at it (creating the alias the first time). It
# prints the version.
publish_live() {
  local v; v=$(aws lambda publish-version --function-name "$FN" --query Version)
  if aws lambda get-alias --function-name "$FN" --name "$LIVE" --query FunctionVersion >/dev/null 2>&1; then
    aws lambda update-alias --function-name "$FN" --name "$LIVE" --function-version "$v" --query FunctionVersion >/dev/null
  else
    aws lambda create-alias --function-name "$FN" --name "$LIVE" --function-version "$v" --query FunctionVersion >/dev/null
  fi
  echo "$v"
}

# version_env prints a published version's settings as JSON (null when it
# has none).
version_env() {
  aws lambda get-function-configuration --function-name "$FN" --qualifier "$1" --query Environment.Variables --output json
}

# config_diff prints, one a line, the names of the settings that differ
# between two versions' settings ($1 and $2, as version_env prints them):
# set in one only, or set apart. Names only, never a value.
config_diff() {
  python3 -c '
import json, sys
a, b = (json.loads(x or "null") or {} for x in sys.argv[1:3])
for n in sorted(set(a) | set(b)):
    if a.get(n) != b.get(n):
        print(n)' "$1" "$2"
}

# version_code fetches a published version's code, as a zip, into file $2.
version_code() {
  local at
  at=$(aws lambda get-function --function-name "$FN" --qualifier "$1" --query Code.Location) && curl -sf --max-time 60 "$at" -o "$2"
}

# links_fewer prints, one a line, what the code in zip $1 takes out of an app's
# answer and the code in zip $2 doesn't: the lines of the first's own
# links-left-out.tsv that the second's lacks. 3 when either carries no such
# list, so nobody can say.
links_fewer() {
  python3 -I -c '
import sys, zipfile
def left_out(path):
    with zipfile.ZipFile(path) as z:
        if "links-left-out.tsv" not in z.namelist():
            sys.exit(3)
        return {l for l in z.read("links-left-out.tsv").decode().splitlines() if l and not l.startswith("#")}
now, then = map(left_out, sys.argv[1:3])
print("\n".join(sorted(now - then)))' "$1" "$2"
}

# rollback [version] [--with-config] [--with-links] points the live alias back at version,
# by default the newest published version older than the one live, and
# reads /healthz back. Instant: no build, no upload. A rollback target must
# read the current data: planque's records only gain fields, so an earlier
# version reads them. A version also keeps the settings it was published
# with, so moving back to it brings those back too (a safety setting turned
# on since would go off): when any setting differs, the names are printed and
# the rollback refuses, unless --with-config says they were read. Any
# difference, not a list of safety settings, since a list falls behind.
# And KIFF lets some looks run without asking because planque takes the way in
# out of their answers: a version that leaves out fewer would hand it to a
# taf. Then each one is named and the rollback refuses, unless --with-links
# says that KIFF asks again for those looks. The two versions say it
# themselves, by the list each carries, so nobody has to name a commit.
rollback() {
  if [[ -z "$LIVE" ]]; then
    echo "a rollback needs PLANQUE_ALIAS: without a live alias, roll back by deploying the earlier commit" >&2
    exit 2
  fi
  local cur want="" now with_config="" with_links="" a
  for a in "$@"; do
    case "$a" in
      --with-config) with_config=1 ;;
      --with-links) with_links=1 ;;
      *)
        if [[ -n "$want" ]]; then echo "usage: $0 rollback [version] [--with-config] [--with-links]" >&2; exit 2; fi
        want=$a ;;
    esac
  done
  cur=$(aws lambda get-alias --function-name "$FN" --name "$LIVE" --query FunctionVersion)
  if [[ -z "$want" ]]; then
    want=$(aws lambda list-versions-by-function --function-name "$FN" --query 'Versions[].Version' | tr '\t' '\n' |
      awk -v c="$cur" '$1 ~ /^[0-9]+$/ && $1 + 0 < c + 0' | sort -n | tail -1)
  fi
  if [[ ! "$want" =~ ^[0-9]+$ || "$want" == "$cur" ]]; then
    echo "no earlier version to roll back to: $LIVE is at version $cur" >&2
    exit 1
  fi
  local env_cur env_want differ
  env_cur=$(version_env "$cur") || { echo "version $cur's settings couldn't be read: nothing was moved" >&2; exit 1; }
  env_want=$(version_env "$want") || { echo "version $want's settings couldn't be read: nothing was moved" >&2; exit 1; }
  differ=$(config_diff "$env_cur" "$env_want") || { echo "the two versions' settings couldn't be compared: nothing was moved" >&2; exit 1; }
  if [[ -n "$differ" ]]; then
    if [[ -z "$with_config" ]]; then
      echo "version $want runs with other settings than version $cur, and a rollback brings them back too:" >&2
      printf '  %s\n' $differ >&2
      echo "nothing was moved. Read those settings on both versions, then add --with-config to go back with version $want's" >&2
      exit 1
    fi
    echo "with version $want's settings for: $(echo $differ)" >&2
  fi
  local codes fewer rc=0
  codes=$(mktemp -d)
  if ! version_code "$cur" "$codes/cur.zip" || ! version_code "$want" "$codes/want.zip"; then
    rm -rf "$codes"
    echo "the code of versions $cur and $want couldn't be read, so nobody can say which links each leaves out: nothing was moved" >&2
    exit 1
  fi
  fewer=$(links_fewer "$codes/cur.zip" "$codes/want.zip") || rc=$?
  rm -rf "$codes"
  if [[ $rc != 0 && $rc != 3 ]]; then
    echo "the links that the two versions leave out couldn't be compared: nothing was moved" >&2
    exit 1
  fi
  if [[ $rc == 3 || -n "$fewer" ]]; then
    if [[ $rc == 3 ]]; then
      echo "version $cur or version $want carries no list of the links it leaves out (links-left-out.tsv), so they can't be compared" >&2
    else
      echo "version $want leaves these in an app's answer, and version $cur takes them out:" >&2
      sed 's/^/  /' <<<"$fewer" >&2
    fi
    if [[ -z "$with_links" ]]; then
      echo "nothing was moved. KIFF may let such a look run without asking because planque takes its way in out: have KIFF ask for each of them again, read that back, then add --with-links" >&2
      exit 1
    fi
  fi
  aws lambda update-alias --function-name "$FN" --name "$LIVE" --function-version "$want" --query FunctionVersion >/dev/null
  now=$(aws lambda get-alias --function-name "$FN" --name "$LIVE" --query FunctionVersion)
  if [[ "$now" != "$want" ]]; then
    echo "$LIVE reads version $now after the rollback, not $want" >&2
    exit 1
  fi
  echo "$LIVE: version $cur -> $want"
  local public=${PLANQUE_PUBLIC_URL:-}
  if [[ -n "$public" ]]; then
    # The commit and the contract the rolled-back version runs, as it says them.
    if ! curl -sf --max-time 20 "${public%/}/healthz"; then
      echo "${public%/}/healthz didn't answer after the rollback" >&2
      exit 1
    fi
    echo
  fi
}

# url_policy_check reads a function's policy on stdin and fails, saying why,
# unless url grants lambda:InvokeFunctionUrl to * for auth type NONE only,
# url-invoke grants lambda:InvokeFunction to * only when invoked via the
# function URL, no other statement lets * invoke the function, and no other
# opens a function URL to * (an AWS_IAM alias URL stays its role's only).
url_policy_check() {
  python3 -c '
import fnmatch, json, sys
pol = json.load(sys.stdin)
sts = pol.get("Statement", [])
if isinstance(sts, dict): sts = [sts]
def anyone(st):
    p = st.get("Principal")
    return p == "*" or (isinstance(p, dict) and p.get("AWS") in ("*", ["*"]))
def acts(st):
    a = st.get("Action", [])
    return [x.lower() for x in ([a] if isinstance(a, str) else list(a))]
# An action is matched as IAM matches it: any case, * and ? as wildcards.
def grants(st, action):
    return any(fnmatch.fnmatchcase(action, x) for x in acts(st))
def invokes(st):
    return grants(st, "lambda:invokefunction")
def cond(st, op, key):
    v = (st.get("Condition") or {}).get(op, {}).get(key)
    return [v] if isinstance(v, str) else list(v or [])
bad = []
seen = set()
for st in sts:
    sid = st.get("Sid", "")
    if st.get("Effect", "Allow") != "Allow" or not anyone(st):
        continue
    if "NotAction" in st:
        bad.append((sid or "a statement") + " gives anyone every action but some (NotAction)")
        continue
    a = acts(st)
    if sid == "url":
        if a != ["lambda:invokefunctionurl"] or cond(st, "StringEquals", "lambda:FunctionUrlAuthType") != ["NONE"]:
            bad.append("url must grant only lambda:InvokeFunctionUrl, with lambda:FunctionUrlAuthType NONE")
        seen.add(sid)
    elif sid == "url-invoke":
        if a != ["lambda:invokefunction"] or [v.lower() for v in cond(st, "Bool", "lambda:InvokedViaFunctionUrl")] != ["true"]:
            bad.append("url-invoke must grant only lambda:InvokeFunction, with lambda:InvokedViaFunctionUrl true: without it anyone invokes the function directly (remove it with aws lambda remove-permission --statement-id url-invoke, then run again)")
        seen.add(sid)
    else:
        if invokes(st) and [v.lower() for v in cond(st, "Bool", "lambda:InvokedViaFunctionUrl")] != ["true"]:
            bad.append(sid + " lets anyone invoke the function directly")
        # Only url opens a function URL to anyone: another would open an
        # AWS_IAM URL (an alias) to every account.
        if grants(st, "lambda:invokefunctionurl"):
            bad.append(sid + " opens a function URL to anyone: only url may")
for sid in ("url", "url-invoke"):
    if sid not in seen:
        bad.append(sid + " is missing")
if bad:
    print("; ".join(bad))
    sys.exit(1)
'
}

# wsapi_wire points the API's three routes at the function, lets the API (and
# only it) invoke the function, and deploys stage v1. Run once the function
# exists.
wsapi_wire() {
  local id fn_arn integ
  id=$(wsapi_id)
  fn_arn=$(target_arn)
  local uri="arn:aws:apigateway:$REGION:lambda:path/2015-03-31/functions/$fn_arn/invocations"
  integ=$(aws apigatewayv2 get-integrations --api-id "$id" --query 'Items[0].IntegrationId')
  if [[ -z "$integ" || "$integ" == None ]]; then
    integ=$(aws apigatewayv2 create-integration --api-id "$id" --integration-type AWS_PROXY --integration-method POST \
      --integration-uri "$uri" --query IntegrationId)
  else
    # Kept on what callers invoke: the live alias, once there is one.
    aws apigatewayv2 update-integration --api-id "$id" --integration-id "$integ" --integration-uri "$uri" --query IntegrationId >/dev/null
  fi
  local rk
  for rk in '$connect' '$disconnect' '$default'; do
    if [[ "$(aws apigatewayv2 get-routes --api-id "$id" --query "Items[?RouteKey=='$rk'].RouteId | [0]")" == None ]]; then
      aws apigatewayv2 create-route --api-id "$id" --route-key "$rk" --target "integrations/$integ" --query RouteId >/dev/null
    fi
  done
  lambda_q add-permission --function-name "$FN" --statement-id chrome-ws --action lambda:InvokeFunction \
    --principal apigateway.amazonaws.com --source-arn "arn:aws:execute-api:$REGION:$ACCOUNT:$id/*" >/dev/null 2>&1 || true
  # A few Chromes per account, each a message every few seconds at most.
  local throttle="ThrottlingBurstLimit=100,ThrottlingRateLimit=50"
  if ! aws apigatewayv2 get-stage --api-id "$id" --stage-name "$WS_STAGE" --query StageName >/dev/null 2>&1; then
    aws apigatewayv2 create-stage --api-id "$id" --stage-name "$WS_STAGE" --default-route-settings "$throttle" --query StageName >/dev/null
  else
    aws apigatewayv2 update-stage --api-id "$id" --stage-name "$WS_STAGE" --default-route-settings "$throttle" --query StageName >/dev/null
  fi
  aws apigatewayv2 create-deployment --api-id "$id" --stage-name "$WS_STAGE" --query DeploymentId >/dev/null
}

# settings_alike says which settings aren't as deploy/settings.tsv has them, beside planque's other server as this computer
# last deployed it. It writes names and never a value, and a deploy goes on whatever it says.
settings_alike() {
  aws lambda get-function-configuration --function-name "$FN" --query Environment.Variables --output json |
    python3 "$ROOT/deploy/settings_alike.py" "$ROOT/deploy/settings.tsv" "${PLANQUE_SETTINGS_DIR:-$HOME/.planque-settings}" "$NAME" >&2 ||
    echo "settings: they couldn't be compared" >&2
}

function_env() {
  if [[ "$FAKE" == vendor ]]; then
    # The desk's and billing's key (FAKEVENDOR_DESK_KEY) is set on the
    # function by hand and kept as it is, unless given here. The token, the
    # redirects and the connect key and callbacks come from the environment:
    # kept_settings has already put the function's own there when not given,
    # so a bare FAKEVENDOR=1 keeps them all.
    { aws lambda get-function-configuration --function-name "$FN" --query Environment.Variables --output json 2>/dev/null || echo '{}'; } |
    python3 -c 'import json,os,sys; v={"FAKEVENDOR_BASE": sys.argv[1], "FAKEVENDOR_TOKEN": os.environ["FAKEVENDOR_TOKEN"], "FAKEVENDOR_TABLE": sys.argv[2], "FAKEVENDOR_REDIRECTS": os.environ.get("FAKEVENDOR_REDIRECTS") or "https://planque.kiff.dev/oauth/callback"}
now=json.load(sys.stdin) or {}
key=os.environ.get("FAKEVENDOR_DESK_KEY") or now.get("FAKEVENDOR_DESK_KEY")
if key: v["FAKEVENDOR_DESK_KEY"]=key
for k in ("FAKEVENDOR_CONNECT_KEY","FAKEVENDOR_CONNECT_CALLBACKS","FAKEVENDOR_MESSAGES"):
    if os.environ.get(k): v[k]=os.environ[k]
print(json.dumps({"Variables": v}))' "$1" "$TABLE"
  elif [[ "$FAKE" == kiff ]]; then
    python3 -c 'import json,os,sys; print(json.dumps({"Variables": json.loads(os.environ["FAKEKIFF_ENV"]) | {"FAKEKIFF_ISSUER": sys.argv[1]}}))' "$1"
  elif [[ "$FAKE" == shop ]]; then
    # The shop's charge: its secret's ARN (never its value) and the test
    # accounts, both or neither; neither, it charges nothing.
    if [[ -n "${FAKESHOP_STRIPE_SECRET:-}" && -n "${FAKESHOP_STRIPE_ACCOUNTS:-}" ]]; then
      local shop_secret
      shop_secret=$(aws secretsmanager describe-secret --secret-id "$FAKESHOP_STRIPE_SECRET" --query ARN)
      python3 -c 'import json,sys; print(json.dumps({"Variables": {"FAKESHOP_STRIPE_SECRET": sys.argv[1], "FAKESHOP_STRIPE_ACCOUNTS": sys.argv[2]}}))' "$shop_secret" "$FAKESHOP_STRIPE_ACCOUNTS"
    elif [[ -n "${FAKESHOP_STRIPE_SECRET:-}${FAKESHOP_STRIPE_ACCOUNTS:-}" ]]; then
      echo "FAKESHOP_STRIPE_SECRET and FAKESHOP_STRIPE_ACCOUNTS go together: set both, or neither" >&2
      return 1
    else
      echo '{"Variables":{}}'
    fi
  else
    # The browser worker's address and key are set by
    # deploy/browserworker/aws.sh and kept here as they are; so is which
    # accounts are offered Stripe refunds (PLANQUE_STRIPE_REFUNDS), which
    # test accounts may make a managed connection to any app
    # (PLANQUE_MANAGED_TEST_TENANTS, from the deployer, never this repo), which
    # accounts are shown an app's own entry in place of the managed one
    # (PLANQUE_OWN_CLIENT_TENANTS, the same), which accounts a robot test
    # user runs, with no live Stripe key and no browse_pay
    # (PLANQUE_PROOF_TEST_TENANTS, the same), which accounts the owner's
    # Chrome is offered to (PLANQUE_CHROME_OFFER: on, test or off, and
    # PLANQUE_CHROME_TENANTS for test; lost, it's off for every account),
    # whether the Chrome's full scope is offered (PLANQUE_CHROME_FULL; lost,
    # it's off),
    # which accounts the hosted browser is offered to (PLANQUE_BROWSER_OFFER
    # and PLANQUE_BROWSER_TENANTS, the same way), the
    # grants whose sign-ins are never used (PLANQUE_NEVER_USE, from the
    # deployer, never this repo), the
    # catalog's operators, unless PLANQUE_CATALOG_OPERATORS is given, and
    # the servers that get Stripe's describing read with their sign-in
    # besides Stripe's own (PLANQUE_DESCRIBER_SERVERS): live planque sets
    # it for the Eval's vendor, a host we run, so the Eval measures the
    # path a Stripe customer gets; a rerun keeps it.
    # planque's switches (PLANQUE_DIGEST=v2, PLANQUE_WINDOW_REQUIRED=true,
    # PLANQUE_COMPUTER_WINDOW_REQUIRED=true)
    # are taken from the environment when given, else kept from the
    # function, so a rerun never turns one off; set one to another value
    # ("v1", "false") to turn it off. cmd/planque checks every PLANQUE_
    # setting the code reads is named here. PLANQUE_FRESH_LANDED, which holds
    # a fresh sign-in for its person's yes, is taken from the environment when
    # given ("on", or "off", which removes it), else kept: it goes on by a deploy
    # that is read back, never by a setting changed by hand.
    { aws lambda get-function-configuration --function-name "$FN" --query Environment.Variables --output json 2>/dev/null || echo '{}'; } |
    python3 -c 'import json,os,sys; v={"PLANQUE_BASE_URL": os.environ.get("PLANQUE_PUBLIC_URL") or sys.argv[1], "PLANQUE_TABLE": sys.argv[2], "PLANQUE_KMS_KEY": sys.argv[3], "PLANQUE_SERVER_APPS_FILE": "/var/task/server-apps.json", "PLANQUE_CATALOG_FILE": "/var/task/catalog.json", "PLANQUE_APPS_FILE": "/var/task/apps.json", "PLANQUE_CHROME_BUILDS_FILE": "/var/task/chrome-builds.txt", "PLANQUE_APP_SECRET_PREFIX": "planque/apps/"}
for k in ("KIFF_API","KIFF_GATEWAY","KIFF_ISSUER","KIFF_JWKS_URL","PLANQUE_APP_RETURN","PLANQUE_COMPOSIO_SECRET","PLANQUE_DOOR_URL","PLANQUE_DOOR_SECRET","PLANQUE_EVENT_URL","PLANQUE_KIFF_EVENT_URL","PLANQUE_KIFF_EVENT_SECRET","PLANQUE_KIFF_CLASSIFY_SECRET","PLANQUE_PICTURES_URL","PLANQUE_PICTURES_KEY","PLANQUE_GPC_URL","PLANQUE_FILE_HOST","PLANQUE_SECRET","PLANQUE_ISSUING","PLANQUE_ISSUING_CARDHOLDER","PLANQUE_ISSUING_SECRET","PLANQUE_SIGNIN_READER_SHA256","PLANQUE_CATALOG_OPERATORS","PLANQUE_DESCRIBER_SERVERS","PLANQUE_MANAGED_TEST_TENANTS","PLANQUE_EVAL_CONNECTOR_URL","PLANQUE_EVAL_CONNECTOR_TENANTS","PLANQUE_EVAL_CONNECTOR_SECRET","PLANQUE_PROOF_TEST_TENANTS","PLANQUE_OWN_CLIENT_TENANTS","PLANQUE_PROOF_STATE_URL","PLANQUE_PROOF_STATE_TOKEN","PLANQUE_CHROME_STEP_KEY","PLANQUE_CHROME_WS_ENDPOINT","PLANQUE_CHROME_OFFER","PLANQUE_CHROME_TENANTS","PLANQUE_CHROME_FULL","PLANQUE_BROWSER_OFFER","PLANQUE_BROWSER_TENANTS","PLANQUE_BROWSER_PAY","PLANQUE_BROWSER_PAY_SITES","PLANQUE_CHROME_SCREENSHOTS","PLANQUE_CHROME_HAND","PLANQUE_HOSTED_HAND","PLANQUE_LOOK","PLANQUE_PRODUCT","PLANQUE_SEALED_FILL","PLANQUE_NEVER_USE","PLANQUE_AGENT_ORIGIN","PLANQUE_AGENT_KEYS_SECRET","PLANQUE_ISSUING_ACCOUNTS","PLANQUE_KIFF_SWITCHES","PLANQUE_GOOGLE_PICKER_KEY","PLANQUE_GOOGLE_PROJECT_NUMBER","PLANQUE_PICKED_FILES","PLANQUE_BROWSER_HOLDS","PLANQUE_BROWSER_SETTER","PLANQUE_WATCH","PLANQUE_BROWSER_WARM","PLANQUE_HOSTED_SCREENSHOTS","PLANQUE_HAND_KEY","PLANQUE_HANDS_URL","PLANQUE_FRESH_LANDED"):
    if os.environ.get(k): v[k]=os.environ[k]
now=json.load(sys.stdin) or {}
for k in ("PLANQUE_FILE_HOST","PLANQUE_BROWSER_URL","PLANQUE_PLAIN_URL","PLANQUE_FRESH_LIST_SIGNED","PLANQUE_FRESH_LANDED","PLANQUE_BROWSER_KEY","PLANQUE_BROWSER_PIN","PLANQUE_BROWSER_PAY","PLANQUE_BROWSER_PAY_SITES","PLANQUE_ISSUING","PLANQUE_ISSUING_CARDHOLDER","PLANQUE_ISSUING_SECRET","PLANQUE_BROWSER_DOWNLOADS","PLANQUE_EVIDENCE","PLANQUE_ENFORCE_PINS","PLANQUE_BROWSER_SESSIONS","PLANQUE_STRIPE_PROFILE","PLANQUE_STRIPE_REFUNDS","PLANQUE_CATALOG_OPERATORS","PLANQUE_DESCRIBER_SERVERS","PLANQUE_MANAGED_TEST_TENANTS","PLANQUE_EVAL_CONNECTOR_URL","PLANQUE_EVAL_CONNECTOR_TENANTS","PLANQUE_EVAL_CONNECTOR_SECRET","PLANQUE_PROOF_TEST_TENANTS","PLANQUE_OWN_CLIENT_TENANTS","PLANQUE_PROOF_STATE_URL","PLANQUE_PROOF_STATE_TOKEN","PLANQUE_CHROME_STEP_KEY","PLANQUE_CHROME_WS_ENDPOINT","PLANQUE_CHROME_OFFER","PLANQUE_CHROME_TENANTS","PLANQUE_CHROME_FULL","PLANQUE_BROWSER_OFFER","PLANQUE_BROWSER_TENANTS","PLANQUE_CHROME_SCREENSHOTS","PLANQUE_CHROME_HAND","PLANQUE_HOSTED_HAND","PLANQUE_LOOK","PLANQUE_PRODUCT","PLANQUE_SEALED_FILL","PLANQUE_NEVER_USE","PLANQUE_PAY_CLUSTER","PLANQUE_PAY_TASK_DEF","PLANQUE_PAY_SUBNETS","PLANQUE_PAY_SECURITY_GROUP","PLANQUE_PAY_ROLE","PLANQUE_PAY_PROXY_ROLE","PLANQUE_AGENT_ORIGIN","PLANQUE_AGENT_KEYS_SECRET","PLANQUE_ISSUING_ACCOUNTS","PLANQUE_KIFF_SWITCHES","PLANQUE_GOOGLE_PICKER_KEY","PLANQUE_GOOGLE_PROJECT_NUMBER","PLANQUE_PICKED_FILES","PLANQUE_BROWSER_HOLDS","PLANQUE_BROWSER_SETTER","PLANQUE_WATCH","PLANQUE_BROWSER_WARM","PLANQUE_HOSTED_SCREENSHOTS","PLANQUE_HAND_KEY","PLANQUE_HANDS_URL"):
    if now.get(k) and not v.get(k): v[k]=now[k]
if os.environ.get("PLANQUE_FRESH_LANDED") == "off":
    v.pop("PLANQUE_FRESH_LANDED", None)
if os.environ.get("PLANQUE_HANDS_URL") == "off":
    v.pop("PLANQUE_HAND_KEY", None); v.pop("PLANQUE_HANDS_URL", None)
if os.environ.get("PLANQUE_CHROME_RELAY") == "off":
    v.pop("PLANQUE_CHROME_STEP_KEY", None); v.pop("PLANQUE_CHROME_WS_ENDPOINT", None)
for k in ("PLANQUE_DIGEST","PLANQUE_WINDOW_REQUIRED","PLANQUE_COMPUTER_WINDOW_REQUIRED","PLANQUE_PICTURE_HOSTS"):
    if os.environ.get(k) or now.get(k): v[k]=os.environ.get(k) or now[k]
print(json.dumps({"Variables": v}))' "$1" "$TABLE" "$ALIAS"
  fi
}

# schedule runs the sweep every hour (EventBridge Scheduler): a sign-in
# nobody confirmed, or whose tools nobody approved, is revoked on time even if
# nobody reads it again. The event is a function URL request, so the handler
# needs nothing new. The purchase cards' own sweep (/v1/sweep/cards) runs
# every 5 minutes, so a case's unused card ends within minutes of its window.
schedule() {
  local srole=$NAME-scheduler
  if ! aws iam get-role --role-name "$srole" --query Role.RoleName >/dev/null 2>&1; then
    aws iam create-role --role-name "$srole" --query Role.RoleName --assume-role-policy-document \
      '{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"scheduler.amazonaws.com"},"Action":"sts:AssumeRole"}]}' >/dev/null
    sleep 10 # IAM is eventually consistent
  fi
  local fn_arn; fn_arn=$(target_arn)
  aws iam put-role-policy --role-name "$srole" --policy-name "$srole" --policy-document \
    "{\"Version\":\"2012-10-17\",\"Statement\":[{\"Effect\":\"Allow\",\"Action\":\"lambda:InvokeFunction\",\"Resource\":\"$fn_arn\"}]}"
  local role_arn; role_arn=$(aws iam get-role --role-name "$srole" --query Role.Arn)
  local name path rate target
  for spec in "sweep /v1/sweep rate(1 hour)" "sweep-cards /v1/sweep/cards rate(5 minutes)"; do
    read -r name path rate rest <<<"$spec"
    rate="$rate $rest"
    target=$(python3 -c 'import json,sys; print(json.dumps({"Arn": sys.argv[1], "RoleArn": sys.argv[2], "Input": json.dumps({"rawPath": sys.argv[3], "headers": {}, "body": "", "requestContext": {"domainName": "schedule.internal", "http": {"method": "POST", "sourceIp": "127.0.0.1"}}})}))' \
      "$fn_arn" "$role_arn" "$path")
    if aws scheduler get-schedule --name "$NAME-$name" --query Name >/dev/null 2>&1; then
      aws scheduler update-schedule --name "$NAME-$name" --schedule-expression "$rate" \
        --flexible-time-window Mode=OFF --target "$target" --query ScheduleArn >/dev/null
    else
      aws scheduler create-schedule --name "$NAME-$name" --schedule-expression "$rate" \
        --flexible-time-window Mode=OFF --target "$target" --query ScheduleArn >/dev/null
    fi
  done
}

# A rerun keeps planque's settings as the function has them. Each named here
# is taken from the environment when given, else from the function, so a
# rerun without one never turns a connector, a receiver or its secret off,
# nor moves planque's public address (PLANQUE_PUBLIC_URL, kept from
# PLANQUE_BASE_URL). Set one to "off" to turn it off. The role's grants
# follow, since they're read from the same variables. The test shop and the
# fake vendor keep theirs the same way: the shop's charge
# (FAKESHOP_STRIPE_SECRET and FAKESHOP_STRIPE_ACCOUNTS, kept together only
# when neither is given; both "off" stops it) and the vendor's
# FAKEVENDOR_TOKEN, FAKEVENDOR_REDIRECTS, FAKEVENDOR_CONNECT_KEY,
# FAKEVENDOR_CONNECT_CALLBACKS and FAKEVENDOR_MESSAGES, so FAKESHOP=1 or FAKEVENDOR=1 alone redeploys
# either one as it is.
# The settings planque reads a secret by reference from, by name: the one
# list kept_settings keeps from the function, role grants GetSecretValue on
# and check_secrets checks, so the three never disagree. A rerun with nothing
# in its environment grants every one the function names; one left off here
# would be kept as a setting and dropped from the role, as the Eval key was.
secret_settings() {
  echo PLANQUE_SECRET PLANQUE_COMPOSIO_SECRET PLANQUE_DOOR_SECRET PLANQUE_KIFF_EVENT_SECRET PLANQUE_PICTURES_KEY PLANQUE_EVAL_CONNECTOR_SECRET PLANQUE_ISSUING_SECRET PLANQUE_KIFF_CLASSIFY_SECRET
}

kept_settings() {
  # A function that isn't there yet keeps nothing. One that is, but whose
  # settings can't be read, stops the run before anything is written: read
  # as none, the rerun would drop every one of them.
  local now='{}' probe
  if probe=$(aws lambda get-function --function-name "$FN" --query Configuration.FunctionName 2>&1); then
    now=$(aws lambda get-function-configuration --function-name "$FN" --query Environment.Variables --output json) ||
      { echo "the function's settings couldn't be read; nothing was changed" >&2; exit 1; }
  elif [[ "$probe" != *ResourceNotFoundException* ]]; then
    # Only a function that's confirmed missing keeps nothing; any other
    # failure (throttled, denied, offline) stops the run.
    echo "whether the function exists couldn't be read; nothing was changed" >&2; exit 1
  fi
  # The settings go to the parser on stdin, never as an argument: they hold
  # values (a token among them) that a process list would show.
  local exports
  exports=$(printf '%s' "$now" | SECRET_SETTINGS="$(secret_settings)" python3 -c '
import json,os,shlex,sys
now=json.loads(sys.stdin.read() or "{}") or {}
names={"shop": ("FAKESHOP_STRIPE_SECRET","FAKESHOP_STRIPE_ACCOUNTS"), "vendor": ("FAKEVENDOR_TOKEN","FAKEVENDOR_REDIRECTS","FAKEVENDOR_CONNECT_KEY","FAKEVENDOR_CONNECT_CALLBACKS","FAKEVENDOR_MESSAGES")}.get(sys.argv[1],
    ("PLANQUE_APP_RETURN","PLANQUE_DOOR_URL","PLANQUE_EVENT_URL","PLANQUE_KIFF_EVENT_URL","PLANQUE_PICTURES_URL","PLANQUE_GPC_URL","PLANQUE_SIGNIN_READER_SHA256")+tuple(os.environ.get("SECRET_SETTINGS","").split()))
kept={n: now.get(n) for n in names}
if not sys.argv[1]: kept["PLANQUE_PUBLIC_URL"]=now.get("PLANQUE_BASE_URL")
# The shop'"'"'s secret and accounts are one setting: either given, neither is kept.
if sys.argv[1]=="shop" and any(os.environ.get(n) for n in names): kept={n: None for n in names}
for n,v in kept.items():
    given=os.environ.get(n)
    if given=="off": print("unset %s" % n)
    elif not given and v: print("export %s=%s" % (n, shlex.quote(v)))
' "$FAKE") || { echo "the function's settings couldn't be parsed; nothing was changed" >&2; exit 1; }
  eval "$exports"
  if [[ "$FAKE" == vendor && -z "${FAKEVENDOR_TOKEN:-}" ]]; then
    # Refused before anything changes: without it /fake/calls is unguarded.
    echo "FAKEVENDOR_TOKEN is needed: the function has none to keep; nothing was changed" >&2; exit 2
  fi
}

# Every secret planque's settings name, kept or given, must be there: each
# one that isn't is named, by its setting, before anything is written. One
# whose check fails for another reason (throttled, denied) stops the run too.
# The hourly sweep checks the same secrets while the function runs.
check_secrets() {
  local name reference out missing=""
  for name in $(secret_settings); do
    reference=${!name:-}
    [[ -z "$reference" || "$reference" == off ]] && continue
    if ! out=$(aws secretsmanager describe-secret --secret-id "$reference" --query ARN 2>&1); then
      if [[ "$out" == *ResourceNotFoundException* ]]; then missing="$missing $name"
      else echo "$name's secret couldn't be checked; nothing was changed" >&2; exit 1; fi
    fi
  done
  if [[ -n "$missing" ]]; then
    echo "these settings name a secret that isn't there:$missing. Set each to \"off\" to drop it, or name one that is; nothing was changed" >&2
    exit 1
  fi
}

# upload_code ZIP: the function's code from ZIP, or with CODE=keep, no upload
# at all when the function's current code is the live alias's (CI deployed
# it): refused otherwise, with nothing changed.
upload_code() {
  if [[ "${CODE:-}" == keep ]]; then
    if [[ -z "$LIVE" ]]; then echo "CODE=keep needs PLANQUE_ALIAS: there's no live version to keep the code of" >&2; return 1; fi
    local now live
    now=$(aws lambda get-function-configuration --function-name "$FN" --query CodeSha256 --output text) || return 1
    live=$(aws lambda get-function-configuration --function-name "$FN" --qualifier "$LIVE" --query CodeSha256 --output text) || return 1
    if [[ -z "$now" || "$now" != "$live" ]]; then
      echo "CODE=keep: the function's current code isn't the live alias's, so the settings would go live with other code; nothing was changed" >&2
      return 1
    fi
    echo "CODE=keep: the code stays as it is live; only the settings change" >&2
    return 0
  fi
  aws lambda update-function-code --function-name "$FN" --zip-file "fileb://$1" --query FunctionName >/dev/null
  aws lambda wait function-updated-v2 --function-name "$FN"
}

up() {
  # The switch that holds a fresh sign-in takes on or off alone: another word would be kept on the function and leave it
  # off, with nothing said. Refused before anything changes.
  case "${PLANQUE_FRESH_LANDED:-}" in ""|on|off) ;; *) echo "PLANQUE_FRESH_LANDED takes on or off, nothing else: another value would be kept and leave it off" >&2; exit 2 ;; esac
  if [[ -n "$FAKE" && -n "$RELAY" ]]; then echo "PLANQUE_CHROME_RELAY is for planque itself, not a fake" >&2; exit 2; fi
  RELAY=$(relay_setting) || exit 1
  HAND=$(hand_setting) || exit 1
  if [[ -z "$FAKE" || "$FAKE" == shop || "$FAKE" == vendor ]]; then kept_settings; fi
  if [[ -z "$FAKE" ]]; then check_secrets; fi
  if [[ -z "$FAKE" ]]; then table; kmskey; fi
  if [[ "$RELAY" == on ]]; then stepkey; wsapi; fi
  if [[ "$FAKE" == vendor ]]; then table; fi
  role
  if [[ -z "$FAKE" ]]; then keypolicy; fi
  if [[ "$RELAY" == on ]]; then stepkeypolicy; fi
  local zip; zip=$(build)
  local role_arn; role_arn=$(aws iam get-role --role-name "$ROLE" --query Role.Arn)
  if aws lambda get-function --function-name "$FN" --query Configuration.FunctionName >/dev/null 2>&1; then
    upload_code "$zip" || exit 1
  else
    for i in 1 2 3 4 5; do # a new role takes a moment to be assumable
      if aws lambda create-function --function-name "$FN" --runtime provided.al2023 --architectures arm64 \
        --handler bootstrap --role "$role_arn" --zip-file "fileb://$zip" --timeout 30 --memory-size 256 \
        --query FunctionName >/dev/null 2>&1; then break; fi
      sleep 5
    done
    aws lambda wait function-active-v2 --function-name "$FN"
  fi
  if [[ "$FAKE" == kiff || "$FAKE" == shop ]]; then
    # Its state is in memory: one instance.
    aws lambda put-function-concurrency --function-name "$FN" --reserved-concurrent-executions 1 >/dev/null
  elif [[ "$FAKE" == vendor ]]; then
    aws lambda delete-function-concurrency --function-name "$FN" >/dev/null
  fi
  # The live alias exists before its URL and permissions name it.
  if [[ -n "$LIVE" ]] && ! aws lambda get-alias --function-name "$FN" --name "$LIVE" --query Name >/dev/null 2>&1; then
    publish_live >/dev/null
  fi
  if ! lambda_q get-function-url-config --function-name "$FN" --query FunctionUrl >/dev/null 2>&1; then
    lambda_q create-function-url-config --function-name "$FN" --auth-type NONE --query FunctionUrl >/dev/null
  fi
  url_permissions
  local url; url=$(lambda_q get-function-url-config --function-name "$FN" --query FunctionUrl)
  url=${url%/}
  local ws=""
  if [[ "$HAND" == on ]]; then export PLANQUE_HAND_KEY="$HAND_ALIAS"; fi
  if [[ "$RELAY" == on ]]; then
    wsapi_wire
    ws="$(wsapi_id).execute-api.$REGION.amazonaws.com/$WS_STAGE"
    export PLANQUE_CHROME_STEP_KEY="$STEP_ALIAS" PLANQUE_CHROME_WS_ENDPOINT="https://$ws"
  fi
  aws lambda update-function-configuration --function-name "$FN" --environment "$(function_env "$url")" \
    --query FunctionName >/dev/null
  aws lambda wait function-updated-v2 --function-name "$FN"
  if [[ -z "$FAKE" ]]; then settings_alike; fi
  # This code and these settings go live as one published version.
  if [[ -n "$LIVE" ]]; then echo "$LIVE: version $(publish_live)" >&2; fi
  # Its logs are kept 30 days, as KIFF's privacy page and DPA (Annex 4) say
  # a log group has no limit unless it is given one.
  aws logs create-log-group --log-group-name "/aws/lambda/$FN" >/dev/null 2>&1 || true
  aws logs put-retention-policy --log-group-name "/aws/lambda/$FN" --retention-in-days 30
  if [[ -z "$FAKE" ]]; then schedule; fi
  if [[ -z "$FAKE" && -n "${PLANQUE_ALERT_TOPIC:-}" ]]; then health_alarm; fi
  echo "$url"
  if [[ -n "$ws" ]]; then echo "wss://$ws"; fi
}

# health_alarm fires on one line of planque's log: it says each once, so an alarm on a count would never see it. The
# line names the app; the alarm only says there's one to read (internal/planque/app_health.go).
health_alarm() {
  [[ "${PLANQUE_ALERT_TOPIC:-}" == arn:aws:sns:* ]] || { echo "health-alarm needs PLANQUE_ALERT_TOPIC, the SNS topic it goes to" >&2; exit 2; }
  aws logs put-metric-filter --log-group-name "/aws/lambda/$FN" --filter-name "$NAME-app-health" \
    --filter-pattern '{ ($.msg = "an app is failing") || ($.msg = "an app works again") }' \
    --metric-transformations "metricName=$NAME-app-health,metricNamespace=$NAME,metricValue=1"
  aws cloudwatch put-metric-alarm --alarm-name "$NAME-app-health" --namespace "$NAME" --metric-name "$NAME-app-health" \
    --statistic Sum --period 60 --evaluation-periods 1 --threshold 1 --comparison-operator GreaterThanOrEqualToThreshold \
    --treat-missing-data notBreaching --alarm-actions "$PLANQUE_ALERT_TOPIC" \
    --alarm-description "An app began to fail for people, or works again. Read planque's log for every such line since the last alarm, not one: a second app within the minute sends nothing of its own"
  # The list of an account's connections, by the time planque says it took. A card waits 1.5 seconds for it before it does
  # without, so the alarm is on half of an hour's lists taking longer than that.
  aws logs put-metric-filter --log-group-name "/aws/lambda/$FN" --filter-name "$NAME-list-ms" \
    --filter-pattern "{ (\$.msg = \"the owner's list\") && (\$.ended IS FALSE) }" \
    --metric-transformations "metricName=$NAME-list-ms,metricNamespace=$NAME,metricValue=\$.list_ms"
  aws cloudwatch put-metric-alarm --alarm-name "$NAME-list-late" --namespace "$NAME" --metric-name "$NAME-list-ms" \
    --extended-statistic p50 --period 3600 --evaluation-periods 1 --threshold 1500 --comparison-operator GreaterThanThreshold \
    --treat-missing-data notBreaching --alarm-actions "$PLANQUE_ALERT_TOPIC" \
    --alarm-description "Half of an hour's lists of connections took longer than a card waits for one, so a card can stand without its Approve. planque's log says each list's records, and what of its time was the read"
  # Sign-ins whose person disconnected them, that nothing uses and that aren't given back yet. The hourly sweep says how many at
  # its end, and may go over them twice in one run, so an hour's figure is the lower one. One hour is a vendor that was away; two
  # in a row, or a sweep that says nothing, is somebody's to look at.
  aws logs put-metric-filter --log-group-name "/aws/lambda/$FN" --filter-name "$NAME-kept-waiting" \
    --filter-pattern '{ ($.msg = "sweep: kept sign-ins") && ($.waiting >= 0) }' \
    --metric-transformations "metricName=$NAME-kept-waiting,metricNamespace=$NAME,metricValue=\$.waiting"
  aws cloudwatch put-metric-alarm --alarm-name "$NAME-kept-waiting" --namespace "$NAME" --metric-name "$NAME-kept-waiting" \
    --statistic Minimum --period 3600 --evaluation-periods 2 --threshold 1 --comparison-operator GreaterThanOrEqualToThreshold \
    --treat-missing-data breaching --alarm-actions "$PLANQUE_ALERT_TOPIC" \
    --alarm-description "Two hours in a row, a sign-in that its person disconnected wasn't given back, or the hourly sweep said nothing. planque's log says how many, how many it didn't reach, and which vendors refused"
  # An app that's new on the provider's list. Each is open to everybody until a person has said that it holds its person's own
  # money (moneyAccounts), and the line is written once.
  aws logs put-metric-filter --log-group-name "/aws/lambda/$FN" --filter-name "$NAME-app-listed" \
    --filter-pattern '{ $.msg = "an app is newly listed, and nobody has judged it" }' \
    --metric-transformations "metricName=$NAME-app-listed,metricNamespace=$NAME,metricValue=1"
  aws cloudwatch put-metric-alarm --alarm-name "$NAME-app-listed" --namespace "$NAME" --metric-name "$NAME-app-listed" \
    --statistic Sum --period 60 --evaluation-periods 1 --threshold 1 --comparison-operator GreaterThanOrEqualToThreshold \
    --treat-missing-data notBreaching --alarm-actions "$PLANQUE_ALERT_TOPIC" \
    --alarm-description "The provider lists an app it didn't before, and people can connect it. Read planque's log for every such line since the last alarm, and say of each whether it's an account that holds its person's own money: those are named in moneyAccounts, and closed"
}

down() {
  if [[ -z "$FAKE" ]]; then
    aws cloudwatch delete-alarms --alarm-names "$NAME-app-health" "$NAME-list-late" "$NAME-kept-waiting" "$NAME-app-listed" 2>/dev/null || true
    aws scheduler delete-schedule --name "$NAME-sweep" 2>/dev/null || true
    aws scheduler delete-schedule --name "$NAME-sweep-cards" 2>/dev/null || true
    aws iam delete-role-policy --role-name "$NAME-scheduler" --policy-name "$NAME-scheduler" 2>/dev/null || true
    aws iam delete-role --role-name "$NAME-scheduler" 2>/dev/null || true
  fi
  aws lambda delete-function --function-name "$FN" >/dev/null 2>&1 || true
  aws iam delete-role-policy --role-name "$ROLE" --policy-name "$ROLE" 2>/dev/null || true
  aws iam delete-role --role-name "$ROLE" 2>/dev/null || true
  command aws --region "$REGION" logs delete-log-group --log-group-name "/aws/lambda/$FN" 2>/dev/null || true
  if [[ -z "$FAKE" || "$FAKE" == vendor ]]; then
    # planque's own table has deletion protection: it stays, unless a person
    # turns that off first (update-table --no-deletion-protection-enabled).
    aws dynamodb delete-table --table-name "$TABLE" --query TableDescription.TableName >/dev/null 2>&1 ||
      echo "kept table $TABLE (deletion protection is on, or it's gone already)" >&2
  fi
  if [[ -z "$FAKE" ]]; then
    local api; api=$(wsapi_id 2>/dev/null || true)
    if [[ -n "$api" ]]; then aws apigatewayv2 delete-api --api-id "$api"; fi
    local hand; hand=$(aws kms describe-key --key-id "$HAND_ALIAS" --query KeyMetadata.KeyId 2>/dev/null || true)
    if [[ -n "$hand" ]]; then
      aws kms delete-alias --alias-name "$HAND_ALIAS"
      aws kms schedule-key-deletion --key-id "$hand" --pending-window-in-days 7 --query KeyState >/dev/null
    fi
    local step; step=$(aws kms describe-key --key-id "$STEP_ALIAS" --query KeyMetadata.KeyId 2>/dev/null || true)
    if [[ -n "$step" ]]; then
      aws kms delete-alias --alias-name "$STEP_ALIAS"
      aws kms schedule-key-deletion --key-id "$step" --pending-window-in-days 7 --query KeyState >/dev/null
    fi
    local id; id=$(aws kms describe-key --key-id "$ALIAS" --query KeyMetadata.KeyId 2>/dev/null || true)
    if [[ -n "$id" ]]; then
      aws kms delete-alias --alias-name "$ALIAS"
      aws kms schedule-key-deletion --key-id "$id" --pending-window-in-days 7 --query KeyState >/dev/null
    fi
  fi
  echo "removed $FN"
}

# plan runs up with every call that writes held back (aws, above), and prints what they'd have moved.
plan() {
  PLAN=$(mktemp); export PLAN
  local rc
  set +e # its status is kept; in the subshell a read that fails still stops it
  (set -e; up) >/dev/null
  rc=$?
  set -e
  echo "up would make these calls, and none was made:"
  cat "$PLAN"; rm -f "$PLAN"
  if [[ $rc != 0 ]]; then echo "the plan stops here: what comes next needs something that isn't there yet" >&2; return 1; fi
}

case "${1:-}" in
  up) up ;;
  plan) plan ;;
  down) down ;;
  rollback) shift; rollback "$@" ;;
  hand-key) hand_key ;;
  health-alarm) health_alarm ;;
  *) echo "usage: $0 up|plan|down|hand-key|health-alarm|rollback [version] [--with-config] [--with-links]" >&2; exit 2 ;;
esac
