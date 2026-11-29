// Command issuingsetup makes a tenant's own test account for test purchases,
// once, by an operator: a custom connected account asking for card_issuing,
// and the cardholder its cards go to, in Stripe test mode only.
//
// The key is read by reference from Secrets Manager (-secret and -field, the
// same secret and field the live planque function reads its Issuing key
// from: planque's bundle, PLANQUE_SECRET, field issuing_test_key, read as
// the function reads it; else a secret of that one field), never from a
// flag, the environment or a file, and never printed:
// only its mode prefix is. A key that isn't rk_test_ or sk_test_ stops it
// before anything is sent. It prints only the key's prefix, the account's
// acct_ id, livemode, the card_issuing capability's status, the names of
// what Stripe still needs, the cardholder's ich_ id and its status.
//
//	issuingsetup -secret <arn> -field <name> -country FR -email <address> \
//	  -city Paris -postal 75001 [-account acct_… to make only the cardholder]
//
// The result goes in planque's PLANQUE_ISSUING_ACCOUNTS as
// tenant=acct_…:ich_….
//
// With -authorize ic_… (a card planque made for a test case on that account)
// it instead asks Stripe's test helper for one authorization on it, on the
// account, so the event reaches KIFF from there, and prints only the
// authorization's iauth_ id, whether it was approved, and livemode:
//
//	issuingsetup -secret <arn> -field <name> -account acct_… -authorize ic_… \
//	  -amount 1250 -currency eur -merchant "Test Shop"
package main

import (
	"cmp"
	"context"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/kiff/planque/internal/awsapi"
	"github.com/kiff/planque/internal/issuing"
	"github.com/kiff/planque/internal/secretstore"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "issuingsetup:", err)
		os.Exit(1)
	}
}

func run(args []string, out *os.File) error {
	fs := flag.NewFlagSet("issuingsetup", flag.ContinueOnError)
	secret := fs.String("secret", "", "the Secrets Manager secret holding planque's Issuing test key (name or ARN)")
	field := fs.String("field", "", "the JSON field in it that holds the key")
	country := fs.String("country", "", "the account's and the cardholder's two-letter country")
	email := fs.String("email", "", "the account's and the cardholder's email")
	city := fs.String("city", "", "the cardholder's billing city")
	postal := fs.String("postal", "", "the cardholder's billing postal code")
	line1 := fs.String("line1", "1 Test Street", "the cardholder's billing street")
	name := fs.String("name", "Test Cardholder", "the cardholder's name")
	account := fs.String("account", "", "an account already made: only its cardholder is made")
	authorize := fs.String("authorize", "", "a card on -account: one test authorization on it instead")
	amount := fs.Int64("amount", 0, "the test authorization's amount, in the currency's minor unit")
	currency := fs.String("currency", "", "the test authorization's lower-case currency")
	merchant := fs.String("merchant", "Test Shop", "the test authorization's merchant name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *authorize != "" {
		return authorizeOnce(*secret, *field, *account, *authorize, *amount, *currency, *merchant, out)
	}
	if *secret == "" || *field == "" || *country == "" || *email == "" || *city == "" || *postal == "" {
		return fmt.Errorf("-secret, -field, -country, -email, -city and -postal are all required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cl, err := testClient(ctx, *secret, *field, out)
	if err != nil {
		return err
	}
	idem := "planque-issuingsetup-" + *country + "-" + *email
	acct := *account
	if acct == "" {
		a, err := cl.CreateTestAccount(ctx, *country, *email, idem)
		if err != nil {
			return err
		}
		acct = a.ID
		fmt.Fprintf(out, "account        %s\nlivemode       %v\ncard_issuing   %s\ncurrently_due  %s\n", a.ID, a.Livemode, cmp.Or(a.CardIssuing, "-"), cmp.Or(strings.Join(a.Due, ", "), "-"))
	}
	h, err := cl.CreateTestCardholder(ctx, acct, *name, *email, issuing.TestBilling{Line1: *line1, City: *city, PostalCode: *postal, Country: *country}, idem+"-cardholder")
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "cardholder     %s (%s)\nlivemode       %v\n", h.ID, h.Status, h.Livemode)
	return nil
}

// authorizeOnce asks Stripe's test helper for one authorization on card, on
// account, and prints only its id, approval and livemode.
func authorizeOnce(secret, field, account, card string, amount int64, currency, merchant string, out *os.File) error {
	if secret == "" || field == "" || account == "" || amount <= 0 || currency == "" {
		return fmt.Errorf("-authorize needs -secret, -field, -account, -amount and -currency")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cl, err := testClient(ctx, secret, field, out)
	if err != nil {
		return err
	}
	// The cardholder isn't sent by an authorization; the account's id is
	// checked as any connected account's.
	on := *cl
	on.Account = account
	if _, err := cl.OnAccount(issuing.Account{ID: account, Cardholder: "ich_x"}); err != nil {
		return err
	}
	a, err := on.TestAuthorize(ctx, card, amount, currency, merchant)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "authorization  %s\napproved       %v\nlivemode       %v\n", a.ID, a.Approved, a.Livemode)
	return nil
}

// testClient reads the key by reference, refuses any but a test key, and
// prints only its mode prefix.
func testClient(ctx context.Context, secret, field string, out *os.File) (*issuing.Client, error) {
	api := &awsapi.Client{Service: "secretsmanager", Region: cmp.Or(os.Getenv("AWS_REGION"), "eu-west-1"), Target: "secretsmanager",
		JSONType: "application/x-amz-json-1.1", Creds: awsapi.FromEnv}
	key, err := keyReader(api, secret, field)(ctx)
	if err != nil {
		return nil, fmt.Errorf("the key couldn't be read from the secret named: %w", err)
	}
	key = strings.TrimSpace(key)
	cl, err := issuing.New(key, "unused")
	if err != nil {
		return nil, err // ErrLiveKey: nothing was sent
	}
	fmt.Fprintf(out, "key            %s…\n", key[:8])
	return cl, nil
}

// keyReader reads field the way the planque function does: from planque's
// bundle (a JSON object of several values and "apps") first, else from a
// secret holding that field alone.
func keyReader(api secretstore.JSONAPI, secret, field string) func(context.Context) (string, error) {
	return secretstore.NewBundle(api, secret).Or(field, secretstore.Reader(api, secret, field))
}
