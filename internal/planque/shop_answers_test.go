package planque

import (
	"encoding/json"
	"strings"
	"testing"
)

// Invariant: a shop's order, an invoice and a ticket reach the taf whole but for what would let somebody in
// Category: authority
// Attack: an order brings its status page's key, its tokens, the recovery link its buyer came by and the payment provider's raw receipt with a refund; an invoice
// brings the six digits its customer types to open it; a ticket brings its files' addresses, one of them inside its text
// Refused: none of them is in what the taf reads, and what was sold, to whom, for how much and what was written is
func TestAShopsAnswersKeepNoWayIn(t *testing.T) {
	for _, tc := range []struct {
		app, tool, answer string
		gone, there       []string
	}{
		{"shopify", "SHOPIFY_GET_ORDER", `{"order":{"id":450789469,"name":"Order 1001","order_number":1001,"total_price":"199.00","email":"marta@example.com",
			"order_status_url":"https://shop.example.com/690933842/orders/b1946ac92492d2347c6235b4d2611184/authenticate?key=imasecretipod",
			"landing_site":"/690933842/checkouts/ac/Z2NwLXVz/recover?key=8f1d0c6b2a","referring_site":"https://shop.example.com/checkouts/ac/Z2NwLWV1/recover?key=77aa0c6b2b",
			"token":"b1946ac92492d2347c6235b4d2611184","checkout_token":"bd5a8aa1ecd019dd3520ff791ee3a24c","cart_token":"68778783ad298f1c80c3bafcddeea02f",
			"line_items":[{"title":"IPod Nano - 8GB","quantity":1}],"shipping_address":{"city":"Lyon"},
			"fulfillments":[{"tracking_url":"https://tools.usps.com/go/track?id=1Z2345","receipt":{"testcase":true,"authorization":"123456"}}],
			"refunds":[{"id":509562969,"note":"it broke","transactions":[{"amount":"41.94","gateway":"stripe","receipt":{"id":"pi_1","client_secret":"pi_1_secret_VerySecret","charges":{"receipt_url":"https://pay.example.com/receipts/x"}}}]}]}}`,
			[]string{"imasecretipod", "b1946ac9", "bd5a8aa1", "68778783", "VerySecret", "receipts/x", "Z2NwLXVz", "8f1d0c6b2a", "Z2NwLWV1", "77aa0c6b2b"}, []string{"Order 1001", "199.00", "IPod Nano", "Lyon", "it broke", "41.94", "marta@example.com"}},
		{"shopify", "SHOPIFY_LIST_DRAFT_ORDERS", `{"draft_orders":[{"id":994118539,"name":"Draft 2","total_price":"409.94","invoice_url":"https://shop.example.com/548380009/invoices/994118539/dcc0adea3d1a8a1a7c4f4e6f0b5c5b6d"}]}`,
			[]string{"dcc0adea"}, []string{"Draft 2", "409.94"}},
		{"moneybird", "MONEYBIRD_GET_SALES_INVOICE", `{"id":"433546265","invoice_id":"2026-0012","total_price_incl_tax":"363.0","public_view_code":"149308",
			"url":"https://moneybird.com/123/sales_invoices/9f1c2e/149308","payment_url":"https://moneybird.com/123/online_sales_invoices/9f1c2e/pay_invoice","contact":{"company_name":"Bakkerij Jansen","sales_invoices_url":"https://moneybird.com/123/c4f/sales_invoices"}}`,
			[]string{"149308", "9f1c2e", "c4f"}, []string{"2026-0012", "363.0", "Bakkerij Jansen"}},
		{"bexio", "BEXIO_LIST_INVOICES", `[{"id":4,"document_nr":"RE-00001","total":"17.8","title":"Reparatur","network_link":"https://network.example.ch/shared/document/Vb3AsdfKq"}]`,
			[]string{"Vb3AsdfKq"}, []string{"RE-00001", "17.8", "Reparatur"}},
		{"freshdesk", "FRESHDESK_VIEW_TICKET", `{"id":20,"subject":"Printer on fire","description_text":"It smokes","description":"<div>It smokes <img src=\"https://attachment.freshdesk.com/inline/attachment?token=eyJhbGciOiJIUzI1NiJ9.eyJpZCI6NDN9.abc123DEF\"></div>",
			"attachments":[{"name":"photo.jpg","attachment_url":"https://cdn.freshdesk.com/data/helpdesk/attachments/production/43/original/photo.jpg","thumb_url":"https://cdn.freshdesk.com/data/43/thumb/photo.jpg"}]}`,
			[]string{"43/original", "43/thumb", "abc123DEF"}, []string{"Printer on fire", "It smokes", "photo.jpg"}},
	} {
		out, ok := withoutLinks(tc.app, tc.tool, asked{look: true, args: json.RawMessage(`{}`)}, json.RawMessage(tc.answer))
		if !ok {
			t.Fatalf("%s: unread", tc.tool)
		}
		for _, s := range tc.gone {
			if strings.Contains(string(out), s) {
				t.Errorf("%s: %q reaches the taf: %s", tc.tool, s, out)
			}
		}
		for _, s := range tc.there {
			if !strings.Contains(string(out), s) {
				t.Errorf("%s: %q was taken from the person: %s", tc.tool, s, out)
			}
		}
	}
}
