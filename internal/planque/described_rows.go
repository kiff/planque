package planque

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// describedRow is a reviewed money call on a vendor's API, reached with a person's own key. It's matched by the exact
// address and method the call goes to, never by its name or by what a description says of it, since whoever asks names
// the description. It's served only narrowed, and only to what the row knows: a field the vendor adds, or one that sends
// the money to somebody else, is on neither list, so it can't be set.
type describedRow struct {
	method, url string
	// amount is the field the money is in, which the taf sets and KIFF counts; currency the one that says in what, fixed.
	amount, currency string
	// sets are the other fields a taf may set, fixes those only the grant may, so its person reads them in the approval.
	sets, fixes []string
}

// describedRows are the reviewed calls. Stripe's payment (docs.stripe.com/api/payment_intents/create, read 22 December
// 2026): left out are what pays somebody else (transfer_data, on_behalf_of, application_fee_amount, transfer_group), a
// card's own details (payment_method_data), and where a browser goes after (return_url).
var describedRows = []describedRow{{
	method: "POST", url: "https://api.stripe.com/v1/payment_intents", amount: "amount", currency: "currency",
	sets:  []string{"customer", "description", "metadata", "payment_method", "receipt_email", "statement_descriptor_suffix"},
	fixes: []string{"automatic_payment_methods", "capture_method", "confirm", "error_on_requires_action", "off_session"},
}}

// describedRowOf is the row of op, called at base, if it has one.
func (s *Server) describedRowOf(base string, op CatalogTool) (describedRow, bool) {
	at := strings.TrimRight(base, "/") + "/" + strings.TrimLeft(op.Path, "/")
	if s.stripeAPIAt != "" { // tests alone: a stand-in for Stripe's API
		at = strings.Replace(at, s.stripeAPIAt, "https://api.stripe.com", 1)
	}
	i := slices.IndexFunc(describedRows, func(r describedRow) bool { return r.method == strings.ToUpper(op.Method) && r.url == at })
	if i < 0 {
		return describedRow{}, false
	}
	return describedRows[i], true
}

// why says what t must change to be served by the row, every fault at once, or "".
func (r describedRow) why(t ToolRequest) string {
	var faults []string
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
