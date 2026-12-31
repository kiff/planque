package planque

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
	"net/http"
	"slices"
	"strings"
	"unicode"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/mcp"
	"github.com/kiff/planque/internal/oauth"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/rest"
	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// An API-key grant (kiff/planque#64) reaches a vendor that has a REST API
// and no MCP server. The grant names the vendor's published OpenAPI
// description; planque reads it once into a snapshot, which the owner
// approves by its digest and every call uses. The owner gives the key on
// their phone, straight to planque, with the approval: it is sealed like a
// sign-in's token, held as one (so adding tools needs no second key), never
// shown again, and deleted when the grant is disconnected.

// KindAPIKey is an API-key grant's kind.
const KindAPIKey = "api_key"

// KeyHeader carries the vendor's key to POST …/key. It's outside the signed
// body, which keeps only its SHA-256, so the approval kept as evidence never
// holds the key.
const KeyHeader = "Planque-Vendor-Key"

// snapshotChunk is how much of a compressed snapshot one record holds,
// under the table's item limit.
const snapshotChunk = 300 << 10

// saveSnapshot keeps a grant's snapshot, compressed, in as many records as
// it takes.
func (s *Server) saveSnapshot(ctx context.Context, tenant, grant string, snap *openapi.Snapshot) error {
	raw, err := json.Marshal(snap)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	b := buf.Bytes()
	for n := 0; len(b) > 0 || n == 0; n++ {
		part := b[:min(len(b), snapshotChunk)]
		b = b[len(part):]
		doc, _ := json.Marshal(map[string]any{"part": part, "last": len(b) == 0})
		if err := s.KV.Put(ctx, store.Item{PK: tenantPK(tenant), SK: skSnapshot(grant, n), Doc: doc, Ver: 1}, store.Cond{}); err != nil {
			return err
		}
	}
	return nil
}

// loadSnapshot is the snapshot a grant was asked for with.
func (s *Server) loadSnapshot(ctx context.Context, tenant, grant string) (*openapi.Snapshot, error) {
	var buf bytes.Buffer
	for n := 0; ; n++ {
		it, ok, err := s.KV.Get(ctx, tenantPK(tenant), skSnapshot(grant, n))
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("the grant's API description isn't kept")
		}
		var rec struct {
			Part []byte `json:"part"`
			Last bool   `json:"last"`
		}
		if err := json.Unmarshal(it.Doc, &rec); err != nil {
			return nil, err
		}
		buf.Write(rec.Part)
		if rec.Last {
			break
		}
	}
	zr, err := gzip.NewReader(&buf)
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, 64<<20))
	if err != nil {
		return nil, err
	}
	var snap openapi.Snapshot
	return &snap, json.Unmarshal(raw, &snap)
}

// dropSnapshot deletes a grant's snapshot records.
func (s *Server) dropSnapshot(ctx context.Context, tenant, grant string) {
	items, err := s.KV.Query(ctx, tenantPK(tenant), "SNAPSHOT#"+grant+"#")
	if err != nil {
		return
	}
	for _, it := range items {
		_, _, _ = s.KV.Delete(ctx, it.PK, it.SK)
	}
}

// apiAsk is what a grant request says about the API it calls.
type apiAsk struct {
	URL  string `json:"url"`
	Base string `json:"base"`
	// Bases, in a reviewed catalog entry alone, is the closed list of
	// regional addresses the owner picks one of (api.eu.example.com,
	// api.example.com), with Base left out.
	Bases      []string     `json:"bases,omitempty"`
	Auth       openapi.Auth `json:"auth"`
	Operations []string     `json:"operations,omitempty"`
	// Guide is the mark of the app's guide as the asking agent was sent it
	// (appGuide): the request is taken only with the guide in force.
	Guide string `json:"guide,omitempty"`
}

// readAPI reads the description an API-key grant names, and gives the grant's API and that description: whole, or of a big
// API the operations tools name. unread is why it can't be used, for the agent. Nothing is kept yet: the tools are held
// against it first (refused).
func (s *Server) readAPI(ctx context.Context, a apiAsk, tools []ToolRequest, expectedDigest ...string) (api *APIRequest, snap *openapi.Snapshot, unread *toolRefusal) {
	a.URL, a.Base = strings.TrimSpace(a.URL), strings.TrimSpace(a.Base)
	if len(a.Bases) > 0 || strings.Contains(a.Base, "{") {
		// A template or a list of regions belongs to a reviewed entry, resolved to one address before this.
		return nil, nil, inWords("api.base is one address: a template or a list of regions is for a catalog entry")
	}
	a.Auth.In, a.Auth.Name = strings.TrimSpace(a.Auth.In), strings.TrimSpace(a.Auth.Name)
	if a.URL == "" {
		return nil, nil, inWords("api.url is required: the vendor's OpenAPI description, in JSON or YAML")
	}
	var raw []byte
	var err error
	if a.URL == TelegramDescription {
		// A Telegram bot (kiff/planque#83): planque's own description of
		// the Bot API, its server and where the token goes.
		raw, a.Base, a.Auth, a.Operations = []byte(telegramAPI), s.telegramAPIBase(), telegramAuth, nil
	} else if raw, err = s.REST.Fetch(ctx, a.URL); err != nil {
		return nil, nil, inWords("Couldn't read the API description at " + rest.ShownURL(a.URL) + ": " + err.Error())
	}
	if len(expectedDigest) > 0 && expectedDigest[0] != "" {
		sum := sha256.Sum256(raw)
		if hex.EncodeToString(sum[:]) != expectedDigest[0] {
			return nil, nil, inWords("the vendor description changed since this catalog entry was reviewed")
		}
	}
	if len(a.Operations) > 0 {
		snap, err = openapi.ParseOperations(raw, a.Auth, a.Operations)
	} else {
		snap, err = openapi.Parse(raw, a.Auth)
		var rf *openapi.Refused
		if errors.As(err, &rf) && rf.TooMany && len(tools) > 0 && len(tools) <= openapi.MaxOperations {
			// A big API (Stripe's, GitHub's), asked for with the job's operations as describe named them: its
			// snapshot is those operations alone, as a selection would be. One it lacks is said by apiToolsCheck, with
			// what the description says of the others.
			names := make([]string, 0, len(tools))
			for _, t := range tools {
				if openapi.ToolName.MatchString(t.Tool) && !slices.Contains(names, t.Tool) {
					names = append(names, t.Tool)
				}
			}
			snap, err = openapi.ParseOperations(raw, a.Auth, names)
			if errors.As(err, &rf) && len(rf.Missing) > 0 && len(rf.Missing) < len(names) {
				snap, err = openapi.ParseOperations(raw, a.Auth, slices.DeleteFunc(names, func(n string) bool { return slices.Contains(rf.Missing, n) }))
			}
		}
	}
	if err != nil {
		if coded := keyRefusal(err); coded != nil {
			return nil, nil, coded
		}
		return nil, nil, inWords(err.Error())
	}
	if a.Base == "" && len(snap.Servers) > 0 {
		a.Base = snap.Servers[0]
	}
	if a.Base == "" && len(snap.Accounts) > 0 {
		return nil, nil, inWords("api.base is required: the API is at each account's own address (" + snap.Accounts[0] + "); ask the owner for theirs")
	}
	if a.Base == "" {
		return nil, nil, inWords("api.base is required: the description names no server")
	}
	if err := s.REST.CheckURL(a.Base); err != nil {
		return nil, nil, inWords("api.base: " + err.Error())
	}
	if len(snap.Accounts) > 0 && !slices.Contains(snap.Servers, strings.TrimRight(a.Base, "/")) && !openapi.OnAccountServer(snap.Accounts, a.Base) {
		// An account's address stays on the vendor's own server, or the key could go wherever a request names.
		return nil, nil, inWords("api.base is an account's own address, as " + snap.Accounts[0] + " with each part one word of letters, digits or dashes")
	}
	return &APIRequest{URL: a.URL, Digest: snap.Digest, Base: strings.TrimRight(a.Base, "/"), Auth: a.Auth,
		Operations: slices.Clone(a.Operations)}, snap, nil
}

