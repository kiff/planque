package planque

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/kiff/cloud/contract"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
)

// kiffConnection is t as KIFF's gateway registers it: relayed to g, with
// transport as the gateway's credential, and app as the app it belongs to.
func kiffConnection(g *Grant, t GrantedTool, transport, app string) kiff.Connection {
	return kiff.Connection{FixedArgs: t.kiffFixedJSON(), Name: t.Name, Title: t.Title, URL: g.Audience, Tool: t.Name,
		Description: t.Description, AmountArg: t.AmountArg, AmountUnit: t.AmountUnit, AmountScale: t.AmountScale,
		AmountPath: t.AmountPath, AmountFormat: t.AmountFormat, ResourcePath: t.ResourcePath,
		IdempotencyArg: IdempotencyArg, ReadOnly: t.ReadOnly, Mode: "relay", Audience: g.Audience, Credential: transport,
		ResourceArg: cmp.Or(t.ResourceArg, t.schemaResource(), t.replyRecord()), UnitLookup: t.UnitLookup, AmountLookup: t.AmountLookup, RecipientLookup: t.RecipientLookup, VendorTool: vendorToolOf(t),
		App: app, DestructiveHint: t.DestructiveHint, VendorPins: toolPins(g, t), DraftFixed: t.DraftFixed, VendorArgs: sendsAsNamed(g, t)}
}

// kiffConnection is kiffConnection with g's app, and its name for people.
func (s *Server) kiffConnection(g *Grant, t GrantedTool, transport string) kiff.Connection {
	c := kiffConnection(g, t, transport, s.appSlug(g))
	c.AppName = s.signedAppName(g)
	return c
}

// schemaResource is the argument a money tool acts on, read from the vendor's own schema, for a request that named
// none: the tool's one required string argument, other than its amount and planque's idempotency key, that the
// schema marks as a reference to a record (idLike; Stripe's create_refund: charge, "the id of the charge"). A
// free-text field (a reason, a note) is never one: keyed on it, each new wording would count apart. KIFF keys a per-item count on it (one refund per payment), so that count rests on the
// vendor's schema, not on the asking agent's writing. It goes to KIFF only; the request the owner signed is unchanged.
// "" for a tool that moves no money, one whose request named a resource, a narrowed one (its arguments are planque's,
// and checkNarrowing holds them), and a schema with no such argument or more than one: nothing is guessed.
func (t GrantedTool) schemaResource() string {
	if t.AmountArg == "" || t.ResourceArg != "" || t.ResourcePath != "" || t.narrowed() {
		return ""
	}
	found := ""
	for _, name := range requiredArgs(t.InputSchema) {
		if name == t.AmountArg || name == IdempotencyArg || argType(t.InputSchema, name) != "string" || !idLike(t.InputSchema, name) {
			continue
		}
		if found != "" {
			return ""
		}
		found = name
	}
	if !toolName.MatchString(found) {
		return ""
	}
	return found
}

// recordNouns are the records a reply answers to the one person who wrote it, by an argument's own name: a ticket or
// a case. Never a destination (a user, a channel, a contact, a chat, a room, a conversation, which in a chat app is
// the channel). Never a record whose reply may publish or post where others read it (a post, a review, a comment, an
// issue on a public repository, a message or a thread in a channel): its record binds who is answered but not who
// reads it, and whether it stays private is the app's to say, not the noun's, so such a reply asks.
var recordNouns = []string{"ticket", "case"}

