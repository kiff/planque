package planque

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
)

// A vendor's broad tool reaches any operation (Stripe's stripe_api_write
// writes to any endpoint), and a grant narrows it to one by pinning the
// operation. The fields the taf may set are then the operation's own, as the
// vendor's describing tool lists them: an argument at a path the operation
// doesn't take is refused by the vendor at the first call, after the owner
// approved it and wrote a Card on it. planque checks each path against the
// vendor's list before the owner is asked.

// describer is a vendor's describing tool and the broad tools it describes.
type describer struct {
	Tool   string   // the vendor's tool that lists an operation's fields
	OpArg  string   // the argument that pins the operation, on both tools
	Params string   // where the operation's fields go in a broad tool's arguments
	Writes []string // broad tools that write
	Reads  []string // broad tools that only read
	// Context are the arguments that say which account and mode to act
	// in: the describing tool reads the operation in the narrowed tool's
	// account and mode, so they go with the read as the narrowed tool pins
	// them. Stripe refuses stripe_api_details without stripe_context or
	// without livemode.
	Context []string
	// Accounts is the vendor's own tool that lists the accounts a sign-in covers, each with its mode: how planque knows what
	// Context is on a sign-in that's there (knowsMode).
	Accounts string
	// Never are the operations a broad write is never narrowed to, and a
	// call through it never sends: each voids, deletes, finalizes, pays or
	// writes off a bill or a credit, and none can be taken back. As a
	// managed app's never-served tools (connector.NeverServedTools).
	Never []string
}

var describers = []describer{{Tool: "stripe_api_details", OpArg: "stripe_api_operation_id", Params: narrowedParams,
	Writes: []string{"stripe_api_write"}, Reads: []string{"stripe_api_read"}, Context: []string{stripeContext, stripeLivemode}, Accounts: stripeAccountsTool,
	Never: []string{
		"PostInvoicesInvoiceVoid",              // voids an invoice
		"PostInvoicesInvoicePay",               // charges the customer now
		"PostInvoicesInvoiceMarkUncollectible", // writes the debt off
		"DeleteInvoicesInvoice",                // deletes a draft
		"PostInvoicesInvoiceFinalize",          // makes a draft a bill the customer owes
		"PostInvoicesInvoiceAttachPayment",     // pays an invoice with a payment
		"PostCreditNotesIdVoid",                // voids a credit note
		"PostBillingCreditGrantsIdVoid",        // voids a credit grant
	}}}

// neverSent says planque never sends op through tool, a vendor's broad
// write (describer.Never). Matched without case or surrounding spaces, so
// no spelling of one gets through.
func neverSent(tool, op string) bool {
	op = strings.TrimSpace(op)
	for _, d := range describers {
		if slices.Contains(d.Writes, tool) && slices.ContainsFunc(d.Never, func(n string) bool { return strings.EqualFold(n, op) }) {
			return true
		}
	}
	return false
}

// neverSentCall says why planque never sends a call through tool, a
// vendor's broad write or read, or "": it names an operation that moves money or closes a bill for good
// (the pinned one of a narrowed tool, or the one the taf set on a broad
// one). It fails closed: arguments that aren't an object, or an operation
// that isn't one string, are never sent either, so the guard never rests on
// how the vendor reads them, and nor does how a read's answer is cut (cutAs). A call that names no operation is left to the
// vendor, which refuses it.
func neverSentCall(tool string, vendorArgs json.RawMessage) string {
	for _, d := range describers {
		if !slices.Contains(d.Writes, tool) && !slices.Contains(d.Reads, tool) {
			continue
		}
		var args map[string]json.RawMessage
		if json.Unmarshal(vendorArgs, &args) != nil || args == nil {
			return "planque never sends a call through " + tool + " whose arguments aren't an object"
		}
		raw, named := args[d.OpArg]
		if !named {
			return ""
		}
		var op string
		// null decodes to "" without an error: it names no operation, and it isn't one string either.
		if json.Unmarshal(raw, &op) != nil || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return "planque never sends a call through " + tool + " whose " + d.OpArg + " isn't one operation's id"
		}
		if neverSent(tool, op) {
			return "planque never sends " + strings.TrimSpace(op) + " through " + tool + ", since it moves money or closes a bill for good"
		}
	}
	return ""
}

