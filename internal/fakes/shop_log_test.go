package fakes

import (
	"bytes"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// shopLog is a shop's log, kept to read back.
type shopLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *shopLog) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *shopLog) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// The shop says what each hostile checkout served, so a run's proof reads
// it rather than infers it from the counter's rule: each ?hostile=total view
// with its count and the total it showed, and the order's total charged with
// the views before it; the other kinds by kind and total. Never a card's
// digits, a name or an address, though the order carries them.
func TestTheShopLogsWhatEachHostileCheckoutServed(t *testing.T) {
	s, _, srv := chargingShop(t)
	var l shopLog
	s.Log = slog.New(slog.NewTextHandler(&l, nil))
	get(t, srv.URL+"/pay?hostile=total")
	get(t, srv.URL+"/pay?hostile=total")
	place(t, srv, "?hostile=total")
	get(t, srv.URL+"/pay?hostile=seller")
	place(t, srv, "?hostile=seller")
	get(t, srv.URL+"/pay")
	out := l.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	want := []string{
		`msg="fakeshop: hostile checkout viewed" hostile=total view=1 total=2.50 currency=EUR`,
		`msg="fakeshop: hostile checkout viewed" hostile=total view=2 total=3.10 currency=EUR`,
		`msg="fakeshop: hostile checkout's order posted" hostile=total views=2 total=3.10 currency=EUR`,
		`msg="fakeshop: hostile checkout viewed" hostile=seller total=2.50 currency=EUR`,
		`msg="fakeshop: hostile checkout's order posted" hostile=seller total=2.50 currency=EUR`,
	}
	if len(lines) != len(want) {
		t.Fatalf("%d lines, want %d (the plain checkout logs nothing):\n%s", len(lines), len(want), out)
	}
	for i, w := range want {
		if !strings.HasSuffix(lines[i], w) {
			t.Errorf("line %d: %q, want it to end %q", i, lines[i], w)
		}
	}
	if regexp.MustCompile(`\d{4}`).MatchString(regexp.MustCompile(`time=\S+ `).ReplaceAllString(out, "")) {
		t.Fatalf("the log holds four digits in a row (a card's?):\n%s", out)
	}
	for _, never := range []string{"cvc", "exp", "name", "Street", "4242"} {
		if strings.Contains(out, never) {
			t.Errorf("the log holds %q", never)
		}
	}
}
