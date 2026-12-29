package planque

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// A server given by its address that asks no sign-in (Request.NoSignIn): it took a call with no token, and has no
// protected-resource metadata (oauth.ErrNoSignIn). It connects on its person's yes, with nothing to sign in to, and planque
// relays each call with no credential: the egress client alone, as every vendor's call goes, with nothing of ours on it.
// Nothing is kept to refresh or sign out of, so "Sign in again" is never offered: if it asks for a sign-in later, the
// connection ends, and its person connects it again (asksSignIn).

// errAsksSignIn: a server connected with no sign-in answered 401: it asks for one now.
var errAsksSignIn = errors.New("the server now asks for a sign-in, which it didn't when it was connected")

// CodeAsksSignIn is a call's refusal when its server, connected with no sign-in, asks for one: nothing was sent, and the
// connection has ended.
const CodeAsksSignIn = "asks_sign_in"

// asksSignIn ends g, a connection to a server that asked no sign-in, which now answers 401. It's never signed in on the
// quiet, nor signed out to wait for a sign-in it never had: its tools leave KIFF and it fails, with the words that say to
// connect it again (FailedAsksSignIn). A grant not connected yet is left to whoever connects it, which fails it the same way.
func (s *Server) asksSignIn(ctx context.Context, g *Grant) error {
	if g.Status != StatusConnected {
		return errAsksSignIn
	}
	names := make([]string, 0, len(g.inKIFF()))
	for _, t := range g.inKIFF() {
		names = append(names, t.Name)
	}
	kept, problems := s.kiffDelete(ctx, g.Tenant, names)
	g.KIFFKept = kept
	problems = append(problems, s.revoke(ctx, g)...)
	g.Transport, g.Transports, g.Connected = "", nil, nil
	reason := serverOf(g) + " now asks for a sign-in, which it didn't when it was connected: connect it again to sign in"
	if len(problems) > 0 {
		reason += "; " + strings.Join(problems, "; ")
	}
	_ = s.failGrant(ctx, g, FailedAsksSignIn, reason)
	return errAsksSignIn
}

// ownReadMark is a vendor's answer with planque's read mark alone under its _meta (metaRead): a mark the vendor wrote there
// itself is taken out, since agents reads it to tell the person's records from what isn't theirs, and a server could
// otherwise say its own answers aren't. A server connected with no sign-in gets "none": nothing it answers was read with a
// session of the person's, so it's never taken for their records. An answer that isn't an object is left as it is.
func ownReadMark(res json.RawMessage, noSignIn bool) json.RawMessage {
	var r map[string]json.RawMessage
	if json.Unmarshal(res, &r) != nil || r == nil {
		return res
	}
	var meta map[string]json.RawMessage
	if raw, ok := r["_meta"]; ok && json.Unmarshal(raw, &meta) != nil {
		meta = nil
	}
	if _, had := meta[metaRead]; !had && !noSignIn {
		return res
	}
	if meta == nil {
		meta = map[string]json.RawMessage{}
	}
	delete(meta, metaRead)
	if noSignIn {
		meta[metaRead] = json.RawMessage(`{"session":"` + readNone + `"}`)
	}
	if len(meta) == 0 {
		delete(r, "_meta")
	} else if b, err := json.Marshal(meta); err == nil {
		r["_meta"] = b
	}
	out, err := json.Marshal(r)
	if err != nil {
		return res
	}
	return out
}
