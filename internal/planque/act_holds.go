package planque

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// actHold is a field of a vendor's operation that decides what else the vendor does by itself after the call, and that a
// grant may hold at one value alone. Finalising an invoice makes it a bill; with auto_advance Stripe may then charge its
// customer by itself, and its reference doesn't say what a call that leaves the field out does. So the operation is granted
// only with the field held, its person reads that in the approval, and KIFF is told it as one of the tool's fixed arguments
// (kiffFixed): KIFF classes the act by the value it holds, and never by this list.
type actHold struct {
	tool, operation, path string
	value                 json.RawMessage
	// method and address are the same call on the vendor's API, reached with a person's own key: there the operation is a tool
	// itself, found by where it goes (heldAt), and its field stands at the top. An address has filled for a part each call fills in.
	method, address string
	// name and text are the field as KIFF holds it: an argument at the top, given text, the one form KIFF takes from a relay.
	name, text string
	// why ends the refusal of a request that doesn't hold it.
	why string
}

var actHolds = []actHold{{
	tool: stripeWrite, operation: "PostInvoicesInvoiceFinalize", path: narrowedParams + ".auto_advance", value: json.RawMessage(`false`),
	method: "POST", address: "api.stripe.com/v1/invoices/" + filled + "/finalize",
	name: "auto_advance", text: "false",
	why: "with it Stripe may charge the invoice's customer by itself, and finalising is only making the draft a bill. Taking the payment is another step, with its own line on the Card",
}}

// operationID is a vendor's operation id as its describing tool writes one: a method and a path, each word with its capital.
var operationID = regexp.MustCompile(`^[A-Z][A-Za-z0-9]*$`)

// actHoldOf is the row of the operation t is narrowed to. Another spelling of the operation has the same row, and
// checkHeld refuses the spelling.
func actHoldOf(t ToolRequest) (actHold, bool) {
	_, op, _, ok := narrowedTo(t)
	if !ok {
		return actHold{}, false
	}
	for _, h := range actHolds {
		if h.tool == t.Tool && strings.EqualFold(h.operation, op) {
			return h, true
		}
	}
	return actHold{}, false
}

// checkHeld says what is wrong with the operation a broad tool is narrowed to: an id that isn't written as the vendor writes
// it, since KIFF classes by it and the vendor runs it; or a field its row holds that the request leaves out, fixes at another
// value or leaves to the taf.
func checkHeld(t ToolRequest) *toolRefusal {
	d, op, _, ok := narrowedTo(t)
	if !ok {
		return nil
	}
	tool := refTool(t)
	h, held := actHoldOf(t)
	if !operationID.MatchString(op) || held && op != h.operation {
		return &toolRefusal{Code: refPinShape, Tool: tool, Field: d.OpArg, Want: "the operation's id as " + d.Tool + " writes it",
			Msg: fmt.Sprintf("%s: %s %q isn't an operation's id as the vendor writes it: give it exactly as %s or the app's guide has it, capitals too", tool, d.OpArg, op, d.Tool)}
	}
	if !held {
		return nil
	}
	if _, taken := t.Arguments[h.name]; taken || !sameJSON(t.Fixed[h.path], h.value) {
		return &toolRefusal{Code: refPinShape, Tool: tool, Field: h.path, Want: h.path + " fixed to " + string(h.value),
			Msg: tool + ": " + h.says(op, h.path)}
	}
	return nil
}

// says is what a request that doesn't hold h's field at path has to do.
func (h actHold) says(op, path string) string {
	return fmt.Sprintf("%s is granted only with %s fixed to %s in fixed_arguments, and no argument of the taf's named %s: %s", op, path, h.value, h.name, h.why)
}

// heldAt is what checkHeld asks, of an operation of the vendor's own description at base: whether a call of op can go to a held
// act's address, however either is filled in, and t doesn't hold its field. "" when there's nothing to say.
func heldAt(base string, op CatalogTool, t ToolRequest) string {
	at, _, ok := addressOf(base, op)
	if !ok {
		return ""
	}
	for _, h := range actHolds {
		if !strings.EqualFold(h.method, op.Method) || !filledIn(at).MatchString(h.address) && !filledIn(h.address).MatchString(at) {
			continue
		}
		if taken, _ := t.settable(h.name); taken != "" || !sameJSON(t.Fixed[h.name], h.value) {
			return h.says(t.Tool, h.name)
		}
	}
	return ""
}
