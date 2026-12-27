package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Run the actual deployment functions against a synthetic AWS command. This
// verifies the generated policy/environment without touching an AWS account.
func TestDeploymentScopesManagedConnectorSecret(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	extract := func(name string) string {
		r := regexp.MustCompile(`(?ms)^` + name + `\(\) \{.*?^\}`)
		v := r.FindString(string(raw))
		if v == "" {
			t.Fatal("deployment function missing: " + name)
		}
		return v
	}
	for _, scenario := range []string{"enabled", "disabled", "fake", "wrong_region", "handoff", "browser", "kiff_events", "kiff_events_half", "pictures", "pictures_half", "pictures_kept", "switches_kept", "switches_given", "relay", "relay_kept", "relay_off", "rerun_kept", "rerun_off", "one_secret", "one_secret_kept", "one_secret_kept_events", "settings_unreadable", "probe_fails", "settings_garbled", "hands", "hands_kept", "hands_off", "hands_no_key"} {
		t.Run(scenario, func(t *testing.T) {
			script := `set -euo pipefail
REGION=eu-west-1 ACCOUNT=000000000000 ROLE=demo-lambda FN=demo TABLE=demo ALIAS=alias/demo FAKE=""
unset PLANQUE_DOOR_SECRET PLANQUE_DOOR_URL PLANQUE_KIFF_EVENT_URL PLANQUE_KIFF_EVENT_SECRET PLANQUE_DIGEST PLANQUE_WINDOW_REQUIRED PLANQUE_EVENT_URL PLANQUE_SIGNIN_READER_SHA256 PLANQUE_PUBLIC_URL PLANQUE_SECRET PLANQUE_PICTURES_URL PLANQUE_PICTURES_KEY
export PLANQUE_APP_RETURN=https://app.example/confirm
# A value from the function's settings must never be a process's argument,
# where a process list would show it.
python3() { case "$*" in *tok_never_an_argument*) echo "the token went to python3 as an argument" >&2; return 9;; esac; command python3 "$@"; }
export PLANQUE_COMPOSIO_SECRET=demo/connectors/composio
connector_arn=arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/connectors/composio-AbCdEf
current_env=null
aws() {
 case "$1 $2" in
 "iam get-role") return 0;;
 "lambda get-function")
  [[ -n "${probe_fails:-}" ]] && { echo "An error occurred (ThrottlingException)" >&2; return 1; }
  [[ "$current_env" == null ]] && { echo "An error occurred (ResourceNotFoundException) when calling the GetFunction operation" >&2; return 1; }
  echo demo;;
 "lambda get-function-configuration") [[ -z "${config_fails:-}" ]] && echo "$current_env";;
 "apigatewayv2 get-apis") echo abc123;;
 "kms describe-key")
  case "$*" in
   *hand-notes*) [[ -n "${no_hand_key:-}" ]] && { echo "An error occurred (NotFoundException)" >&2; return 1; }; echo arn:aws:kms:eu-west-1:000000000000:key/hand;;
   *) echo arn:aws:kms:eu-west-1:000000000000:key/demo;;
  esac;;
 "secretsmanager describe-secret")
  while [[ $# -gt 0 ]]; do
   if [[ "$1" == --secret-id ]]; then
    if [[ "$2" == demo/doors/handoff ]]; then echo arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/doors/handoff-ZyXwVu
    elif [[ "$2" == demo/kiff/events ]]; then echo arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/kiff/events-QrStUv
    elif [[ "$2" == demo/tafs/pictures ]]; then echo arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/tafs/pictures-PiCtUr
    elif [[ "$2" == demo/planque ]]; then echo arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/planque-PlNqUe
    else echo "$connector_arn"; fi
    return
   fi
   shift
  done
  return 1;;
 "iam put-role-policy")
  while [[ $# -gt 0 ]]; do
   if [[ "$1" == --policy-document ]]; then echo "$2";return;fi
   shift
  done
  return 1;;
 *) echo "unexpected deployment operation" >&2; return 1;;
 esac
}
`
			switch scenario {
			case "disabled":
				script += "unset PLANQUE_COMPOSIO_SECRET\n"
			case "fake":
				script += "FAKE=kiff\nexport FAKEKIFF_ENV='{}'\n"
			case "handoff":
				script += "export PLANQUE_DOOR_SECRET=demo/doors/handoff\nexport PLANQUE_DOOR_URL=https://receiver.example/v1/doors/planque\n"
			case "browser":
				script += `current_env='{"PLANQUE_BROWSER_URL":"http://worker.demo.internal:8787","PLANQUE_BROWSER_KEY":"k","PLANQUE_STALE":"x"}'` + "\n"
			case "kiff_events":
				script += "export PLANQUE_KIFF_EVENT_URL=https://api.example/v1/planque/refund-events PLANQUE_KIFF_EVENT_SECRET=demo/kiff/events\n"
			case "kiff_events_half":
				script += "export PLANQUE_KIFF_EVENT_URL=https://api.example/v1/planque/refund-events\n"
			case "pictures":
				script += "export PLANQUE_PICTURES_URL=https://tafs.example/v1/planque/pictures PLANQUE_PICTURES_KEY=demo/tafs/pictures\n"
			case "pictures_half":
				script += "export PLANQUE_PICTURES_URL=https://tafs.example/v1/planque/pictures\n"
			case "pictures_kept":
				// A bare rerun keeps tafs cloud's picture read, its key and its grant.
				script += `current_env='{"PLANQUE_PICTURES_URL":"https://tafs.example/v1/planque/pictures","PLANQUE_PICTURES_KEY":"demo/tafs/pictures"}'` + "\n"
			case "switches_kept":
				script += `current_env='{"PLANQUE_DIGEST":"v2","PLANQUE_WINDOW_REQUIRED":"true"}'` + "\n"
			case "switches_given":
				script += `current_env='{"PLANQUE_DIGEST":"v2","PLANQUE_WINDOW_REQUIRED":"true"}'` + "\nexport PLANQUE_DIGEST=v1\n"
			case "relay":
				// As up() exports them once the key and the API are there.
				script += "RELAY=on\nexport PLANQUE_CHROME_RELAY=on PLANQUE_CHROME_STEP_KEY=alias/demo-chrome-steps PLANQUE_CHROME_WS_ENDPOINT=https://abc123.execute-api.eu-west-1.amazonaws.com/v1\nWS_STAGE=v1 STEP_ALIAS=alias/demo-chrome-steps WSAPI=demo-chrome\n" + extract("wsapi_id") + "\n"
			case "relay_kept", "relay_off":
				script += `current_env='{"PLANQUE_CHROME_STEP_KEY":"alias/demo-chrome-steps","PLANQUE_CHROME_WS_ENDPOINT":"https://abc123.execute-api.eu-west-1.amazonaws.com/v1"}'` + "\n"
				if scenario == "relay_off" {
					script += "RELAY=off\nexport PLANQUE_CHROME_RELAY=off\n"
				}
			case "rerun_kept", "rerun_off":
				// A bare rerun: nothing given, everything on the function.
				script += `current_env='{"PLANQUE_COMPOSIO_SECRET":"demo/connectors/composio","PLANQUE_DOOR_SECRET":"demo/doors/handoff","PLANQUE_DOOR_URL":"https://receiver.example/v1/doors/planque","PLANQUE_KIFF_EVENT_URL":"https://api.example/v1/planque/refund-events","PLANQUE_KIFF_EVENT_SECRET":"demo/kiff/events","PLANQUE_BASE_URL":"https://planque.example","PLANQUE_PROOF_STATE_TOKEN":"tok_never_an_argument"}'` + "\nunset PLANQUE_APP_RETURN PLANQUE_COMPOSIO_SECRET\n"
				if scenario == "rerun_off" {
					script += "export PLANQUE_COMPOSIO_SECRET=off\n"
				}
			case "one_secret":
				// The one secret stands in for KIFF's event secret beside its URL.
				script += "export PLANQUE_SECRET=demo/planque PLANQUE_KIFF_EVENT_URL=https://api.example/v1/planque/refund-events\n"
			case "one_secret_kept", "one_secret_kept_events":
				script += `current_env='{"PLANQUE_SECRET":"demo/planque"}'` + "\n"
				if scenario == "one_secret_kept_events" {
					// Kept, it's the one checked: KIFF's URL needs no event secret of its own.
					script += "export PLANQUE_KIFF_EVENT_URL=https://api.example/v1/planque/refund-events\n"
				}
			case "settings_unreadable":
				// The function is there, but its settings can't be read.
				script += `current_env='{"PLANQUE_COMPOSIO_SECRET":"demo/connectors/composio"}'` + "\nconfig_fails=1\nunset PLANQUE_COMPOSIO_SECRET\n"
			case "probe_fails":
				// Whether the function is there can't be told: not "missing".
				script += `current_env='{"PLANQUE_COMPOSIO_SECRET":"demo/connectors/composio"}'` + "\nprobe_fails=1\nunset PLANQUE_COMPOSIO_SECRET\n"
			case "settings_garbled":
				script += "current_env='not json'\nunset PLANQUE_COMPOSIO_SECRET\n"
			case "wrong_region":
				script += "connector_arn=arn:aws:secretsmanager:us-east-1:000000000000:secret:other\n"
			case "hands", "hands_no_key":
				// As up() exports them once hand-key made the key and tafs cloud's URL is given.
				script += "HAND=on HAND_ALIAS=alias/demo-hand-notes\nexport PLANQUE_HAND_KEY=alias/demo-hand-notes PLANQUE_HANDS_URL=https://tafs.example/v1/planque/hands\n"
				if scenario == "hands_no_key" {
					script += "no_hand_key=1\n"
				}
			case "hands_kept", "hands_off":
				script += `current_env='{"PLANQUE_HAND_KEY":"alias/demo-hand-notes","PLANQUE_HANDS_URL":"https://tafs.example/v1/planque/hands"}'` + "\nHAND_ALIAS=alias/demo-hand-notes\n"
				if scenario == "hands_off" {
					script += "HAND=off\nexport PLANQUE_HANDS_URL=off\n"
				}
			}
			script += extract("secret_settings") + "\n" + extract("kept_settings") + "\n" + extract("role") + "\n" + extract("function_env") + "\n"
			if scenario != "fake" {
				script += "kept_settings\n"
			}
			script += "role\nfunction_env https://lambda.example\n"
			out, err := exec.Command(bash, "-c", script).CombinedOutput()
			if scenario == "wrong_region" {
				if err == nil || strings.Contains(string(out), `"Statement"`) {
					t.Fatal("an unresolved or foreign secret was allowed")
				}
				return
			}
			// Settings that can't be read stop the run before anything is
			// written: read as none, it would drop every one.
			if scenario == "settings_unreadable" || scenario == "probe_fails" || scenario == "settings_garbled" {
				if err == nil || strings.Contains(string(out), `"Statement"`) || !strings.Contains(string(out), "nothing was changed") {
					t.Fatalf("an unreadable function went on: %s", out)
				}
				return
			}
			// KIFF's receiver without its secret, or the other way round, is
			// refused before any policy is written.
			// Notes on with no hand key: refused before any policy is written.
			if scenario == "hands_no_key" {
				if err == nil || strings.Contains(string(out), `"Statement"`) || !strings.Contains(string(out), "hand-key first") {
					t.Fatalf("notes went on without the hand key: %s", out)
				}
				return
			}
			if scenario == "kiff_events_half" || scenario == "pictures_half" {
				if err == nil || strings.Contains(string(out), `"Statement"`) || !strings.Contains(string(out), "go together") {
					t.Fatalf("half of KIFF's event settings was deployed: %s", out)
				}
				return
			}
			if err != nil {
				t.Fatalf("deployment configuration failed: %v", err)
			}
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) != 2 {
				t.Fatal("unexpected deployment output")
			}
			var policy struct {
				Statement []struct {
					Action   []string
					Resource string
				}
			}
			if json.Unmarshal([]byte(lines[0]), &policy) != nil {
				t.Fatal("invalid IAM policy")
			}
			granted, apps, signs, posts, hands := 0, 0, 0, 0, 0
			for _, stmt := range policy.Statement {
				for _, action := range stmt.Action {
					// The Chrome relay: sign with its own key, post to and drop
					// the API's connections in stage v1, nothing wider.
					switch {
					case (action == "kms:Sign" || action == "kms:GetPublicKey") && stmt.Resource == "arn:aws:kms:eu-west-1:000000000000:key/hand":
						// Hand notes: sign with the hand key, read its public half, nothing else.
						if len(stmt.Action) != 2 {
							t.Fatalf("the hand key's grant is wider than signing: %v", stmt)
						}
						hands++
					case action == "kms:Sign" || action == "kms:GetPublicKey":
						if stmt.Resource != "arn:aws:kms:eu-west-1:000000000000:key/demo" || len(stmt.Action) != 2 {
							t.Fatalf("the step key's grant is wider than the key: %v", stmt)
						}
						signs++
					case strings.HasPrefix(action, "execute-api:"):
						if action != "execute-api:ManageConnections" || stmt.Resource != "arn:aws:execute-api:eu-west-1:000000000000:abc123/v1/*/@connections/*" {
							t.Fatalf("the WebSocket API's grant is wider than its connections: %v", stmt)
						}
						posts++
					}
					if strings.HasPrefix(action, "secretsmanager:") {
						// KIFF's own OAuth clients: one secret per app, under
						// planque/apps/ alone, never wider; counted apart.
						if action == "secretsmanager:GetSecretValue" && stmt.Resource == "arn:aws:secretsmanager:eu-west-1:000000000000:secret:planque/apps/*" {
							apps++
							continue
						}
						granted++
						if action != "secretsmanager:GetSecretValue" || (stmt.Resource != "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/connectors/composio-AbCdEf" &&
							!(scenario == "handoff" && stmt.Resource == "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/doors/handoff-ZyXwVu") &&
							!((scenario == "kiff_events" || strings.HasPrefix(scenario, "rerun_")) && stmt.Resource == "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/kiff/events-QrStUv") &&
							!(strings.HasPrefix(scenario, "rerun_") && stmt.Resource == "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/doors/handoff-ZyXwVu") &&
							!(strings.HasPrefix(scenario, "one_secret") && stmt.Resource == "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/planque-PlNqUe") &&
							!(strings.HasPrefix(scenario, "pictures") && stmt.Resource == "arn:aws:secretsmanager:eu-west-1:000000000000:secret:demo/tafs/pictures-PiCtUr")) {
							t.Fatal("secret permission was broader than the exact configured resource")
						}
					}
				}
			}
			var env struct{ Variables map[string]string }
			if json.Unmarshal([]byte(lines[1]), &env) != nil {
				t.Fatal("invalid Lambda environment")
			}
			// The apps' clients are readable, under planque/apps/ alone, exactly
			// when the apps' secret prefix is set; a real deployment sets it.
			if prefix := env.Variables["PLANQUE_APP_SECRET_PREFIX"]; (prefix != "") != (apps == 1) || apps > 1 ||
				prefix != "" && (prefix != "planque/apps/" || env.Variables["PLANQUE_APPS_FILE"] != "/var/task/apps.json") {
				t.Fatalf("the apps' secret prefix %q and %d statements reading it don't go together", prefix, apps)
			}
			if scenario == "enabled" && apps != 1 {
				t.Fatal("a real deployment can't read its apps' clients")
			}
			if scenario == "browser" {
				if env.Variables["PLANQUE_BROWSER_URL"] != "http://worker.demo.internal:8787" || env.Variables["PLANQUE_BROWSER_KEY"] != "k" || env.Variables["PLANQUE_STALE"] != "" {
					t.Fatal("the browser worker's settings weren't kept as they were, or something else was")
				}
			} else if env.Variables["PLANQUE_BROWSER_URL"] != "" || env.Variables["PLANQUE_BROWSER_KEY"] != "" {
				t.Fatal("browser settings appeared from nowhere")
			}
			// A rerun keeps planque's switches as they are; one given wins.
			switch want := [2]string{env.Variables["PLANQUE_DIGEST"], env.Variables["PLANQUE_WINDOW_REQUIRED"]}; scenario {
			case "switches_kept":
				if want != [2]string{"v2", "true"} {
					t.Fatalf("a rerun turned a switch off: %v", want)
				}
			case "switches_given":
				if want != [2]string{"v1", "true"} {
					t.Fatalf("a switch given wasn't taken, or the other wasn't kept: %v", want)
				}
			default:
				if want != [2]string{} {
					t.Fatalf("a switch appeared from nowhere: %v", want)
				}
			}
			// The relay's grants and settings are there exactly when it's on, and a
			// rerun without PLANQUE_CHROME_RELAY keeps its settings.
			relayEnv := [2]string{env.Variables["PLANQUE_CHROME_STEP_KEY"], env.Variables["PLANQUE_CHROME_WS_ENDPOINT"]}
			wantEnv := [2]string{"alias/demo-chrome-steps", "https://abc123.execute-api.eu-west-1.amazonaws.com/v1"}
			switch scenario {
			case "relay":
				if signs != 2 || posts != 1 || relayEnv != wantEnv {
					t.Fatalf("the relay wasn't granted or configured: %d %d %v", signs, posts, relayEnv)
				}
			case "relay_kept":
				if signs != 0 || posts != 0 || relayEnv != wantEnv {
					t.Fatalf("a rerun dropped the relay's settings or granted it: %v", relayEnv)
				}
			default:
				if signs != 0 || posts != 0 || relayEnv != [2]string{} {
					t.Fatalf("the relay appeared from nowhere, or off kept it: %d %d %v", signs, posts, relayEnv)
				}
			}
			// Hand notes: granted and configured exactly when on; a rerun keeps
			// both settings; off drops both.
			handEnv := [2]string{env.Variables["PLANQUE_HAND_KEY"], env.Variables["PLANQUE_HANDS_URL"]}
			wantHands := [2]string{"alias/demo-hand-notes", "https://tafs.example/v1/planque/hands"}
			switch scenario {
			case "hands":
				if hands != 2 || handEnv != wantHands {
					t.Fatalf("hand notes weren't granted or configured: %d %v", hands, handEnv)
				}
			case "hands_kept":
				if hands != 0 || handEnv != wantHands {
					t.Fatalf("a rerun dropped the hand notes' settings or granted them: %d %v", hands, handEnv)
				}
			default:
				if hands != 0 || handEnv != [2]string{} {
					t.Fatalf("hand notes appeared from nowhere, or off kept them: %d %v", hands, handEnv)
				}
			}
			// A bare rerun keeps every setting and its grant, and planque's
			// public address; "off" turns one off, with its grant.
			if strings.HasPrefix(scenario, "rerun_") {
				want := map[string]string{"PLANQUE_DOOR_SECRET": "demo/doors/handoff", "PLANQUE_DOOR_URL": "https://receiver.example/v1/doors/planque",
					"PLANQUE_KIFF_EVENT_URL": "https://api.example/v1/planque/refund-events", "PLANQUE_KIFF_EVENT_SECRET": "demo/kiff/events",
					"PLANQUE_BASE_URL": "https://planque.example", "PLANQUE_COMPOSIO_SECRET": "demo/connectors/composio"}
				grants := 3
				if scenario == "rerun_off" {
					want["PLANQUE_COMPOSIO_SECRET"], grants = "", 2
				}
				for k, v := range want {
					if env.Variables[k] != v {
						t.Errorf("%s: %q, want %q", k, env.Variables[k], v)
					}
				}
				if granted != grants {
					t.Fatalf("%d secret grants, want %d", granted, grants)
				}
				return
			}
			// tafs cloud's picture read and its key's one exact read, given or
			// kept; nowhere else.
			if strings.HasPrefix(scenario, "pictures") {
				if granted != 2 || env.Variables["PLANQUE_PICTURES_URL"] != "https://tafs.example/v1/planque/pictures" || env.Variables["PLANQUE_PICTURES_KEY"] != "demo/tafs/pictures" {
					t.Fatalf("the picture read or its key's one grant wasn't configured: %d grants, %v", granted, env.Variables)
				}
			} else if env.Variables["PLANQUE_PICTURES_URL"] != "" || env.Variables["PLANQUE_PICTURES_KEY"] != "" {
				t.Fatal("the picture read appeared from nowhere")
			}
			if scenario == "kiff_events" {
				// The connector's secret and KIFF's: two exact reads, nothing wider.
				if granted != 2 || env.Variables["PLANQUE_KIFF_EVENT_URL"] != "https://api.example/v1/planque/refund-events" || env.Variables["PLANQUE_KIFF_EVENT_SECRET"] != "demo/kiff/events" {
					t.Fatal("KIFF's event receiver or its one secret was not configured")
				}
			} else if scenario == "one_secret" || scenario == "one_secret_kept_events" {
				if env.Variables["PLANQUE_KIFF_EVENT_URL"] != "https://api.example/v1/planque/refund-events" || env.Variables["PLANQUE_KIFF_EVENT_SECRET"] != "" {
					t.Fatal("KIFF's event receiver with the one secret was not configured")
				}
			} else if env.Variables["PLANQUE_KIFF_EVENT_URL"] != "" || env.Variables["PLANQUE_KIFF_EVENT_SECRET"] != "" {
				t.Fatal("KIFF's event settings appeared from nowhere")
			}
			// The one secret: given or kept, its exact read beside the
			// connector's, and named in the function's settings.
			if strings.HasPrefix(scenario, "one_secret") {
				if granted != 2 || env.Variables["PLANQUE_SECRET"] != "demo/planque" {
					t.Fatalf("the one secret wasn't granted or kept: %d %q", granted, env.Variables["PLANQUE_SECRET"])
				}
				return
			} else if env.Variables["PLANQUE_SECRET"] != "" {
				t.Fatal("the one secret appeared from nowhere")
			}
			if scenario == "kiff_events" || strings.HasPrefix(scenario, "pictures") {
				// Checked above, with the connector's secret beside the other.
			} else if scenario == "handoff" {
				if granted != 2 || env.Variables["PLANQUE_DOOR_SECRET"] != "demo/doors/handoff" || env.Variables["PLANQUE_DOOR_URL"] != "https://receiver.example/v1/doors/planque" {
					t.Fatal("handoff secret or fixed receiver was not configured")
				}
			} else if scenario == "enabled" || scenario == "browser" || strings.HasPrefix(scenario, "switches_") || strings.HasPrefix(scenario, "relay") || strings.HasPrefix(scenario, "hands") {
				if granted != 1 || env.Variables["PLANQUE_COMPOSIO_SECRET"] != "demo/connectors/composio" {
					t.Fatal("managed connector was not configured")
				}
			} else if granted != 0 || env.Variables["PLANQUE_COMPOSIO_SECRET"] != "" {
				t.Fatal("secret access leaked into an unconfigured or fake deployment")
			}
		})
	}
}

