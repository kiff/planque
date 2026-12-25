package profile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/jcs"
)

// These are KIFF's synthetic kiff.profile.v1 / kiff.words.v1 vectors.
func TestContractVectors(t *testing.T) {
	files, err := filepath.Glob("testdata/*.expected.json")
	if err != nil || len(files) != 8 {
		t.Fatal("missing contract vectors")
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			raw, err := os.ReadFile(strings.Replace(file, ".expected.json", ".json", 1))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := Parse(raw); err != nil {
				t.Fatal(err)
			}
			expected, _ := os.ReadFile(file)
			var want struct {
				ProfileSHA256 string          `json:"profile_sha256"`
				Words         json.RawMessage `json:"words"`
				WordsSHA256   string          `json:"words_sha256"`
			}
			if err := json.Unmarshal(expected, &want); err != nil {
				t.Fatal(err)
			}
			digest, err := Digest(raw)
			if err != nil || digest != want.ProfileSHA256 {
				t.Fatalf("profile digest: %s %v", digest, err)
			}
			words, err := jcs.SHA256(want.Words)
			if err != nil || words != want.WordsSHA256 {
				t.Fatalf("words digest: %s %v", words, err)
			}
		})
	}
}

func TestProfileRefusesUnknownAndTrailingFields(t *testing.T) {
	raw, _ := os.ReadFile("testdata/holded-invoices.json")
	for _, changed := range []string{strings.Replace(string(raw), `"v":`, `"unknown":true,"v":`, 1), string(raw) + " null", string(raw) + " {}"} {
		if _, err := Parse([]byte(changed)); err == nil {
			t.Fatal("accepted an ambiguous or unknown contract value")
		}
	}
}

// An operation may say where the owner looks at the vendor's record of its
// resource (record_url, reviewed catalog only) and which read gives the
// resource's own name (label_read); the id is path-escaped into the address.
func TestRecordURLAndLabelRead(t *testing.T) {
	raw, _ := os.ReadFile("testdata/stripe-refunds.json")
	with := func(changes map[string]any, source string) ([]byte, error) {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		if source != "" {
			p["source"] = source
			delete(p, "catalog_entry")
		}
		ops := p["operations"].([]any)
		for _, o := range ops {
			op := o.(map[string]any)
			if op["tool"] == "create_refund" {
				for k, v := range changes {
					op[k] = v
				}
			}
		}
		out, _ := json.Marshal(p)
		_, err := Parse(out)
		return out, err
	}
	good := map[string]any{"record_url": "https://dashboard.stripe.com/payments/{resource}", "label_read": map[string]any{"tool": "get_payment_intent", "args": map[string]string{"payment_intent": "$args.payment_intent"}, "path": "description"}}
	if _, err := with(good, ""); err != nil {
		t.Fatalf("a record_url and a label_read on a catalog profile: %v", err)
	}
	for name, c := range map[string]struct {
		changes map[string]any
		source  string
		want    string
	}{
		"a drafted profile's record_url":  {map[string]any{"record_url": "https://dashboard.stripe.com/payments/{resource}"}, "drafted", "reviewed catalog only"},
		"http":                            {map[string]any{"record_url": "http://dashboard.stripe.com/payments/{resource}"}, "", "https"},
		"credentials in it":               {map[string]any{"record_url": "https://user:pw@dashboard.stripe.com/{resource}"}, "", "no credentials"},
		"two placeholders":                {map[string]any{"record_url": "https://dashboard.stripe.com/{resource}/{resource}"}, "", "at most once"},
		"another brace":                   {map[string]any{"record_url": "https://dashboard.stripe.com/{account}/payments"}, "", "only placeholder"},
		"the placeholder as the host":     {map[string]any{"record_url": "https://{resource}/payments"}, "", "path"},
		"the placeholder in the query":    {map[string]any{"record_url": "https://dash.example.com/resources/view?id={resource}"}, "", "path"},
		"the placeholder in the fragment": {map[string]any{"record_url": "https://dash.example.com/resource#{resource}"}, "", "path"},
		"a label_read that is a write":    {map[string]any{"label_read": map[string]any{"tool": "create_refund", "path": "id"}}, "", "is a write"},
		"a label_read's bad path":         {map[string]any{"label_read": map[string]any{"tool": "get_payment_intent", "path": "../x"}}, "", "dotted path"},
	} {
		if _, err := with(c.changes, c.source); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
	}
	// A label_read needs a resource: list_contacts in another vector has none.
	raw2, _ := os.ReadFile("testdata/holded-invoices.json")
	var p map[string]any
	_ = json.Unmarshal(raw2, &p)
	for _, o := range p["operations"].([]any) {
		if op := o.(map[string]any); op["tool"] == "list_contacts" {
			op["label_read"] = map[string]any{"tool": "list_contacts", "path": "name"}
		}
	}
	out, _ := json.Marshal(p)
	if _, err := Parse(out); err == nil || !strings.Contains(err.Error(), "needs a resource") {
		t.Errorf("a label_read on an operation without a resource: %v", err)
	}
	// The id is path-escaped into the address: it can't leave the vendor's host or path.
	for id, want := range map[string]string{
		"pi_3Abc":          "https://dashboard.stripe.com/payments/pi_3Abc",
		"../../admin":      "https://dashboard.stripe.com/payments/..%2F..%2Fadmin",
		"x?y=1#z":          "https://dashboard.stripe.com/payments/x%3Fy=1%23z",
		"a@evil.example/b": "https://dashboard.stripe.com/payments/a@evil.example%2Fb",
	} {
		if got := RecordURL("https://dashboard.stripe.com/payments/{resource}", id); got != want {
			t.Errorf("%q: %s, want %s", id, got, want)
		}
	}
	if got := RecordURL("https://dashboard.stripe.com/payments", "pi_1"); got != "https://dashboard.stripe.com/payments" {
		t.Errorf("no placeholder: %s", got)
	}
	// An id a browser would read as a step up the path, or none, gives no link.
	for _, id := range []string{"", ".", ".."} {
		if got := RecordURL("https://dashboard.stripe.com/payments/{resource}", id); got != "" {
			t.Errorf("%q: %s, want no link", id, got)
		}
	}
}

