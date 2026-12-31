# Managed connections

`internal/connector` defines the boundary to a connection platform. The
Composio adapter uses its v3.1 HTTP API and the Go standard library. It
reuses the platform's app catalog, managed authentication, tool definitions
and concrete execution API. It does not run another agent framework.

The adapter supports paginated app and tool discovery, a toolkit-scoped
sign-in session, account inspection and one versioned action per execution.
It requires explicit account selection. Before execution it checks the
account's owner, app and active status, then checks the selected tool's
pinned version and schema. Platform meta-executors are refused. A lost or
malformed execution answer remains unknown and is never automatically
sent again. A refusal provides no proof that the action had no effect.

No tool of an app, and no operation of a vendor's broad write (Stripe's
`stripe_api_write`), is refused for what its name says. What each one does
is KIFF's to class: one that moves money, deletes, or can't be undone stays
closed until the person opens it on the Card. Two things aren't sent, with
`code` `tool_not_served`, whatever a Card says: a broad write that nothing
fixes to one operation, and a call through one whose arguments aren't an
object or whose operation isn't one string, since KIFF would then have
decided on something else than what the vendor runs. A vendor's broad read
(`stripe_api_read`) is held to the second one too, since its answer is cut by
the operation that was asked. A bank's own approval is its owner's act and is
never served.

Project credentials are injected server-side. `SecretFromStore` reads one
operator-configured secret containing `api_key`, with a one-minute cache.
No request can choose a secret reference. Credential requests follow no
redirects, and backing-service error bodies are not returned.

With provider-managed authentication, the connection service holds the vendor
credentials: OAuth tokens and their refresh, or a key or bearer token entered
on its hosted connection page. Neither the taf nor planque receives that key
or token. The adapter requests upstream revocation
when disconnecting the exact selected account. A successful deletion
immediately disables that connection, while upstream revocation remains
pending; the response keeps the background job id when supplied.

## Configure the provider

Set `PLANQUE_COMPOSIO_SECRET` to a Secrets Manager reference containing
`{"api_key":"..."}`. The runtime needs permission to read that exact secret.
The reference enables the Composio provider; without it, existing direct
MCP, registered OAuth and API-key connections continue to work independently.
No agent request can enable a provider or supply its project key.

Or put the key in planque's one secret (`PLANQUE_SECRET`, a JSON object) as
`composio_api_key`: it's read there first, and from `PLANQUE_COMPOSIO_SECRET`
while the one secret lacks it or can't be read. The one secret also holds
`door_secret`, `kiff_event_secret`, `proof_state_token` (the read-only
token for `PLANQUE_PROOF_STATE_URL`, else `PLANQUE_PROOF_STATE_TOKEN`) and
`apps` (`{id: {client_id, client_secret}}`), each read the same way.

For the AWS deployment, pass the same reference as `PLANQUE_COMPOSIO_SECRET`
to `deploy/aws.sh up`. The script resolves the existing secret's exact ARN,
grants the function only `secretsmanager:GetSecretValue` on that resource,
and sets the runtime variable. It does not create or read the secret value.
The deployment identity needs permission to describe that secret and update
the function's existing role/configuration. Fake-service deployments receive
no connector-secret permission or runtime setting.

## Connect an app

### Only the apps the subprocessors page allows

The connection platform is a processor of the people who connect through it,
and KIFF's subprocessors page says which apps it is used for. planque keeps a
copy of what that page says, `internal/planque/managed_apps.json`, in one of
two forms, the page's own file's:

- **The list mode**, a JSON array of the apps by the names people know them by
  (`["Google Sheets"]`): only those apps. An empty list refuses every managed
  connection.
