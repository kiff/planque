#!/usr/bin/env bash
# Tests weekly.sh roll, payroll and paycommit against an AWS of its own (a script named aws on the PATH): what's live after each way
# a roll can end. Nothing here reaches AWS.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail=0
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
mkdir "$d/bin"
printf '#!/bin/sh\nexit 0\n' > "$d/bin/sleep"
cat > "$d/bin/aws" <<'AWS'
#!/usr/bin/env python3
"""ECS and ECR as the two rolls meet them. State in $FAKE/state.json; FAKE_FAIL names what goes wrong."""
import json, os, sys, time
args, path, broken = sys.argv[1:], os.path.join(os.environ["FAKE"], "state.json"), os.environ.get("FAKE_FAIL", "")
st = json.load(open(path))
def opt(name): return args[args.index(name) + 1] if name in args else ""
if args[:1] == ["--region"]: args = args[2:]
cmd = " ".join(args[:2])
A = "arn:aws:ecs:eu-west-1:123456789012:task-definition/"
HOST = "123456789012.dkr.ecr.eu-west-1.amazonaws.com/"
def out(x): print(x if isinstance(x, str) else json.dumps(x))
def newest(family): return max((int(r) for r in st["defs"].get(family, {})), default=0)
def paying(look=False):
    """Whether a payment is under way: for two looks when it ends, always when it doesn't."""
    if look: st["looks"] += 1
    return {"paying": st["looks"] <= 2, "paying on": True}.get(os.environ.get("FAKE_PAYING", ""), False)
def pays(state):
    """The pay tasks ECS lists: the one of FAKE_PAYING, one that ended long ago, and one begun as the old proxy stops."""
    now = time.time()
    old = [{"taskArn": "arn:x/pay-old", "createdAt": now - 1800, "s": "STOPPED"}]
    late = [{"taskArn": "arn:x/pay-late", "createdAt": now, "s": "RUNNING"}] if os.environ.get("FAKE_PAYING") == "late" and st["stopped"] else []
    return [t for t in old + late if t["s"] == state]
def end(service, gone):
    if service == "payproxy" and gone and paying(): st["cut"] = True
    st["tasks"][service] = [t for t in st["tasks"][service] if t not in gone]
if cmd == broken: sys.exit(254)
if cmd == "sts get-caller-identity": out("123456789012")
elif cmd == "ec2 describe-subnets": out("subnet-0a1b")
elif cmd == "ec2 describe-security-groups": out("sg-0a1b")
elif cmd == "ecr batch-get-image":
    g = opt("--image-ids").split("=")[1]
    out({"images": [{"imageId": {"imageDigest": g}, "imageManifest": "{}", "imageManifestMediaType": "m"}]})
elif cmd == "ecr put-image": st["live"].append(opt("--repository-name"))
elif cmd == "ecr describe-images": out({"imageDetails": [{"imageTags": ["live-20261227T000000Z", "c" * 40 + "-202652-b7"]}]})
elif cmd == "ecs describe-task-definition":
    f, _, r = opt("--task-definition").split("/")[-1].partition(":")
    td = st["defs"][f][r or str(newest(f))]
    out(td["containerDefinitions"][0]["image"] if opt("--query") else {"taskDefinition": dict(td, revision=1, status="ACTIVE")})
elif cmd == "ecs register-task-definition":
    td = json.load(open(opt("--cli-input-json")[7:])); r = str(max(st["last"].get(td["family"], 0), newest(td["family"])) + 1)
    st["defs"].setdefault(td["family"], {})[r] = td; st["last"][td["family"]] = int(r); out(A + td["family"] + ":" + r)
elif cmd == "ecs update-service":
    n, arn = opt("--service"), opt("--task-definition"); st["services"][n] = arn; st["n"] += 1
    if broken != "rollout" or arn.endswith((":24", ":68")): st["tasks"][n].append({"id": "%s-%d" % (n, st["n"]), "arn": arn})
    end(n, [t for t in st["tasks"][n] if t["arn"] != arn and not t.get("kept")]); out("ACTIVE")
elif cmd == "ecs update-task-protection":
    for t in st["tasks"]["payproxy"]: t["kept"] = t["id"] in args
    out("1" if broken == "protection" else "0")
