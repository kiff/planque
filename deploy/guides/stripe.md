# Stripe

Checked: 2026-11-14 · API: api.stripe.com · Sources: planque's direct Stripe connection and its
reviewed refund entry (`docs/managed-connectors.md`), Stripe's API
reference and operation ids, invoicing docs and published server tools.

## How it connects

- **The Stripe the account already has comes first,** and a job there is on its
  money, test or real, by the connection's mode; not known is real. planque pins
  the mode and the account: leave both out. Before a card that moves money, say
  which it is.
- The owner's own key does payments, refunds and what's looked up for them. A
  sign-in looks things up, and refunds test money.
- **A payment, or a refund on a sign-in in live mode, needs a key:** over a
  sign-in, Stripe has a person approve each, and a taf can't finish it. Say so
  before you ask for a key.
- **To look things up or chase invoices, with no Stripe yet:** a sign-in on
  Stripe's own page. The owner picks one account there, in test or live mode.
  It lasts 14 days; then they sign in again. A key stays.
- **No new managed Stripe connection.**

## Tools a job usually needs

On Stripe's own server; on a key, a tool is Stripe's operation by its name.

| Tool | What it does | Read or write | Returns |
|---|---|---|---|
| `stripe_api_details` | Describes one Stripe operation's fields, before a call | read | the fields |
| `stripe_api_read` (the account) | Reads the account the sign-in is in | read | the account id, its country, its mode |
| `stripe_api_read` (`GetChargesCharge`, `GetCharges`) | Reads one payment, or lists them, at most 100 a page | read | id, amount, currency, day, who paid |

**What to keep:** a refund's id, to report it and never refund twice.

**Amounts are in cents** (the currency's smallest unit): €12.50 is `1250`.

## Taking a payment from a customer

Checked: 2026-12-23, against planque's reviewed payment call.

**Ask how their customers pay, unless they said, before asking for any key:**

| How the customer pays | Can a taf do it? |
|---|---|
| A card they saved with the owner, agreeing it can be charged later | Yes, once the owner confirms they agreed |
| A link or a page they pay on | No, not yet, however Stripe is connected |

Leave the link out of the answers to pick from, and say it can't be done yet. Never set up the saved card instead unless the customer agrees.

- **`PostPaymentIntents` is the only payment served:** `amount` is what KIFF
  counts (scale 2 for euros). Fix `currency`, and `confirm` and `off_session`
  to true: without `confirm`, nobody is charged. With them, fix
  `automatic_payment_methods.enabled` to true and
  `automatic_payment_methods.allow_redirects` to `never`, or Stripe refuses the
  payment for want of a return address. No `unit_lookup`.
- **It needs the reads that find the customer and their saved card**
  (`customer`, `payment_method`), asked for with it. Between two cards,
  it asks.
- **Only `succeeded` is paid;** keep its id. `processing` isn't yet: read that
  payment again later, never make another. `authentication_required`: the bank
  wants the customer there, so nothing was paid. Say so, and don't try again.

## Refunding a payment

Checked: 2026-12-25.

- **`PostRefunds`:** the taf gives `charge` (its `resource_argument`) and
  `amount`, which KIFF counts (scale 2 for euros).
- **Its currency is the charge's:** ask for `GetChargesCharge` with it, and name
  that read in `unit_lookup`, at `currency`. `amount_refunded` is what was
  refunded before.
- **A person names a payment by its day, amount or customer.** Ask for `GetCharges`
  too, with `created`, `limit` and `starting_after` for the taf to set. It finds the
  payment and refunds it by that id. If several fit, it asks which, never for
  an id.
- **On a sign-in,** the same three, by `stripe_api_write` and `stripe_api_read` with
  `stripe_api_operation_id` fixed to each; what the taf gives goes under
  `parameters`, a charge read by `id`.

## Invoices: sending one, chasing overdue ones

On Stripe's own server, with Coach's profile: each tool below, all in one
request, its `fixed_arguments` pinning `stripe_api_operation_id`.

| Tool | What it does | Read or write | Returns |
|---|---|---|---|
| `stripe_api_read` (`GetInvoices`) | Lists invoices, newest first, `status` pinned to `open`: overdue is one past its due date (and `collection_method` to `send_invoice`); at most 100 a page | read | invoice ids, due dates, amounts left to pay, the last id to page from |
| `stripe_api_read` (`GetInvoicesInvoice`) | Reads one invoice | read | its status, due date, amount left, customer, collection method |
| `stripe_api_write` (`PostInvoicesInvoiceFinalize`) | Makes a draft a bill the customer owes, for good | write | the invoice, now `open` |
| `stripe_api_write` (`PostInvoicesInvoiceSend`) | Emails the invoice to its customer now, outside Stripe's own schedule | write, reaches the customer | the invoice |

**Read the invoice again just before sending:** Stripe sends a paid one too.

**"Send the invoice when the job is done":** the draft, finalized, then sent: two tools, each a line on the
Card. On the first, fix `parameters.auto_advance` to false (`auto_advance` on a key): Stripe could charge saved cards.

**The draft made from what they say, on a key,** each a tool of its own:

1. `GetCustomers`, by `email`; `PostCustomers` (`name`, `email`) only where there's none.
2. `PostInvoices`: `customer`, `days_until_due`; fix `collection_method` to `send_invoice` and `auto_advance` to
   false. Give the taf no other field.
3. `PostInvoiceitems`: `customer`, `invoice` (the draft's id), `amount` in `amount_argument`, `description`;
   fix `currency`.

**What to keep:** each invoice's id and its reminders sent. Each send waits for the owner's yes.

## Don't offer

- Creating products, prices, payment links or subscriptions,
  cancelling subscriptions, closing disputes, or payouts: none is reviewed.
- Voiding, deleting or writing off an invoice, unless the owner asks for it.

## Access and plans

- **Test mode first,** with a new key.
- **A refund is final,** and Stripe keeps its fee.

## When it fails

Errors arrive as "… returned an error: …".

| What the taf gets | Why | Tell the owner |
|---|---|---|
| Refused: several accounts, or none | The sign-in reaches more than one Stripe account | "Your Stripe sign-in reaches several accounts. Sign in again and pick one." |
| Refused: another currency | The Card caps refunds in euros | "That payment isn't in euros. Refund it in Stripe directly." |
| Refused: more than was paid, or already refunded | Stripe checks what's left to refund | "That's more than what's left to refund, so nothing new was refunded." |
| Not found | A wrong id, or one in the other mode | "I can't find that in this Stripe account. Is it a test one?" |
| Too many calls (429) | Over Stripe's rate | "Stripe asked us to slow down. The taf tries again." |
| The invoice is no longer open | It was paid, voided or written off since the list | "That invoice is paid or closed, so nothing went out." |
| Charged automatically | Its collection method isn't `send_invoice`: don't send | "Stripe charges that customer's card by itself, so I sent nothing." |
| Sent, but no email arrived | A test-mode invoice | "It's a test invoice, so Stripe emailed nobody." |
| The send is refused | Stripe's server doesn't offer it | "Stripe doesn't let this taf send invoices. It can list overdue ones for you." |

A refused refund is never tried again with a different amount.
