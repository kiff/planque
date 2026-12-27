"""weekly.py: the checks of the updates of the browser worker and the pay task (deploy/planque-images/weekly.sh), on what AWS
answered. [part] is worker (the default), pay-task or pay-proxy (PARTS).

  weekly.py build <batch-get-builds.json>                    "running", "succeeded", or exits with how it ended
  weekly.py scan <describe-image-scan-findings.json>         "wait", or "clean" with no critical finding, or exits
  weekly.py taskdef <describe-task-definition.json> <image> [part] [family]  the part's task definition with only its image changed,
                                                             as JSON for register-task-definition, or exits;
                                                             a family names it otherwise, for a check
  weekly.py up <describe-services.json> <taskdef> [part]     "wait", or "up" once that revision runs, beside others or not
  weekly.py service <describe-services.json> [part]          the part's service's task definition, or exits
  weekly.py rolled <describe-services.json> <taskdef> [part]  "wait", or "done" once the service runs that alone
  weekly.py tasks <describe-tasks.json> <taskdef> <digest> [part]  "ok" once every running task is that one, on that
                                                             image, "wait" while none runs
  weekly.py checked <describe-tasks.json> <taskdef> <digest>  "ok" when the pay task's network check ended well on that
                                                             revision and image, or exits
  weekly.py begun <describe-tasks.json> <epoch seconds>       the tasks created at or after then: each one's id and its time
  weekly.py commit <describe-images.json>                    the commit an image was built from, by its build's tag, or exits
  weekly.py image <describe-tasks.json>                      the one image digest the running tasks run, or exits
  weekly.py age <describe-images.json> <now, epoch seconds>  the image's age in days; exits 1 at 8 days or more
  weekly.py manifest <batch-get-image.json> <digest> <file>  writes that image's manifest to the file and prints its media
                                                             type, or exits
  weekly.py rollsub <main's sub> worker|pay                  the `sub` a roll's role trusts: its own environment's

It prints no account id and no ARN: what it prints is a state word, a digest, a count, or a refusal's reason.
"""
import json
import re
import sys
from datetime import datetime, timezone

# What a person approves a new image of, and the shape each has to have for its image alone to be changed. The pay task has no
# service: planque starts the newest revision of its family for each payment (deploy/pay/aws.sh).
PARTS = {
    "worker": {"what": "worker", "family": "planque-browser", "repository": "planque-browser", "container": "worker",
               "exec": "planque-browser-exec", "role": None, "cluster": "planque-browser", "service": "worker"},
    "pay-task": {"what": "pay task", "family": "planque-pay", "repository": "planque-pay-task", "container": "pay",
                 "exec": "planque-pay-exec", "role": "planque-pay-task", "cluster": "planque-pay", "service": None},
    "pay-proxy": {"what": "pay proxy", "family": "planque-pay-proxy", "repository": "planque-pay-proxy", "container": "payproxy",
                  "exec": "planque-pay-exec", "role": "planque-pay-proxy", "cluster": "planque-pay", "service": "payproxy"},
}
REPOSITORY = PARTS["worker"]["repository"]
MAX_DAYS = 8
# The roll's own environment (images.yml, roll): its role trusts that environment's token alone, so no job in another
# environment can take it, and the roll can take no other job's role.
ROLL_ENVIRONMENT = "worker"
# The pay task has an approval of its own: a yes to a browser image is never one to what pays.
PAY_ENVIRONMENT = "pay"
MAIN = ":ref:refs/heads/main"
# What register-task-definition takes back from describe-task-definition; the rest (its ARN, revision, status,
# who registered it and when, what it requires) is AWS's own record.
REGISTER_KEYS = ("family", "taskRoleArn", "executionRoleArn", "networkMode", "containerDefinitions", "volumes",
                 "placementConstraints", "requiresCompatibilities", "cpu", "memory", "pidMode", "ipcMode",
                 "proxyConfiguration", "inferenceAccelerators", "ephemeralStorage", "runtimePlatform")


