package planque

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// opLease is how long a claimed operation may stay started before it is
// treated as interrupted.
const opLease = 30 * time.Second

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func rpcResult(w http.ResponseWriter, id json.RawMessage, result any) {
	writeJSON(w, http.StatusOK, map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func rpcError(w http.ResponseWriter, status int, id json.RawMessage, code int, msg string) {
	writeJSON(w, status, map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}})
}

// toolResult is an MCP tool result with one text block.
func toolResult(text string, isError bool) map[string]any {
	return map[string]any{"content": []map[string]string{{"type": "text", "text": text}}, "isError": isError}
}

// The codes a relayed call is refused with, before anything is sent: stable,
// for KIFF and the apps to say who refused and why without reading the text.
const (
	CodeNotGranted        = "not_granted"            // the grant doesn't include the tool
	CodePermitInvalid     = "permit_invalid"         // the permit doesn't verify for this call
	CodePermitExpired     = "permit_expired"         // the permit expired before the call left
	CodeHaltUnknown       = "halt_unknown"           // the owner's halt couldn't be checked
	CodeHalted            = "halted"                 // the agent or its account is halted
	CodeHaltedBefore      = "halted_before"          // the permit was issued before the latest halt
	CodeBadArguments      = "bad_arguments"          // the arguments aren't a JSON object
	CodeArgumentsRefused  = "arguments_refused"      // an argument doesn't fit the tool as the grant takes it: its name, type, values or path
	CodeValuesUnchecked   = "values_unchecked"       // an argument's allowed values couldn't be read from the account, so it wasn't checked
	CodeNotPicked         = "not_picked"             // the file isn't one the owner picked for this connection, or none is picked yet
	CodeOperationReused   = "operation_reused"       // the operation's id was already used for other arguments
	CodeAccountUnclear    = "account_unclear"        // the call acts in one account, and the connection doesn't cover exactly one; the owner signs in again
	CodeRecordUnavailable = "record_unavailable"     // the operation's record couldn't be read or written
	CodeProfileNotApplied = "profile_not_applied"    // KIFF hasn't applied the owner-approved profile
	CodeDefinitionInvalid = "definition_invalid"     // the action names a field its operation doesn't take
	CodeDefinitionUnread  = "definition_unread"      // the operation's fields couldn't be read to check the action
	CodeSignedOut         = "signed_out"             // the vendor ended the sign-in; the owner signs in again
	CodeOperationChanged  = "operation_changed"      // a tool the owner approved changed at the vendor; the grant is paused
	CodeDefinitionLost    = "definition_unread"      // what the grant's tools are couldn't be read, by planque's own fault
	CodeConnectionDown    = "connection_unavailable" // the approved managed connection or its account couldn't be used
	CodeVendorUnreachable = "vendor_unreachable"     // the vendor couldn't be reached before anything was sent; the same call can go again later
	CodeAppClosed         = "app_closed"             // the app was taken off the published list, or holds its person's own money: no connection, and no call sent
	CodeWaitsForKey       = "waits_for_key"          // the tool is declared, and the owner hasn't given its key yet
	CodeWaitsForApproval  = "waits_for_approval"     // a tool that's declared, and the owner hasn't approved it yet
	CodeToolNotServed     = "tool_not_served"        // a bank's own approval, a broad tool that isn't fixed to one operation, or a call whose operation can't be read
	CodePinMismatch       = "pin_mismatch"           // what planque pins and what KIFF signed (or the body) differ, for an account that enforces pins
)

// refusal is a call refused by planque before anything was sent: its text,
// and in structuredContent who refused it, its code, and that nothing went.
func refusal(code, text string) map[string]any {
	r := toolResult(text, true)
	r["structuredContent"] = map[string]any{"refused_by": "connection", "code": code, "sent": false}
	return r
}

// notKnown is what's answered to a call that was sent and whose end nobody knows, with why. It's no refusal, and no proof that
// nothing happened: KIFF keeps it counted, and holds a second one like it until its person says what became of the first.
// The codes are KIFF's, which reads them (contract).
func notKnown(code, text string) map[string]any {
	r := toolResult(text, true)
	r["structuredContent"] = map[string]any{"refused_by": contract.RefusedByConnection, "code": code, "sent": contract.SentUnknown}
	return r
}

// Two more ends of a call that was sent, with no answer of the app's to pass on. planque's own codes: they're told, and no
// proof of what the call did.
const (
	CodeAnswerWithheld = "answer_withheld" // the app answered, and planque couldn't read the answer to pass it on
	CodeServiceRefused = "service_refused" // the service that reaches the app said no itself, so the app may never have heard of it
)

// noAnswer is what's answered to a call that was sent and has no answer of the app's to pass on, with why.
func noAnswer(code, text string) map[string]any { return saysNone(toolResult(text, true), code) }

