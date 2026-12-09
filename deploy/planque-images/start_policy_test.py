import unittest

from start_policy import REFUSED, start_policy

ARN = "arn:aws:codebuild:eu-west-1:1:project/planque-images"


def allowed(policy, context):
    """IAM's answer for one StartBuild request, for the operators this policy uses: a Deny that matches wins."""
    def matches(cond):
        for op, keys in cond.items():
            for key, want in keys.items():
                have = context.get(key)
                if op == "Null":
                    if (have is None) != (want == "true"):
                        return False
                elif op == "ForAnyValue:StringNotEquals":
                    values = have if isinstance(have, list) else ([] if have is None else [have])
                    if not any(v not in want for v in values):
                        return False
                else:
                    raise AssertionError("an operator the test doesn't read: " + op)
        return True

    st = [s for s in policy["Statement"] if s["Action"] == "codebuild:StartBuild" and s["Resource"] == ARN]
    if any(s["Effect"] == "Deny" and matches(s.get("Condition", {})) for s in st):
        return False
    return any(s["Effect"] == "Allow" and matches(s.get("Condition", {})) for s in st)


SHA_ONLY = {"codebuild:environment.environmentVariables.name": ["SHA"],
            "codebuild:environment.environmentVariables/SHA.value": "a" * 40}


class StartPolicy(unittest.TestCase):
    def test_ci_s_start_with_its_sha_alone_is_allowed(self):
        self.assertTrue(allowed(start_policy(ARN), SHA_ONLY))
        self.assertTrue(allowed(start_policy(ARN), {}))

    def test_a_buildspec_source_image_or_privileged_override_is_refused(self):
        for key in ("codebuild:source.buildspec", "codebuild:source", "codebuild:source.location",
                    "codebuild:environment.image", "codebuild:environment.privilegedMode", "codebuild:serviceRole",
                    "codebuild:secondarySources", "codebuild:cache", "codebuild:artifacts"):
            with self.subTest(key=key):
                self.assertFalse(allowed(start_policy(ARN), dict(SHA_ONLY, **{key: "x"})))

    def test_every_refused_key_is_its_own_deny(self):
        # One statement with several Null keys denies only when all are present: each key stands alone.
        p = start_policy(ARN)
        alone = [list(s["Condition"]["Null"]) for s in p["Statement"] if s["Effect"] == "Deny" and "Null" in s["Condition"]]
        self.assertEqual(sorted(k for ks in alone for k in ks), sorted(REFUSED))
        self.assertTrue(all(len(ks) == 1 for ks in alone))
        for key in REFUSED:
            with self.subTest(key=key):
                self.assertFalse(allowed(p, dict(SHA_ONLY, **{key: "x"})))

    def test_any_variable_but_sha_is_refused(self):
        for names in (["SHA", "EXTRA"], ["IMAGE_TAG"], ["sha"]):
            with self.subTest(names=names):
                self.assertFalse(allowed(start_policy(ARN), {"codebuild:environment.environmentVariables.name": names}))

    def test_it_starts_this_project_alone(self):
        p = start_policy(ARN)
        self.assertEqual({s["Resource"] for s in p["Statement"]}, {ARN})
        self.assertEqual({s["Action"] for s in p["Statement"]}, {"codebuild:StartBuild"})
        self.assertEqual([s for s in p["Statement"] if s["Effect"] == "Allow" and s.get("Condition")], [])


if __name__ == "__main__":
    unittest.main()
