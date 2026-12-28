package browserworker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/kiff/planque/internal/browser"
)

// Each page of the file that KIFF keeps too, through the read in a real
// browser: its button gets exactly the mark that KIFF decides on there. A form
// with a file, a password or somebody's address in it says its site alone.
func TestEachMarkThatKIFFDecidesOn(t *testing.T) {
	raw, err := os.ReadFile("../browser/testdata/form-marks.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Cases []struct {
			Name, HTML string
			Form       browser.FormMark
		}
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Cases) == 0 {
		t.Fatalf("%d cases, %v", len(file.Cases), err)
	}
	var page atomic.Value
	w := shopWorker(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, page.Load())
	}))
	ctx := context.Background()
	for _, c := range file.Cases {
		t.Run(c.Name, func(t *testing.T) {
			page.Store("<!doctype html><title>Form</title>" + c.HTML)
			sess, err := w.Start(ctx, browser.Start{Grant: "grt_test", Sites: []string{"shop.example"}})
			if err != nil {
				t.Fatal(err)
			}
			defer sess.Close(ctx)
			p, err := sess.Open(ctx, "https://shop.example/")
			if err != nil {
				t.Fatal(err)
			}
			if b := find(p.Controls, "Go"); b == nil || b.Form == nil || !reflect.DeepEqual(*b.Form, c.Form) {
				t.Errorf("the button is %+v, and its mark isn't %+v", b, c.Form)
			}
		})
	}
}