// reuseAPI is the API of a new grant that uses from's key, and the description it's held to. from may hold only what its own
// job took of a big API. For any other operation the description is read again, as for a new key: at the address, for the
// server and with the place for the key that from's person approved, and what it says now is what this grant's person signs.
// One reviewed whole, or cut to a selection somebody signed, stays as it is.
func (s *Server) reuseAPI(ctx context.Context, tenant string, from *Grant, tools []ToolRequest) (api *APIRequest, snap *openapi.Snapshot, unread *toolRefusal, err error) {
	api = from.Request.API
	if snap, err = s.loadSnapshot(ctx, tenant, from.ID); err != nil {
		return nil, nil, nil, err
	}
	lacks := slices.ContainsFunc(tools, func(t ToolRequest) bool { return operationOf(snap, t.Tool) < 0 })
	if !lacks || !readsAgain(from) {
		return api, snap, nil, nil
	}
	api, snap, unread = s.apiNow(ctx, from, tools)
	return api, snap, unread, nil
}

// readsAgain says g's description may be read again for more of its operations: nobody reviewed it whole or signed a selection.
func readsAgain(g *Grant) bool {
	return g.Request.Kind == KindAPIKey && g.Request.API.SourceKind == "" && len(g.Request.API.Operations) == 0
}

// apiNow is what the vendor's description says now of tools, at the address, for the server and with the place for the key that
// g's person approved.
func (s *Server) apiNow(ctx context.Context, g *Grant, tools []ToolRequest) (*APIRequest, *openapi.Snapshot, *toolRefusal) {
	was := g.Request.API
	api, snap, unread := s.readAPI(ctx, apiAsk{URL: was.URL, Base: was.Base, Auth: was.Auth}, tools)
	if api != nil {
		api.VersionPin = was.VersionPin
	}
	return api, snap, unread
}

// markTextFields sets each tool's TextFields from its operation in snap, as
// planque reads the schema (textFields), and only those a call of the tool can
// set (settable): the AI disclosure goes in one of them, and KIFF refuses a call
// with an argument the tool doesn't list. None on a read (GET or HEAD, by the
// method, never a vendor's flag), and whatever the asking agent sent is
// replaced, never kept. Read for a tool apiToolsCheck passed; a write planque can't
// read is refused (refTextUnclear), never let through as having no text.
func markTextFields(snap *openapi.Snapshot, tools []ToolRequest) *toolRefusal {
	var refused faults
	for i := range tools {
		tools[i].TextFields = nil
		j := slices.IndexFunc(snap.Operations, func(o openapi.Operation) bool { return o.Name == tools[i].Tool })
		if j < 0 || snap.Operations[j].ReadOnly {
			continue
		}
		fields, ok := textFields(snap.Operations[j].InputSchema, tools[i].settable, tools[i].readBy)
		if !ok {
			refused.add(&toolRefusal{Code: refTextUnclear, Tool: refTool(tools[i]), Field: "tool", Want: "an operation whose message field planque can tell",
				Msg: tools[i].Tool + " reaches someone, but planque can't tell which of its fields carries the message, so the AI disclosure couldn't be put on it; leave it out, or use an operation that names its message (body, text, message)"})
			continue
		}
		tools[i].TextFields = fields
	}
	// The same reading of the schema says whether a create makes a draft that
	// nothing sends (draft_fixed.go).
	markDraftFixed(snap, tools)
	return refused.refusal()
}

// textWords are the words of an argument's name that say it carries words a
// person reads: where KIFF's disclosure line goes. A name is split into its
// words (camelCase, "_" and "-"), so htmlBody, body_html and internal_note
// count. "value" counts only under a text-named parent (content[].value).
var textWords = map[string]bool{"subject": true, "body": true, "message": true, "comment": true, "note": true, "notes": true,
	"text": true, "content": true, "html": true, "reply": true, "description": true, "title": true, "summary": true,
	"caption": true, "commentary": true, "markdown": true, "plain": true}

// recipientWords say an operation reaches someone: with one of them and no
// text-named argument, its free strings are what it says (textFields).
var recipientWords = map[string]bool{"to": true, "cc": true, "bcc": true, "recipient": true, "recipients": true,
	"email": true, "phone": true, "channel": true, "thread": true, "conversation": true}

// idWords make a string an identifier or a code, never words a person reads.
var idWords = map[string]bool{"id": true, "ids": true, "key": true, "slug": true, "sku": true, "code": true,
	"currency": true, "locale": true, "timezone": true}

// nameWords splits an argument's name into its lower-case words.
func nameWords(name string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case r == '_' || r == '-' || r == ' ' || r == '.':
			flush()
		case i > 0 && unicode.IsUpper(r) && (unicode.IsLower(rs[i-1]) || i+1 < len(rs) && unicode.IsLower(rs[i+1])):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return out
}

func anyWord(name string, set map[string]bool) bool {
	return slices.ContainsFunc(nameWords(name), func(w string) bool { return set[w] })
}

