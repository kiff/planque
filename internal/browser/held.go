package browser

import (
	"context"
	"errors"
	"time"
)

// A held send, handed to the person (HoldContract). A step's first send to
// one of the session's sites that the send fence holds is kept paused in the
// browser, not failed, when its session holds sends (Start.HoldSends): the
// step answers held_send with the hold's id and digest at once, and the
// request goes on only if the person says Send it, exactly as it was held,
// once, and within HoldWindow from the hold. A body the worker can't read in
// full, or one tied to a password on the page, is failed as before, and the
// step says why (HeldSendError.Unshown): it's never handed over.

// HoldContract is the worker contract that keeps a held send paused
// (Start.HoldSends), serves it at /sessions/{id}/held, and takes a session's
// keep at /sessions/{id}/keep. planque asks for a hold only of a worker that
// reports it.
const HoldContract = 8

// HoldWindow is how long a held send stays paused, from its hold: never
// extended by its view.
const HoldWindow = 10 * time.Minute

// Why a held send wasn't handed over (HeldSendError.Unshown).
const (
	// UnshownUnreadable: its body isn't one the worker reads in full
	// (form-urlencoded or JSON, at most HeldMaxBody bytes, HeldMaxFields
	// fields and HeldMaxValue characters a value), or the page couldn't be
	// checked for a password.
	UnshownUnreadable = "unreadable"
	// UnshownPassword: it's tied to a field the page marks as a password: by
	// a key, by a value, or because such a field holds a value.
	UnshownPassword = "password"
)

// The limits of a body the worker reads.
const (
	HeldMaxBody   = 64 << 10
	HeldMaxFields = 50
	HeldMaxValue  = 200
)

// HeldField is one field of a held send, as the view shows it: its name and
// value, as data, or a secret's length and last 4 characters (its length
// only, when it has 8 or fewer). A masked value never leaves the worker
// whole.
type HeldField struct {
	Name   string `json:"name"`
	Value  string `json:"value,omitempty"`
	Masked bool   `json:"masked,omitempty"`
	Length int    `json:"length,omitempty"`
	Last4  string `json:"last4,omitempty"`
}

// HeldView is what would be sent: the held request as the worker read it
// from the paused request itself, never from the page.
type HeldView struct {
	Hold   string `json:"hold"`
	Digest string `json:"digest"`
	Method string `json:"method"`
	Origin string `json:"origin"`
	Path   string `json:"path"`
	// Fields are the body's, JSON's as dotted paths; Query, the address's.
	Fields []HeldField `json:"fields"`
	Query  []HeldField `json:"query,omitempty"`
	// Held is when it was held.
	Held time.Time `json:"held"`
}

// The answers to a release that sent nothing.
var (
	// ErrHeldGone: there's no held send to release: it was released or
	// failed already, it lapsed, or the page stopped waiting for it.
	ErrHeldGone = errors.New("held_gone")
	// ErrHeldMismatch: the digest isn't the hold's: the request was failed.
	ErrHeldMismatch = errors.New("held_mismatch")
	// ErrHeldLapsed: the hold's window ended: the request was failed.
	ErrHeldLapsed = errors.New("held_lapsed")
	// ErrHeldNavigation answers a read of a page whose own navigation (a
	// form's post) is held: the page is mid-navigation, and the browser
	// reads none of it until the navigation goes on or is failed.
	ErrHeldNavigation = errors.New("held_navigation")
)

// HeldError is a held-send answer by its code (ErrHeldGone and the rest), or
// nil for any other.
func HeldError(code string) error {
	for _, e := range []error{ErrHeldGone, ErrHeldMismatch, ErrHeldLapsed, ErrHeldNavigation} {
		if code == e.Error() {
			return e
		}
	}
	return nil
}

// Holder is a session that keeps a held send for the person.
type Holder interface {
	// Held is the open hold's view, or ErrHeldGone.
	Held(ctx context.Context) (HeldView, error)
	// Release lets the hold's request go on as it was held, once, if digest
	// is the hold's and its window hasn't ended, and answers the page after.
	Release(ctx context.Context, hold, digest string) (Page, error)
	// Drop fails the hold's request: nothing is sent.
	Drop(ctx context.Context, hold string) error
}

// Keeper is a session the worker keeps, however idle, until a time: a
// session planque holds as a view for the person.
type Keeper interface {
	Keep(ctx context.Context, until time.Time) error
}
