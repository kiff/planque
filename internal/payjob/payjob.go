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