- **The all mode**, `{"all": true, "named": [...], "except": [...]}`: any app,
  except the services in `except` (one withdrawn later; `[]` for none).
  `named` is the apps the page speaks of by name; it allows nothing more. An
  object without `"all": true`, without its `except` list, or with any other
  field doesn't read. This is the mode shipped: blocking an app is the
  person's own choice, and what keeps a connection safe is the person's Card,
  KIFF's class on every call (money and delete refused until the Card opens
  them, the irreversible asked, a tool KIFF hasn't answered for never served),
  and every change on an app no run has proved asking the owner first. The services that hold their person's own
  money are excepted ([which](connections.md#mcp-client-identity)), for the test
  accounts too, and no mark opens them. Two apps are parked until they're tested: Moneybird and QuickBooks. The test accounts still reach those two, which is how
  they get tested, and Moneybird's key entry is `test_only` for the same
  reason.

A request for a managed connection
(`POST …/catalog/connector:<provider>:<app>/grants`) to an app the file
doesn't allow is refused with `403` and "This app can't be connected through
tafs yet.", before anything reaches the platform: no app read, no set-up, no
reuse of a held sign-in (from the catalog or `POST …/grants` with `reuse`).
Approving a grant asked before is checked the same way, so a grant that waited
while its app left the list starts no sign-in. The app's slug is matched to a
name by its folded form (lower case, no spaces, dots, dashes or underscores:
`googlesheets` is "Google Sheets"). In the list mode an app whose slug isn't
its name folded stays refused; in the all mode an exception names the app as
the page does, and planque's `except` may add the provider's slug beside it,
so an exception whose slug differs still holds. An app taken off (or made an
exception) closes the connections made to it (`errAppClosed`).

An app is allowed on the published page first, then in this copy, in a pull
request of its own: in the list mode the two lists are kept equal; in the all
mode this copy's `except` holds at least the page's (kiff/cloud's
`managed-apps.yml` checks it hourly). Connections made before stay as
they are: their calls, tools added to them and a new sign-in on them go on.

The accounts KIFF tests with (Evals, phone proofs) may connect any app, to try
one before it's published: `PLANQUE_MANAGED_TEST_TENANTS=tenants:<id>[,<id>]`,
set at deploy from the deployer's environment and never kept in this
repository. It widens only this check; a value that isn't that form stops
planque from starting. The list's changes are reviewed for security
(`.github/CODEOWNERS`).

The slow-tools Eval has a managed connector of its own, a fake (the fake
vendor's connect API, `internal/fakes/connect.go`, and planque's client,
`internal/connector/evalconnect`): one app whose write answers with a
delivery's handle and whose event says, later, what came of it. It is on
only with `PLANQUE_EVAL_CONNECTOR_URL` (the fake vendor's https origin, no
path) and `PLANQUE_EVAL_CONNECTOR_TENANTS=tenants:<id>[,<id>]`, its key read
from the secret store (the one secret's `eval_connector_key`, or
`PLANQUE_EVAL_CONNECTOR_SECRET`'s `key`), never from a plain setting. Neither
set, there is no fake; tenants without the address, no fake either; the
address without tenants, or either one malformed, stops planque from
starting. Only the tenants named reach it, at every entry: a new
connection, the catalog, its search and the app's events, a connection's
tools, calls and subscriptions, and each event, arriving or queued, which
for any other tenant is dropped and logged, never matched to a call. It is
never the catalog's default provider. The client takes the one origin set,
follows no redirect, and sends nothing without its key.

The accounts a robot test user runs (KIFF's `KIFF_PROOF_TEST_TENANTS`) never
move real money: `PLANQUE_PROOF_TEST_TENANTS=tenants:<id>[,<id>]`, set at
deploy the same way, refuses them a live Stripe key (a key to Stripe's API that
doesn't start `sk_test_` or `rk_test_`, or a live `sk_`/`rk_` key for any
vendor), any other way to connect Stripe (a sign-in to `mcp.stripe.com`, or the
managed Stripe app, whose keys planque never sees), and every `browse_pay`, all
with `code: test_tenant`. It narrows only;
unset, no account is one.

The account-authenticated catalog endpoints include upstream discovery:

1. `GET /v1/accounts/{tenant}/catalog?provider=composio&q=...` returns
   `entries`, `provider` and `next_cursor`. Pass the same search/provider and
   `cursor=...` for the next page. `skipped` counts entries that fail adapter
   validation; they do not discard valid entries or the next-page cursor.
   Configured reviewed entries remain available.
   With no search, only an app the provider project can sign someone in to
   is listed: one with an enabled auth config, read with the scoped key and
   cached for five minutes. This includes API-key and bearer-token configs,
   whose hosted page collects the owner's credential. If the auth configs
   can't be read, the provider's apps aren't listed. A search lists every app
   the provider has (kiff/planque#87), each as it stands: one with an enabled
   config; one the provider can sign people in to with its own credentials
   (`composio_managed_auth_schemes`), takes only a key or token, or needs no
   sign-in, which is set up on the owner's pick (step 2); or one that needs
   our own developer app first, listed as `needs_setup` and not started until
   an operator enables it in the provider's dashboard, which the next read
   picks up. One read walks the provider's catalog (1000 apps a page, at most
   ten pages); stopped with pages left, it says `partial: true`. The first
   page with no search is kept with the sign-ins it was filtered by, so
   opening Connect apps again reads nothing upstream.
   **Finding tools by words.** `GET /v1/accounts/{tenant}/catalog/tools?q=…`
   is the provider's text search over tool names and descriptions
   (`GET /tools?query=`), narrowed upstream to one app when `apps` names one
   and here when it names several. The provider answers by the alphabet, so
   planque reads every match at once and puts the apps people use most first,
   in the provider's own order of use (`GET /toolkits?sort_by=usage`, kept an
   hour; when it can't be read, the provider's order stands): at most 10 tools
   of an app and 50 in all, and `more` counts the rest. One app named is
   answered in its own order, 50 a page. Each tool comes with its
   app as it stands, read once per app, so Coach can propose apps before any
   connection exists. The reviewed catalog's entries are in it, on the
   first page and when `apps` names none, with the entry's id and state:
   every tool of an entry whose app `q` names first (its name, in whole words:
   "bexio", "Google Sheets", never what its title says it does), and a tool a
   word names (three letters or more) by its own words after the provider's
   apps. Coach finds apps only this way. With the provider
   down, the entries found still come back, with `partial: true`. Platform
   meta tools never come back. An app's events
   are listed the same way (`…/catalog/{entry}/events`, and
   `…/grants/{id}/events` for a connection), from `GET /triggers_types`, each
   pinned to a version; the approval of one stays as below.
2. `POST /v1/accounts/{tenant}/catalog/connector:composio:{app}/grants`
   accepts `{"agent":"...", "agent_name":"..."}` (`agent_name` optional, the
   taf's name for people; without it the words say "this taf", and the agent
   id is only in the request). An app the provider doesn't have is 404; one that
   needs our own developer credentials is 409 until an operator enables it.
   An app the provider signs people in to by itself, with no sign-in set up
   yet, is **set up on this pick**: planque creates one provider-managed auth
   config (`POST /auth_configs` with `use_composio_managed_auth` and nothing
   of ours in it), takes the answer only when the provider says it manages
   it. An app that takes only a key or token, or needs no sign-in, is set up
   on the pick too, as a config of its scheme with no credentials
   (`use_custom_auth`, `authScheme` its scheme, `credentials: {}`): the owner
   enters their key on the provider's page. That answer is taken only as that
   scheme and not managed. Either way planque keeps its id under a per-app record that is also the lock, so two
   owners picking the app at once make one. The grant pins that config as a
   pre-set app's grant does, and is marked `on_demand: true`, as is every
   later grant on a sign-in set up this way, so Coach drafts its writes and
   money to ask the owner by default. An account sets up at most ten apps
   this way a day (429 after). Every grant view says who holds the sign-in
   (`custody`: `provider` here, `planque` for a sign-in planque holds). It returns
   a pending grant and no sign-in link (`needs_key: false`). Its text names
   the app and the taf, and says who keeps the sign-in in plain words, never a
   service's name: "Your <app> sign-in is kept by our sign-in partner; the
   taf never sees it" (the owner signs these words, so a third party keeping
   it is said before the approval). For `API_KEY` it says the owner will enter
   their app key on our sign-in partner's page, which keeps it, and the taf
   never sees it; `BEARER_TOKEN` says the same about a token. The config ID and scheme are part of the signed request,
   so later catalog changes cannot rewrite an existing grant's words. If an
   app has several enabled configs, the adapter selects the lowest ID in
   lexical order, independently of page ordering, and pins that config.

   **The narrowest sign-in (gap 5 of kiff/tafs#476).** A request may name the
   taf's tools (`tools`, the provider's slugs, as the tools search names
   them; a managed connect's `setup_reads` count among them). Only a sign-in
   whose ceiling holds Google's scopes is narrowed, where Google's consent
   screen and review weigh each scope; any other app keeps its usual sign-in,
   with its full access (`usual_access`), and the taf's Card decides what it
   may do with it (the owner's direction). For such an app on
   the provider's own sign-in, planque reads that
   sign-in's scope ceiling and the scopes it always asks (the app's
   `composio_managed_auth` and `auth_config_details`), picks each tool's
   narrowest scope from the tool's own list by a reviewed order of Google's
   scopes (`breadth`: read-only before edit before full, for Gmail, Sheets,
   Docs, Calendar and Drive; a write never takes a read-only scope; a read
   is a tool the provider tags `readOnlyHint`, or one the app's adapted guide
   marks "read" in its tools table, checked by a person against the vendor's
   reference: 14 Nov, two Gmail reads the provider didn't tag got full mail;
   a tool neither says is a read stays a write), and
   only when a tool's list isn't ranked asks the provider for the tools'
   least-privilege scopes within the ceiling
   (`toolkits/{slug}/scopes/recommended`). It pins a managed sign-in that
   asks only for those (`credentials.scopes`). It is made once per app and
   scope set, named `planque-scoped-<app>-<hash>`, found again by that name,
   and never chosen as an app's usual sign-in. A new one counts against the
   account's on-demand set-ups for the day, as setting up an app does. Slugs
   are compared in upper case, as the provider names them. The scopes and the tools are
   in the signed request (`asked_tools`, `scopes`), the words say "<app> is
   asked only for what this taf's actions need.", and the grant binds only those
   tools later (409 for another: a new connection asks for it).

   A recommendation with a scope the reviewed order ranks (a Google scope)
   is one that couldn't be checked tool by tool, and the provider's can be
   wider than the tools need (14 Nov: full mail access for two Gmail reads).
   It's pinned the same way but marked wide: `usual_access`, and the words
   say "<app> will ask for more access than this taf uses…", never "only
   what this taf's actions need". So is a tool that took a wider scope than
   its narrowest because the ceiling lacks that one: the provider's managed
   Gmail sign-in offers full mail alone, not `gmail.readonly`, so a Gmail
   read on it asks full mail and is said to.

   When the provider can't narrow it (no ceiling, a tool outside it, its
   recommendation failing, an operator's own sign-in, or the account's
   set-ups for the day used), the sign-in asks
   for the app's usual access, recorded as `usual_access` so a later
   narrowing can replace it, and the words say it plainly, with why: "<app>
   will ask for more access than this taf uses, because its sign-in can't be
   narrowed to this taf's actions.", and the card ends "Sign in, then approve
   its actions: the taf gets only those, nothing before." When the app's
   usual sign-in asks for personal data (Google's date of birth, addresses,
   phone numbers, other email addresses, contacts, language), it's never
   used: a sign-in that can't be narrowed, or one asked with no tools, asks
   for the managed ceiling less those, pinned as its own (wide), recorded in
   `scopes`, and still said to be more than the taf uses. A personal scope
   stays only for a tool asked that runs on nothing else (the narrowest
   read-only one); a tool added later that needs a dropped one isn't
   covered. When no such sign-in can be set up (the day's set-ups used, the
   provider failing), nothing is asked: 429 or 503, with why. The account's
   own address stays. Neither names the tools: the asked ones are the provider's names
   ("Fetch message by thread id"), and the actions to approve come next, each
   by the title the taf's request gives it. KIFF's Card stays the boundary
   either way: the taf calls only the tools its Card grants. A reused sign-in
   carries its narrowing to the new grant.

   **A sign-in for a taf that writes is asked for only where it brings
   something.** One on the app's usual access may have been given less than a
   write needs, so it isn't reused for one just like that: what the new
   sign-in would be is worked out first. Where that's another one (Google's,
   narrowed to the taf's tools), it's asked for. Where it's the very one that
   stands (the same sign-in at the provider, of the same kind, for the usual
   access), that one is taken up, and the card says "with the sign-in you
   already have there". Never a colleague's, never one of two accounts, never
   one that's no longer active, that was granted less than a tool needs, or
   that the app has refused for too little access. If the app does refuse a
   call so, the taf reads which access the action needs and that its person
   signs in once more, through Coach, and that sign-in isn't taken up for a
   write again.
3. The owner's device signs `/approve` with that grant's digest. Only then
   is a scoped hosted sign-in created: `/tool_router/session` pins the approved
   config through `auth_configs`, and `/tool_router/session/{id}/link` creates
   the hosted link for OAuth, keys and bearer tokens alike. A session that
   reports a different or missing pinned config is refused before `/link`.
   The answer is `{status: "approved", sign_in_url, app_name, expires_at}`.
   `app_name` is the app the owner signs in to, as people name it ("Google
   Sheets"): the app's card says "Sign in to <app_name>", never the
   provider's host that `sign_in_url` goes through.
   The callback independently checks the
   server-allocated user, app and exact connection; callback account/status
   parameters establish no authority. The approving device confirms the
   browser's one-use code through the existing `/confirm` route.

   A sign-in that never comes back to the app (the provider's page, or a
   browser closed before its redirect, so no callback; or a callback whose
   code never reached the app) is never stuck until its deadline. The device
   that approved signs `/approve` again, and planque asks the provider:
   - signed in there, to an account the provider names (read from the
     provider, server to server): the grant is finished as the callback
     finishes it, and its words now name that account ("You're already
     signed in, to the account …"). The answer is `409` with code
     `words_changed`, and no code and no link: the app reads the words again
     and the owner approves them;
   - those words approved, by the same device, before `confirm_by`:
     `{status: "signed_in", account, confirm, confirm_by}`. The device
     confirms with that code through `/confirm`. A code minted before no
     longer confirms;
   - anything else (not signed in there, no account named, or words that
     don't name it): a fresh sign-in link for the same grant,
     `{status: "approved", sign_in_url, app_name, expires_at}`, the
     unfinished provider account revoked, and the words back to the ones
     asked.

   No code is ever answered over words that don't name the account the
   provider says the sign-in is in, so a sign-in someone else finished with
   their own account is never confirmed on the device alone. A callback
   that reaches planque names the account in the words too.

   Another device gets 403. `DELETE …/grants/{id}` cancels a connection
   still waiting on its sign-in, as it disconnects any other.
4. After confirmation, the asking agent reads
   `GET /v1/accounts/{tenant}/grants/{id}/catalog?cursor=...`. Tool discovery
   is paginated and cached separately, rather than copied into the grant.
   Each tool has a stable gateway-compatible alias. Read the relevant page
   before selecting actions; discovery snapshots expire after 24 hours.
5. `/tools` selects the concrete aliases and supplies a drafted profile
   (`source: "drafted"`, `transport: "rest"`, `pin: {"kind":"none"}`).
   A request with none, or with one that can't be read, is refused once with
   the shape it takes and each fault found
   ([connections.md](connections.md#connection-profiles-and-device-approval)).
   The grant digest covers the exact connected account, upstream tool
   versions and schemas as well as the profile. Upstream catalog membership
   never establishes reviewed profile status or test evidence. At most 20
   actions and 64 KB of selected upstream definitions fit one grant.
   Where the tools fix who a mail goes to, and leave nothing that names somebody
   to the agent, planque says so in the profile (`resource.only`, the addresses),
   and KIFF words the approval by it, in place of "can reach people outside your
   company". It's planque's to fill, never the request's, and only for the mail
   tools whose every field is reviewed in KIFF's contract. A draft never says it,
   and tools added later leave what was approved as it was.
6. The device signs the updated digest and checked profile/words digests.
   Registration and KIFF profile application finish before any action can
   execute. Each action still requires an exact-call permit and the relay's
   once-only operation record. Permit expiry is checked again immediately
   before the provider execution request, after upstream preflight.
7. **What a call says when it doesn't go through.** A refusal tells the taf
   who refused it and why: the vendor's own answer the provider passed on
   ("Stripe refused it: No such invoice: 'in_1'."), or the provider's own
   refusal with its status ("The connection provider refused it (it answered
   403): …"). An answer that never came says the provider's status and words
   too. Each still makes no claim about whether an effect occurred. The
   reason is one line of at most 300 characters, with keys, bearer tokens,
   webhook secrets and JWTs redacted (`connector.Reason`). planque's own
   refusals before the provider read "Not sent: …".
8. **Which account, and which mode.** The grant view of a managed connection
   carries `account_name`, the provider's name for the vendor account, and
   `mode`: `live` or `test` once a permitted call returned an object that
   says (`livemode`), `unknown` until then. Unknown is treated as live.
   `mode_words` says it for every app: "Live", "Test", or "Mode not known:
   treated as live".
   planque never calls the vendor outside a permit to find out, and an
   empty list says nothing. Live wins: any live object read makes it
   `live` for good, and `test` only stands while no live one was seen.
   `account_name` says how somebody signs in, and not where their mail
   arrives: a person may sign in to Outlook with another mailbox's address.
   `mailbox` is an address the connection's own mailbox is known to receive
   on, there only for an app whose sign-in is to the mailbox itself (Gmail).
   A mail tool's recipients are held the same way: `POST …/grants/{id}/tools`
   takes `person_wrote`, the addresses that the agent's program found in what
   the person wrote or picked in the chat, never what its model says of them.
   A mail tool fixed to any other address is refused (`recipient_not_said`),
   with the question to ask, and an agent that sends no `person_wrote` is
   answered as before.
   Who a mail tool reaches is said each time, by an agent that sends
   `person_wrote`: a tool that sends mail is fixed to somebody, or `open_to`
   has the agent's reason under the tool's name:
   `{"outlook_send_email": "each new customer"}`. With neither it's refused
   (`recipient_open_unsaid`), with both ways on. `gave_address` (true or
   false, never which one) says whether the person gave an address in the
   chat: where they gave none, the refusal also says where the address of a
   mail to the person themselves is had from. A mail to others asks the person
   nothing. planque judges no reason and keeps none: the approval says
   who the mail may reach, as it's fixed. A draft isn't asked for one.
   A sign-in to the vendor's own server says both from the sign-in on, where
   the vendor lists the sign-in's account with its mode (Stripe); elsewhere it
   says neither.

Provider-managed key apps use the same hosted path as OAuth. The catalog's
existing `how: "oauth"` value selects that path; it does not ask the phone for
a key. Operator-reviewed direct API-key entries retain `how: "key"` and their
separate `/key` flow. Grants made before the config binding keep their signed
fields and existing wording.

Disconnect disables the specific provider connection and reports upstream
credential revocation as pending. Unfinished sign-ins and unapproved held
connections are disabled by the existing sweep. Replacing a connected
account requires disconnecting and requesting a new grant; an existing
approved profile never silently switches accounts.

A sign-in that another connection may use is kept, unused, until that one ends too. The hourly sweep then gives it back: it asks
after the one connection it's kept for, and reads the account's other living ones only once that has ended. The sweep says each
hour how many it gave back, how many are in use and how many wait; an alarm goes off when some wait two hours in a row.

Synthetic tests exercise real signed HTTP handlers, the Composio HTTP
adapter and the KIFF test service, including account isolation, profile
application, exact-call permits, concurrent replay, lost answers and expiry.
They do not establish live app compatibility. A configured project and
owner-controlled test account are needed to validate an individual app.
Key and bearer fixtures prove that the hosted `/link` flow reaches `connected`
only after an active account is checked and both device approvals complete;
they do not submit credentials to a live provider.

Protocol references:

- [App catalog](https://docs.composio.dev/reference/api-reference/toolkits/getToolkits)
- [Session configuration](https://docs.composio.dev/docs/configuring-sessions)
- [Authentication config IDs and schemes](https://docs.composio.dev/reference/api-reference/auth-configs/getAuthConfigs)
- [Authentication and token custody](https://docs.composio.dev/docs/authentication)
- [Versioned tool definitions](https://docs.composio.dev/reference/api-reference/tools/getToolsByToolSlug)
- [Concrete execution](https://docs.composio.dev/reference/api-reference/tools/postToolsExecuteByToolSlug)
- [Account deletion and upstream revocation](https://docs.composio.dev/reference/api-reference/connected-accounts/deleteConnectedAccountsByNanoid)

## Who a mail reaches

A connection can fix who a mail goes to: its `to` stands in the tool's `fixed` arguments, and the taf is left the message's own words and files alone. planque then writes the addresses into the approval, in the profile its owner signs (`resource.only`), and the approval reads "reaches only" and the address, in the place of "can reach people outside your company". A recipient, a copy, a reply-to, a sender or a thread that the taf can set leaves the warning, and so does a tool whose fields nobody reviewed.

- **KIFF hears the same names** as the tool is registered (`reaches_only`), from that same profile. It's how a mail to its own person alone can go within its count without a yes each time. KIFF takes the field only as a tool is made, so one registered before goes on asking.
- **Each such mail is held to its approval as it leaves.** planque reads who the message goes to from the fields the app is about to get. Where that isn't exactly who the approval names, another address, somebody in copy, a field nobody reviewed, or nobody, the mail isn't sent, and the taf is told why.

A KIFF that doesn't know `reaches_only` refuses to register such a tool, so KIFF is updated first.

## Which tools are read-only

A tool is read-only only when its vendor marks it so (the provider's
`readOnlyHint` tag, or MCP's `readOnlyHint` on a vendor's own server) **and**
nothing about it says it can change things. Unknown means a write.
KIFF's classing counts a tool as a write when:

- its name has `GRAPH_QL`, `GQL`, `EXECUTE`, `PROXY`, `RAW` or `CUSTOM` as a
  word, or says it's an API call or HTTP request;
- its description says it can change things ("including mutations", "may
  perform mutations", any or arbitrary request, a custom document);
- an argument, at any depth (inside objects, array items and `anyOf`,
  `oneOf` or `allOf`), may take a free-form document, program, body or raw
  request: `document`, `mutation`, `body`, `payload`, `raw`, `sql`,
  `statement`, `script`, `command`, `code` and the like;
- a `query` argument says it's GraphQL, or doesn't say what it takes;
- a `method` argument sits beside a `url`, `path` or `endpoint`;
- an argument, or the schema, is given by reference (`$ref`): it isn't
  followed;
- its schema can't be read.

The mark alone also never makes a read of a name that starts with a write
verb (`UPDATE_…`, `APPLY_…_MACRO`, `CREATE_…_EXPORT`): a provider that tags
such a tool read-only would let it run unasked; one over every item
(`ARCHIVE_ALL_…`) is held as bulk. "batch" before a read verb (`BATCH_GET`)
is a read all the same, and a name with no write verb first follows the mark.
These are KIFF's class rules, which planque asks (`POST /v1/classify`) and
never applies itself: a tool is read-only in planque only where KIFF classes
it a read, or, asked read-only outside a setup read, a money lookup its vendor
marks read-only and KIFF floors at money (its Card opens money, and KIFF asks).

A read that hands out access isn't a read either (KIFF's `hands_out`): a temporary download link, a signed URL, a share or setup link,
or an access token lets whoever holds it into a private file or the account,
with no sign-in, until it expires. The mark says the call changes nothing in
the account, which is true, so it proves nothing here. What decides is what
the call returns, by its shape, when the
provider sends a response schema: a value the schema marks as a credential
(`format: password`, `writeOnly`, or an access, refresh, id or session token,
an API key, a client secret or a private key, or a link that carries its own
credential: `start_url`, or a url, uri or link whose name also names a token,
a zak, a secret or a password), or, in one object, a link
(`format: uri`, or a url, uri, link or href) or a token beside an expiry or a
scope. A link with nothing beside it (`html_url`) and a page token are no
access. Items, alternatives and references are walked, each definition
once, up to 500 nodes; a schema too big to walk whole is held. A
property is read as every schema it can be, for its format, type and marks:
itself, the definitions its references name, and its `anyOf`, `oneOf` and
`allOf` alternatives, so an optional value (`anyOf` with `null`) is read as
what it is when present. A reference's own keys are read beside where it
points, and a reference the schema doesn't hold is held. So is an output schema
that isn't an object (a list, a bare value, or one that doesn't parse); no
schema at all says nothing. An expiry is
read by its name's end, so `download_expires_at` is one. A reviewed
guide row that marks the tool a write decides too (`guides.Writes`): that's
how Dropbox's temporary link, HubSpot's signed URL and QuickBooks' attachable
reads are held, whatever their schema says. A tool that KIFF's reviewed class table
says hands out access (a row with `hands_out`: a credential, or a link that
opens with no sign-in) is held too, whatever its guide says: planque keeps a
copy of KIFF's tables (`internal/connector/kiffclasses`, at the KIFF commit its
`SOURCE` names) and reads the same rows, so one review holds a tool on both
layers (GitHub's Copilot usage reports and contents reads, Supabase's API keys,
Sentry's client keys, Zoom's start links, Stripe's invoice and charge links,
Slack's file downloads and the rest). A row above read for any other reason
mirrors KIFF's own name rule, not a review, so it doesn't hold a guide's read;
the four such rows on a guide read are named in a test, each with its reason,
and a fifth fails it. A tool KIFF's rows don't hold yet is held by a reviewed
entry in `internal/connector/access.go` (`reviewedHeld`), with its reason:
today Wrike's three attachment lists, which answer a 24-hour link that opens
the file with no sign-in when asked with `withUrls`; KIFF holds them by that
argument, which planque can't see. An entry KIFF's rows come to hold fails a
test until it's taken out. Words in a description never
decide. A name only raises, as a backstop: one that ends in such a link or
credential (`GET_TEMPORARY_LINK`, `GET_SIGNED_URL_FOR_UPLOAD`), or in a copy
reference (Dropbox's `GET_COPY_REFERENCE`: another user of the same app saves
it as their own copy, and it effectively never expires), is a write
once what it goes by (`_FROM_REFRESH_TOKEN`) or is for (`_FOR_UPLOAD`) comes
off, and one that reads through a link it's given
(`GET_DRIVE_ITEM_BY_SHARING_URL`) stays a read. The shapes are pinned in
`internal/connector/testdata/access-responses.json`, which KIFF's gateway
holds too, by the same hash. Such a tool is held on an account without
KIFF's mark, and KIFF is told it writes.

**A link that lets its holder in is left out of what a taf looks up or reads** (`internal/planque/entry_links.go`), on each
way an app answers: a managed app, a vendor's own server, an API with a key. A mail, a
note or an event can hold one: a password reset, "sign in with this link", a signed file, a meeting's password. It's left out
of the answer, and the taf reads "⟦✂ link left out: anyone who has it might get in⟧" in its place. It's read
from the link's shape, for every app and in every language, never from a word around it, the app's name or what somebody
called a parameter:

- a piece a machine drew at random, in its path, in any parameter or as a parameter's name: twelve letters and digits or
  more;
- a signed token (JWT), or a name and password before its host;
- a parameter a published format names, OAuth's and the signed links' of Amazon, Google and Azure (`publishedPasses`, each
  with its source);
- any of these in a link it carries inside (a mail filter's, a tracker's);
- an address or parameters that can't all be read, or an address longer than 16 KB.

**Where the link sits decides what counts.** In words (a mail's, a note's, a description's) everything above does, whatever
the call was. Alone in a field:

- **of a look,** a piece that is an id the same answer gives in another field, or the call gave (a base's, a table's), is no
  secret: it's the address of the thing
  itself (a record, a design, a mail), and it stays. So does a key the answer gives in a field beside its link: the taf
  holds it already, and which tools answer with a key is KIFF's to hold;
- **of a change,** the link is what the job made (a payment link, a page), and it stays, but for a signed link or a signed
  token. A sentence is words, whatever the call did: "Payment link created: …" and a mail the answer repeats can't be told apart,
  so a link in one goes. JSON in that text is read field by field.

Which of the two a call was is KIFF's word, signed in the permit (`does`: `look` or `change`). A look its person was asked
about is still a look: a yes to reading a mail doesn't make its links theirs. A permit that doesn't say counts as a look.

**One word lets an answer through whole:** `hand_over`, signed by KIFF for that one call, on each of the three ways. Any other
word, that one in other letters included, is a look or a change. A tool whose whole job is the link goes by its row (below)
until KIFF signs the word for it too.

**A meeting's ways in** go from a look too, though they're too short to look like a pass: the link, the code, the passcode and the
phone line's PIN, found where Google Calendar's and Microsoft Graph's published formats put them, in either spelling of a field's
name, and left out wherever the same answer repeats them. An entry point is known by the event's own list (`entryPoints`), or by
naming its type at all, whatever the type holds, and its fields go whatever they're sent as: a text, a number, or either further
in. A passcode somebody typed, in no such field, stays, and so does a PIN of fewer than six characters where a text repeats it: a
number that short is anybody's. Its field goes all the same. KIFF runs such a look unasked because of this, so both read one file of
cases (`testdata/ways-in.json`).

**A field that lets whoever holds it act goes too, by its app and not by its form** (`neverHandedOver`, `image_links.go`):
Stripe's `client_secret`, GitHub's `temp_clone_token`, the end of a ClickUp task's public link and of a Sentry issue's. It goes
whichever way the app is connected: a managed connection, the vendor's own server, an API key, an event, and the words of a
refusal. The app is told by its name or by the vendor's address. `client_secret` and `temp_clone_token` tell by themselves, and
go from every app's answers, since a shop's server can pass on a payment of its Stripe; a file or a mail somebody keeps with
such a word in it stays as it is. A tool whose job is the field keeps it, and KIFF holds that one.

Stripe's `fingerprint`, on a card or a bank account, goes the same ways. It lets nobody in: it tells one card at every payment,
and no job needs that. The brand and the last four digits stay. In a text it's cut as a field alone, since a shop may sell what
the word means.

**The same call is cut the same, whichever way its app was joined.** KIFF's table says which operation of a vendor's own API is
the same call as a named tool (`pinned_twins`), and the operation's answer goes by that tool's row (`cutAs`): what a broad tool
is narrowed to, what a call of it names, or what a person's own key calls. A named tool that hands its link over lends its
operation nothing. The fields a row names also go from an answer cut short, or quoted in a sentence.

**A look that no row knows is cut by where it goes** (`KIFFLinksAt`). A person's own key names no app, and its tools have the
names their description gives them; a vendor's own server names its tools itself. There the app is told by the vendor's
address, or by the connection's catalog entry, and each field that holds a way in on any of that app's reviewed looks goes: a
payment's `receipt_url`, an invoice's `hosted_invoice_url`. Two things are left to the link's own look, as before: a field
whose name some row says stays (`url`), since a person's own column can have it, and, in a text that broke off, a field that
counts only inside another (`attachments.url`), since such a text doesn't show what it's inside of. An app whose address
doesn't hold its name, and that has no entry, isn't told.

**All of it is done in one place** (`way_out.go`). Whatever an app says reaches a taf, planque's record of the call and
planque's log through `wayOut`: `finish` asks it for every end of a call (done, refused, unknown, signed out), and an event asks
it too. What builds an answer cuts nothing itself, and a test fails when something does.

**Not under this rule:** what a taf reads in the browser, and a business's own server that KIFF calls itself, without planque.

**A tool whose job is the link** (a share, a booking link, an upload), by KIFF's own reviewed row, hands it over on each of the
three ways, in a sentence too. A server no row knows doesn't.

**A write that holds `⟦✂` is refused,** however it's written (base64, quoted-printable, HTML's codes, JSON's), and nothing is sent: written back, planque's words would stand for the
person's link for good.

**What gets by.** At sixteen random bytes, the usual size, about one in 200 written in base64 reads as a plain address, about
one in 25 in base32, and hardly any in hex; a test holds each. Shorter ones get by more often. A short code or password
(`?verification_code=493021`, `?pin=4930`) looks like an order's number, and comes through. So does a code in plain words,
with no link, an address written with no `https://` (`host/reset?token=…`, `//host/…`) or percent-encoded whole, and what a list goes on from (`cursor`, `page_token`), whatever its value.

A plain page's address stays, and so does the place a list goes on from (`$skiptoken`, `page_token`). A long id in the path
stays on a few hosts, read by hand, that ask whoever opens a page to sign in (`asksWhoYouAre`). The rest of the answer is as
the vendor wrote it, every number included, and an answer with nothing to take out is passed on byte for byte. One that can't
be read isn't passed on, for any app.

Every way a mail may write a character is undone before a link is looked for: quoted-printable's, its broken lines joined
again, then HTML's; and the text is read as it's written too. Only the link is taken out of what was written.
A link a mail broke across lines is read whole. A mail's body in base64 is read, cut and written back the same way, and so
are the parts in base64 inside a whole raw mail. A text encoded again inside itself more than three times isn't read: the
taf gets the words for a link in its place, whether it held one or not. An
app's event (a new mail that starts a taf), a Slack channel's message and the vendor's words about a call it refused go
through the same rule.

When unsure, it's a write. Some reads come out writes too ("custom
properties", raw file content, a discount `code` to look up): that only costs
Setup a read it can't make. A search's query whose description says so
("Gmail advanced search query") is a read's argument and stays one.
This matters past planque: KIFF's gateway, Setup's read Card, the meter and
the runtime all treat a read-only tool as one that only reads, and the owner
is told "reads only". A GraphQL tool a vendor tags read-only while it "may
perform mutations" is granted as a write.

A grant keeps each tool's mark as it stood when the owner approved it, and
the rule can tighten after (a reviewed entry or a name rule added since).
What planque says now follows the rule as it stands (`connector.Tool.Reads`,
read afresh): the tool list's `readOnlyHint`, and the read-only flag of a
connection declared to KIFF. A connection KIFF already holds as a read keeps
that flag there, so a call of such a tool is refused before the provider is
asked (`staleReadMark`, code `operation_changed`): nothing is sent until the
owner asks for it again and approves it with what it changes.

## Read-only live discovery check

With an operator-controlled project already configured, run:

```sh
LIVE_COMPOSIO_SECRET=your-secret-reference go test -tags live -run '^TestLiveComposioDiscovery$' -v ./live
```

This resolves the project credential from Secrets Manager, follows all public
app catalog pages, checks one toolkit's paginated concrete tool definitions,
and compares an exact version's schema with discovery. `LIVE_COMPOSIO_TOOLKIT`
selects the public toolkit (default `github`). AWS credentials come from the
environment or the operator's AWS CLI profile; neither credentials nor raw
provider responses are printed. The check creates no sign-in sessions or
connected accounts and executes no vendor action. Passing it establishes
live discovery/definition conformance only; owner-confirmed authentication,
a permitted test action and revocation still need separate evidence.

## Incoming Slack door events

Managed Slackbot connections can deliver channel messages and direct
messages through Composio triggers. This uses the `slackbot` toolkit and
its managed OAuth app. A message arriving does not authorize a reply;
replies use the taf's approved send tool through KIFF.

Configure `PLANQUE_DOOR_URL` as the fixed HTTPS receiver and
`PLANQUE_DOOR_SECRET` as a Secrets Manager reference containing
`{"secret":"..."}`. The receiver uses the same literal UTF-8 secret.
Deployment resolves this secret's exact ARN and grants read access alongside
the configured project secret. Requests cannot supply another receiver or
credential reference.

After the approving device has confirmed the connection:

- Device-signed `GET /v1/accounts/{tenant}/grants/{id}/channels` lists the
  channels a door may be set on, through the connection's own pinned
  `SLACKBOT_LIST_ALL_CHANNELS` action (refused unless it is read-only):
  `{channels: [{id, name, private, member?}]}`, public and private, not
  archived, at most 200, no content. `member` is Slack's `is_member` for the
  connection's app: `false` means the app must be invited to that channel
  before a door there hears anything; it's left out when Slack doesn't say.
- `GET /v1/accounts/{tenant}/grants/{id}/triggers/types?slug=...` reads the
  current definition and exact account, authenticated with the KIFF key of
  the connection's own agent or of the agent that asked for it. Supported
  slugs are `SLACKBOT_CHANNEL_MESSAGE_RECEIVED` and
  `SLACKBOT_DIRECT_MESSAGE_RECEIVED`.
- Device-signed `POST /v1/accounts/{tenant}/grants/{id}/triggers` takes
  `{account, slug, channels}`: a supported slug, and 1–100 distinct exact
  Slack conversation IDs. planque resolves the definition and pins its
  version, and builds each upstream config itself, so no subscription
  covers more than the approved channels. A channel-message door makes one
  subscription per channel, `{channel_id, is_bot_message: false}` (never a
  null `channel_id`, which would mean every channel). A direct-message door
  takes DM IDs (`D…`) and makes one subscription with no upstream filter;
  delivery is routed to its DM IDs only. Any other slug is 400. The answer is
  `{id, trigger, triggers, account, channels, definition}`, `id` and
  `trigger` naming the first subscription. If any step fails after an
  upstream subscription was made, every subscription of the request is
  deleted upstream and its record disabled, even if the request is gone; one
  the provider does not delete at once is noted and deleted by the sweep.
  A subscription already on before the request, and its record, stay as
  they were. A note carries its record's version: it is deleted upstream
  only after a write conditioned on that version marks it as being removed
  with a two-minute lease, exclusive through the provider call (taken over
  only once lapsed, settled only by a write conditioned on the claim),
  a newer record retires the note, and an approval that reuses an id being
  removed is 409 until the removal is done. The approval is limited to
  64 KB. The adapter independently rechecks account ownership and the
  pinned trigger definition before registering an instance. No listener is
  created without device approval.
- `GET .../triggers` lists this connection's records, for the same agents as
  `.../triggers/types`. Device-signed `DELETE .../triggers/{trigger}` takes an
  optional `{account}` (the connection's own account when left out) and
  disables local delivery before deleting the upstream listener.
  Disconnecting stops listeners and revokes the connection. Active door
  subscriptions keep a confirmed sign-in in use, even when no business
  action has been selected.
- A grant's view names its catalog `entry` (`connector:{provider}:{toolkit}`)
  and `provider`.

The first approved subscription registers this installation's fixed
`/connectors/composio/webhook` as the project webhook. An existing subscription
must already use that URL, V3 payloads and trigger-message events; planque
refuses to replace another destination. The returned signing secret stays
sealed in the existing KV/KMS store. A project key without subscription or
trigger write permissions is refused explicitly. Read-only discovery alone
does not establish those permissions.

Incoming raw bytes are authenticated with `webhook-id`, `webhook-timestamp`
and `webhook-signature` before routing. Signatures use HMAC-SHA256 over
`id.timestamp.rawBody`, with a five-minute tolerance. The handler matches the
stored trigger, connected account, user and allowed channel. Bot messages
and unrelated events are filtered. Tenant and KIFF agent come from the
approved connection record.

The receiver gets `{v:"planque.door.v1", id, tenant, agent, grant, provider,
account, trigger, trigger_slug, channel, sender, text, ts, thread?, timestamp}`.
`ts` is the message's own Slack ts, verbatim; `thread` its parent when it is already in a thread.
`sender` is the Slack user ID; the receiver's sender controls decide whether
work starts. Headers `Planque-Event-Id`, `Planque-Event-Timestamp` and
`Planque-Event-Signature` use the same signing format and the shared handoff
secret. Message IDs are stable for the connected account, channel and Slack
message timestamp, including across upstream retries.

Delivery is durable and payloads remain sealed while pending. The receiver
must deduplicate the stable ID and return 202 when taken or already taken.
Only 5xx or a lost answer is retried, with a lease and the scheduled sweep as
backup. Other statuses, including 401, 404 and 409, are terminal. Completed
or cancelled deliveries drop their message content. Disabling a route cancels
its queued deliveries; deleting the account removes its global event and
routing records. The oversight export includes the signed trigger approvals,
without project credentials or signing secrets.

## App events for a taf

Any other event a connection's app lists can wake a taf: a new deal, a paid
invoice, a reaction. Configure `PLANQUE_EVENT_URL` as its fixed HTTPS
receiver; events are signed with the same `PLANQUE_DOOR_SECRET`. Without it,
no app event can be approved (503).

The refund event a profile's case block names also goes to KIFF, which
follows a refund it decided until the payment processor says how it ended.
`PLANQUE_KIFF_EVENT_URL` is KIFF's fixed HTTPS receiver and
`PLANQUE_KIFF_EVENT_SECRET` names the Secrets Manager secret those events are
signed with: both or neither, at start and in `deploy/aws.sh`, which gives the
function a read of that one secret and nothing wider. Without them, no event
goes to KIFF. Either way, an event reaches KIFF only on a subscription the
owner approved for the taf.

- `GET .../triggers/types?slug=...` reads any event the connection's app
  lists, with its config schema and `door` saying whether it is a Slack door's
  event instead.
- Device-signed `POST .../triggers` takes `{account, slug, config}`. `config`
  is the owner's filters exactly as signed, at most 8 KB: an object whose
  every field the event's config schema declares, each required field
  present, each value of its declared type and, where the schema lists
  values, one of them. Anything else is refused, so a subscription never
  listens wider than what the owner read. It makes exactly one subscription
  with that config and answers `{id, subscription, account, event, config,
  definition}`. A door's events still take `channels`, and an app event never
  does.
- Taking back on failure, the cleanup sweep, disabling and disconnecting work
  as for doors.

### An app that's connected is used for the next job

A request for a new sign-in or key says who the taf is set up for (`person`,
their KIFF subject, named by the runner and never by the model). When that
person approved a connection to the same app and it works now, the answer is 400
`coach_request`, field `reuse`, and nothing is made: it names each one, how it's
connected, its account and mode, and the taf that uses it, and says to ask again
with `reuse`. `new_sign_in: true` asks for another all the same: they want
another account at the app, or none of these can do the job.

- **The same app** is one at the same address, or the one planque knows both by
  (its guide's name): a sign-in at the vendor's own page, a key and a managed
  sign-in are one app then. Where that isn't sure, nothing is said.
- **Only theirs:** an account can be shared, so a sign-in or key that somebody
  else gave isn't named, nor used for this person's taf, a managed app's held
  one included. One asked for by its id is answered as if it weren't there.
- **Any of the app's tools, on what's there.** A connection by a key to an app
  with a big description keeps the operations its first job took. A job that
  needs others has the description read again, at the address its person
  approved, and its tools are checked as a new key's are: what the description
  says then is what the new yes signs, and the key goes only where it went. A
  connection cut to operations signed by name (`api.operations`) stays cut.
- **A taf has one connection on each sign-in or key.** Where the taf that's
  set up for is connected through one already, the answer says to add to that
  connection and what it has, and `reuse` for that taf is refused with the same
  words. A second one would ask its person again for what they gave, and its
  Card would show each of those lines twice. Nothing stops `new_sign_in: true`:
  planque doesn't know which account a new sign-in is for until it's made.
- **A sign-in or key used again is asked for with its tools.** `reuse` with
  `tools: []` is 400 `coach_request`, field `tools`, and nothing is made: they're
  signed in, so there's nothing to connect first. Only a managed app's sign-in
  is reused with none. The tools are in KIFF before the yes, as a new key's are,
  so the taf's Card is drafted over them and signed with it.
- **The first to do more than look says so.** Where nothing approved on a
  sign-in or key could do more than look, ended connections included, one that
  would has a line on its approval: until now it was only for looking
  (`only_looked`). So does a taf's own connection that gains its first such tool.
- **A change through somebody's sign-in takes their own yes:** a connection that
  uses another's sign-in or key and has a tool that does more than look is
  approved only by who gave it (`signed_in_by`), however the yes comes. Anyone
  else gets 403 `not_their_sign_in`, with `words` for them, and nothing is
  granted. On a record from before that was kept, it's as it was.
- A managed app's own held sign-in is used by itself, as before.

**A write by an app's broad tool, on a sign-in that's there** (Stripe's
`stripe_api_write` narrowed to one operation, asked with `reuse`): its fields are
read through that sign-in with the app's describing tool, and held to before
anybody is asked. Nobody is asked for that look: it reads the names of an operation's
fields and nothing else, also where the sign-in is another person's on the account ([docs/api.md](api.md)). A refund is asked so for any
account: its amount counted, its currency read from the charge. With real money,
Stripe has a person approve each refund made over a sign-in, on its own page,
before it's retried with a token no taf has: there a key is what refunds.

### Stripe refunds through KIFF's governed path

Somebody whose Stripe is connected by their own key has refunds done on that
key, like a payment: a tool that moves money, its currency read from the charge
(Stripe's guide says how). On a sign-in at Stripe's own page it's the same, by
Stripe's own tools. Nothing sends them to a second sign-in. What follows is
planque's reviewed request, for the accounts named in its switch.

There a refund's money rules are reviewed code, never a model's draft. Refunds go
through the direct Stripe connection (catalog entry `stripe`, a sign-in to
`https://mcp.stripe.com` whose consent page offers test mode). When
`PLANQUE_STRIPE_REFUNDS` offers refunds to the account (`on`: every account,
for self-hosting and tests; `tenants:<id>[,<id>]`: those accounts only, the
others answered as if it were off; anything else: off) and such a connection
asks for the refund, planque
supplies the whole request itself (`stripe-refunds@1`,
`internal/planque/stripe_refunds.go`), the way it supplies the browser's.

- **What's asked:** one tool and no profile: `stripe_api_write` with
  `fixed_arguments` `{"stripe_api_operation_id": "PostRefunds", "livemode":
  false}`. Only test mode is offered for now: in live mode, Stripe may ask the
  owner to confirm each refund in its Dashboard, and that hasn't been checked,
  so `livemode: true` is refused (409). Anything else is refused, the caller's own
  account, arguments or profile included. Refunds go on a Stripe connection
  of their own, asked before it has tools; the taf's other Stripe tools go on
  another connection, with the profile Coach drafts.
- **What's granted:** five tools, each on the connection's account and in the asked mode:
  - `stripe_api_details`, Setup's read of an operation's fields;
  - `stripe_api_read` narrowed to `GetAccountsAccount` (the account read),
    `GetChargesCharge` (the charge, by `charge`) and `GetRefunds` (its
    refunds, by `charge`, at most 100);
  - `stripe_api_write` narrowed to `PostRefunds`, with `charge` and `amount`.

  **Which account:** Stripe's sign-in answer names none. Right after the
  owner signs in, planque calls Stripe's own `list_available_accounts_or_orgs`
  once, itself, with the new token, never on a caller's word. When it lists
  exactly one account, planque keeps it, with its mode, as the connection's
  `account`; with several or none, it keeps none. A refund connection without
  an account is asked to sign in again choosing one account in test mode
  (409), and one whose account is in live mode is refused (409).
- **The profile:** the refund moves money, in `EUR` minor units. planque
  writes its marker at `parameters.metadata.kiff_op`, inside the operation's
  fields, and the refund Stripe makes carries it at `metadata.kiff_op`, where
  the case's refunds read finds it. The case reads `id` from the account,
  `currency`, `amount_captured` and `disputed` from the charge, and `data[]`
  with `id`, `amount`, `status` and `metadata.kiff_op` from the refunds list.
  Stripe writes the currency in lower case (`eur`), and KIFF compares it
  without case. KIFF refuses a refund on a charge in another currency.
  The charge read answers the charge as a look at one does on any Stripe
  connection: `receipt_url`, the receipt page anyone holding it opens with no
  sign-in, is left out, and so is the card's `fingerprint`. Who paid, the
  card's last four digits and `metadata` stay, as in the list of charges.
- **Checked against Stripe's own description:** the narrowed tools' paths,
  the marker included, are checked against the fields `stripe_api_details`
  lists for each operation, once the owner approved it, before the refund is
  first sent. A marker inside `parameters` is allowed only on a tool narrowed
  to one write, and only under exactly that prefix.
- **Off by default.** Stripe's shapes were read on a test-mode connection;
  turn it on only after the account read is confirmed there too.

A drafted profile with a `case` block is refused on every connection.

The receiver gets `{v:"planque.event.v1", id, tenant, agent, grant, provider,
account, subscription, event, payload, timestamp}`: `event` is the event's
slug, `subscription` the approved subscription and `payload` the event's data
as the app sent it. The ID is stable for the connection, subscription and the
provider's event, so a redelivery is the same event. An event whose data is
over 64 KB is dropped and noted on the connection, never cut. Delivery,
sealing, retries and terminal answers are as for door messages.

## Who said no

A call that was sent and got no answer to pass on says who said no in its `structuredContent`, in one form for each way a
call goes out: a managed app, a person's own key, an app's own server. No app can write it: planque takes `refused_by` out of
every app's answer first.

| `refused_by` | Beside it | What happened |
|---|---|---|
| `app` | `status`, `code`, `whole`, `one` | The app refused. `status` is its HTTP status, 0 where it gave none. `code` is its own error code (`ErrorAccessDenied`), left out where it gave none, and never a sentence of its. Only `whole` and `one` together prove that nothing happened |
| `connection` | `code: service_refused`, `sent: true` | The service that reaches the app said no itself |
| `connection` | `code: answer_withheld`, `sent: true` | The app answered, and planque couldn't read the answer to take out what it holds |
| `connection` | `code: answer_lost`, `sent: "unknown"` | No answer came |
| `connection` | any other `code`, `sent: false` | planque sent nothing |
