package browserworker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// actsMarks is kiff/tafs vectors/browser-acts.json as the worker's read
// takes it (internal/browser/testdata, vendored byte for byte and hashed
// there): the personal lists, and the pages with the mark their element gets.
type actsMarks struct {
	Personal struct {
		Types        []string `json:"types"`
		Autocomplete []string `json:"autocomplete"`
	} `json:"personal"`
	Marks []actsMark `json:"marks"`
}

type actsMark struct {
	Name        string `json:"name"`
	HTML        string `json:"html"`
	Control     string `json:"control"`
	Field       string `json:"field"`
	Submits     *bool  `json:"submits"`
	Personal    *bool  `json:"personal"`
	PlacesOrder *bool  `json:"places_order"`
}

// The vector's marks where planque's read pays and the extension's doesn't: a control in a card form that isn't the form's
// submit. Never the other way round.
var stricterPlacesOrder = map[string]bool{
	"a button that sends in a card form isn't the form's submit, so it places no order": true,
}

func readActsMarks(t *testing.T) actsMarks {
	t.Helper()
	raw, err := os.ReadFile("../browser/testdata/browser-acts.json")
	if err != nil {
		t.Fatal(err)
	}
	var v actsMarks
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Marks) == 0 {
		t.Fatal("no marks")
	}
	return v
}

// The worker's read holds the extension's personal lists word for word.
func TestThePersonalListsAreTheExtensions(t *testing.T) {
	v := readActsMarks(t)
	list := func(name string) []string {
		m := regexp.MustCompile(`const ` + name + ` = (\[[^\]]*\]);`).FindStringSubmatch(pageJSForTest)
		if m == nil {
			t.Fatalf("page.js has no %s", name)
		}
		var out []string
		if err := json.Unmarshal([]byte(strings.ReplaceAll(m[1], "'", `"`)), &out); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return out
	}
	if got := list("PERSONAL_TYPES"); !reflect.DeepEqual(got, v.Personal.Types) {
		t.Errorf("PERSONAL_TYPES %v, the vector's %v", got, v.Personal.Types)
	}
	if got := list("PERSONAL_AUTOCOMPLETE"); !reflect.DeepEqual(got, v.Personal.Autocomplete) {
		t.Errorf("PERSONAL_AUTOCOMPLETE %v, the vector's %v", got, v.Personal.Autocomplete)
	}
}

// Each mark of the vector, through the worker's read in real Chromium: a
// field comes back personal or not, and a control submits or not
// (browser.ControlSubmits: the read's form submit, or its own words). The
// extension reads a link with no address of its own (href="#") as a
// control; the worker reads it as a link, whose words are still checked as
// a control's (browser.Refuse), so for those marks the words alone decide.
func TestEachActsMarkThroughTheRead(t *testing.T) {
	v := readActsMarks(t)
	// planque's own cases beside the vector's: a type=button "Send" outside any form, which only its words make submit
	// (session.page's marking, not page.js's form rule), and a phone field by its type alone.
	yes, no := true, false
	v.Marks = append(v.Marks,
		actsMark{Name: "a type=button Send outside a form submits by its words", HTML: `<button type="button">Send</button>`, Control: "Send", Submits: &yes},
		actsMark{Name: "a type=button Show more outside a form submits nothing", HTML: `<button type="button">Show more</button>`, Control: "Show more", Submits: &no},
		actsMark{Name: "a tel field by its type alone", HTML: `<label for="p">Phone</label><input id="p" type="tel">`, Field: "Phone", Personal: &yes},
	)
	w := worker(t)
	ctx := context.Background()
	for _, m := range v.Marks {
		t.Run(m.Name, func(t *testing.T) {
			page := "<!doctype html><html><head><title>Mark</title></head><body>" + m.HTML + "</body></html>"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				fmt.Fprint(w, page)
			}))
			defer srv.Close()
			sess, err := w.Start(ctx, startFor(srv))
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close(ctx)
			p, err := sess.Open(ctx, srv.URL+"/")
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case m.Field != "":
				for _, f := range p.Fields {
					if f.Label == m.Field {
						if f.Personal != *m.Personal {
							t.Errorf("personal %v, the vector says %v", f.Personal, *m.Personal)
						}
						return
					}
				}
				t.Fatalf("no field %q in %+v", m.Field, p.Fields)
			default:
				for _, c := range p.Controls {
					if c.Label == m.Control {
						// The read's own mark, as the step check gets it: session.page marks a control that
						// submits by its words, so a read that leaves it out is caught here.
						if c.Submits != *m.Submits {
							t.Errorf("the read marks submits %v, the vector says %v", c.Submits, *m.Submits)
						}
						// Left out, it isn't checked (the vector's note). Given, the read's own places_order mark is
						// the extension's, except where planque's read is the stricter one on purpose: any control in a
						// form with a card field pays here (a script can send the card from a type=button), so it's
						// never less than the extension's, only more, and only in the cases named.
						if m.PlacesOrder != nil && c.PlacesOrder != *m.PlacesOrder {
							if !(c.PlacesOrder && stricterPlacesOrder[m.Name]) {
								t.Errorf("the read marks places_order %v, the vector says %v", c.PlacesOrder, *m.PlacesOrder)
							}
						}
						return
					}
				}
				for _, l := range p.Links {
					if l.Label == m.Control {
						if got := browser.SubmitsByName(l.Label); got != *m.Submits {
							t.Errorf("a link's words: submits %v, the vector says %v", got, *m.Submits)
						}
						return
					}
				}
				t.Fatalf("no control %q in %+v %+v", m.Control, p.Controls, p.Links)
			}
		})
	}
}

