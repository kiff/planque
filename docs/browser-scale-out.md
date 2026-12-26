# The hosted browser, scaled out

A design. Section 1 is built (`internal/planque/browser_pace.go`). Section 2's setter and planque's asks are built (`cmd/browsersetter`, `internal/planque/browser_pool.go`, behind `PLANQUE_BROWSER_SETTER`); the setter's function, its role, planque's grant, the alarm, its rule and the budget alert are made by `deploy/browsersetter/aws.sh`, which reads every role back and runs only on the owner's go. Section 3's line is built with section 8's check at it (`internal/planque/browser_line.go`, with browser holds on; as built, at the end of section 3). Section 8's hold at the lease and its settle at the close are built (`internal/planque/browser_holds.go`, behind `PLANQUE_BROWSER_HOLDS`), and with them on and a pool setter an account has no per-account cap; its check at the line is built with the line. Section 8 amends sections 1, 2, 3, 5, 6 and 7: the hosted browser has no cap, grows with demand, and is paid in credits. Before it, the hosted browser serves **one session at a time, across every account**: one worker task runs (`BROWSER_TASKS=1`), each task serves one session in its life, and a second caller is told to wait (`browser_busy` with `retry_after`). This is how it serves many people at once on the same worker, with every guarantee as it is: the view-act block, the form hold, KIFF's receipts, one session per task, a fresh profile each time.

## Why it was one at a time

The cap wasn't the number of tasks. It's each site's spacing, the agent's promise to every site: one page at a time on a site, and its `robots.txt` crawl-delay, at least the agent's least gap (`browserworker/agent.go`).
- A task keeps that spacing in its own memory.
- With the warm browser on, planque handed it from one session to the next through one global lease (`BROWSERS / LEASE#0`). Every hosted session took that lease, so the sessions ran one after another.
- That's why `deploy/browserworker/aws.sh` refused more than two tasks: more would only wait. With section 1 it takes up to 10 with the warm browser on, until planque sets the count itself (section 2).

So scaling out is first a change to where the spacing lives. The task count comes after.

## 1. Spacing per site, not one lease for all