// narrowedTo is the describer of t and the operation t pins, when t is a
// broad tool narrowed to one operation; write says t writes.
func narrowedTo(t ToolRequest) (d describer, op string, write, ok bool) {
	for _, d := range describers {
		write := slices.Contains(d.Writes, t.Tool)
		if !write && !slices.Contains(d.Reads, t.Tool) {
			continue
		}
		if json.Unmarshal(t.Fixed[d.OpArg], &op) != nil || op == "" {
			return describer{}, "", false, false
		}
		return d, op, write, true
	}
	return describer{}, "", false, false
}

// field is one of an operation's fields, with the fields inside it. open
// is an object or array whose inner fields the vendor doesn't list.
type field struct {
	kids map[string]*field
	open bool
	// required: the description marks it "(required)".
	required bool
}

var fieldLine = regexp.MustCompile(`^( *)- \*\*([^*\s]+)\*\* \[([a-z]+)\]( \(required\))?`)

// parseFields reads an operation's fields from its description, as Stripe's
// stripe_api_details writes it: each "## … Parameters" section lists its
// fields as "- **name** [type] …", a field inside another two spaces deeper.
func parseFields(text string) map[string]*field {
	top := map[string]*field{}
	var stack []*field // the field at each depth
	in := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(line, "#") {
			in = strings.HasPrefix(line, "## ") && strings.HasSuffix(strings.TrimSpace(line), "Parameters")
			stack = stack[:0]
			continue
		}
		m := fieldLine.FindStringSubmatch(line)
		if !in || m == nil {
			continue
		}
		depth := len(m[1]) / 2
		if depth > len(stack) {
			continue // deeper than any field above it: not one of its fields
		}
		stack = stack[:depth]
		f := &field{kids: map[string]*field{}, open: m[3] == "object" || m[3] == "array", required: m[4] != ""}
		parent := top
		if depth > 0 {
			parent = stack[depth-1].kids
		}
		parent[m[2]] = f
		stack = append(stack, f)
	}
	return top
}

// fieldsCheck says each of t's paths into d's fields op doesn't take, with
// the fields it does take, or nil.
// marker is the path planque writes the profile's marker at, or "".
func fieldsCheck(t ToolRequest, d describer, op string, fields map[string]*field, marker string) *toolRefusal {
	var paths []string
	for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
		paths = append(paths, t.Arguments[name].Path)
	}
	paths = append(paths, slices.Sorted(maps.Keys(t.Fixed))...)
	if marker != "" {
		paths = append(paths, marker)
	}
	var refused faults
	for _, p := range paths {
		if p == d.Params {
			refused.add(&toolRefusal{Code: CodeCoachRequest, Tool: refTool(t), Field: p, Want: d.Params + ".<field>",
				Msg: fmt.Sprintf("%s: %s takes one field of %s, never all of %s", t.Tool, p, op, d.Params)})
			continue
		}
		rest, ok := strings.CutPrefix(p, d.Params+".")
		if ok && !takesField(fields, strings.Split(rest, ".")) {
			refused.add(&toolRefusal{Code: CodeCoachRequest, Tool: refTool(t), Field: p, Want: listFields(fields),
				Msg: fmt.Sprintf("%s takes no field %s: %s lists %s%s", op, rest, d.Tool, listFields(fields), fieldAt(d, fields, strings.Split(rest, ".")))})
		}
	}
	return refused.refusal()
}

// takesField says fields has the one at parts, as far as the vendor lists them.
func takesField(fields map[string]*field, parts []string) bool {
	for i, part := range parts {
		f := fields[part]
		if f == nil {
			return false
		}
		if len(f.kids) == 0 {
			// A field inside one whose inner fields aren't listed is the
			// vendor's to check; inside a plain value there is none.
			return f.open || i == len(parts)-1
		}
		fields = f.kids
	}
	return true
}

