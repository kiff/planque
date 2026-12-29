# Connecting vendor operations

planque holds the vendor credential and sends each operation only with the
permit for that exact call. The owner approves the requested connection on
their device before its tools become available.

It follows the sign-in standard vendors' MCP servers speak: OAuth 2.1 with
discovery (RFC 9728, RFC 8414), dynamic client registration (RFC 7591) and
PKCE.

## MCP client identity

When the authorization server advertises
`client_id_metadata_document_supported: true`, planque uses its configured
HTTPS `/oauth/client-metadata.json` URL as its client id. The document fixes
the client name, redirect URI, response types and grant types. Its contents
never depend on the request's Host header, account or grant.

Servers offering dynamic registration continue to use that flow when they
do not advertise client metadata support. PKCE, resource binding, one-use
state and confirmation on the approving device apply to both flows.

A sign-in link that came back once stays one-use: landed on again (a
vendor's "click here" after its redirect, a reopened tab), it runs nothing
and moves no grant. Until the link's own deadline planque keeps a mark of
it, by the state's hash, never the state, so the page can say what
happened: the sign-in already went through (its grant is signed in or
connected), so the owner goes back to tafs, where it finishes; or the link
was used and the sign-in starts again from tafs. A link planque never gave
is unknown, as before. The page names the app, never a grant, an account or
a code.

**The resource.** A server's metadata must name the server planque calls:
the same URL, or the same scheme and host with a path made of the server's
leading segments, as a server at `https://mcp.example.com/mcp` may name
`https://mcp.example.com`. The sign-in is bound to the resource the metadata names. Another
host, a port, a query or a sibling path (`/mcpx` for `/mcp`) is refused.

**The read mark is planque's alone.** agents tells a person's records from
what isn't theirs by the mark planque puts on a browser's answer (`_meta`
`dev.kiff/read`, `{"session": "person"}` or `"none"`). A vendor's own
`dev.kiff/read` is taken out of every answer planque relays, whatever it says,
and the rest of its `_meta` stays: no server marks its own answers as not the
person's.

**A server that asks no sign-in.** A server given by its address that takes
`initialize` with no token (a 2xx, no 401) and has no protected-resource
metadata (its well-known address answers 404 or 410) asks no sign-in. Its
request says so (`no_sign_in: true`), so the yes signs it with the address;
approving it connects at once, with no sign-in to open and nothing kept to
refresh or sign out of, so "Sign in again" is never offered. It's told by
that answer alone: a server that takes the call but has metadata, one whose
metadata can't be read, any other status, and a 401 with metadata that can't
be read stay errors, as before. Its tools are listed, and each call relayed,
with no credential, through the client every vendor's call goes through
(public addresses only, checked after DNS, redirects included), and nothing
of ours is on the request but the call's own arguments. Every answer it
gives is marked as read with no session of the person's (`_meta`
`dev.kiff/read` `{"session": "none"}`). If it answers 401 later, the call isn't
sent (`asks_sign_in`), its tools leave KIFF, and the connection fails with
`failed_cause` `asks_sign_in`: its person connects it again to sign in. A
yes that finds it asking for a sign-in already fails the same way.

**A vendor that refuses planque's client.** Some authorization servers let
only the clients they allow register (some allow-list the redirect URIs of
MCP clients). When one refuses planque's registration with a 4xx, approving
the grant answers 502 with `code: "vendor_refused_client"` and words the apps
can show: the vendor doesn't allow tafs to sign in yet, and nothing was
connected. One log line says it too, `client registration refused`, with the
grant, the vendor's host, its status and its OAuth error code, never its
description. The grant stays pending.

**The scopes.** planque asks for every scope a server's metadata lists
(`scopes_supported`): the owner's Card alone decides what a taf may do.

**An account that holds its person's own money isn't connected,** at a bank or
a service like one, on any account and by any way in (`money_accounts.go` names
them: Airwallex, Alpaca, Brex, Coinbase, Dwolla, Mastercard Open Finance, Mercury,
Plaid, Qonto, Ramp, Synapse and Wise). What it reads is their bank's data, and its key can move
what's in it, whatever tools are offered over it. Asked for on its domain (its
MCP server, its API by a key, a registered app or a published entry there), by
an entry of its name, or through the managed connector, it's refused with 403
`app_closed` before planque reaches it, so no sign-in starts and no token or key
is kept. The catalog offers it nowhere. A connection from before is approved for
nothing and has no call sent, read or write; it can be disconnected. Taking
payments isn't this: Stripe is connected.

And whatever server lists them, the tools that approve or decline a request at a
bank (`approve_request`, `decline_request`) are never listed, granted or called:
that's the account holder's own act.

**What was granted.** A vendor's token answer may name the scope it granted.
planque keeps those names (never the token) on the grant, as
`granted_scopes`, read with the account's key.