elif cmd == "ecs stop-task":
    st["stopped"] = True
    end("payproxy", [t for t in st["tasks"]["payproxy"] if t["id"] == opt("--task")]); out("STOPPED")
elif cmd == "ecs describe-services":
    n = opt("--services"); arn = st["services"][n]
    others = [t for t in st["tasks"][n] if t["arn"] != arn]
    out({"services": [{"serviceName": n, "status": "ACTIVE", "desiredCount": 1, "taskDefinition": arn, "deployments": [
        {"status": "PRIMARY", "taskDefinition": arn, "desiredCount": 1, "runningCount": min(1, len(st["tasks"][n]) - len(others)),
         "rolloutState": "FAILED" if broken == "rollout" and not arn.endswith((":24", ":68")) else "COMPLETED"}] +
        [{"status": "ACTIVE", "taskDefinition": t["arn"], "desiredCount": 0, "runningCount": 1} for t in others]}]})
elif cmd == "ecs list-tasks" and opt("--family") and opt("--query").startswith("length"): out("1" if paying(look=True) else "0")
elif cmd == "ecs list-tasks" and opt("--family"):
    if broken == "begun": sys.exit(254)
    out(" ".join(t["taskArn"] for t in pays(opt("--desired-status"))) or "None")
elif cmd == "ecs describe-tasks" and "arn:x/pay-old" in args: out({"tasks": [t for t in pays("STOPPED") + pays("RUNNING") if t["taskArn"] in args]})
elif cmd == "ecs list-tasks": out(" ".join(t["id"] for t in st["tasks"][opt("--service-name")]) or "None")
elif cmd == "ecs run-task": st["checked"] = opt("--task-definition"); out("arn:aws:ecs:eu-west-1:123456789012:task/planque-pay/check")
elif cmd == "ecs describe-tasks":
    check = opt("--tasks").endswith("check"); found = []
    for arn in [st["checked"]] if check else [t["arn"] for s in st["tasks"].values() for t in s if t["id"] in args]:
        f, _, r = arn.split("/")[-1].partition(":"); c = st["defs"][f][r]["containerDefinitions"][0]
        k = {"name": c["name"], "imageDigest": c["image"].split("@")[1]}
        if check: k["exitCode"] = 1 if broken == "check" else 0
        found.append({"taskDefinitionArn": arn, "lastStatus": "STOPPED" if check else "RUNNING", "containers": [k]})
    out({"tasks": found})
elif cmd == "ecs wait": pass
elif cmd in ("iam get-role", "iam get-open-id-connect-provider"): out("{}")
elif cmd == "iam update-assume-role-policy":
    s = json.loads(opt("--policy-document"))["Statement"][0]["Condition"]["StringEquals"]
    st.setdefault("trusts", {})[opt("--role-name")] = [v for k, v in s.items() if k.endswith(":sub")][0]
elif cmd == "iam put-role-policy": st.setdefault("policies", {})[opt("--role-name")] = json.loads(opt("--policy-document"))
else: sys.stderr.write("no answer for: %s\n" % cmd); sys.exit(2)
json.dump(st, open(path, "w"))
AWS
# planque's /healthz: the worker's commit is the one its service's image was built from, as the test names them.
cat > "$d/bin/curl" <<'CURL'
#!/usr/bin/env python3
import json, os
s = json.load(open(os.path.join(os.environ["FAKE"], "state.json"))); r = s["services"]["worker"].rsplit(":", 1)[1]
new = s["defs"]["planque-browser"][r]["containerDefinitions"][0]["image"].endswith("d" * 64)
print(json.dumps({"browser": "current", "browser_commit": ("1" if new and os.environ.get("FAKE_FAIL") != "healthz" else "9") * 40}))
CURL
chmod +x "$d/bin/aws" "$d/bin/sleep" "$d/bin/curl"

