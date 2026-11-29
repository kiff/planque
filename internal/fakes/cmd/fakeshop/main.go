// Command fakeshop runs the test shop (internal/fakes, Shop) on Lambda: a
// merchant whose pages and payment step we control, served on its own host,
// so the hosted browser has a test merchant to pay at (Thune's proof, step 0).
// Its host is what PLANQUE_BROWSER_PAY_SITES lists. It is a test tool, never
// part of planque, and it charges nothing: a card it's given is kept only as
// its last four digits, as a merchant receives them.
//
// Its state (the total, the orders) is in memory, so it's deployed with one
// instance at most: a second would show another total.
package main

import (
	"log"
	"net/http"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/lambda"
)

func main() {
	_, h := fakes.NewShopHandler()
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	if lambda.Running() {
		log.Fatal(lambda.Start(mux, nil))
	}
	log.Fatal(http.ListenAndServe(":8083", mux))
}
