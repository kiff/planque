package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// WhatsApp's Flow read answers, when its fields ask for preview, a
// preview_url that opens the Flow with no sign-in for 30 days, and
// preview.invalidate(true) makes a new one, ending the one already shared. On
// an account without KIFF's mark, planque can't take the link out, so it's
// held.
func TestAWhatsAppFlowReadIsHeldWithoutKIFFsMark(t *testing.T) {
	tool := connector.Tool{Toolkit: "whatsapp", Slug: "WHATSAPP_GET_FLOW", ReadOnly: true}
	if !(&Server{}).managedUnproved("ten_floor", &tool) {
		t.Errorf("WHATSAPP_GET_FLOW: sent as a read on an account without KIFF's mark, though its answer can carry a preview link that opens with no sign-in")
	}
}

// Ashby's referral form read creates the default referral form when there is
// none. On an account without KIFF's mark it's held, as any call that may
// write.
func TestAnAshbyReferralFormReadIsHeldWithoutKIFFsMark(t *testing.T) {
	tool := connector.Tool{Toolkit: "ashby", Slug: "ASHBY_GET_REFERRAL_FORM", ReadOnly: true}
	if !(&Server{}).managedUnproved("ten_floor", &tool) {
		t.Errorf("ASHBY_GET_REFERRAL_FORM: sent as a read on an account without KIFF's mark, though it creates the default referral form when there is none")
	}
}