class Refused(Exception):
    pass


def build(d):
    builds = d.get("builds") or []
    if len(builds) != 1:
        raise Refused("not one build: %d" % len(builds))
    status = builds[0].get("buildStatus")
    if status == "IN_PROGRESS":
        return "running"
    if status == "SUCCEEDED":
        return "succeeded"
    raise Refused("the build ended %s" % status)


def scan(d):
    status = (d.get("imageScanStatus") or {}).get("status")
    if status in ("IN_PROGRESS", "PENDING", None):
        return "wait"
    # COMPLETE is a basic scan's end; ACTIVE an enhanced scan's, which goes on as new findings are published.
    if status not in ("COMPLETE", "ACTIVE"):
        raise Refused("the image's scan is %s: no verdict, so no update" % status)
    counts = (d.get("imageScanFindings") or {}).get("findingSeverityCounts") or {}
    critical = int(counts.get("CRITICAL", 0))
    if critical:
        raise Refused("the image's scan has %d critical finding%s: no update" % (critical, "" if critical == 1 else "s"))
    return "clean"


def repository_of(image):
    """planque-browser for <host>/planque-browser@sha256:… or :<tag>; the host is checked by the caller."""
    name = image.split("/", 1)[1] if "/" in image else image
    return name.split("@", 1)[0].split(":", 1)[0]


def taskdef(d, image, part="worker", family=None):
    p = PARTS[part]
    td = d.get("taskDefinition") or {}
    if td.get("family") != p["family"]:
        raise Refused("the %s's task definition isn't the %s family" % (p["what"], p["family"]))
    if p["role"] is None and td.get("taskRoleArn"):
        raise Refused("the %s's task definition has a task role: it calls nothing in AWS, so that's a hand change" % p["what"])
    if p["role"] and not str(td.get("taskRoleArn", "")).endswith(":role/" + p["role"]):
        raise Refused("the %s's task definition runs with another task role than %s" % (p["what"], p["role"]))
    if not str(td.get("executionRoleArn", "")).endswith(":role/" + p["exec"]):
        raise Refused("the %s's task definition runs with another execution role than %s" % (p["what"], p["exec"]))
    containers = td.get("containerDefinitions") or []
    if [c.get("name") for c in containers] != [p["container"]]:
        raise Refused("the %s's task definition isn't one container named %s" % (p["what"], p["container"]))
    if containers[0].get("healthCheck"):
        raise Refused("the %s's container has a health check: ECS runs it beside what the container holds, for the worker Chromium "
                      "with the agent's seeds in its environment (deploy/browserworker/aws.sh), so that's a hand change" % p["what"])
    now = containers[0].get("image", "")
    if repository_of(image) != p["repository"] or "@sha256:" not in image:
        raise Refused("the new image isn't one of %s by its digest" % p["repository"])
    if repository_of(now) != p["repository"] or now.split("/", 1)[0] != image.split("/", 1)[0]:
        raise Refused("the %s runs an image from elsewhere than this account's %s" % (p["what"], p["repository"]))
    out = {k: td[k] for k in REGISTER_KEYS if td.get(k) not in (None, [], {})}
    out["containerDefinitions"] = [dict(containers[0], image=image)]
    if family:
        out["family"] = family
    return out


def service(d, part="worker"):
    p = PARTS[part]
    s = [x for x in d.get("services") or [] if p["service"] and x.get("serviceName") == p["service"]]
    if len(s) != 1 or s[0].get("status") != "ACTIVE":
        raise Refused("no active %s service in %s" % (p["service"], p["cluster"]))
    return s[0]