// textFields are the dotted paths of schema's free-text arguments, sorted:
// a string (or a list of strings) with no enum and no format, whose name has
// a word of textWords, at the top level or inside an object or a list of
// objects (its path with "[]"), three levels deep at most. An operation with
// a recipient (recipientWords) and no such argument counts its free strings
// (no enum, no format, no id- or recipient-shaped name) as what it says: the longest
// maxLength first, at most disclose's 4; more than that, it can't be told,
// and ok is false. One that record says KIFF reads a record by (readBy) names
// that record, and isn't among them. Unreadable JSON is no text. settable says what the taf calls
// a field, and whether it can set it at all: one it can't is never counted,
// while a recipient counts whoever sets it, the grant's fixed one included. An
// operation that names its message is never read for its other strings, set or
// not: a payment's customer isn't its words because its description is fixed.
func textFields(schema json.RawMessage, settable func(path string) (string, bool), record func(as string) bool) (fields []string, ok bool) {
	type node struct {
		Type       json.RawMessage  `json:"type"`
		Enum       []any            `json:"enum"`
		Format     string           `json:"format"`
		MaxLength  *int             `json:"maxLength"`
		Properties map[string]*node `json:"properties"`
		Items      *node            `json:"items"`
	}
	is := func(n *node, want string) bool {
		var one string
		if json.Unmarshal(n.Type, &one) == nil {
			return one == want
		}
		var many []string
		return json.Unmarshal(n.Type, &many) == nil && slices.Contains(many, want)
	}
	free := func(n *node) bool { return is(n, "string") && len(n.Enum) == 0 && n.Format == "" }
	var root node
	if json.Unmarshal(schema, &root) != nil {
		return nil, true
	}
	type str struct {
		path string
		max  int
	}
	var texts []string
	var strs []str
	reaches, named := false, false
	var walk func(n *node, prefix string, depth int, textParent bool)
	walk = func(n *node, prefix string, depth int, textParent bool) {
		for name, p := range n.Properties {
			if p == nil {
				continue
			}
			text := anyWord(name, textWords) || textParent && slices.Contains(nameWords(name), "value")
			reaches = reaches || anyWord(name, recipientWords)
			switch {
			case len(p.Properties) > 0:
				if depth < 3 {
					walk(p, prefix+name+".", depth+1, text)
				}
			case p.Items != nil && len(p.Items.Properties) > 0:
				if depth < 3 {
					walk(p.Items, prefix+name+"[].", depth+1, text)
				}
			case p.Items != nil && free(p.Items) && text:
				named = true
				if as, can := settable(prefix + name + "[]"); can {
					texts = append(texts, as)
				}
			case free(p) && text:
				named = true
				if as, can := settable(prefix + name); can {
					texts = append(texts, as)
				}
			case free(p) && !anyWord(name, idWords) && !anyWord(name, recipientWords):
				m := math.MaxInt
				if p.MaxLength != nil {
					m = *p.MaxLength
				}
				if as, can := settable(prefix + name); can && !record(as) {
					strs = append(strs, str{as, m})
				}
			}
		}
	}
	walk(&root, "", 1, false)
	if named || !reaches {
		slices.Sort(texts)
		return texts, true
	}
	if len(strs) > 4 {
		return nil, false
	}
	slices.SortFunc(strs, func(a, b str) int { return cmp.Or(cmp.Compare(b.max, a.max), cmp.Compare(a.path, b.path)) })
	for _, x := range strs {
		texts = append(texts, x.path)
	}
	slices.Sort(texts)
	return texts, true
}

// readBy says that KIFF reads a record by t's argument name before each call, for the currency or the amount it decides on: a
// refund's charge. It's what the call acts on, which a lookup is given and can't be asked for without (checkLookups). What
// names a record there is no message, and a call whose read finds none is refused.
func (t ToolRequest) readBy(name string) bool {
	return name == t.ResourceArg && (t.UnitLookup != nil || t.AmountLookup != nil)
}

// apiToolsCheck says everything that keeps tools from being asked for from snap, nil when nothing does.
func apiToolsCheck(snap *openapi.Snapshot, tools []ToolRequest) *toolRefusal {
	var refused faults
	for _, t := range tools {
		tool := refTool(t)
		i := slices.IndexFunc(snap.Operations, func(o openapi.Operation) bool { return o.Name == t.Tool })
		if i < 0 {
			refused.add(&toolRefusal{Code: refNoOperation, Tool: tool, Field: "tool", Want: "one of the API's operations",
				Msg: "the API's own description has no operation named " + t.Tool})
			continue
		}
		if t.ReadOnly && !snap.Operations[i].ReadOnly {
			refused.add(&toolRefusal{Code: refNotARead, Tool: tool, Field: "read_only", Want: "a GET or HEAD operation",
				Msg: t.Tool + " isn't a read: only GET and HEAD operations are read-only"})
		}
		// A tool not narrowed takes the operation's own arguments: what KIFF scopes the Card on, and counts,
		// must be one of them, of its type, or KIFF refuses the tool when it's declared.
		if !t.narrowed() {
			op := snap.Operations[i]
			if r := t.ResourceArg; r != "" && argType(op.InputSchema, r) != "string" {
				refused.add(&toolRefusal{Code: refResourceArgument, Tool: tool, Field: "resource_argument", Want: opArgNames(op.InputSchema, "string"),
					Msg: "resource_argument " + r + " must be one of " + t.Tool + "'s string arguments (" + opArgNames(op.InputSchema, "string") + ")"})
			}
			if a := t.AmountArg; a != "" && t.AmountLookup == nil {
				want := "integer"
				if t.AmountFormat == "decimal_string" {
					want = "string"
				}
				// KIFF counts a whole number of minor units: a number (a decimal) isn't one. A decimal amount
				// goes as amount_format decimal_string, on a string argument.
				if got := argType(op.InputSchema, a); got != want {
					why := "amount_argument " + a + " must be one of " + t.Tool + "'s " + want + " arguments (" + opArgNames(op.InputSchema, want) + ")"
					if got == "number" {
						why += ": " + a + " is a number, and KIFF counts a whole number of minor units"
					}
					refused.add(&toolRefusal{Code: refAmountArgument, Tool: tool, Field: "amount_argument", Want: opArgNames(op.InputSchema, want), Msg: why})
				}
			}
		}
		// What a tool pins and narrows goes into the operation's own arguments: one it doesn't take would
		// reach the vendor, after the owner approved it, as a call it refuses.
		op := snap.Operations[i]
		for _, p := range slices.Sorted(maps.Keys(t.Fixed)) {
			if top, _, _ := strings.Cut(p, "."); !hasArg(op.InputSchema, top) {
				refused.add(&toolRefusal{Code: refPinUnknown, Tool: tool, Field: p, Want: opArgNames(op.InputSchema, ""),
					Msg: "fixed argument " + p + " isn't one of " + t.Tool + "'s arguments (" + opArgNames(op.InputSchema, "") + ")"})
			}
		}
		for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
			a := t.Arguments[name]
			top, _, nested := strings.Cut(a.Path, ".")
			if !hasArg(op.InputSchema, top) {
				refused.add(&toolRefusal{Code: refArgumentUnknown, Tool: tool, Field: name, Want: opArgNames(op.InputSchema, ""),
					Msg: "argument " + name + "'s path " + a.Path + " isn't one of " + t.Tool + "'s arguments (" + opArgNames(op.InputSchema, "") + ")"})
				continue
			}
			if got := argType(op.InputSchema, top); !nested && got != "" && got != a.Type && !(got == "number" && a.Type == "integer") {
				refused.add(&toolRefusal{Code: refArgumentType, Tool: tool, Field: name, Want: got,
					Msg: "argument " + name + "'s type is " + a.Type + ", but " + t.Tool + "'s " + top + " is " + got})
			}
		}
		// A narrowed tool sends only its pins and what the taf sets: each argument the operation requires must be one.
		if t.narrowed() {
			set := map[string]bool{}
			for p := range t.Fixed {
				top, _, _ := strings.Cut(p, ".")
				set[top] = true
			}
			for _, a := range t.Arguments {
				top, _, _ := strings.Cut(a.Path, ".")
				set[top] = true
			}
			for _, req := range requiredArgs(op.InputSchema) {
				if !set[req] {
					refused.add(&toolRefusal{Code: refRequiredArgument, Tool: tool, Field: req, Want: "pin it in fixed_arguments, or name it in arguments",
						Msg: t.Tool + " requires " + req + ": pin it in fixed_arguments, or name it in arguments for the taf to set"})
				}
			}
		}
		refused.add(unwritable(op, t))
	}
	return refused.refusal()
}