Reference: [MCP authorization](https://modelcontextprotocol.io/specification/2025-11-25/basic/authorization).

## Selecting REST operations

An API-key grant can select operations when the vendor publishes a large
OpenAPI description:

```json
{
  "kind": "api_key",
  "agent": "support",
  "tools": [],
  "api": {
    "url": "https://support.example/openapi.json",
    "base": "https://support.example/v1",
    "auth": {"in": "header", "name": "X-API-Key"},
    "operations": ["listTickets", "replyToTicket"]
  }
}
```

The source may be up to 16 MB. A selection contains at most 500 distinct
operation names, as normalized in the tool catalog. A missing or unsupported
operation refuses the selection; it never silently grants a smaller set.
The stored snapshot keeps only those operations, together with the SHA-256
of the complete source. Both the selection and source digest are part of
the request the owner approves. An omitted selection retains the existing
complete-catalog behavior and its 500-operation limit.

Each operation's semantic fingerprint covers its method, path, parameter
locations, argument schema and request-body form. Descriptions and titles
are excluded. Argument names, including an argument named `description`,
and schema constants remain part of the fingerprint.

## A catalog kept under an earlier rule

A grant's catalog keeps the rule it was filtered by (`catalog_rule`). A catalog read that finds
another, after what planque serves changed, lists the tools again with the
grant's own sign-in before answering (`relistCatalog`), and refuses (503) if it can't, never
answering a stale list. Only the catalog to choose from changes: the tools the owner approved stay
as they are.

**Array arguments** (`narrow.go`): a narrowed tool's argument may be
`"type": "array"` with a `schema`, a JSON Schema of `type`, `properties`,
`required`, `items`, `enum`, `maxLength`, `maxItems` and `description` only.
Its items are objects, each naming its fields, plain values (strings,
integers, numbers or booleans: a draft's cc addresses), or rows of plain
values, one level deep (a sheet's `values`: `[["Ana", 12]]`), each cell
checked as a plain value; a row of objects or of rows is refused. Annotations a
provider's generated schema carries (`title`, `default`, `examples`,
`example`, `$comment`, `deprecated`, `readOnly`, `writeOnly`, `nullable`,
`format`, which planque never checked) are dropped at every level, and an
optional value written as `anyOf` (or `oneOf`) of it and `{"type": "null"}`
is read as the value alone, before the schema is checked: the request is
stored, declared and signed without them. Any other keyword (`pattern`,
`minimum`, `minItems`, `const`, `$ref`, another `anyOf`) restricts or can't
be checked, so it is refused (`argument_schema`), never dropped. The agent
sees that schema. A call whose value has a field the schema doesn't name, the wrong kind
of value, a value outside its list, or a missing required field is refused.

**Object arguments** (`narrow.go`, `checkObject`): an argument may also be
`"type": "object"` with a `schema` naming each field the taf may set (a sheet
row's update, whose `values` is a text per column):
`{"path": "values", "type": "object", "schema": {"type": "object", "properties": {"Introduction": {"type": "string"}}}}`.
Each field is a plain value or an array, as an array argument's schema is.
It is never another object (name a nested object's fields as arguments of
their own, at their paths), never `null`, a type list or alternatives. A
field's name is 1 to 64 characters with no dot (spaces are fine: "First
name"), since a field's path is the argument's and its name split on dots,
which is how the disclosure line finds the text. An object names at most 50
fields, and takes `type`, `properties`, `required` and `description` only
(no `enum`, `items` or lengths on the object itself). The
same keywords are taken, and the same annotations dropped. A field the
schema doesn't name is refused, whatever `additionalProperties` says. An
object that names its fields is stored closed (`additionalProperties: false`),
even when it came open (`true`, or a schema such as the vendor's "a text per
column"): closing only narrows it, and what is stored and signed says so. An
open object that names no field is refused, and so is an object with no schema
or no `properties`: each is told to name the fields the taf writes, by the names
the job or the owner gives (the column it marks), with an example. The approval names the fields
(`values (Introduction)`). An object argument is never the amount or the
resource, and it can't share its path with a pin or another argument inside
it. Lifting each field as its own argument (`values.Introduction`, a string)
still works. An `argument_type` refusal shows both forms, so a retry works
whichever the taf picks. KIFF never gets an argument's schema: planque checks
each call against it. A refusal of an argument's type or schema carries its
`shape`, the declaration by keys and types alone (field names, an enum's
count, never a value or a description), and planque logs it.

**The vendor's allowed values** (`narrow.go`, `schemaOver`): a narrowed
string, number or boolean argument keeps the `enum` the vendor's description
gives at its path (at most 50 values, each of the argument's type), so the
agent is shown the values the vendor takes instead of a bare string. A call
with another value is refused before anything is sent, naming the values it
takes: a desk asked for `status=new` when its statuses are open, pending and
solved answers an empty list, not an error, and the taf would read that as
"no tickets". A grant connected before keeps its schema until its tools are
connected again.

**Arguments checked against the account** (`one_of`): a string argument may
name a read-only tool of the same grant and the dotted path of the values it
allows (`{"tool": "get_organization", "path": "organization.bank_accounts.iban"}`).
On an API-key grant, planque makes that read with the grant's key before each
call and refuses a value it doesn't list.

## Telegram bots

A Telegram bot connects as an API-key grant with planque's own description of
the Bot API, so nothing is fetched:

```json
{"kind": "api_key", "agent": "support", "tools": [], "api": {"url": "https://core.telegram.org/bots/api"}}
```

The key is the bot's token from BotFather. Before keeping it, planque calls
`getMe`, and a token Telegram refuses keeps nothing. planque then calls
`setWebhook` with an opaque per-grant URL (`/telegram/{hook}`), a random
secret token and `allowed_updates: ["message"]`. Telegram keeps one webhook
per bot, so the newest grant for a bot receives its messages.

Each delivery must carry the secret in `X-Telegram-Bot-Api-Secret-Token`,
compared before the body is read. A missing or wrong secret is answered 401.
planque hands over a person's text in a private chat with the bot, or a group
message whose entities mention it, as a door message:

```json
{"v": "planque.door.v1", "app": "telegram", "id": "evt_…", "tenant": "…", "agent": "…",
 "grant": "…", "provider": "telegram", "chat": "-100200300", "sender": "5001",
 "thread": "77", "message_id": "42", "name": "Ana Ruiz", "text": "…", "timestamp": 1800000000}
```

Ids are numeric strings, and a username is never a key. `thread` is present
only in a forum topic. The id is derived from the grant and the update's
`update_id`, so a redelivered update reaches tafs once. Every other update
is answered 200 and dropped, so Telegram does not retry it.

`send_message` takes `chat_id`, `text`, and optionally `message_thread_id`
and `reply_to_message_id`. Text over 4,096 characters (UTF-16 code units) is
sent as several messages, cut at a line break or space where possible, with
the reply on the first part. If a later part fails, the result says how many
parts were sent. Disconnecting the grant calls `deleteWebhook` before the
token is deleted.

## The browser

A browser grant (kiff/planque#86) lets a taf use websites: planque drives a
browser in a worker that keeps nothing between calls, with a fixed set of
tools planque carries and a reviewed profile, so KIFF decides each call on
the taf's Card like any relayed call. Nothing is site-specific.

```json
{"kind": "browser", "agent": "support", "tools": [],
 "browser": {"sites": ["shop.example"], "currency": "EUR"}}
```

`tools` names which of the browser's tools the taf gets (`[]` is all of
them): `browse_open` and `browse_read` read a page, `browse_find` finds
elements on it, `browse_view` sorts, filters or pages a list or follows a
link on the sites (it sends nothing typed), `browse_act` fills in
and clicks (a write counted per call), `browse_checkout` reads a checkout
(the site, its lines, the total and the currency), and `browse_pay`
completes one. `browse_look` (only where planque runs with
`PLANQUE_LOOK=on`, on a grant asked with `"look": true` and approved
with the owner's words for it) answers a JPEG of the page as it's shown,
at most 1280 wide and 1 MB, with every password, card and code field and
every other site's frame covered by a box painted onto the image, never
in the page. There's no picture of a page that takes a payment, asks for
a one-time code, shows a card number, IBAN or key in its text, is still
loading, or whose covers moved while it was taken
(`look_payment`, `look_code`, `look_secret_text`, `look_uncovered`). `browse_product` (only where planque runs with `PLANQUE_PRODUCT=on`,
in the hosted browser, and only when `tools` names it) reads the page's one
schema.org `Product` and answers its typed facts: name, picture, price and
currency, a struck-through `was` price, seller, delivery days and returns,
never the page's prose. A page that states its product only as a
`ProductGroup` (Shopify's shape) is read as the variant the page's address
names, else its only variant: a variant's `url`, else its `@id`, each only when it's more
than a fragment, is the page's address (scheme, host, path and query, the
fragment dropped, the host's case, a default port, a trailing `/` and
percent-escapes aside), or carries a query the page's address carries key
for key (a campaign's extra keys aside). Its own price, offers and GTINs;
its name, picture, brand and returns, else the group's. Several variants
with none named, or more than one named, answer `no_product` with the
count, never the first; only the first 50 variants are read. Each read is kept for an hour under a `read_id`
with the account, connection, taf, run, call, final address and time. The
switch is read at each call: once it's off, a connection that took the tool
reads nothing (`product_off`, before any browser opens, nothing kept).
With `PLANQUE_PICTURE_HOSTS=on`, a read that finds a product also tells
KIFF, under the account's connector key, the page's host and the hosts
the page's own frame loaded an image from (`POST
/v1/commerce/picture-hosts`, at most 10, the product picture's host
first when it loaded), so KIFF shows that product's picture and fetches
it only from those hosts. Only what the hosted worker saw answer counts:
an https image that answered 2xx with an image type, never a host the
page only names, a frame's image, an address or another port. A page on
a blocked site (`browser.AnySiteRefused`) tells nothing, and a blocked
site among the image hosts is dropped. It's best effort: when KIFF
doesn't take it, the read answers all the same and shows no picture.
The answer never carries the hosts.

**A page is read once it's still.** Many pages draw their figures with a
script, after their document has loaded. So an open, a read, a find, a view act
and a step each wait until the page has had nothing on its way for 0.4 seconds:
no document, script or data that it asked for. A page that never goes still is
read after 3 seconds. Where it still waited for an answer then, the answer says
so (`loading`): what isn't on the page may be what's still to come. A send that's
kept for the person isn't waited for. No site has a wait of its own.

**A page's own POST goes until something is done on its site.** Some pages ask
their own site for what they show by a POST. Its script may, over the page's
own scheme and to its own site, until the first act there in the session: a
field filled, a click, a press of a view act, or the person's own input in the
live view. A site is a registrable domain, so its other hosts count with it.
Where the session begins with a sign-in that was kept, that sign-in's sites are
held from its start, since a page there asks as the person.
From that act on every POST there is held as any send is, on each of its pages
until the session ends: a page may keep what was typed, or a send that was
refused, and try it again by itself. A page that an act led to counts as acted
on, on any site. A form's submit, a frame's or a worker's request, a beacon, and
a POST to another site or a payment host are held from the start. Where a page's
own request was held as it opened, the read says so in `not_asked`: the page may
lack what it asked for.

`browse_product_data` (the same switch, the hosted side only, and only when
`tools` names it) reads the same facts without a browser: the hosted worker
sends one https GET for the page alone, as the agent, and parses its HTML
for the one `Product`, as `browse_product` does in the browser. It answers
the same typed facts and `read_id`, kept the same way with `way:
"plain_get"`. The request goes straight out, with no proxy, no cookie,
no sign-in and no other credential, only to port 443; every address the
name resolves to must be public, and the address actually dialled is
checked again. Each redirect is a new request under the same checks, at
most 5. robots.txt is read through the same client, an error refuses, and
the pause between one host's pages is the browser's, kept across both
tools. A page over 2 MiB once decoded, headers over 64 KiB, or a page that
isn't HTML gives nothing. A refusal names the shop and why
(`robots_refused`, `crawl_delay_closed`, `too_many_redirects`,
`page_status` with the status, `page_too_big`, `page_not_html`,
`page_unreachable`), never anything of the page. It needs a worker that
reports contract 10 or later; an older one answers `browser_down`
before anything is sent. Both tools also read a product's GTIN (8, 12, 13
or 14 digits with a valid check digit, all stated ones agreeing), maker's
reference and brand.

With `catalog: true`, `browse_product_data` reads the product from the
shop's own public catalog instead (contract 11; an older worker answers
`browser_down` before anything is sent, and no other tool takes
`catalog`). The page is read as above; its own answer then says which
platform serves it, and only a path is taken from it, never a list of
shops: a page that answers `powered-by: Shopify` on a `/products/<handle>`
path (with an optional locale and collection) has its catalog at
`/products/<handle>.json` on the page's own origin, the handle one path
segment. Its GET is under the page's checks and the same per-host pause,
sends `Accept: application/json`, follows a redirect only on the page's
origin (one to another host answers `no_catalog`, and nothing is sent
there), takes only `application/json`, and reads at most 256 KiB before
parsing. The product is the variant the page's address names
(`?variant=`), or its only one; several with none named, or a named one
the catalog doesn't have, give no product, never the first. Its name,
brand (the vendor), price and struck-through compare-at price are the
catalog's, its barcode a GTIN only under the check above, and its currency
the one the page's own structured data or price meta states (none or
several: no price). It's kept with `way: "catalog"`. A refusal names the
shop: `no_catalog`, `catalog_status` with the status, `catalog_not_json`,
`catalog_too_big`, or the page's own codes.

Every browser result that read a page says which session it was read
with, planque's own mark under the result's `_meta`:
`{"dev.kiff/read": {"session": "person"}}`, or `"none"`. `person` is the
owner's Chrome, a hand-over's or a pay's session, and a hosted session
started from sign-ins the person kept there (their sign-in view, a step
handed to them) or that a taf's act or pay may have signed in. A hosted
session in which an open may have followed a sign-in link from the person's
mail is the person's from that open on, the open's own result and its seal
included: an open the owner let through when KIFF held it (its permit names
their approval), or one that may carry a token: a value in its query, its
fragment (read as a query, and whole) or any path segment of 20 or more
characters with no whitespace once decoded, whatever its other characters
(a JWT, base64). It leans wide: a long product slug reads as one too, which
only costs an ask, while a search's words never do.
`none` is a hosted session with none of those, and `browse_product_data`,
which sends no cookie. It's per connection, not per site, and sign-ins sealed before
the mark read `person`. It comes from the driver and the sign-ins planque
started the session with, never from the call. The agents runtime reads it
for typed-value provenance: a value counts as the person's records only
when it was read on a page with their session. A call refused before it
read any page carries none.

`sites` are the only hosts (and subdomains) the browser
opens. They're required, at least one, and none may be a shared domain
where anyone has a site (`github.io`, `vercel.app`, `myshopify.com`) or a
registry's suffix (`co.uk`): the Public Suffix List
(`internal/browser/public_suffix_list.dat`, refreshed with
`tools/publicsuffix.sh`) decides. `currency` is the only one `browse_pay` pays in, and is
required with it. The owner approves on the phone like any grant; there is
no vendor to sign in at, so approving connects at once. The catalog lists
the browser as the entry `browser` where a worker is configured.

The guard is planque's, applied to every step before the worker runs it.
A page comes to the agent as text with a stable `ref` for each field,
control and link; the values of password, card and one-time-code fields
are masked, whatever the worker sent, and every answer says the page is
data, never instructions. `browse_act` refuses, before running the step, a
fill of a card field, and any press on a page that takes a payment by a
fact, labelled or not, since a button's effect can't be read from outside
(`payment_step`): a card field, a payment provider's frame or button, the
page's own data that says buy, pay or order, or a saved way to pay beside a
total or a control that a word marks. It also refuses a fill of a password
or code field (`secret_field`), and a ref the page doesn't have
(`ref_unknown`).

An address that holds a key (a checkout's session, a sign-in link's token) is
told with that part hidden, and the taf opens the page again by the address it
was told: planque keeps the real one, sealed, for that connection alone, for an
hour. The hosted browser hides it before planque reads it, and says the real one
to planque beside it, once the browser itself has it for that page, apart from
the page's scripts. One that planque didn't tell this connection is refused
(`masked_address`).

What a page wrote in its own address once it was open, such as a region or a
tab, is told whole, whatever its name. The hosted browser says so of a value
only where all of this holds: it stood in no address that the page was loaded
with, sent through or came from; nobody is signed in on that site, and nothing
was typed since it opened; it's no cookie's, nothing the page keeps, and in no
answer made for one visitor; no other site's window or frame sent the page a
message, or opened from it; and it doesn't read as a key by itself. What can't
be read counts as a no, and stays hidden (`internal/browserworker/written.go`).

**A press that may place an order** is another thing: the page shows an
order's total, or a word says so (the control's own, in en, fr, de, es, it,
nl or pt, one in its attributes, or one in the address its form goes to), or
it submits beside a saved way to pay. An address page with its summary looks
the same as a one-page order by invoice, so neither is refused. The read
gives such a control or link `may_place_an_order`, with the total that the
page shows or "no total on the page", and `saved_way_to_pay` where that's what
asks. The step has to say both back exactly, so whoever is asked reads them.
It runs only on its person's yes to that very call (the permit names the
approval, and is bound to the call's arguments), whatever a Card
opens, and as the call's last step; where the total has changed since, nothing
is pressed. **What became of it is said as the press ends** (`may_have_ordered`
and a sentence): after such a press, or any form that was sent, with an order's
number that the page before it didn't show; and after such a press whose page
nobody could read, one on another site among them, as an order that may have
been placed. Never as nothing done.

This holds in the browser planque runs, where its worker says which mark is a
fact and which a word (`browser.OrderFactsContract`). An older worker, and the
owner's own Chrome, keep the stricter rule (`browser.MayPay`): on a page with a
total, or with any control that a word marks, each press is `payment_step`,
with a yes or without, and no read speaks of an order's yes.

Each step is exactly one of its kinds in the tool's schema (fill, select,
click, check, press, scroll, back), with only its own keys, so the taf is told
before the call is held; `option` goes only with select. Each step names its ref by the page's own words: `label`,
the words the read gave it, with `submits: true` for a step that submits
and `to`, the host a link goes to. A held call shows them to the
owner, so planque refuses a step whose words aren't the page's
(`label_mismatch`): a missing or different label, a submit not said to
submit, or one said to that doesn't, a link to another host, or a
control or link with no words, which the owner couldn't read. Whether a step
submits is the page's, never the step's (`browser.Submitting`, the owner's
Chrome's `submitting`, case for case in kiff/tafs
`vectors/browser-acts.json`, vendored in `internal/browser/testdata`): a
click on a control the read marks `submits` (a form's submit, or a control
whose own words are a refused word or one that sends or books: send,
submit, book, reserve, apply, post, publish, share, save, in English,
German, French, Spanish and Japanese), any Enter (on a field, control or
link, or a line break typed key by key into any field but a textarea,
where it's text), or a fill into a field the read
marks `personal` (an email or phone by its input type, or an autocomplete
token for an email, phone, name, street address or birthday), as a page's
suggest-as-you-type request would carry it. Escape or an arrow on a
submitting control activates nothing, so it leaves `submits` out. A control
named only in another language, and a button a script makes submit, read
as not submitting: the send fence still holds whatever they send, and
`payment_step` stays the net for paying. Links are followed. The steps before it ran, and the
answer says how many. A step that takes the browser off the grant's sites
stops it there (`site_not_listed`). A URL off the sites, a local name or an
address written out, or a non-https URL is refused before any browser
starts (`site_not_listed`, `address_private`, `bad_url`), and so is the
page the browser lands on after a redirect: it is not read, and no checkout
is recorded from it.

**What a form sends** (kiff/tafs `vectors/browser-acts.json`, `forms` and
`form_steps`; the owner's Chrome holds a step to it the same way). The read
gives a control that submits a form, and a field whose Enter submits one,
its form's `form`: `{method, action}`, the method `get`, `post` or `dialog`
and the action an https address without its query or fragment, read from
the submitter's own `formmethod` and `formaction` first, then the form's. A
form holding a password, code, card, file or personal field says only where it
goes: `{host}`, that one key, the whole origin (`https://pay.example`), and
nothing of what's in it. So does a `get` form that shows no field, or one past
the bounds below. The host is `""` where it can't be read, as with an action
that isn't https. A `get` mark also names what its form can
send, so the permit KIFF signs names it: `{method, action, enctype, fields}`,
`enctype` `application/x-www-form-urlencoded` and `fields` each name the
form can send with the most times it can go out, from its structure at the
read: every enabled named field once (a hidden one too, a radio group once,
a multiple select once per option that can be picked), and of the buttons
only the submitter (an image button as `name.x` and `name.y`).
Never a value, and the act's own steps never change it. It also has
`search: true` where the page itself marks its form as a search: the form, or a
box around it, has the search role or is the `search` element, or each of its
fields that a person types in is of type `search`. A form with a field of
several lines, or with an editable box in it, never has it. No word on the page is read for it. A step may
leave it out, and is then decided on as any form's; it can't say it where the
read doesn't. Where a call names a search and its person wasn't asked, each fill
before it goes in that form's own field of one line: into any other field, a
message box beside it or another form's, nothing is typed (`form_mismatch`). A
`get` form with
more than 64 names, a name sent more than 64 times, a name over 128 bytes, with
a control character or holding what a read masks, names over 2,048 bytes in
all, a `dirname` or a form-associated custom element says its `{host}` alone;
one with no name to send keeps `{method, action}`. A click or a press that submits may say
`form`, exactly as the read gave it, in any of these shapes (the tool's schema
lists each, since KIFF refuses a call that doesn't fit it); planque refuses it
before anything runs
(`form_mismatch`) when its ref has no mark, the mark is another, or the step
sends no form (a fill, a select, a scroll, back, a link).

**Where a step runs.** On the origin (scheme, host and port) of the call's
`url`, and nowhere else: that address is what the Card was asked about. A page
that opens elsewhere, by a redirect or in the browser's kept session, gets no
step and no pay; the answer is `other_site`, with the page's own `site` and
`url`, so the next call names that one and is decided on it. A step whose form,
by the read's mark, goes to another origin than the call's says `form`, exactly
as the read gave it, or is refused with `other_site` and that origin, nothing
sent. A form whose `host` is `""` can't be named by any step: it goes only on
its person's own yes to that call, and never because a Card's figure let the
call through.

**What a late yes sends.** `browse_open` and `browse_act` answer a page's `read`
as the page's own fingerprint and, after a dot, the name of this showing of it:
the fingerprint leaves values out, so the same page with other values in its
fields has the same one, and another showing. A call names both, so what its
person says yes to is one showing. When that yes comes later, in either browser,
its steps run only when everything they would send is as it was in that showing:
the whole address with its query, the form, each of its fields and what's in it,
the ones the page hides included, the control, and the total where the page has
one. A press that sends no form of its own is a script's, which may send anything
on the page, so it's held to the page's address and all its fields; a link is held
to its address. What's written in no field of a form is held for every press, since
the page's script may read it as the form goes, as a mail's does with its message:
the page's own editors, and the fields that stand in no form, in an open shadow root
or in a frame of the page's own site. Anything else is `page_changed`, nothing
sent, and so is a showing that isn't kept, or a call that names none on a page
shown more than one way. planque keeps a showing seven days, as salted digests:
none of the page's words, values or addresses.

The hosted browser says what a press sends as one digest, `sends`, which no
answer to a taf carries: the hidden values never leave its worker. A password,
a card number or a code the person types is in it only as filled or empty. A form
that can send what its fields don't show (a `dirname`, a form-associated custom
element) has none, and nor does any press on a page whose editors hold more than a
million characters. Where there's none, as in a worker before this one and in the
owner's Chrome until its extension says it, a late yes runs only on a page that
reads exactly as it was shown, and a page that moved is `page_changed`. What a page's
script adds as the form goes can't be read before the press, and nor can an editor in
a frame of another site, in a closed shadow root or drawn as a picture; a `GET` is held to
its fields' names, above.

No list says which hidden field is only a token: a name says nothing of what a
field does. So where a shop gives its form a new token at each opening, a late
yes ends, and its person is asked once more. The log line `a yes met its page` says how
each ended, by one word and with nothing of the page: `same` (it ran), `changed`,
`hidden_change` (only what the page doesn't show) or `unsaid` (it moved, and the browser
can't say).

In the hosted
browser the click is then held to the mark twice: at the submit, in the
page, a submit whose own submitter and form now send otherwise (the page's
script moved the action, changed the method or added a field after the
read) is stopped; and at the request, the tab's first page request must be
the mark's method to its exact origin and path, and, for a mark that
names its fields, its query may carry only those names, each no more often
than its count; one that isn't is failed before it leaves. Until that request has gone, a page load in any
frame is failed too, so a form sent into an iframe never leaves; after it,
the answer's own frames load as any page's do. Where the hold failed a
request, the step answers `form_mismatch` and nothing of it was sent. A
click that made no page load at all (the page stopped the submit) also
answers `form_mismatch`, but not as unsent: what it sent can't be said. A `get` mark then keeps the tab on the form's host
until the page settles: an answer that moves the page to another host is
stopped there, and since the form did go, the step's outcome is one planque
can't vouch for. A `{host}` mark holds the click to that origin by any method
and path, whether the step says it or not (planque tells the browser): a submit
the page moves to another origin is stopped, or fails at its request, and
answers `form_mismatch`. Such a form is often sent by its page's own script, so
no page load at all is no fault there: what the script posts meets the send
fence and is held with the site it goes to. One the fence lets on to the named
site is the form's own, so the page may then go on to where the shop takes
payment. Until the tab itself has gone to that site, any form the page sends is
held to it, in the tab or into a frame, also after a script's send: which load is
a form's is what the browser says of it, so a frame the page opens for itself,
such as a card's fields, loads. Where a form was stopped after something had
gone, the step answers `form_mismatch` and isn't said as unsent.
What a page's script puts in an address it fetches from another site of the
same connection isn't seen as the form's, with this mark or without it. A
`dialog` mark sends nothing, so any page request fails
the step. A `post` mark that names its fields (`enctype` and `fields`, as a form or
in parts) is sent on the one yes its person gave the call: the request that
this form makes, to its address, with the names and values that the browser
read at the click, once. The call has to name the form itself, and each field
of it that was filled is one that this call filled. **A form that holds an
address, a name or another detail of somebody's** says its site alone, and goes
the same way, once, on a yes to a call whose steps wrote what's in it: it posts to its page's own
site, each field that the page shows filled in or chosen was written by a step
of that call and still holds that value, no password, card, code or file is in
it, filled or not, and nothing of a person's stands in it that the page doesn't
show. Where only fields that no step wrote keep it from going (a country that
the page chose), the step is refused before anything is pressed
(`form_unsaid`), and the answer names them, so the next call says them too.
A form with such a detail that goes by GET is held to the site its step says, as it
was, with a yes or without. Any other `post` is held
by the send fence (`held_send`): a mark with no fields, a form with a file, a
password or a card's field, one to another site, and a value or a name the page
changes after the read. No list of sites or paths lets one through. The hosted browser holds `form` on a click; a press with `form` is the
owner's Chrome's.

**What a page's script sends, in the hosted browser** (`internal/planque/own_send.go`).
Many shops fill the cart that way, with no form. The send fence keeps that
request paused, and the browser says what it is as a `post` mark: its address,
and each name with its count. The mark is whole only where every value is
accounted for: a whole number of at most three digits, or a value that stood in
the page's own markup before the step. In any other case (a text that a step
typed, a value of the script's own, a body in JSON) it says the site alone,
and its person sees the request and sends it with **Send it**, as before.
A quantity in it is, by its name, what a step typed into that field or what the
page shows in it, and one that a step typed is there. **A quantity that no field
stands for** (a plain "Add to cart" whose script sends `quantity=1`) is said in
the mark, `counts: {"quantity": "1"}`, so whoever is asked reads it, and the
request goes only by the call that says those very numbers. No number is said
where a field of that name shows something else, where the request's view hides
it, in the address, or on a page that holds a filled card or one-time code
field: that request is its person's to see and send. The answer after it has the
numbers under `sent`, and tells the taf to read the cart. Where a Card let the
step go with nobody asked, a number that no field showed is told there too, and
never one that may be a card's or a one-time code. **A purchase's own step says
its number first,** as on a yes, though nobody is asked: its permit has
`to_buy: true`, which KIFF signs only where a Card that buys by itself let the
call go. Its request waits for the call that names the number, and one that
can't be said is the person's to send. A quantity is any whole number under 1,000. And where a field shows a
number, nothing goes under its name but what it shows, however it's written
("1,000", "20 pcs", another script's digits). With a whole mark the step answers
`held_send` with `state: "waits"` and the `form`, both the form and the next step
in the answer's text too, since an agent reads that alone. The same call with that `form` and `submits: true` is decided on by
KIFF, and then lets that one request go, once, by its id and its digest: method,
whole address and body. A second request of the click is failed. After ten
minutes the page is read anew and the click made again: the same request by its
digest goes, and for any other the answer is "Nothing was sent: the page
changed since you said yes.", with no second question. A script that sends no
more than the form its call named goes in that call; after a yes, only with the
quantities that its person was shown. A browser or a server from before this
says no such mark, and holds as it did.

An account's hosted browser runs a set number of sessions at a time (one, two
or three; with credit holds and a pool that grows, as many as its credits
cover): a taf's call, a pay or the owner's sign-in view. A call that finds
them all at work is refused before anything starts (`browser_busy`, with
`retry_after` in seconds); one the owner approved waits for one, up to 20 seconds and never past its permit, so it and the call fit inside KIFF's 30-second forward timeout.
The worker can be busy too: each of its tasks serves one browser session, and a
fresh task keeps a site's spacing for a minute before its first. A start
the worker refuses as busy (its 503, "every session is in use") is the same
`browser_busy`, sent false, with `retry_after` the fresh task's wait, on
`browse_open`, `browse_act`, `browse_pay` and the hand-over; the phone's
sign-in view answers 409 `browser_busy` and gives its lease back. It's never
`browser_unavailable`, which stays for a worker that can't start at all.

**A browser that only waits keeps nobody out.** A run's browser is kept for
the run's next call, and one whose send waits for its person is kept for
their yes. Between two calls it rests (worker contract 12): its network is
shut, so its page sends and loads nothing, the time of its last page on each
host is written down, and its sites are free for any other session. A run's
sign-ins and cart are sealed then too, so a step whose person says yes after
the browser has gone goes on in a new one from there, once, or is refused
with why (`browser_busy`, `page_changed`). What goes
on with it takes the sites again first, with the pauses as they are by then,
and only then is its network opened. If another session is on a site by then,
the call is `browser_busy` and the browser stays as it was; a person's yes to
a held send waits its turn inside that yes, and they aren't asked twice (the
view answers 409 `send_waits`, sent false, and its page asks again by
itself). A page is one connection's alone: no other call is ever answered
from it. A call at work, a payment from its first step to its answer, and the
person's own sign-in and hand-over keep their sites throughout. An account at
its number of sessions ends the browser that has waited longest, its sign-ins
kept, for a call that needs one, and never one with a send that waits. With an
older worker, a kept browser keeps its sites, as before.

planque's log says why a call was `browser_busy` (`busy` on the call's line):
`site_in_use`, `site_spacing`, `account_sessions`, `turn`, `no_task`,
`settling` or `page_spacing`. The answer never does, since a site in use may
be another account's session.

**Credits.** With `PLANQUE_BROWSER_HOLDS` on, a session is paid in the
account's credits, 1 per browser minute (KIFF's `docs/browser-holds.md`).
Once planque has the account's browser for a taf's call, a sign-in view or a
hand-over, and before anything starts, it holds the session's whole bound at
KIFF: the lease's own length, at most 600 seconds, against the session's own
account, with that account's connector key. A hold KIFF refuses, or doesn't
answer, gives the account's browser back at once and starts nothing: the call
is refused `browser_credits`, sent false, with KIFF's `why` (`no_plan`,
`credits_used_up`, `limit_reached`, or `unavailable` when KIFF didn't answer),
and the sign-in view answers 402 with the same code and its words. It's never
said as a wait. When the session ends, each hold settles once, at the whole
seconds the session ran from its lease; one the worker never started settles
at nothing, and one whose settle fails is settled by KIFF to its bound. A held
send handed to the person keeps its session past the call's lease: that
window is a second hold, from where the call's ends, and with no hold for it
there's no hand-over. The owner's own Chrome holds nothing. Off (the default), nothing is held.

The hosted worker serves one browser session in a task's life. A plain read
(`browse_product_data`) runs no browser, so it leaves the task as it was: it's
served alone, never beside a session or after a browser's, and the worker says
as it closes that it takes the next start (`goes_on`). When a browser session
ends, its task ends and a fresh one starts, which takes about a minute, and then
waits out the longest spacing between pages on a site (60 seconds) before it
takes a session. So a call that comes right after another, as a taf's second
call in one message does, finds no task ready. Its start waits for one within
the call, up to 15 seconds, and never past what leaves room for the call
inside KIFF's forward timeout, counting any wait for the account's browser.
A start still not taken fails closed with nothing started or sent, as
`browser_busy` with `reason: "settling"` and `retry_after` in seconds, words
that say it's waiting for the browser, never that every session is in use.
That's said when the worker itself says it's settling (its 503 carries
`settling`, the seconds left), or when planque ended a hosted session within
the last two and a half minutes. A worker that can't be reached with no
recent end is still `browser_unavailable`: only a recent end tells the gap
from an outage.

Money goes only through `browse_pay`. A purchase paid with a card made for the
order has that card, and the name on it, entered by the pay itself; the page's
masked card fields are never the taf's, nor its person's, to fill. `browse_pay`
says so, and so does a checkout's answer (`card`) where the grant can pay at
that shop and its page asks for a card, since a connection keeps the tool words
it was made with. A sign-in, a code from the bank or the shop, and a card the
person keeps are the person's.

Its profile takes the amount from
planque's signed checkout block for the pay (`amount.from:
"checkout_block"`, `integer_minor` at the grant's currency's ISO 4217
exponent), not from a read or an argument: KIFF's gateway describes the pay
(below), and KIFF counts the block's `total_minor` and holds the call for the
owner. No tool is an amount lookup, so a browser pay meets no lookup check
when it connects. A "$" is the dollar the page says, beside the amount or of
its prices, and never US dollars for want of a word: with none said, the total
has no currency and isn't paid, and the taf is told that this is why. A page's
language never says it. A checkout in another currency, or a page that isn't a
checkout, gives no total, so there's nothing to describe. With the permit,
planque opens the checkout again and reads it again. It sends nothing when the
pay wasn't described on the checkout as last read (a new read replaces the
record, and its describes with it; `checkout_changed`), when
no total was read in the last 15 minutes (`total_unread`), when the lines,
total or currency changed (`checkout_changed`), when the page is in
another currency (`currency_other`), when the page's total, in minor units, isn't
exactly the amount KIFF's permit pins as approved (`checkout_total_minor`
and `checkout_currency`; a permit with neither approves no amount;
`checkout_changed`), or when `ref` isn't the control whose words place the
order (`ref_unknown`). The amount pins are no argument's, so an account that
enforces pins doesn't compare them with the call's arguments. Then it marks the checkout and
clicks once; a replay answers as the first call did. The mark is written
before the click, as a conditional write, and a success removes it, a purchase's
too once its pay reports that it ordered. From then on the same things are
bought once more by a new read and a new pay; one whose read didn't tell of it is
`already_bought`, whoever approved it. A click
whose outcome is not known (it errors, or never returns) leaves it for 24
hours, so a pay on the same lines, total and currency, from any operation or
at the same moment, is refused (`outcome_unknown`) and a new read of it gives
no total; a different cart is a new checkout. Each write keeps the page before and after
(its text) with the operation's record, and a screenshot after in the
evidence store when one is configured; both go with the grant.

A `browse_act` whose outcome is not known (a step failed after the steps
before it ran, or the owner's Chrome couldn't send the page after it) says
so in data, `outcome_unknown` with the `step`, `steps_run` and `site`, and
marks each of its steps up to that one that can send: any click, Enter, and
a fill the read marks as sending. In the same run, a later `browse_act` that
would run a marked step on the same page is refused before anything runs
(`outcome_unknown`): the taf reads the page, and asks the person if the read
doesn't show whether it ran. The mark is the step as the person reads it
(its kind, label and form) on the page's address without its query, never a
ref, which a new read renumbers; another run isn't refused, and with no run
the mark lapses after 24 hours. Other fills, selects and checks are never marked,
so a form can still be fixed. A mark that can't be read refuses the step.

A site's sign-in, when one is needed, is the owner's own, in a live view of
the grant's browser that planque serves (a later step); the storage state
after it is sealed like a token, opened only for the grant's own session,
and deleted on disconnect. planque never stores or logs a password: in the
live view, what the owner types goes to the browser through planque's
memory as an act, and is kept nowhere.

**The owner pays in their own view.** The owner's own sign-in view (the
phone's signed ask, never a taf's) may reach a page that takes a payment:
the owner taps through the shop's checkout with what the shop already holds
(a saved card, its own wallet, PayPal). Two rules hold there:

- **A card is never typed through planque.** Typed text is refused (409,
  nothing sent to the browser) on a page that takes a payment (a card or
  code field, a payment frame, or a control that places an order), and on
  any page, in any view, when it holds a card number (13 to 19 digits, one
  space, dot, dash, tab, slash or underscore allowed between any two,
  passing Luhn, also with other digits or letters next to it); a URL the person goes to is checked the same way, as
  written and as its query decodes, decoded again while it changes (a URL
  encoded twice). Taps, Enter, Backspace and scroll
  still go. The refused text is in no log line and no answer. In the
  owner's view, a page that can't be read takes no input at all (no tap,
  key or go: an unseen checkout is never tapped through), and Done on one
  keeps nothing. A shop that insists on a typed card is
  paid on the owner's own phone instead. A known limit: planque reads the
  page, not which field has focus, so text typed a few digits at a time on
  a page that doesn't read as taking a payment isn't caught; a page with a
  card field, a payment frame or a place-order control always is.
- **The shop's session never outlives the order.** The first page that
  takes a payment in the owner's view (seen on a frame, an input or Done)
  deletes the grant's sealed sign-ins and marks the view (a mark that can't
  be written ends the view at once, nothing kept; sign-ins that can't be
  deleted end it too, and the words say they're still there; the grant's
next session then deletes them before it opens, or doesn't start while they
can't be, so no run of the grant starts with them), and the view's Done seals nothing,
  so the grant's next session starts signed out and a saved card at the
  shop is never a buying power a later run starts with. A view that lapses
  or is replaced keeps nothing either; each session's browser profile
  (autofill, form data) ends with the session as always. The read-back is
  planque's log line `browser sign-ins forgotten after a payment page`
  (grant, site) and the grant's record.

While the owner's view is open, every call the taf makes on the grant is
refused (`signing_in`), a checkout's place-order included; after it, the
taf's net is as before (`payment_step`). A taf's hand-over is unchanged: it
ends on a page that takes a payment.

### The owner's Chrome with the full scope

Off by default (`PLANQUE_CHROME_FULL=on` offers it, to the accounts the
owner's Chrome is offered to). With it off, a full-scope grant's calls are
refused (`chrome_full_off`) and nothing runs.
It runs only on a Chrome whose running build (the version and manifest
hash it reports) is marked `full` on the builds list
(`deploy/chrome-builds.txt`, `PLANQUE_CHROME_BUILDS_FILE`). On any other build,
an older one that checks only the site list included, its calls are
refused (`chrome_build_no_full`) and nothing is sent; it runs once that
Chrome updates. A build is marked `full` only from Chrome 0.2.44, the first
released with the late-send fence (kiff/tafs 13a2aeb): 0.2.42 and 0.2.43
check the full scope's label but not the fence, so they're listed without
it, and `tools/chrome-builds-check.sh` refuses `full` on any line whose build
packs from a tafs commit before the fence.

Only the owner's signed approval sets the scope (`chrome_scope: "full"`).
The phone signs it under `tafs-chrome/sites/v2`, over `{chrome_id, grant,
scope, sites: [{site, acts}]}`, and the extension checks that signature
with the phone key it pinned. planque relays the signature and can't
widen it.

**Which pages open:**
- **Any public site** opens and is read, read as a grant's site list is
  (https, a name, never an address or a local name).
- **Never, named or not:** our own sites and the connection service's, and
  sign-in or console pages (`any-site.json`), refused `site_blocked`, the
  code the owner's Chrome answers for the sites it never opens.
- **Only where the Card names them:** a person's mail, files and messages,
  sensitive sites, and health and government sites
  (`internal/browser/named-only.json`). That file is the owner's rule of
  12 Dec: these open only where this Card names them. Its labels err
  towards naming: a site they catch opens once named.

**planque's own browser** opens only the sites its connection lists, and
never one of ours nor a sensitive one (`HostedClosed`), whoever listed it: it's
refused when it's asked for, and `site_blocked` at each use for a connection
from before. In the owner's Chrome a sensitive site opens on a yes of its own;
this browser has no such yes.

**What a step may send.** A step that sends something runs only on a site
the Card names for that kind of write. The kind is told from the page's
markup, as the extension's guard tells it, never from its words:
- **sign in:** a password field, a sealed fill, or a submit, fill, select
  or tick on a page with one;
- **upload:** a file field;
- **submit:** a click on a control, Enter, or any fill, select or tick.
  Enter is pressed, or a line break typed key by key into a field that
  isn't a textarea, where the page takes it as Enter. In a textarea, a line
  break is text.

A fill, a select and a tick are writes wherever they go. A page's own
script reads a field as it changes, with no submit, so "sends nothing"
can't be shown for them. What the taf types or picks may be what it read
elsewhere, and a control can save on change (a share setting's "Anyone with
the link" is a select). An arrow key is one too: on a list or group the
page's own script drives, ArrowDown or ArrowUp picks as a select does. Only
a link, a scroll, `back` and Escape send nothing.

A site named with `acts: []` is named to read only. A site named with no
`acts` is named for every kind. Anywhere else, the step is held as
`site_not_named`, with its host and kind. The owner adds the site with one
tap, which is a site change they sign on the phone. A link the model made
goes freely only to a named site.

**The purchase hold.** Under the Card's limits, a click or Enter (pressed,
or a line break typed into a one-line field) is held as money whenever its
page can pay, even on a named site
(`browser.HoldsMoney`). A page can pay, by its structure, when it:
- is a payment page;
- takes a payment: a checkout read, a payment provider's frame, a control
  that places an order, or a filled card field;
- shows a saved card, read by its masking marks and last four digits
  (`•••• 4242`);
- or shows an amount with its currency's mark: a symbol, an ISO code, or a
  unit after the figure.

A link is held too:
- on a page that can pay, every link, since any of them may be the page's
  own pay;
- on a page that only shows a price, a link that stays on the page (only
  its fragment differs, or it isn't an http(s) address).

A link to another page goes, and that page is read before anything on it
runs. No word for "pay", "price" or "total" is needed, so a page in any
language reads the same. Only `browse_pay`, or the owner's own hand-over,
pays.

### Evidence pictures

With `PLANQUE_EVIDENCE=on`, a hosted browser's write keeps a picture of the
page after it with the operation, sealed under the grant as a download is,
for 30 days, and deleted sooner with the grant or the account. No picture is
taken on a page that pays, or while a card, password or code field holds
anything: the page's read says whether a secret field is filled, never
what it holds. The owner's apps read a picture with
`GET /v1/accounts/{tenant}/grants/{id}/evidence/{ref}`, with the account's
key. The owner's Chrome takes none (its own masked pictures are the
extension's).

### Downloads into the grant's store

For the accounts `PLANQUE_BROWSER_DOWNLOADS=tenants:…` lists, a
`browse_act` call's session takes the files its pages give. The browser
saves them in the session's own profile, never opens them, and reaches them
only through the session's egress (the grant's sites). A file past 5 MB is
stopped as it arrives. Each file is typed by its bytes: a PDF with nothing
that runs or opens (no script, launch action, embedded file, form submit or
XFA), a PNG or JPEG that decodes, or CSV text. Anything else is refused. The
check is structural, not an antivirus engine. planque checks the type, the
cap and the digest again, then keeps the file sealed under the grant, in
parts, for 30 days, deleted sooner with the grant or the account. The
call's answer lists each file as data, `{file, name, type, size, sha256}`
or `{name, refused}`. The owner's apps read a file with
`GET /v1/accounts/{tenant}/grants/{id}/files/{file}`.

### The seller's Stripe profile

With `PLANQUE_STRIPE_PROFILE=on`, a hosted `browse_checkout` also reads the
merchant's UCP profile at `https://<the checkout page's host>/.well-known/ucp`
(public addresses only, no redirect, at most 64 KB), and answers the test-mode
`business_profile` its `com.stripe.payments` handler names as
`stripe_profile`, with `stripe_profile_from`, the host it was read on. KIFF
signs it into a token purchase's case (`merchant.stripe_profile`) only when
that host is the merchant's site. A profile in live mode, two that differ, or
anything else, give none. A pay whose checkout now names another profile is
refused.

### A pay described for KIFF's purchase case

Before KIFF decides a `browse_pay`, its gateway sends the pay with its own
header `KIFF-Checkout-Describe` (the pay's operation), under KIFF's permit
for `<op>:describe` (or `<op>:describe:<n>`, n from 2 to 9999, when KIFF describes a
held pay again after its block expired; past 9999 it describes no more), with the argument `checkout_describe` set to the same
operation inside the permit's arguments. A describe without that argument,
or with another operation, is refused. So is the argument without the header,
before anything runs. A planque that doesn't describe refuses the argument as
unknown, so a describe can never run as a pay. planque answers `browser_block {block, sig}` from the
checkout it read and kept at `browse_checkout`. The block is
`planque/checkout/v2`, with the account, the operation, the grant, the site,
the URL, `ref` (the control that pays), the lines, `total` (as the page
shows it, for people) and `currency`, `total_minor` and `scale` (the total
in minor units at the currency's ISO 4217 exponent: 12.00 EUR is 1200 at 2;
a total that doesn't count exactly gets no block), shipping, tax,
`tax_included` (a boolean, as the page's own words say it: `true` for "incl.
VAT" or "TTC", `false` for "excl. VAT", "HT" or "+ VAT"; left out when the
page says nothing, or both), merchant,
delivery address, `stripe_profile` and `stripe_profile_from`, `site_domain`
(the URL host's registrable domain, by the Public Suffix List), `read_at`,
`expires` (15 minutes after `read_at`) and `nonce` (16 random bytes,
base64url, 22 characters; KIFF takes it once, at release, for the pay's
operation). KIFF counts the amount from `total_minor` only. Each describe is
also kept on the read, under the pay's operation, and the pay runs only on a
read described for it. `testdata/checkout-v2.json` (in `internal/planque`)
is the shared test vector: a block, its signature and signed bytes under a
test key, and blocks each refused for one reason, validly signed.
It's signed with planque's describe key
under its own label, so it never passes for a sealed fill's block. The taf is
told nothing. A pay with no kept read, one read too long ago, or one whose
earlier pay ended unknown gets no block, and KIFF opens no case. Which way it pays (token or
card fill) is the case's, decided by KIFF; the pay itself is still checked
against the same record.

**A yes that comes late.** A first describe starts no browser: it's the kept
read, signed. With it planque keeps what the owner is asked about for 7 days,
the longest a question waits, as a salted digest and no words: the page, the
control that pays, the lines, the total and currency, shipping, tax, the shop,
the delivery address and the seller's Stripe profile. KIFF's later describe
(`<op>:describe:<n>`) comes with the owner's answer. If the read has run out by
then, planque opens the checkout again and reads it, clicking nothing. Where
all of that is the same it signs a new block, and the pay goes on under the yes
already given. Where any of it differs, or the taf's own newer read does, the
answer is `checkout_changed`: no block, nothing bought, and the taf asks again.
A checkout that can't be read then says so by its own code (`total_unread`,
`browser_busy`, `browser_unavailable`, `site_refused`), never as changed, and
one whose earlier pay ended unknown stays `outcome_unknown`.

So does a pay for the same things at the same shop as another one made since the
owner was asked, whose outcome isn't known: that one may have bought them. It
goes by the shop's domain, the items and how many, whatever address the shop gives
the cart and whatever they cost now; where either checkout lists nothing, by the shop
alone. Each pay leaves such a mark right before its click, as a salted digest and
no words, kept those 7 days and taken away only once it's known that nothing was ordered. No
read, no retry and no time lifts it for a question already asked. A new pay for
those things can be asked for a day after the other one, and it's the new yes that
counts.

A pay known to have ordered has an end, and its mark says so (`Bought`), with when that was
known. The checkout is read and paid as before: the read gives its total, and says in
`bought` that the same was bought there and since when that's known, for those 7 days.
So the same things can be bought once more, by a new read and a new pay, which KIFF decides
like any other. What it stops is a pay whose read didn't tell of that purchase, whether a Card
let it go or its person said yes: `already_bought`, and nothing is paid. Two questions asked
before either ordered can be one request asked twice, and neither told of the other.
What a pay is asked on is kept once, at its first describe: a second first describe of the same
pay is answered on the same checkout, or refused with `checkout_changed`.

Its person can say how that pay ended, and then nobody waits for the day. KIFF
signs their word into the permit of the next describe, `settled_pays`: a list, each
with a pay's operation (`op`) and `outcome`. Only `not_ordered` lifts what a pay held,
and only that pay's: another one whose outcome isn't known goes on holding, and
any other outcome, or a pay planque doesn't know, lifts nothing. A pay that may
still be at work isn't lifted yet, and holds the same things alone: for those the answer is `browser_busy` with `retry_after`,
five minutes from a direct pay and thirteen from a purchase's, the longest each
can run. A purchase's one-time card is ended first, and where it can't be, the
answer is `record_unavailable` and the hold stays, since it could still be charged; so it
is where the card's record isn't there to say.
Then the checkout is read and compared as for any late yes, and paid once.

### The live sign-in view

A site's sign-in is the owner's own. From the connection in the app, the
phone asks, signed, `POST /v1/accounts/{tenant}/grants/{id}/sign-in` with
an optional start `url` (on the grant's sites; the first site's root by
default). planque starts a session on the worker with the grant's kept
sign-ins and answers `{view, expires, words}`: a one-time URL under
`/browser/view/{token}`, good for ten minutes, which the app opens in a
web view and nothing more; the page's words are planque's, in the language
the app asked in when it opened the view (see "The pages' language" in the
README). The page shows
the browser as JPEG frames taken about once a second and sends the
owner's acts back: a tap at a point, text typed, Enter, Backspace or Tab,
a scroll, or going to a URL, which must be on the grant's sites. The
frames and the acts go to the worker as device events; nothing of the
page is read for an agent, and no frame is kept anywhere. A one-time
code works, since the owner types it. Tapping Done closes the session and
seals its cookies as the grant's sign-in, which every later session starts
with; the grant's record says a sign-in was made at the site, never what
was typed. A view not finished in ten minutes lapses and keeps nothing;
the worker ends its browser after two idle minutes. A sign-in that goes
through another host (a separate identity provider) needs that host on
the grant's sites too, or the browser's egress refuses it: Coach lists
it with the site when it asks for the grant. While a view is open,
the taf's calls on the grant are refused with `signing_in`. Asking for a
view again from the phone ends one still open (closed in the app before
Done, say) and keeps nothing from it. Disconnecting
ends an open view with the grant.

The page is served with `Cache-Control: no-store`, a content security
policy that allows nothing but its own frames and calls, and no referrer.
The token in the URL is the only credential, as a sign-in link's is: it
is random, hashed at rest, bound to one grant's one open view, and spent
by Done or the lapse.


**Paying in the owner's own view.** The owner's sign-in view may reach a
page that takes a payment, and the owner may tap through the shop's
checkout with what the shop already holds. Two things hold there, whatever
the owner does:
- **A card is never typed through planque.** Typed text is refused on a
  page that can pay, read by its structure as the purchase hold reads it (so
  a security code or an expiry never reaches a page that shows a saved
  card), and on any page when it holds a card number,
  whether typed whole or in pieces across fields (digits, groups and Luhn).
  A URL holding a card number, as written or decoded, is never sent. Taps,
  Enter, Backspace and scroll still go.
- **The shop's session never outlives the order.** The first page that
  takes a payment deletes the grant's sealed sign-ins, and Done seals
  nothing from that view. A view that lapses or is replaced keeps nothing.
  A sign-in that can't be deleted never starts a session.

A taf's hand-over is unchanged: it ends on such a page.

### Whether a site's saved sign-in still holds

`GET …/grants/{id}/health` says, for each site of a hosted-browser connection,
whether the sign-in its person saved there still holds. It works on any site
alike, with no list of sites, and it opens nothing: planque says what it saw by
itself (`internal/planque/health.go`).

- **`signed_in`**: the person signed in there and nothing since says that it
  ended. They did when they ended their own sign-in view, or a sign-in page
  handed to them, on a page of the site that asks for no password. `checked_at`
  is when. `expires_at` is when the last of the site's cookies ends, as the site
  set it; there's none where they're all session cookies.
- **`signed_out`**: each cookie the site left has passed its end, or a session
  ended with none of them left; or a page a taf opened for its job was answered
  with another one that asks for a password. `checked_at` is when.
- **`unknown`**: anything else, and never a guess. A password field on the very
  page a taf asked for says nothing, since many pages have one beside what they
  show everybody. A site that asks for an email first, with no password field on
  that page, isn't seen to have signed the person out. Nor is one whose sign-in
  stands on a host that isn't one of the connection's sites: it reads `signed_in`
  until its cookies say otherwise. A page of one of its sites that's answered by
  another one's sign-in says nothing of either.

`kept` says whether there's a sign-in at all: `false` where nobody signed in on
that site, so there's nothing to sign in to again and nothing is held for it. It's
left out for a sign-in saved before planque kept this, until the next one.

**A firing** asks with `POST`, and it's held on `signed_out` for a day at most
(`healthHold`). Some sites ask a signed-in person for the password again before
one page, which looks the same. So after a day one firing goes, the answer is
`unknown`, and what its pages do is the news. `signed_out` never becomes
`signed_in` by itself, whatever cookies the site gives later: only the person's
own step does that.

**None is held without a word to its person.** Before the first firing held for
an end, planque tells KIFF which site ended the sign-in, by the notice it sends
when a vendor signs a connection out (`site_signed_out`), and KIFF alerts the
people who see the taf: once for each end. Where KIFF doesn't take it, that
firing goes, and the next one tells it again.

`signed_in` only says something. It lifts no held call, skips no Card and stands
in for no answer of KIFF's. What's kept is times, for each connection and site,
beside the sealed sign-ins: never an address, a cookie's name or value, or
anything of a page. They go with the sign-ins when those are deleted, and with
the connection.

### "Your turn" in the hosted browser

With `PLANQUE_HOSTED_HAND=on`, a hosted browser grant also gets the
hand-over's two tools, `browse_hand` and `browse_hand_result`, as the
owner's Chrome has them. `browse_hand {url, words, read?, ref?}` opens the
page in the grant's browser (its sites only) and keeps that session open as
the grant's view; it answers `{state: "handed", hand, site}` at once. A page
that takes a payment (a card field, a payment frame, or a control that pays)
is never handed over (`payment_step`). While the step is the person's, the
taf's other calls on the grant are refused (`signing_in`, naming the hand).

The phone asks for the view, signed, with
`POST /v1/accounts/{tenant}/grants/{id}/hands/{hand}/view`: `{view, expires,
site, words}`, a one-time URL to the same live view as the sign-in view's,
until the hand-over lapses (ten minutes); a second ask makes the first URL
useless. The view's title is the site, from the page, and the taf's words
are shown under it in quotes. Before each of the person's inputs, on each
frame and at Done, planque reads the page the session shows: on a page that
takes a payment, or off the grant's sites, nothing more is sent, the view
ends, nothing is kept, and the taf reads `declined`. Done seals what the
site kept as the grant's sign-in, over the version the session opened
with, and the taf reads `done`; `POST …/hands/{hand}/decline` (the app's
Not now) ends it with nothing kept (`declined`). A view not finished in ten
minutes reads `expired`. `browse_hand_result {hand}` gives the answer once.
`GET /v1/accounts/{tenant}/hands`, with the account's key, lists the
hand-overs still waiting (grant, agent, hand, site, words, since, expires),
so the owner's apps can show "Your turn on <site>" and make the signed view
ask. Typed text is checked again as it lands, and a page still loading
isn't read, so nothing is sent to it until it settles.

### The worker

The worker (`cmd/browserworker`, `internal/browserworker`) is a headless
Chromium driven over its remote-debugging pipe with the standard library
alone: one browser process and one egress proxy per session, both gone when
the session closes, so nothing of a site persists but the cookies planque
seals. planque reaches it over its API with a shared key
(`PLANQUE_BROWSER_URL`, `PLANQUE_BROWSER_KEY`; the worker holds only the
key's SHA-256, `PLANQUE_WORKER_KEY_SHA256`), on a private address. An
installation with neither lists no browser and takes no browser grant.

**The worker says who it is (Web Bot Auth).** It's on with
`PLANQUE_AGENT_ORIGIN` (the agent's https origin, such as
`https://agent.example`) set on the worker and on planque, and the keys:
Ed25519 seeds in base64url, comma-separated, the signing key first, kept in one
secret as `{"keys": "<seeds>"}`.
- The worker gets them as `PLANQUE_AGENT_KEYS` through its task's secrets,
  never in its task definition.
- planque reads them at start by reference (`PLANQUE_AGENT_KEYS_SECRET`, the
  secret's ARN, with `GetSecretValue` on that one secret), so the key is in no
  function's environment. If it can't read them, it serves no directory and
  says so.

Then:

- **Each request a session lets through is signed** (HTTP Message
  Signatures, RFC 9421). The headers are `Signature-Agent:
  "<origin>"`, `Signature-Input: sig1=("@authority"
  "signature-agent");created;expires;keyid;alg="ed25519";nonce;tag="web-bot-auth"`
  and `Signature`, valid for a minute. `keyid` is the key's JWK thumbprint.
  - The worker signs, outside Chromium, in the same pause that lets the
    request go on (`Fetch.continueRequest`). The browser receives only the
    headers, never the key.
  - A request the session refuses is never signed. A dedicated or shared
    worker's request (which has no pause) goes unsigned, never signed
    falsely.
  - The worker's own fetches (a page host's asset, robots.txt) are signed
    the same way.
- **The User-Agent** is Chromium's own, with `KIFF-agent/1 (+<origin>)` after
  it. It's set at launch, which keeps the browser's client hints as they are.
- **robots.txt is obeyed** for every page a session opens (RFC 9309).
  - The rules come from the `KIFF-agent` group, else `*`, read once per host
    per session through the session's own proxy.
  - A disallowed page is refused before it's sent: the call answers that the
    site's robots.txt doesn't allow it.
  - No robots.txt (a 4xx) allows every page. One that can't be read (a 5xx,
    or no answer) refuses the host's pages for the session.
  - Pages on one host are spaced by its `Crawl-delay` (at most 10 s), and by
    at least a second.
  - A page whose spacing doesn't come round within its call's time is said as
    a pause to wait for ("open it again in a few seconds"), never as a
    robots.txt refusal.
  - A robots.txt that redirects to another host is signed anew for that host,
    never handed the first host's signature.
- **planque serves the key directory** at
  `/.well-known/http-message-signatures-directory` (on the agent's origin,
  pointed at planque): a JWKS of the public keys only, typed
  `application/http-message-signatures-directory+json`. Each key signs it
  over the request's own `@authority` (`tag="http-message-signatures-directory"`).
- **Before registering,** a Web Bot Auth test endpoint should answer 401:
  well-formed, but the key unknown or the message not verified. 400 means
  malformed.
- **To rotate:** list the new key second (it's published), then move it first
  (it signs), then drop the old one.

Nothing about the browser is disguised. No `navigator`, WebGL, canvas, screen,
time-zone or client-hint value is overridden, and a test scans the worker for
any override. The only `navigator` changes are the egress guards: the camera
and microphone removed, and service workers refused. The image carries real
fonts (Noto, its CJK set and colour emoji), so pages render as they do for a
person.

Neither setting set, nothing is signed and no directory is served. One
without the other stops planque or the worker from starting. Neither the
key nor a signature is logged.

A configured worker is offered to no account by itself. `PLANQUE_BROWSER_OFFER`
names which: `on` (every account), `test` (only those in
`PLANQUE_BROWSER_TENANTS`, `tenants:<id>[,<id>]`) or `off`; unset, none. An
account off the list sees no "Use websites" in the catalog, its ask for a
browser grant is refused (403 `browser_off`), and a browser grant it already
holds opens nothing: each call is refused before a browser starts
(`browser_off`), and so is the sign-in view. A malformed value stops planque
starting.

Paying is a setting of its own: the hosted browser pays (`browse_pay`) only
with `PLANQUE_BROWSER_PAY=on`, and only at the shops
`PLANQUE_BROWSER_PAY_SITES` lists (host names, each with its subdomains, never
a suffix many sites share, a parent of one (on.aws would take every function URL
under it: a test shop on a function URL lists its own full host), nor a hosted-shop platform such as myshopify.com;
under on.aws only a function's own full host, `<id>.lambda-url.<region>.on.aws`, by shape for every region, and
nothing under amazonaws.com, whose names are AWS services holding everyone's hosts;
nor a host shared by path, such as storage.googleapis.com, raw.githubusercontent.com,
github.com, docs.google.com, firebasestorage.googleapis.com, a host under
googleusercontent.com or blob.core.windows.net, or a payment provider's own
domain with its hosted checkouts (stripe.com, paypal.com, shopify.com and the
like), where anyone's bucket, repository or document is
`<host>/<owner>/…` and a pay site is matched by host alone, nor a parent of one.
That list holds the common path-shared hosts (web apps, archives, content by
hash, package CDNs, notes and shared drives too), not every one: a deny-list
can't, so whoever sets `PLANQUE_BROWSER_PAY_SITES` still checks that each entry
is a shop's own host. A
list holding a name like that, or a malformed one, pays nowhere at all, said
once in planque's log, and every other browsing goes on): test merchants, such as the fake shop. Any other
shop is refused before a browser starts (`pay_off`, nothing clicked), and so is
a checkout that lands on one after a redirect. Unset, it pays nowhere, so
paying on means paying in test until a real shop is listed on purpose. Unset, it opens, reads, fills and reads a
checkout, but `browse_pay` isn't offered, a grant that asks for it is
refused, and a call to it is refused before any browser starts (`pay_off`),
whatever the owner approved. A click that would pay is refused by
`browse_act` either way (`payment_step`), and downloads are denied.

The worker is deployed on its own (`deploy/browserworker/aws.sh`), so it can
run older code than planque. It reports the API it speaks at `GET /contract`
(keyed; `browser.Contract`, raised whenever planque may send something an
older worker would refuse), and planque says what it finds in three places:
one log line on every `browser_unavailable` (`browser unavailable`, with the
grant, the tool, the worker's own words and its contract, never a key), the
refusal's words ("it needs redeploying" when the worker is older), and
`/healthz`'s `browser`: `current`, `older` or `unreachable` (absent with no
worker), checked at most once a minute. planque's deploy reads that and fails
when the worker isn't current, so the worker is redeployed from that commit;
planque's own code stays live. The worker logs every request it refuses (a
key that doesn't match, a body it can't read, naming the field, a full
worker), and planque sends `downloads` only when it's on, and `page_hosts` only
to a worker of contract 3, so an older worker still serves every other call.

**Page hosts.** A site's pages often load their assets from another host: a
shop's image CDN, its consent provider. The hosted browser reaches a grant's
sites only, so such a page loaded empty (Otto's search, 29 Nov).
`internal/planque/page_hosts.txt` is the reviewed list, by site: exact hosts
taken from the worker's own refusals on that site's pages, a shop's asset CDN
and its consent provider only. The list refuses a public suffix, a shared host
or a parent of one, the site's own names, and every bot check or captcha host
(`botCheckHosts`: none is ever worked around); analytics and ads stay off by
review. A hosted grant's request carries its sites' entries (`page_hosts`), set
by planque when it's asked, never by the ask, so the phone signs them, and the
owner's words name each one after the tools ("Pages on these sites also load
files from: … Only files are fetched there: no page is opened there, no form
is sent, and nothing is uploaded to them."). A session gets those the owner
approved that the list still gives: a host taken off the list stops at once,
and a grant approved before its site had an entry gets none until it's
approved again. The owner's Chrome takes none; it loads pages as the owner
does. The browser never reaches a page host: its proxy passes the session's
sites only, so a WebSocket, an event stream, a worker's request or anything
else the browser sends to one is refused at CONNECT. An asset request the
browser pauses (`Fetch`) to a page host, a GET or HEAD of an image, script,
style, font, media, text track or the page's own read (fetch, XHR; never an
event stream), is fetched by the worker itself (`browserworker/assets.go`):
with no cookie, no body, no authorization and no referrer, only the headers a
CDN needs (`assetHeaders`), through a proxy of its own that reaches the page
hosts by public address only, capped at 8 MB and 15 seconds each, 8 at once
(64 waiting) and 64 MB per session, failing past any of them, following a
redirect only to a page host, and handed to the page (`Fetch.fulfillRequest`)
with any `Set-Cookie` dropped. A page, a frame, a form post, a beacon or
anything else to a page host is failed and logged (`page host refused`). So
only the worker's own GET or HEAD ever reaches a page host: never a page, a
navigation, an act, a pay or anything posted. planque sends `page_hosts` only
to a worker known to take them (contract 3); one whose contract can't be read
gets none.

```
GET    /contract                                       → {contract}
POST   /sessions                 {grant, state, sites, downloads?, page_hosts?} → {session}
POST   /sessions/{id}/open       {url}                 → {page}
POST   /sessions/{id}/step       {step}                → {page}
POST   /sessions/{id}/screenshot                       → {png}
DELETE /sessions/{id}                                  → {state}
```

The browser goes out only through the session's proxy, which resolves each
name itself, connects only to public addresses (`egress.Public`, every
answer of the name, by address so a rebind reaches nothing), only to the
grant's sites when it has a list, over https on 443, and never to a name
written as an address or a local name. A redirect is checked hop by hop, as
the browser follows it, so a listed site that redirects off its sites
reaches nothing; a page left at a plain-http address is the proxy's
refusal, and reads as refused, never as a page. WebRTC, whose UDP would go around
an HTTP proxy, is taken away from every document the session loads before
the page's own script runs: the page's target, and every child target the
browser attaches with its debugger paused (a cross-site frame is its own
process under site isolation, which the worker forces on; frames in
frames; workers), each armed and only then released; a frame that can't
be armed is closed and never runs. The browser's policy
flag confining WebRTC to the proxy is set too, but measured alone it still
let STUN checks out. So a page, in any frame, opens no peer connection and
probes no address. Downloads are denied. A session unused for two minutes is ended
by the worker. Deployed (`deploy/browserworker/aws.sh`), a network ACL on
the worker's subnets is the second line behind the proxy: inside the VPC it
lets through only planque's calls to the worker's port and their replies,
and out of it only TCP 443 to public addresses; private, link-local and
shared ranges are denied. Each task runs one browser session, so a page that broke
out of Chromium would hold no other account's session, and the image is
rebuilt each week for the browser's security updates.

The worker reports facts, in no language: each field's kind from its type
and autocomplete (`password`; `card` for a number or a security code;
`code` for a one-time code), its values masked at the source and again by
planque; each control, whether it submits a form, and `places_order` when
the page's semantics say so (a form with a card field, schema.org buy
actions, a payment provider's button), or, with `order_words` beside it, when
a word alone does (a form or button posting to an order, checkout or payment
path, a name such as `buy-now`); links; a payment provider's frame; and a
checkout's total, read as one amount next to a "total" word in one
currency, in the languages above. Two different candidates, or none, is no
total. The lines are the rows (table rows, list items) with an amount in
the total's currency that aren't a total, a subtotal, shipping, tax or a
discount, in those languages: the item's words, the quantity from "× 2",
"x 2" or "qty 2" (else 1), and the price. A page that shows them
otherwise gives a total with no lines, which the owner's approval shows as
such.
Whether the total includes the tax is read only from a short element naming
the tax or the total ("incl. VAT", "TTC", "inkl. MwSt." / "excl. VAT", "HT",
"zzgl. MwSt.", "+ VAT"), never from the figures.

The limit of reading from outside: a one-click button wired only through
script, with no words, no form and no telling attribute, on a page that
isn't a checkout, reads as an ordinary control, and `browse_act` clicks
it. An owner limits a grant to sites they know, and lists a site that can
take money with one click knowingly; the Card's limit on `browse_act`
calls bounds what such a click can do.

The tests run the real browser against the shop in HTML (`internal/fakes`,
served on loopback) when a Chromium is found (`PLANQUE_CHROME`, or the
usual names), and skip otherwise; the scripted worker in `internal/fakes`
fakes the same shop for planque's own tests. planque's end to end runs the
whole path through its guard and the real browser: the shop served over
TLS and reached as `https://shop.example` through the worker's proxy,
which the test maps there; look up an item, put it in the cart, read the
checkout, pay once with KIFF's permit, a replay that sends nothing, a
changed total that pays nothing, a card number that never reaches the
agent. The image is `deploy/browserworker/Dockerfile`: Chromium and the
binary, nothing else.

## An answer that's too long

An answer's text is at most 1 MB when it leaves planque, however its app is
joined (`whole_records.go`). A longer one in JSON stays JSON: it holds the first
records of its longest list, each whole, and all that the app says beside that
list, with `not_the_whole_answer`, which says how many came, how many are
missing and how to go on. The list stands under another name, `data (the first
394 of 600)`, so nothing that looks for the whole list takes a part of it for
all of it. planque reads at most 4 MB from a vendor's API: past that, how many
came isn't known, and it says so. Any other text ends at a whole line, and says
that it goes on. What an app's own server puts in `structuredContent` isn't
shortened.

## A call whose outcome comes later

A write can answer later, as one of the app's events: a call placed ends
minutes later, a transfer settles, a document renders. Its profile
operation says so:

```json
{"tool": "place_call", "kind": "write", "effect": "sends",
 "completes": {"event": "CALL_ENDED", "key": "id", "event_key": "call.id", "timeout_s": 900,
               "words": "The call runs on the vendor's side; its outcome comes back when it ends."}}
```

`event` is the app's event slug; `key` is a dotted path to the handle in the
call's answer (its structured content, else its text read as JSON);
`event_key` the path to the same handle in the event's payload; `timeout_s`
60 seconds to 3 days; `words` one line the owner reads for the wait. A read
never completes later.

Such a call is refused before sending while the taf has no active
subscription to that event on the connection (`not_listening`): nothing
would ever resume the run. Sent and answered, the relay's result is the
vendor's answer with a line added, and in its structured content
`{"pending": true, "sent": true, "wait_for": {"grant", "event", "key", "words"}, "timeout_s"}`;
an answer with no handle at its path is left as it was, saying so. A
replay answers the same. When the event comes, its delivery
(`planque.event.v1`) carries `key`: the value at `event_key` in the payload,
for an event one of the connection's operations completes on; absent
otherwise. The run that made the call is matched to it by `(tenant, grant,
event, key)` on tafs' side, without reading the vendor's payload.

## Registered OAuth clients

The OAuth transport supports a configured public client, `client_secret_post`,
or `client_secret_basic`. A registered credential is bound to its client id
and exact token or revocation endpoint. Its secret is excluded from JSON
serialization and is never part of a grant or approval export. Token and
revocation requests do not follow redirects.

References: [OAuth client authentication](https://www.rfc-editor.org/rfc/rfc6749#section-2.3),
[token revocation](https://www.rfc-editor.org/rfc/rfc7009).

### Configuring an application

`PLANQUE_APPS_FILE` names a JSON file mapping stable application ids to
credential-free definitions. Each definition includes `name`, `kind`
(`mcp_oauth_app` or `rest_oauth_app`), `server`, a documentation `source`,
`oauth` metadata, `token_endpoint_auth_method` and `permission_words`.
REST definitions also include an `operations` snapshot of reviewed
operations, using the same request builder as an OpenAPI snapshot.

MCP applications require PKCE and exact resource binding. REST definitions
may set `no_resource_parameter` for providers that use scopes without
resource indicators. Only a confidential client may set `no_pkce` when
its provider does not support PKCE. Authorization parameters are restricted
to `access_type`, `prompt`, `include_granted_scopes` and `audience`; they
cannot override the client, redirect or one-use state.

`PLANQUE_APP_SECRETS` is a JSON object mapping configured application ids
to Secrets Manager references. With `PLANQUE_APP_SECRET_PREFIX`
(`planque/apps/` as deployed), an application with no reference of its own
uses the secret named that prefix plus its id (`planque/apps/googlesheets`),
so a new application needs only its definition and its secret. The id must
still be an application id by its pattern, so no grant can name another
secret. The process's role needs `GetSecretValue` only for those references,
or under that prefix. As deployed, the definitions are `deploy/apps.json`,
reviewed like the catalog, with a security read of every scope, since a
scope's breadth is the definition's to keep narrow: no code can check it. Each secret contains `client_id` and
`client_secret`; reads use `AWSCURRENT`. No reference or secret value is
accepted in a grant request. Without this setting, the operator may provision
credentials through the Go `appcredentials.Sealed` interface, backed by the
configured KV and sealer. Credential provisioning has no HTTP endpoint.

An agent requests a configured application using its id:

```json
{"application":"support-desk","agent":"support","tools":[]}
```

The owner first approves the connection on their device, signs in at the
vendor, and confirms that sign-in on the approving device. Only then may
the grant expose tools. A REST application uses its reviewed operations;
the caller cannot replace its source or base URL. MCP applications list
the server's tools through the existing MCP transport.

The signed request pins a copy of the public definition, the client id,
and the REST operation digest. A later configuration change does not
reinterpret an existing grant. Rotating a secret for the same client id is
supported; a different client id requires a new connection. Exchanges,
refreshes and revocations all use the approved endpoints. Vendor calls
retain exact-call permit verification and the existing outcome handling.

### Picked files

An application can reach only the files the owner picks. Its definition sets
`picked`, and its sign-in asks for a scope that covers nothing else: Google's
`drive.file`, which reaches only the files a user picks in Google's picker or
creates through the app. `drive.file` is accepted only with `picked`, and
`picked` only with picked scopes alone, on a REST application whose every
operation names the file by the same required path parameter. As shipped,
Google Sheets is the only such application.

```json
"picked": {
  "argument": "spreadsheetId",
  "mime_types": ["application/vnd.google-apps.spreadsheet"],
  "max": 20,
  "title_read": "/v4/spreadsheets/{spreadsheetId}?fields=properties.title",
  "title_field": "properties.title"
}
```

1. **The pick.** After the vendor's sign-in, planque sends the owner to its
   picker page (`/oauth/pick`), never back to the app: nothing can be
   confirmed yet. The page's one-time key is in its fragment, so no log or
   referrer sees it. The page opens Google's picker, which offers the
   definition's file types only, and sends the ids picked
   (`POST /oauth/pick`).
2. **The check.** planque opens each id with the grant's own token, by
   `title_read`, and keeps the vendor's title, made one safe line. A file the
   token can't open isn't kept, and neither is the rest of that pick. At most
   `max` files; no id twice. The key is then spent, and the page gets the
   link back to the app with the confirm code.
3. **The confirm.** The approving device signs `{"confirm": …, "picked":
   [ids]}`, exactly the files picked, which become the grant's `picked`. The
   grant's view lists them by title (`picked`), and a pick waiting to be
   signed (`picking`).
4. **Every call** names one of them by `argument`, or planque sends nothing.
   This is checked before the request is built, whatever the scope would
   allow.
5. **A change** takes the owner's device twice. `POST
   /v1/accounts/{tenant}/grants/{id}/picking` answers a new picker link, and
   the files picked there wait. `POST …/picked` with `{"picked": [ids]}`
   signs exactly those, and they replace the grant's. Until then the old
   files stay.

The picker needs `PLANQUE_GOOGLE_PICKER_KEY` (a browser key restricted to the
Picker API and planque's origin) and `PLANQUE_GOOGLE_PROJECT_NUMBER` (the
project of the app's client). The page gets its own short token for the
picker from Google's sign-in script, so planque's token never reaches a
browser. Without them, such a sign-in is refused and its token revoked.

**The switch.** Picked files are off until `PLANQUE_PICKED_FILES` is `on`.
While off, a new grant for such an app is approved as the app was before
picked files (`picked.before`: its earlier scopes and consent words, no
pick), so its sign-in goes straight back to the app as before, and neither
the picker's settings nor an app with the pick are needed. Both forms are
whole apps that pass review when the definition is loaded. A grant keeps the
form it was approved with, whichever way the switch turns after: a picked
grant stays held to its picks, and an earlier one keeps its reach until the
owner connects anew. On, with no picker set, a sign-in is still refused,
never widened. planque's start line says `picked_files` and `picker_set`.

## Connection profiles and device approval

A grant request, or the request that chooses its tools, may include a
`profile` following KIFF's `kiff.profile.v1` contract. planque returns it as
`request.profile`; the existing grant digest covers it. The phone reads
KIFF's `kiff.words.v1` words using its own session, checks the profile and
words digests, and displays the ordered lines verbatim.

Where tools go with a profile and none was sent, or it can't be read, the
request is refused once (`field: "profile"`), and the refusal says both what's
wrong and what's wanted: each fault of what was sent, and the shape a profile
takes, with every field, what it holds, what planque knows of this connection
already (its `transport`, its `pin`, the app's name) and one operation for each
tool asked for. The shape is made from planque's own type
(`internal/profile/shape.go`), so it can't say another one than planque reads:
a field's `says` tag is what it holds, and its `when` tag which operations
carry it. A profile that is read, and doesn't fit the request's tools, is
refused with its reasons alone.

The signed `/approve` body includes both digests:

```json
{
  "digest": "<grant digest>",
  "kiff_profile": {
    "profile_sha256": "<canonical profile digest>",
    "words_sha256": "<canonical words digest>"
  }
}
```

The signed `/key` body carries the same object alongside `key_sha256`.
The key itself remains in its existing header. A missing or mismatched
profile digest is refused before sign-in or key storage. KIFF checks the
words digest independently when applying the profile.

planque derives read-only, amount, unit, scale and resource settings from
the profile when registering the tools. A decimal amount uses
`amount_format: "decimal_string"`; its argument or nested path must have
a string schema. It is forwarded as a string, without conversion to a
floating-point amount. KIFF measures it in minor units.

After registering the tools, planque sends the profile and the exact signed
request evidence to KIFF's gateway. The relay refuses calls until KIFF
confirms the matching profile and words digests. A failed application rolls
back the registered tools. A tool addition cannot remove the existing
profile or change its operations; the existing tools retain their profile
while the owner decides. Each operation record keeps its profile and
revision so a replay cannot adopt a later profile or send the write again.

Profiles can require arguments before any vendor call. A marker must name a
string field in the vendor schema; planque fills that field from the permit's
operation id and refuses a caller-supplied value there. An operation may say
where the owner looks at the vendor's own record of its resource
(`record_url`, an https address with the resource's id path-escaped into
`{resource}`; reviewed catalog only, as `no_effect` is) and which read of the
profile gives the resource's own name (`label_read`, for an operation with a
`resource`): KIFF shows both when it asks the owner "Did this happen?". A write
with a `resource` may name the kind of action it is (`claim`, such as
`dispute_answer` or `reminder`): KIFF then lets one agent at a time act on one
object for it, and refuses another agent's call of that kind on that object
while the first agent's is being decided, held or sent. A write may also name
where its amount lookup's read gives a related charge (`claim_related`,
`{kind: "refund", path}`): KIFF shows the agent the refunds already made on it,
and blocks nothing. Agent proposals
cannot claim reviewed catalog status or successful test calls. Profiles needing a nominal-currency lookup definition are refused until
that definition is supported. Version-header pins use the reviewed
configuration described below.

The synthetic profile/words vectors exercise both canonical digests. These
tests do not claim a live vendor check or a successful deployment.

## When an approved tool changes

The owner approves a tool as the vendor defines it then. If the vendor
changes it later, planque pauses the grant rather than send to a tool the
owner didn't approve:

- **Direct MCP connections:** before a call, planque reads the server's
  `tools/list` again, at most every 10 minutes per grant, and compares each
  granted tool's input schema with the one approved (its JCS SHA-256,
  `vendor_schema_sha256`). A tool gone, or with another schema, pauses the
  grant. If the list can't be read, nothing is paused and the call goes on
  to its usual handling (a sign-out, an unreachable server).
- **Managed connectors:** before each call, planque reads the provider's
  definition of the approved tool at its pinned version. One that reads
  and differs from the approved one pauses the grant. One that can't be
  read or checked (an unparseable answer, another tool or version) pauses
  nothing: the call isn't sent and says so, and the next call reads again.
  The provider's read-only tag is kept as the provider sent it
  (`tagged_read_only`), beside KIFF's class of the tool (`read_only`): the
  two often differ for a tool nobody changed, so the tag is compared with the
  tag alone, and only one that's gone is a change.
- **REST grants** send only from the approved operation snapshot, so a
  vendor change can't alter what is sent.

A paused grant sends nothing. Every call is refused before it reaches the
vendor, with the code `operation_changed`; the grant's `status_words` say
"Paused · <what changed> · connect again to approve it", and its events
record the pause. A pause is never lifted on the same grant, not by a new
sign-in nor by adding tools: the owner connects again, approving the
tools' current definitions on a new grant. The pause keeps which part of the
definition differed (`field`), and the log says it.

One pause does end by itself. Until the tag had a field of its own, a managed
tool was held to be changed wherever KIFF's class wasn't the provider's tag. A
pause from then names no part: at the next call the paused tool is read once
more, and where those two are all that differs, the connection goes on.

**When planque changes one of its own tools** (the browser's `browse_act`, say), nothing pauses, and an
existing grant keeps the schema it was approved with. KIFF's gateway registers each of a connection's
tools with the input schema planque listed when the connection was made, keeps it, and shows the taf that
copy; it doesn't read planque's list again. planque checks every call against its current rules. So a
change that adds a required argument reaches only grants connected after it. On an older grant the taf
never sees the argument, and its calls are refused at run time: when #476 made a step carry `label`, a
grant connected before it could only send steps that are refused as `label_mismatch`. That fails closed,
but the owner can be asked to approve a held call that could never run. Today the remedy is to connect
again, which registers the current schema. A refresh would take three things:
1. KIFF re-reading planque's `tools/list` for each connection after a planque deploy.
2. Comparing each tool's schema with the stored one.
3. Applying the change by what it does: one that only narrows a tool (a new required argument, a removed
   option) without asking, and one that widens what the tool can do only on the owner's approval, as a new
   grant would. KIFF already replaces a schema this way for its own control server's tools, when a batch
   asks it to; a grant's tools have no such path.

## Reviewed vendor catalog

`PLANQUE_CATALOG_FILE` names a credential-free JSON object of reviewed
entries, keyed by a versioned id such as `support-desk@1`. Entries contain
`vendor`, `title`, optional HTTPS `icon`, `tools`, and a `profile`. Its
`source` must be `catalog`, `catalog_entry` must match the entry id, and the
profile must name exactly those tools. Test-proven status is not accepted
from catalog configuration. A changed definition receives a new revision.

For a registered OAuth connection, set `application` to an id in
`PLANQUE_APPS_FILE`. Its endpoints, scopes and REST operations come from
that application's definition. An MCP entry without a registered application
sets `server`. An API-key entry sets `kind: "api_key"`, `api` (the same shape
as a grant request), and `description_sha256`: the SHA-256 of the reviewed
OpenAPI source bytes. A changed source is refused before a grant is created.
The full snapshot is still frozen and signed with the grant.

An entry's `titles` holds its `title` in other languages, by language tag
(`"de"`, `"pt-br"`), each starting with the vendor as the English one does.
`GET /v1/accounts/{tenant}/catalog` shows each title in the asker's language:
its `lang` parameter, else the first language its `Accept-Language` names; a
tag's own title, then its language's, else the English. planque's own
browser entry, "Use websites", is titled in the same languages. The titles
are words only: they never change what an entry offers or what a grant signs.

A key entry's address is one of three things:

- **Fixed:** `"base": "https://api.example.com/v1"`.
- **An account's address:** `"base": "https://{account}.example.com/api/v2"`,
  for a vendor that gives each customer a subdomain. The template is `https://`,
  then `{account}` once and alone as the host's first label, then the vendor's
  own domain written out (two labels or more), then an optional path. No
  other variable, no port, no user info; `{domain}.{tld}` and a variable after
  the domain are refused when the entry is loaded.
- **A closed list of regions:** `"bases": ["https://api.example.com",
  "https://api.eu.example.com"]` with no `base`, two to eight fixed addresses,
  each on the pinned path the profile reviewed.

A grant request for such an entry names the address it wants: `account` (the
owner's own name at the vendor, `"acme"` for `acme.example.com`) or `base` (one
of the regions, exactly as listed). Taken exactly as given and lowercased, an
account is one label of letters, digits and dashes, 63 characters at most, the
rule planque applies to an account's address on any key grant: no dot, `@`,
colon, slash, space or non-ASCII character. `acme.evil.com`,
`acme.zendesk.com.evil.com`, `acme@evil`, `acme:444`, an empty or 64-character
label and an IDN look-alike are refused with a 400. The catalog read lists the
template as `account` and the list as `regions`, so the asking agent knows
which to give.

**A login in the Basic username.** Some vendors take the customer's own login
beside the key: an API token is the password and the username is an email
address (Zendesk's `login/token`). An entry says so with `"auth": {"in":
"basic", "user": "{login}/token"}`, or `"user": "{login}"`: those two forms
only, and any other brace in a username is refused when the catalog loads. The
grant request then names `login`: one email address of letters, digits and
`. _ % + -` before the `@`, a domain of at least two labels, at most 254
characters. A space, colon, slash, comma, quote, bracket or non-ASCII character,
a second address, or a login on an entry that has no `{login}` is a 400. The
grant keeps the one username it was approved with, the owner reads it in the
approval as for any Basic username, the key stays the password and is never
shown, and the entry itself stays a template. The catalog read lists such an
entry with `"login": true`.

The address is fixed in the grant: the signed request holds the one address it
was approved with (`api.base`), the approval shows its host ("acme.example.com"),
and no tool has an argument that can change it. Changing it is a new
connection. An ad-hoc grant's `api.base` is still one address; a template or a
list there is refused.

Both catalog endpoints require a bearer KIFF key for the account:

- `GET /v1/accounts/{tenant}/catalog?q=...` searches vendor names and titles,
  without calling a vendor business action. Optional managed discovery contacts
  the configured connection provider. It returns `{entries, by_key: true}`
  and provider pagination when configured. Each
  entry has `entry`, `vendor`, `title`, optional `icon`, `how` (`oauth` or
  `key`), `state` (`available`, `connected` or `needs_reconnect`) and, for an
  active connection, `grant`. State comes only from that account's grants.
- `POST /v1/accounts/{tenant}/catalog/{entry}/grants` accepts only `{agent}`,
  identifying the taf's KIFF agent. It returns `{grant, needs_key}`, with the
  full grant view. The server supplies the reviewed tools and profile and
  allocates their final names before computing the approval digest. This
  request creates no sign-in link and grants no tools. The existing signed
  approval or key flow, including KIFF's profile and words digests, follows.

### Managed marks

Whether a vendor's apps may be connected through the connection platform is a
**managed mark**, kept in planque's table beside the catalog, never inside an
entry (a published entry can't change; a mark must be able to). A mark names
the vendor, the exact hosts its apps may use (a host, or `*.domain` for a
vendor that serves one per customer, as `vendorHosts` in the review checks
writes them) and the date of the published subprocessors-list update it
follows.

- **Only an enrolled operator's device sets one.** `POST /v1/marks/managed
  {name, hosts, follows, operator, nonce, signed_at, signature}`: the device
  signs the SHA-256 of `{name, hosts (sorted), follows}` with the catalog's
  signing message (`mark-managed`), planque computes it from what was sent, the
  signature holds for five minutes and counts once. No credential, session or
  generator can set a mark, and a row written into the table any other way, or
  changed after it was signed, isn't read as one.
- **No wildcard on a domain anyone can have a name under.** A mark may take
  `*.domain` only for a vendor's own per-customer domain (`*.zendesk.com`, or
  `*.acme.co.uk`, a vendor's own domain under a registry suffix), never for a
  registry suffix of two labels (`*.co.uk`) or for shared hosting
  (`*.github.io`, `*.herokuapp.com`) **or anything beneath it**
  (`*.s3.amazonaws.com`, `*.acme.github.io`): that would let any user of the
  platform answer for the vendor. `public_suffixes.json` lists them in two
  parts, `registry` and `hosting`, kept short on purpose (the owner's device
  shows the hosts it signs, too); a suffix is added there in a PR that names it.
- **The gate.** A managed connection needs the vendor's mark, or a test tenant,
  or, for a vendor with no mark at all, what `managed_apps.json` (the seed)
  allows: a place on it in its list mode, or not being one of its exceptions
  in its all mode (docs/managed-connectors.md). A **withdrawn** mark wins over
  the seed.
- **The catalog read** says `managed: true` for an entry only when its vendor
  has an active mark and **every endpoint the entry has** (its API addresses,
  each region, an account template read on the vendor's own domain, or its app's
  endpoints) is on the mark's hosts. An entry that calls itself by a managed
  vendor's name but points elsewhere, or that adds a host the mark doesn't list,
  is not managed until the owner signs the mark again with that host.
- **Rotating an operator.** A mark counts only while the operator whose device
  signed it is still in `PLANQUE_CATALOG_OPERATORS`. Removing an operator, or
  replacing their device, stops every mark they signed from counting (and
  every managed connection it allowed from starting) until an enrolled
  operator signs it again. Plan a rotation as: enrol the new device, have it
  sign each mark again, then remove the old one. Connections already made stay.
  **A row that exists but no longer counts reads off, never the seed:** an
  operator rotated out also drops the withdrawals they signed, and a seeded
  vendor must not become managed again for it. The same holds for a row altered
  after signing, and while the table can't be read and nothing was read before:
  the gate refuses managed connections (a test tenant is still let through).
- **Withdrawing** (`POST /v1/marks/managed/{vendor}/withdraw`, signed over the
  mark's digest as it is, `unmark-managed`) stops new managed connections within
  seconds (an instance keeps what it read for five). It revokes nothing: a
  connection already made stays, and what happens to it is the owner's decision.
- **History.** Every change is kept as one more line (`LOG#`), in order, with
  who signed it and when, and is only ever added to. `GET /v1/marks` lists the
  current marks, with no signature or nonce in it.
- A generator never sets a mark, and a regenerated entry never inherits one.

### The catalog kept as data

The reviewed catalog is also kept in planque's table, so an entry is added
without a deploy. These entries are the **verified** tier: a person vouched for
each one. Connecting never requires one. Each revision (`name@n`) moves
`draft` → `reviewed` → `published` → `retired`, and never changes once
published: a change is a new revision. A grant keeps the revision it was
approved with, so retiring one stops only new grants.

`PLANQUE_CATALOG_OPERATORS` lists who may work on it, as
`[{id, token_sha256, device_key}]`. Each operator has two identities that
never stand in for each other: an API credential (`Authorization: Bearer`,
kept only as its SHA-256) drafts, changes and reviews, and an enrolled device
(a P-256 key, base64 SPKI DER, catalog-only and apart from any account's
phone) publishes and retires. An agent drafting through the API has a
credential and no device, so it has no path to `published`.

- `POST /v1/catalog-entries` `{entry}` drafts a new revision, with its `id`,
  checked as a shipped entry is. A revision that exists is never replaced (409,
  naming the next one).
- `PUT /v1/catalog-entries/{id}` `{entry}` changes a draft or a reviewed
  revision, which is a draft again, changed by that operator.
- `POST /v1/catalog-entries/{id}/review` `{digest}` reviews the draft as read.
- `POST /v1/catalog-entries/{id}/publish` and `…/retire`
  `{operator, digest, nonce, signed_at, signature}`: the operator's device
  signs, over the SHA-256 of
  `planque.catalog.v1\n<planque base URL>\n<publish|retire>\n<id>\n<digest>\n<nonce>\n<signed_at>`,
  where `digest` is the JCS SHA-256 of the entry with its id. The signature
  holds for 5 minutes, and each nonce counts once. Who drafted or last changed
  a revision can't publish it. A revision is published only reviewed, and
  only when no write it holds can be made final by an argument it leaves
  unpinned: for a key entry, planque reads its pinned description, and walks
  each write's arguments, nested objects included, by their dotted paths (as
  `fixed_arguments` name them, up to four parts). An enum that holds an
  undoable value (`draft`, `pending`, …) and any other, a boolean named for a
  final step (`send`, `issue`, …, pinned `false`) or for the undoable state
  (`draft`, `is_draft`, pinned `true`) must be fixed to the undoable value, or
  the tool left out. OpenAPI 3.1's list types (`["string", "null"]`) are read.
  A write whose arguments can't be read isn't published: the check fails
  closed.
- `GET /v1/catalog-entries` lists every revision for an operator.
  `GET /v1/catalog-entries/{id}` reads one, with the digest a device signs,
  and needs no credential: an entry holds no secret. It also carries
  `described`, outside the digest: for a key entry, each tool as planque reads
  the pinned description (`method`, `path`, `read_only`, and the
  `final_arguments` with the value each would be pinned to), or `why` it
  can't be read. A device draws read or write from this, never from the
  entry's own labels. An MCP entry's tools are listed by its server once
  connected, so it says so.

planque serves a published revision only while its stored digest is the one
its publish signature covers, and that signature verifies, with the key of an
operator still enrolled, over that revision and digest. A row changed after
that, or marked published by anything but an enrolled device, isn't served,
and removing an operator stops serving what they published. A write's read or
write status at publish is what the pinned description says, never the
entry's own label, and a tool the description doesn't have is refused. The
row's signed `published` and `retired` blocks are the record: each is set
once and never edited. A log of them, by time, is kept beside it. A search
or a list offers only the newest revision of each name. The table is read at most once a
minute, alongside `PLANQUE_CATALOG_FILE`'s entries, which are served as
before until they're published here. A revision retired here isn't served,
whether or not it was shipped.

### Which app a grant is for

Every grant's view names its app's catalog `entry` when it's certain, so an
app lists each connection under its app by `entry` alone:

- **A grant asked from the catalog** names its entry in `request.catalog_entry`,
  as before. A managed app's is `connector:{provider}:{toolkit}`, the browser's
  `browser`, and a Telegram bot's `api:telegram`.
- **A vendor's own server on the reviewed server list** gets the app the list
  names: the managed app the owner already uses for that vendor, such as
  `https://mcp.stripe.com` → `connector:composio:stripe`. The list comes first,
  whatever the catalog holds for that server.
- **A grant asked by server, key or registered application** otherwise names the
  one reviewed entry for the same server reached the same way: an MCP sign-in, or
  a REST API by key or by application.
- Either way, a new grant has it in `request.catalog_entry`, so the owner signs it
  with the rest.
- **A grant made before requests named their app** gets its entry recorded
  beside the request, never in it: the request is what the owner signed, and
  stays byte for byte as signed, so its digest still matches the approval. The
  owner's grants list records it the first time it lists that grant, once.
- **When no entry matches, or more than one does,** there's no `entry`. It's
  never guessed. Two rows of the server list that match one server with
  different apps leave it without one too.

**The server list.** `PLANQUE_SERVER_APPS_FILE` names a JSON object from a
vendor's own HTTPS server to a catalog entry: `connector:{provider}:{toolkit}`
or a reviewed entry's versioned id, at most 500 rows.
- A row that's an origin (`https://mcp.stripe.com`) names every path on it,
  since a vendor's MCP host is its own. A row with a path names that path alone.
- Anything else in the file refuses the whole list at start.
- It's configuration, reviewed like the catalog: `deploy/server-apps.json`
  ships with the function, and `deploy/aws.sh` points the variable at it.

The catalog's `state` counts any connection to the app, one Coach started
included.

The catalog starts empty when neither a file nor a managed provider is configured.
Optional [managed connections](managed-connectors.md) add paginated upstream app
and tool discovery with their own credential custody and device-approved grants. Installing definitions
alone does not establish live vendor evidence; each supported entry needs
reviewed vendor documentation and a measured connection with test accounts.


### Version headers

A REST application's `version_header`, or an API-key catalog entry's
`version_header`, names the vendor's reviewed version header (for example
`Pay-Version`). A profile with `pin: {"kind":"header","value":"2030-01-01"}`
then binds that value to that header. A caller cannot choose the header name
in a grant request. The exact header and value are in
`request.api.version_header`, covered by the grant digest, and sent on each
REST operation alongside the stored credential. Later configuration changes
cannot change an existing grant's pin. Header names must identify a version;
control characters and collisions with the credential header are refused.

## The words, in the owner's language

A grant's words (`text`) and its status line (`status_words`) are written
in each language tafs ships: en, de, fr, es, it, pt, nl and pl
(`internal/words`, held to tafs' glossary: taf and Card stay names). A view
of a grant, wherever planque shows one, is in the language its app asks in
(`Accept-Language`, by q), and says which (`lang`). A language planque
doesn't speak reads in
English (`lang: "en"`). What the words don't say, under Details (`terms`), the
vendor's, the app's and the taf's own names, and a managed connection made
before titles stay as signed.

The words are made when somebody reads them, from the grant's own record:
the request, its tools' titles, the account's name, and which sentence they
are (`said`: asked, named, chosen or added). The record keeps none of the
languages, so it doesn't grow with them. The words a person signed are kept
in the approval, as they read them. A digest is taken only over the words the
record makes as it stands: when the account, a tool or a sentence of
planque's changed since it was read, it approves nothing, and the app reads
the grant again.

What the phone signs is the grant's `digest`:

- **v1, today, with no `digest_v`:** the SHA-256 of the request's canonical
  JSON (RFC 8785). It covers the request, not the words.
- **v2, `digest_v: 2`:** the SHA-256 of the canonical JSON of
  `{"lang": lang, "request": request, "text": text}`, where `request` is the
  very object the view sent. It covers the words the phone showed, and
  their language. An app that doesn't know `digest_v`, or reads v2 without
  `lang` or `text`, signs nothing.

`/approve` takes either digest. With v2, the approval keeps the words
signed and their language (`approval.lang`, `approval.text`): the receipt of
what the owner read. A digest over words planque didn't write, or over a
grant's words relabelled with another language, approves nothing (409).
Views carry v2 only with `PLANQUE_DIGEST=v2`, once both apps check it.

A digest is in the language of whoever read the grant, so a computer in
French and a phone in German have two, and both are the grant's. A phone
that's asked to approve what a computer read asks for it by the ask's own
digest: `GET /v1/accounts/{tenant}/grants?grant=<id>&digest=<digest>`, signed
like the list. It answers that one grant in the words the digest is of
(`lang`, `text`), found by working it out again over planque's own words,
with the rest of the row in the phone's language. The phone works it out
once more, says which language the words are in, shows them whole and signs
that digest. Any other digest, over the request alone included, or a grant
that takes no approval, is 404 `digest_not_this`, and nothing comes in its
place.

The shared vector, which both apps pin: the request
`{"agent":"books","asked_by":"setup-agent","created_at":"2026-11-11T16:00:00Z","grant":"g_02","server":"https://mcp.qonto.com/mcp","tenant":"t_01","tools":[{"read_only":true,"tool":"list_invoices"}],"v":"planque.grant.v1"}`,
`lang` `fr` and `text` `books pourra lire vos factures sur mcp.qonto.com`
give `f1ca3ab371ecf97a82d134204e4931ef39ea474b7cd6a3e233b36f97499fbb32`.