old_task=sha256:$(printf 'a%.0s' {1..64}) old_proxy=sha256:$(printf 'b%.0s' {1..64})
new_task=sha256:$(printf 'd%.0s' {1..64}) new_proxy=sha256:$(printf 'e%.0s' {1..64})
sha=$(printf '1%.0s' {1..40})
fresh() {
	python3 - "$d/state.json" "$old_task" "$old_proxy" <<'PY'
import json, sys
def td(family, repo, name, role, digest):
    own = {"taskRoleArn": "arn:aws:iam::123456789012:role/" + role} if role else {}
    return {"family": family, **own, "executionRoleArn": "arn:aws:iam::123456789012:role/planque-%s-exec" % ("pay" if role else "browser"),
            "cpu": "1024", "containerDefinitions": [{"name": name, "image": "123456789012.dkr.ecr.eu-west-1.amazonaws.com/%s@%s" % (repo, digest),
                                                     "environment": [{"name": "PAY_DEADLINE", "value": "4m"}]}]}
json.dump({"defs": {"planque-pay": {"22": td("planque-pay", "planque-pay-task", "pay", "planque-pay-task", sys.argv[2])},
                    "planque-pay-proxy": {"24": td("planque-pay-proxy", "planque-pay-proxy", "payproxy", "planque-pay-proxy", sys.argv[3])},
                    "planque-browser": {"68": td("planque-browser", "planque-browser", "worker", None, sys.argv[2])}},
           "last": {"planque-pay": 22, "planque-pay-proxy": 24, "planque-browser": 68}, "live": [], "checked": "", "n": 0, "looks": 0, "cut": False, "stopped": False,
           "tasks": {"payproxy": [{"id": "payproxy-0", "arn": "arn:aws:ecs:eu-west-1:123456789012:task-definition/planque-pay-proxy:24"}],
                     "worker": [{"id": "worker-0", "arn": "arn:aws:ecs:eu-west-1:123456789012:task-definition/planque-browser:68"}]},
           "services": {"payproxy": "arn:aws:ecs:eu-west-1:123456789012:task-definition/planque-pay-proxy:24",
                        "worker": "arn:aws:ecs:eu-west-1:123456789012:task-definition/planque-browser:68"}}, open(sys.argv[1], "w"))
PY
}
# state: the image of the pay task's newest revision, and the ones its proxy's service and the worker's run, by their first letter.
state() {
	python3 - "$d/state.json" <<'PY'
import json, sys
s = json.load(open(sys.argv[1])); t = s["defs"]["planque-pay"]
of = lambda family, service: s["defs"][family][s["services"][service].rsplit(":", 1)[1]]
f = lambda x: x["containerDefinitions"][0]["image"].split("sha256:")[1][0]
print("task=" + f(t[max(t, key=int)]), "proxy=" + f(of("planque-pay-proxy", "payproxy")), "worker=" + f(of("planque-browser", "worker")) + (" A PAYMENT WAS CUT" if s["cut"] else ""))
PY
}
# want <name> <what goes wrong> <passes|refused> <state after> [roll]
want() {
	local got=passes after
	local run=(payroll "$sha" "$new_task" "$new_proxy")
	if [[ "${5:-}" == roll ]]; then run=(roll "$sha" "$new_task"); fi
	fresh
	FAKE=$d FAKE_FAIL=$2 FAKE_PAYING=${FAKE_PAYING:-} PATH="$d/bin:$PATH" bash "$here/weekly.sh" "${run[@]}" > "$d/out" 2>&1 || got=refused
	after=$(state)
	if [[ "$got $after" != "$3 $4" ]]; then echo "FAIL $1: $got, $after; want $3, $4"; sed 's/^/     /' "$d/out"; fail=1; else echo "ok   $1"; fi
	# GitHub hides the id from the line that names it to GitHub (add-mask) on; no other line may hold it.
	if grep -v '^::add-mask::' "$d/out" | grep -q 123456789012; then echo "FAIL $1: the account id is in what it printed"; fail=1; fi
}
export GITHUB_ACTIONS=true # as it runs there: its warnings, and the mask
want "both run the new images" "" passes "task=d proxy=e worker=a"
want "the pay network doesn't hold with them: both back" check refused "task=a proxy=b worker=a"
FAKE_PAYING=paying want "a payment under way ends first, and nothing cuts it" "" passes "task=d proxy=e worker=a"
FAKE_PAYING=paying want "nothing cuts it when both go back either" check refused "task=a proxy=b worker=a"
FAKE_PAYING="paying on" want "payments on end: none is cut, and the pay task stays" "" refused "task=a proxy=b worker=a"
FAKE_PAYING=late want "a payment begun as the old proxy stops: the roll goes on" "" passes "task=d proxy=e worker=a"
if [[ "$(grep -c '^::warning::a payment began while the pay proxy was swapped: pay-late at ' "$d/out")" != 1 ]] || grep -q pay-old "$d/out"; then
	echo "FAIL the payment begun during the swap isn't named, or an older one is"; sed 's/^/     /' "$d/out"; fail=1
