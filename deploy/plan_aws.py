#!/usr/bin/env python3
"""plan_aws.py REGION ARG...: aws for `deploy/aws.sh plan`. A call that only reads goes to aws as it is. Any other is
never sent: what it would move is written to the file PLAN names, a line each, by the names of settings, statements
and arguments, and never a value. What can be compared with what stands is, and "as it is" says that nothing moves.
"""
import json
import os
import re
import subprocess
import sys

READS = re.compile(r"(describe|get|list|head|wait)(-|$)")
# A read whose answer is a secret or a way in, by what its name says it gives: held back like a write.
SECRET = re.compile(r"secret-value|parameter|token|password|credential")


def parts(args):
    """The service and the operation, and the options with their values."""
    pos, opts, i = [], {}, 0
    while i < len(args):
        if args[i].startswith("--"):
            if i + 1 < len(args) and not args[i + 1].startswith("--"):
                opts[args[i]] = args[i + 1]
                i += 1
            else:
                opts[args[i]] = ""
        else:
            pos.append(args[i])
        i += 1
    return " ".join(pos[:2]), opts


def body(value):
    """A JSON argument, given as it is or as file://PATH. None where it isn't JSON."""
    try:
        if value.startswith("file://"):
            with open(value[len("file://"):]) as f:
                value = f.read()
        return json.loads(value)
    except (OSError, ValueError):
        return None


def ask(region, *args):
    """What stands, as JSON; None where it isn't there or can't be read."""
    r = subprocess.run(["aws", "--region", region, *args, "--output", "json"], capture_output=True, text=True)
    try:
        return json.loads(r.stdout) if r.returncode == 0 else None
    except ValueError:
        return None


def moved(old, new):
    """Lines for what comes, goes and changes between two dicts, by name."""
    out = [f"    comes: {k}" for k in sorted(set(new) - set(old))]
    out += [f"    goes: {k}" for k in sorted(set(old) - set(new))]
    return out + [f"    changes: {k}" for k in sorted(set(old) & set(new)) if old[k] != new[k]]


def statements(policy):
    """A policy's statements by their whole text, each with a name to say it by."""
    st = policy.get("Statement", [])
    named = {}
    for s in st if isinstance(st, list) else [st]:
        a = s.get("Action", [])
        named[json.dumps(s, sort_keys=True)] = f"{s.get('Sid') or 'a statement'} ({', '.join([a] if isinstance(a, str) else a)})"
    return named


def lines(region, call, o):
    """What this call would move."""
    if call == "lambda update-function-configuration" and "--environment" in o:
        new = body(o["--environment"])
        old = ask(region, "lambda", "get-function-configuration", "--function-name", o["--function-name"], "--query", "Environment.Variables")
        if new is None or old is None:
            return [f"{call}: the settings couldn't be compared"]
        m = moved(old, new["Variables"])
        return [f"settings: {len(old)} now, {len(new['Variables'])} then" + ("" if m else ", as they are"), *m]
    old = new = None
    if call == "iam put-role-policy":
        what = f"the role {o['--role-name']}'s policy {o['--policy-name']}"
        new = body(o["--policy-document"])
        old = (ask(region, "iam", "get-role-policy", "--role-name", o["--role-name"], "--policy-name", o["--policy-name"]) or {}).get("PolicyDocument")
    elif call == "kms put-key-policy":
        what, new = "a key's policy", body(o["--policy"])
        old = (ask(region, "kms", "get-key-policy", "--key-id", o["--key-id"], "--policy-name", "default") or {}).get("Policy")
        old = json.loads(old) if old else None
    else:
        return [f"{call}: {', '.join(sorted(k[2:] for k in o if k not in ('--query', '--output')))}"]
    if new is None or old is None:
        return [f"{what}: made anew, or it couldn't be compared"]
    a, b = statements(old), statements(new)
    m = [f"    comes: {b[s]}" for s in b if s not in a] + [f"    goes: {a[s]}" for s in a if s not in b]
    return [what + ("" if m else ", as it is"), *m]


def main():
    region, args = sys.argv[1], sys.argv[2:]
    call, opts = parts(args)
    op = call.split(" ")[-1]
    if READS.match(op) and not SECRET.search(op):
        os.execvp("aws", ["aws", "--region", region, "--output", "text", *args])
    with open(os.environ["PLAN"], "a") as f:
        f.write("".join(f"  {line}\n" for line in lines(region, call, opts)))
    if op == "publish-version":
        print("the next one")


if __name__ == "__main__":
    main()