// fieldAt says where a refused path's field goes, so the asker places it
// rather than drops it (an Eval run: "path.id" refused,
// and the read was left with no way to name its charge). A path that ends in
// a field the operation lists names that field's own path; any other, the
// form every field takes.
func fieldAt(d describer, fields map[string]*field, parts []string) string {
	if last := parts[len(parts)-1]; len(parts) > 1 && fields[last] != nil {
		return "; " + last + " goes at " + d.Params + "." + last + ", the path to give it"
	}
	if len(fields) == 0 {
		return ""
	}
	// The example is a field the operation requires, where it has one: the one a read can't do without (a charge's
	// id), never whichever sorts first (its expand).
	names := slices.Sorted(maps.Keys(fields))
	example := names[0]
	if i := slices.IndexFunc(names, func(n string) bool { return fields[n].required }); i >= 0 {
		example = names[i]
	}
	return "; each goes at " + d.Params + ".<field>, as " + d.Params + "." + example
}

func listFields(fields map[string]*field) string {
	if len(fields) == 0 {
		return "no fields for it"
	}
	return strings.Join(slices.Sorted(maps.Keys(fields)), ", ")
}

// operationsCheck checks each of tools narrowed to one operation against
// the operation's fields, read with the vendor's describing tool: the
// connection's own description of its operations, so a narrowed tool's
// fields are the ones the vendor takes, bound before the owner sees the Card.
// On a vendor's own sign-in that's there, it's read through it whether or not
// the owner approved the describing tool: an operation's field names are a
// housekeeping read, never asked for, and it is made only with the describing
// tool the describers table names, the operation, and the account planque
// pinned, never a value the asker gave. A read that fails, or a describing
// tool that doesn't describe the operation, refuses it, never binds by guess.
// With no sign-in yet (g nil) there's nothing to read it through: a narrowed
// read is left for its first call (fieldsHold), and a narrowed write is
// refused, since its person would sign fields nobody checked. It returns
// everything to refuse, or nil.
func (s *Server) operationsCheck(ctx context.Context, g *Grant, approved, tools []ToolRequest) (*toolRefusal, error) {
	var refused faults
	read := map[string]map[string]*field{}
	// Once a read got no answer, no other is tried: the one who asks waits for it.
	down := false
	for _, t := range tools {
		d, op, write, ok := narrowedTo(t)
		if !ok {
			continue
		}
		name := cmp.Or(t.Name, t.Tool)
		approvedDescriber := g != nil && slices.ContainsFunc(approved, func(a ToolRequest) bool { return a.Tool == d.Tool })
		if !approvedDescriber {
			if write && (g == nil || !ownSignIn(g)) {
				refused.add(&toolRefusal{Code: CodeCoachRequest, Tool: name, Msg: fmt.Sprintf("%s narrows %s to %s, whose fields planque reads with %s through the sign-in, and there's none yet: connect the app first, with no tools, and ask for %s once its person signed in",
					name, t.Tool, op, d.Tool, name)})
				continue
			}
			// Only a vendor's own sign-in serves its describing tool: a managed app's, a key's or a browser's
			// connection is held by its own checks, as before.
			if g != nil && !ownSignIn(g) {
				continue
			}
			// No sign-in yet to read the describing tool through: the read is taken unmarked
			// (GrantedTool.FieldsChecked, planque's own), and its first call checks it (fieldsHold),
			// refused there, never sent, if its fields don't hold.
			if g == nil {
				continue
			}
		}
		// Read once per operation and account.
		key := op
		for _, k := range d.Context {
			key += "\n" + string(t.Fixed[k])
		}
		fields, ok := read[key]
		if !ok {
			why := ""
			if !down {
				var err error
				if fields, why, err = s.describe(ctx, g, d, op, t.Fixed); err != nil && approvedDescriber {
					return nil, err
				}
				down = err != nil
			}
			if down || why != "" {
				// A read checked by the housekeeping read alone binds nothing it couldn't read, and gives the asker
				// none of the vendor's answer: only that it couldn't be checked.
				if !approvedDescriber {
					why = fmt.Sprintf("%s narrows %s to %s, but its fields couldn't be read with the app's own %s just now: nothing is bound by guess, so add %s again",
						name, t.Tool, op, d.Tool, name)
				}
				refused.add(&toolRefusal{Code: CodeCoachRequest, Tool: name, Msg: why})
				continue
			}
			read[key] = fields
		}
		// The marker planque writes into a write's fields is one of them too
		// (profileVendorSchema leaves it to this check).
		marker := ""
		if po, ok := profileOperation(activeProfile(g), name); ok && write && po.Marker != nil {
			marker = po.Marker.Field
		}
		refused.add(fieldsCheck(t, d, op, fields, marker))
	}
	return refused.refusal(), nil
}

