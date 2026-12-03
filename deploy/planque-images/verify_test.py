import copy
import unittest

from verify import verify

SHA = "a" * 40
SPEC = "version: 0.2\n"
ROLE = "arn:aws:iam::1:role/planque-images-build"
ARGS = (SPEC, SHA, "aws/codebuild/amazonlinux-aarch64-standard:3.0", "BUILD_GENERAL1_LARGE", "ARM_CONTAINER", ROLE)


def build(**over):
    b = {
        "id": "planque-images:1", "buildStatus": "SUCCEEDED", "endTime": "2026-12-02T20:00:00Z", "serviceRole": ROLE,
        "source": {"type": "NO_SOURCE", "buildspec": SPEC},
        "environment": {"type": "ARM_CONTAINER", "image": ARGS[2], "computeType": ARGS[3], "privilegedMode": True,
                        "imagePullCredentialsType": "CODEBUILD", "environmentVariables": [{"name": "SHA", "value": SHA, "type": "PLAINTEXT"}]},
        "cache": {"type": "NO_CACHE"},
        "exportedEnvironmentVariables": [{"name": "IMAGE_TAG", "value": SHA + "-202649"}] + [
            {"name": "DIGEST_" + n, "value": "sha256:" + n.lower()} for n in ("BROWSER", "PAY_TASK", "PAY_PROXY")] + [
            {"name": "CHROMIUM_BROWSER", "value": "Chromium 131.0.6778.85"}, {"name": "CHROMIUM_PAY_TASK", "value": "Chromium 131.0.6778.85"}],
    }
    for k, v in over.items():
        b[k] = v
    return b


def env(**over):
    e = copy.deepcopy(build()["environment"])
    e.update(over)
    return e


class Verify(unittest.TestCase):
    def test_a_build_as_defined_passes_with_its_digests_and_chromium(self):
        got = verify([build()], *ARGS)
        self.assertEqual(got["build"], "planque-images:1")
        self.assertEqual(got["digests"]["BROWSER"], "sha256:browser")
        self.assertEqual(got["chromium"], {"BROWSER": "Chromium 131.0.6778.85", "PAY_TASK": "Chromium 131.0.6778.85", "PAY_PROXY": "none"})

    def test_the_newest_success_of_that_commit_is_read(self):
        older = build(id="planque-images:0", endTime="2026-12-01T20:00:00Z")
        failed = build(id="planque-images:2", endTime="2026-12-03T20:00:00Z", buildStatus="FAILED")
        other = build(id="planque-images:3", endTime="2026-12-04T20:00:00Z", environment=env(environmentVariables=[{"name": "SHA", "value": "b" * 40}]))
        self.assertEqual(verify([older, build(), failed, other], *ARGS)["build"], "planque-images:1")

    def test_no_build_of_the_commit_is_refused(self):
        with self.assertRaisesRegex(SystemExit, "no successful build"):
            verify([build(buildStatus="FAILED")], *ARGS)

    def test_any_override_is_refused(self):
        cases = {
            "buildspec": build(source={"type": "NO_SOURCE", "buildspec": "version: 0.2\nphases: {}\n"}),
            "a source": build(source={"type": "GITHUB", "buildspec": SPEC}),
            "image": build(environment=env(image="evil/image:latest")),
            "compute": build(environment=env(computeType="BUILD_GENERAL1_SMALL")),
            "not privileged": build(environment=env(privilegedMode=False)),
            "certificate": build(environment=env(certificate="s3://x/ca.pem")),
            "credentials": build(environment=env(imagePullCredentialsType="SERVICE_ROLE")),
            "another variable": build(environment=env(environmentVariables=[{"name": "SHA", "value": SHA}, {"name": "X", "value": "1"}])),
            "debug session": build(debugSession={"sessionEnabled": True}),
            "file system": build(fileSystemLocations=[{"type": "EFS"}]),
            "cache": build(cache={"type": "S3", "location": "b/c"}),
            "vpc": build(vpcConfig={"vpcId": "vpc-1"}),
            "role": build(serviceRole="arn:aws:iam::1:role/admin"),
            "secondary source": build(secondarySources=[{"type": "S3"}]),
        }
        for name, b in cases.items():
            with self.subTest(name), self.assertRaisesRegex(SystemExit, "is refused"):
                verify([b], *ARGS)

    def test_an_image_without_its_digest_or_chromium_is_refused(self):
        no_digest = build(exportedEnvironmentVariables=[v for v in build()["exportedEnvironmentVariables"] if v["name"] != "DIGEST_PAY_PROXY"])
        with self.assertRaisesRegex(SystemExit, "no digest for pay_proxy"):
            verify([no_digest], *ARGS)
        no_chromium = build(exportedEnvironmentVariables=[v for v in build()["exportedEnvironmentVariables"] if v["name"] != "CHROMIUM_BROWSER"])
        with self.assertRaisesRegex(SystemExit, "no Chromium version for browser"):
            verify([no_chromium], *ARGS)
        other_tag = build(exportedEnvironmentVariables=[{"name": "IMAGE_TAG", "value": "b" * 40 + "-202649"}] + build()["exportedEnvironmentVariables"][1:])
        with self.assertRaisesRegex(SystemExit, "no image tag"):
            verify([other_tag], *ARGS)


if __name__ == "__main__":
    unittest.main()