// unwritable refuses a tool whose every call planque would refuse, since its operation's description doesn't say how
// one of its nested arguments is written: the fixed values as they are, and an example of each argument the taf sets,
// or of each the operation requires when the tool isn't narrowed.
func unwritable(op openapi.Operation, t ToolRequest) *toolRefusal {
	var refused faults
	call := map[string]any{}
	if t.narrowed() {
		for _, a := range t.Arguments {
			if parts, ok := pathParts(a.Path); ok {
				set(call, parts, example(json.RawMessage(`{"type": "`+a.Type+`"}`), a.Schema, 0))
			}
		}
		for p, raw := range t.Fixed {
			var v any
			_ = json.Unmarshal(raw, &v)
			if parts, ok := pathParts(p); ok {
				set(call, parts, v)
			}
		}
	} else {
		var s schemaNode
		_ = json.Unmarshal(op.InputSchema, &s)
		for _, name := range s.Required {
			call[name] = example(s.Properties[name], nil, 0)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(call)) {
		if !hasArg(op.InputSchema, name) {
			continue // said already: the operation has no such argument (apiToolsCheck)
		}
		if err := op.Takes(name, call[name]); err != nil {
			refused.add(&toolRefusal{Code: refUnwritable, Tool: refTool(t), Field: name, Want: "leave " + name + " out, or ask for another operation",
				Msg: t.Tool + " can't be sent with " + name + ": " + err.Error()})
		}
	}
	return refused.refusal()
}

// example is a value of raw's shape, or of schema's when it's given: an object with each field it names, and a list of
// one. What it can't tell is text, which any form can hold.
func example(raw, schema json.RawMessage, depth int) any {
	if len(schema) > 0 {
		raw = schema
	}
	var n schemaNode
	if json.Unmarshal(raw, &n) != nil || depth > maxPathParts {
		return "x"
	}
	typ, _ := n.Type.(string)
	switch {
	case typ == "object" || len(n.Properties) > 0:
		out := map[string]any{}
		for k, p := range n.Properties {
			out[k] = example(p, nil, depth+1)
		}
		if len(out) == 0 {
			out["x"] = "x"
		}
		return out
	case typ == "array":
		return []any{example(n.Items, nil, depth+1)}
	}
	return "x"
}

// requiredArgs are the top-level arguments an operation requires, sorted.
func requiredArgs(schema json.RawMessage) []string {
	var s struct {
		Required []string `json:"required"`
	}
	_ = json.Unmarshal(schema, &s)
	return slices.Sorted(slices.Values(s.Required))
}

// hasArg says the operation takes name as a top-level argument.
func hasArg(schema json.RawMessage, name string) bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	_, ok := s.Properties[name]
	return ok
}

