package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/kiff/planque/internal/connector/evalconnect"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/rest"
	"github.com/kiff/planque/internal/store"
)

// apiReadsADay is the most API descriptions an account reads a day.
const apiReadsADay = 100

// evalAPIReadsADay is the day's reads for an account the Eval runs on, one of
// the Eval connector's named tenants (PLANQUE_EVAL_CONNECTOR_TENANTS): a whole
// Eval sets up many tafs on one account, each reading its vendor's
// description, and a run stopped at 100 judges nothing. Still a cap.
const evalAPIReadsADay = 1000

// apiReadsFor is tenant's day of description reads.
func (s *Server) apiReadsFor(tenant string) int {
	if tenant != "" && s.GatedConnectors[evalconnect.ProviderID][tenant] {
		return evalAPIReadsADay
	}
	return apiReadsADay
}

// CodeAPIReadsCapped is the code on the 429 past the day's reads.
const CodeAPIReadsCapped = "api_reads_capped"

var errAPIReads = errors.New("the account's API description reads for the day are used")

// countAPIRead takes one of the day's description reads for the account, or
// says they're used (errAPIReads), as the on-demand set-up allowance counts.
func (s *Server) countAPIRead(ctx context.Context, tenant string) error {
	now := s.now().UTC()
	key := store.Item{PK: tenantPK(tenant), SK: "APIREADS#" + now.Format("2006-01-02"), TTL: now.Add(48 * time.Hour).Unix()}
	for range 5 {
		it, ok, err := s.KV.Get(ctx, key.PK, key.SK)
		if err != nil {
			return err
		}
		var a allowance
		if ok && json.Unmarshal(it.Doc, &a) != nil {
			a = allowance{}
		}
		if a.Count >= s.apiReadsFor(tenant) {
			return errAPIReads
		}
		a.Count++
		cond := store.Cond{NotExists: true}
		if ok {
			ver := it.Ver
			cond = store.Cond{Ver: &ver}
			key.Ver = it.Ver + 1
		}
		if err = putDoc(ctx, s.KV, key, a, cond); !errors.Is(err, store.ErrCondition) {
			return err
		}
	}
	return errAPIReads
}

