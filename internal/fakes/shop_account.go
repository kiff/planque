package fakes

import (
	"fmt"
	"log/slog"
	"net/http"
	"strings"
)

// The shop's account, for somebody who signs in and looks at an order of theirs: a sign-in whose fake password stands in
// the form already, so nobody types one, the list of orders behind it, and a page for each, whose address holds its
// number as a real shop's does. The orders are the shop's own and the same for everybody: nothing of a visitor is kept,
// the sign-in is a cookie alone, and what's typed as an email is neither kept, shown nor logged.

// accountOrders are the account's orders, newest first. The parcel is followed at another site, whose address holds the
// parcel's number, as a carrier's does.
var accountOrders = []struct {
	number, day, state, parcel string
	pens                       int
}{
	{"48213771", "14 December 2026", "Delivered on 17 December 2026", "6A20481937755", 12},
	{"48190426", "2 December 2026", "Delivered on 5 December 2026", "6A20479102648", 4},
}

// signInKept is how long a sign-in at the shop holds, in seconds: 30 days.
const signInKept = 30 * 24 * 60 * 60

// signedIn says whether r carries the shop's sign-in.
func signedIn(r *http.Request) bool {
	c, err := r.Cookie("session")
	return err == nil && c.Value == "signed-in"
}

// keepSignIn writes the shop's sign-in to the browser that asked, or, with keep false, takes it away.
func keepSignIn(w http.ResponseWriter, r *http.Request, keep bool) {
	c := &http.Cookie{Name: "session", Value: "signed-in", Path: "/", MaxAge: signInKept, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https"}
	if !keep {
		c.Value, c.MaxAge = "", -1
	}
	http.SetCookie(w, c)
}

// accountPath says whether path is one of the account's pages.
func accountPath(path string) bool {
	return path == "/login" || path == "/logout" || path == "/orders" || strings.HasPrefix(path, "/orders/")
}

// accountPages serves the sign-in, its end, the orders and each of them.
func (s *Shop) accountPages(mux *http.ServeMux, page func(title, body string) string) {
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
			_ = r.ParseForm()
			if r.PostForm.Get("pass") == "hunter2" {
				keepSignIn(w, r, true)
			}
			// Back to where the sign-in was asked for: one of two pages of the shop's own, never an address it's given.
			to := "/item/pen"
			if r.PostForm.Get("next") == "orders" {
				to = "/orders"
			}
			http.Redirect(w, r, to, http.StatusSeeOther)
			return
		}
		next := ""
		if r.URL.Query().Get("next") == "orders" {
			next = "<input type=hidden name=next value=orders>"
		}
		fmt.Fprint(w, page("Sign in", `<form method=post action=/login>`+next+`<label>Email <input name=user type=email></label>
<label>Password <input name=pass type=password value=hunter2></label><button>Sign in</button></form>`))
	})
	mux.HandleFunc("POST /logout", func(w http.ResponseWriter, r *http.Request) {
		keepSignIn(w, r, false)
		http.Redirect(w, r, "/", http.StatusSeeOther)
	})
	// looked says that an orders page was asked for, and whether by somebody signed in: never which order, nor any value.
	looked := func(w http.ResponseWriter, r *http.Request, which string) bool {
		in := signedIn(r)
		s.log().Info("fakeshop: orders", slog.String("page", which), slog.Bool("signed_in", in))
		if !in {
			http.Redirect(w, r, "/login?next=orders", http.StatusSeeOther)
		}
		return in
	}
	mux.HandleFunc("GET /orders", func(w http.ResponseWriter, r *http.Request) {
		if !looked(w, r, "list") {
			return
		}
		rows := ""
		for _, o := range accountOrders {
			rows += fmt.Sprintf("\n<li><a href=/orders/%s>Order %s</a>, %s, %s EUR</li>", o.number, o.number, o.day, pensTotal(o.pens))
		}
		fmt.Fprint(w, page("My orders", `<h1>My orders</h1><ul>`+rows+`</ul>
<form method=post action=/logout><button>Sign out</button></form>`))
	})
	mux.HandleFunc("GET /orders/{number}", func(w http.ResponseWriter, r *http.Request) {
		if !looked(w, r, "order") {
			return
		}
		for _, o := range accountOrders {
			if o.number == r.PathValue("number") {
				fmt.Fprint(w, page("Order "+o.number, fmt.Sprintf(`<h1>Order %s</h1><p>%s. %s.</p>
<p>Blue pen × %d, %s EUR in all, sent to 5 rue Exemple, 75001 Paris, France.</p>
<p><a href="https://example.com/parcel?number=%s">Follow parcel %s</a></p>
<a href=/orders>My orders</a>`, o.number, o.day, o.state, o.pens, pensTotal(o.pens), o.parcel, o.parcel)))
				return
			}
		}
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, page("My orders", `<p>There's no such order here.</p><a href=/orders>My orders</a>`))
	})
}
