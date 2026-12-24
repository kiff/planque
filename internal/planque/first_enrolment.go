package planque

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/kiff/planque/internal/device"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// skFirstKey is held by whoever asks KIFF for an account's first key, so two devices at once don't each ask: KIFF ends the one
// it gave first when it gives another.
const skFirstKey = "FIRST_KEY"

// firstKeyLease is how long one asking may take, and how long another request waits for it.
const firstKeyLease = 10 * time.Second

// firstKeyAsks is how many askings one network has in firstKeyWindow. A person's devices need one; whoever makes devices up
// has KIFF asked no more than this, and past it the answer is that of an account KIFF gives no key for.
const (
	firstKeyAsks   = 30
	firstKeyWindow = 10 * time.Minute
)

// errBeingSetUp answers a signed request while the account's key is on its way to somebody else's.
var errBeingSetUp = apiError{http.StatusServiceUnavailable, "this account is being set up; ask again"}

// errNotSetUp answers a signed request on an account that has no connector key, where KIFF gives none for it.
var errNotSetUp = apiError{http.StatusForbidden, "this account isn't set up to connect tools yet"}

// firstEnrolment sets an account up at the first request that a device of its person's signs here: with no app's step, no
// screen and no fingerprint of its own. planque can't ask KIFF whose signature it is without a key of the account's, so it
// shows KIFF the signed request, and KIFF gives the key if that's a device that approves, of a person who may make one. The
// request itself is checked after, with that key, as on any account.
func (s *Server) firstEnrolment(r *http.Request, tenant, capability string, body []byte) (Enrolment, error) {
	ctx := r.Context()
	sg, err := device.ParseHeader(r.Header.Get(device.Header))
	if err != nil || sg.Device == "" || sg.With != "" { // nothing that KIFF would take as a device's request to planque
		return Enrolment{}, errNotSetUp
	}
	if err := device.CheckTime(sg.At, s.now()); err != nil {
		return Enrolment{}, apiError{http.StatusUnauthorized, err.Error()}
	}
	for until := time.Now().Add(firstKeyLease); ; {
		var e Enrolment
		if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skEnrolment, &e); !errors.Is(err, errNotFound) {
			return e, err // set up while this one waited
		}
		mine, err := s.leaseFirstKey(ctx, tenant)
		if err != nil {
			return Enrolment{}, err
		}
		if mine {
			break
		}
		if time.Now().After(until) {
			return Enrolment{}, errBeingSetUp
		}
		select {
		case <-ctx.Done():
			return Enrolment{}, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
	// Whoever asked may stop waiting: a key that KIFF gave is kept all the same.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), firstKeyLease)
	defer cancel()
	defer func() {
		_, _, _ = s.KV.Delete(context.WithoutCancel(ctx), tenantPK(tenant), skFirstKey)
	}()
	var e Enrolment
	if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skEnrolment, &e); !errors.Is(err, errNotFound) {
		return e, err // set up between the last look and the lease
	}
	if !s.counted(r, "first_key#"+addressOf(r), firstKeyWindow, firstKeyAsks) {
		return Enrolment{}, errNotSetUp
	}
	key, err := s.KIFF.FirstConnector(ctx, tenant, sg.Device, device.MessageWindow(s.BaseURL, tenant, r.Method, r.URL.RequestURI(), body, sg.At, sg.Window), sg.Signature)
	var no kiff.NoFirstConnector
	switch {
	case errors.Is(err, kiff.ErrNoFirstConnector):
		return Enrolment{}, errNotSetUp
	case errors.Is(err, kiff.ErrFirstConnectorJustGiven):
		return Enrolment{}, errBeingSetUp
	case errors.As(err, &no):
		s.log().InfoContext(ctx, "an account wasn't set up", slog.String("tenant", tenant), slog.String("device", sg.Device), slog.String("reason", string(no)))
		switch no {
		case "unknown_device", "signature_invalid", "not_a_member", "not_allowed":
			return Enrolment{}, deviceRefused(string(no), capability)
		}
		return Enrolment{}, errNotSetUp
	case err != nil:
		s.log().ErrorContext(ctx, "an account's first key wasn't given", slog.String("tenant", tenant), logerr.Err(err))
		return Enrolment{}, apiError{http.StatusBadGateway, "KIFF could not be asked to set this account up; ask again"}
	}
	me, err := s.KIFF.Me(ctx, key)
	if err != nil {
		return Enrolment{}, apiError{http.StatusBadGateway, "KIFF could not be asked about the account's key; ask again"}
	}
	if p := me.ConnectorProblem(tenant); p != "" { // never kept: not this account's, or more than a connector
		s.log().ErrorContext(ctx, "KIFF gave a key that isn't the account's connector", slog.String("tenant", tenant), slog.String("problem", p))
		return Enrolment{}, errNotSetUp
	}
	e, err = s.keepConnector(ctx, tenant, key, 0, store.Cond{NotExists: true})
	if errors.Is(err, store.ErrCondition) { // an app handed one over meanwhile: that one stands, and its request declares
		_, err = getDoc(ctx, s.KV, tenantPK(tenant), skEnrolment, &e)
		return e, err
	}
	if err != nil {
		return Enrolment{}, err
	}
	s.declareWaiting(ctx, tenant)
	s.log().InfoContext(ctx, "account set up by its first signature", slog.String("tenant", tenant), slog.String("device", sg.Device))
	return e, nil
}

// leaseFirstKey says whether this request is the one that asks KIFF for the account's key. A lease nobody gave back ends by
// itself.
func (s *Server) leaseFirstKey(ctx context.Context, tenant string) (bool, error) {
	now := time.Now()
	it := store.Item{PK: tenantPK(tenant), SK: skFirstKey, Ver: 1, Lease: now.Add(firstKeyLease).UnixMilli()}
	err := putDoc(ctx, s.KV, it, struct{}{}, store.Cond{NotExists: true})
	if errors.Is(err, store.ErrCondition) {
		err = putDoc(ctx, s.KV, it, struct{}{}, store.Cond{LeaseFreeAt: now.UnixMilli()})
	}
	if errors.Is(err, store.ErrCondition) {
		return false, nil
	}
	return err == nil, err
}