// The table keeps point-in-time recovery on, whether this run creates it or
// finds it: a table rebuilt or changed by hand gets it back.
func TestDeploymentKeepsPointInTimeRecovery(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	raw, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile(`(?ms)^table\(\) \{.*?^\}`).FindString(string(raw))
	if table == "" {
		t.Fatal("deployment function missing: table")
	}
	// unavailable is how often a new table refuses recovery before it takes
	// it (ContinuousBackupsUnavailableException): a few times, then never.
	indexes := "1" // the live index is there, unless a case says otherwise
	building := 0  // how often it's still being built before it says ACTIVE
	runAs := func(exists bool, unavailable int, fake, protected string) (string, error) {
		found := "1"
		if exists {
			found = "0"
		}
		dir := t.TempDir()
		log := dir + "/calls"
		script := `set -euo pipefail
TABLE=demo PITR_RETRY_SECONDS=0 INDEX_RETRY_SECONDS=0 FAKE=` + fake + `
refusals=` + strconv.Itoa(unavailable) + `
aws() {
 echo "$*" >>` + log + `
 case "$1 $2" in
 "dynamodb describe-table")
  if [[ "$*" == *DeletionProtectionEnabled* ]]; then echo ` + protected + `; return 0; fi
  if [[ "$*" == *IndexStatus* ]]; then
   n=$(cat ` + dir + `/building 2>/dev/null || echo 0)
   if (( n < ` + strconv.Itoa(building) + ` )); then echo $((n+1)) >` + dir + `/building; echo CREATING; else echo ACTIVE; fi
   return 0
  fi
  if [[ "$*" == *GlobalSecondaryIndexes* ]]; then echo ` + indexes + `; return 0; fi
  return ` + found + `;;
 "dynamodb create-table"|"dynamodb wait"|"dynamodb update-time-to-live"|"dynamodb update-table") return 0;;
 "dynamodb update-continuous-backups")
  n=$(cat ` + dir + `/refused 2>/dev/null || echo 0)
  if (( n < refusals )); then echo $((n+1)) >` + dir + `/refused; return 254; fi
  return 0;;
 *) echo "unexpected deployment operation" >&2; return 1;;
 esac
}
` + table + "\ntable\n"
		out, err := exec.Command(bash, "-c", script).CombinedOutput()
		logged, _ := os.ReadFile(log)
		if err != nil {
			return string(logged), fmt.Errorf("%v: %s", err, out)
		}
		return string(logged), nil
	}
	run := func(exists bool, unavailable int) (string, error) { return runAs(exists, unavailable, "", "False") }
	for _, exists := range []bool{false, true} {
		calls, err := run(exists, 0)
		if err != nil {
			t.Fatalf("table (exists=%v) failed: %v", exists, err)
		}
		if !strings.Contains(calls, "dynamodb update-continuous-backups --table-name demo --point-in-time-recovery-specification PointInTimeRecoveryEnabled=true") {
			t.Fatalf("table (exists=%v) didn't ask for point-in-time recovery:\n%s", exists, calls)
		}
		if strings.Contains(calls, "create-table") == exists {
			t.Fatalf("table (exists=%v) created the table wrongly:\n%s", exists, calls)
		}
	}
	// Deletion protection: turned on when it's off, left alone when it's on,
	// and never asked of the fake vendor's test table.
	const protect = "dynamodb update-table --table-name demo --deletion-protection-enabled"
	for _, c := range []struct {
		fake, protected string
		want            bool
	}{{"", "False", true}, {"", "True", false}, {"vendor", "False", false}} {
		calls, err := runAs(true, 0, c.fake, c.protected)
		if err != nil {
			t.Fatalf("table (fake=%q protected=%s) failed: %v", c.fake, c.protected, err)
		}
		if strings.Contains(calls, protect) != c.want {
			t.Fatalf("table (fake=%q protected=%s) asked for deletion protection=%v, want %v:\n%s", c.fake, c.protected, !c.want, c.want, calls)
		}
	}
	// The live index: added when it's missing, left alone when it's there,
	// and never added to the fake vendor's test table.
	const index = `--global-secondary-index-updates [{"Create":{"IndexName":"live","KeySchema":[{"AttributeName":"live","KeyType":"HASH"}],"Projection":{"ProjectionType":"ALL"}}}]`
	for _, c := range []struct {
		indexes, fake string
		want          bool
	}{{"0", "", true}, {"1", "", false}, {"0", "vendor", false}} {
		indexes = c.indexes
		calls, err := runAs(true, 0, c.fake, "True")
		if err != nil {
			t.Fatalf("table (indexes=%s fake=%q) failed: %v", c.indexes, c.fake, err)
		}
		if strings.Contains(calls, index) != c.want {
			t.Fatalf("table (indexes=%s fake=%q) added the live index=%v, want %v:\n%s", c.indexes, c.fake, !c.want, c.want, calls)
		}
	}
	indexes = "1"
	// planque reads by that index alone: a deploy waits until it's built, goes no further when it never is, and never
	// asks it of the fake vendor's table.
	for _, c := range []struct {
		building, asked int
		fake            string
		goes            bool
	}{{0, 1, "", true}, {3, 4, "", true}, {1000, 120, "", false}, {1000, 0, "vendor", true}} {
		building = c.building
		calls, err := runAs(true, 0, c.fake, "True")
		if n := strings.Count(calls, "IndexStatus"); n != c.asked {
			t.Fatalf("an index built after %d looks (fake=%q) was asked for %d times, want %d", c.building, c.fake, n, c.asked)
		}
		if (err == nil) != c.goes || strings.Contains(calls, "update-continuous-backups") != c.goes {
			t.Fatalf("an index built after %d looks (fake=%q): the deploy went on=%v, want %v: %v", c.building, c.fake, !c.goes, c.goes, err)
		}
		if !c.goes && !strings.Contains(err.Error(), "isn't active yet (CREATING): nothing was deployed") {
			t.Fatalf("an index that's never built isn't named: %v", err)
		}
	}
	building = 0
	// A new table that refuses recovery for a moment still gets it, and the run goes on.
	calls, err := run(false, 2)
	if err != nil {
		t.Fatalf("a new table that refused recovery twice stopped the run: %v", err)
	}
	if n := strings.Count(calls, "update-continuous-backups"); n != 3 {
		t.Fatalf("recovery asked %d times, want 3 (two refusals, then taken):\n%s", n, calls)
	}
	// One that never takes it fails the run, so the deploy says so.
	if _, err := run(false, 100); err == nil {
		t.Fatal("a table that never took recovery let the run succeed")
	}
}

