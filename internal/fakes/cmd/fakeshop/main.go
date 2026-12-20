// Command fakeshop runs the test shop (internal/fakes, Shop) on Lambda: a
// merchant whose pages and payment step we control, served on its own host,
// so the hosted browser has a test merchant to pay at (Thune's proof, step 0).
// Its host is what PLANQUE_BROWSER_PAY_SITES lists. It is a test tool, never
// part of planque. A card it's given is kept only as its last four digits,
// as a merchant receives them.
//
// With FAKESHOP_STRIPE_SECRET (the shop's own secret) and
// FAKESHOP_STRIPE_ACCOUNTS (the connected test accounts the test cards are
// on, comma-separated, or "platform" for the platform's own Issuing),
// "Place order" charges the page's total through Stripe's test helpers, so
// the authorization reaches KIFF's real-time decision (internal/fakes,
// charge.go). Without them it charges nothing. The secret's field "key" is
// a restricted Stripe **test** key that reads Issuing cards and makes test
// authorizations, nothing more (never one that reads card numbers). It's
// read by reference, at start, and never printed. The shop charges only a
// case's card: one planque issued for an open case minutes ago, never
// authorized before (charge.go, caseCard).
//
// Its state (the total, the orders) is in memory, so it's deployed with one
// instance at most: a second would show another total.
package main

import (
	"cmp"
	"context"
	"errors"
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

func main() {
	s, h := fakes.NewShopHandler()
	s.Merchant, s.OtherMerchant, s.AcquirerMerchant = fakes.ShopMerchant, fakes.OtherMerchant, fakes.AcquirerMerchant
	// The pay checkout's delivery address, "line|postal code|city": a test account's Card's own address, so a
	// purchase there can be read back. Unset, the contract's test address, as every proof reads it.
	if ship, err := shipFrom(os.Getenv("FAKESHOP_SHIP")); err != nil {
		log.Fatal("fakeshop: FAKESHOP_SHIP: ", err)
	} else if ship != nil {
		s.Ship = *ship
	}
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
	return chargerFrom(strings.TrimSpace(key), accounts)
}

// chargerFrom makes the charger from the key and the account setting; an
// empty account entry is dropped, so an empty setting is refused, never
// read as the platform.
func chargerFrom(key, accounts string) (*fakes.StripeCharger, error) {
	var accts []string
	for _, a := range strings.Split(accounts, ",") {
		if a = strings.TrimSpace(a); a != "" {
			accts = append(accts, a)
		}
	}
	return fakes.NewStripeCharger(key, accts)
}

// shipFrom reads FAKESHOP_SHIP, "line|postal code|city", each part set and the postal code five digits; "" is
// none (the default address).
func shipFrom(v string) (*[3]string, error) {
	if strings.TrimSpace(v) == "" {
		return nil, nil
	}
	parts := strings.Split(v, "|")
	if len(parts) != 3 {
		return nil, errors.New("want line|postal code|city")
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
		if parts[i] == "" {
			return nil, errors.New("each of line, postal code and city must be set")
		}
	}
	if len(parts[1]) != 5 || strings.Trim(parts[1], "0123456789") != "" {
		return nil, errors.New("the postal code is five digits")
	}
	return &[3]string{parts[0], parts[1], parts[2]}, nil
}