// apiOperations reads a vendor's public API description before any grant,
// POST /v1/accounts/{tenant}/api/operations {api: {url, auth}}: its
// operations as planque
// names them, so a key request can name the job's tools and be declared, and
// the key and the taf's Card come in one approval. It reads the description
// document only, as anyone could: no key, no call to the vendor's API, none of
// the account's data. Same parser, limits and refusals as a request; it keeps
// no grant, no key and no snapshot, only that the chat was sent the app's guide.
func (s *Server) apiOperations(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	body, err := readBody(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var req struct {
		API apiAsk `json:"api"`
		// Q is words from the job, to find a big API's few operations by.
		Q string `json:"q"`
		// Operations are the ids of the few operations Coach will pin
		// (Stripe's stripe_api_operation_id, say): exactly those, with
		// their arguments' inner fields, so Coach reads an operation's
		// fields here instead of asking the owner for the vendor's own
		// describing tool (b-tc-protect-the-job (1)(b)).
		Operations *[]string `json:"operations"`
		// Session is the chat that asks, as a grant's request says it: the
		// guide it's answered with isn't sent there again.
		Session string `json:"session"`
	}
	// Strict, as every request planque takes: a field it doesn't read is
	// refused, naming it, never dropped without a word.
	if err := decodeStrict(body, &req); err != nil {
		s.fail(w, r, err)
		return
	}
	if !askedInOK(req.Session) {
		writeErr(w, http.StatusBadRequest, askedInWant)
		return
	}
	if len(req.Q) > 200 {
		writeErr(w, http.StatusBadRequest, "q is a few words from the job, at most 200 characters")
		return
	}
	// Checked before the day's read is counted: a request that names its
	// operations wrongly reads nothing.
	if req.Operations != nil {
		if why := namedOperations(*req.Operations, req.Q); why != "" {
			writeErr(w, http.StatusBadRequest, why)
			return
		}
	}
	a := req.API
	a.URL = strings.TrimSpace(a.URL)
	if a.URL == "" {
		writeErr(w, http.StatusBadRequest, "api.url is required: the vendor's OpenAPI description, in JSON or YAML")
		return
	}
	// A money account's is refused here, with its reason, before anything is fetched: the person asked for it, and isn't sent
	// to look for an address that would be refused too.
	if refusedMoneyAccount(w, firstMoneyAccount(a.URL, a.Base)) {
		return
	}
	// Each read fetches a description of up to 16 MB: counted per account a day, once the ask is one.
	if err := s.countAPIRead(r.Context(), tenant); err != nil {
		if errors.Is(err, errAPIReads) {
			// The code is what a caller acts on (a test suite stops at once instead of retrying); the words stay for people.
			s.fail(w, r, apiCoded{apiError{http.StatusTooManyRequests, "This account has read " + strconv.Itoa(s.apiReadsFor(tenant)) + " API descriptions today. Try again tomorrow."}, CodeAPIReadsCapped, ""})
			return
		}
		s.fail(w, r, err)
		return
	}
	raw, err := s.REST.Fetch(r.Context(), a.URL)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "Couldn't read the API description at "+rest.ShownURL(a.URL)+": "+err.Error())
		return
	}
	// Listing keeps nothing, so it reads past a snapshot's 500: a request still takes at most 500.
	snap, err := openapi.ParseToList(raw, a.Auth)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Names, titles and read or write: what Coach picks the job's tools by;
	// the arguments, what it pins and points a tool's resource and amount at.
	type operation struct {
		Name      string     `json:"name"`
		Title     string     `json:"title,omitempty"`
		ReadOnly  bool       `json:"read_only"`
		Arguments []argument `json:"arguments"`
	}
	// An operation the money floor holds on the API's server whatever it's
	// fixed to is never listed, as a grant's listing never lists it
	// (servedFor): a request that named it would be refused, so Coach never
	// sees its name. The server is the one a request is judged on (readAPI):
	// the base asked for, else the description's first. With neither (an API
	// at each account's own address), no server has a row yet, so each is
	// judged as on a server with none.
	base := strings.TrimSpace(a.Base)
	if base == "" && len(snap.Servers) > 0 {
		base = snap.Servers[0]
	}
	// Nor is one read from a description kept somewhere else.
	if refusedMoneyAccount(w, moneyAccountAt(base)) {
		return
	}
	all := slices.Clone(snap.Operations)
	answer := map[string]any{"title": label(snap.Title), "servers": snap.Servers, "accounts": snap.Accounts, "total": len(all)}
	if g, ok := guideAt(base); ok {
		answer["guide"] = g.inChat(req.Session)
		if err := s.guideWasSent(r.Context(), tenant, cmp.Or(me.AgentID, askedByAccountKey), req.Session, g.Mark); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	if req.Operations != nil {
		// Exactly the named, in the order named, each with its arguments'
		// inner fields; a name not in the description comes back under
		// missing.
		byName := make(map[string]openapi.Operation, len(all))
		for _, o := range all {
			byName[o.Name] = o
		}
		ops, missing := []operation{}, []string{}
		for _, name := range *req.Operations {
			o, ok := byName[name]
			if !ok {
				missing = append(missing, name)
				continue
			}
			ops = append(ops, operation{Name: o.Name, Title: label(o.Summary), ReadOnly: o.ReadOnly, Arguments: argumentsWithFields(o)})
		}
		answer["operations"], answer["missing"] = ops, missing
		// These are the REST description's names. An app's own describing tool (the one a narrowed tool is checked
		// against) can name a field otherwise: a path field its REST description calls charge or account, Stripe's
		// takes as id. planque checks a narrowed tool against that tool, and its refusal names the field to use.
		answer["note"] = restNamesNote
		writeJSON(w, http.StatusOK, answer)
		return
	}
	found := all
	if q := strings.TrimSpace(req.Q); q != "" {
		found = matching(all, q)
		answer["matched"] = len(found)
		if len(found) > maxFound {
			found = found[:maxFound]
		}
	} else if len(found) > maxListed {
		// A big API, with no words: its count, never a list Coach would spend a turn reading.
		answer["operations"] = []operation{}
		answer["more"] = strconv.Itoa(len(found)) + " operations: describe again with q, words from the job (\"refund charge\"), for the few it needs"
		writeJSON(w, http.StatusOK, answer)
		return
	}
	ops := make([]operation, 0, len(found))
	for _, o := range found {
		ops = append(ops, operation{Name: o.Name, Title: label(o.Summary), ReadOnly: o.ReadOnly, Arguments: arguments(o)})
	}
	answer["operations"] = ops
	if len(snap.Skipped) <= maxListed {
		answer["skipped"] = snap.Skipped
	}
	writeJSON(w, http.StatusOK, answer)
}

