# Maintaining planque

## Repository controls

Verify these in GitHub settings; documentation files alone do not enforce them:

- Private vulnerability reporting, secret scanning, push protection, Dependabot
  alerts, and Dependabot security updates.
- A main-branch ruleset requiring pull requests, at least one independent
  approval, review of the latest changes, resolved review conversations, and
  the relevant CI checks. Restrict force pushes and branch deletion.
- Read-only default workflow token permissions. Give a job additional access
  only where needed; never expose secrets to untrusted pull-request code.

[GitHub's repository security guide](https://docs.github.com/en/code-security/getting-started/quickstart-for-securing-your-repository)
explains the settings. CODEOWNERS routes reviews; it does not replace a ruleset.
Dependabot opens update PRs; updates still require review and CI. Do not add
blanket auto-merge or workflow approval for external contributions.

## Before merging

Check the final diff, review state, and required CI. Resolve requested changes;
a change after approval may require another review. Check dependency and
workflow changes for changes in permissions or secret access. Keep unrelated
work out of the PR.

For changes to grants, device verification, permits, token handling, relay
execution, or expiry, review failure and concurrent paths as well as success.
Use fake services for regression coverage before any separately authorized
live check.

## Before a release

1. Resolve release-blocking findings or document the evidence that rules them out.
2. Gather the entries (`bash tools/changelog-fold.sh`) and review Unreleased in
   CHANGELOG.md; include behavior, compatibility changes,
   migration or dependency order, and disclosed security fixes.
3. Tag and describe the exact reviewed commit when making a versioned release.
   Keep build, source version, and deployed revision traceable. Do not label
   unverified work as shipped.
4. Verify the resulting artifact and deployment using authorized test accounts.
   Do not close a rollout issue solely because a PR merged.

Use [SECURITY.md](../SECURITY.md) for private reports and coordinated disclosure.

## Running and deploying

```sh
deploy/aws.sh up                 # the hosted deployment
```

**Each merge to `main` deploys planque's code** (CI's `deploy` job, once the repository
variable `PLANQUE_DEPLOY` is `on` and the secret `AWS_DEPLOY_ROLE` names the deploy role):
the function is built as `deploy/aws.sh` builds it, its code replaced, and planque checked
live (`/healthz` answers 200, an unsigned read of a catalog 401). If it doesn't answer so,
the code it ran before is put back. Code only: the function's configuration, table, keys
and schedule stay as `deploy/aws.sh up` set them, so a change to those still needs it.

Before it, `deploy/aws.sh plan`, given the same variables, says what `up` would move and changes nothing: each setting that comes, goes
or changes, and each statement of a policy, by name and never by value. A call that writes is held back and listed by its arguments' names.
It reads a planque that's up, and stops at a part that isn't made yet.

**What that run does with the other parts.** Its last step names each part the merge changed that isn't live, and is
red only for one that nothing holds for anybody:

- **The hosted browser's worker** goes to its gate: its image is built, checked and scanned by a run of its own
  (`images.yml`), which stops before the `worker` environment's approval and rolls only after it. The deploy's run
  says so with the commit, as a warning, and ends. A run whose image fails its scan is itself red, and one approved
  after a newer worker went live changes nothing. A commit
  that isn't on main is refused before anything is built, and again before the
  roll (`tools/on-main.sh`).
- **The test shop and the fake vendor** are rolled with planque, their code alone, once the repository variable
  `PLANQUE_TEST_SERVICES` is `on` and the deploy role may read and update the code of those two functions. Until
  then, or when one fails, it's a warning with its deploy.