func saysNone(r map[string]any, code string) map[string]any {
	r["structuredContent"] = map[string]any{"refused_by": contract.RefusedByConnection, "code": code, "sent": true}
	return r
}

// answerLost is notKnown where no answer came, or one that says nothing of the call: a server's own fault, or a redirect.
func answerLost(text string) map[string]any { return notKnown(contract.CodeAnswerLost, text) }

// tokenCode is the code for a sign-in that couldn't give a token: one the
// vendor ended, or none held, is the owner's to sign in again; anything
// else, the connection couldn't be used.
func tokenCode(err error) string {
	if out := (signedOutError{}); errors.As(err, &out) || errors.Is(err, errNoToken) {
		return CodeSignedOut
	}
	return CodeConnectionDown
}

// relay is planque's MCP endpoint for one grant, which KIFF's gateway
// calls in relay mode. It is stateless and speaks the 2025 revisions;
// the gateway's server/discover gets "method not found", which tells it
// so.
func (s *Server) relay(w http.ResponseWriter, r *http.Request) {
	start := s.now() // a call's line counts what planque reads before it too
	tenant, id := r.PathValue("tenant"), r.PathValue("id")
	g, err := s.loadRecord(r.Context(), tenant, id)
	if errors.Is(err, errNotFound) || (err == nil && !g.serves()) {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeErr(w, http.StatusUnauthorized, "no connected grant here")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The transport credential says the caller is KIFF's gateway for this
	// grant. Alone it executes nothing: each call also needs a permit.
	cred, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	sum := sha256.Sum256([]byte(strings.TrimSpace(cred)))
	if cred == "" || !g.transportIs(sum[:]) {
		w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
		writeErr(w, http.StatusUnauthorized, "the relay's transport credential is required")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "unreadable body")
		return
	}
	var req rpcRequest
	if json.Unmarshal(body, &req) != nil || req.JSONRPC != "2.0" {
		rpcError(w, http.StatusBadRequest, nil, -32700, "parse error")
		return
	}
	if len(req.ID) == 0 { // a notification
		w.WriteHeader(http.StatusAccepted)
		return
	}
	// What the tools are is read for the two that name them, and not for what a client says before them.
	if req.Method == "tools/list" || req.Method == "tools/call" {
		if err := s.putBack(r.Context(), tenantPK(tenant), g); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := mcp.Version
		if slices.Contains([]string{"2025-03-26", "2025-06-18", "2025-11-25"}, p.ProtocolVersion) {
			v = p.ProtocolVersion
		}
		rpcResult(w, req.ID, map[string]any{"protocolVersion": v, "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]string{"name": "planque", "version": "1"}})
	case "ping":
		rpcResult(w, req.ID, map[string]any{})
	case methodReady:
		// KIFF's question before it asks a person to approve a call on this connection: is it signed in now? Not a tool, so no
		// taf, Card or catalog sees it, and the transport credential above lets only KIFF's gateway ask. It reads nothing of
		// the app, takes no permit and writes nothing. It says signed out and nothing more: a paused, halted or ended
		// connection answers ready, and the call meets the refusal it meets today after a yes. Asked with the call itself, it
		// also says what the page's kept read already shows is wrong in it (readyCall), so no yes is given to what then stops.
		rpcResult(w, req.ID, s.readyAnswer(r.Context(), g, req.Params))
	case methodHands:
		// KIFF's question of how steps handed to the person ended, so its Activity stops saying "Waiting for you" under one
		// that's over (hands.go). Read from the calls' own records; nothing is deleted or sent.
		out, err := s.handsAnswer(r.Context(), g, req.Params)
		switch {
		case errors.Is(err, errHandsUnread):
			rpcError(w, http.StatusOK, req.ID, -32003, err.Error())
			return
		case err != nil:
			rpcError(w, http.StatusOK, req.ID, -32602, err.Error())
			return
		}
		rpcResult(w, req.ID, out)
	case "tools/list":
		rpcResult(w, req.ID, map[string]any{"tools": s.relayTools(r.Context(), g)})
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			rpcError(w, http.StatusOK, req.ID, -32602, "invalid params")
			return
		}
		ctx, end := withEnding(r.Context())
		res := s.call(withCheckoutHeader(withSealedHeaders(ctx, r.Header), r.Header), g, p.Name, p.Arguments, r.Header.Get(permit.Header))
		took := s.now().Sub(start)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": res})
		s.noteCall(r.Context(), g, end, res, took)
	case "planque/purchase_result":
		// KIFF's pull of a Thune pay's outcome (thune_pay.go): not a tool, so
		// no taf, Card or catalog sees it; the transport credential above is
		// what lets only KIFF's gateway ask.
		var p struct {
			Assignment string `json:"assignment"`
			Holder     string `json:"holder"`
		}
		if json.Unmarshal(req.Params, &p) != nil {
			rpcError(w, http.StatusOK, req.ID, -32602, "invalid params")
			return
		}
		out, err := s.purchaseResult(r.Context(), g, p.Assignment, p.Holder)
		switch {
		case errors.Is(err, errOutcomeNotFound):
			rpcError(w, http.StatusOK, req.ID, -32004, "no such purchase for this lease")
		case err != nil:
			rpcError(w, http.StatusOK, req.ID, -32603, "the purchase's outcome couldn't be read")
		default:
			rpcResult(w, req.ID, out)
		}
	case contract.MethodPayRefused:
		// KIFF's ask for planque's signed word on a case's pay it refused (pay_refused.go): no tool, as purchase_result is none.
		switch out, err := s.relayPayRefused(r.Context(), g, req.Params); {
		case errors.Is(err, errOutcomeNotFound):
			rpcError(w, http.StatusOK, req.ID, -32004, "no refusal of such a pay for this lease")
		case err != nil:
			rpcError(w, http.StatusOK, req.ID, -32603, "the refusal couldn't be read")
		default:
			rpcResult(w, req.ID, out)
		}
	case "planque/issue_card":
		// A Thune case's card (thune_cards.go), for KIFF's gateway as it
		// executes a case: not a tool, so no taf, Card or catalog sees it.
		// The transport credential above lets only the gateway ask, and
		// KIFF's permit for exactly this case (audience /thune/cards) is
		// what issueCard checks before anything goes to Stripe.
		out, err := s.issueCard(r.Context(), g.Tenant, r.Header.Get(permit.Header), req.Params)
		switch {
		case errors.Is(err, errCardsOff):
			rpcError(w, http.StatusOK, req.ID, -32004, "this planque makes no cards")
		case err != nil:
			rpcError(w, http.StatusOK, req.ID, -32003, "no card for this case: "+err.Error())
		default:
			rpcResult(w, req.ID, map[string]string{"card_id": out.ID})
		}
	default:
		rpcError(w, http.StatusOK, req.ID, -32601, "method not found")
	}
}

// methodReady is KIFF's question to a connection before a call on it waits for a person's yes.
const methodReady = "kiff/ready"

// readyAnswer is what the relay answers KIFF's question (methodReady): ready, or signed out with the words a call gets then. A
// new sign-in that isn't confirmed yet is signed out too (signedOut). Where the question carries a browse_act call, every fault
// the page's kept read already shows in it is said too (readyCall).
func (s *Server) readyAnswer(ctx context.Context, g *Grant, params json.RawMessage) map[string]any {
	if g.signedOut() {
		return map[string]any{"ready": false, "code": CodeSignedOut, "words": signedOutErr(g).Error()}
	}
	// call: true says it's this call, as written, that can't be taken, whoever says yes to it: KIFF turns it back unmade, where
	// a code alone (signed out) leaves it to its person.
	if code, words := s.readyCall(ctx, g, params); code != "" {
		return map[string]any{"ready": false, "call": true, "code": code, "words": words}
	}
	return map[string]any{"ready": true}
}

// relayTools lists the granted tools with planque's operation argument,
// which KIFF fills and binds into the permit, and, for a connector's tool,
// what a call returns (outputSchema): the provider's own description at the
// grant's pinned version (relayOutputs), so KIFF reads what an answer carries
// (a link, a file) without a reconnect.
func (s *Server) relayTools(ctx context.Context, g *Grant) []mcp.Tool {
	out := make([]mcp.Tool, 0, len(g.Tools)+len(g.Pending))
	var listed []GrantedTool
	whole := g.whole()
	for _, t := range g.inKIFF() {
		if whole && moneyAccountOf(g) == "" && s.servedTool(g, t) {
			listed = append(listed, g.asRunning(t)) // never served, or held by the money floor, so never listed (served.go, money_floor.go)
		}
	}
	outputs := s.relayOutputs(ctx, g, listed)
	for _, t := range listed {
		var schema map[string]any
		if json.Unmarshal(t.InputSchema, &schema) != nil || schema == nil {
			schema = map[string]any{"type": "object"}
		}
		forAgent(schema)
		props, _ := schema["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
		}
		props[IdempotencyArg] = map[string]any{"type": "string", "description": "Set by KIFF: the call's operation id."}
		// What KIFF holds as the tool's fixed arguments is one of its
		// arguments, at the one value planque pins: KIFF registers it only
		// so, and never lists it to the agent. KIFF takes a fixed argument
		// only where the schema it reads types it a string (its
		// CheckRelayFixed reads "type", not "const"), so it's typed too:
		// listed as a bare const, KIFF refuses the tool's fixed arguments,
		// at its registration and at a refresh alike.
		for name, pin := range t.kiffFixed() {
			var v any
			_ = json.Unmarshal(pin, &v)
			typ := settingType(pin)
			if typ == "" {
				typ = "string"
			}
			props[name] = map[string]any{"type": typ, "const": v, "description": "Set by KIFF: fixed by the grant."}
		}
		schema["properties"] = props
		req, _ := schema["required"].([]any)
		schema["required"] = append(req, IdempotencyArg)
		b, _ := json.Marshal(schema)
		tool := mcp.Tool{Name: t.Name, Title: t.Title, Description: t.Description, InputSchema: b, OutputSchema: outputs[t.Name]}
		if _, own := g.ownTool(t); own {
			tool.Meta = metaOwnTool
		}
		out = append(out, tool)
	}
	return out
}

// call runs one tools/call: the permit first, then the operation's
// record, then the vendor, at most once per op.
func (s *Server) call(ctx context.Context, g *Grant, name string, raw json.RawMessage, token string) any {
	if _, ok := ctx.Value(endingKey{}).(*ending); !ok {
		ctx, _ = withEnding(ctx) // finish reads from it whose words the answer holds
	}
	refused := func(code, why string) any {
		s.log().InfoContext(ctx, "call refused", slog.String("grant", g.ID), slog.String("tool", name), slog.String("code", code), slog.String("why", why))
		return refusal(code, "Refused by planque: "+why+". Nothing was sent to "+sentTo(g)+".")
	}
	// A removed connection serves nothing, whether or not its sign-in is kept
	// for another connection on the same vendor account (kiff/planque, the
	// removal that never signs another out): the relay's credential is gone
	// with the removal, and this is the second lock.
	if g.Status == StatusDisconnected {
		return refused(CodeConnectionDown, "this connection was removed")
	}
	// An account of somebody's own money, from before: no call is sent, read or write, scheduled or not.
	if moneyAccountOf(g) != "" {
		return refused(CodeAppClosed, errAppClosed)
	}
	// A tool whose definition isn't there, or isn't the one that was signed, is planque's own fault, and is never guessed at.
	if !g.whole() {
		return refused(CodeDefinitionLost, "planque can't read what this connection's tools are. It's planque's fault, not yours or "+sentTo(g)+"'s")
	}
	i := slices.IndexFunc(g.Tools, func(t GrantedTool) bool { return t.Name == name })
	// An addition's tool, declared while it waits: nothing is usable until the owner approves it.
	if i < 0 && slices.ContainsFunc(g.Pending, func(t GrantedTool) bool { return t.Name == name }) {
		return refused(CodeWaitsForApproval, name+" waits for the owner's approval: it isn't usable yet")
	}
	if i < 0 {
		return refused(CodeNotGranted, "this grant does not include "+name)
	}
	// Approved before planque stopped serving it: never sent, whatever the grant holds.
	if bankApproval(g.Tools[i].Tool) {
		return refusal(CodeToolNotServed, "Not sent: planque never serves "+g.Tools[i].Tool+": approving or declining at a bank is its owner's own act.")
	}
	// Approved before the money floor read it, or on an account that left K4:
	// never sent, whatever the grant holds (money_floor.go).
	if floorRoute(g) && g.Tools[i].Connector == nil {
		if why := s.moneyFloor(g.Tenant, g.Request.Server, g.Tools[i].ToolRequest, vendorTool(g, g.Tools[i]), true); why != "" {
			return refused(CodeToolNotServed, why)
		}
	}
	// Declared before its key or its yes: nothing is usable until the grant connects.
	if g.Declared && g.Status != StatusConnected {
		if waitsForKey(g) {
			return refused(CodeWaitsForKey, name+" waits for its key: the owner hasn't given it yet")
		}
		return refused(CodeWaitsForApproval, name+" waits for the owner's approval: it isn't usable yet")
	}
	tool := g.asRunning(g.Tools[i])
	if len(raw) == 0 {
		raw = json.RawMessage("{}")
	}
	p, err := s.Permits.Verify(ctx, token, permit.Want{Audience: g.Audience, Tenant: g.Tenant, Tool: name, Args: raw})
	if err != nil {
		return refused(CodePermitInvalid, err.Error())
	}
	end := endingOf(ctx)
	end.look, end.known = p.Looks(), true
	end.out = s.wayOutOf(g, tool, asked{look: p.Looks(), handsOver: p.HandsOver(), args: raw})
	// A tool the owner approved changed at the vendor: the grant is paused,
	// and nothing is sent until the owner approves it again (kiff/planque#71).
	s.endFalsePause(ctx, g)
	if code, why := pausedRefusal(g); why != "" {
		return refused(code, why)
	}
	// The owner's halt, asked of KIFF before anything is sent.
	if code, why := s.haltRefusal(ctx, g.Tenant, p.Subject, p.IssuedAt); why != "" {
		return refused(code, why)
	}
	// A grant registered before KIFF read its tools' app, hint and pins is updated in place, once; never in the way.
	s.refreshRegistration(ctx, g)
	// A narrowed write defined before planque checked its fields is checked
	// once, here, so an action naming a field its operation doesn't take is
	// refused by planque, not sent for the vendor to reject on every call.
	if code, why := s.fieldsHold(ctx, g, i); why != "" {
		return refused(code, why)
	}
	var args map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&args) != nil {
		return refused(CodeBadArguments, "the arguments are not a JSON object")
	}
	if op, _ := args[IdempotencyArg].(string); op != p.Op {
		return refused(CodePermitInvalid, "the permit's operation is not this call's "+IdempotencyArg)
	}
	// A Slack write that would notify a whole channel or workspace is never
	// sent, on any route (slack_broadcast.go).
	if why := slackBroadcast(g, tool, args); why != "" {
		return refused(CodeBroadcast, why)
	}
	key := store.Item{PK: tenantPK(g.Tenant), SK: skOp(g.ID, p.Op)}
	var prev operation
	if it, err := getDoc(ctx, s.KV, key.PK, key.SK, &prev); err == nil {
		return s.recorded(ctx, g, it, prev, p)
	} else if !errors.Is(err, errNotFound) {
		return refused(CodeRecordUnavailable, "planque could not read the operation's record")
	}
	if !profileReady(g) {
		return refused(CodeProfileNotApplied, "the owner-approved profile has not been applied by KIFF")
	}
	if code, why := s.checkDefinitions(ctx, g); why != "" {
		return refused(code, why)
	}
	now := s.now()
	if !p.Live(now) {
		return refused(CodePermitExpired, "the permit has expired")
	}
	// Claim the op: only the claimer may send.
	op := operation{Tool: name, ArgsHash: p.ArgsHash, State: OpStarted, StartedAt: now.UTC(), Decision: p.Decision}
	op.Profile, op.ProfileRevision = activeProfile(g), g.ProfileRevision
	claim := key
	claim.Ver, claim.Lease = 1, now.Add(opLease).UnixMilli()
	if err := putDoc(ctx, s.KV, claim, op, store.Cond{NotExists: true}); errors.Is(err, store.ErrCondition) {
		it, err := getDoc(ctx, s.KV, key.PK, key.SK, &prev)
		if err != nil {
			return refused(CodeRecordUnavailable, "planque could not read the operation's record")
		}
		return s.recorded(ctx, g, it, prev, p)
	} else if err != nil {
		return refused(CodeRecordUnavailable, "planque could not record the operation")
	}
	delete(args, IdempotencyArg)
	if err := tool.takeKIFFFixed(args); err != nil {
		end.refusedArgs(checkFixed, argumentOf(err))
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+err.Error()+". Nothing was sent."))
	}
	// The agent was given names its model takes; the vendor gets its own.
	fromAgent(tool.InputSchema, args)
	// A call whose outcome comes later as an event the taf doesn't listen
	// for is refused before sending: nothing would ever resume the run.
	if c := completesOf(g, name); c != nil {
		listening, err := s.listening(ctx, g, c.Event)
		if err != nil {
			return s.finish(ctx, claim, op, OpNotSent, refusal(CodeRecordUnavailable, "Refused by planque: the taf's subscriptions couldn't be read. Nothing was sent."))
		}
		if !listening {
			return s.finish(ctx, claim, op, OpNotSent, refusal(CodeNotListening, "Refused by planque: the taf doesn't listen for the event "+c.Event+" on this connection, which completes this call; subscribe to it first. Nothing was sent."))
		}
	}
	if err := profileArguments(g, name, args); err != nil {
		end.refusedArgs(checkProfile, argumentOf(err))
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+err.Error()+". Nothing was sent."))
	}
	// A value the vendor doesn't list ("new" for open, pending or solved)
	// would get an empty answer, not an error: refused here, with the values
	// it takes, so the agent asks again in the same run. A registered app's
	// operation lists its values for every call, narrowed or not: a taf that
	// sets a mode the app doesn't list (a spreadsheet's USER_ENTERED, which
	// runs a formula it was handed) is refused, whatever its tool pins.
	if tool.narrowed() || g.Request.Application != nil {
		if err := outsideEnum(tool.InputSchema, args); err != nil {
			end.refusedArgs(checkValues, argumentOf(err))
			return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+err.Error()+". Nothing was sent."))
		}
	}
	// A message fixed whole, on a connection approved before setup refused it. An API-key call's is read in callAPI,
	// from its own description.
	if !byKey(g) && s.lineDue(ctx, false, activeProfile(g), tool.ToolRequest) && tool.fixedWhole(vendorSchema(g, tool)) {
		s.wordsFixed(ctx, g.ID, tool.Name)
		end.refusedArgs(checkWords, "")
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+fixedWordsWhy+". Nothing was sent."))
	}
	vendorArgs, err := tool.vendorArgs(args)
	if err != nil {
		end.refusedArgs(checkGrant, argumentOf(err))
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+err.Error()+". Nothing was sent."))
	}
	vendorArgs, err = profileMarker(g, name, p.Op, vendorArgs)
	if err != nil {
		end.refusedArgs(checkProfile, argumentOf(err))
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+err.Error()+". Nothing was sent."))
	}
	// A call through a vendor's broad write or read whose operation can't be read as one id isn't sent.
	if why := operationUnread(tool.Tool, vendorArgs); why != "" {
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeToolNotServed, "Not sent: "+why+"."))
	}
	// A call that acts in one account goes only to the connection's own,
	// whatever the grant pinned (callAccount).
	held, code, argument, why := callAccount(g, tool.Tool, vendorArgs)
	if why != "" {
		end.refusedArgs(checkAccount, argument)
		return s.finish(ctx, claim, op, OpNotSent, refusal(code, "Refused by planque: "+why+". Nothing was sent."))
	}
	vendorArgs = held
	if why := notWhoWasSigned(op.Profile, tool, vendorArgs); why != "" {
		end.refusedArgs(checkReaches, "")
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+why+". Nothing was sent."))
	}
	// What it set, against what KIFF signed, both ways: logged, and for an
	// account that enforces pins (PLANQUE_ENFORCE_PINS), any difference
	// refuses the call before anything is sent.
	pp := argumentPins(g, tool, p)
	s.logPinDiffs(ctx, g, tool, pp, vendorArgs)
	// For every account: a value the connection fixes goes out only as KIFF signed it, and as its person was shown.
	if why := fixedPinRefusal(toolPins(g, tool), pp, vendorArgs, func() bool { return s.pinsTaken(ctx, g, tool.Name, pp.IssuedAt) }); why != "" {
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodePinMismatch, "Not sent: "+why+"."))
	}
	if s.enforcesPins(g.Tenant) {
		if why := pinRefusal(toolPins(g, tool), pp, vendorArgs); why != "" {
			return s.finish(ctx, claim, op, OpNotSent, refusal(CodePinMismatch, "Not sent: "+why+"."))
		}
	}

	end.out.was.args = vendorArgs
	// What planque took a link out of is never written back over it.
	if hole, at := holeIn(vendorArgs); hole {
		end.refusedArgs(checkLinkHole, at)
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: the arguments hold \""+linkLeftOut+"\", which stands where a link was. Written back, it would replace that link for good. Change only the part you mean to, or leave those words out. Nothing was sent."))
	}
	if g.Request.Connector != nil {
		state, res := s.callConnector(ctx, g, tool, vendorArgs, func() bool { return p.Live(s.now()) })
		return s.completed(ctx, g, name, claim, op, state, res)
	}
	if g.Request.Kind == KindBrowser {
		// The browser (kiff/planque#86): no vendor token; the grant's
		// sign-ins are the browser's own, opened in the call.
		state, res := s.callBrowser(ctx, g, tool, p, vendorArgs)
		return s.finish(ctx, claim, op, state, res)
	}
	access, ver, err := s.accessToken(ctx, g, 0)
	if err != nil {
		return s.finish(ctx, claim, op, OpNotSent, refusal(tokenCode(err), "Not sent: "+err.Error()))
	}
	if g.Request.API != nil {
		// The vendor's REST API, from the grant's snapshot, with its key
		// (kiff/planque#64): the same permit, halt and once-only record.
		var callArgs map[string]any
		dec := json.NewDecoder(bytes.NewReader(vendorArgs))
		dec.UseNumber()
		if dec.Decode(&callArgs) != nil {
			return s.finish(ctx, claim, op, OpNotSent, refusal(CodeBadArguments, "Refused by planque: the arguments are not a JSON object. Nothing was sent."))
		}
		if !p.Live(s.now()) {
			return s.finish(ctx, claim, op, OpNotSent, refusal(CodePermitExpired, "Not sent: the permit expired before the call could be sent."))
		}
		state, res := s.callAPI(ctx, g, tool, access, callArgs)
		return s.completed(ctx, g, name, claim, op, state, res)
	}
	// KIFF classed the call by the operation it was told of when the tool was made, so that one is sent, or nothing.
	if said := tool.Calls; said != nil && !runsThere(said, g.Request.Server, tool.Tool, vendorArgs) {
		return s.finish(ctx, claim, op, OpNotSent, refusal(CodeDefinitionInvalid, "Refused by planque: the call would run something else than "+said.Operation+", which its person approved. Nothing was sent."))
	}
	var res json.RawMessage
	for attempt := 0; ; attempt++ {
		// The permit must still be live when the call leaves (D5).
		if !p.Live(s.now()) {
			return s.finish(ctx, claim, op, OpNotSent, refusal(CodePermitExpired, "Not sent: the permit expired before the call could be sent."))
		}
		res, err = s.callServed(ctx, g.Request.Server, access, tool.Tool, vendorArgs)
		if !errors.Is(err, mcp.ErrUnauthorized) || attempt > 0 {
			break
		}
		// The vendor refused the token before running anything: refresh
		// it once and try again.
		if access, ver, err = s.accessToken(ctx, g, ver); err != nil {
			return s.finish(ctx, claim, op, OpNotSent, refusal(tokenCode(err), "Not sent: "+err.Error()))
		}
	}
	var ce *mcp.CallError
	var rpc *mcp.RPCError
	switch {
	case err == nil:
		return s.completed(ctx, g, name, claim, op, OpDone, withoutVendorsReadMark(res))
	case errors.As(err, &rpc):
		end.status = rpc.HTTPStatus
		no := appsNo{}
		if rpc.HTTPStatus >= 400 {
			no.Status = rpc.HTTPStatus
		}
		return s.finish(ctx, claim, op, OpDone, refusedByApp(toolResult(serverOf(g)+" returned an error: "+rpc.Message, true), no))
	case errors.Is(err, mcp.ErrUnauthorized), errors.As(err, &ce) && !ce.Sent:
		code := CodeVendorUnreachable
		if errors.Is(err, mcp.ErrUnauthorized) {
			code = CodeSignedOut // refused the token again after a refresh: the owner signs in again
		}
		return s.finish(ctx, claim, op, OpNotSent, refusal(code, "Not sent: "+serverOf(g)+" could not be reached or refused planque's token."))
	default:
		s.log().WarnContext(ctx, "vendor answer lost", slog.String("grant", g.ID), slog.String("op", p.Op), logerr.Err(err))
		return s.finish(ctx, claim, op, OpUnknown, unknownResult(g))
	}
}