The one global lease becomes **one lease per site**, in planque's store.
- **A site's record** (`BROWSERSITE#<registrable domain>`) holds only that site's lease: which session holds it, and until when.
- **Every host is paced by exactly one record, its own slot** (`BROWSERPACE#<registrable domain>` / `<host>`, so a session reads its sites' slots in one query each). A session starts with its hosts' slots, and its close writes back each host's last page from the worker's pace, never later than planque's own now. **No other session loads a page on a leased site's host while the lease is held**, so the slots need no write between a session's start and its close:
  - the worker's browser reaches only its session's sites, through its proxy (`browserworker/proxy.go`), so a redirect or an embedded page off them loads nothing;
  - a page host gets only the worker's own fetch of an asset, never a page (`browserworker/assets.go`), and the spacing counts pages only;
  - every hosted call and sign-in view is on a connection that lists its sites (`grantSitesRefusal`): one with none is refused before any browser starts.
  - **Only planque writes the slots, and the worker holds no store credential and no path to planque.** The worker has no task role at all, so a page exploit reaches no AWS credential, and that stays true. A worker's time is never kept past planque's own now, so nothing a page does can push a host's next page into the future and stall it for other accounts.
- **The lease key is a registrable domain** (`browser.RegistrableDomain`, planque's own copy of the Public Suffix List). At its start, a session leases the registrable domain of every site its connection lists. `www.otto.de` and `otto.de` lease `otto.de`, and sites that nest (`example.com` and `shop.example.com`, where `listed` lets one cover the other's hosts) take the same lease. So two sessions can never reach the same host of a listed site at once. It's coarser than the per-host spacing (two subdomains of one domain wait for each other), and that's the price of a key that can't be split around. A session reads only the slots of the hosts it reaches.
  - Two sessions on **different** sites run at once.
  - Two on the **same** site run one after the other, so "one page at a time on a site" holds across tasks and accounts.
- **At its close, a session frees its leases**, after writing its hosts' slots. planque's check against the hosts it sent the session to is unchanged: a host outside them counts as lost.
- **A session that never hands back** (a task ended, a close failed) leaves its sites' leases taken. Each of those sites then waits its lease's end plus the longest spacing (60 seconds), as a fresh task does today.
- **Page hosts aren't leased.** Each listed site brings up to 12 page hosts (`page_hosts.txt`, `pageHostsOf`): asset hosts only, since the list rules bot checks out. Some of them serve many sites, so leasing them would put most sessions back in one line, as today. They stay outside the one-at-a-time promise, and their spacing is kept by their slots.
- **Taking the leases:** planque's store has no multi-item transaction (`Put` takes one condition), so a session's leases are taken one at a time, in sorted order. That's at most 20, one per listed site, since page hosts aren't leased. If any is held, the ones already taken are freed at once, and the session waits in line (section 3). No session waits while holding part of a set, so two sessions can't block each other.
- **The spacing PR's tests** (`browser_site_test.go`, `browser_pace_test.go`):
  - two sessions listing `example.com` and `shop.example.com` don't run at once, and sites under other domains do;
  - a set taken halfway is freed before the wait;
  - a session's site leases last as long as its call, and a session that rests holds none (`browser_rest_test.go`);
  - a slot keeps only its host and its time, and never moves earlier;
  - a session that never handed back leaves its sites waiting the longest spacing;
  - the worker's own tests already hold the rest: a redirect off the sites reaches nothing (`TestWorkerRefusesARedirectOffTheSites`), and a page host gets only asset fetches (`assets_test.go`).
- **The shared records carry only times:** a host's slot, its last page's time; a site's lease, a random holder id and its end. Neither ever carries a URL, a path, a query, an account or anything a page said. They're shared across accounts, so an address in one would hand one account's page to another's session.
- **One session can't hold a site for long.** A session's site leases last exactly as long as its own lease on the account's browser, which planque already bounds by kind:
  - a taf's call: its deadline plus 30 seconds, at most 5 minutes;
  - the owner's sign-in view, or a send handed to the person: 10 minutes;
  - a sign-in's health check: 1 minute (`healthLease`, `internal/planque/health.go`).
  - So no session holds any site past 10 minutes, and a call's session (most of them) about a minute. A session that ends sooner frees its sites at once.
  - A browser connection lists at most 20 sites, so that's the most one session can hold.
  - The lease is taken before the call's pages are known (a step acts on the page the session restores, not on an address in the call), so the bound is the hold time, not a count of sites.
- **Turns on a busy site:** a session that finds a site held waits in the line of section 3, which takes accounts in turn for each site (section 8), so one account's sessions can't take a site again and again ahead of another's. Until that line is in (the third PR), it's refused as busy with its seconds, as today.
- **Once spacing comes from the store, a fresh task no longer needs to wait a minute before its first session** (`NotBefore`): it's handed the spacing it needs. The wait stays until every running planque has this section, and goes in its own change after.
- The account's own cap: 1 to 3 sessions per account (`PLANQUE_BROWSER_SESSIONS`) while browser holds are off. With them on (`PLANQUE_BROWSER_HOLDS`) and a pool setter (`PLANQUE_BROWSER_SETTER`), there's none: each session holds its own credits first, as section 8 has it, and takes its own lease record. Holds with no setter keep the cap, since a fixed pool can't grow. A plain read runs no browser and isn't counted as one: it has a lease of its own, one at a time for each account (`skPlainLease`), so a look at a product never ends the browser its run is in.

## 2. Tasks from a minimum to a maximum, set by planque

**The pick: planque sets the worker service's desired count itself (`UpdateService`), between a minimum and a maximum.** It doesn't use ECS target tracking.

- **Why:**
  - Each task serves one browser session and then ends (a plain read runs no browser, and leaves its task as it was), so the demand is exactly planque's leases: sessions running, plus sessions waiting, plus a few spare. planque knows that number the moment a session asks.
  - ECS autoscaling works from CloudWatch metrics (CPU, or a custom metric), which lag one to three minutes. CPU says nothing about a task that serves one session.
  - The service still does what it does well: it replaces each task that ends, it spreads tasks over the two zones, and it's what planque's worker address resolves to (`browser.Client.tasks`).
- **How:**
  - On each session's start and close, planque asks for the desired count to be running + waiting + spare, clamped to `[min, max]`. It's rate-limited to one change every few seconds and never lowered below what's running.
  - **The ceiling holds outside planque. planque never calls ECS itself.** `UpdateService` can set any count and can also change the task definition or the network, and no IAM condition limits the count. So:
    - **A small setter function** of its own holds `ecs:UpdateService` on that one service and, for scale-in protection (below), `ecs:UpdateTaskProtection` on the worker cluster's tasks, and nothing else. For the count, it takes one number. It clamps it to the minimum and maximum in its own settings (`BROWSER_MIN_TASKS`, `BROWSER_MAX_TASKS`, set by the deploy), and calls `UpdateService` with the desired count only: never a task definition, network or other field.
    - planque's role may only invoke that function. A bug in planque, or a stolen planque credential, can ask for any count but get no more than the maximum, and can't change what runs.
    - **A backstop outside both:** an alarm on the service's running task count above the maximum alerts. An alarm can't call `UpdateService` itself, so its state change goes to a rule that may only invoke the setter, with the minimum. A budget alert fires at the month's approved cost.
    - **Tested:** the setter's own tests refuse a count above the maximum (clamped) and send nothing but the count. The deploy's plan reads back the setter's, planque's and the worker's policies and refuses any other ECS action.
    - **The deploy, as built** (`deploy/browsersetter/aws.sh`): plan by default. `up` needs `BROWSER_SETTER_APPLY=1`, the alert topic and the month's approved cost. It refuses a maximum past 10 (a raise is an edit, reviewed, with its cost), and needs the warm browser on and the worker's service up. The read-back (`browsersetter check-roles`) refuses the setter's role on any grant but its five, each bound to the worker's service, cluster, tasks or the pool's key, and planque's role or a worker task role on any ECS action, any service wildcard that can match ECS included (the pay task's `RunTask` excepted, on its own definition family in its own cluster only). The alarm reads Container Insights' running task count, which the deploy turns on for the worker cluster. Once the setter is up, the worker's own deploy keeps the service's count on a roll, never `BROWSER_TASKS`.
    - **As built** (`cmd/browsersetter`, `internal/browsersetter`): an ask is `{"count": n}` or `{"protect": "<run>"}`, and nothing else; any other field, both, or neither is refused before any call. The pool's records (`internal/browserpool`) are one per running session under one key, `BROWSERPOOL`, each lapsing with its session's lease, so the sessions running are a read of the live ones and no count can drift. planque asks for running + spare (no session waits in its store until section 3), a rise at once and a fall at most every 30 seconds, and never a fall while a running session's task isn't protected, a session still starting included. A session is in the pool only once its credits are held: one KIFF refused never raises the count. A setter that fails or doesn't answer within 2 seconds never fails a session: it runs on the tasks there are.
  - **A task with a session is protected from scale-in** (ECS task scale-in protection), so lowering the count only ever stops idle tasks.
    - **The worker's role gets no ECS action at all.** The worker runs pages from the web, so anything its task role can do is reachable from a browser exploit, and `ecs:UpdateTaskProtection` sets protection both on and off: from a worker, it could switch off another account's task and let scale-in stop that session mid-run, form hold included.
    - **planque protects the task through the setter.** When planque leases a session to a task, it knows which task that is, so it asks the setter to protect that task. The setter holds `ecs:UpdateTaskProtection` on the worker cluster's tasks (the pay task's cluster is separate), and:
      - it sets protection on only, with an expiry of at most one session's longest life (10 minutes), and never off (an expiry ends it);
      - it refuses a task that holds no live session from planque, read from that session's lease record (a read of that one kind of record, nothing else in the store).
      - **As built:** planque names the session's run, never a task. The setter reads that run's pool record (its role reads only the `BROWSERPOOL` key), takes the address the session started at, and finds the task at that address among the service's own running tasks (`ecs:ListTasks` and `ecs:DescribeTasks`, both reads on the worker's cluster). So an ask can only ever protect one of the service's tasks with a live session, and the worker reports nothing about itself. The protection lasts until the session's lease ends, at most 10 minutes, at least 1.
    - **Tested:** the setter refuses a task with no live session, clamps the expiry to 10 minutes and never sends protection off. The deploy's plan reads the worker's role back and refuses any ECS action on it.
    - **A run's session outlives its call** (`internal/planque/browser_run.go`). Each task serves one browser session, so a session that ended with each call cost a task per call, and the pool record lived only as long as the call. A run's open then ended its task, the count fell, and the run's next call, minutes later once the person had approved it, met no ready task ("settling") or a fresh browser. So a call made in a run keeps its session for the run's next call, up to 6 minutes after it (the 5-minute approval window and a minute): the worker keeps it, its own lease is held for the window, its sites' leases are given back while it rests (below), and its pool record stays live with its task protected for the window. Its credits aren't held over the wait: each call's seconds settle at the call's end, and the next call holds its own, so the wait between calls and the keep after the last one are never charged. The run's next call resumes it at the same task. Any other call of the grant (another run, a call in no run, a pay, a hand-over, the sign-in view) ends it first, its sign-ins sealed.
    - **A session that waits gives its sites back** (`internal/planque/browser_rest.go`, worker contract 12). Kept sites shut every other session out of a shop for the whole window, the same account's included, and a kept browser that lapsed added the longest spacing. So at a call's end the worker shuts the session's network and answers its hosts' last pages, planque writes them into the slots, and the sites' leases are freed. The next call takes them again, with the slots as they are by then, before the network is opened: no page moves in between, and the pause between two pages holds across the two sessions. It takes no place in the line for that, and a site in use is told as the line's wait. A held send rests the same way, and its person's yes takes the sites first. A payment, a call at work and the person's own view keep theirs.