// argument is one of an operation's top-level arguments as its tool takes
// it: its JSON type, whether the call needs it, and where it goes in the
// vendor's request (path, query or body).
type argument struct {
	Name     string `json:"name"`
	Type     string `json:"type,omitempty"`
	Required bool   `json:"required,omitempty"`
	In       string `json:"in"`
	// Fields are an object argument's inner fields (or its items', for an
	// array of objects), only for operations asked for by name.
	Fields []innerField `json:"fields,omitempty"`
}

// innerField is a field inside an argument, with its own inner fields to
// fieldDepth levels below the argument.
type innerField struct {
	Name     string       `json:"name"`
	Type     string       `json:"type,omitempty"`
	Required bool         `json:"required,omitempty"`
	Fields   []innerField `json:"fields,omitempty"`
}

// maxNamed is the most operations asked for by name at once; fieldDepth how
// many levels of inner fields an argument shows.
const (
	maxNamed   = 20
	fieldDepth = 3
)

// namedOperations says why names can't be asked for, or "": 1 to maxNamed
// distinct tool names, and no words with them.
func namedOperations(names []string, q string) string {
	if strings.TrimSpace(q) != "" {
		return "operations names the ones to read; q finds them by words: send one or the other"
	}
	if len(names) == 0 || len(names) > maxNamed {
		return "operations names 1 to " + strconv.Itoa(maxNamed) + " operations, by the ids their tools take"
	}
	seen := make(map[string]bool, len(names))
	for _, n := range names {
		if !openapi.ToolName.MatchString(n) || seen[n] {
			return "operations names distinct operation ids, letters, digits and _ only"
		}
		seen[n] = true
	}
	return ""
}

// argumentsWithFields are o's arguments, each object one with its inner fields.
func argumentsWithFields(o openapi.Operation) []argument {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	_ = json.Unmarshal(o.InputSchema, &s)
	args := arguments(o)
	for i := range args {
		args[i].Fields = innerFields(s.Properties[args[i].Name], 1)
	}
	return args
}

// schemaNode is as much of a JSON schema as inner fields are read from.
type schemaNode struct {
	Type       any                        `json:"type"`
	Properties map[string]json.RawMessage `json:"properties"`
	Required   []string                   `json:"required"`
	Items      json.RawMessage            `json:"items"`
	AnyOf      []json.RawMessage          `json:"anyOf"`
	OneOf      []json.RawMessage          `json:"oneOf"`
}

// objectOf is the node whose properties are raw's fields: raw itself, its
// items' for an array, or the first of anyOf or oneOf that has some (Stripe
// writes a field that also takes "" as anyOf). ok is false with none.
func objectOf(raw json.RawMessage, hops int) (schemaNode, bool) {
	var n schemaNode
	if hops > 4 || json.Unmarshal(raw, &n) != nil {
		return schemaNode{}, false
	}
	if len(n.Properties) > 0 {
		return n, true
	}
	if len(n.Items) > 0 {
		if o, ok := objectOf(n.Items, hops+1); ok {
			return o, true
		}
	}
	for _, b := range append(slices.Clone(n.AnyOf), n.OneOf...) {
		if o, ok := objectOf(b, hops+1); ok {
			return o, true
		}
	}
	return schemaNode{}, false
}

