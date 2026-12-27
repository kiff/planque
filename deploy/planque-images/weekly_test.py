import copy
import io
import json
import os
import re
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout

import weekly
from weekly import Refused

HOST = "1.dkr.ecr.eu-west-1.amazonaws.com"
OLD = HOST + "/planque-browser@sha256:" + "a" * 64
NEW = HOST + "/planque-browser@sha256:" + "b" * 64
ARN = "arn:aws:ecs:eu-west-1:1:task-definition/planque-browser:8"
NEW_ARN = "arn:aws:ecs:eu-west-1:1:task-definition/planque-browser:9"
DIGEST = "sha256:" + "b" * 64


def taskdef(**over):
    td = {
        "taskDefinitionArn": ARN, "revision": 8, "status": "ACTIVE", "family": "planque-browser",
        "executionRoleArn": "arn:aws:iam::1:role/planque-browser-exec", "networkMode": "awsvpc",
        "requiresCompatibilities": ["FARGATE"], "cpu": "1024", "memory": "2048",
        "runtimePlatform": {"cpuArchitecture": "ARM64", "operatingSystemFamily": "LINUX"},
        "containerDefinitions": [{"name": "worker", "image": OLD, "essential": True,
                                  "environment": [{"name": "PLANQUE_WORKER_KEY_SHA256", "value": "f" * 64}],
                                  "secrets": [{"name": "PLANQUE_AGENT_KEYS", "valueFrom": "arn:aws:secretsmanager:x:keys::"}]}],
        "volumes": [], "placementConstraints": [], "compatibilities": ["EC2", "FARGATE"],
        "requiresAttributes": [{"name": "ecs.capability.execution-role-awslogs"}],
        "registeredAt": "2026-11-30T03:40:00Z", "registeredBy": "arn:aws:iam::1:user/someone",
    }
    td.update(over)
    return {"taskDefinition": td}


def services(primary=NEW_ARN, deployments=None, desired=1, running=1, rollout="COMPLETED", status="ACTIVE"):
    if deployments is None:
        deployments = [{"status": "PRIMARY", "taskDefinition": primary, "desiredCount": desired, "runningCount": running,
                        "rolloutState": rollout}]
    return {"services": [{"serviceName": "worker", "status": status, "desiredCount": desired, "taskDefinition": primary,
                          "deployments": deployments}]}


def task(arn=NEW_ARN, digest=DIGEST, status="RUNNING"):
    # healthStatus as ECS gives it for the worker in production: it has no health check of its own.
    return {"taskDefinitionArn": arn, "lastStatus": status, "healthStatus": "UNKNOWN",
            "containers": [{"name": "worker", "imageDigest": digest}]}


class Build(unittest.TestCase):
    def test_states(self):
        self.assertEqual(weekly.build({"builds": [{"buildStatus": "IN_PROGRESS"}]}), "running")
        self.assertEqual(weekly.build({"builds": [{"buildStatus": "SUCCEEDED"}]}), "succeeded")
        for s in ("FAILED", "FAULT", "STOPPED", "TIMED_OUT"):
            with self.assertRaisesRegex(Refused, s):
                weekly.build({"builds": [{"buildStatus": s}]})
        with self.assertRaises(Refused):
            weekly.build({"builds": []})


class Scan(unittest.TestCase):
    def findings(self, status, counts=None):
        d = {"imageScanStatus": {"status": status}}
        if counts is not None:
            d["imageScanFindings"] = {"findingSeverityCounts": counts}
        return d

    def test_wait_until_it_ends(self):
        self.assertEqual(weekly.scan({}), "wait")
        self.assertEqual(weekly.scan(self.findings("IN_PROGRESS")), "wait")
        self.assertEqual(weekly.scan(self.findings("PENDING")), "wait")

    def test_clean_without_critical(self):
        self.assertEqual(weekly.scan(self.findings("COMPLETE")), "clean")
        self.assertEqual(weekly.scan(self.findings("COMPLETE", {})), "clean")
        self.assertEqual(weekly.scan(self.findings("COMPLETE", {"HIGH": 3, "MEDIUM": 12, "CRITICAL": 0})), "clean")
        self.assertEqual(weekly.scan(self.findings("ACTIVE", {"HIGH": 1})), "clean")

    def test_critical_refused(self):
        with self.assertRaisesRegex(Refused, "1 critical finding:"):
            weekly.scan(self.findings("COMPLETE", {"CRITICAL": 1, "HIGH": 2}))
        with self.assertRaisesRegex(Refused, "2 critical findings"):
            weekly.scan(self.findings("ACTIVE", {"CRITICAL": 2}))

    def test_no_verdict_refused(self):
        for s in ("FAILED", "UNSUPPORTED_IMAGE", "FINDINGS_UNAVAILABLE", "SCAN_ELIGIBILITY_EXPIRED"):
            with self.assertRaisesRegex(Refused, "no verdict"):
                weekly.scan(self.findings(s))


