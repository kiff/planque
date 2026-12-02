"""verify.py <builds.json> <buildspec> <sha> <image> <compute> <type> <role>: the build that made a commit's images,
checked against deploy/planque-images/aws.sh before the press deploys them.

It takes the newest successful build of that commit (SHA its variable) and refuses it unless it ran as the script
defines it: the script's buildspec (by sha256), no source, the image, compute and type, privileged, no image,
certificate or credential override, SHA its only variable, no debug session, no file system, no cache, no VPC, the
build role, no secondary source. Then it needs the digest of all three images, and the Chromium version of the two
that hold Chromium, in the build's own record. It prints {build, tag, digests, chromium} as JSON, or exits with why.
"""
import hashlib
import json
import sys

IMAGES = ("BROWSER", "PAY_TASK", "PAY_PROXY")
WITH_CHROMIUM = ("BROWSER", "PAY_TASK")


def variables(b):
    return {v["name"]: v["value"] for v in b.get("environment", {}).get("environmentVariables", [])}


def refusals(b, spec, image, compute, envtype, role):
    env, src = b.get("environment", {}), b.get("source", {})
    why = []
    if hashlib.sha256(src.get("buildspec", "").encode()).hexdigest() != hashlib.sha256(spec.encode()).hexdigest():
        why.append("its buildspec isn't this script's")
    if src.get("type") != "NO_SOURCE":
        why.append("it had a source")
    if env.get("image") != image or env.get("computeType") != compute or env.get("type") != envtype:
        why.append("another image or compute")
    if env.get("privilegedMode") is not True:
        why.append("not privileged as defined")
    if env.get("certificate") or env.get("registryCredential") or env.get("imagePullCredentialsType", "CODEBUILD") != "CODEBUILD":
        why.append("an image, certificate or credential override")
    if set(variables(b)) != {"SHA"}:
        why.append("variables other than SHA")
    if (b.get("debugSession") or {}).get("sessionEnabled"):
        why.append("a debug session")
    if b.get("fileSystemLocations"):
        why.append("a file system")
    if (b.get("cache") or {}).get("type", "NO_CACHE") != "NO_CACHE":
        why.append("a cache")
    if (b.get("vpcConfig") or {}).get("vpcId"):
        why.append("a VPC")
    if b.get("serviceRole") != role:
        why.append("another role")
    if b.get("secondarySources") or b.get("secondaryArtifacts") or b.get("secondarySourceVersions"):
        why.append("a secondary source")
    return why


def verify(builds, spec, sha, image, compute, envtype, role):
    mine = [b for b in builds if b.get("buildStatus") == "SUCCEEDED" and variables(b).get("SHA") == sha]
    if not mine:
        raise SystemExit(f"no successful build of {sha}: start one with deploy/planque-images/aws.sh start {sha}")
    b = max(mine, key=lambda b: str(b.get("endTime", "")))
    why = refusals(b, spec, image, compute, envtype, role)
    if why:
        raise SystemExit(f"build {b['id']} of {sha} is refused: " + "; ".join(why))
    out = {v["name"]: v["value"] for v in b.get("exportedEnvironmentVariables", [])}
    if not out.get("IMAGE_TAG", "").startswith(sha + "-"):
        raise SystemExit(f"build {b['id']} recorded no image tag for {sha}")
    for name in IMAGES:
        if not out.get("DIGEST_" + name, "").startswith("sha256:"):
            raise SystemExit(f"build {b['id']} recorded no digest for {name.lower()}")
    for name in WITH_CHROMIUM:
        if not out.get("CHROMIUM_" + name) or out.get("CHROMIUM_" + name) == "none":
            raise SystemExit(f"build {b['id']} recorded no Chromium version for {name.lower()}: its image is refused")
    return {"build": b["id"], "tag": out["IMAGE_TAG"], "digests": {n: out["DIGEST_" + n] for n in IMAGES},
            "chromium": {n: out.get("CHROMIUM_" + n, "none") for n in IMAGES}}


if __name__ == "__main__":
    builds_f, spec_f, sha, image, compute, envtype, role = sys.argv[1:]
    print(json.dumps(verify(json.load(open(builds_f))["builds"], open(spec_f).read(), sha, image, compute, envtype, role)))
