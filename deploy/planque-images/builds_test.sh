#!/usr/bin/env bash
# Tests that aws.sh finds a commit's build once the project has more than one page of them, against an AWS of its own (a script
# named aws on the PATH). It answers as the real one does: without --no-paginate the tool asks for the second page by itself, with the
# order beside the page's token, and CodeBuild refuses that. Nothing here reaches AWS.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fail=0
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
mkdir "$d/bin" "$d/tmp"
cat > "$d/bin/aws" <<'AWS'
#!/usr/bin/env python3
import glob, json, os, sys
args = sys.argv[1:]
def opt(name): return args[args.index(name) + 1] if name in args else ""
if args[:1] == ["--region"]: args = args[2:]
cmd, page, sha = " ".join(args[:2]), 100, "a" * 40
names = ("BROWSER", "PAY_TASK", "PAY_PROXY")
if cmd == "sts get-caller-identity": print("123456789012")
elif cmd == "codebuild list-builds-for-project":
    if os.environ.get("FAKE_DOWN"): sys.exit("aws: [ERROR]: ListBuildsForProject: the service is down")
    ids = ["planque-images:%d" % n for n in range(int(os.environ["FAKE_BUILDS"]), 0, -1)]
    if len(ids) > page and "--no-paginate" not in args:
        sys.exit("aws: [ERROR]: ListBuildsForProject: Sort order can't be specified when passing a nextToken.")
    ids = ids[:page][:int(opt("--query").split(":")[1].rstrip("]"))]
    print(json.dumps(ids) if opt("--output") == "json" else "\t".join(ids))
elif cmd == "codebuild batch-get-builds":
    ids = args[args.index("--ids") + 1:args.index("--output")]
    if len(ids) > 100: sys.exit("aws: [ERROR]: BatchGetBuilds: at most 100 ids")
    spec = open(glob.glob(os.environ["TMPDIR"] + "/*/spec")[0]).read()
    print(json.dumps({"builds": [{
        "id": i, "buildStatus": "SUCCEEDED", "endTime": "2026-12-28T04:%02d:00Z" % (59 - n % 60),
        "serviceRole": "arn:aws:iam::123456789012:role/planque-images-build", "source": {"type": "NO_SOURCE", "buildspec": spec},
        "environment": {"type": "ARM_CONTAINER", "image": "aws/codebuild/amazonlinux-aarch64-standard:3.0", "computeType": "BUILD_GENERAL1_LARGE",
                        "privilegedMode": True, "imagePullCredentialsType": "CODEBUILD",
                        "environmentVariables": [{"name": "SHA", "value": sha if n == 0 else "b" * 40, "type": "PLAINTEXT"}]},
        "cache": {"type": "NO_CACHE"},
        "exportedEnvironmentVariables": [{"name": "IMAGE_TAG", "value": sha + "-202652-b1"}] +
            [{"name": "DIGEST_" + x, "value": "sha256:" + "c" * 64} for x in names] +
            [{"name": "CHROMIUM_" + x, "value": "Chromium 156.0.8078.114"} for x in names[:2]]} for n, i in enumerate(ids)]}))
elif cmd == "ecr describe-images": print("sha256:" + "c" * 64)
elif cmd == "codebuild batch-get-projects": print("planque-images")
elif cmd == "iam get-role": print("{}")
else: sys.exit("unknown call: " + cmd)
AWS
chmod +x "$d/bin/aws"
run() { # <builds there are> <what to ask>
  local n=$1; shift
  FAKE_BUILDS=$n TMPDIR="$d/tmp" PATH="$d/bin:$PATH" bash "$here/aws.sh" "$@" 2>&1
}
says() { # <what's tested> <its output> <what it has to say>
  if [[ $2 == *"$3"* ]]; then echo "ok   $1"; else echo "FAIL $1: $2"; fail=1; fi
}
sha=$(printf 'a%.0s' {1..40})
for n in 3 100 101 250; do
  says "verify finds the commit's build among $n" "$(run "$n" verify "$sha" || true)" "planque-browser@sha256:$(printf 'c%.0s' {1..64}) chromium=Chromium_156.0.8078.114 build=planque-images:$n"
  says "status names the newest of $n" "$(run "$n" status || true)" "planque-images:$n"
done
says "verify with no build says so" "$(run 0 verify "$sha" || true)" "no build of planque-images yet"
says "status says when the builds can't be listed" "$(FAKE_DOWN=1 run 3 status || true)" "the builds couldn't be listed"
exit $fail