class TaskDef(unittest.TestCase):
    def test_only_the_image_changes(self):
        before = taskdef()
        out = weekly.taskdef(copy.deepcopy(before), NEW)
        self.assertEqual(out["containerDefinitions"][0]["image"], NEW)
        want = copy.deepcopy(before["taskDefinition"]["containerDefinitions"][0])
        want["image"] = NEW
        self.assertEqual(out["containerDefinitions"], [want])
        for k in ("family", "executionRoleArn", "networkMode", "requiresCompatibilities", "cpu", "memory", "runtimePlatform"):
            self.assertEqual(out[k], before["taskDefinition"][k])
        # AWS's own record isn't sent back; empty lists aren't either.
        for k in ("taskDefinitionArn", "revision", "status", "compatibilities", "requiresAttributes", "registeredAt",
                  "registeredBy", "volumes", "placementConstraints"):
            self.assertNotIn(k, out)
        self.assertEqual(set(out) - set(weekly.REGISTER_KEYS), set())

    def test_a_tagged_image_rolls_too(self):
        out = weekly.taskdef(taskdef(containerDefinitions=[{"name": "worker", "image": HOST + "/planque-browser:abc-202648"}]), NEW)
        self.assertEqual(out["containerDefinitions"][0]["image"], NEW)

    def test_refusals(self):
        cases = {
            "family": taskdef(family="other"),
            "task role": taskdef(taskRoleArn="arn:aws:iam::1:role/x"),
            "execution role": taskdef(executionRoleArn="arn:aws:iam::1:role/other-exec"),
            "one container": taskdef(containerDefinitions=[{"name": "worker", "image": OLD}, {"name": "side", "image": OLD}]),
            "has a health check": taskdef(containerDefinitions=[{"name": "worker", "image": OLD, "healthCheck": {"command": ["CMD", "x"]}}]),
            "from elsewhere": taskdef(containerDefinitions=[{"name": "worker", "image": "2.dkr.ecr.eu-west-1.amazonaws.com/planque-browser@sha256:" + "a" * 64}]),
        }
        for why, d in cases.items():
            with self.subTest(why), self.assertRaisesRegex(Refused, why):
                weekly.taskdef(d, NEW)
        with self.assertRaisesRegex(Refused, "by its digest"):
            weekly.taskdef(taskdef(), HOST + "/planque-browser:latest")
        with self.assertRaisesRegex(Refused, "by its digest"):
            weekly.taskdef(taskdef(), HOST + "/planque-pay-task@" + DIGEST)
        with self.assertRaisesRegex(Refused, "elsewhere"):
            weekly.taskdef(taskdef(), "2.dkr.ecr.eu-west-1.amazonaws.com/planque-browser@" + DIGEST)


