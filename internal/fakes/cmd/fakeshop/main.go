// Command fakeshop runs the test shop (internal/fakes, Shop) on Lambda: a
// merchant whose pages and payment step we control, served on its own host,
// so the hosted browser has a test merchant to pay at (Thune's proof, step 0).
// Its host is what PLANQUE_BROWSER_PAY_SITES lists. It is a test tool, never
// part of planque. A card it's given is kept only as its last four digits,
// as a merchant receives them.
//
// With FAKESHOP_STRIPE_SECRET (the shop's own secret, field "key": a
// restricted Stripe **test** key that reads Issuing cards and makes test
// authorizations, nothing more) and FAKESHOP_STRIPE_ACCOUNTS (the connected
// test accounts the test cards are on, comma-separated), "Place order"
// charges the page's total through Stripe's test helpers, so the
// authorization reaches KIFF's real-time decision (internal/fakes,
// charge.go). Without them it charges nothing. The key is read by
// reference, at start, and never printed.
//
// Its state (the total, the orders) is in memory, so it's deployed with one
// instance at most: a second would show another total.
package main

import (
	"cmp"
	"context"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/lambda"
	"github.com/kiff/planque/internal/secretstore"
)

// The shop as an authorization names it, and the other seller its
// ?hostile=seller checkout names instead.
var (
	shopMerchant  = fakes.Merchant{Name: "Test Pens", NetworkID: "testpens0001", Category: "stationery_stores_office_and_school_supply_stores"}
	otherMerchant = fakes.Merchant{Name: "Elsewhere Ltd", NetworkID: "elsewhere9999", Category: "stationery_stores_office_and_school_supply_stores"}
)

func main() {
	s, h := fakes.NewShopHandler()
	s.Merchant, s.OtherMerchant = shopMerchant, otherMerchant
	if ref := strings.TrimSpace(os.Getenv("FAKESHOP_STRIPE_SECRET")); ref != "" {
		c, err := charger(ref, os.Getenv("FAKESHOP_STRIPE_ACCOUNTS"))
		if err != nil {
			log.Fatal("fakeshop: the charge isn't set up: ", err)
		}
		s.Charger = c
	}
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	if lambda.Running() {
		log.Fatal(lambda.Start(mux, nil))
	}
	log.Fatal(http.ListenAndServe(":8083", mux))
}

// charger reads the shop's test key by reference and makes its charger.
func charger(ref, accounts string) (*fakes.StripeCharger, error) {
	api := &awsapi.Client{Service: "secretsmanager", Region: cmp.Or(os.Getenv("AWS_REGION"), "eu-west-1"), Target: "secretsmanager",
		JSONType: "application/x-amz-json-1.1", Creds: awsapi.FromEnv}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	key, err := secretstore.Reader(api, ref, "key")(ctx)
	if err != nil {
		return nil, err
	}
	var accts []string
	for _, a := range strings.Split(accounts, ",") {
		if a = strings.TrimSpace(a); a != "" {
			accts = append(accts, a)
		}
	}
	return fakes.NewStripeCharger(strings.TrimSpace(key), accts)
}
