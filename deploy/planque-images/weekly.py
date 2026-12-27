"""weekly.py: the checks of the browser worker's weekly update (deploy/planque-images/weekly.sh), on what AWS answered.

  weekly.py build <batch-get-builds.json>                    "running", "succeeded", or exits with how it ended
  weekly.py scan <describe-image-scan-findings.json>         "wait", or "clean" with no critical finding, or exits
  weekly.py taskdef <describe-task-definition.json> <image>  the worker's task definition with only its image changed,
                                                             as JSON for register-task-definition, or exits
  weekly.py service <describe-services.json>                 the worker service's task definition, or exits
  weekly.py rolled <describe-services.json> <taskdef>        "wait", or "done" once the service runs that alone
  weekly.py tasks <describe-tasks.json> <taskdef> <digest>   "ok" once every running task is that one, on that image,
                                                             "wait" while none runs
  weekly.py image <describe-tasks.json>                      the one image digest the running tasks run, or exits
  weekly.py age <describe-images.json> <now, epoch seconds>  the image's age in days; exits 1 at 8 days or more
  weekly.py manifest <batch-get-image.json> <digest> <file>  writes that image's manifest to the file and prints its media
                                                             type, or exits
  weekly.py rollsub <main's sub>                             the `sub` the roll role trusts: the worker environment's

It prints no account id and no ARN: what it prints is a state word, a digest, a count, or a refusal's reason.
"""
import json
import sys
from datetime import datetime, timezone

CLUSTER = "planque-browser"
FAMILY = "planque-browser"
REPOSITORY = "planque-browser"
CONTAINER = "worker"
EXEC_ROLE = "planque-browser-exec"
MAX_DAYS = 8
# The roll's own environment (images.yml, roll): its role trusts that environment's token alone, so no job in another
# environment can take it, and the roll can take no other job's role.
ROLL_ENVIRONMENT = "worker"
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


def taskdef(d, image):
    td = d.get("taskDefinition") or {}
    if td.get("family") != FAMILY:
        raise Refused("the worker's task definition isn't the %s family" % FAMILY)
    if td.get("taskRoleArn"):
        raise Refused("the worker's task definition has a task role: it calls nothing in AWS, so that's a hand change")
    if not str(td.get("executionRoleArn", "")).endswith(":role/" + EXEC_ROLE):
        raise Refused("the worker's task definition runs with another execution role than %s" % EXEC_ROLE)
    containers = td.get("containerDefinitions") or []
    if [c.get("name") for c in containers] != [CONTAINER]:
        raise Refused("the worker's task definition isn't one container named %s" % CONTAINER)
    if containers[0].get("healthCheck"):
        raise Refused("the worker's container has a health check: ECS runs it beside Chromium with the agent's seeds in its "
                      "environment (deploy/browserworker/aws.sh), so that's a hand change")
    now = containers[0].get("image", "")
    if repository_of(image) != REPOSITORY or "@sha256:" not in image:
        raise Refused("the new image isn't one of %s by its digest" % REPOSITORY)
    if repository_of(now) != REPOSITORY or now.split("/", 1)[0] != image.split("/", 1)[0]:
        raise Refused("the worker runs an image from elsewhere than this account's %s" % REPOSITORY)
    out = {k: td[k] for k in REGISTER_KEYS if td.get(k) not in (None, [], {})}
    out["containerDefinitions"] = [dict(containers[0], image=image)]
    return out


def service(d):
    s = [x for x in d.get("services") or [] if x.get("serviceName") == CONTAINER]
    if len(s) != 1 or s[0].get("status") != "ACTIVE":
        raise Refused("no active %s service in %s" % (CONTAINER, CLUSTER))
    return s[0]


def rolled(d, arn):
    s = service(d)
    deployments = s.get("deployments") or []
    primary = [x for x in deployments if x.get("status") == "PRIMARY"]
    if len(primary) != 1 or primary[0].get("taskDefinition") != arn:
        raise Refused("the service's primary deployment isn't the new task definition: someone else rolled it")
    if primary[0].get("rolloutState") == "FAILED":
        raise Refused("the rollout failed: %s" % primary[0].get("rolloutStateReason", "no reason given"))
    if len(deployments) == 1 and primary[0].get("runningCount") == s.get("desiredCount") == primary[0].get("desiredCount"):
        return "done"
    return "wait"


def running(d):
    tasks = [t for t in d.get("tasks") or [] if t.get("lastStatus") == "RUNNING"]
    if not tasks:
        raise Refused("no running task of the worker")
    return tasks


def digest_of(task):
    c = [x for x in task.get("containers") or [] if x.get("name") == CONTAINER]
    return c[0].get("imageDigest", "") if len(c) == 1 else ""


def tasks(d, arn, digest):
    """Every running task is on the new revision and image. ECS says nothing of its health (UNKNOWN), since the worker has
    no health check of its own (taskdef refuses one): whether it answers is planque's /healthz to say, which asks it."""
    if not any(t.get("lastStatus") == "RUNNING" for t in d.get("tasks") or []):
        return "wait"  # a task ends with its session, and the next one starts
    for t in running(d):
        if t.get("taskDefinitionArn") != arn:
            raise Refused("a running task isn't on the new task definition")
        if digest_of(t) != digest:
            raise Refused("a running task's image is %s, not %s" % (digest_of(t) or "unknown", digest))
    return "ok"


def image(d):
    digests = {digest_of(t) for t in running(d)}
    if len(digests) != 1 or not next(iter(digests)).startswith("sha256:"):
        raise Refused("the running tasks don't run one image by its digest")
    return digests.pop()


def pushed(value):
    """The CLI's imagePushedAt: an ISO time, or seconds since the epoch."""
    if isinstance(value, (int, float)):
        return float(value)
    return datetime.fromisoformat(str(value).replace("Z", "+00:00")).astimezone(timezone.utc).timestamp()


def age(d, now):
    details = d.get("imageDetails") or []
    if len(details) != 1 or "imagePushedAt" not in details[0]:
        raise Refused("the live image isn't in %s" % REPOSITORY)
    days = (now - pushed(details[0]["imagePushedAt"])) / 86400
    return days


def roll_sub(main_sub):
    """repo:kiff(@id)/planque(@id):environment:worker, from main's sub."""
    if not main_sub.endswith(MAIN):
        raise Refused("the sub isn't main's")
    return main_sub[: -len(MAIN)] + ":environment:" + ROLL_ENVIRONMENT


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
            print(json.dumps(taskdef(load(args[0]), args[1])))
        elif cmd == "service":
            print(service(load(args[0])).get("taskDefinition", ""))
        elif cmd == "rolled":
            print(rolled(load(args[0]), args[1]))
        elif cmd == "tasks":
            print(tasks(load(args[0]), args[1], args[2]))
        elif cmd == "image":
            print(image(load(args[0])))
        elif cmd == "manifest":
            text, media = manifest(load(args[0]), args[1])
            with open(args[2], "w", newline="") as f:
                f.write(text)
            print(media)
        elif cmd == "rollsub":
            print(roll_sub(args[0]))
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