// Every PLANQUE_ setting the server reads is named by the deploy script, so
// a rerun neither drops nor forgets one. The ones left out run planque
// locally, or (PLANQUE_APP_SECRETS) need each secret granted, which the
// script doesn't do: it isn't set on the function.
func TestDeploymentNamesEverySettingTheServerReads(t *testing.T) {
	script, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	notByTheScript := map[string]bool{"PLANQUE_ADDR": true, "PLANQUE_LOCAL_KEY": true, "PLANQUE_APPS_FILE": true, "PLANQUE_APP_SECRETS": true}
	// Every file of the command, not main.go alone: a setting read through
	// a getenv passed in (buildConnectors) counts too.
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var src []byte
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src = append(src, b...)
	}
	for _, m := range regexp.MustCompile(`[Gg]etenv\("(PLANQUE_[A-Z_]+)"\)`).FindAllStringSubmatch(string(src), -1) {
		if !notByTheScript[m[1]] && !strings.Contains(string(script), `"`+m[1]+`"`) {
			t.Errorf("deploy/aws.sh doesn't name %s, so a rerun drops it", m[1])
		}
	}
}

// Every file a setting points planque at (/var/task/…) is in the function's
// bundle, both deploy/aws.sh's and the merge deploy's (ci.yml): a file one
// leaves out stops planque at start once the setting names it. The merge
// deploy's bundle without chrome-builds.txt did, on 21 Nov 2026, until its
// rollback put the previous code back.
func TestEveryBundleHoldsTheFilesTheSettingsName(t *testing.T) {
	script, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	ci, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	named := map[string]bool{}
	for _, m := range regexp.MustCompile(`"/var/task/([^"]+)"`).FindAllStringSubmatch(string(script), -1) {
		named[m[1]] = true
	}
	if !named["chrome-builds.txt"] || len(named) < 4 {
		t.Fatalf("read %v from deploy/aws.sh's settings, want its four files", named)
	}
	zipped := func(src []byte) map[string]bool {
		out := map[string]bool{}
		for _, m := range regexp.MustCompile(`zip -q function\.zip bootstrap ([^)\n]+)\)`).FindAllStringSubmatch(string(src), -1) {
			for _, f := range strings.Fields(m[1]) {
				out[f] = true
			}
		}
		return out
	}
	for name, bundle := range map[string]map[string]bool{"deploy/aws.sh": zipped(script), "ci.yml's deploy": zipped(ci)} {
		for f := range named {
			if !bundle[f] {
				t.Errorf("%s's bundle has no %s, which a setting names: planque wouldn't start", name, f)
			}
		}
	}
}

