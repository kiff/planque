"""start_policy.py <project arn>: the policy of planque-images-start, the role main's CI takes to start the image build.

It may start the build of planque-images and nothing else, and only as the project defines it: every override that
StartBuild takes is refused, except the variable SHA (the commit to build), which is the only one CI passes. So a
workflow that runs on main can't start a build with its own buildspec, source, image, privileged mode, role, cache,
artifacts or variables, and so can't push anything to the image repositories but the project's own build of a commit.

The keys are CodeBuild's StartBuild condition keys (AWS's Service Authorization Reference, "Actions defined by AWS
CodeBuild"). Each refused field is its own Deny statement with the Null operator: one statement with several Null keys
would deny only when all of them are present. verify.py still checks each build as defined before an image is used;
this refuses the start itself.

What remains open, as StartBuild has no condition key for it: sourceVersion, gitCloneDepth, the timeouts,
debugSessionEnabled and a variable's type. None reopens a build of another image or buildspec: the project has no
source and its buildspec clones main itself and checks the commit is on main; a debug session needs ssm:StartSession,
which the start role doesn't hold; SHA of another type (a secret's name) fails the buildspec's 40-hex check, and the
build role reads no secret.

Proved live once applied, as simulate can't show CodeBuild fills these keys from a real request: main's next build
starts, and one start under this role with an override (such as --privileged-mode-override true) is refused.

It prints the policy as JSON.
"""
import json
import sys

# The one variable CI may pass (images.yml, ci.yml: --environment-variables-override name=SHA).
VARIABLES = ("SHA",)

# StartBuild's override fields, by their condition keys: present in the request means refused.
REFUSED = (
    "codebuild:source",
    "codebuild:source.buildspec",
    "codebuild:source.location",
    "codebuild:source.auth.type",
    "codebuild:source.auth.resource",
    "codebuild:source.insecureSsl",
    "codebuild:secondarySources",
    "codebuild:secondarySources.buildspec",
    "codebuild:secondarySources.location",
    "codebuild:environment.image",
    "codebuild:environment.type",
    "codebuild:environment.computeType",
    "codebuild:environment.privilegedMode",
    "codebuild:environment.certificate",
    "codebuild:environment.registryCredential",
    "codebuild:environment.imagePullCredentialsType",
    "codebuild:environment.fleet.fleetArn",
    "codebuild:serviceRole",
    "codebuild:artifacts",
    "codebuild:artifacts.location",
    "codebuild:secondaryArtifacts",
    "codebuild:cache",
    "codebuild:cache.location",
    "codebuild:cache.type",
    "codebuild:logsConfig",
    "codebuild:logsConfig.s3Logs",
    "codebuild:encryptionKey",
    "codebuild:autoRetryLimit",
)


def start_policy(project_arn):
    deny = [{"Effect": "Deny", "Action": "codebuild:StartBuild", "Resource": project_arn,
             "Condition": {"Null": {key: "false"}}} for key in REFUSED]
    deny.append({"Effect": "Deny", "Action": "codebuild:StartBuild", "Resource": project_arn,
                 "Condition": {"ForAnyValue:StringNotEquals": {"codebuild:environment.environmentVariables.name": list(VARIABLES)}}})
    return {"Version": "2012-10-17",
            "Statement": [{"Effect": "Allow", "Action": "codebuild:StartBuild", "Resource": project_arn}] + deny}


if __name__ == "__main__":
    (arn,) = sys.argv[1:]
    print(json.dumps(start_policy(arn)))