def primary_of(s, arn):
    """The service's primary deployment, which has to be that revision, and not failed."""
    primary = [x for x in s.get("deployments") or [] if x.get("status") == "PRIMARY"]
    if len(primary) != 1 or primary[0].get("taskDefinition") != arn:
        raise Refused("the service's primary deployment isn't the new task definition: someone else rolled it")
    if primary[0].get("rolloutState") == "FAILED":
        raise Refused("the rollout failed: %s" % primary[0].get("rolloutStateReason", "no reason given"))
    return primary[0]


def up(d, arn, part="worker"):
    s = service(d, part)
    primary = primary_of(s, arn)
    return "up" if primary.get("runningCount") == s.get("desiredCount") == primary.get("desiredCount") else "wait"


def rolled(d, arn, part="worker"):
    alone = len(service(d, part).get("deployments") or []) == 1
    return "done" if up(d, arn, part) == "up" and alone else "wait"


def running(d):
    tasks = [t for t in d.get("tasks") or [] if t.get("lastStatus") == "RUNNING"]
    if not tasks:
        raise Refused("no running task of the worker")
    return tasks


def digest_of(task, part="worker"):
    c = [x for x in task.get("containers") or [] if x.get("name") == PARTS[part]["container"]]
    return c[0].get("imageDigest", "") if len(c) == 1 else ""


def on(t, arn, digest, part):
    """Refuses a task that isn't on that revision and image."""
    if t.get("taskDefinitionArn") != arn:
        raise Refused("a task isn't on the new task definition")
    if digest_of(t, part) != digest:
        raise Refused("a task's image is %s, not %s" % (digest_of(t, part) or "unknown", digest))


def tasks(d, arn, digest, part="worker"):
    """Every running task is on the new revision and image. ECS says nothing of its health (UNKNOWN), since no part has a
    health check of its own (taskdef refuses one): whether the worker answers is planque's /healthz to say, which asks it, and
    whether the pay proxy does is the pay task's network check, which goes out through it."""
    if not any(t.get("lastStatus") == "RUNNING" for t in d.get("tasks") or []):
        return "wait"  # a task ends with its session, and the next one starts
    for t in running(d):
        on(t, arn, digest, part)
    return "ok"


def checked(d, arn, digest):
    """The pay task's network check (PAY_CHECK=network) ended, on that revision and image, and said that the network holds."""
    t = d.get("tasks") or []
    if len(t) != 1 or t[0].get("lastStatus") != "STOPPED":
        raise Refused("the network check didn't end: %s" % (t[0].get("lastStatus", "unknown") if len(t) == 1 else "%d tasks" % len(t)))
    on(t[0], arn, digest, "pay-task")
    code = [c.get("exitCode") for c in t[0].get("containers") or []]
    if code != [0]:
        raise Refused("the pay network doesn't hold with the new image (exit %s)" % (code[0] if len(code) == 1 and code[0] is not None else "unknown"))
    return "ok"


def begun(d, since):
    """The pay tasks created since then, oldest first: "<id> at <UTC time>". One whose time isn't said counts as begun, and so
    does one that ECS couldn't describe: neither may be passed over as if it weren't there."""
    out = []
    for t in d.get("tasks") or []:
        at = t.get("createdAt")
        if at is None or epoch(at) >= since:
            when = "a time ECS doesn't say" if at is None else datetime.fromtimestamp(epoch(at), timezone.utc).strftime("%H:%M:%SZ")
            out.append((0 if at is None else epoch(at), "%s at %s" % (str(t.get("taskArn", "")).rsplit("/", 1)[-1], when)))
    lost = [f for f in d.get("failures") or []]
    return [line for _, line in sorted(out)] + ["%s, which ECS couldn't describe" % str(f.get("arn", "")).rsplit("/", 1)[-1] for f in lost]


def commit(d):
    """The commit the image was built from: the build tags it <commit>-<year and week>-b<number> (aws.sh, buildspec)."""
    details = d.get("imageDetails") or []
    tags = [t for x in details for t in x.get("imageTags") or []]
    commits = {m[1] for m in (re.match(r"([0-9a-f]{40})-\d{6}-b\d+$", t) for t in tags) if m}
    if len(details) != 1 or len(commits) != 1:
        raise Refused("the live image doesn't say the one commit it was built from")
    return commits.pop()