- **Not chosen for launch:**
  - **`RunTask` per session,** as the pay task runs. Every session would cold-start (about a minute) unless we kept a pool, and then we'd be writing the service ourselves.
  - **Fargate Spot.** It's about 70% cheaper, but an interruption ends a session mid-run, a form hold included.

## 3. Waiting: a place in line, and words

- **When no task is free, or a site's lease is taken, a session waits in a queue** in planque's store, taking accounts in turn (section 8): for a free task, and for each site's lease. It isn't refused at once.
- **Inside KIFF's forward timeout,** the call waits for a task, building on the existing "settling" wait. A task that's starting is a wait, never "down".
- **Past that,** the call is refused as `browser_busy` with nothing sent. It carries:
  - `retry_after`, from its place and the median session length;
  - `place`, only while it waits for a task: its place in the one line every account shares. It's a count across all accounts and carries nothing else: no account, site or session;
  - `reason`: `waiting` or `settling`, and `site_busy` only when the session holding the site is the same account's.
- **Nothing in an answer or a line tells one account about another's session.** A site held by another account is said as a plain wait ("waiting for a browser, about 2 minutes"), never as a busy site. On a niche site, such as a company's own domain, "busy" would say someone else is there.
- **The pace wait is the one cross-account signal we accept.** When another account's session just used a host, the next session's page on it waits out that host's spacing, up to 60 seconds more. That's true of a listed site's host and of a page host's slot alike, since both are shared across accounts, and a page host that serves one niche site says as much as the site itself. Every such wait is said in the same words as a wait for a browser, never as a site's or host's pace. All it can tell is that someone, on any account, used that host within its spacing, and its words can't tell it apart from a wait for a free task.
- **The taf waits it out,** as it does today. The run shows one line, never a silent hang, for example: "Waiting for a browser: 3rd in line, about 2 minutes." The words go through review in every language.
- **When the maximum is reached,** new sessions queue and the line says so. As built, every call that has to wait is refused as busy at once, with nothing sent, and the taf tries again at its `retry_after`. There's no longest wait: a place lapses only when its taf stops coming back (below).

