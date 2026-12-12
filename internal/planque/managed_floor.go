package planque

import "github.com/kiff/planque/internal/connector"

// A managed app's tool is sent without KIFF only when what it does is proved:
// a read, which rests on the provider's own read-only mark and a name that only
// reads (connector.Tool.Reads). A name can hold a tool (connector.Held); it never
// proves one safe, so any other tool is unproved, whatever its verb: a write
// can move money, change where mail goes, give lasting access or publish under
// a name that says none of it.
//
// An unproved tool is sent only for an account KIFF marks as asking for what
// isn't proved: K4 and the mark, the same bridge as the money floor's on the
// other routes. There, KIFF signs a permit only for a tool the person opened on
// their Card at setup, or allowed in the run, and planque sends what the permit
// allows. An account without the mark sends no unproved tool: the mark's absence
// is closed, never open.
func (s *Server) managedUnproved(tenant string, t *connector.Tool) bool {
	if t == nil || t.Reads() {
		return false
	}
	return !(s.K4For(tenant) && s.KIFFDefaultDenyFor(tenant))
}

// errManagedUnproved is what a call of an unproved tool answers on an account
// without KIFF's mark.
func errManagedUnproved(slug string) string {
	return "Not sent: planque can't tell from the app what " + slug + " does, and this account has no Card check that opens it. Nothing was sent."
}

// staleReadMark says t was approved, and declared to KIFF, as a read, and is kept so, though planque's rule no longer calls its app's tool
// one (connector.Tool.Reads, read afresh): a reviewed hold or a tightened word rule since. Only a connector's tool;
// an API operation's mark is the vendor's, read at approval.
func staleReadMark(t GrantedTool) bool {
	return t.Connector != nil && t.ReadOnly && !t.Connector.Reads()
}

// errStaleReadMark is what a call of such a tool answers.
func errStaleReadMark(slug string) string {
	return "Not sent: " + slug + " was approved as a read, and planque no longer counts it as one. Nothing was sent. Ask for it again, so the owner approves it with what it changes."
}
