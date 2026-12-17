package planque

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