// replyRecord is the record a reply answers, read from the vendor's own schema, for a request that named no
// resource: a tool whose name is a reply (as KIFF reads one: reply_ first, after an app's prefix, or last), that
// takes no argument that may carry an address (contract.AddressArg), and whose one required string argument names a
// record by its own words (a record noun, with a trailing _id or Id: ticket, thread_id, messageId). An id alone
// (user_id, channel_id, contactId) is never one: it may name where the reply goes. KIFF counts such a reply on its Card's opening only when it
// knows the record it answers, so who it reaches is that record's, never something the agent writes. "" for
// anything else, and for a money tool (schemaResource), a narrowed one, or a schema with no such argument or more
// than one: nothing is guessed.
func (t GrantedTool) replyRecord() string {
	if t.AmountArg != "" || t.ResourceArg != "" || t.ResourcePath != "" || t.narrowed() || !replyName(vendorToolOf(t)) {
		return ""
	}
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(t.InputSchema, &s) != nil {
		return ""
	}
	for n, raw := range s.Properties {
		if contract.AddressArg(n, raw) {
			return ""
		}
	}
	found := ""
	for _, name := range requiredArgs(t.InputSchema) {
		if name == IdempotencyArg || argType(t.InputSchema, name) != "string" || !recordNoun(name) {
			continue
		}
		if found != "" {
			return ""
		}
		found = name
	}
	if !toolName.MatchString(found) {
		return ""
	}
	return found
}

// replyName says whether a tool's name is a reply, as KIFF's gateway reads one (replyVerb): its words, camelCase
// split, with reply_ first, after an app's prefix, or last.
func replyName(name string) bool {
	n := strings.ToLower(snakeWords(name))
	return strings.HasPrefix(n, "reply_") || strings.Contains(n, "_reply_") || strings.HasSuffix(n, "_reply")
}