- **The pay task and its proxy** go to a gate of their own in the same run, the environment `pay`, once the repository
  variable `PLANQUE_PAY_GATE` is `on` and the role `planque-pay-roll` exists (`weekly.sh roles`, its ARN in that
  environment's secret `AWS_PAY_ROLL_ROLE`). Make the environment first, with its reviewer: GitHub makes a missing one
  with none. An approval of the browser is never one for what pays: each image of the pay
  task has a yes of its own, and the run's last line says which images went live, by digest. The proxy goes first: the new one comes up beside the old, which stops once no payment runs. The
  new task checks the pay network under a family of its own, and is registered for payments only when that holds. If any
  of it fails, the proxy goes back. Until then they're deployed by hand (`deploy/pay/aws.sh`), and keep the run red until they are.
- **planque's configuration** is deployed by hand, and keeps the run red until it is.

**Rollback in a second, behind a live alias** (`PLANQUE_ALIAS`, e.g. `live`). With it,
`deploy/aws.sh up` publishes each version and points the alias at it, and the function
URL, its public permissions, the relay's WebSocket API and the hourly sweep all call the
alias. CI's deploy (with the repository variable `PLANQUE_ALIAS` set) publishes the new code
as a version, moves the alias, and checks `/healthz` answers 200 **with this commit**
(`commit`) and the catalog 401. Otherwise it moves the alias back to the version it was
on, with no upload, and puts that version's code back as the function's unpublished code, so
no later publish takes the failed build live. By hand:

```sh
PLANQUE_ALIAS=live PLANQUE_PUBLIC_URL=https://planque.kiff.dev deploy/aws.sh rollback      # the newest earlier version
PLANQUE_ALIAS=live PLANQUE_PUBLIC_URL=https://planque.kiff.dev deploy/aws.sh rollback 41   # that version
```

A version keeps the settings it was published with as well as its code, so going back to it
brings its settings back too: a safety setting turned on since (`PLANQUE_ENFORCE_PINS`,
`PLANQUE_KIFF_SWITCHES`, …) would go off. `rollback` first compares the two versions' settings.
When any differs it prints the names (never a value), moves nothing, and refuses unless
`--with-config` is added after those settings were read on both versions. To keep today's
settings on earlier code, deploy that commit instead.

KIFF lets some looks run without asking because planque takes the way in out of their answers
(a download that signs its reader in, a page that lets its holder pay). An earlier version that
leaves out fewer of them would hand those to a taf. So each version carries the list of what it
takes out (`links-left-out.tsv`, the file that KIFF's own tables are held to), and `rollback`
compares the two versions' lists: when the earlier one lacks a line, it names the app, the tool
and the field, moves nothing, and refuses. Have KIFF ask for each of those looks again, read
that back, then add `--with-links`. A version published before the lists were carried can't be
compared, and is refused the same way.

It reads the alias back and prints `/healthz` (its `commit`). planque's records only gain
fields, so an earlier version reads what a later one wrote. A change that can't be rolled
back over its data says so in its pull request.

**Moving the live planque onto the alias (an AWS change, made on the owner's yes):**
1. Give the deploy role `lambda:PublishVersion`, `lambda:GetAlias` and `lambda:UpdateAlias`.
2. Run `PLANQUE_ALIAS=live deploy/aws.sh up`. It prints the alias's function URL, a new address.
3. Point the CDN's origin for planque's public name at that URL, and read `/healthz` back through the public name.
4. Set the repository variable `PLANQUE_ALIAS=live`, and keep `PLANQUE_ALIAS=live` on every later `deploy/aws.sh up`.
5. Once nothing calls the old unqualified function URL: remove its `url`, `url-invoke` and
   `chrome-ws` permissions on the unqualified function, read the old address back (it answers
   403), then delete that function URL.

Configuration is in `cmd/planque/main.go`. The hosted deployment's table
keeps point-in-time recovery and deletion protection on: each
`deploy/aws.sh up` asks for both, so a table rebuilt or changed by hand gets
them back. `down` leaves planque's table while its protection is on, and
says so; a person turns it off first
(`update-table --no-deletion-protection-enabled`).

A read or write the table throttles is sent again, at most 6 times, after
200 ms doubling to 5 s: a throttle means nothing was written. A write whose
answer was lost is never sent again. The one-time clean-up of answers kept
before the 24-hour limit runs last in the hourly sweep, page by page, within
a time budget and paced so one account's records aren't throttled, carries on
from its saved cursor at the next sweep, and its warning names the call that
stopped it. It needs `dynamodb:Scan`, which `deploy/aws.sh up` gives the
function's role; a code-only deploy doesn't.

**The live check** (`live/`) runs against a payment provider's real MCP server
in test mode and the hosted planque. Until KIFF ships the connector key role, KIFF is
the stand-in in `internal/fakes`, deployed with `FAKEKIFF=1 deploy/aws.sh up`.
It enrols a phone, asks for the provider, approves, waits for the sign-in at
the provider, then: a refund inside the Card goes through, one outside it is
never sent, permits for other arguments, another account, another audience,
expired or missing send nothing, a replayed permit gets the first answer,
parallel calls on several instances refresh the token once (the
rotated refresh token is kept), disconnecting revokes the token at the provider
(which then answers it with 401), and the export's signature verifies.

## The live index

The table's `live` index (`deploy/aws.sh` adds it, and waits until it's active)
holds each connection that an owner's list shows, so the list and what reads
live ones alone don't read the ended ones. There is no other way to read them.

- **A record gets its key with each save.** An account's older records get
  theirs once, at its first read. Two marks then say it's done: `LIVEGSI` and
  `LISTGSI`.
- **It's a moment behind the table.** So the list takes from it which
  connections there are, and reads each from the table itself. What decides
  whether a sign-in may be given back also reads the `LIVE#` rows, which are
  written with each save and aren't behind.
- **Back, to a version that has the switch** (`PLANQUE_LIVE_GSI`): set it to
  `on` there, or that version reads every record the account ever had.
- **Back, to a version from before the list used the index:** that version
  gives a failed connection no key. Before a newer one is live again, delete
  each account's `LISTGSI` record: the next read then gives every record its
  key once more. Left there, a connection that failed in between would be
  missing from the list.

## A tool's definition, kept once

What a tool is, in its app's words and fields, is most of a connection's
record, and one record holds the same definition at up to five places. It can
stand once in the account instead, as a `DEFINITION#` item named by the SHA-256
of its bytes, and the records then name it (`internal/planque/definitions.go`).

- **Each save writes the newer form,** and the older one is still read. A
  definition is written before the record that names it, unless it was found
  there when the record was read: one that was lost is written again as soon as
  its app gives it again. An account's older records are written again at its
  owner's list, four at a time.
- **Back:** to the version before, which reads both forms and writes the older
  one, and to nothing before that. A record is whole again at its next save
  there. `DEFINITION#` items then stay where they are, in use or not.
- **A definition is looked for in the record's own account alone,** and counts
  only while its bytes are what its name says. One that's missing leaves its
  connection with no tool to list or call (`definition_unread`), and with its
  name kept, so nothing is lost. It can still be disconnected. The log says
  "a tool's definition isn't there, or isn't what its name says".
- **They're read only for whoever lists or calls a tool** (`loadGrant`), all
  of a connection's in one request. Whoever asks whether a connection lives, or on which sign-in
  it is, reads its record alone (`loadRecord`): the hourly sweep does.
- **One that no record of its account names goes after a day,** at the
  owner's first list of a day. Where a record of the account can't be read,
  none goes.
- **They go with the account:** its erasure takes every item under it.

## The first end-to-end

What the first end-to-end had to do.

- From kiff/tafs' setup chat, an owner connects a payment provider through its
  MCP server:
  1. the approval on the phone;
  2. the provider's own sign-in;
  3. the token in planque;
  4. a refund inside the Card goes through;
  5. a refund outside it is never sent.
- A call without a valid permit, with a permit for another call or account,
  or with an expired permit sends nothing. A test covers each case.
- A grant request the phone didn't sign creates nothing.
- Disconnecting revokes the token at the vendor and deletes it here.
- The signed approvals can be exported as evidence of human oversight.