class Pay(unittest.TestCase):
    """The pay task and its proxy, held to their own shape as the worker is to its."""

    TASK, PROXY = HOST + "/planque-pay-task@" + DIGEST, HOST + "/planque-pay-proxy@" + DIGEST

    def pay(self, name="pay", family="planque-pay", repo="planque-pay-task", role="planque-pay-task", **over):
        return taskdef(**{"family": family, "taskRoleArn": "arn:aws:iam::1:role/" + role,
                          "executionRoleArn": "arn:aws:iam::1:role/planque-pay-exec",
                          "containerDefinitions": [{"name": name, "image": HOST + "/%s@sha256:%s" % (repo, "a" * 64),
                                                    "environment": [{"name": "PAY_DEADLINE", "value": "4m"}]}], **over})

    def test_only_the_image_changes(self):
        proxy = dict(name="payproxy", family="planque-pay-proxy", repo="planque-pay-proxy", role="planque-pay-proxy")
        for part, d, img in (("pay-task", self.pay(), self.TASK), ("pay-proxy", self.pay(**proxy), self.PROXY)):
            with self.subTest(part):
                out = weekly.taskdef(copy.deepcopy(d), img, part)
                want = dict(d["taskDefinition"]["containerDefinitions"][0], image=img)
                self.assertEqual(out["containerDefinitions"], [want])
                self.assertEqual(out["taskRoleArn"], d["taskDefinition"]["taskRoleArn"])
        # For its check, the same under a name that nothing starts by itself.
        check = weekly.taskdef(self.pay(), self.TASK, "pay-task", "planque-pay-check")
        self.assertEqual(dict(check, family="planque-pay"), weekly.taskdef(self.pay(), self.TASK, "pay-task"))

    def test_refusals(self):
        cases = {
            "another task role": self.pay(role="planque-pay-proxy"),
            "another execution role": self.pay(executionRoleArn="arn:aws:iam::1:role/planque-browser-exec"),
            "isn't the planque-pay family": self.pay(family="planque-pay-proxy"),
            "one container named pay": self.pay(name="payproxy"),
            "from elsewhere": self.pay(repo="planque-browser"),
        }
        for why, d in cases.items():
            with self.subTest(why), self.assertRaisesRegex(Refused, why):
                weekly.taskdef(d, self.TASK, "pay-task")
        with self.assertRaisesRegex(Refused, "another task role"):
            weekly.taskdef(self.pay(taskRoleArn=""), self.TASK, "pay-task")
        with self.assertRaisesRegex(Refused, "one of planque-pay-task by its digest"):
            weekly.taskdef(self.pay(), self.PROXY, "pay-task")

    def check(self, code=0, status="STOPPED", arn=NEW_ARN, digest=DIGEST):
        return {"tasks": [{"taskDefinitionArn": arn, "lastStatus": status,
                           "containers": [{"name": "pay", "imageDigest": digest, "exitCode": code}]}]}

    def test_the_network_check(self):
        self.assertEqual(weekly.checked(self.check(), NEW_ARN, DIGEST), "ok")
        cases = {"doesn't hold with the new image \\(exit 1\\)": self.check(code=1), "exit unknown": self.check(code=None),
                 "didn't end: RUNNING": self.check(status="RUNNING"), "didn't end: 0 tasks": {"tasks": []},
                 "new task definition": self.check(arn=ARN), "a task's image is": self.check(digest="sha256:" + "c" * 64)}
        for why, d in cases.items():
            with self.subTest(why), self.assertRaisesRegex(Refused, why):
                weekly.checked(d, NEW_ARN, DIGEST)

    def test_the_longest_way_ends_in_time(self):
        """Cut off halfway back, two proxies would stand, and at the end of its protection ECS would stop the old one, payment
        or not. So the whole way there and back, with ten minutes over for AWS's own answers, fits its job, and that fits the
        role's session and the protection."""
        here = os.path.dirname(os.path.abspath(__file__))
        with open(os.path.join(here, "weekly.sh")) as f:
            sh = f.read()
        with open(os.path.join(here, "..", "..", ".github", "workflows", "images.yml")) as f:
            job = f.read().split("\n  roll-pay:\n", 1)[1]
        looks = {k: int(v) for k, v in re.findall(r"^PAY_(UP|QUIET|SETTLE|CHECK)=(\d+)", sh, re.M)}
        swap = looks["UP"] + looks["QUIET"] + 2 * looks["SETTLE"]
        longest = (2 * swap + looks["CHECK"]) * 15 / 60
        timeout = int(re.search(r"timeout-minutes: (\d+)", job)[1])
        self.assertLessEqual(longest + 10, timeout)
        self.assertLess(timeout, int(re.search(r"--max-session-duration (\d+)", sh)[1]) / 60)
        self.assertLess(timeout, int(re.search(r"--expires-in-minutes (\d+)", sh)[1]))
        self.assertGreater(looks["QUIET"] * 15, 300)
        self.assertGreater(looks["CHECK"] * 15, 300)

    def test_the_payments_begun_since(self):
        task = lambda name, at: {"taskArn": "arn:aws:ecs:eu-west-1:1:task/planque-pay/" + name, **({} if at is None else {"createdAt": at})}
        d = {"tasks": [task("late", 1_765_000_060), task("then", "2025-12-06T05:46:40+00:00"), task("before", 1_764_999_999), task("unsaid", None)],
             "failures": [{"arn": "arn:aws:ecs:eu-west-1:1:task/planque-pay/lost", "reason": "MISSING"}]}
        self.assertEqual(weekly.begun(d, 1_765_000_000), ["unsaid at a time ECS doesn't say", "then at 05:46:40Z", "late at 05:47:40Z",
                                                          "lost, which ECS couldn't describe"])
        self.assertEqual(weekly.begun({"tasks": [task("before", 1)]}, 2), [])

    def test_the_commit_of_the_live_image(self):
        tags = lambda *t: {"imageDetails": [{"imageTags": list(t)}]}
        one, other = "1" * 40 + "-202652-b7", "2" * 40 + "-202652-b8"
        self.assertEqual(weekly.commit(tags("live-20261227T060000Z", one)), "1" * 40)
        self.assertEqual(weekly.commit(tags(one, "1" * 40 + "-202653-b9")), "1" * 40)
        for d in (tags("live-20261227T060000Z"), tags(one, other), tags("main"), {"imageDetails": []}):
            with self.assertRaisesRegex(Refused, "the one commit"):
                weekly.commit(d)