// sentTo names where a grant's calls go, for its refusals: the vendor's
// host, or, for a browser grant, any site.
func sentTo(g *Grant) string {
	if g.Request.Kind == KindBrowser {
		return "any site"
	}
	return hostOf(g.Request.Server)
}

func unknownResult(g *Grant) map[string]any {
	return answerLost("Sent to " + serverOf(g) + ", but its answer was lost. planque will not send it again; check the account before making a new call.")
}

// maxKeptResult is the largest answer kept in an operation's record, well
// under DynamoDB's 400 KB item, which also holds the record's other fields.
const maxKeptResult = 256 << 10

// finish records how an operation ended and returns the result.
func (s *Server) finish(ctx context.Context, claim store.Item, op operation, state string, res any) any {
	end := endingOf(ctx)
	end.ended, end.state = true, state
	res = shortened(end.out.leaves(res), maxAnswerText)
	op.State, op.HandsOver = state, op.HandsOver || end.handed
	op.Result, _ = json.Marshal(keptWithoutFile(res))
	if len(op.Result) > maxKeptResult {
		// The outcome is always kept, so a replay never sends again; a vendor's
		// answer too large for one record (a long list, an API's docs) is kept
		// as a stand-in, as it was returned once.
		op.Result, _ = json.Marshal(toolResult("Answered once; the answer was too large to keep. Nothing new was sent; read again with a new call.", false))
	}
	if err := s.keepAnswer(ctx, claim, &op); err != nil {
		// Kept as the outcome alone, never as an answer the sweep can't find.
		s.log().ErrorContext(ctx, "answer not kept", slog.String("op", claim.SK), logerr.Err(err))
		dropAnswer(&op)
	}
	s.sealAnswer(ctx, claim, &op)
	it := claim
	it.Ver, it.Lease = claim.Ver+1, 0
	if err := putDoc(ctx, s.KV, it, op, store.Cond{Ver: &claim.Ver}); err != nil {
		s.log().ErrorContext(ctx, "operation not recorded", slog.String("op", claim.SK), logerr.Err(err))
	}
	return res
}