**As built** (`internal/planque/browser_line.go`, with `PLANQUE_BROWSER_HOLDS` on; off, the busy answer is as before):
- **A place is kept for its grant**, never an account or session a call names: a taf's retry comes as a new operation, so the grant is what finds its place again. It lapses at twice its `retry_after`.
- **The turn:** a session tries only when no place ahead of it waits for one of its sites, and fewer places ahead of it wait for a task than there are spare tasks. One with no place is behind every place.
- **The check:** a place is taken only after KIFF's `POST /v1/browser/holds/check` with this session's bound and the account's places already waiting, under the account's lock (`LOCK#<tenant>`, a conditional write). The lock is freed only once the new place is written, so another of the account's sessions asking meanwhile waits with no place and no check of its own. A refusal, no answer, a connector key that can't be opened, or a line that can't be read under the lock is `browser_credits` with nothing sent, and nothing waits.
- **At its turn,** the session takes its own credit hold (section 8). A hold refused then answers `browser_credits` and the place leaves the line, so it never blocks its site for anyone. A start no task takes comes back with the place it had, when it joined and the bound it was checked for, and no second check, since its own hold covered that bound a moment before.
- **The answer:** `browser_busy`, `sent: false`, with `place`, `reason` (`waiting`, or `settling` while a fresh task gets ready) and `retry_after` from 20 to 120 seconds: at least 20 seconds for each place ahead, since a busy attempt still counts toward a Card's daily count, and never past the 180 seconds the taf's runtime waits once on its own.
- **The pool:** the places count as waiting in the setter's count (section 2). A session leaves the line when its credits are held, and only then is it in the pool.
- **Not yet:** the words "Waiting for a browser: 3rd in line, about 2 minutes" in the apps are tafs's, from `place` and `retry_after`. A sign-in view and a hand-over are the owner's own and take no place.

