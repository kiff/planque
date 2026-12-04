// Package payjob is what planque and planque-pay share of one payment: the
// assignment the task fetches, the lease it pays against, and the result it
// reports. planque-pay links this, never planque's server.
package payjob

import (
	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/cardfill"
)

// Lease is what KIFF's Lease returned for the case version, carried verbatim:
// the amount (minor units), the currency, the merchant's host and the digest
// of the approved checkout.
type Lease struct {
	Tenant   string `json:"tenant"`
	Case     string `json:"case"`
	Version  int    `json:"version"`
	Holder   string `json:"holder"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Host     string `json:"host"`
	Digest   string `json:"digest"`
}

// Assignment is one payment as the task fetches it: the lease, the checkout
// to open and the one approved, the signed delivery address, and the case's
// issued card's id (never its number: the task reads that from Stripe).
type Assignment struct {
	ID       string           `json:"id"`
	Lease    Lease            `json:"lease"`
	Checkout string           `json:"checkout"`
	Approved browser.Checkout `json:"approved"`
	Delivery cardfill.Address `json:"delivery"`
	CardID   string           `json:"card_id"`
	// CardAccount is the connected account the card is on (Stripe-Account),
	// empty for the platform's: where the task reads it.
	CardAccount string `json:"card_account,omitempty"`
}

// PayResult is what the task reports: its outcome, the last four digits of
// the card it paid with, the order reference the page gave, and why when it
// didn't order. A claim only: the case's state comes from Stripe's events.
type PayResult struct {
	Outcome  string `json:"outcome"` // ordered, not_ordered, issuer_check, unknown
	Last4    string `json:"last4,omitempty"`
	OrderRef string `json:"order_ref,omitempty"`
	Ended    string `json:"ended,omitempty"`
}

// Ended is every word a not_ordered result's Ended may be: the step the
// payment ended at before anything was clicked (the browser worker's
// NotOrdered classes) and the task's own two, before the worker runs.
// planque keeps and answers only these: any other value is dropped, never
// passed on, so KIFF and the taf read a step's name and never a page's or
// an error's words. KIFF's contract/testdata/pay-ended.json is the list; a
// test holds this one to it, name for name, from a copy in testdata.
var Ended = map[string]bool{
	// The task's own, before the worker runs.
	"card_unread": true, "card_not_this_case": true,
	// The worker's steps (browserworker's stepSentences).
	"busy": true, "case_not_fillable": true, "no_pay_guard": true, "not_approved": true, "egress": true, "off_site": true,
	"chrome_missing": true, "profile_dir": true, "profile_sweep": true, "proxy": true, "core_dumps": true,
	"chrome_start": true, "attach": true, "open": true, "redirected": true, "checkout_differs": true, "address": true,
	"pay_control": true, "payment_frame": true, "fill": true, "read_again": true, "checkout_changed": true,
	"address_after_fill": true, "pay_control_changed": true, "arm": true,
}
