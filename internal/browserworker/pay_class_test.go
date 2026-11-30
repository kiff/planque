package browserworker

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/cardfill"
)

// Every way a payment ends before anything is clicked names its step
// (NotOrdered.Class), which planque-pay reports as its result's ended (30
// Nov, a test purchase: the worker ended not_ordered in 200 ms with its
// reason dropped). The steps before a browser starts, and a browser that
// doesn't, each with its own word; the error never carries the card.
func TestEachEarlyEndNamesItsStep(t *testing.T) {
	job := func() PayJob {
		return PayJob{Checkout: "https://shop.example/pay", Merchant: "shop.example", Approved: browser.Checkout{Total: "2.50", Currency: "EUR"},
			Delivery: testDelivery, Card: testCard, Arm: func(context.Context) error { return nil }}
	}
	worker := func(change func(*PayWorker)) *PayWorker {
		w := &PayWorker{Mode: cardfill.Test, Sites: func(string) bool { return true }, Root: t.TempDir()}
		if change != nil {
			change(w)
		}
		return w
	}
	file := filepath.Join(t.TempDir(), "a-file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		step string
		w    *PayWorker
		job  func(*PayJob)
	}{
		{"case_not_fillable", worker(func(w *PayWorker) { w.Mode = cardfill.Off }), nil},
		{"case_not_fillable", worker(nil), func(j *PayJob) { j.Card.Number = "4000 0012 3456 7899" }},
		{"no_pay_guard", worker(nil), func(j *PayJob) { j.Arm = nil }},
		{"not_approved", worker(nil), func(j *PayJob) { j.Approved = browser.Checkout{} }},
		{"egress", worker(nil), func(j *PayJob) { j.Merchant = "not a host" }},
		{"off_site", worker(nil), func(j *PayJob) { j.Checkout = "https://other.example/pay" }},
		{"profile_dir", worker(func(w *PayWorker) { w.Root = filepath.Join(file, "pay") }), nil},
		{"chrome_start", worker(func(w *PayWorker) { w.Chrome = file }), nil},   // not a program: it doesn't start
		{"attach", worker(func(w *PayWorker) { w.Chrome = "/bin/false" }), nil}, // starts, and ends before it's reached
	} {
		j := job()
		if c.job != nil {
			c.job(&j)
		}
		res, err := c.w.Pay(context.Background(), j)
		if res.Outcome != "not_ordered" || NotOrderedClass(err) != c.step {
			t.Errorf("%s: %+v, step %q, %v", c.step, res, NotOrderedClass(err), err)
		}
		if strings.Contains(errString(err), "4000") || strings.Contains(errString(err), "4242") {
			t.Errorf("%s: the error carries the number: %v", c.step, err)
		}
	}
	// Busy: another payment runs.
	w := worker(nil)
	w.mu.Lock()
	if _, err := w.Pay(context.Background(), job()); NotOrderedClass(err) != "busy" {
		t.Errorf("busy: step %q, %v", NotOrderedClass(err), err)
	}
	w.mu.Unlock()
	// No browser anywhere: its own step (only where none is installed).
	if _, err := chromePath("/nonexistent/chrome"); err != nil {
		if _, err := worker(func(w *PayWorker) { w.Chrome = "/nonexistent/chrome" }).Pay(context.Background(), job()); NotOrderedClass(err) != "chrome_missing" {
			t.Errorf("no browser: step %q, %v", NotOrderedClass(err), err)
		}
	}
	// An error that names no step reads as none.
	if NotOrderedClass(os.ErrNotExist) != "" || NotOrderedClass(nil) != "" {
		t.Error("an error with no step named one")
	}
}