// recorded answers for an op already claimed: never by sending again.
func (s *Server) recorded(ctx context.Context, g *Grant, it store.Item, op operation, p permit.Permit) any {
	endingOf(ctx).repeated = true
	if op.ArgsHash != p.ArgsHash {
		return refusal(CodeOperationReused, "Refused by planque: this operation was used for other arguments. Nothing was sent.")
	}
	switch op.State {
	case OpDone, OpNotSent, OpUnknown:
		if s.answerExpired(op) {
			dropAnswer(&op)
		}
		// One kept before a rule of the way out was written leaves by it as well.
		return endingOf(ctx).out.leaves(s.openAnswer(ctx, it, op))
	}
	if it.Lease > s.now().UnixMilli() {
		return toolResult("This call is in progress. Nothing new was sent; ask again shortly.", true)
	}
	// Claimed, and its holder stopped before recording an answer: it may
	// or may not have sent. A generic MCP tool has no lookup, so this goes
	// to a person.
	res := unknownResult(g)
	ver := it.Ver
	op.State = OpUnknown
	op.Result, _ = json.Marshal(res)
	next := it
	next.Ver, next.Lease = ver+1, 0
	_ = putDoc(ctx, s.KV, next, op, store.Cond{Ver: &ver})
	return res
}

// serves says the relay forwards g's calls: connected, or connected with
// tools added that wait for the owner's approval, while its own keep
// working. A tool is served only once it is in g.Tools. A grant its vendor
// signed out is served too, so each call is answered, saying why it wasn't
// sent, rather than the connection looking gone.
func (g *Grant) serves() bool {
	return g.Status == StatusConnected || (g.Status == StatusPending && (g.Connected != nil || g.Declared)) || g.signedOut()
}

