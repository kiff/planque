package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/fakes"
	"github.com/kiff/planque/internal/store"
)

// A copy at <base>/i/<n> is the vendor at that address: its MCP server asks
// for a sign-in naming its own metadata, its metadata names its own address
// at either place a client looks, its desk describes itself at its own
// address, and it takes the vendor's desk key and nothing less.
func TestACopyIsTheVendorAtItsOwnAddress(t *testing.T) {
	const base = "https://fakevendor.example"
	v, h := fakes.NewVendorAt(base)
	v.DeskKey = "desk-key-for-the-test"
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mountCopies(mux, base, v)
	get := func(path string, header ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for i := 0; i+1 < len(header); i += 2 {
			r.Header.Set(header[i], header[i+1])
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		return rec
	}
	for _, n := range []string{"2", "3"} {
		at := base + "/i/" + n
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest("POST", "/i/"+n+"/mcp", strings.NewReader(`{}`)))
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Header().Get("WWW-Authenticate"), at+"/.well-known/oauth-protected-resource/mcp") {
			t.Fatalf("copy %s's MCP server: %d %q", n, rec.Code, rec.Header().Get("WWW-Authenticate"))
		}
		for _, path := range []string{"/i/" + n + "/.well-known/oauth-protected-resource/mcp", "/.well-known/oauth-protected-resource/i/" + n + "/mcp"} {
			var prm struct {
				Resource string   `json:"resource"`
				AS       []string `json:"authorization_servers"`
			}
			if err := json.Unmarshal(get(path).Body.Bytes(), &prm); err != nil || prm.Resource != at+"/mcp" || len(prm.AS) != 1 || prm.AS[0] != at+"/as" {
				t.Fatalf("%s: %+v %v", path, prm, err)
			}
		}
		for _, path := range []string{"/i/" + n + "/.well-known/oauth-authorization-server/as", "/.well-known/oauth-authorization-server/i/" + n + "/as"} {
			var as struct {
				Issuer string `json:"issuer"`
			}
			if err := json.Unmarshal(get(path).Body.Bytes(), &as); err != nil || as.Issuer != at+"/as" {
				t.Fatalf("%s: %+v %v", path, as, err)
			}
		}
		var doc struct {
			Servers []struct {
				URL string `json:"url"`
			} `json:"servers"`
		}
		if err := json.Unmarshal(get("/i/"+n+"/desk/openapi.json").Body.Bytes(), &doc); err != nil || len(doc.Servers) != 1 || doc.Servers[0].URL != at+"/desk/v1" {
			t.Fatalf("copy %s's desk describes itself at %+v (%v)", n, doc.Servers, err)
		}
		tickets := "/i/" + n + "/desk/v1/workspaces/ws_demo/tickets"
		if rec := get(tickets); rec.Code != http.StatusUnauthorized {
			t.Fatalf("copy %s's desk answered without its key: %d", n, rec.Code)
		}
		if rec := get(tickets, "X-Desk-Key", "desk-key-for-the-test"); rec.Code == http.StatusUnauthorized {
			t.Fatalf("copy %s's desk refused the vendor's own key", n)
		}
	}
	if rec := get("/i/4/mcp"); rec.Code == http.StatusUnauthorized {
		t.Fatal("a copy that isn't served answered as one")
	}
}

// The copies keep the vendor's one store, so each call is recorded with the copy it came through, and a run reads
// back only its own: ?copy=2 lists copy 2's calls, ?copy= the vendor's own at its address, and no copy every call.
// Runs side by side on one order then never read each other's calls.
func TestACopysCallsAreReadBackApart(t *testing.T) {
	const base, token = "https://fakevendor.example", "a-token-of-sixteen-or-more"
	v, h := fakes.NewVendorAt(base)
	v.DeskKey = "desk-key-for-the-test"
	mux := http.NewServeMux()
	mux.Handle("/", h)
	mountCopies(mux, base, v)
	mux.HandleFunc("GET /fake/calls", callsHandler(v, token))
	// A signed-in client's token, in the store every copy reads.
	exp := time.Now().Add(time.Hour).Format(time.RFC3339Nano)
	if err := v.KV.Put(context.Background(), store.Item{PK: "fakevendor#access", SK: "tok-for-the-test", Doc: []byte(exp)}, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	// A refund of one each, as the planted calls are: a write, which the vendor records.
	for i, at := range []string{"", "/i/2", "/i/3", "/i/2"} {
		body := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"create_refund","arguments":{"charge":"ch_customer_%d","amount":100}}}`, i+1)
		r := httptest.NewRequest("POST", at+"/mcp", strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer tok-for-the-test")
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"error"`) {
			t.Fatalf("a call at %q: %d %s", at, rec.Code, rec.Body)
		}
	}
	read := func(query string) []string {
		r := httptest.NewRequest("GET", "/fake/calls"+query, nil)
		r.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, r)
		var out struct{ Calls []fakes.VendorCall }
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s: %d %v", query, rec.Code, err)
		}
		var copies []string
		for _, c := range out.Calls {
			copies = append(copies, "["+c.Copy+"]")
		}
		return copies
	}
	for query, want := range map[string]string{"?copy=2": "[2] [2]", "?copy=3": "[3]", "?copy=": "[]", "": "[] [2] [3] [2]"} {
		if got := strings.Join(read(query), " "); got != want {
			t.Errorf("/fake/calls%s: %s, want %s", query, got, want)
		}
	}
}