// describe reads op's fields with d's tool, with g's token, in the account and mode
// the narrowed tool pins (fixed, d.Context), or g's own where it pins none, and puts the read on g's
// record. why is the vendor's refusal.
func (s *Server) describe(ctx context.Context, g *Grant, d describer, op string, fixed map[string]json.RawMessage) (fields map[string]*field, why string, err error) {
	in := map[string]json.RawMessage{}
	if slices.Contains(d.Context, stripeContext) {
		in = actsInOf(g)
	}
	for _, k := range d.Context {
		if v, ok := fixed[k]; ok {
			in[k] = v
		}
	}
	in[d.OpArg], _ = json.Marshal(op)
	args, _ := json.Marshal(in)
	res, err := s.lookThrough(ctx, g, d.Tool, args)
	if err != nil {
		return nil, "", fmt.Errorf("couldn't read %s's fields at %s: %w", op, serverOf(g), err)
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(res, &out); err != nil {
		return nil, "", fmt.Errorf("%s's description of %s isn't an MCP result: %w", serverOf(g), op, err)
	}
	var text strings.Builder
	for _, c := range out.Content {
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	g.event(s.now(), fmt.Sprintf("read %s's fields with %s at %s, to check the tools asked for", op, d.Tool, serverOf(g)))
	if out.IsError {
		return nil, fmt.Sprintf("%s doesn't describe %s: %s", serverOf(g), op, strings.TrimSpace(text.String())), nil
	}
	return parseFields(text.String()), "", nil
}

// lookThrough calls a vendor's own looking tool for planque itself, through g's sign-in, renewed once where the vendor says
// it ran out.
func (s *Server) lookThrough(ctx context.Context, g *Grant, tool string, args json.RawMessage) (json.RawMessage, error) {
	access, ver, err := s.accessToken(ctx, g, 0)
	if err != nil {
		return nil, err
	}
	res, err := s.callServed(ctx, g.Request.Server, access, tool, args)
	if errors.Is(err, mcp.ErrUnauthorized) {
		if access, _, err = s.accessToken(ctx, g, ver); err != nil {
			return nil, err
		}
		res, err = s.callServed(ctx, g.Request.Server, access, tool, args)
	}
	return res, err
}

// actsIn is the describer of a vendor tool that acts in one account, in one mode, and whether tool is one.
func actsIn(tool string) (describer, bool) {
	i := slices.IndexFunc(describers, func(d describer) bool {
		return slices.Contains(d.Context, stripeContext) && (slices.Contains(d.Reads, tool) || slices.Contains(d.Writes, tool))
	})
	if i < 0 {
		return describer{}, false
	}
	return describers[i], true
}

// knowsMode has g know whether its account is a test one or moves real money, where one of tools acts in it: a sign-in's mode
// is planque's to know, and nobody's to be asked. It's kept as the sign-in is made (signedInAccount); a connection from before
// that, or whose vendor named its account and not its mode, has it read here, once, with the vendor's own accounts tool through
// the sign-in, and kept. Never an asker's word. Where the read fails, or lists no one mode for it, it stays unknown and is read
// again the next time.
func (s *Server) knowsMode(ctx context.Context, g *Grant, tools []string) {
	if g.AccountLive != nil || g.Account == "" || s.MCP == nil || !ownSignIn(g) {
		return
	}
	i := slices.IndexFunc(tools, func(t string) bool { _, ok := actsIn(t); return ok })
	if i < 0 {
		return
	}
	d, _ := actsIn(tools[i])
	res, err := s.lookThrough(ctx, g, d.Accounts, json.RawMessage(`{}`))
	if err != nil {
		s.log().WarnContext(ctx, "the account's mode couldn't be read", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	accounts, _ := sessionAccounts(res)
	at := slices.IndexFunc(accounts, func(a sessionAccount) bool { return a.Context == g.Account })
	// One listed as both says neither.
	if at < 0 || slices.ContainsFunc(accounts, func(a sessionAccount) bool { return a.Context == g.Account && a.Live != accounts[at].Live }) {
		s.log().WarnContext(ctx, "the vendor lists no mode for the connection's account", slog.String("grant", g.ID))
		return
	}
	learn := func(g *Grant) {
		g.AccountLive, g.AccountName = &accounts[at].Live, cmp.Or(g.AccountName, accounts[at].Name)
		g.event(s.now(), "read whether the connection's account is a test one, with "+d.Accounts+" at "+serverOf(g))
	}
	learn(g)
	// Kept by itself, on the record as it's stored: what's being asked of g may still be refused. One changed meanwhile is read
	// again the next time.
	kept, err := s.loadGrant(ctx, g.Tenant, g.ID)
	if err != nil || kept.ver != g.ver {
		return
	}
	learn(kept)
	if err := s.saveGrant(ctx, kept); err != nil {
		s.log().WarnContext(ctx, "the account's mode was read and not kept", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	g.ver = kept.ver
}

// fieldsHold checks g's i-th tool, once, when it is a narrowed tool not yet
// checked: against its operation's fields, read with its describing tool, as
// adding it is checked now, through g's sign-in whether or not the owner
// approved that tool (operationsCheck), so a wrong field is refused
// before anything is sent, naming the one to use, and never remapped: the
// Card stays as signed. A describing tool that can't be read, or doesn't
// describe the operation, refuses the call, and so does an account whose
// mode can't be read (knowsMode). It returns the refusal's code
// and reason, or "". A tool that holds is marked so; that mark failing to
// save only means it is checked again next time.
func (s *Server) fieldsHold(ctx context.Context, g *Grant, i int) (code, why string) {
	t := g.Tools[i]
	if _, _, _, ok := narrowedTo(t.ToolRequest); !ok || t.FieldsChecked {
		return "", ""
	}
	s.knowsMode(ctx, g, []string{t.Tool})
	// One that acts in an account whose mode is still unread isn't sent by guess, whoever fixed the mode it names (pinAccount
	// refuses it so at a request).
	if _, ok := actsIn(t.Tool); ok && g.AccountLive == nil && g.Account != "" && ownSignIn(g) {
		return CodeDefinitionUnread, modeUnread(g, t.Name)
	}
	approved := make([]ToolRequest, len(g.Tools))
	for j, gt := range g.Tools {
		approved[j] = gt.ToolRequest
	}
	refused, err := s.operationsCheck(ctx, g, approved, []ToolRequest{t.ToolRequest})
	// The vendor ended the sign-in: that's what the owner fixes, by signing
	// in again, not the tool's fields.
	if out := (signedOutError{}); errors.As(err, &out) {
		return CodeSignedOut, out.Error()
	}
	if err != nil {
		s.log().WarnContext(ctx, "fields unread; refusing", slog.String("grant", g.ID), slog.String("tool", t.Name), logerr.Err(err))
		return CodeDefinitionUnread, "planque couldn't read the operation's fields to check " + t.Name
	}
	if refused != nil {
		return CodeDefinitionInvalid, t.Name + " needs changing: " + refused.Msg
	}
	g.Tools[i].FieldsChecked = true
	if err := s.saveGrant(ctx, g); err != nil {
		s.log().WarnContext(ctx, "fields checked; mark not saved", slog.String("grant", g.ID), slog.String("tool", t.Name), logerr.Err(err))
	}
	return "", ""
}

// serverDescribers are the describing tools a server's first request gets as
// setup reads with its sign-in: Stripe's own server's, and a server the
// deployment names in DescriberServers (the Eval's vendor, which serves
// Stripe's tools on a host we run); none for any other.
func (s *Server) serverDescribers(server string) []string {
	if sameServer(server, stripeServer) {
		var out []string
		for _, d := range describers {
			out = append(out, d.Tool)
		}
		return out
	}
	for configured, tools := range s.DescriberServers {
		if sameServer(server, configured) {
			return slices.Clone(tools)
		}
	}
	return nil
}

// DecodeDescriberServers reads PLANQUE_DESCRIBER_SERVERS: a JSON object from
// an HTTPS server, as its first request names it, to the describing tools it
// gets with its sign-in, each one planque knows (stripe_api_details). Stripe's
// own server needs no entry. Anything else refuses the whole setting at start.
func DecodeDescriberServers(raw []byte) (map[string][]string, error) {
	var m map[string][]string
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	bad := fmt.Errorf("PLANQUE_DESCRIBER_SERVERS must map at most %d HTTPS servers to describing tools planque knows", maxDescriberServers)
	if dec.Decode(&m) != nil || dec.Decode(new(any)) != io.EOF || len(m) == 0 || len(m) > maxDescriberServers {
		return nil, bad
	}
	for server, tools := range m {
		u, err := url.Parse(server)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || len(tools) == 0 {
			return nil, bad
		}
		for _, t := range tools {
			if !slices.ContainsFunc(describers, func(d describer) bool { return d.Tool == t }) {
				return nil, bad
			}
		}
	}
	return m, nil
}

// maxDescriberServers bounds the setting: a few test vendors, not a directory.
const maxDescriberServers = 10

// pinAccount pins what a narrowed tool acts in (d.Context: the account and
// whether it's its test or its live side) to the grant's own, when the tool
// leaves it open: left open, the taf looks the account up on every
// message, and Coach can forget it (an Eval run). It
// happens before the owner's words and digest are made, so the owner signs
// what's pinned, and it only ever narrows. It returns the tools held to
// it, for a read through the sign-in, and what to refuse, or nil: a grant that
// doesn't cover exactly one account, or whose mode couldn't be read
// (knowsMode), has nothing to pin, which is said once,
// and a tool that names another account or mode than the grant's is never taken.
func pinAccount(g *Grant, tools []ToolRequest) (held []ToolRequest, refused *toolRefusal) {
	var wrong faults
	one, said := strings.HasPrefix(g.Account, "acct_"), false
	for i := range tools {
		d, _, _, ok := narrowedTo(tools[i])
		if !ok || !slices.Contains(d.Context, stripeContext) {
			held = append(held, tools[i])
			continue
		}
		name := refTool(tools[i])
		if !one {
			if !said {
				said = true
				wrong.add(&toolRefusal{Tool: name, Msg: name + " acts in one Stripe account, and this connection doesn't cover exactly one: ask the owner to sign in to the one account the taf uses, then add it"})
			}
			continue
		}
		fits := true
		if given, ok := tools[i].Fixed[stripeContext]; ok && !isAccountOf(g, given) {
			fits = false
			wrong.add(&toolRefusal{Tool: name, Field: stripeContext, Want: "no " + stripeContext,
				Msg: name + " names another account than this connection's (" + g.Account + "): leave stripe_context out, and planque pins the connection's own"})
		}
		if given, ok := tools[i].Fixed[stripeLivemode]; ok && g.AccountLive != nil && !isModeOf(g, given) {
			fits = false
			wrong.add(&toolRefusal{Tool: name, Field: stripeLivemode, Want: "no " + stripeLivemode,
				Msg: name + " names another mode than this connection's, which is " + signInMode(g) + ": leave livemode out, and planque pins the connection's own. Nobody is asked which"})
		}
		if !fits {
			continue
		}
		if g.AccountLive == nil {
			if !said {
				said = true
				wrong.add(&toolRefusal{Tool: name, Field: stripeLivemode, Want: "no " + stripeLivemode,
					Msg: modeUnread(g, name) + ", so ask again. It's planque's to read, and nobody's to be asked"})
			}
			continue
		}
		fixed := maps.Clone(tools[i].Fixed)
		maps.Copy(fixed, actsInOf(g))
		tools[i].Fixed = fixed
		held = append(held, tools[i])
	}
	return held, wrong.refusal()
}

// modeUnread says that tool can't be asked for or sent, since nobody could read whether g's account is a test one.
func modeUnread(g *Grant, tool string) string {
	return tool + " acts in this connection's account, and whether that's a test one couldn't be read from " + serverOf(g) + " just now: nothing is asked or sent by guess"
}

// actsInOf is what a tool of g that acts in one account is given for it: the account, and its mode once that's known.
func actsInOf(g *Grant) map[string]json.RawMessage {
	own := map[string]json.RawMessage{}
	if strings.HasPrefix(g.Account, "acct_") {
		own[stripeContext], _ = json.Marshal(g.Account)
	}
	if g.AccountLive != nil {
		own[stripeLivemode], _ = json.Marshal(*g.AccountLive)
	}
	return own
}

// isAccountOf and isModeOf say that a value a tool or a call gives is g's own account, or its mode.
func isAccountOf(g *Grant, given json.RawMessage) bool {
	var account string
	return json.Unmarshal(given, &account) == nil && account == g.Account
}

func isModeOf(g *Grant, given json.RawMessage) bool {
	var live *bool
	return json.Unmarshal(given, &live) == nil && live != nil && *live == *g.AccountLive
}

// callAccount holds a call to a vendor tool that acts in one account
// (d.Context's stripe_context, and its livemode) to the connection's own, whatever the grant
// or the taf put in it: defence in depth for a grant whose first request
// was asked before the owner signed in, when no account could be pinned.
// A missing account or mode is the connection's;
// another is refused, and so is any call on a connection that doesn't cover
// exactly one account. A tool whose first call was checked (fieldsHold) goes
// with the mode its owner signed, or with none, where the mode isn't known. It returns the arguments to send, or why not.
func callAccount(g *Grant, tool string, args json.RawMessage) (json.RawMessage, string, string) {
	if _, ok := actsIn(tool); !ok {
		return args, "", ""
	}
	if !strings.HasPrefix(g.Account, "acct_") {
		return nil, CodeAccountUnclear, tool + " acts in one Stripe account, and this connection doesn't cover exactly one: the owner signs in again to the one account the taf uses"
	}
	var in map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(args))
	dec.UseNumber()
	if dec.Decode(&in) != nil || in == nil {
		return nil, CodeBadArguments, tool + "'s arguments aren't an object"
	}
	if given, ok := in[stripeContext]; ok && !isAccountOf(g, given) {
		return nil, CodeArgumentsRefused, tool + " names another account than this connection's (" + g.Account + ")"
	}
	if given, ok := in[stripeLivemode]; ok && g.AccountLive != nil && !isModeOf(g, given) {
		return nil, CodeArgumentsRefused, tool + " names another mode than this connection's, which is " + signInMode(g)
	}
	// A reviewed read never asks Stripe to expand a linked object, whatever
	// reached the call (stripeExpandHeld): planque doesn't expand a Stripe
	// read.
	if tool == stripeRead {
		if why := callExpands(in); why != "" {
			return nil, CodeArgumentsRefused, why
		}
	}
	// What's sent is always the decoded object, never the bytes as they
	// came: a key given twice is sent once, as checked, whichever one
	// another program's parser would have taken.
	maps.Copy(in, actsInOf(g))
	out, err := json.Marshal(in)
	if err != nil {
		return nil, CodeBadArguments, tool + "'s arguments couldn't be sent"
	}
	return out, "", ""
}

// callExpands says why a Stripe read's call is refused for an expand key in
// its operation's fields, or "". The account read is left out, as in
// stripeExpandHeld: it reads the owner's own account.
func callExpands(in map[string]json.RawMessage) string {
	var op string
	if json.Unmarshal(in[stripeOperation], &op) == nil && op == stripeGetAccount {
		return ""
	}
	raw, ok := in[narrowedParams]
	if !ok {
		return ""
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(raw, &params) != nil {
		return stripeRead + "'s " + narrowedParams + " aren't an object"
	}
	for k := range params {
		if k == stripeExpand || strings.HasPrefix(k, stripeExpand+"[") {
			return "planque doesn't expand a Stripe read: leave " + stripeExpand + " out"
		}
	}
	return ""
}

// ownSignIn says g is a sign-in to the vendor's own server: the connection its describing tool is read through.
// A managed app's (a provider's tools), a key's (its API description) and a browser's aren't.
func ownSignIn(g *Grant) bool {
	return g.Request.Connector == nil && g.Request.API == nil && g.Request.Kind != KindBrowser
}