// inKIFF are the tools g has registered in KIFF's gateway: its tools, and an
// addition's declared while it waits for the owner (Pending).
func (g *Grant) inKIFF() []GrantedTool {
	return append(slices.Clone(g.Tools), g.Pending...)
}

// transportIs says sum is the SHA-256 of one of g's transport credentials.
func (g *Grant) transportIs(sum []byte) bool {
	hashes := append([]string{g.Transport}, g.Transports...)
	if g.PendingTransport != "" {
		hashes = append(hashes, g.PendingTransport)
	}
	for _, h := range hashes {
		want, _ := hex.DecodeString(h)
		if len(want) == len(sum) && subtle.ConstantTimeCompare(sum, want) == 1 {
			return true
		}
	}
	return false
}

// What a relay list reads of a connector tool's output description
// (relayOutput): each read waits at most relayOutputWait, at most
// relayOutputReads at a time, so a cold list on the largest grant waits about
// (tools / relayOutputReads) × relayOutputWait at worst. A description read
// is kept relayOutputKept, so a provider that changes one at a pinned version
// is listed within that time (a call's own check doesn't read it: a grant
// never keeps it, so it can't be bound). A failed read is kept
// relayOutputMissKept, so a provider that's down isn't asked again by every
// list.
const (
	relayOutputWait     = 5 * time.Second
	relayOutputReads    = 8
	relayOutputKept     = time.Hour
	relayOutputMissKept = time.Minute
)