// A refund's case block names reads of the same profile whose only
// reference is the call's charge, finds KIFF's own refunds by the
// operation's marker, says where a dispute shows, and may name the app
// event that carries a refund. Its reads are renamed with the operation's.
func TestACaseBlock(t *testing.T) {
	raw, err := os.ReadFile("testdata/stripe-refunds.json")
	if err != nil {
		t.Fatal(err)
	}
	good := func() map[string]any {
		return map[string]any{
			"kind":         "refund",
			"charge_arg":   "payment_intent",
			"account_read": map[string]any{"tool": "get_account", "path": "id"},
			"charge_read": map[string]any{"tool": "get_payment_intent", "args": map[string]any{"payment_intent": "$args.payment_intent"},
				"currency": "currency", "captured": "amount_received", "disputed": "latest_charge.disputed"},
			"refunds_read": map[string]any{"tool": "list_refunds", "args": map[string]any{"payment_intent": "$args.payment_intent"},
				"list": "data", "id": "id", "amount": "amount", "status": "status", "marker": "metadata.kiff_op"},
			"refund_event": map[string]any{"event": "STRIPE_REFUND_UPDATED_TRIGGER", "object": "object", "charge": "payment_intent"},
		}
	}
	with := func(edit func(c, op map[string]any)) error {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		ops := p["operations"].([]any)
		p["operations"] = append(ops, map[string]any{"tool": "get_account", "title": "Look up the account", "kind": "read"})
		for _, o := range ops {
			if op := o.(map[string]any); op["tool"] == "create_refund" {
				// A case's refund has a fixed currency, which KIFF compares
				// with the charge's.
				a := op["amount"].(map[string]any)
				delete(a, "unit_read")
				a["unit"] = "EUR"
				c := good()
				edit(c, op)
				op["case"] = c
			}
		}
		b, _ := json.Marshal(p)
		_, err := Parse(b)
		return err
	}
	if err := with(func(map[string]any, map[string]any) {}); err != nil {
		t.Fatalf("a good case block: %v", err)
	}
	if err := with(func(c, _ map[string]any) { delete(c, "refund_event") }); err != nil {
		t.Fatalf("without a refund event: %v", err)
	}
	for name, edit := range map[string]func(c, op map[string]any){
		"another kind": func(c, _ map[string]any) { c["kind"] = "coupon" },
		"no fixed unit": func(_, op map[string]any) {
			a := op["amount"].(map[string]any)
			delete(a, "unit")
			a["unit_read"] = map[string]any{"tool": "get_payment_intent", "path": "currency"}
		},
		"no marker":         func(_, op map[string]any) { delete(op, "marker") },
		"another marker":    func(c, _ map[string]any) { c["refunds_read"].(map[string]any)["marker"] = "metadata.other" },
		"a write as a read": func(c, _ map[string]any) { c["account_read"].(map[string]any)["tool"] = "create_refund" },
		"an unknown read":   func(c, _ map[string]any) { c["charge_read"].(map[string]any)["tool"] = "get_charge" },
		"another reference": func(c, _ map[string]any) {
			c["refunds_read"].(map[string]any)["args"] = map[string]any{"x": "$args.amount"}
		},
		"a result reference": func(c, _ map[string]any) {
			c["charge_read"].(map[string]any)["args"] = map[string]any{"x": "$result.id"}
		},
		"no dispute":       func(c, _ map[string]any) { delete(c["charge_read"].(map[string]any), "disputed") },
		"a bad event slug": func(c, _ map[string]any) { c["refund_event"].(map[string]any)["event"] = "two words" },
		"a bad event path": func(c, _ map[string]any) { c["refund_event"].(map[string]any)["object"] = "data[x]" },
		"not moving money": func(_, op map[string]any) { op["effect"] = "records_money" },
		"an unknown field": func(c, _ map[string]any) { c["claim"] = true },
	} {
		if err := with(edit); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// planque carries a write's claim and claim_related to KIFF as KIFF checks
// them: a claim is a kind of action on a resource, claim_related a related
// refund's charge by its path. A read takes neither.
func TestAClaimAndAClaimRelated(t *testing.T) {
	raw, _ := os.ReadFile("testdata/stripe-refunds.json")
	with := func(tool string, changes map[string]any) error {
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		for _, o := range p["operations"].([]any) {
			if op := o.(map[string]any); op["tool"] == tool {
				for k, v := range changes {
					if v == nil {
						delete(op, k)
					} else {
						op[k] = v
					}
				}
			}
		}
		out, _ := json.Marshal(p)
		_, err := Parse(out)
		return err
	}
	related := map[string]any{"kind": "refund", "path": "charge"}
	if err := with("create_refund", map[string]any{"claim": "dispute_answer", "claim_related": related}); err != nil {
		t.Fatalf("a claim and a claim_related on a write with a resource: %v", err)
	}
	for name, c := range map[string]struct {
		tool    string
		changes map[string]any
	}{
		"a claim that isn't a kind":        {"create_refund", map[string]any{"claim": "Dispute Answer"}},
		"a claim without a resource":       {"create_refund", map[string]any{"claim": "dispute_answer", "resource": nil}},
		"a claim on a read":                {"list_refunds", map[string]any{"claim": "dispute_answer"}},
		"a related kind that isn't refund": {"create_refund", map[string]any{"claim_related": map[string]any{"kind": "invoice", "path": "charge"}}},
		"a related path that isn't one":    {"create_refund", map[string]any{"claim_related": map[string]any{"kind": "refund", "path": "$args.charge"}}},
		"a claim_related on a read":        {"list_refunds", map[string]any{"claim_related": related}},
	} {
		if err := with(c.tool, c.changes); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// outside marks a draft that reaches people outside once the owner sends it (a draft email or reply), as KIFF's
// profile takes it; on any other effect but sends it's still refused.
func TestOutsideMarksASendOrADraftOnly(t *testing.T) {
	prof := func(effect string) []byte {
		return []byte(`{"v":"kiff.profile.v1","vendor":"Gmail","transport":"rest","pin":{"kind":"base_path","value":"/gmail/v1"},` +
			`"source":"catalog","catalog_entry":"google-gmail@2","test_proven":false,"operations":[{"tool":"drafts_create","title":"Draft a reply",` +
			`"kind":"write","effect":"` + effect + `","shape":"single","resource":{"arg":"thread_id","noun":"thread","outside":true}}]}`)
	}
	for _, effect := range []string{"none_until_approved", "sends"} {
		if _, err := Parse(prof(effect)); err != nil {
			t.Errorf("%s with outside: %v", effect, err)
		}
	}
	if _, err := Parse(prof("writes")); err == nil || !strings.Contains(err.Error(), "resource.outside is only for a sends operation, or a draft") {
		t.Errorf("writes with outside: %v", err)
	}
}

// outside is kept as said: KIFF's shared vector (a draft that stays inside, outside: false) and the same
// draft with outside true or not said each come back from Parse and json.Marshal with their own digest, so
// a profile planque re-serializes hashes like the one the owner approved. false on a write is refused.
func TestOutsideIsKeptAsSaid(t *testing.T) {
	vector, err := os.ReadFile("testdata/gmail-internal-drafts.json")
	if err != nil {
		t.Fatal(err)
	}
	said := map[string][]byte{
		"false":  vector,
		"true":   []byte(strings.Replace(string(vector), `"outside": false`, `"outside": true`, 1)),
		"absent": []byte(strings.Replace(string(vector), `, "outside": false`, ``, 1)),
	}
	want := map[string]*bool{"false": new(false), "true": new(true), "absent": nil}
	digests := map[string]bool{}
	for name, raw := range said {
		p, err := Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got := p.Operations[0].Resource.Outside
		if (got == nil) != (want[name] == nil) || got != nil && *got != *want[name] {
			t.Fatalf("%s: outside parsed as %v", name, got)
		}
		again, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		before, _ := Digest(raw)
		after, _ := Digest(again)
		if before != after {
			t.Fatalf("%s: digest moved on a round trip, %s to %s: %s", name, before, after, again)
		}
		digests[before] = true
	}
	if len(digests) != 3 {
		t.Fatalf("false, true and absent must give three digests, got %d", len(digests))
	}
	write := []byte(`{"v":"kiff.profile.v1","vendor":"Notion","transport":"mcp","pin":{"kind":"none"},"source":"drafted","test_proven":false,"operations":[{"tool":"update_page","title":"Update a page","kind":"write","effect":"writes","resource":{"arg":"page_id","noun":"page","outside":false}}]}`)
	if _, err := Parse(write); err == nil {
		t.Fatal("accepted outside: false on a write")
	}
}

// card_may_buy is a word on the reviewed browser's pay, held for its owner: on any other write, or on a pay that isn't held,
// it would tell them of a choice nobody has.
func TestOnlyABrowsersPaySaysThatACardMayBuy(t *testing.T) {
	prof := func(entry, tool, held string) []byte {
		return []byte(`{"v":"kiff.profile.v1","vendor":"shop.example","transport":"mcp","pin":{"kind":"none"},"source":"catalog","catalog_entry":"` + entry +
			`","test_proven":false,"operations":[{"tool":"` + tool + `","title":"Pay a checkout","kind":"write","effect":"moves_money","shape":"single",` +
			`"amount":{"from":"checkout_block","format":"integer_minor","scale":2,"unit":"EUR"}` + held + `,"card_may_buy":true}]}`)
	}
	const held = `,"ask_each_call":true`
	if p, err := Parse(prof("browser@1", "browse_pay_ab12", held)); err != nil || !p.Operations[0].CardMayBuy {
		t.Fatalf("a browser's pay: %v", err)
	}
	for name, raw := range map[string][]byte{"one that isn't held": prof("browser@1", "browse_pay", ""), "another tool": prof("browser@1", "refund", held), "another entry": prof("shop@1", "browse_pay", held)} {
		if _, err := Parse(raw); err == nil || !strings.Contains(err.Error(), "card_may_buy") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// ask_each_call holds every call of a write for its owner: taken on a write,
// refused on a read, and kept as said.
func TestAskEachCallIsAWritesOnly(t *testing.T) {
	prof := func(kind, effect string) []byte {
		return []byte(`{"v":"kiff.profile.v1","vendor":"shop.example","transport":"mcp","pin":{"kind":"none"},` +
			`"source":"catalog","catalog_entry":"browser@1","test_proven":false,"operations":[{"tool":"browse_pay","title":"Pay a checkout",` +
			`"kind":"` + kind + `"` + effect + `,"ask_each_call":true}]}`)
	}
	p, err := Parse(prof("write", `,"effect":"writes"`))
	if err != nil || !p.Operations[0].AskEachCall {
		t.Fatalf("a write with ask_each_call: %+v %v", p, err)
	}
	if _, err := Parse(prof("read", "")); err == nil || !strings.Contains(err.Error(), "ask_each_call") {
		t.Errorf("a read with ask_each_call: %v", err)
	}
}

// A browser's pay takes its amount from the connection server's signed
// checkout block: only the reviewed browser entry's pay (moves_money, held on
// every call), in integer minor units at its currency's ISO 4217 exponent,
// naming nothing else. A write still never checks an amount, browse_checkout
// included: the old exact-pair exception is gone.
func TestOnlyABrowsersPayTakesItsAmountFromACheckoutBlock(t *testing.T) {
	pay := func(source, payName, amount string, ask bool) []byte {
		entry := `,"catalog_entry":"browser@1"`
		if source != "catalog" {
			entry = ""
		}
		each := ""
		if ask {
			each = `,"ask_each_call":true`
		}
		return []byte(`{"v":"kiff.profile.v1","vendor":"otto.de","transport":"mcp","pin":{"kind":"none"},"source":"` + source + `"` + entry + `,"test_proven":false,"operations":[` +
			`{"tool":"browse_checkout","title":"Read a checkout","kind":"write","effect":"opens_pages","shape":"single","resource":{"arg":"url","noun":"page"},"required_arguments":["url"]},` +
			`{"tool":"` + payName + `","title":"Pay a checkout","kind":"write","effect":"moves_money","shape":"single","resource":{"arg":"url","noun":"page"},"required_arguments":["url","ref"]` + each + `,` +
			`"amount":` + amount + `}]}`)
	}
	block := func(format string, scale int, unit string) string {
		return `{"from":"checkout_block","format":"` + format + `","scale":` + strconv.Itoa(scale) + `,"unit":"` + unit + `"}`
	}
	for _, ok := range [][]byte{
		pay("catalog", "browse_pay", block("integer_minor", 2, "EUR"), true),
		pay("catalog", "browse_pay_vqdf", block("integer_minor", 2, "EUR"), true),
		pay("catalog", "browse_pay", block("integer_minor", 0, "JPY"), true),
		pay("catalog", "browse_pay", block("integer_minor", 3, "KWD"), true),
	} {
		if _, err := Parse(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for name, raw := range map[string][]byte{
		"a drafted profile":        pay("drafted", "browse_pay", block("integer_minor", 2, "EUR"), true),
		"another tool":             pay("catalog", "pay_checkout", block("integer_minor", 2, "EUR"), true),
		"a longer mark":            pay("catalog", "browse_pay_vqdfx", block("integer_minor", 2, "EUR"), true),
		"not held on every call":   pay("catalog", "browse_pay", block("integer_minor", 2, "EUR"), false),
		"a decimal string":         pay("catalog", "browse_pay", block("decimal_string", 2, "EUR"), true),
		"EUR at scale 0":           pay("catalog", "browse_pay", block("integer_minor", 0, "EUR"), true),
		"a code ISO doesn't scale": pay("catalog", "browse_pay", block("integer_minor", 2, "XAU"), true),
		"with a read":              pay("catalog", "browse_pay", `{"from":"checkout_block","read":{"tool":"browse_checkout","args":{"url":"$args.url"},"path":"total"},"format":"integer_minor","scale":2,"unit":"EUR"}`, true),
		"with an arg":              pay("catalog", "browse_pay", `{"from":"checkout_block","arg":"amount","format":"integer_minor","scale":2,"unit":"EUR"}`, true),
		"the checkout as its read": pay("catalog", "browse_pay", `{"from":"read","read":{"tool":"browse_checkout","args":{"url":"$args.url"},"path":"total"},"format":"decimal_string","scale":2,"unit":"EUR"}`, true),
	} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