// Only main's newest commit deploys: the merge deploy checks main's head
// before it touches the function, and leaves it to the newer run when this
// commit is behind it. The deploy concurrency group serialises deploys but
// doesn't order them: on 25 Nov 2026, #417's run deployed after #418's, and
// 0.2.13's allow line went missing until it was rerun.
func TestOnlyMainsNewestCommitDeploys(t *testing.T) {
	ci, err := os.ReadFile("../../.github/workflows/ci.yml")
	if err != nil {
		t.Fatal(err)
	}
	s := string(ci)
	guard := strings.Index(s, `git merge-base --is-ancestor "$GITHUB_SHA" "$head"`)
	fetch := strings.Index(s, "git fetch --quiet --depth=200 origin main")
	update := strings.Index(s, "update-function-code")
	previous := strings.Index(s, "previous.zip")
	switch {
	case guard < 0 || fetch < 0:
		t.Fatal("ci.yml's deploy doesn't check that its commit is still main's newest")
	case update < 0 || previous < 0:
		t.Fatal("ci.yml's deploy step changed: read it again")
	case !(fetch < guard && guard < previous && guard < update):
		t.Fatal("the newest-commit check must come before the deploy touches the function")
	}
}

// deploy/aws.sh's url_policy_check reads a function's policy by what it
// grants: the public URL's two statements with their conditions, and no
// other way for anyone to invoke the function, whatever the action's case or
// wildcard. Run with the script's own bash and python3.
func TestTheURLPolicyIsCheckedByWhatItGrants(t *testing.T) {
	for _, tool := range []string{"bash", "python3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " isn't installed")
		}
	}
	raw, err := os.ReadFile("../../deploy/aws.sh")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	start := strings.Index(src, "\nurl_policy_check() {")
	end := strings.Index(src[start+1:], "\n}\n")
	if start < 0 || end < 0 {
		t.Fatal("deploy/aws.sh has no url_policy_check")
	}
	fn := src[start+1 : start+1+end+3]
	const (
		url    = `{"Sid":"url","Effect":"Allow","Principal":"*","Action":"lambda:InvokeFunctionUrl","Condition":{"StringEquals":{"lambda:FunctionUrlAuthType":"NONE"}}}`
		invoke = `{"Sid":"url-invoke","Effect":"Allow","Principal":"*","Action":"lambda:InvokeFunction","Condition":{"Bool":{"lambda:InvokedViaFunctionUrl":"true"}}}`
	)
	for _, c := range []struct {
		name, statements string
		ok               bool
	}{
		{"the two, as AWS writes them", url + "," + invoke, true},
		{"and API Gateway's own", url + "," + invoke + `,{"Sid":"ws","Effect":"Allow","Principal":{"Service":"apigateway.amazonaws.com"},"Action":"lambda:InvokeFunction"}`, true},
		{"and a read to anyone", url + "," + invoke + `,{"Sid":"x","Effect":"Allow","Principal":"*","Action":"lambda:GetFunction"}`, true},
		{"url-invoke without its condition", url + `,{"Sid":"url-invoke","Effect":"Allow","Principal":"*","Action":"lambda:InvokeFunction"}`, false},
		{"url-invoke missing", url, false},
		{"url for any auth type", `{"Sid":"url","Effect":"Allow","Principal":"*","Action":"lambda:InvokeFunctionUrl"},` + invoke, false},
		{"another invoke to anyone", url + "," + invoke + `,{"Sid":"x","Effect":"Allow","Principal":{"AWS":"*"},"Action":"lambda:InvokeFunction"}`, false},
		{"another in any case", url + "," + invoke + `,{"Sid":"x","Effect":"Allow","Principal":"*","Action":"Lambda:InvokeFunction"}`, false},
		{"another by wildcard", url + "," + invoke + `,{"Sid":"x","Effect":"Allow","Principal":"*","Action":"lambda:Invoke*"}`, false},
		{"another by lambda:* in a list", url + "," + invoke + `,{"Sid":"x","Effect":"Allow","Principal":{"AWS":["*"]},"Action":["s3:Get*","lambda:*"]}`, false},
		{"NotAction to anyone", url + "," + invoke + `,{"Sid":"x","Effect":"Allow","Principal":"*","NotAction":"lambda:DeleteFunction"}`, false},
		{"a second URL open to anyone (an IAM alias's)", url + "," + invoke + `,{"Sid":"pay","Effect":"Allow","Principal":"*","Action":"lambda:InvokeFunctionUrl","Condition":{"StringEquals":{"lambda:FunctionUrlAuthType":"AWS_IAM"}}}`, false},
		{"an IAM alias's URL for its role only", url + "," + invoke + `,{"Sid":"pay","Effect":"Allow","Principal":{"AWS":"arn:aws:iam::111122223333:role/planque-pay-task"},"Action":"lambda:InvokeFunctionUrl","Condition":{"StringEquals":{"lambda:FunctionUrlAuthType":"AWS_IAM"}}}`, true},
	} {
		cmd := exec.Command("bash", "-c", fn+"\nurl_policy_check")
		cmd.Stdin = strings.NewReader(`{"Version":"2012-10-17","Statement":[` + c.statements + `]}`)
		out, err := cmd.CombinedOutput()
		if (err == nil) != c.ok {
			t.Errorf("%s: passed=%v, want %v (%s)", c.name, err == nil, c.ok, strings.TrimSpace(string(out)))
		}
	}
}
