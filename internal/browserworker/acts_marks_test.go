package browserworker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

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
	Marks []struct {
		Name     string `json:"name"`
		HTML     string `json:"html"`
		Control  string `json:"control"`
		Field    string `json:"field"`
		Submits  *bool  `json:"submits"`
		Personal *bool  `json:"personal"`
	} `json:"marks"`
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
						if got := browser.ControlSubmits(c); got != *m.Submits {
							t.Errorf("submits %v, the vector says %v", got, *m.Submits)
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