## 4. Isolation (unchanged, and stated)

- One browser session per task. The task ends with it, and no state is kept between sessions. A plain read runs no browser and keeps no state: it's served alone, before the task's browser session and never after it.
- A fresh browser profile each time, on the task's own `/tmp`, which ends with the task. The root filesystem is read-only.
- The task has no public IP and goes out through the NAT. It is never reachable from outside.
- The only things shared between sessions are each host's pace slot and each site's lease (times only). A session reads only the slots of the hosts it reaches.

## 5. Cost and limits

**A task is 1 vCPU and 2 GB, ARM64, on demand:**
- about $0.0323 per vCPU-hour plus $0.0035 per GB-hour, so **about $0.040 a task-hour, or $28.84 a month always on**;
- these are list prices for AWS eu-west-1 (Ireland), where planque is hosted, to be confirmed on the bill;
- tasks are billed while they run, so a pool that follows demand costs the hours used, plus its spare.

**At once:**

| At once | Tasks (with spare) | Cost a month if held all month | What it needs |
|---|---|---|---|
| 10 | 12 | about $350 | nothing new |
| 100 | 110 | about $3,200 | nothing new: 110 vCPU of the 512 vCPU Fargate quota; about 110 of the ~500 private IPs |
| 1,000 | 1,050 | about $30,300 | a Fargate vCPU quota raise (512 → at least 1,100), larger private subnets (two /24s give about 500 task IPs: /20s instead), a NAT gateway in the second zone |

- **"Held all month"** is the ceiling: that many sessions at once around the clock. Real use costs the task-hours used.
- **The NAT's data:** NAT gateways also bill each GB processed. Bytes per session aren't measured yet. That number should be read from the live worker before 100 at once.
- **Task starts:** a task takes about a minute to start, unmeasured. The spare pool covers that. ECS also limits how fast tasks launch, so a burst past the spare waits in line.

**At 10,000 users** (the assumptions are guesses, to replace with measured use):
- Say each person runs 2 browser sessions a day of 3 minutes each. That's 1,000 task-hours a day, about 42 sessions at once on average, and perhaps 170 at a busy hour.
- That's about $1,200 a month in task-hours, plus the spare and the NAT's data.
- It fits under the 512 vCPU quota and the current subnets, with the ceiling set at 200.

