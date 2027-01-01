# Stripe

Checked: 2026-11-14 · API: api.stripe.com · Sources: `docs/managed-connectors.md`, Stripe's API
reference and invoicing docs.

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

On a key, a tool is Stripe's operation by its name.

| Tool | What it does | Read or write | Returns |
|---|---|---|---|
| `stripe_api_details` | Describes one operation's fields | read | the fields |
| `stripe_api_read` (the account) | Reads the sign-in's account | read | its id, country, mode |
| `stripe_api_read` (`GetChargesCharge`, `GetCharges`) | Reads one payment, or lists them, at most 100 a page | read | id, amount, currency, day, who paid |

**What to keep:** a refund's id, to report it and never refund twice.

**Amounts are in cents** (the currency's smallest unit): €12.50 is `1250`.

## Taking a payment from a customer

Checked: 2026-12-23, against planque's reviewed payment call.

**One way is there, so it's told and never asked,** before any key: a taf
charges the card that a customer saved with the owner, of those who agreed
that it can be charged later. A link or a page they pay on isn't there yet,
however Stripe is connected. Only where the owner said that theirs pay so, say
that no taf can do it, and never set up the saved card in its place.

- **`PostPaymentIntents` is the only payment served:** `amount` is what KIFF
  counts (scale 2 for euros). Fix `currency`, and `confirm` and `off_session`
  to true: without `confirm`, nobody is charged. With them, fix
  `automatic_payment_methods.enabled` to true and
  `automatic_payment_methods.allow_redirects` to `never`, or Stripe refuses it. No `unit_lookup`.
- **It needs the reads that find the customer and their saved card**
  (`customer`, `payment_method`), asked for with it. Between two cards,
  it asks.
- **Only `succeeded` is paid;** keep its id. `processing`: read it again later,
  never make another. `authentication_required`: the bank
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

## Cancelled subscriptions

Checked: 2027-01-01, on sign-ins.

- **One runs until its period ends,** and until then can be kept (`cancel_at_period_end` false).
  `status` `canceled` lists only the ended.
- **Each cancel is an event:** `GetEvents`, `customer.subscription.updated`, `canceled_at` newly set;
  `customer.subscription.deleted` once ended.

## Invoices: sending one, chasing overdue ones

On a sign-in, each tool below, all in one request, its `fixed_arguments` pinning
`stripe_api_operation_id`; on a key, the operation itself.

| Tool | What it does | Read or write | Returns |
|---|---|---|---|
| `stripe_api_read` (`GetInvoices`) | Lists invoices, newest first, `status` pinned to `open`: overdue is one past its due date (and `collection_method` to `send_invoice`); 100 a page | read | invoice ids, due dates, amounts left to pay, the last id to page from |
| `stripe_api_read` (`GetInvoicesInvoice`) | Reads one invoice | read | its status, due date, amount left, customer, collection method |
| `stripe_api_write` (`PostInvoicesInvoiceFinalize`) | Makes a draft a bill, for good | write | the invoice, now `open` |
| `PostInvoicesInvoiceSend`, on a key alone | Emails it to its customer now | write, reaches the customer | the invoice |

**Read it again before sending:** Stripe sends paid ones.

**The draft made from what they say,** each a tool, all on the first card: `GetCustomers` by `email`
and `PostCustomers`; `PostInvoices` (`customer`, `days_until_due`, `collection_method` fixed to
`send_invoice`, `auto_advance` to false); `PostInvoiceitems` (`customer`, `invoice`, `amount`, `description`, `currency` fixed),
its `unit_lookup` `GetInvoicesInvoice` by `invoice`, at `currency`.

A currency they didn't say is asked.

**The line with its sum, finalizing and sending ask,** on a key and on a sign-in alike.

**Fix `auto_advance` to false** on finalizing too, or Stripe goes on by itself.

**Finalizing is for good:** say before the yes that after it, an invoice can only be voided.

**A sign-in can't send an invoice.** Where they want it sent, say so in your first question: a key that may write
invoices, or "I send it from Stripe".

**What to keep:** each invoice's id and reminders sent.

## Access and plans

- **Test mode first,** with a new key.
- **A refund is final,** and Stripe keeps its fee.

## When it fails

Errors arrive as "… returned an error: …".

| What the taf gets | Why | Tell the owner |
|---|---|---|
| Refused: several accounts, or none | The sign-in reaches more than one Stripe account | "Your Stripe sign-in reaches several accounts. Sign in again and pick one." |
| Refused: another currency | The Card counts in the currency its owner signed | "That payment is in another currency than this taf's limit, so nothing was refunded." |
| Refused: more than was paid, or already refunded | Stripe checks what's left to refund | "That's more than what's left to refund, so nothing new was refunded." |
| Not found | A wrong id, or one in the other mode | "I can't find that in this Stripe account. Is it a test one?" |
| Too many calls (429) | Over Stripe's rate | "Stripe asked us to slow down." |
| The invoice is no longer open | It was paid, voided or written off since the list | "That invoice is paid or closed, so nothing went out." |
| Charged automatically | Its collection method isn't `send_invoice`: don't send | "Stripe charges that customer's card by itself, so I sent nothing." |
| Sent, but no email | A test invoice | "It's a test invoice, so Stripe emailed nobody." |

A refused refund is never tried again with a different amount.