// argType is the JSON type of an operation's top-level argument, or "" when
// it has none of that name.
func argType(schema json.RawMessage, name string) string {
	var s struct {
		Properties map[string]struct {
			Type any `json:"type"`
		} `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return ""
	}
	p, ok := s.Properties[name]
	if !ok {
		return ""
	}
	switch t := p.Type.(type) {
	case string:
		return t
	case []any: // OpenAPI 3.1: ["string", "null"]
		for _, x := range t {
			if v, _ := x.(string); v != "" && v != "null" {
				return v
			}
		}
	}
	return ""
}

// opArgNames are an operation's top-level arguments of type want ("" any),
// for a refusal to name.
func opArgNames(schema json.RawMessage, want string) string {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(schema, &s)
	var names []string
	for _, n := range slices.Sorted(maps.Keys(s.Properties)) {
		if got := argType(schema, n); want == "" || got == want {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return "it has none"
	}
	return strings.Join(names, ", ")
}

// reusable is the connected grant a new one may reuse the sign-in of
// (kiff/planque#36): this account's, connected, with its sign-in held, and to
// the vendor the request names, if it names one. msg says why not.
func (s *Server) reusable(ctx context.Context, tenant, id, kind, server string) (*Grant, string, error) {
	g, err := s.loadGrant(ctx, tenant, id)
	if errors.Is(err, errNotFound) {
		return nil, "this account has no connection " + id + " to reuse", nil
	}
	if err != nil {
		return nil, "", err
	}
	switch {
	case g.Request.Connector != nil:
		return nil, "request a new connector grant or add tools to this connection", nil
	case g.Status != StatusConnected || !g.SignedIn:
		return nil, "connection " + id + " isn't connected now (" + g.Status + "), so its sign-in can't be reused: ask for a new one", nil
	case kind != "" && kind != g.Request.Kind:
		return nil, "connection " + id + " isn't an " + kind + " connection", nil
	case server != "" && g.Request.Kind != KindAPIKey && server != g.Request.Server:
		return nil, "connection " + id + " is to " + hostOf(g.Request.Server) + ", not " + hostOf(server), nil
	}
	if _, _, err := s.openToken(ctx, g); err != nil {
		return nil, "connection " + id + "'s sign-in isn't held any more: ask for a new one", nil
	}
	return g, "", nil
}

// errSignInRefused: the vendor no longer takes the sign-in a request asked to
// reuse, so reusing it would only fail once the owner approved.
var errSignInRefused = errors.New("planque: the vendor refused the sign-in to reuse")

// signInWorks checks, before a request is offered with "no second sign-in",
// that g's sign-in still works at its vendor: a live token (refreshed when
// due) and one read of its server's tools, the token refreshed once if the
// server refuses it. A refusal is errSignInRefused, and g is signed out as
// any refused refresh signs it out. A vendor that can't be reached isn't a
// refusal: reuse goes on, as it did. Only an OAuth sign-in to an MCP server
// is read; a key or a managed app's sign-in is checked where it's used. It
// returns what that read listed (nil when it read none), so the request's
// tools are checked against it, and declared from it, with no second read.
func (s *Server) signInWorks(ctx context.Context, g *Grant) (*vendorList, error) {
	if g.Request.Connector != nil || g.Request.API != nil || g.Request.Kind == KindAPIKey || g.Request.Kind == KindBrowser {
		return nil, nil
	}
	refused := func(err error) error {
		var so signedOutError
		if errors.As(err, &so) || errors.Is(err, errNoToken) {
			return errSignInRefused
		}
		return err
	}
	access, ver, err := s.accessToken(ctx, g, 0)
	if err != nil {
		return nil, refused(err)
	}
	for attempt := 0; ; attempt++ {
		var read vendorList
		read.tools, read.server, err = s.MCP.ListTools(ctx, g.Request.Server, access)
		if !errors.Is(err, mcp.ErrUnauthorized) {
			if err != nil {
				return nil, nil
			}
			return &read, nil
		}
		if attempt > 0 {
			return nil, errSignInRefused
		}
		if access, ver, err = s.accessToken(ctx, g, ver); err != nil {
			return nil, refused(err)
		}
	}
}

// vendorList is one read of a vendor's own MCP server: its tools as it sent them, and what it calls itself.
type vendorList struct {
	tools  []mcpTool
	server mcp.Server
}

// served are the tools of that read that planque serves; none of no read.
func (l *vendorList) served() []mcpTool {
	if l == nil {
		return nil
	}
	return served(l.tools)
}

// vendorTools are the tools g's vendor offers, as an MCP server lists them:
// listed by its MCP server, or read from an API-key grant's snapshot.
func (s *Server) vendorTools(ctx context.Context, g *Grant, access string) ([]mcpTool, mcp.Server, error) {
	served, _, server, err := s.listedTools(ctx, g, access)
	return served, server, err
}

// listedTools is vendorTools, and how many tools the vendor listed before
// planque left any out (the money floor's held tools, a bank's approvals):
// list says so when it serves none of them.
func (s *Server) listedTools(ctx context.Context, g *Grant, access string) ([]mcpTool, int, mcp.Server, error) {
	if g.Request.Connector == nil && g.Request.Kind != KindBrowser && g.Request.API == nil {
		// The vendor's own list is kept as sent (vendor_tools.go); only
		// the tools planque serves go on (served.go).
		listed, server, err := s.MCP.ListTools(ctx, g.Request.Server, access)
		if err == nil {
			s.keepVendorTools(ctx, g, listed)
		}
		return served(listed), len(listed), server, err
	}
	served, server, err := s.otherTools(ctx, g)
	return served, len(served), server, err
}

// otherTools are the tools of a grant that isn't a vendor's own MCP server: a
// managed app's, planque's browser, or an API-key grant's snapshot.
func (s *Server) otherTools(ctx context.Context, g *Grant) ([]mcpTool, mcp.Server, error) {
	if g.Request.Connector != nil {
		return s.connectorTools(ctx, g)
	}
	if g.Request.Kind == KindBrowser {
		return browserMCPTools(), mcp.Server{Name: browserVendorName(g.Request.Browser)}, nil
	}
	snap, err := s.loadSnapshot(ctx, g.Tenant, g.ID)
	if err != nil {
		return nil, mcp.Server{}, err
	}
	out := make([]mcpTool, 0, len(snap.Operations))
	for _, o := range snap.Operations {
		ann, _ := json.Marshal(map[string]any{"readOnlyHint": o.ReadOnly})
		desc := o.Description
		if desc == "" {
			desc = o.Summary
		}
		out = append(out, mcpTool{Name: o.Name, Title: label(o.Summary), Description: o.Method + " " + o.Path + ". " + desc,
			InputSchema: o.InputSchema, Annotations: ann, Method: o.Method, Path: o.Path})
	}
	return out, mcp.Server{Name: hostOf(g.Request.API.Base), Title: snap.Title}, nil
}

// giveKey is the owner's approval of an API-key grant, with the key: the
// phone signs {"digest", "key_sha256"} and sends the key in KeyHeader. The
// key is sealed and held like a sign-in's token. A grant with no tools is
// then listed; one with tools connects at once. A grant the vendor stopped
// taking the key for (needs_reconnect) takes a new one the same way, and a
// connected one takes a replacement once one read with it works (replaceKey).
func (s *Server) giveKey(w http.ResponseWriter, r *http.Request, sr signedRequest) {
	var req struct {
		Digest    string          `json:"digest"`
		KeySHA256 string          `json:"key_sha256"`
		Profile   *ProfileDigests `json:"kiff_profile,omitempty"`
	}
	if err := decodeStrict(sr.body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	key := strings.TrimSpace(r.Header.Get(KeyHeader))
	sum := sha256.Sum256([]byte(key))
	want, _ := hex.DecodeString(req.KeySHA256)
	if key == "" || len(want) != len(sum) || subtle.ConstantTimeCompare(want, sum[:]) != 1 {
		writeErr(w, http.StatusBadRequest, "the key in "+KeyHeader+" isn't the one whose SHA-256 was signed: nothing was kept")
		return
	}
	if len(key) > 4096 || strings.ContainsAny(key, "\r\n") {
		writeErr(w, http.StatusBadRequest, "that isn't a key planque can send")
		return
	}
	g, err := s.loadGrant(r.Context(), sr.tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	lang, text, signedOK := g.signed(req.Digest)
	sr.approval.Lang, sr.approval.Text = lang, text
	switch {
	case g.Request.Kind != KindAPIKey:
		writeErr(w, http.StatusConflict, "this grant signs in at the vendor; it takes no key")
		return
	case g.TokenOf != "" && g.Status == StatusConnected:
		writeErr(w, http.StatusConflict, "this connection uses another connection's key: replace it on that one, and every connection that uses it gets the new key")
		return
	case g.TokenOf != "":
		writeErr(w, http.StatusConflict, "this grant uses another connection's key: approve it with no key")
		return
	case !signedOK:
		writeErr(w, http.StatusConflict, "the signed digest is not this grant's: nothing was granted")
		return
	case g.Status != StatusPending && g.Status != StatusNeedsReconnect && g.Status != StatusConnected, g.SignedIn && g.Status == StatusPending:
		writeErr(w, http.StatusConflict, "this grant is "+g.Status+"; it takes no key now")
		return
	case g.Request.API != nil && g.Request.API.Auth.Fixed != nil && strings.Contains(g.Request.API.Auth.Fixed.Value, key):
		// The fixed header is shown in the approval and kept with the request, not in the vault.
		writeErr(w, http.StatusBadRequest, "this key is in the connection's fixed header, which isn't kept as a secret: nothing was kept")
		return
	}
	// A proof test account never holds a live Stripe key, given or replaced.
	if why := s.testTenantKeyRefusal(g, key); why != "" {
		writeTestTenant(w, why)
		return
	}
	if why := s.otherMode(r.Context(), g, key); why != "" {
		// The person who gave it reads their own line, whichever app they're in.
		lang, _ := speech(r, g)
		writeJSON(w, http.StatusConflict, map[string]string{"error": why, "words": words.OtherMoneyIn(lang)})
		return
	}
	a := sr.approval
	if err := profileApproval(g.Request.Profile, req.Profile); err != nil {
		s.fail(w, r, err)
		return
	}
	if g.Status == StatusConnected {
		s.replaceKey(w, r, a, g, key)
		return
	}
	reconnect := g.Status == StatusNeedsReconnect
	if isTelegram(g) {
		bot, msg, err := s.setTelegramHook(r.Context(), g, key, nil)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if msg != "" {
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		if g.Telegram != nil && g.Telegram.Hook != bot.Hook {
			_, _, _ = s.KV.Delete(r.Context(), telegramHookPK, g.Telegram.Hook)
		}
		g.Telegram = bot
	}
	var prev *int64
	if reconnect {
		if _, it, err := s.openToken(r.Context(), g); err == nil {
			prev = &it.Ver
		}
	}
	if err := s.storeToken(r.Context(), g, oauth.Token{Access: key}, prev); err != nil {
		s.fail(w, r, err)
		return
	}
	g.Approval, g.SignedIn, g.SignedInBy, g.AccountLive = &a, true, a.Subject, keyLive(g, key)
	if reconnect {
		g.Status, g.Reason = StatusConnected, ""
		g.event(s.now(), "a new key was given "+a.Who()+": connected again")
		if err := s.saveGrant(r.Context(), g); err != nil {
			s.fail(w, r, err)
			return
		}
		s.toldAgain(r.Context(), g)
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	g.event(s.now(), "approved, with the key, "+a.Who())
	if len(g.Request.Tools) == 0 {
		if err := s.list(r.Context(), g, key); err != nil {
			writeErr(w, http.StatusBadGateway, g.Reason)
			return
		}
		// Setup's reads, approved with the key, connect now, as for a sign-in: else Setup's first read is refused.
		if len(g.Request.SetupReads) > 0 {
			if err := s.connectSetupReads(r.Context(), g, key); err != nil {
				s.log().WarnContext(r.Context(), "setup reads not connected", slog.String("grant", g.ID), logerr.Err(err))
				writeErr(w, http.StatusBadGateway, cmp.Or(g.Reason, err.Error()))
				return
			}
		}
		writeJSON(w, http.StatusOK, s.view(r, g))
		return
	}
	if err := s.connect(r.Context(), g, key); err != nil {
		s.log().WarnContext(r.Context(), "connect failed", slog.String("grant", g.ID), logerr.Err(err))
		writeErr(w, http.StatusBadGateway, g.Reason)
		return
	}
	writeJSON(w, http.StatusOK, s.view(r, g))
}

// otherMode says why key isn't taken in place of g's: it's for real money where the one held is for test money, or the other
// way. What a person signed says which it is, on g and on every connection that uses its key, so it stays as they signed it.
// The key held says it, also where the record is from before; "" where the app's keys say none, or none is held.
func (s *Server) otherMode(ctx context.Context, g *Grant, key string) string {
	live := keyLive(g, key)
	if live == nil || !g.SignedIn {
		return ""
	}
	had := g.AccountLive
	if tok, _, err := s.openToken(ctx, g); err == nil {
		had = keyLive(g, tok.Access)
	}
	switch {
	case had == nil || *had == *live:
		return ""
	case *live:
		return "this key is for real money, and the connection was approved for test money: nothing was kept, and the key it has stays. Ask for a new connection with this key"
	}
	return "this key is for test money, and the connection was approved for real money: nothing was kept, and the key it has stays. Ask for a new connection with this key"
}

// replaceKey is a new key for a connected API-key grant (gap 13 of
// kiff/tafs#476): the owner replaces one the vendor refuses, from the
// connection's sheet in tafs, signed as the first was. planque reads once
// with the new key before keeping it, so a key the vendor refuses, or one it
// can't check, changes nothing and the old key stays. The grant, its tools
// and its Card stay as they are, and a connection that reuses this key gets
// the new one too.
func (s *Server) replaceKey(w http.ResponseWriter, r *http.Request, a Approval, g *Grant, key string) {
	ctx := r.Context()
	var checked string
	oldHook := ""
	undo := func() {}
	if isTelegram(g) {
		if g.Telegram == nil {
			writeErr(w, http.StatusConflict, "this Telegram connection names no bot: disconnect it and connect it again")
			return
		}
		bot, msg, err := s.setTelegramHook(ctx, g, key, g.Telegram)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if msg != "" {
			writeErr(w, http.StatusBadRequest, msg)
			return
		}
		oldHook, g.Telegram = g.Telegram.Hook, bot
		checked = "Telegram took it for @" + bot.Username
		// The bot's webhook is the new hook now: until the grant names it, a
		// failure points it back, so the taf's messages keep coming.
		undo = func() { s.repointTelegramHook(ctx, key, oldHook, bot.Hook) }
	} else {
		read, status, msg, err := s.checkKey(ctx, g, key)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if msg != "" {
			writeErr(w, status, msg)
			return
		}
		checked = "one read with it worked (" + read + ")"
	}
	var prev *int64
	if _, it, err := s.openToken(ctx, g); err == nil {
		prev = &it.Ver
	} else if !errors.Is(err, errNotFound) {
		undo()
		s.fail(w, r, err)
		return
	}
	if err := s.storeToken(ctx, g, oauth.Token{Access: key}, prev); err != nil {
		undo()
		s.fail(w, r, err)
		return
	}
	g.Reason, g.SignedInBy, g.AccountLive = "", a.Subject, keyLive(g, key)
	g.event(s.now(), "key replaced "+a.Who()+": "+checked+"; its tools are as they were")
	if err := s.saveGrant(ctx, g); err != nil {
		undo()
		s.fail(w, r, err)
		return
	}
	if oldHook != "" && oldHook != g.Telegram.Hook {
		_, _, _ = s.KV.Delete(ctx, telegramHookPK, oldHook)
	}
	s.log().InfoContext(ctx, "key replaced", slog.String("grant", g.ID))
	writeJSON(w, http.StatusOK, s.view(r, g))
}

// checkKey reads once with a new key for g, before it replaces the one
// held: read is the request it made ("GET /charges"). msg, with the status
// to answer, says why the key isn't kept: the vendor refused it, didn't
// answer, or the API has no read to check it with. Nothing changes then.
func (s *Server) checkKey(ctx context.Context, g *Grant, key string) (read string, status int, msg string, err error) {
	snap, err := s.loadSnapshot(ctx, g.Tenant, g.ID)
	if err != nil {
		return "", 0, "", err
	}
	op, method, target, body, ok := keyRead(g, snap)
	if !ok {
		return "", http.StatusConflict, "planque can't check a new key on this connection: its API has no read that takes no arguments. Nothing changed: to use another key, disconnect it and connect it again", nil
	}
	host := hostOf(g.Request.API.Base)
	read = method + " " + op.Path
	ans, err := s.REST.CallAs(ctx, method, target, op.ContentType(), body, g.Request.API.Auth, key, g.Request.API.VersionPin)
	switch {
	case err != nil:
		return read, http.StatusBadGateway, "planque couldn't check the new key: " + host + " didn't answer " + read + ". Nothing changed: try again", nil
	case ans.Status == http.StatusUnauthorized || ans.Status == http.StatusForbidden:
		return read, http.StatusBadRequest, fmt.Sprintf("%s refused the new key: it answered %d to %s. Nothing changed: the old key stays", host, ans.Status, read), nil
	case ans.Status < 200 || ans.Status > 299:
		return read, http.StatusBadGateway, fmt.Sprintf("planque couldn't check the new key: %s answered %d to %s. Nothing changed: try again", host, ans.Status, read), nil
	}
	return read, 0, "", nil
}

// keyRead is the read a new key is checked with, and its request: a
// read-only operation of g's API that needs no argument and sends no body,
// one of g's own tools first. Its path must be one of the API's own, under
// its base, on its host: the key goes nowhere else. ok is false when the API
// has none.
func keyRead(g *Grant, snap *openapi.Snapshot) (op openapi.Operation, method, target string, body []byte, ok bool) {
	own := map[string]bool{}
	for _, t := range g.Tools {
		own[t.Tool] = true
	}
	host := hostOf(g.Request.API.Base)
	for _, mine := range []bool{true, false} {
		for _, o := range snap.Operations {
			if own[o.Name] != mine || !o.ReadOnly || o.Body != "" {
				continue
			}
			m, t, b, err := o.Request(g.Request.API.Base, nil)
			if err != nil || !strings.HasPrefix(o.Path, "/") || strings.Contains(o.Path, "://") || strings.HasPrefix(o.Path, "//") || hostOf(t) != host {
				continue
			}
			return o, m, t, b, true
		}
	}
	return openapi.Operation{}, "", "", nil, false
}

// callAPI is one call of an API-key grant's tool: the request its operation
// makes, with the key where the grant says. A 2xx is the result; a 4xx the
// vendor's refusal, done; a 4xx that says it waits for an approval there, a
// 5xx or a lost answer unknown, never sent again;
// a call that never reached the vendor, not sent.
func (s *Server) callAPI(ctx context.Context, g *Grant, tool GrantedTool, key string, args map[string]any) (state string, res any) {
	if isTelegram(g) {
		return s.callTelegram(ctx, g, tool, key, args)
	}
	snap, err := s.loadSnapshot(ctx, g.Tenant, g.ID)
	if err != nil {
		return OpNotSent, refusal(CodeDefinitionUnread, "Not sent: planque couldn't read this connection's API description.")
	}
	i := slices.IndexFunc(snap.Operations, func(o openapi.Operation) bool { return o.Name == tool.Tool })
	if i < 0 {
		return OpNotSent, refusal(CodeDefinitionInvalid, "Not sent: the API description has no operation "+tool.Tool+".")
	}
	// Each operation is called by the reading of the description that its person signed (markDescription).
	if snap.Operations[i].From != tool.DescriptionSHA256 {
		return OpNotSent, refusal(CodeDefinitionInvalid, "Not sent: the API description of "+tool.Tool+" isn't the one its person approved.")
	}
	if why := pickedRefusal(g, args); why != "" {
		return OpNotSent, refusal(CodeNotPicked, "Refused by planque: "+why+". Nothing was sent.")
	}
	if code, argument, why := s.checkOneOf(ctx, g, snap, tool, key, args); why != "" {
		endingOf(ctx).refusedArgs(checkValues, argument)
		return OpNotSent, refusal(code, "Refused by planque: "+why+". Nothing was sent.")
	}
	// A tool marked as making drafts only (draft_fixed.go) sends only the
	// fields its description lists, with its draft field at draft, under the
	// description it was marked from.
	if argument, why := draftCallRefused(tool, snap.Operations[i], snap.DigestOf(snap.Operations[i]), args); why != "" {
		endingOf(ctx).refusedArgs(checkDraft, argument)
		return OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+why+". Nothing was sent.")
	}
	// A message fixed whole, on a connection approved before setup refused it.
	if !snap.Operations[i].ReadOnly && tool.fixedWhole(snap.Operations[i].InputSchema) {
		s.wordsFixed(ctx, g.ID, tool.Name)
		endingOf(ctx).refusedArgs(checkWords, "")
		return OpNotSent, refusal(CodeArgumentsRefused, "Refused by planque: "+fixedWordsWhy+". Nothing was sent.")
	}
	method, target, body, err := snap.Operations[i].Request(g.Request.API.Base, args)
	if err != nil {
		code := CodeArgumentsRefused
		if errors.Is(err, openapi.ErrServer) {
			code = CodeDefinitionInvalid // the grant's server, never the call's arguments
		}
		endingOf(ctx).refusedArgs(checkAppsOwn, argumentOf(err))
		return OpNotSent, refusal(code, "Refused by planque: "+err.Error()+". Nothing was sent.")
	}
	host := hostOf(g.Request.API.Base)
	if hostOf(target) != host {
		return OpNotSent, refusal(CodeDefinitionInvalid, "Refused by planque: the call would leave "+host+". Nothing was sent.")
	}
	// KIFF classed the call by where planque said it goes, when the tool was made. The description is read by the operation's name,
	// so what's about to be sent is held against that.
	if said := tool.Calls; said != nil && !goesTo(said, method, target) {
		return OpNotSent, refusal(CodeDefinitionInvalid, "Refused by planque: the call would go somewhere else than "+said.Method+" "+said.Address+", which its person approved. Nothing was sent.")
	}
	ctx, err = s.withSecretHeader(ctx, g)
	if err != nil {
		return OpNotSent, refusal(CodeConnectionDown, "Not sent: planque couldn't read this app's credentials.")
	}
	ans, err := s.REST.CallAs(ctx, method, target, snap.Operations[i].ContentType(), body, g.Request.API.Auth, key, g.Request.API.VersionPin)
	if err == nil {
		endingOf(ctx).status = ans.Status
	}
	var ce *rest.CallError
	switch {
	case errors.As(err, &ce) && !ce.Sent:
		return OpNotSent, refusal(CodeVendorUnreachable, "Not sent: "+host+" could not be reached.")
	case err != nil:
		s.log().WarnContext(ctx, "vendor answer lost", slog.String("grant", g.ID), logerr.Err(err))
		return OpUnknown, unknownResult(g)
	case ans.Status >= 500:
		return OpUnknown, answerLost(fmt.Sprintf("Sent to %s, which answered %d: it may or may not have done it. planque will not send it again; check the account before making a new call.", host, ans.Status))
	case ans.Status >= 300 && ans.Status < 400:
		return OpUnknown, answerLost(fmt.Sprintf("Sent to %s, which answered %d, a redirect planque doesn't follow: it may or may not have done it. Check the account before making a new call.", host, ans.Status))
	}
	text := rest.HideKey(answerText(ans), key)
	if ans.Cut {
		// More came than a call reads. It's said here, where that's known, and once the key is out, so no piece of one stays.
		text = fitting(text, maxAnswerText)
	}
	if ans.Status >= 400 && !snap.Operations[i].ReadOnly && waitsThere(ans.Body) {
		return OpUnknown, waitsAtApp(host, ans.Status, text)
	}
	if ans.Status >= 400 {
		// A status alone never says nothing happened (a batch can answer 400
		// after part of it ran): KIFF is told what planque saw, and decides
		// whether the call stays counted (contract.AppRefused).
		_, code := connector.SaysNo(ans.Body, key)
		endingOf(ctx).refused = &appsNo{contract.AppRefused{Status: ans.Status, Whole: !ans.Cut && json.Valid(ans.Body), One: oneThing(args)}, code}
		return OpDone, toolResult(fmt.Sprintf("%s refused it (%d): %s", host, ans.Status, text), true)
	}
	endingOf(ctx).out.was.args, _ = json.Marshal(args)
	return OpDone, toolResult(text, false)
}

// waitsAtApp is notKnown for a call that waits at the app for its owner's approval.
func waitsAtApp(host string, status int, said string) map[string]any {
	return notKnown(contract.CodeWaitsAtApp, fmt.Sprintf("Sent to %s, where it waits for its owner's approval (%d): neither refused nor done. Once it's approved there, %s does it by itself. "+
		"Don't make this call again, or it can be done twice. Tell the person it waits for their approval at %s. It said: %s", host, status, host, host, said))
}

// waitsThere says whether an app's answer holds the code by which it says that what was asked waits for somebody's approval
// at the app, and isn't refused: the app does it later, so nothing is known to have been left undone. It's read where an
// error's code stands, at the top or in "error", and never in its words.
func waitsThere(body []byte) bool {
	const code = "approval_required"
	var a struct {
		Code, Type any
		Error      any
	}
	if json.Unmarshal(body, &a) != nil {
		return false
	}
	e, _ := a.Error.(map[string]any)
	return a.Code == code || a.Type == code || a.Error == code || e["code"] == code || e["type"] == code
}

// oneThing says whether a call's arguments ask for one thing: no list in them names more than one, or holds an object or
// a list. Each could be a thing of its own ("ids": two payments to refund), done before the rest was refused.
func oneThing(v any) bool {
	switch t := v.(type) {
	case map[string]any:
		for _, x := range t {
			if !oneThing(x) {
				return false
			}
		}
	case []any:
		if len(t) > 1 {
			return false
		}
		for _, x := range t {
			switch x.(type) {
			case map[string]any, []any:
				return false
			}
		}
	}
	return true
}

// answerText is a vendor's answer as the tool's text: its JSON as it is,
// else its text. One too long to hand on is shortened on its way out (fitting).
func answerText(a rest.Answer) string {
	t := strings.TrimSpace(string(a.Body))
	if t == "" {
		t = fmt.Sprintf(`{"status": %d}`, a.Status)
	}
	return t
}

// checkOneOf says why a call's argument isn't one its one_of read allows,
// with its code, or "": for each such argument, planque calls the read (with
// no arguments, the grant's key, on the grant's host) and looks for the value
// at its path. A value the read doesn't list is arguments_refused. A read
// that can't be made, fails, or answers anything but a 2xx JSON object is
// values_unchecked: the value may be right, and planque never sends one it
// couldn't check.
func (s *Server) checkOneOf(ctx context.Context, g *Grant, snap *openapi.Snapshot, tool GrantedTool, key string, args map[string]any) (code, argument, why string) {
	for _, name := range slices.Sorted(maps.Keys(tool.Arguments)) {
		a := tool.Arguments[name]
		if a.OneOf == nil {
			continue
		}
		parts, _ := pathParts(a.Path)
		v := valuesAt(args, parts)
		if len(v) != 1 {
			continue // not set: the vendor's own required check answers
		}
		i := slices.IndexFunc(snap.Operations, func(o openapi.Operation) bool { return o.Name == a.OneOf.Tool })
		if i < 0 || !snap.Operations[i].ReadOnly {
			return CodeValuesUnchecked, name, "argument " + name + " can't be checked: the API description has no read " + a.OneOf.Tool
		}
		method, target, body, err := snap.Operations[i].Request(g.Request.API.Base, nil)
		if err != nil || hostOf(target) != hostOf(g.Request.API.Base) {
			return CodeValuesUnchecked, name, "argument " + name + " can't be checked against " + a.OneOf.Tool
		}
		ans, err := s.REST.CallAs(ctx, method, target, snap.Operations[i].ContentType(), body, g.Request.API.Auth, key, g.Request.API.VersionPin)
		var read any
		if err != nil || ans.Status < 200 || ans.Status >= 300 || ans.Cut || json.Unmarshal(ans.Body, &read) != nil {
			return CodeValuesUnchecked, name, "argument " + name + " can't be checked: " + a.OneOf.Tool + " couldn't be read"
		}
		want, _ := pathParts(a.OneOf.Path)
		if !slices.ContainsFunc(valuesAt(read, want), func(x string) bool { return sameValue(v[0], x) }) {
			return CodeArgumentsRefused, name, "argument " + name + " isn't one the account's " + a.OneOf.Tool + " lists"
		}
	}
	return "", "", ""
}

// keyRefusal is a description's refusal of the request's key, with planque's
// code for it: a key sent another way is how the agent asked (it asks again
// with the scheme the refusal names), and an API that takes no key planque
// sends is the person's to hear. Any other refusal is nil, and stays uncoded.
func keyRefusal(err error) *toolRefusal {
	var rf *openapi.Refused
	if !errors.As(err, &rf) {
		return nil
	}
	switch rf.Key {
	case openapi.KeyElsewhere:
		return &toolRefusal{Code: CodeCoachRequest, Msg: err.Error()}
	case openapi.KeyNone:
		return &toolRefusal{Code: CodeNoKeyScheme, Msg: err.Error()}
	}
	return nil
}