class Rolled(unittest.TestCase):
    def test_done_once_alone_and_running(self):
        self.assertEqual(weekly.rolled(services(), NEW_ARN), "done")

    def test_wait(self):
        self.assertEqual(weekly.rolled(services(running=0, rollout="IN_PROGRESS"), NEW_ARN), "wait")
        two = [{"status": "PRIMARY", "taskDefinition": NEW_ARN, "desiredCount": 1, "runningCount": 1, "rolloutState": "IN_PROGRESS"},
               {"status": "ACTIVE", "taskDefinition": ARN, "desiredCount": 1, "runningCount": 1}]
        self.assertEqual(weekly.rolled(services(deployments=two), NEW_ARN), "wait")

    def test_refusals(self):
        with self.assertRaisesRegex(Refused, "someone else"):
            weekly.rolled(services(primary=ARN), NEW_ARN)
        with self.assertRaisesRegex(Refused, "rollout failed"):
            weekly.rolled(services(rollout="FAILED"), NEW_ARN)
        with self.assertRaisesRegex(Refused, "no active"):
            weekly.rolled(services(status="DRAINING"), NEW_ARN)
        with self.assertRaisesRegex(Refused, "no active"):
            weekly.rolled({"services": []}, NEW_ARN)


class Tasks(unittest.TestCase):
    def test_ok(self):
        self.assertEqual(weekly.tasks({"tasks": [task(), task(status="STOPPED", arn=ARN)]}, NEW_ARN, DIGEST), "ok")

    def test_wait_for_a_task(self):
        for none in ([], [task(status="STOPPED")], [task(status="PENDING")]):
            self.assertEqual(weekly.tasks({"tasks": none}, NEW_ARN, DIGEST), "wait")

    def test_refusals(self):
        with self.assertRaisesRegex(Refused, "new task definition"):
            weekly.tasks({"tasks": [task(), task(arn=ARN)]}, NEW_ARN, DIGEST)
        with self.assertRaisesRegex(Refused, "not " + DIGEST):
            weekly.tasks({"tasks": [task(digest="sha256:" + "c" * 64)]}, NEW_ARN, DIGEST)


