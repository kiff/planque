# Stripe

Checked: 2026-11-14 · API: api.stripe.com · Sources: planque's direct Stripe connection and its
reviewed refund entry (`docs/managed-connectors.md`), Stripe's API
reference and operation ids, invoicing docs and published server tools.

## How it connects

- **The Stripe the account already has comes first,** for whatever it can do. The
  owner's own key does payments, refunds and what's looked up for them. A sign-in
  looks things up, and refunds in test mode.
- **Only a sign-in there, and it can't do the job** (a payment, or a refund of
  real money)? Say so before you ask for a key, and that a key can.
- Before a card that moves money, say whether it's test or real, by the
  connection's mode; not known is real.
- **To look things up or chase invoices, with no Stripe yet:** a sign-in on
  Stripe's own page. The owner picks one account there, in test or live mode;
  with several, or none, planque refuses the tools.
- **No new managed Stripe connection.**

## Tools a job usually needs

On Stripe's own server; on a key, a tool is Stripe's operation by its name.

| Tool | What it does | Read or write | Returns |
|---|---|---|---|
| `stripe_api_details` | Describes one Stripe operation's fields, before a call | read | the fields |
| `stripe_api_read` (the account) | Reads the account the sign-in is in | read | the account id, its country, its mode |
| `stripe_api_read` (a charge) | Reads one payment | read | the charge id, amount, currency |

**What to keep:** a refund's id, to report it and never refund twice; the
charge id the owner named. Look a payment up by its id, never by searching
for an amount.

**Amounts are in cents** (the currency's smallest unit): €12.50 is `1250`.
KIFF's Card caps refunds in euros; a refund in another currency is refused.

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

Checked: 2026-12-24.

- **On a sign-in, in test mode:** one tool on it (`reuse`), `stripe_api_write`, with
  `stripe_api_operation_id` fixed to `PostRefunds` and `livemode` to false.
  planque adds its reads and measures.
- **On a key, `PostRefunds`:** the taf gives `charge` (its `resource_argument`) and
  `amount`, which KIFF counts (scale 2 for euros).
- **Its currency is the charge's:** ask for `GetChargesCharge` with it, and name
  that read in `unit_lookup`, at `currency`. `amount_refunded` there is what was
  refunded before.

## Invoices: chasing overdue ones

On Stripe's own server, with Coach's profile. Connect `stripe_api_details`
first (a setup read), then each tool below, its `fixed_arguments` pinning
`stripe_api_operation_id`, account and `livemode`; the send once that read is
approved.

| Tool | What it does | Read or write | Returns |
|---|---|---|---|
| `stripe_api_read` (`GetInvoices`) | Lists invoices, newest first, `status` pinned to `open` (and `collection_method` to `send_invoice`); at most 100 a page | read | invoice ids, due dates, amounts left to pay, the last id to page from |
| `stripe_api_read` (`GetInvoicesInvoice`) | Reads one invoice | read | its status, due date, amount left, customer, collection method |
| `stripe_api_write` (`PostInvoicesInvoiceSend`) | Emails the invoice to its customer now, outside Stripe's own schedule | write, reaches the customer | the invoice |

**Overdue** means `open` with a due date in the past.

**Read the invoice again just before sending:** Stripe sends a paid one too.
Send only while it's still `open`.
A draft gets finalized first, which locks its amount and customer: never
send a draft.

**What to keep:** each invoice's id and its reminders sent. Offer sending only when the owner asked for reminders, and say
each waits for their yes.

## Don't offer

- Creating customers, products, prices, payment links or subscriptions: none
  is reviewed.
- Cancelling subscriptions, closing disputes, or payouts: the same.
- Charging, settling, voiding, writing off, deleting or finalizing an
  invoice, or voiding a credit note: planque refuses each.

## Access and plans

- A refund doesn't return Stripe's fee.
- **Test mode first,** with a new key. One that's connected has its mode: don't
  ask which.
- **A refund can't be undone by a taf:** treat every one as final.

## When it fails

Errors arrive as "… returned an error: …".

| What the taf gets | Why | Tell the owner |
|---|---|---|
| Refused: several accounts, or none | The sign-in reaches more than one Stripe account | "Your Stripe sign-in reaches several accounts. Sign in again and pick the one this taf should use." |
| Refused: another currency | The Card caps refunds in euros | "That payment isn't in euros, so this taf can't refund it. Refund it in Stripe directly." |
| Refused: more than was paid, or already refunded | Stripe checks what's left to refund | "That payment was already refunded, or the amount is more than what's left. Nothing new was refunded." |
| Not found | A wrong id, or one in the other mode | "I can't find that payment (or invoice) in this Stripe account. Is it a test one?" |
| Too many calls (429) | Over Stripe's rate | "Stripe asked us to slow down. The taf tries again soon." |
| The invoice is no longer open | It was paid, voided or written off since the list | "That invoice is already paid or closed, so no reminder went out." |
| Charged automatically | Its collection method isn't `send_invoice`: don't send | "Stripe charges that customer's card automatically, so I didn't send a reminder for it." |
| Sent, but no email arrived | A test-mode invoice | "That's a test invoice, so Stripe didn't email anyone." |
| The send is refused | Stripe's server doesn't offer it | "Stripe doesn't let this taf send invoices. It can list overdue ones for you." |

A refused refund is never tried again with a different amount.
