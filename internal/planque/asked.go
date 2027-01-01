package planque

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/profile"
)

// maxTools is the most tools one connection takes.
const maxTools = 20

// askedTools is a request for tools with what their app says of them. Each way to ask only finds the second: a server to
// sign in to, a registered app, a key, a sign-in or key that's there, a connection whose tools are set. What's wrong with
// it is found in one place (refused), so a check runs for every way in, and a request is refused once, for all of it.
type askedTools struct {
	tenant, agent, kind, server string
	// field is where the request names a tool: tools, or tool where they're set.
	field string
	tools []ToolRequest
	// reviewed says the tools are a catalog entry's own, titled when it was reviewed.
	reviewed bool
	// already is what the way in found by itself.
	already faults

	// profile is the request's, and byProfile says one was sent. misfit is why it doesn't fit the tools: what they move and
	// act on is the profile's to say, so nothing that rests on it is judged until it fits.
	profile   json.RawMessage
	byProfile bool
	misfit    *toolRefusal

	// on is the connection whose sign-in or key it uses, nil before there's one, and approved what that was approved with.
	on       *Grant
	approved []ToolRequest
	// fieldsLater leaves an operation's account and fields to its first call (fieldsHold).
	fieldsLater bool

	// unread is why the app's description couldn't be read: the tools are judged by themselves then.
	unread *toolRefusal
	// snap is an API's description. listed is the app's list as it's kept, nil where nothing listed it yet, and classed says
	// its reads are those KIFF classes. names are the tools it lists now, none where that wasn't read.
	snap    *openapi.Snapshot
	listed  []CatalogTool
	classed bool
	names   []string
}

// lists says the app has t, as far as anything was read of it.
func (q *askedTools) lists(t ToolRequest) bool {
	return (len(q.names) == 0 || slices.Contains(q.names, t.Tool)) && (q.snap == nil || operationOf(q.snap, t.Tool) >= 0)
}

// ofApp are those of tools more can be said of: the app lists it, and planque would serve it.
func (q *askedTools) ofApp(tools []ToolRequest) []ToolRequest {
	return slices.DeleteFunc(slices.Clone(tools), func(t ToolRequest) bool {
		return !q.lists(t) || bankApproval(t.Tool)
	})
}

// refused is everything that keeps q's tools from being asked for, in one answer, or nil. It pins each tool to its
// connection's account and mode and marks its text fields, as they're signed. The error is a failed read of planque's own.
func (s *Server) refused(ctx context.Context, q askedTools) (*toolRefusal, error) {
	markDescription(q.snap, q.tools)
	wrong := append(slices.Clone(q.already), q.unread, q.misfit)
	if q.misfit == nil {
		vendorShaped(q.tools, q.listed)
		wrong.add(checkTools(q.agent, q.tools))
		wrong.add(unitInvalid(q.tools))
	}
	wrong.add(toolsCheck(q.tools, q.field))
	wrong.add(oneOfWithoutKey(q.kind, q.tools))
	if !q.reviewed {
		// An agent's own ask names each tool by what it does: the owner's approval, KIFF's Card and the record read the
		// title, never the tool's name.
		wrong.add(inWords(untitledTools(q.tools)))
	}
	if q.unread != nil || len(q.tools) > maxTools {
		return wrong.refusal(), nil
	}

	// What the app's own word says of them.
	var byApp faults
	if q.snap != nil && q.misfit == nil {
		byApp.add(apiToolsCheck(q.snap, q.tools))
	}
	byApp.add(q.unlisted())
	if q.classed {
		byApp.add(byApp.beside(readOnlyCheck(q.on, q.ofApp(q.tools), q.listed)))
		// A narrowed read, classed now as the connect will class it: refused here, or left to the connect.
		byApp.add(byApp.beside(s.narrowedReadCheck(ctx, q.on, q.ofApp(q.tools))))
	}
	if !q.fieldsLater {
		held := q.tools
		if q.on != nil {
			var r *toolRefusal
			s.knowsMode(ctx, q.on, vendorToolsOf(q.tools))
			held, r = pinAccount(q.on, q.tools)
			byApp.add(r)
		}
		r, err := s.operationsCheck(ctx, q.on, q.approved, q.ofApp(held))
		if err != nil {
			return nil, err
		}
		byApp.add(r)
	}
	wrong = append(wrong, byApp...)
	if q.misfit != nil {
		return wrong.refusal(), nil
	}

	// What they move and what they write.
	known := q.ofApp(q.tools)
	var pinned []CatalogTool
	if q.snap != nil {
		pinned = q.listed
	}
	wrong.add(moneyUnitRefusal(known, pinned, q.byProfile))
	if q.kind != KindBrowser && (q.on == nil || floorRoute(q.on)) {
		wrong.add(s.floorCheck(q.tenant, q.server, known, q.field, q.listed))
	}
	// Its words are read from the arguments it's set with, so one whose arguments its app refuses is read once they're right.
	if q.snap != nil {
		wrong.add(byApp.beside(markTextFields(q.snap, q.tools)))
	}
	wrong.add(byApp.beside(fixedWordsListed(known, q.listed, func(t ToolRequest) bool { return s.lineDue(ctx, q.snap != nil, q.profile, t) })))
	return wrong.refusal(), nil
}

