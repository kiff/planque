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
// charge.go). Without them it charges nothing. The secret's fields:
//   - "key": a restricted Stripe **test** key that reads Issuing cards and
//     makes test authorizations, nothing more (never one that reads card
//     numbers);
//   - "card_mac_key" and "cards": the test cards the shop may charge, as
//     HMAC-SHA256(card_mac_key, number) in hex, comma-separated
//     (internal/fakes, cardmac.go; `fakeshop mac` makes an entry). A number
//     not listed is declined before anything is sent.
//
// Every field is read by reference, at start, and never printed.
//
// Its state (the total, the orders) is in memory, so it's deployed with one
// instance at most: a second would show another total.
package main

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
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
	if len(os.Args) == 2 && os.Args[1] == "mac" {
		if err := cardMACs(os.Stdin, os.Stdout); err != nil {
			log.Fatal("fakeshop mac: ", err)
		}
		return
	}
	s, h := fakes.NewShopHandler()
	s.Merchant, s.OtherMerchant = fakes.ShopMerchant, fakes.OtherMerchant
	if ref := strings.TrimSpace(os.Getenv("FAKESHOP_STRIPE_SECRET")); ref != "" {
		c, cards, err := charger(ref, os.Getenv("FAKESHOP_STRIPE_ACCOUNTS"))
		if err != nil {
			log.Fatal("fakeshop: the charge isn't set up: ", err)
		}
		s.Charger, s.Cards = c, cards
	}
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	if lambda.Running() {
		log.Fatal(lambda.Start(mux, nil))
	}
	log.Fatal(http.ListenAndServe(":8083", mux))
}

// charger reads the shop's test key and card list by reference and makes
// its charger.
func charger(ref, accounts string) (*fakes.StripeCharger, *fakes.CardMACs, error) {
	api := &awsapi.Client{Service: "secretsmanager", Region: cmp.Or(os.Getenv("AWS_REGION"), "eu-west-1"), Target: "secretsmanager",
		JSONType: "application/x-amz-json-1.1", Creds: awsapi.FromEnv}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	field := map[string]string{}
	for _, f := range []string{"key", "card_mac_key", "cards"} {
		v, err := secretstore.Reader(api, ref, f)(ctx)
		if err != nil {
			return nil, nil, err
		}
		field[f] = strings.TrimSpace(v)
	}
	return chargerFrom(field["key"], field["card_mac_key"], field["cards"], accounts)
}

// chargerFrom makes the charger and the card list from the secret's fields
// and the account setting; an empty account entry is dropped, so an empty
// setting is refused, never read as the platform.
func chargerFrom(key, macKey, cards, accounts string) (*fakes.StripeCharger, *fakes.CardMACs, error) {
	var accts []string
	for _, a := range strings.Split(accounts, ",") {
		if a = strings.TrimSpace(a); a != "" {
			accts = append(accts, a)
		}
	}
	c, err := fakes.NewStripeCharger(key, accts)
	if err != nil {
		return nil, nil, err
	}
	list, err := fakes.NewCardMACs(macKey, strings.Split(cards, ","))
	if err != nil {
		return nil, nil, err
	}
	return c, list, nil
}

// cardMACs reads the card key on the first line of in and a test card's
// number on each line after it, and writes each number's list entry: the
// key and the numbers never pass through a command's arguments.
func cardMACs(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	if !sc.Scan() {
		return errors.New("the card key is the first line")
	}
	key := strings.TrimSpace(sc.Text())
	if len(key) < 32 {
		return errors.New("the card key is shorter than 32 bytes")
	}
	var macs []string
	for sc.Scan() {
		if n := strings.TrimSpace(sc.Text()); n != "" {
			macs = append(macs, fakes.CardMAC(key, n))
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	if len(macs) == 0 {
		return errors.New("no card number followed the key")
	}
	_, err := fmt.Fprintln(out, strings.Join(macs, ","))
	return err
}
