package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/logerr"
)

// Whether a tool only reads is KIFF's to say, never planque's: planque sends
// the vendor's facts (its name, words, schemas, read-only and destructive
// hints, a declared amount, a pinned operation) to KIFF's classing
// (POST /v1/classify), which runs the rules it runs at connect, and marks a
// tool read-only only where KIFF classes it a read. So what planque shows
// before a connection (a catalog, a guide, a request's reads) is what KIFF
// stores after. With no answer, no tool is a read: KIFF then asks on each
// call, as it does for any write.

// classesKept is how long a class KIFF gave is used without asking again,
// for the same tool under the same class tables.
const classesKept = time.Hour

// classCache is KIFF's classes as planque last read them, by the tool's
// facts; every entry is from one version of KIFF's class tables, and an
// answer under another drops them all.
type classCache struct {
	mu      sync.Mutex
	version string
	entries map[string]classEntry
}

type classEntry struct {
	class kiff.ToolClass
	at    time.Time
}

// classKey is a tool's facts as KIFF reads them: a change to any of them is
// another tool to class.
func classKey(t kiff.ClassifyTool) string {
	b, _ := json.Marshal(t)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// readsOf says, for each of tools, whether KIFF classes it a read, for
// tenant's connections. A tool KIFF can't be asked about, or answers no
// class for, isn't one.
func (s *Server) readsOf(ctx context.Context, tenant string, tools []kiff.ClassifyTool) []bool {
	classes, _ := s.classesOf(ctx, tenant, tools)
	out := make([]bool, len(tools))
	for i, c := range classes {
		out[i] = c.Reads()
	}
	return out
}

// lookupOf says whether t is a money lookup: a tool its vendor marks
// read-only, declaring no amount, that KIFF classes money (floor money), such
// as stripe_api_read pinned to GetChargesCharge, whose free parameters can
// expand a charge to its receipt link. It's granted read-only as asked, and
// KIFF's floor stays money, so the Card that grants it opens money and KIFF
// asks as for any money call. Never a setup read, which the asking agent
// calls itself (requestRead, readOnlyAsAsked), and never a tool its vendor
// doesn't mark read-only: a write KIFF classes money is a write.
func lookupOf(t kiff.ClassifyTool, c kiff.ToolClass) bool {
	return t.ReadOnlyHint && !t.Money && c.Floor == "money"
}

// classesOf is KIFF's class of each of tools, for tenant's connections, kept
// for classesKept under the same tables, and whether KIFF answered for every
// tool. A tool KIFF can't be asked about, or answers no class for, has none
// (no floor): neither a read nor a lookup. A managed tool is listed, asked
// for or sent only on KIFF's answer, so a caller that serves managed tools
// holds them all when it's false (errNoKIFFClasses).
func (s *Server) classesOf(ctx context.Context, tenant string, tools []kiff.ClassifyTool) ([]kiff.ToolClass, bool) {
	out := make([]kiff.ToolClass, len(tools))
	if len(tools) == 0 {
		return out, true
	}
	now := time.Now()
	c := &s.classes
	var ask []kiff.ClassifyTool
	var at []int
	c.mu.Lock()
	for i, t := range tools {
		if e, ok := c.entries[classKey(t)]; ok && now.Sub(e.at) < classesKept {
			out[i] = e.class
			continue
		}
		ask, at = append(ask, t), append(at, i)
	}
	c.mu.Unlock()
	if len(ask) == 0 {
		return out, true
	}
	if s.KIFF == nil {
		s.log().WarnContext(ctx, "tools classed as writes: no KIFF to ask its classes of", slog.Int("tools", len(ask)))
		return out, false
	}
	got, err := s.KIFF.Classify(ctx, ask)
	if err != nil {
		s.log().WarnContext(ctx, "tools classed as writes: KIFF's classes didn't answer", slog.Int("tools", len(ask)), logerr.Err(err))
		return out, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || c.version != got.Version {
		c.entries, c.version = map[string]classEntry{}, got.Version
	}
	for j, t := range ask {
		c.entries[classKey(t)] = classEntry{class: got.Tools[j], at: now}
		out[at[j]] = got.Tools[j]
	}
	return out, true
}

// errNoKIFFClasses is a managed app's tools held whole: KIFF's classing
// didn't answer, and planque serves no managed tool on its own reading.
var errNoKIFFClasses = apiError{http.StatusServiceUnavailable, "KIFF's classes of this app's tools didn't answer, so none of them is listed or asked for yet; try again shortly"}

// readOf is readsOf for one tool.
func (s *Server) readOf(ctx context.Context, tenant string, t kiff.ClassifyTool) bool {
	return s.readsOf(ctx, tenant, []kiff.ClassifyTool{t})[0]
}

// classifyOf is what KIFF's classing reads of a provider's tool: its
// read-only tag (ReadOnly, as the provider sent it), never planque's mark,
// and its app as planque declares it at connect (appSlug's slugOf), which
// KIFF's tables key on.
func classifyOf(t connector.Tool) kiff.ClassifyTool {
	return kiff.ClassifyTool{VendorTool: t.Slug, Name: t.Slug, App: slugOf(t.Toolkit), Description: t.Description,
		InputSchema: t.InputSchema, OutputSchema: t.Output, ReadOnlyHint: t.ReadOnly}
}

// ToolKind is KIFF's class of a tool, as its classing answered: its class, its floor (the lowest a Card may sign it at),
// whether KIFF knows the tool at all, and whether a call of it may ever run without asking, and by what. Each is KIFF's
// own word, and none is planque's: so the list a first card is drawn from, before any sign-in, says what the Card will.
type ToolKind struct {
	Class    string `json:"class,omitempty"`
	Floor    string `json:"floor,omitempty"`
	Unknown  bool   `json:"unknown,omitempty"`
	ByItself string `json:"by_itself,omitempty"`
}

// toolKindOf is c as a list says it.
func toolKindOf(c kiff.ToolClass) ToolKind {
	return ToolKind{Class: c.Class, Floor: c.Floor, Unknown: c.Unknown, ByItself: c.ByItself}
}

// markReads sets each tool's ReadOnly to KIFF's word: a read only where KIFF
// classes it one. tools hold the provider's tags when called, and planque's
// marks after. It answers KIFF's classes, in tools' order; false when KIFF
// didn't answer for them all: the caller then serves none of them
// (errNoKIFFClasses).
func (s *Server) markReads(ctx context.Context, tenant string, tools []connector.Tool) ([]kiff.ToolClass, bool) {
	in := make([]kiff.ClassifyTool, len(tools))
	for i, t := range tools {
		in[i] = classifyOf(t)
	}
	classes, answered := s.classesOf(ctx, tenant, in)
	for i, c := range classes {
		tools[i].ReadOnly = c.Reads()
	}
	return classes, answered
}

// MarkReadsWith marks tools as markReads does, asking k's classing with key,
// for planque's offline commands (the guides): an error when KIFF doesn't
// answer, so nothing is marked on planque's own rule.
func MarkReadsWith(ctx context.Context, k *kiff.Client, tools []connector.Tool) error {
	if len(tools) == 0 {
		return nil
	}
	in := make([]kiff.ClassifyTool, len(tools))
	for i, t := range tools {
		in[i] = classifyOf(t)
	}
	got, err := k.Classify(ctx, in)
	if err != nil {
		return err
	}
	for i := range tools {
		tools[i].ReadOnly = got.Tools[i].Reads()
	}
	return nil
}

// mcpClassify is what KIFF's classing reads of one of g's server's listed
// tools: the vendor's own read-only and destructive hints, its words and
// schemas, under the app g declares at connect (appSlug).
func (s *Server) mcpClassify(g *Grant, t mcpTool) kiff.ClassifyTool {
	var hints struct {
		ReadOnly bool `json:"readOnlyHint"`
	}
	_ = json.Unmarshal(t.Annotations, &hints)
	c := kiff.ClassifyTool{VendorTool: t.Name, Name: t.Name, App: s.appSlug(g), Description: t.Description, InputSchema: t.InputSchema,
		OutputSchema: t.OutputSchema, ReadOnlyHint: hints.ReadOnly, DestructiveHint: destructiveHint(t)}
	// A managed app's tool is listed by planque's own name for it (its alias), which KIFF can't tell from another: it's
	// asked by its provider's name, as the catalog asks it (classifyOf), so KIFF answers the same before the yes and after.
	if q := g.Request.Connector; q != nil {
		if i := slices.IndexFunc(q.Tools, func(d connector.Tool) bool { return d.Alias() == t.Name }); i >= 0 {
			c.VendorTool, c.Name, c.App = q.Tools[i].Slug, q.Tools[i].Slug, slugOf(q.Tools[i].Toolkit)
		}
	}
	return c
}

// mcpReads says which of g's server's listed tools KIFF lets be signed as a
// read, by name, as listed: a request is classed again as asked
// (requestRead).
func (s *Server) mcpReads(ctx context.Context, g *Grant, listed []mcpTool) map[string]bool {
	return s.mcpClasses(ctx, g, listed).reads
}

// mcpClassed is what one asking of KIFF's classes says of g's server's listed tools, by name, as listed: which are reads
// (mcpReads), which are money lookups (mcpLookups), and each one's class (toolKindOf).
type mcpClassed struct {
	reads, lookups map[string]bool
	kinds          map[string]ToolKind
}

// mcpClasses asks KIFF's classes of g's server's listed tools once, for all three: while KIFF doesn't answer, a list
// waits out one try, not three. A tool KIFF didn't answer says no class; nor does one that takes the vendor's operation as
// an argument (takesAnOperation), since its class is the operation's, chosen only when it's asked (requestRead), and the
// class without one says what no call of it will be.
func (s *Server) mcpClasses(ctx context.Context, g *Grant, listed []mcpTool) mcpClassed {
	in := make([]kiff.ClassifyTool, len(listed))
	for i, t := range listed {
		in[i] = s.mcpClassify(g, t)
	}
	out := mcpClassed{reads: map[string]bool{}, lookups: map[string]bool{}, kinds: map[string]ToolKind{}}
	classes, answered := s.classesOf(ctx, g.Tenant, in)
	for i, c := range classes {
		out.reads[listed[i].Name], out.lookups[listed[i].Name] = c.Reads(), lookupOf(in[i], c)
		if answered && !takesAnOperation(listed[i].InputSchema) {
			out.kinds[listed[i].Name] = toolKindOf(c)
		}
	}
	return out
}

// takesAnOperation says whether a tool's input takes the vendor's operation as an argument, by the names pinnedOperation
// reads where a grant fixes one: such a tool does whatever operation it's called with.
func takesAnOperation(schema json.RawMessage) bool {
	var s struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if json.Unmarshal(schema, &s) != nil {
		return false
	}
	return slices.ContainsFunc([]string{stripeOperation, "operation", "operation_id"}, func(k string) bool { _, ok := s.Properties[k]; return ok })
}

// requestRead says whether KIFF lets t, as asked on g's server, be signed as
// a read, or granted read-only as a money lookup (lookupOf) when it isn't a
// setup read: with the operation it pins and any amount it declares, which KIFF
// reads too. A tool the server doesn't list isn't one.
func (s *Server) requestRead(ctx context.Context, g *Grant, t ToolRequest, listed []mcpTool) bool {
	read, _ := s.requestClass(ctx, g, t, listed)
	return read
}

// requestClass is requestRead with whether KIFF answered: false where the tool isn't listed or KIFF gave no class, so a
// caller that only refuses sooner (narrowedReadCheck) leaves those to the connect, which decides.
func (s *Server) requestClass(ctx context.Context, g *Grant, t ToolRequest, listed []mcpTool) (read, answered bool) {
	i := slices.IndexFunc(listed, func(l mcpTool) bool { return l.Name == t.Tool })
	if i < 0 {
		return false, false
	}
	c := s.mcpClassify(g, listed[i])
	// A narrowed tool is classed as the grant serves it: the arguments it names, nothing else
	// (schemaOver, additionalProperties false), so KIFF reads what the agent can send, never the
	// vendor's whole input. stripe_api_read pinned to GetChargesCharge with only its id is a read;
	// with the vendor's free parameters, which could carry expand, it would be money.
	if t.narrowed() {
		c.InputSchema = t.classedSchema(listed[i].InputSchema)
	}
	c.Money = movesAmount(t)
	c.Operation = pinnedOperation(t)
	c.Calls = vendorCallOf(g, t, listed[i].Method, listed[i].Path)
	classes, ok := s.classesOf(ctx, g.Tenant, []kiff.ClassifyTool{c})
	class := classes[0]
	return class.Reads() || !t.SetupReads && lookupOf(c, class), ok
}

// pinnedOperation is the operation t pins on a broad tool, as KIFF reads it
// from the connection's fixed arguments; "" when it pins none.
func pinnedOperation(t ToolRequest) string {
	for _, k := range []string{stripeOperation, "operation", "operation_id"} {
		var op string
		if json.Unmarshal(t.Fixed[k], &op) == nil && op != "" {
			return op
		}
	}
	return ""
}

// classedSchema is what KIFF classes a narrowed tool by: the schema its grant
// serves (schemaOver), and each argument the grant fixes, at its path, named
// beside them. A fixed argument is declared: KIFF reads every name at any
// depth, so a grant that fixes one a reviewed row holds (Stripe's expand)
// isn't that row's read, even though the agent can't set it.
func (t ToolRequest) classedSchema(vendor json.RawMessage) json.RawMessage {
	var schema map[string]any
	if json.Unmarshal(t.schemaOver(vendor), &schema) != nil {
		return t.schemaOver(vendor)
	}
	// Each argument the request gave no words for is classed by the vendor's own description of its field, as KIFF classes
	// the whole tool by them: a search's query said to be a search is a read, where a bare query could be a document to run.
	// Only KIFF reads these: the schema the agent is served keeps the request's words alone (schemaOver).
	if props, _ := schema["properties"].(map[string]any); props != nil {
		for name, a := range t.Arguments {
			p, _ := props[name].(map[string]any)
			if _, has := p["description"]; p == nil || has {
				continue
			}
			if d := vendorDescription(vendor, a.Path); d != "" {
				p["description"] = d
			}
		}
	}
	for _, path := range slices.Sorted(maps.Keys(t.Fixed)) {
		parts, ok := pathParts(path)
		if !ok {
			continue
		}
		at := schema
		for i, part := range parts {
			props, _ := at["properties"].(map[string]any)
			if props == nil {
				props = map[string]any{}
				at["properties"] = props
			}
			next, _ := props[part].(map[string]any)
			if next == nil {
				next = map[string]any{}
				props[part] = next
			}
			if i < len(parts)-1 {
				next["type"], next["additionalProperties"] = "object", false
			} else {
				next["const"] = t.Fixed[path]
			}
			at = next
		}
	}
	b, _ := json.Marshal(schema)
	return b
}

// narrowedReadCheck refuses, at the ask, a tool asked read-only and narrowed that KIFF classes as no read in the very form
// the connect will class (requestClass, over the sign-in's own listing), so its person's yes never meets that refusal after
// it. It only refuses sooner: where the listing can't be read or KIFF gives no answer, it says nothing, and the connect,
// which always decides, decides.
func (s *Server) narrowedReadCheck(ctx context.Context, g *Grant, tools []ToolRequest) *toolRefusal {
	var narrowed []ToolRequest
	for _, t := range tools {
		if t.ReadOnly && t.narrowed() {
			narrowed = append(narrowed, t)
		}
	}
	if g == nil || len(narrowed) == 0 {
		return nil
	}
	listed, _, why := s.signedInTools(ctx, g)
	if why != "" {
		return nil
	}
	return s.narrowedReadsRefused(ctx, g, narrowed, listed)
}

// narrowedReadsRefused is narrowedReadCheck over a listing already read: each of tools KIFF answers as no read, in the
// form the connect classes, is refused; one it gives no answer for, or that isn't listed, is left to the connect.
func (s *Server) narrowedReadsRefused(ctx context.Context, g *Grant, tools []ToolRequest, listed []mcpTool) *toolRefusal {
	var refused faults
	for _, t := range tools {
		if read, answered := s.requestClass(ctx, g, t, listed); answered && !read {
			refused.add(&toolRefusal{Tool: refTool(t), Field: "read_only", Msg: notReadOnly(g, t.Tool)})
		}
	}
	return refused.refusal()
}