**How it backs off:**
- at the maximum, sessions queue (section 3);
- a site busy with another session queues only the sessions for that site;
- tasks that fail to start are retried by the service, and the line says the wait;
- nothing is ever sent while waiting.

## 6. What we measure, where it's seen, and when to raise

**Measured, codes and counts only.** No account, site, address or page is ever in these numbers.
- **planque counts, per hour and per day,** in its store:
  - sessions started and ended, and how each ended (closed, timed out, refused);
  - browser-minutes;
  - the peak number of sessions at once;
  - sessions that waited for a task, with their wait times (median, the 90th percentile, the longest);
  - minutes spent at the maximum.
- **The setter counts task-hours,** from every count it sets and when. Their cost comes from the task's price, about $0.040 a task-hour.
- **Kept 13 months,** so a month can be compared with the same month a year on.

**The owner's view in KIFF:** one "Hosted browser" panel on the admin side.
- **What it shows:**
  - today's and this month's numbers above;
  - this month's cost against the month's ceiling (the maximum × $28.84);
  - the current minimum, spare and maximum.
- **Where it reads from:** a read-only summary planque serves to KIFF only, counts and codes, on planque's existing KIFF-authenticated path. KIFF stores nothing new about a session.
- **When it's built:** it's the fourth PR, after the three in planque.

**When to raise (the rule for 11 and up).** The first values come from the guesses in section 5, and are set again from a week's measured session length:
- **Raise is suggested when either of these holds on 3 of the last 7 days:**
  - 5 or more sessions waited more than 2 minutes for a task (N = 2 minutes, M = 5);
  - the service sat at the maximum for more than 20% of an hour, in 3 or more hours of the day (X = 20%, Y = 3 days of 7).
- **Then KIFF shows "Raise to 20?"** with the new monthly ceiling (20 × $28.84 ≈ $577), and it goes to the owner for a yes. Nothing changes until the deploy sets the new maximum.
- **Lower is suggested** when the peak stayed under half the maximum for 14 days.
- **A raise past 100** also needs the limits in section 5 (the quota, the subnets, the NAT) checked first.

