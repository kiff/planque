package planque

import (
	"net/http"
	"slices"
	"strconv"
	"strings"
)

// toolRefusal is why planque refused a connection's tools, for the agent that
// fixes the request: a stable code, the tool and field at fault, the form
// planque wants there, and the words. The person never reads it: the agent
// turns it into plain words.
type toolRefusal struct {
	Msg   string `json:"error"`
	Code  string `json:"code,omitempty"`
	Tool  string `json:"tool,omitempty"`
	Field string `json:"field,omitempty"`
	Want  string `json:"want,omitempty"`
	// Shape is a refused argument's declaration by its keys and types alone
	// (argShape), for planque's log: what was refused can be read without
	// the request's body.
	Shape string `json:"shape,omitempty"`
	// Also are the request's other faults, each with its own code and field, when it has more than one. Msg says them too:
	// it's all an agent may read.
	Also []*toolRefusal `json:"also,omitempty"`
	// each is every fault this refusal was put together from, itself first, or none.
	each faults
}

// faults are what's wrong with a request, in the order found. A request is refused once, for all of them: an agent told
// of one at a time asks again for each, and the person waits.
type faults []*toolRefusal

// add keeps r, when there's one.
func (f *faults) add(r *toolRefusal) { *f = append(*f, r) }

// beside is r without its faults on a tool one of f is already about: the first is put right before more is said of it.
func (f faults) beside(r *toolRefusal) *toolRefusal {
	about := map[string]bool{}
	for _, had := range f.each() {
		about[had.Tool] = had.Tool != ""
	}
	var rest faults
	for _, more := range (faults{r}).each() {
		if !about[more.Tool] {
			rest.add(more)
		}
	}
	return rest.refusal()
}

// each is every fault of f by itself, those put together already taken apart.
func (f faults) each() faults {
	var each faults
	for _, r := range f {
		switch {
		case r == nil:
		case r.each != nil:
			each = append(each, r.each...)
		default:
			each = append(each, r)
		}
	}
	return each
}

// maxFaultWords bounds what one refusal says, in bytes: an agent's engine cuts a longer answer, and what's cut is lost
// in silence. The faults past it are counted.
const maxFaultWords = 12 << 10

// refusal is the one answer for all of them: the first as it is, and the others after it. Nil with none.
func (f faults) refusal() *toolRefusal {
	each := f.each()
	if len(each) == 0 {
		return nil
	}
	one := *each[0]
	if len(each) == 1 {
		return &one
	}
	one.Also, one.each = each[1:], each
	one.Msg = strings.TrimSuffix(one.Msg, ".") + ". Also put right, in the same request:"
	for i, r := range one.Also {
		if len(one.Msg)+len(r.Msg) > maxFaultWords {
			one.Msg += " and " + strconv.Itoa(len(one.Also)-i) + " more."
			one.Also = one.Also[:i]
			break
		}
		one.Msg += " (" + strconv.Itoa(i+2) + ") " + strings.TrimSuffix(r.Msg, ".") + "."
	}
	return &one
}

// inWords is a fault that has no code of its own, or nil when msg says nothing.
func inWords(msg string) *toolRefusal {
	if msg == "" {
		return nil
	}
	return &toolRefusal{Msg: msg}
}

func (r *toolRefusal) Error() string { return r.Msg }

// writeRefusal answers a refusal as 400 with its code and fields.
func writeRefusal(w http.ResponseWriter, r *toolRefusal) {
	writeJSON(w, http.StatusBadRequest, r)
}