// innerFields are the fields inside raw, by name, at depth levels below the
// argument; their own inner fields stop at fieldDepth.
func innerFields(raw json.RawMessage, depth int) []innerField {
	o, ok := objectOf(raw, 0)
	if !ok {
		return nil
	}
	out := make([]innerField, 0, len(o.Properties))
	for _, name := range slices.Sorted(maps.Keys(o.Properties)) {
		f := innerField{Name: name, Type: nodeType(o.Properties[name]), Required: slices.Contains(o.Required, name)}
		if depth < fieldDepth {
			f.Fields = innerFields(o.Properties[name], depth+1)
		}
		out = append(out, f)
	}
	return out
}

// nodeType is raw's JSON type, as argType reads one: "" with none.
func nodeType(raw json.RawMessage) string {
	var n schemaNode
	if json.Unmarshal(raw, &n) != nil {
		return ""
	}
	switch t := n.Type.(type) {
	case string:
		return t
	case []any:
		for _, x := range t {
			if v, _ := x.(string); v != "" && v != "null" {
				return v
			}
		}
	}
	return ""
}

// arguments are o's tool's arguments, from the input schema the tool is
// built with: path and query ones first, in the description's order, then
// the body's by name.
func arguments(o openapi.Operation) []argument {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
		Required   []string                   `json:"required"`
	}
	_ = json.Unmarshal(o.InputSchema, &s)
	out := []argument{}
	for _, p := range o.Params {
		if _, ok := s.Properties[p.Name]; ok {
			out = append(out, argument{Name: p.Name, Type: argType(o.InputSchema, p.Name), Required: slices.Contains(s.Required, p.Name), In: p.In})
		}
	}
	for _, name := range slices.Sorted(maps.Keys(s.Properties)) {
		if !slices.ContainsFunc(o.Params, func(p openapi.Param) bool { return p.Name == name }) {
			out = append(out, argument{Name: name, Type: argType(o.InputSchema, name), Required: slices.Contains(s.Required, name), In: "body"})
		}
	}
	return out
}

// maxListed is the most operations listed with no words; maxFound the most
// that words find.
const (
	maxListed = 200
	maxFound  = 50
)

// matching are the operations the words find, best first: by how many words
// its name holds, then how many its title does, so no summary, however many
// of the job's words it's stuffed with, ranks above an operation whose name
// holds more of them. Words under three letters, and a few with no meaning
// in an operation (the, and, for…), are ignored; an operation no word finds
// isn't listed.
func matching(ops []openapi.Operation, q string) []openapi.Operation {
	var words []string
	for _, w := range strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
		if len(w) >= 3 && !stopWords[w] && !slices.Contains(words, w) {
			words = append(words, w)
		}
	}
	type scored struct {
		op          openapi.Operation
		name, title int
	}
	var hits []scored
	for _, o := range ops {
		name, title := strings.ToLower(o.Name), strings.ToLower(o.Summary)
		if len(title) > 200 {
			title = title[:200]
		}
		h := scored{op: o}
		for _, w := range words {
			if strings.Contains(name, w) {
				h.name++
			}
			if strings.Contains(title, w) {
				h.title++
			}
		}
		if h.name+h.title > 0 {
			hits = append(hits, h)
		}
	}
	slices.SortStableFunc(hits, func(a, b scored) int {
		if a.name != b.name {
			return b.name - a.name
		}
		return b.title - a.title
	})
	out := make([]openapi.Operation, len(hits))
	for i, h := range hits {
		out[i] = h.op
	}
	return out
}

// stopWords are words of three letters or more that name no operation.
var stopWords = map[string]bool{"the": true, "and": true, "for": true, "with": true, "from": true, "that": true, "this": true,
	"into": true, "its": true, "our": true, "your": true, "all": true, "any": true, "are": true, "was": true, "has": true}

// restNamesNote is what an answer by operation ids says of its field names, so an asker never takes them for the
// app's own.
const restNamesNote = "These are the field names of the API's public description. An app's own describing tool can name a field otherwise (a path field is often id there), and a narrowed tool is checked against that tool: planque refuses a field it doesn't take, naming the one to use."