else echo "ok   and it's named, by its id and its time, and no older one"; fi
want "which payments began can't be read: said, and both back" begun refused "task=a proxy=b worker=a"
want "the running proxy can't be kept: nothing replaced" protection refused "task=a proxy=b worker=a"
want "the check can't be started: both back" "ecs run-task" refused "task=a proxy=b worker=a"
want "the proxy doesn't come up: both back" rollout refused "task=a proxy=b worker=a"
want "nothing can be registered: nothing changed" "ecs register-task-definition" refused "task=a proxy=b worker=a"
want "the image can't be kept: nothing changed" "ecr put-image" refused "task=a proxy=b worker=a"

want "the worker runs the new image, and the pay task as before" "" passes "task=a proxy=b worker=d" roll
want "the worker doesn't come up: back" rollout refused "task=a proxy=b worker=a" roll
want "planque doesn't see the new worker: back" healthz refused "task=a proxy=b worker=a" roll
want "the worker's revision can't be registered: nothing changed" "ecs register-task-definition" refused "task=a proxy=b worker=a" roll

fresh
got=$(FAKE=$d PATH="$d/bin:$PATH" bash "$here/weekly.sh" paycommit 2>/dev/null) || got=refused
if [[ "$got" != "$(printf 'c%.0s' {1..40})" ]]; then echo "FAIL the live pay task's commit: $got"; fail=1; else echo "ok   the live pay task's commit"; fi

# What the two roles that roll may do, and whose approval each trusts, as `roles` would write them: a new revision of their own families alone, and no way to
# take one away or to pass another part's role.
fresh
FAKE=$d PATH="$d/bin:$PATH" PLANQUE_IMAGES_APPLY=1 PLANQUE_IMAGES_OIDC_SUB=repo:kiff/planque:ref:refs/heads/main bash "$here/weekly.sh" roles >/dev/null 2>&1 || { echo "FAIL roles doesn't run"; fail=1; }
python3 - "$d/state.json" <<'PY' && echo "ok   each roll's role reaches its own part alone" || fail=1
import json, sys
state = json.load(open(sys.argv[1]))
p, trusts = state["policies"], state["trusts"]
def of(role, action):
    out = []
    for s in p[role]["Statement"]:
        if action in ([s["Action"]] if isinstance(s["Action"], str) else s["Action"]):
            out += [s["Resource"]] if isinstance(s["Resource"], str) else s["Resource"]
    return sorted(r.rsplit(":", 1)[-1] if ":role/" in r else r.split(":", 5)[-1] for r in out)
want = {("planque-pay-roll", "ecs:StopTask"): ["task/planque-pay/*"],
        ("planque-worker-roll", "ecs:RegisterTaskDefinition"): ["task-definition/planque-browser:*"],
        ("planque-worker-roll", "iam:PassRole"): ["role/planque-browser-exec"],
        ("planque-pay-roll", "ecs:RegisterTaskDefinition"): ["task-definition/planque-pay-check:*", "task-definition/planque-pay-proxy:*", "task-definition/planque-pay:*"],
        ("planque-pay-roll", "ecs:RunTask"): ["task-definition/planque-pay-check:*"],
        ("planque-pay-roll", "ecs:UpdateService"): ["service/planque-pay/payproxy"],
        ("planque-pay-roll", "iam:PassRole"): ["role/planque-pay-exec", "role/planque-pay-proxy", "role/planque-pay-task"]}
bad = ["%s %s: %s, want %s" % (*k, of(*k), v) for k, v in want.items() if of(*k) != v]
for role in p:
    bad += ["%s may %s" % (role, a) for a in ("ecs:DeregisterTaskDefinition", "secretsmanager:GetSecretValue", "ecs:*", "*") if of(role, a)]
for role, env in (("planque-worker-roll", "worker"), ("planque-pay-roll", "pay")):
    if trusts.get(role) != "repo:kiff/planque:environment:" + env: bad.append("%s trusts %s" % (role, trusts.get(role)))
for b in bad: print("FAIL", b)
sys.exit(bool(bad))
PY
exit $fail