class Age(unittest.TestCase):
    NOW = 1_765_000_000  # 2025-12-06T05:46:40Z

    def at(self, pushed):
        return weekly.age({"imageDetails": [{"imagePushedAt": pushed}]}, self.NOW)

    def test_iso_and_epoch(self):
        self.assertAlmostEqual(self.at(self.NOW - 3 * 86400), 3)
        self.assertAlmostEqual(self.at("2025-12-03T05:46:40+00:00"), 3)
        self.assertAlmostEqual(self.at("2025-12-03T06:46:40+01:00"), 3)
        self.assertAlmostEqual(self.at("2025-12-03T05:46:40Z"), 3)

    def test_image_of_the_running_tasks(self):
        self.assertEqual(weekly.image({"tasks": [task(), task()]}), DIGEST)
        with self.assertRaisesRegex(Refused, "one image"):
            weekly.image({"tasks": [task(), task(digest="sha256:" + "c" * 64)]})
        with self.assertRaisesRegex(Refused, "one image"):
            weekly.image({"tasks": [task(digest="")]})

    def run_main(self, pushed):
        with tempfile.NamedTemporaryFile("w", suffix=".json", delete=False) as f:
            json.dump({"imageDetails": [{"imagePushedAt": pushed}]}, f)
        try:
            out, err = io.StringIO(), io.StringIO()
            with redirect_stdout(out), redirect_stderr(err):
                rc = weekly.main(["weekly.py", "age", f.name, str(self.NOW)])
            return rc, out.getvalue().strip()
        finally:
            os.unlink(f.name)

    def test_red_at_8_days(self):
        self.assertEqual(self.run_main(self.NOW - 7 * 86400 - 3600), (0, "7.0"))
        self.assertEqual(self.run_main(self.NOW - 8 * 86400), (1, "8.0"))
        self.assertEqual(self.run_main(self.NOW - 12 * 86400), (1, "12.0"))

    def test_missing_image_refused(self):
        with self.assertRaises(Refused):
            weekly.age({"imageDetails": []}, self.NOW)


class RollEnvironment(unittest.TestCase):
    """Each roll runs in an environment of its own, and its role trusts that environment alone."""

    HERE = os.path.dirname(os.path.abspath(__file__))

    def environments(self):
        """Each job of images.yml with the environment it names (None for none), read from the file's own lines."""
        jobs, job, inside = {}, None, False
        for line in open(os.path.join(self.HERE, "..", "..", ".github", "workflows", "images.yml")):
            if line.rstrip() == "jobs:":
                inside = True
                continue
            if not inside:
                continue
            if line.startswith("  ") and not line.startswith("   ") and line.rstrip().endswith(":"):
                job = line.strip()[:-1]
                jobs[job] = None
            elif job and line.startswith("    environment:"):
                jobs[job] = line.split(":", 1)[1].strip()
        return jobs

    def test_each_role_trusts_its_own_environment_alone(self):
        self.assertEqual((weekly.ROLL_ENVIRONMENT, weekly.PAY_ENVIRONMENT), ("worker", "pay"))
        for main in ("repo:kiff/planque:ref:refs/heads/main", "repo:kiff@1/planque@2:ref:refs/heads/main"):
            for env in ("worker", "pay"):
                self.assertEqual(weekly.roll_sub(main, env), main[: -len(":ref:refs/heads/main")] + ":environment:" + env)
        for sub, env in (("repo:kiff/planque:ref:refs/heads/other", "worker"), ("repo:kiff/planque:ref:refs/heads/main", "production")):
            with self.assertRaises(Refused):
                weekly.roll_sub(sub, env)
        # weekly.sh takes the roll role's sub from here, and names no environment of its own.
        script = open(os.path.join(self.HERE, "weekly.sh")).read()
        self.assertIn('env_sub=$(py rollsub "$sub" worker)', script)
        self.assertIn('pay_sub=$(py rollsub "$sub" pay)', script)
        self.assertNotIn(":environment:production", script)

    def test_each_roll_has_an_approval_of_its_own(self):
        jobs = self.environments()
        self.assertEqual(set(jobs), {"commit", "build", "scan", "roll", "roll-pay", "age"})
        # GitHub approves an environment, with every job of a run that waits for it: in one, a yes to the browser would pay.
        self.assertEqual({j: e for j, e in jobs.items() if e is not None}, {"roll": weekly.ROLL_ENVIRONMENT, "roll-pay": weekly.PAY_ENVIRONMENT})

    def test_nothing_goes_on_for_a_commit_that_isnt_on_main(self):
        """The build and the scan wait for the job that holds the commit against main, and the roll waits for the scan."""
        with open(os.path.join(self.HERE, "..", "..", ".github", "workflows", "images.yml")) as f:
            text = f.read()
        job = {n: text.split(f"\n  {n}:\n", 1)[1].split("\n    steps:", 1)[0] for n in ("build", "scan", "roll", "roll-pay")}
        self.assertIn("\n  commit:\n", text)
        self.assertIn('run: bash tools/on-main.sh "$SHA"', text)
        self.assertIn("needs: commit\n", job["build"])
        self.assertIn("needs: [commit, build]\n", job["scan"])
        # The scan runs also where the build was skipped, so it asks for the commit's own success by name.
        self.assertIn("needs.commit.result == 'success' && ", job["scan"])
        self.assertIn("needs.scan.result == 'success' && ", job["roll"])
        self.assertIn("needs.scan.result == 'success' && ", job["roll-pay"])
        # Each roll holds the commit again, and against what's live, before it changes anything.
        for name, changes in (("roll", "weekly.sh roll "), ("roll-pay", "weekly.sh payroll ")):
            steps = text.split(f"\n  {name}:\n", 1)[1]
            self.assertLess(steps.index('bash tools/worker-onward.sh "$SHA" "$live"'), steps.index(changes))



