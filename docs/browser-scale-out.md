# The hosted browser, scaled out

A design, with no code yet. Today the hosted browser serves **one session at a time, across every account**: one worker task runs (`BROWSER_TASKS=1`), each task serves one session in its life, and a second caller is told to wait (`browser_busy` with `retry_after`). This is how it serves many people at once on the same worker, with every guarantee as it is: the view-act block, the form hold, KIFF's receipts, one session per task, a fresh profile each time.

## Why it's one at a time today

The cap isn't the number of tasks. It's each site's spacing, the agent's promise to every site: one page at a time on a site, and its `robots.txt` crawl-delay, at least the agent's least gap (`browserworker/agent.go`).
- A task keeps that spacing in its own memory.
- With the warm browser on, planque hands it from one session to the next through one global lease (`BROWSERS / LEASE#0`, `browser_pace.go`). Every hosted session takes that lease, so the sessions run one after another.
- That's why `deploy/browserworker/aws.sh` refuses more than two tasks: more would only wait.

So scaling out is first a change to where the spacing lives. The task count comes after.

## 1. Spacing per site, not one lease for all

The one global lease becomes **one lease per site**, in planque's store.
- **A site's record** (`BROWSERSITE#<host>`) holds that site's pace, as the global record holds every site's today: its last page and its spacing.
- **At its start, a session takes the lease of every site it may reach:** its connection's sites and their subdomains. A session is handed only its own sites' paces, as today.
  - Two sessions on **different** sites run at once.
  - Two on the **same** site run one after the other, so "one page at a time on a site" holds across tasks and accounts.
- **At its close, a session hands each site's pace back and frees its leases,** as the global record does today. Only planque's own close call writes a pace. planque's check against the hosts it sent the session to is unchanged: a host the pace leaves out counts as lost.
- **A session that never hands back** (a task ended, a close failed) leaves its sites' leases taken. Each of those sites then waits its lease's end plus the longest spacing (60 seconds), as a fresh task does today.
- **A page host outside the session's sites** (a redirect, an embedded page) that no lease covers is paced with the longest spacing, as a lost host is today.
- Leases are taken all at once, in a fixed order (sorted by host), so two sessions can't hold each other's sites.
- **Once spacing comes from the store, a fresh task no longer waits a minute before its first session** (`NotBefore`). It's handed the spacing it needs. This removes a minute from every session's start.
- The account's own cap is unchanged: 1 to 3 sessions per account (`PLANQUE_BROWSER_SESSIONS`).

## 2. Tasks from a minimum to a maximum, set by planque

**The pick: planque sets the worker service's desired count itself (`UpdateService`), between a minimum and a maximum.** It doesn't use ECS target tracking.

- **Why:**
  - Each task serves one session and then ends, so the demand is exactly planque's leases: sessions running, plus sessions waiting, plus a few spare. planque knows that number the moment a session asks.
  - ECS autoscaling works from CloudWatch metrics (CPU, or a custom metric), which lag one to three minutes. CPU says nothing about a task that serves one session.
  - The service still does what it does well: it replaces each task that ends, it spreads tasks over the two zones, and it's what planque's worker address resolves to (`browser.Client.tasks`).
- **How:**
  - On each session's start and close, planque sets the desired count to running + waiting + spare, clamped to `[min, max]`. It's rate-limited to one change every few seconds and never lowered below what's running.
  - **A task with a session is protected from scale-in** (ECS task scale-in protection). The worker sets it on itself when it takes a session, and it ends with the task. So lowering the count only ever stops idle tasks.
  - planque's role may call `UpdateService` on that one service only. The maximum is a deploy setting (`BROWSER_MAX_TASKS`), not planque's: planque can't raise its own ceiling.
- **Not chosen for launch:**
  - **`RunTask` per session,** as the pay task runs. Every session would cold-start (about a minute) unless we kept a pool, and then we'd be writing the service ourselves.
  - **Fargate Spot.** It's about 70% cheaper, but an interruption ends a session mid-run, a form hold included.

## 3. Waiting: a place in line, and words

- **When no task is free, or a site's lease is taken, a session waits in a queue** in planque's store, in arrival order. It isn't refused at once.
- **Inside KIFF's forward timeout,** the call waits for a task, building on the existing "settling" wait. A task that's starting is a wait, never "down".
- **Past that,** the call is refused as `browser_busy` with nothing sent. It carries:
  - `retry_after`, from its place and the median session length;
  - `place`, its place in line;
  - `reason`: `no_task`, `site_busy` or `settling`.
- **The taf waits it out,** as it does today. The run shows one line, never a silent hang, for example: "Waiting for a browser: 3rd in line, about 2 minutes." The words go through review in every language.
- **When the maximum is reached,** new sessions queue and the line says so. Past a longest wait (10 minutes), the call is refused as busy, and the taf tries again later, with nothing sent.

## 4. Isolation (unchanged, and stated)

- One session per task. The task ends with it, and no state is kept between sessions.
- A fresh browser profile each time, on the task's own `/tmp`, which ends with the task. The root filesystem is read-only.
- The task has no public IP and goes out through the NAT. It is never reachable from outside.
- The only thing shared between sessions is each site's pace, and a session is handed only its own sites' paces.

## 5. Cost and limits

**A task is 1 vCPU and 2 GB, ARM64, on demand:**
- about $0.0323 per vCPU-hour plus $0.0035 per GB-hour, so **about $0.040 a task-hour, or $28.84 a month always on**;
- these are list prices, to be confirmed on the bill;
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

## 6. Launch

1. Per-site spacing first (section 1). Without it, more tasks would break the spacing promise, and the deploy keeps refusing more than two.
2. Then planque-set tasks, with **minimum 1, spare 1, maximum 10**: at most about $290 a month for tasks if 10 run all month, and the hours used otherwise.
3. The wait line and its words (section 3), with the settling wait as its base.
4. Measure from the live worker before raising the maximum: start time, bytes per session, median session length.
5. Each raise of the maximum (to 100, then 1,000) comes with its monthly cost and is approved before it's set. The hosted browser stays offered to test accounts until it's opened further.
