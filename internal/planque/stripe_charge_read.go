package planque

import (
	"encoding/json"
	"strings"
)

// The reviewed charge read. On a direct Stripe connection, stripe_api_read
// pinned to GetChargesCharge answers only the charge's own fields a refund
// job reads, from an allow-list. Nothing else in Stripe's charge reaches the
// taf or the operation's record. That includes receipt_url, a hosted receipt
// page that opens with no sign-in for 30 days (Stripe's charge reference),
// and any field Stripe adds later. expand, which returns a linked object
// whole (an invoice with its hosted page), is refused before anything is
// sent, as on every reviewed Stripe read (callExpands). A charge read then
// hands out nothing, so KIFF can class it as a read, and a refund job's
// lookup goes ahead within its Card. KIFF's row must go live only after this
// does: before it, a receipt link would get through.

// stripeChargeFields are the charge's fields the read answers: what a refund
// job and KIFF's refund case read (the currency, the captured amount, the
// dispute state), with the charge's own ids. Each is kept only as a plain
// value (text, a number, true or false, or null), never as an object.
var stripeChargeFields = map[string]bool{
	"id": true, "object": true, "amount": true, "amount_captured": true, "amount_refunded": true,
	"currency": true, "status": true, "paid": true, "captured": true, "refunded": true, "disputed": true,
	"created": true, "livemode": true, "customer": true, "payment_intent": true, "failure_code": true,
}

// stripeChargeCall says whether vendorArgs, the arguments sent with tool on
// g, are the charge read on a direct Stripe connection. The operation is the
// one sent, whether the grant pinned it or the taf chose it on a broad read,
// in any case or form Stripe might take it as (a list holding it included).
// isStripeServer, since this only ever passes on less.
func (s *Server) stripeChargeCall(g *Grant, tool string, vendorArgs json.RawMessage) bool {
	if tool != stripeRead || g.Request.Connector != nil || g.Request.API != nil || g.Request.Kind == KindBrowser || !s.isStripeServer(g.Request.Server) {
		return false
	}
	var a map[string]json.RawMessage
	if json.Unmarshal(vendorArgs, &a) != nil {
		return true
	}
	return strings.Contains(strings.ToLower(string(a[stripeOperation])), strings.ToLower(stripeGetCharge))
}

// stripeChargeAnswer is Stripe's answer to the charge read, cut to
// stripeChargeFields. Stripe's own error goes on as it came: it carries no
// charge. An answer that isn't one charge planque can read, in its
// structured content or as the JSON text of its only text block, is
// withheld. A read can't fail open into the whole answer.
func stripeChargeAnswer(res json.RawMessage) any {
	var m map[string]any
	if decodeNumbers(res, &m) != nil || m == nil {
		return stripeChargeUnread()
	}
	if e, _ := m["isError"].(bool); e {
		return res
	}
	charge, _ := m["structuredContent"].(map[string]any)
	if charge == nil {
		blocks, _ := m["content"].([]any)
		if len(blocks) != 1 {
			return stripeChargeUnread()
		}
		b, _ := blocks[0].(map[string]any)
		text, _ := b["text"].(string)
		if t, _ := b["type"].(string); t != "text" || decodeNumbers([]byte(text), &charge) != nil {
			return stripeChargeUnread()
		}
	}
	if o, _ := charge["object"].(string); o != "charge" {
		return stripeChargeUnread()
	}
	kept := map[string]any{}
	for k, v := range charge {
		if !stripeChargeFields[k] {
			continue
		}
		switch v.(type) {
		case string, json.Number, bool, nil:
			kept[k] = v
		}
	}
	text, _ := json.Marshal(kept)
	return map[string]any{"content": []map[string]string{{"type": "text", "text": string(text)}}, "structuredContent": kept, "isError": false}
}

// stripeChargeUnread is the answer when Stripe's isn't one charge planque can
// read: the read was sent, and nothing of its answer is passed on.
func stripeChargeUnread() map[string]any {
	return toolResult("Stripe answered, but not with one charge planque could read, so nothing of its answer is passed on. Read the charge again by its id.", true)
}