// relayOutputEntry is one kept read: the description (nil after a failed
// read) and when it's read again.
type relayOutputEntry struct {
	output json.RawMessage
	until  time.Time
}

// relayOutputs reads the output description of every connector tool in tools
// that isn't kept, at most relayOutputReads at a time, and answers each by
// the tool's name: a schema, the provider's "unread" (connector.UnreadOutput)
// when the description it sent couldn't be read, or nil. Nil is a tool that
// isn't a connector's, or one whose provider couldn't be reached or has no
// description at the grant's version: it's listed without one, as before.
func (s *Server) relayOutputs(ctx context.Context, g *Grant, tools []GrantedTool) map[string]json.RawMessage {
	out := map[string]json.RawMessage{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, relayOutputReads)
	for _, t := range tools {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			if o := s.relayOutput(ctx, g, t); o != nil {
				mu.Lock()
				out[t.Name] = o
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

// relayOutput is one tool's, kept by provider, slug and pinned version.
func (s *Server) relayOutput(ctx context.Context, g *Grant, t GrantedTool) json.RawMessage {
	if t.Connector == nil || t.Connector.Slug == "" || t.Connector.Version == "" || g.Request.Connector == nil {
		return nil
	}
	key := g.Request.Connector.Provider + "|" + t.Connector.Slug + "@" + t.Connector.Version
	now := s.now()
	if kept, ok := s.relayOutputKept.Load(key); ok && now.Before(kept.(relayOutputEntry).until) {
		return kept.(relayOutputEntry).output
	}
	p, err := s.provider(g)
	if err != nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, relayOutputWait)
	defer cancel()
	read, err := p.Tool(ctx, t.Connector.Slug, t.Connector.Version)
	if err != nil || len(read.Output) == 0 {
		s.relayOutputKept.Store(key, relayOutputEntry{until: now.Add(relayOutputMissKept)})
		return nil
	}
	s.relayOutputKept.Store(key, relayOutputEntry{output: read.Output, until: now.Add(relayOutputKept)})
	return read.Output
}