**The idle cost:**
- **Minimum 1:** with no one using it, one task stays up, about $29 a month (today's cost). The first session starts in seconds.
- **Minimum 0 is an option:** nothing runs and nothing is billed while idle. The first session after a quiet time then waits for a task to start, about a minute, unmeasured. That start time is measured before 0 is offered.
- **Launch keeps 1,** so the first person isn't the one who waits.

## 7. Launch

1. Per-site spacing first (section 1). Without it, more tasks would break the spacing promise, and the deploy keeps refusing more than two.
2. Then planque-set tasks, with **minimum 1, spare 1, maximum 10**: at most about $290 a month for tasks if 10 run all month, and the hours used otherwise. The setter, the alarm and the counts (section 6) come with it.
3. The wait line and its words (section 3), with the settling wait as its base.
4. KIFF's "Hosted browser" panel, with the raise rule (section 6).
5. Measure from the live worker before raising the maximum: start time, bytes per session, median session length.
6. Each raise of the maximum (by the rule in section 6) comes with its monthly cost and is approved before it's set. The hosted browser stays offered to test accounts until it's opened further.

**Turning it on for every account**, one step at a time, each read back before the next. While `PLANQUE_BROWSER_OFFER` is `test`, every step below reaches test accounts only:

1. **The setter:** `deploy/browsersetter/aws.sh up` with `BROWSER_SETTER_APPLY=1`, the alert topic and the month's budget. Then `check-roles` passes, and a `{"count":1}` ask is answered.
2. **planque names it:** `PLANQUE_BROWSER_SETTER` set to the setter's function. A test session's task is protected, and the pool's count follows the sessions running (`browsersetter` logs, Container Insights).
3. **Holds:** `PLANQUE_BROWSER_HOLDS=on`. A test session holds its credits before it starts, settles once at its close, and with no credits it's refused `browser_credits` and nothing starts. With the setter named, the per-account cap is gone, and the line takes accounts in turn.
4. **The Terms say what a browser minute costs:** KIFF's switch for that sentence is turned on and deployed. That comes before any account that isn't a test account can open a session.
5. **The offer:** `PLANQUE_BROWSER_OFFER=on`. A customer account's first session is read back: held, run, settled, and its credits counted once.

## 8. Elastic, paid in credits

**The hosted browser has no cap, grows with demand, and is paid in credits.** This section amends sections 1, 2, 3, 5, 6 and 7. The credits themselves (the rate, how a session's minutes are counted against an account, and what happens when they run out mid-run) are tafs cloud's own design. This section is the pool's.

**What goes:**
- **The per-account cap** `PLANQUE_BROWSER_SESSIONS` (1 to 3, section 1). An account runs as many sessions at once as its credits cover, with no per-account cap: the hosted browser has no cap, grows with demand, and is paid in credits. The line takes accounts in turn (the pool, below).
- **The maximum as a limit on people** (sections 2, 6 and 7). A ceiling stays, but only as the safety net for what AWS and the bill can hold. It's no longer the number of people served at once.

**What an account may start:**
- **Credits are held, not only checked.** When planque takes a session's leases (section 1), never earlier while it waits in line (section 3), it asks tafs cloud to hold that session's longest hold against the account: the bound section 1 already sets by kind (a taf's call at most 5 minutes, a sign-in view or a send handed to the person 10 minutes). At the close, the hold settles to what the session used. Sessions that start together each take their own hold, so together they can never start more than the account's credits pay for. How tafs cloud keeps a hold is its own design.
- **Whose credits:** a check (below) and a hold are always against the session's own account, the tenant planque reads from the session's grant, never an account or an amount named by the taf or the call. planque asks tafs cloud server to server, with its own key, as it does for the picture and privacy reads (`PLANQUE_PICTURES_URL`, `PLANQUE_GPC_URL`), never through the taf, the call or the worker.
- If the hold is refused, the session is refused with nothing sent, its leases are freed at once, and the run says why in the same words as a credit refusal anywhere else. It never says "busy", because nothing was waiting. **A hold tafs cloud doesn't answer** (an error or a timeout) is refused the same way: no answer is never taken as credit.
- **Credits are checked when a session joins the line.** Before a session takes a place in line (section 3), planque asks tafs cloud whether the account's credits cover that session's longest hold **plus the longest holds of the account's sessions already waiting or running**. This is a check, not a hold: nothing is kept against the account while it waits. Because it counts what the account already has in line and running, the sessions an account adds to the line are bounded by its credits, not by how often it asks.
  - A session that fails the check, or gets no answer, is refused with nothing sent, in the same credit-refusal words, and never joins the line.
  - **Only checked sessions count toward the waiting count** that sets the desired count (the pool, below). An account with no credits, or a taf starting sessions in a loop, can't grow the pool on planque's cost or push other accounts back in line.
  - **One step:** the check and the place in line are taken under one lock for the account (or one conditional write), so N asks at the same moment can't each pass against the same line.
  - **Each hold counted once:** a running session's hold is already held against the account (above). If the credits tafs cloud answers with already net out those holds, the check doesn't add them again.
  - The hold at the lease still bounds what an account's sessions start, if its credits change while they wait.
  - **The tests:**
    - an account with no credits and N sessions asking leaves the desired count unchanged, and none of them is in line;
    - an account whose credits cover one session, with N sessions asking at once, adds exactly one to the waiting count. The other N−1 are refused in the credit words, and none of them is in line.
- **A sign-in's health check** (a 1-minute lease, at most once a day for each connection and site, `internal/planque/health.go`) is planque's own cost, like the spare. It takes no hold and is never refused for credits, so an account with none still hears that a saved sign-in is about to stop working.
- A session that started is never stopped for credits mid-page. What happens to the taf's next step when credits run out is tafs cloud's half (the account's card limit).
- **The count, here:** a session costs from its lease to its close, in whole seconds, because that's the time its task is held. A session that never hands back is counted to its lease's end, the most it could have held, which is also what its hold covered. **A hold that's never settled** (planque stops mid-session, so no close comes) settles to its full hold at its bound, the lease's end: never to zero, and never kept open past it.
- **Rounded once per run** (the owner's rate: 1 credit a minute, rounded up once per run with its AI credits). Each hold of a taf's call names the kiff/agents run KIFF signed on the call's permit (`run`), and a hand-over's later hold names the same run, so KIFF counts the run's browser seconds together and rounds them once with its AI credits: 20 calls of 5 s in one run use 2 credits, not 20. A session in no run (a sign-in view, a call whose permit names none) names none and is rounded on its own. The holds stay one a call: they only reserve.

**The pool (section 2, amended):**
- **planque still sets the desired count itself, through the setter**, as running + waiting + spare, where waiting counts only sessions that passed the credit check. With no per-account cap, the waiting count is what grows, and the pool follows it.
- **The ceiling stays outside planque**, as in section 2: the setter clamps to `BROWSER_MAX_TASKS`, the running-count alarm and the budget alert stay. It's set from the hard limits in section 5, not as a cap on people:
  - the Fargate vCPU quota (512 vCPU today, so fewer than 512 tasks, since planque's own tasks share it);
  - the private IPs in the worker subnets (about 500 with two /24s);
  - the month's approved cost.
- **At the ceiling, sessions wait in line** (section 3), with the same words and the same 10-minute longest wait, and **the line takes accounts in turn:** one session from each account that has one waiting, then round again. It doesn't take sessions in arrival order across accounts.
  - **One place a turn for each waiting account:** an account with many sessions waiting gets one place a turn, like an account with one. Each account's own sessions stay in their arrival order.
  - **Whose turn:** turns are keyed by the session's own account, the tenant planque reads from the session's grant, as the credits are (above), never an account named by the taf or the call.
  - So **one account can't fill the line:** at the ceiling, with K accounts waiting, an account's next session waits for at most K tasks to free, one for each account ahead of it in the turn, never behind a whole account's queue. Each task frees by its lease's end (5 or 10 minutes at most).
  - **A site's lease too:** the turns apply to every wait in section 3's line, not only at the ceiling. A session waiting for a site's lease takes its turn on that site: one session from each account waiting for that site, then round again. So an account with 20 sessions queued for one site can't hold another account's session behind 20 leases, even when the pool has free tasks: with K accounts waiting for that site, it waits for at most K of that site's leases to free.
  - A place said in line ("3rd in line") is the place in that turn order.
  - The running tasks aren't capped per account, by the owner's ruling. On an idle pool, one account may take every free task, and the bound for the next account is the shortest lease.
- **The spare grows with use:** spare = max(1, a tenth of the sessions running), so a busy hour has warm tasks for its next starts. It's set again from measured start times (section 7, step 5).

**Cost (section 5, amended):** each row of section 5's table keeps its AWS cost and also says its credits, at tafs cloud's rate per task-minute. A pool that follows demand bills the task-hours used. The credits for those hours come from the accounts that used them, so a full pool is a paid one. The spare and the idle minimum are planque's own cost, about $29 a month for each spare task held all month.

**Raising the ceiling (sections 6 and 7, amended):**
- The raise rule of section 6 stays as the signal: sessions waited more than 2 minutes, or the service sat at the ceiling.
- **Up to the AWS limits** above, a raise is suggested to the owner with its monthly AWS cost and the credits that would pay it.
- **Past them,** the raise also needs the quota raise, the larger subnets and the second NAT of section 5, each checked first.

**Already ruled, so nothing here goes to the owner now:**
1. **Each raise of the ceiling** still goes to the owner with its new ceiling and its monthly cost, as section 6 has it: the ceiling is set from the month's approved cost, and new spending stays the owner's. It comes to them when a raise is proposed.
2. **A runaway taf** (one that starts sessions in a loop) has no per-account cap to stop it: the hosted browser has no cap, grows with demand, and is paid in credits. The cumulative credit check keeps its sessions from growing the pool past what its credits cover, the turns keep it from filling the line, and the credits, then the card limit, stop it.

**What doesn't change:** isolation (section 4), the per-site spacing and leases (section 1), and the rule that nothing is sent while waiting.