def image(d):
    digests = {digest_of(t) for t in running(d)}
    if len(digests) != 1 or not next(iter(digests)).startswith("sha256:"):
        raise Refused("the running tasks don't run one image by its digest")
    return digests.pop()


def epoch(value):
    """A time as the CLI gives it: an ISO time, or seconds since the epoch."""
    if isinstance(value, (int, float)):
        return float(value)
    return datetime.fromisoformat(str(value).replace("Z", "+00:00")).astimezone(timezone.utc).timestamp()


def age(d, now):
    details = d.get("imageDetails") or []
    if len(details) != 1 or "imagePushedAt" not in details[0]:
        raise Refused("the live image isn't in %s" % REPOSITORY)
    days = (now - epoch(details[0]["imagePushedAt"])) / 86400
    return days


def roll_sub(main_sub, environment):
    """repo:kiff(@id)/planque(@id):environment:<one of the two>, from main's sub."""
    if environment not in (ROLL_ENVIRONMENT, PAY_ENVIRONMENT):
        raise Refused("no such roll environment")
    if not main_sub.endswith(MAIN):
        raise Refused("the sub isn't main's")
    return main_sub[: -len(MAIN)] + ":environment:" + environment


def manifest(answer, digest):
    """One image's (manifest, media type), from an answer asked by its digest. ECR lists the image once for each tag it
    has, so an image that was live before, or built with a tag, comes back several times. Every entry has to be that
    digest, with the same manifest: a tag put on it then names exactly that image."""
    images = answer.get("images") or []
    if answer.get("failures") or not images:
        raise Refused("no such image: " + json.dumps([f.get("failureCode") for f in answer.get("failures") or []]))
    if any((i.get("imageId") or {}).get("imageDigest") != digest for i in images):
        raise Refused("the answer names another image")
    if len({i.get("imageManifest") for i in images}) != 1 or not images[0].get("imageManifest"):
        raise Refused("the image's entries don't have one manifest")
    text = images[0]["imageManifest"]
    return text, images[0].get("imageManifestMediaType") or json.loads(text)["mediaType"]


def main(argv):
    cmd, args = argv[1], argv[2:]
    load = lambda p: json.load(open(p))
    try:
        if cmd == "build":
            print(build(load(args[0])))
        elif cmd == "scan":
            print(scan(load(args[0])))
        elif cmd == "taskdef":
            print(json.dumps(taskdef(load(args[0]), args[1], *args[2:4])))
        elif cmd == "service":
            print(service(load(args[0]), *args[1:2]).get("taskDefinition", ""))
        elif cmd == "up":
            print(up(load(args[0]), args[1], *args[2:3]))
        elif cmd == "rolled":
            print(rolled(load(args[0]), args[1], *args[2:3]))
        elif cmd == "tasks":
            print(tasks(load(args[0]), args[1], args[2], *args[3:4]))
        elif cmd == "checked":
            print(checked(load(args[0]), args[1], args[2]))
        elif cmd == "begun":
            print("\n".join(begun(load(args[0]), float(args[1]))))
        elif cmd == "commit":
            print(commit(load(args[0])))
        elif cmd == "image":
            print(image(load(args[0])))
        elif cmd == "manifest":
            text, media = manifest(load(args[0]), args[1])
            with open(args[2], "w", newline="") as f:
                f.write(text)
            print(media)
        elif cmd == "rollsub":
            print(roll_sub(args[0], args[1]))
        elif cmd == "age":
            days = age(load(args[0]), float(args[1]))
            print("%.1f" % days)
            if days >= MAX_DAYS:
                return 1
        else:
            print(__doc__, file=sys.stderr)
            return 2
    except Refused as e:
        print(e, file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