class Manifest(unittest.TestCase):
    """The image a live tag is put on: asked by its digest, answered once for each tag it has."""

    DIGEST = "sha256:" + "b" * 64
    MEDIA = "application/vnd.docker.distribution.manifest.v2+json"

    def entry(self, tag, digest=DIGEST, text='{"mediaType": "from the text"}', media=MEDIA):
        e = {"imageId": {"imageDigest": digest, "imageTag": tag}, "imageManifest": text}
        return {**e, "imageManifestMediaType": media} if media else e

    def test_an_image_that_was_live_before_goes_live_again(self):
        text, media = weekly.manifest({"images": [self.entry("live-20261226T224209Z"), self.entry("as-built")], "failures": []}, self.DIGEST)
        self.assertEqual((text, media), ('{"mediaType": "from the text"}', self.MEDIA))

    def test_one_tag_and_a_media_type_in_the_manifest_alone(self):
        self.assertEqual(weekly.manifest({"images": [self.entry("as-built", media=None)]}, self.DIGEST)[1], "from the text")

    def test_no_image_a_failure_another_image_or_two_manifests_is_refused(self):
        other = self.entry("other", digest="sha256:" + "c" * 64)
        for answer in (
            {},
            {"images": [], "failures": [{"failureCode": "ImageNotFound"}]},
            {"images": [self.entry("as-built")], "failures": [{"failureCode": "ImageNotFound"}]},
            {"images": [other]},
            {"images": [self.entry("as-built"), other]},
            {"images": [self.entry("as-built"), self.entry("live", text='{"mediaType": "another"}')]},
            {"images": [self.entry("as-built", text="")]},
        ):
            with self.subTest(answer=answer), self.assertRaises(Refused):
                weekly.manifest(answer, self.DIGEST)

    def test_the_file_has_the_manifest_byte_for_byte(self):
        text = '{\r\n "mediaType": "x"\n}'
        with tempfile.TemporaryDirectory() as d:
            asked, out = os.path.join(d, "image"), os.path.join(d, "manifest")
            with open(asked, "w") as f:
                json.dump({"images": [self.entry("as-built", text=text)]}, f)
            with redirect_stdout(io.StringIO()) as said:
                self.assertEqual(weekly.main(["weekly.py", "manifest", asked, self.DIGEST, out]), 0)
            self.assertEqual(said.getvalue().strip(), self.MEDIA)
            with open(out, "rb") as f:
                self.assertEqual(f.read(), text.encode())


if __name__ == "__main__":
    unittest.main()