// The codes a refusal of a connection's tools carries. They are stable: an
// agent acts on them, so a code is never renamed or reused for another fault.
// Field is the argument, pin or lookup at fault, when there is one.
const (
	// checkTools
	refAgentRequired       = "agent_required"         // no agent named
	refTooManyTools        = "too_many_tools"         // more than 20 tools
	refToolName            = "tool_name"              // a tool or its name isn't a valid name
	refToolTwice           = "tool_twice"             // the same tool name twice
	refToolTitle           = "tool_title"             // a title not on one line, or over 100 characters
	refTitleTwice          = "title_twice"            // two tools with the same title
	refReadOnlyMovesAmount = "read_only_moves_amount" // a read-only tool that moves an amount
	refIdempotencyReserved = "idempotency_reserved"   // amount_argument is planque's own idempotency argument
	refSetupReadsNotRead   = "setup_reads_not_read"   // setup_reads on a tool that isn't read-only
	refSetupReadsAlone     = "setup_reads_alone"      // setting tools that are all setup reads: they go with the taf's tools, in one approval
	refSetupReadsLeftOut   = "setup_reads_left_out"   // a reused sign-in's first tools without the Setup reads asked with it

	// checkNarrowing, checkPin
	refPinShape         = "pin_shape"         // a pin's path isn't a dotted path, or its value isn't JSON; field = the pin
	refArgumentName     = "argument_name"     // an argument's name isn't valid
	refArgumentType     = "argument_type"     // an argument's type isn't one planque takes
	refArgumentSchema   = "argument_schema"   // an argument's reviewed schema is wrong, or a scalar has one
	refArgumentOneOf    = "argument_one_of"   // an argument's one_of is malformed
	refArgumentPath     = "argument_path"     // an argument's path isn't a dotted path
	refArgumentOverlap  = "argument_overlap"  // two arguments or pins at overlapping paths
	refAmountArgument   = "amount_argument"   // amount_argument isn't one of the tool's arguments of the right type
	refAmountUnit       = "amount_unit"       // amount_unit and amount_scale aren't what KIFF takes (contract.CheckUnit)
	refResourceArgument = "resource_argument" // resource_argument isn't valid, or not one of the tool's string arguments

	// checkLookups, checkOneOf
	refLookup = "lookup" // a unit_lookup or amount_lookup is incomplete or names no read; field = the lookup or its subfield
	refOneOf  = "one_of" // an argument's one_of names no read-only tool of the request

	// apiToolsCheck: the tools against the API's operations
	refNoOperation      = "no_operation"      // the API has no operation by the tool's name; field = the tool
	refNotARead         = "not_a_read"        // a read-only tool on an operation that isn't GET or HEAD
	refPinUnknown       = "pin_unknown"       // a pin isn't one of the operation's arguments; field = the pin
	refArgumentUnknown  = "argument_unknown"  // an argument's path isn't one of the operation's arguments
	refUnwritable       = "unwritable"        // the description doesn't say how a nested argument is written in its form or query; field = it
	refRequiredArgument = "required_argument" // a narrowed tool leaves out an argument the operation requires
	refTextUnclear      = "text_unclear"      // a write that reaches someone, with no text-named argument and more free strings than disclose takes; tool = it
	refWordsFixed       = "words_fixed"       // a write whose every word the request fixes, where the AI disclosure is due: it has no field

	// unlisted: the tools against the list of the app that's signed in to

	// notServed: a managed app's tool planque never serves (connector.NeverServed)
	refToolNotServed = "tool_not_served" // tool = its slug; field = "tools" (a catalog request) or "tool" (setting tools); a broad write narrowed to an operation in describer.Never: tool = its name, field = the operation's argument
)

// notServed refuses a managed app's tool planque never serves, slug the
// tool and field where the request named it.
func notServed(slug, field string) *toolRefusal {
	return &toolRefusal{Code: refToolNotServed, Tool: slug, Field: field, Want: "another of the app's tools",
		Msg: slug + " is never served: it moves money or closes a bill for good (voiding, deleting, finalizing, paying or writing off), so planque refuses it on this app; leave it out"}
}

// setupReadsAlone refuses setting tools that are all the asking agent's own
// reads: an approval for those alone is one more tap for the owner, and
// gives the taf nothing. They ride the request that sets the taf's tools,
// which the owner approves once, with its Card. A vendor's describing tool
// (stripe_api_details) is no exception: planque reads an operation's fields
// with it by itself (operationsCheck).
func setupReadsAlone(tools []ToolRequest) *toolRefusal {
	if len(tools) == 0 || slices.ContainsFunc(tools, func(t ToolRequest) bool { return !t.SetupReads }) {
		return nil
	}
	return &toolRefusal{Code: refSetupReadsAlone, Field: "setup_reads", Want: "the taf's tools in the same request",
		Msg: "setup_reads go with the taf's tools: add these reads in the request that sets the taf's tools, so the owner approves them once with its Card, never in an approval of their own"}
}
