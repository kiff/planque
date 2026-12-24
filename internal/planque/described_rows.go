package planque

import (
	"encoding/json"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
)

// describedRow is a reviewed call on a vendor's API, reached with a person's own key. It's found by where the call goes,
// never by its name or by what a description says of it, since whoever asks names the description. A money call is served
// only narrowed, and only to what the row knows: a field the vendor adds, or one that sends the money to somebody else, is
// on neither list, so it can't be set.
type describedRow struct {
	// method, and the address as whereItGoes writes it.
	method, address string
	// name is what the call goes by in KIFF: the one its tables have it under.
	name string
	// never says why the call is served to nobody.
	never string
	// amount is the field the money is in, which the taf sets and KIFF counts; currency the one that says in what, fixed.
	amount, currency string
	// sets are the other fields a taf may set, fixes those only the grant may, so its person reads them in the approval.
	sets, fixes []string
}

// describedRows are the reviewed calls, from Stripe's published description (github.com/stripe/openapi, its version
// 2026-09-30.endive). Left out of the payment are what pays somebody else (transfer_data, on_behalf_of, application_fee_amount, transfer_group), a card's
// own details (payment_method_data), and where a browser goes after (return_url).
var describedRows = []describedRow{{
	method: "POST", address: "api.stripe.com/v1/payment_intents", name: "STRIPE_CREATE_PAYMENT_INTENT", amount: "amount", currency: "currency",
	sets:  []string{"customer", "description", "metadata", "payment_method", "statement_descriptor_suffix"},
	fixes: []string{"automatic_payment_methods", "capture_method", "confirm", "error_on_requires_action", "off_session", "receipt_email"},
}, {
	method: "POST", address: "api.stripe.com/v1/forwarding/requests",
	never: "sends a card's details to an address the call names",
}}

// whereItGoes is the one way to write the host and path of an address: lower case, with no port the scheme implies, no
// zero before a port, no dot at the host's end, no escape, no empty, "." or ".." step, and no query. A host with other
// letters than plain ones never gets here (rest.CheckURL).
func whereItGoes(u *url.URL) string {
	host := strings.TrimRight(strings.ToLower(u.Hostname()), ".")
	if p := strings.TrimLeft(u.Port(), "0"); p != "" && p != "443" {
		host += ":" + p
	}
	return host + strings.ToLower(path.Clean("/"+u.Path))
}

// pathParameter is a part of an operation's path that each call fills in.
var pathParameter = regexp.MustCompile(`\{[^{}]*\}`)

// describedRowOf is the row of the call op makes at base, if one could be: a path with a parameter in it is every address
// the parameter can make. whole says it goes to the row's address and nowhere else, with nothing added in the query.
func describedRowOf(base string, op CatalogTool) (row describedRow, whole, found bool) {
	b, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return describedRow{}, false, false
	}
	// A parameter's place is kept through the parsing by a letter no address of ours has.
	const filled = "\uE000"
	written, _, asks := strings.Cut(pathParameter.ReplaceAllString(op.Path, filled), "?")
	p, err := url.PathUnescape(written)
	if err != nil {
		return describedRow{}, false, false // no call can be made of it either (openapi's Request)
	}
	at := *b
	at.Path, at.RawPath = b.Path+"/"+p, ""
	parts := strings.Split(whereItGoes(&at), filled)
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	goes := regexp.MustCompile("^" + strings.Join(parts, ".+") + "$")
	for _, r := range describedRows {
		if strings.EqualFold(r.method, op.Method) && goes.MatchString(r.address) {
			return r, len(parts) == 1 && b.RawQuery == "" && !asks, true
		}
	}
	return describedRow{}, false, false
}

// reviewedCall is the name t goes by in KIFF when it's a reviewed call on a person's own key, made as its row takes it, or "".
// The name it's asked for by is whoever asked's, in any language, so it says nothing of what the call does. Its app isn't
// said: KIFF's rules for all of an app's calls are about fields this one can't send, and its person would read of them.
func reviewedCall(g *Grant, t GrantedTool) string {
	if g.Request.API == nil || t.Method == "" {
		return ""
	}
	row, whole, found := describedRowOf(g.Request.API.Base, vendorTool(g, t))
	if !found || row.why(t.ToolRequest, whole) != "" {
		return ""
	}
	return row.name
}

// why says what t must change to be served by the row, every fault at once, or "". whole is describedRowOf's.
func (r describedRow) why(t ToolRequest, whole bool) string {
	if r.never != "" {
		return t.Tool + " " + r.never + ": it's held"
	}
	var faults []string
	if !whole {
		faults = append(faults, "ask for the operation whose path is "+r.address+" itself, with no parameter in it and no query")
	}
	if a, ok := t.Arguments[t.AmountArg]; !ok || a.Path != r.amount || t.AmountArg == "" {
		faults = append(faults, "name the argument at "+r.amount+" in amount_argument, so KIFF counts it")
	}
	var currency string
	if json.Unmarshal(t.Fixed[r.currency], &currency) != nil || currency == "" {
		faults = append(faults, "fix "+r.currency+" in fixed_arguments")
	} else if !strings.EqualFold(currency, t.AmountUnit) {
		faults = append(faults, "make amount_unit the fixed "+r.currency+", "+currency)
	}
	var not, only []string
	for _, name := range slices.Sorted(maps.Keys(t.Arguments)) {
		switch top, _, _ := strings.Cut(t.Arguments[name].Path, "."); {
		case top == r.amount && name == t.AmountArg, slices.Contains(r.sets, top):
		case top == r.currency, slices.Contains(r.fixes, top):
			only = append(only, top)
		default:
			not = append(not, top)
		}
	}
	for _, p := range slices.Sorted(maps.Keys(t.Fixed)) {
		if top, _, _ := strings.Cut(p, "."); top != r.currency && !slices.Contains(r.sets, top) && !slices.Contains(r.fixes, top) {
			not = append(not, top)
		}
	}
	if len(only) > 0 {
		faults = append(faults, "fix these in fixed_arguments, never leave them to the taf: "+strings.Join(only, ", "))
	}
	if len(not) > 0 {
		faults = append(faults, "leave out "+strings.Join(not, ", "))
	}
	if len(faults) == 0 {
		return ""
	}
	return t.Tool + " takes a payment, so it's served narrowed: " + strings.Join(faults, "; ") + ". In arguments the taf may set " +
		r.amount + ", " + strings.Join(r.sets, ", ") + "; fixed_arguments may also hold " + r.currency + ", " + strings.Join(r.fixes, ", ")
}