// vendorToolsOf are the vendor's own names of tools.
func vendorToolsOf(tools []ToolRequest) []string {
	out := make([]string, len(tools))
	for i, t := range tools {
		out[i] = t.Tool
	}
	return out
}

// unlisted is the refusal of tools the app doesn't list, with what it lists. One an API's description lacks is
// apiToolsCheck's to say, and a managed app's is said as its definitions are read (selectConnectorTools).
func (q *askedTools) unlisted() *toolRefusal {
	if q.on == nil || q.on.Request.Connector != nil || len(q.names) == 0 {
		return nil
	}
	var none []ToolRequest
	var said []string
	for _, t := range q.tools {
		if !slices.Contains(q.names, t.Tool) && !slices.Contains(said, t.Tool) && (q.snap == nil || operationOf(q.snap, t.Tool) >= 0) {
			none, said = append(none, t), append(said, t.Tool)
		}
	}
	if len(none) == 0 {
		return nil
	}
	lists := strings.Join(q.names, ", ")
	return &toolRefusal{Code: CodeCoachRequest, Tool: refTool(none[0]), Field: "tool", Want: lists,
		Msg: serverOf(q.on) + " has no tool named " + strings.Join(said, ", ") + " now; it lists: " + lists + ". Read grant " + q.on.ID + "'s catalog and take a name from it"}
}

// profileMisfit is why sent, a request's profile, can't be taken with its tools, as one of the request's faults: each of why.
// Where none was sent, or it can't be read, it's said once what a profile holds, for these tools and what's known of it, and
// what was found wrong: nobody is told the form anywhere else, and one who learns it a refusal at a time gives up first.
func profileMisfit(sent json.RawMessage, known profile.Profile, tools []ToolRequest, why ...error) *toolRefusal {
	shape := func() string {
		names := make([]string, len(tools))
		for i, t := range tools {
			names[i] = cmpName(t)
		}
		return ". It's this, with what each field holds between < and >: " + profile.Shape(known, names)
	}
	if len(sent) == 0 {
		return &toolRefusal{Field: "profile", Msg: "these tools go with a profile, which says what each does and is approved with them, and none was sent" + shape()}
	}
	wrong := profile.Faults(sent)
	if len(wrong) > 0 {
		return &toolRefusal{Field: "profile", Msg: "the profile can't be read: " + eachOnce(wrong) + shape()}
	}
	return &toolRefusal{Field: "profile", Msg: eachOnce(why)}
}

// eachOnce is each of errs, and one that two checks found is said once.
func eachOnce(errs []error) string {
	var said []string
	for _, err := range errs {
		if err != nil && !slices.Contains(said, err.Error()) {
			said = append(said, err.Error())
		}
	}
	all, left := "", len(said)
	for _, one := range said {
		if len(one) > maxFaultWords/8 {
			one = strings.ToValidUTF8(one[:maxFaultWords/8], "") + "…" // a name of its sender's, as long as they like
		}
		if len(all)+len(one) > maxFaultWords/2 {
			return all + "; and " + strconv.Itoa(left) + " more"
		}
		all, left = strings.TrimPrefix(all+"; "+one, "; "), left-1
	}
	return all
}

// operationOf is where snap has the operation, or -1.
func operationOf(snap *openapi.Snapshot, name string) int {
	return slices.IndexFunc(snap.Operations, func(o openapi.Operation) bool { return o.Name == name })
}

// readOnlyCheck says which of tools are asked read-only and aren't one, as listed classes them. Read-only is the vendor's
// word, never the asking agent's: the owner reads "reads only", and KIFF treats it as a read (kiff/agents#139).
func readOnlyCheck(g *Grant, tools []ToolRequest, listed []CatalogTool) *toolRefusal {
	var refused faults
	for _, t := range tools {
		i := slices.IndexFunc(listed, func(c CatalogTool) bool { return c.Name == t.Tool })
		if i >= 0 && t.ReadOnly && !readOnlyAsAsked(t, listed[i]) {
			refused.add(&toolRefusal{Tool: refTool(t), Field: "read_only", Msg: notReadOnly(g, t.Tool)})
		}
	}
	return refused.refusal()
}