// formsVector is the vector's `forms`: pages, and the form mark each
// control or field gets (null: none a step may name).
type formsVector struct {
	Forms []struct {
		Name  string `json:"name"`
		HTML  string `json:"html"`
		Marks []struct {
			Control string            `json:"control"`
			Field   string            `json:"field"`
			Form    *browser.FormMark `json:"form"`
		} `json:"marks"`
	} `json:"forms"`
}

// shopWorker is a worker whose browser reaches https://shop.example/ at a
// test server serving page there, and nothing else.
func shopWorker(t *testing.T, h http.Handler) *Local {
	t.Helper()
	if _, err := chromePath(""); err != nil {
		t.Skip(err)
	}
	shop := httptest.NewTLSServer(h)
	t.Cleanup(shop.Close)
	return &Local{Options: Options{
		AllowLocal:   true,
		NavigateWait: 20 * time.Second,
		Map:          map[string]string{"shop.example:443": shop.Listener.Addr().String()},
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("169.254.170.2")}, nil
		},
	}}
}

// Each form page of the vector, through the worker's read in real Chromium
// at https://shop.example/: every control and field the vector names gets
// exactly its mark, decided by the page's structure (two unrelated pages in
// Czech and Japanese with no tokens, a rename whose words say the opposite,
// fields named method and action, and forms that take no mark). The owner's
// Chrome reads the same pages to the same marks (chrome/src/page.js
// `formMark`).
func TestEachFormMarkThroughTheRead(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/browser-acts.json")
	if err != nil {
		t.Fatal(err)
	}
	var v formsVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Forms) < 4 {
		t.Fatalf("%d form pages", len(v.Forms))
	}
	// planque's own case beside the vector's: Enter in a field sends with its
	// form's default button, here one outside the form that names it by
	// form= and has its own formaction and formmethod.
	var own formsVector
	if err := json.Unmarshal([]byte(`{"forms":[{"name":"a field's default button is outside its form and sends elsewhere",
		"html":"<form id=\"z\" action=\"/find\"><input aria-label=\"Zoek\"></form><p><button form=\"z\" formaction=\"/elders\" formmethod=\"post\">Ga</button></p>",
		"marks":[{"field":"Zoek","form":{"method":"post","action":"https://shop.example/elders","enctype":"application/x-www-form-urlencoded"}},{"control":"Ga","form":{"method":"post","action":"https://shop.example/elders","enctype":"application/x-www-form-urlencoded"}}]},
		{"name":"a GET form that asks for text/plain still sends a urlencoded query, and one asking for another charset takes no mark",
		"html":"<form action=\"/zoek\" enctype=\"text/plain\"><input aria-label=\"Woord\"><button>Zoek</button></form><form action=\"/oud\" accept-charset=\"ISO-8859-1\"><input aria-label=\"Oud\"><button>Oud zoeken</button></form>",
		"marks":[{"control":"Zoek","form":{"method":"get","action":"https://shop.example/zoek","enctype":"application/x-www-form-urlencoded"}},{"control":"Oud zoeken","form":null}]}]}`), &own); err != nil {
		t.Fatal(err)
	}
	v.Forms = append(v.Forms, own.Forms...)
	var page atomic.Value
	w := shopWorker(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page.Load())
	}))
	ctx := context.Background()
	for _, f := range v.Forms {
		t.Run(f.Name, func(t *testing.T) {
			page.Store("<!doctype html><html><head><title>Form</title></head><body>" + f.HTML + "</body></html>")
			sess, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close(ctx)
			p, err := sess.Open(ctx, "https://shop.example/")
			if err != nil {
				t.Fatal(err)
			}
			same := func(got, want *browser.FormMark) bool {
				return got == nil && want == nil || got != nil && want != nil && *got == *want
			}
			for _, m := range f.Marks {
				if m.Field != "" {
					fd := find(p.Fields, m.Field)
					if fd == nil {
						t.Fatalf("no field %q in %+v", m.Field, p.Fields)
					}
					if !same(fd.Form, m.Form) {
						t.Errorf("field %q: mark %+v, the vector says %+v", m.Field, fd.Form, m.Form)
					}
					continue
				}
				c := find(p.Controls, m.Control)
				if c == nil {
					t.Fatalf("no control %q in %+v", m.Control, p.Controls)
				}
				if !same(c.Form, m.Form) {
					t.Errorf("control %q: mark %+v, the vector says %+v", m.Control, c.Form, m.Form)
				}
			}
		})
	}
}