// snakeWords is a camelCase name as its words joined by underscores (replyToTicket: reply_to_ticket); any other name
// as it is.
func snakeWords(name string) string {
	if strings.ContainsRune(name, '_') || strings.ToLower(name) == name {
		return name
	}
	var b strings.Builder
	for i, r := range name {
		if unicode.IsUpper(r) && i > 0 {
			b.WriteByte('_')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// recordNoun says whether an argument's name is a record a reply answers: one of recordNouns, alone or as its last
// word, once a trailing id is taken off (ticket, ticket_id, ticketId, support_case_id).
func recordNoun(name string) bool {
	n := strings.TrimSuffix(strings.ToLower(snakeWords(name)), "_id")
	for _, w := range recordNouns {
		if n == w || strings.HasSuffix(n, "_"+w) {
			return true
		}
	}
	return false
}

// recordIDWords is a description that opens by calling its argument a record's id ("The id of the charge…", "ID of
// the payment", "The charge's identifier", "Unique identifier for…"): anchored at its start, so a free-text field that
// mentions an id in passing ("Why the refund is made; quote the order id") is never one.
var recordIDWords = regexp.MustCompile(`(?i)^\s*(the\s+)?(unique\s+)?([\w-]+'s\s+)?(id|identifier)\b`)

// idLike says the vendor's schema marks the argument name as a reference to a record: it's named id, or ends in
// _id or Id; or the schema gives it the uuid format; or its own description opens by calling it an id. A field's shape alone
// says nothing of a record (a date-time, an email, a length-limited reason, a currency's pattern), and a free-text
// field (a reason, a note) is none of these, so a money count is never keyed on either.
func idLike(schema json.RawMessage, name string) bool {
	if name == "id" || strings.HasSuffix(strings.ToLower(name), "_id") || (len(name) > 2 && strings.HasSuffix(name, "Id")) {
		return true
	}
	var s struct {
		Properties map[string]struct {
			Format      string `json:"format"`
			Pattern     string `json:"pattern"`
			Description string `json:"description"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return false
	}
	p, ok := s.Properties[name]
	return ok && (strings.EqualFold(p.Format, "uuid") || recordIDWords.MatchString(p.Description))
}

// vendorToolOf is t's own name at its vendor, as KIFF classes it (K4): a
// managed app's tool by its provider's name (OUTLOOK_QUERY_EMAILS), never
// the alias planque keeps it under (connector_…), which no class rule or
// table knows, so every such tool was classed unknown and closed; any other
// tool by its name at the vendor's server. The name KIFF calls (Name, Tool)
// doesn't change.
func vendorToolOf(t GrantedTool) string {
	if t.Connector != nil && t.Connector.Slug != "" {
		return t.Connector.Slug
	}
	return t.Tool
}

// appSlug is the app g's tools belong to, as KIFF's class tables name it (K4):
// Stripe's own server, or its entry, by its name; a
// managed app by its toolkit; a reviewed catalog entry by its vendor; the
// Eval's fake desk by EvalDeskApp (evalDesk) and its fake managed connector's
// desk by EvalConnectDeskApp (evalConnectDesk). A lowercase slug, or "" when
// planque can't name the app.
func (s *Server) appSlug(g *Grant) string {
	if s.evalDesk(g) {
		return EvalDeskApp
	}
	if s.evalConnectDesk(g) {
		return EvalConnectDeskApp
	}
	name := grantVendor(g, entryOf(g))
	if name == "" && g.Request.Connector != nil {
		name = g.Request.Connector.Toolkit
	}
	if name == "" {
		name = s.entryVendor(entryOf(g))
	}
	// The Eval's apps are evalDesk's and evalConnectDesk's alone: a toolkit or
	// vendor that spells one is no app.
	if slug := slugOf(name); slug != EvalDeskApp && slug != EvalConnectDeskApp {
		return slug
	}
	return ""
}

// signedAppName is the app g's tools belong to as its people know it, for the
// lines somebody signs: the reviewed name of the vendor's own server, the name the
// connection provider lists the app by, or the catalog entry's. "" when none of
// them says one: never a server's own word (appName), nor the asking agent's.
func (s *Server) signedAppName(g *Grant) string {
	name := grantVendor(g, entryOf(g))
	if name == "" && g.Request.Connector != nil {
		name = g.Request.Connector.Title
	}
	return safeLine(cmp.Or(name, s.entryVendor(entryOf(g))))
}

// signedApp is signedAppName, and where nothing of ours names the app, where it is: its server's host, the address of its
// API or the app's id at the connection provider, which nobody words.
func (s *Server) signedApp(g *Grant) string {
	at := serverOf(g)
	switch {
	case g.Request.Connector != nil:
		at = g.Request.Connector.Toolkit
	case g.Request.API != nil:
		at = hostOf(g.Request.API.Base)
	}
	return cmp.Or(s.signedAppName(g), at)
}

// slugOf is name as a lowercase slug ("Google Sheets" is "google-sheets"),
// or "" when it holds anything but letters, digits, spaces, dashes and
// underscores.
func slugOf(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.NewReplacer(" ", "-", "_", "-").Replace(s)
	if s == "" || len(s) > 64 || s[0] == '-' {
		return ""
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
			return ""
		}
	}
	return s
}

// declares says g's tools are declared to KIFF when it's asked for: a key
// grant asked with its tools, waiting for the owner's key. Its tools come
// from the API description pinned at the request, so they are known before
// the key; a sign-in's come from the vendor only once signed in.
func declares(g *Grant) bool {
	return g.Request.Kind == KindAPIKey && g.Request.API != nil && g.Status == StatusPending && !g.SignedIn &&
		g.TokenOf == "" && g.Connected == nil && len(g.Request.Tools) > 0 && !g.Declared
}

// declare registers a key grant's tools in KIFF as soon as it's asked for,
// so Coach can draft the taf's Card over them and the owner signs the key
// and the Card together. Declared isn't usable: the relay refuses every call
// until the key is in and the grant connects, and the same registration
// then serves it, its credential unchanged. A declaration that fails leaves
// the request as it was, with nothing in KIFF: it connects as before, once
// the key is given.
//
// refused is set when KIFF turned a tool down for what it is (a 4xx): the
// key would meet the same refusal after the owner gave it, so the request
// ends here instead, failed with KIFF's words, and nothing is left in KIFF.
func (s *Server) declare(ctx context.Context, g *Grant) (refused string) {
	if !declares(g) {
		return ""
	}
	note := func(why string) {
		g.event(s.now(), "its tools weren't declared to KIFF before the key: "+why+"; they're registered once the key is given")
		if err := s.saveGrant(ctx, g); err != nil {
			s.log().WarnContext(ctx, "declare: the grant's record wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		}
	}
	listed, _, err := s.vendorTools(ctx, g, "")
	if err != nil {
		note("its API description couldn't be read: " + err.Error())
		return ""
	}
	var tools []GrantedTool
	for _, t := range g.Request.Tools {
		gt, why := granted(g, t, listed, s.requestRead(ctx, g, t, listed))
		if why != "" {
			note(why)
			return ""
		}
		tools = append(tools, gt)
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		note("the KIFF connector key could not be opened")
		return ""
	}
	transport := oauth.Random(32)
	sum := sha256.Sum256([]byte(transport))
	// Saved as declared first, so the relay answers KIFF's probe while the
	// tools are registered.
	g.Tools, g.Transport, g.Declared = tools, hex.EncodeToString(sum[:]), true
	if err := s.saveGrant(ctx, g); err != nil {
		g.Tools, g.Transport, g.Declared = nil, "", false
		s.log().WarnContext(ctx, "declare: the grant wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		return ""
	}
	var done, titles []string
	for _, t := range tools {
		if err := s.KIFF.Connect(ctx, key, s.kiffConnection(g, t, transport)); err != nil {
			for _, name := range done {
				_ = s.KIFF.Disconnect(ctx, key, name)
			}
			g.Tools, g.Transport, g.Declared = nil, "", false
			if a := (*kiff.Answered)(nil); errors.As(err, &a) && a.Refused() {
				why := "KIFF won't take " + t.Name + ": " + a.Msg
				if err := s.failGrant(ctx, g, why); err != nil && err.Error() != why {
					s.log().WarnContext(ctx, "declare: the refused grant wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
				}
				return why
			}
			note("KIFF did not register " + t.Name + ": " + err.Error())
			return ""
		}
		done = append(done, t.Name)
		titles = append(titles, toolTitle(t.ToolRequest, CatalogTool{Name: t.Tool, Title: t.Title}))
	}
	g.event(s.now(), "Declared in KIFF, waiting for the key: "+strings.Join(titles, ", ")+"; nothing is usable until the key is given")
	if err := s.saveGrant(ctx, g); err != nil {
		s.log().WarnContext(ctx, "declare: the grant's record wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
	}
	return ""
}

// undeclare takes a request's declared tools out of KIFF, when it ends
// before its key: nothing can be drafted over a request that's gone. An
// error leaves g as it was, for the next sweep or read to try again.
func (s *Server) undeclare(ctx context.Context, g *Grant) error {
	if !g.Declared || len(g.Tools) == 0 {
		g.Declared = false
		return nil
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		return fmt.Errorf("open the KIFF connector key to take the declared tools out: %w", err)
	}
	for _, t := range g.Tools {
		if err := s.KIFF.Disconnect(ctx, key, t.Name); err != nil {
			return fmt.Errorf("KIFF kept the declared %s: %w", t.Name, err)
		}
	}
	g.Tools, g.Transport, g.Declared = nil, "", false
	return nil
}

// connectDeclared connects a grant whose tools were declared at its
// request, once the owner gave the key: the tools are in KIFF already, with
// the credential the relay checks, so they only become usable. The
// approved profile and Setup's reads are applied as for any connection; if
// the profile fails, the declared tools go too, and the key is deleted.
func (s *Server) connectDeclared(ctx context.Context, g *Grant) error {
	// Connecting until the approved profile is in KIFF too (Registering).
	g.Status, g.HeldUntil, g.Declared, g.Registering, g.RegisterBy = StatusConnected, time.Time{}, false, true, s.now().Add(registerTTL).UTC()
	if err := s.saveGrant(ctx, g); err != nil {
		g.Status, g.Declared, g.Registering, g.RegisterBy = StatusPending, true, false, time.Time{}
		return err
	}
	var names, titles []string
	for _, t := range g.Tools {
		names = append(names, t.Name)
		titles = append(titles, toolTitle(t.ToolRequest, CatalogTool{Name: t.Tool, Title: t.Title}))
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		return s.undo(ctx, g, names, "the KIFF connector key could not be opened")
	}
	if err := s.applyProfile(ctx, key, g); err != nil {
		return s.undo(ctx, g, names, "KIFF did not apply the approved profile: "+err.Error())
	}
	g.event(s.now(), "Connected in KIFF: "+strings.Join(titles, ", ")+" (declared at the request)")
	s.setupReads(ctx, key, g)
	g.Registering, g.RegisterBy = false, time.Time{}
	return s.saveGrant(ctx, g)
}

// declareAddition registers the tools added to a connected grant in KIFF
// while the addition waits for the owner's approval, so the taf's Card can be
// drafted over them and signed with that approval (tools_and_cards). They get
// a transport credential of their own, as any addition does, and stay
// unusable: the relay lists them and refuses every call until approved. A
// declaration that fails leaves the addition as it was, with nothing in KIFF:
// it's registered once approved, as before.
func (s *Server) declareAddition(ctx context.Context, g *Grant) {
	if g.Status != StatusPending || g.Connected == nil || len(g.Pending) > 0 || len(g.Request.Tools) <= len(g.Connected) {
		return
	}
	note := func(why string) {
		g.event(s.now(), "the added tools weren't declared to KIFF before the approval: "+why+"; they're registered once approved")
		if err := s.saveGrant(ctx, g); err != nil {
			s.log().WarnContext(ctx, "declare addition: the grant's record wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		}
	}
	listed, _, why := s.signedInTools(ctx, g)
	if why != "" {
		note(why)
		return
	}
	var added []GrantedTool
	for _, t := range g.Request.Tools[len(g.Connected):] {
		gt, why := granted(g, t, listed, s.requestRead(ctx, g, t, listed))
		if why != "" {
			note(why)
			return
		}
		added = append(added, gt)
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		note("the KIFF connector key could not be opened")
		return
	}
	transport := oauth.Random(32)
	sum := sha256.Sum256([]byte(transport))
	// Saved first, so the relay answers KIFF's probe while they're registered.
	g.Pending, g.PendingTransport = added, hex.EncodeToString(sum[:])
	if err := s.saveGrant(ctx, g); err != nil {
		g.Pending, g.PendingTransport = nil, ""
		s.log().WarnContext(ctx, "declare addition: the grant wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	var done, titles []string
	for _, t := range added {
		if err := s.KIFF.Connect(ctx, key, s.kiffConnection(g, t, transport)); err != nil {
			for _, name := range done {
				_ = s.KIFF.Disconnect(ctx, key, name)
			}
			g.Pending, g.PendingTransport = nil, ""
			note("KIFF did not register " + t.Name + ": " + err.Error())
			return
		}
		done = append(done, t.Name)
		titles = append(titles, toolTitle(t.ToolRequest, CatalogTool{Name: t.Tool, Title: t.Title}))
	}
	g.event(s.now(), "Declared in KIFF, waiting for the owner's approval: "+strings.Join(titles, ", ")+"; nothing is usable until approved")
	if err := s.saveGrant(ctx, g); err != nil {
		s.log().WarnContext(ctx, "declare addition: the grant's record wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// undeclareAddition takes an addition's declared tools out of KIFF when it
// ends unapproved: past its day, or replaced by another. No Card can then be
// signed over tools nobody approved. A tool the grant has connected stays. An
// error leaves g as it was, for the next sweep or read to try again.
func (s *Server) undeclareAddition(ctx context.Context, g *Grant) error {
	if len(g.Pending) == 0 {
		g.PendingTransport = ""
		return nil
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		return fmt.Errorf("open the KIFF connector key to take the declared tools out: %w", err)
	}
	for _, t := range g.Pending {
		if slices.ContainsFunc(g.Tools, func(h GrantedTool) bool { return h.Name == t.Name }) {
			continue
		}
		if err := s.KIFF.Disconnect(ctx, key, t.Name); err != nil {
			return fmt.Errorf("KIFF kept the declared %s: %w", t.Name, err)
		}
	}
	g.Pending, g.PendingTransport = nil, ""
	return nil
}

// sameNames says the declared tools are, by name and in order, the ones the
// addition asks for: what was declared is what the owner approves.
func sameNames(declared []GrantedTool, asked []ToolRequest) bool {
	if len(declared) != len(asked) {
		return false
	}
	for i := range declared {
		if declared[i].Name != asked[i].Name {
			return false
		}
	}
	return true
}

// toolNamesOf are the tools' names in KIFF.
func toolNamesOf(tools []GrantedTool) []string {
	out := make([]string, 0, len(tools))
	for _, t := range tools {
		out = append(out, t.Name)
	}
	return out
}

// signedInTools lists the vendor's tools with g's sign-in (or key, or the
// provider's connection), to declare what g asks for; why says why they
// couldn't be listed.
func (s *Server) signedInTools(ctx context.Context, g *Grant) ([]mcpTool, mcp.Server, string) {
	listed, server, err := s.signedInVendorTools(ctx, g)
	if errors.Is(err, errTokenUnusable) {
		return nil, mcp.Server{}, "the sign-in couldn't be used to list the tools: " + err.Error()
	} else if err != nil {
		return nil, mcp.Server{}, "the tools couldn't be listed: " + err.Error()
	}
	return listed, server, ""
}

// errTokenUnusable wraps why a held sign-in gave no token to list with.
var errTokenUnusable = errors.New("no usable token")

// signedInVendorTools lists g's vendor tools with its held sign-in, as the
// relay calls with it: the access token is refreshed when it has expired,
// and once more when the vendor refuses it, so a sign-in confirmed an hour
// ago (an access token can last less) still lists. A refresh the vendor
// refuses signs the grant out, as a call's would. A provider's, a key's or
// the hosted browser's tools need no token here.
func (s *Server) signedInVendorTools(ctx context.Context, g *Grant) ([]mcpTool, mcp.Server, error) {
	if g.Request.Connector != nil || g.Request.API != nil || g.Request.Kind == KindBrowser {
		return s.vendorTools(ctx, g, "")
	}
	access, ver, err := s.accessToken(ctx, g, 0)
	if err != nil {
		return nil, mcp.Server{}, fmt.Errorf("%w: %v", errTokenUnusable, err)
	}
	listed, server, err := s.vendorTools(ctx, g, access)
	if errors.Is(err, mcp.ErrUnauthorized) {
		if access, _, err = s.accessToken(ctx, g, ver); err != nil {
			return nil, mcp.Server{}, fmt.Errorf("%w: %v", errTokenUnusable, err)
		}
		listed, server, err = s.vendorTools(ctx, g, access)
	}
	return listed, server, err
}

// declaresFirst says g's first tools are declared to KIFF while they wait:
// a grant signed in (or given its key) with nothing connected yet, whose
// tools are set and wait for the owner's approval. Its catalog is read, so
// its tools are known, and the taf's Card can be drafted over them and
// signed with that approval (tools_and_cards), as for a key grant. A grant
// on another's sign-in holds it, so it's declared the same way.
func declaresFirst(g *Grant) bool {
	return g.Status == StatusPending && g.SignedIn && g.Connected == nil && !g.Declared && len(g.Request.Tools) > 0 &&
		g.Request.Kind != KindBrowser
}

// waitsForAPhone is what an agent hears of tools it set on an account that has no key in KIFF yet: what's missing, and who
// brings it.
const waitsForAPhone = "Set, and they wait: this account is set up when its person opens tafs on the phone they approve with, once. Say that to them. " +
	"Nothing else is missing: don't set the tools again, and draft the Card once they have."

// declareWaiting declares the first tools that wait on an account which has just been set up: they couldn't be before, for want
// of its key (declareFirst), and nobody else comes back for them.
func (s *Server) declareWaiting(ctx context.Context, tenant string) {
	// The device whose request brought the key may stop waiting: what waited is declared all the same.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
	defer cancel()
	items, err := s.KV.Query(ctx, tenantPK(tenant), "GRANT#")
	if err != nil {
		s.log().WarnContext(ctx, "declare: what waits on an account just set up couldn't be read", slog.String("tenant", tenant), logerr.Err(err))
		return
	}
	for _, it := range items {
		// Twice at most: whoever set the tools may be writing the same grant.
		for range 2 {
			var seen Grant
			if json.Unmarshal(it.Doc, &seen) != nil {
				break
			}
			g, err := s.loadGrant(ctx, tenant, seen.ID)
			if err != nil || !declaresFirst(g) {
				break
			}
			s.declareFirst(ctx, g)
		}
	}
}

// declareFirst registers g's first tools in KIFF while they wait for the
// owner's approval. Declared isn't usable: the relay refuses every call
// until approved, and the same registration then serves the grant. A
// declaration that fails leaves g as it was, with nothing in KIFF: it's
// registered once approved, as before.
func (s *Server) declareFirst(ctx context.Context, g *Grant) {
	if !declaresFirst(g) {
		return
	}
	note := func(why string) {
		g.event(s.now(), "its tools weren't declared to KIFF before the approval: "+why+"; they're registered once approved")
		if err := s.saveGrant(ctx, g); err != nil {
			s.log().WarnContext(ctx, "declare: the grant's record wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		}
	}
	listed, server, why := s.signedInTools(ctx, g)
	if why != "" {
		note(why)
		return
	}
	var tools []GrantedTool
	for _, t := range g.Request.Tools {
		gt, why := granted(g, t, listed, s.requestRead(ctx, g, t, listed))
		if why != "" {
			note(why)
			return
		}
		tools = append(tools, gt)
	}
	key, err := s.connectorKey(ctx, g.Tenant)
	if err != nil {
		note("the KIFF connector key could not be opened")
		return
	}
	if n := s.serverVendorName(g, server); n != "" {
		g.VendorName = n
	}
	transport := oauth.Random(32)
	sum := sha256.Sum256([]byte(transport))
	g.Tools, g.Transport, g.Declared = tools, hex.EncodeToString(sum[:]), true
	if err := s.saveGrant(ctx, g); err != nil {
		g.Tools, g.Transport, g.Declared = nil, "", false
		s.log().WarnContext(ctx, "declare: the grant wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	var done, titles []string
	for _, t := range tools {
		if err := s.KIFF.Connect(ctx, key, s.kiffConnection(g, t, transport)); err != nil {
			for _, name := range done {
				_ = s.KIFF.Disconnect(ctx, key, name)
			}
			g.Tools, g.Transport, g.Declared = nil, "", false
			note("KIFF did not register " + t.Name + ": " + err.Error())
			return
		}
		done = append(done, t.Name)
		titles = append(titles, toolTitle(t.ToolRequest, CatalogTool{Name: t.Tool, Title: t.Title}))
	}
	g.event(s.now(), "Declared in KIFF, waiting for the owner's approval: "+strings.Join(titles, ", ")+"; nothing is usable until approved")
	if err := s.saveGrant(ctx, g); err != nil {
		s.log().WarnContext(ctx, "declare: the grant's record wasn't saved", slog.String("grant", g.ID), logerr.Err(err))
	}
}
