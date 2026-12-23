package planque

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

// Invariant: an owner's list says how many approvals' words its records make again, and is the same list whatever they make
// Category: reliability
// Attack: a connection at each of its steps, one whose kept words are none of ours, and one no words can be made from
// Refused: each is counted by the sentence it is, the odd two by name, with nobody's id or words, and the list comes whole
func TestAnOwnersListCountsTheWordsItsRecordsMake(t *testing.T) {
	var logged bytes.Buffer
	e := newEnv(t)
	e.s.Logger = slog.New(slog.NewTextHandler(&logged, nil))
	says := func(when, want string, n int) {
		t.Helper()
		logged.Reset()
		if got := listed(t, e, ""); len(got) != n {
			t.Fatalf("%s: %d listed: %v", when, len(got), got)
		}
		_, line, _ := strings.Cut(logged.String(), `msg="an owner's list, its words made again" `)
		line, _, _ = strings.Cut(line, "\n")
		if line != want {
			t.Fatalf("%s:\n%s\nwant\n%s", when, line, want)
		}
	}
	id := e.connectedRefunds()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	says("tools chosen", "asked=0 named=1 chosen=0 added=0 decided=0 translated=0 none=0 unmade=0", 1)

	list := map[string]any{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}
	st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{list}}, nil, "k_setup")
	if st != 200 {
		t.Fatalf("add: %d %v", st, out)
	}
	says("a tool added, not decided", "asked=0 named=0 chosen=0 added=1 decided=0 translated=0 none=0 unmade=0", 1)
	if st, out := e.do("POST", acct+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	says("and decided", "asked=0 named=0 chosen=0 added=0 decided=1 translated=0 none=0 unmade=0", 1)

	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	was := g.Texts["de"]
	g.Text, g.Texts["en"], g.Texts["de"] = chosenText(english, g), chosenText(english, g), was+" Und mehr."
	if as := wordsMadeAs(g, "de"); as != "translated" {
		t.Fatalf("a sentence changed in one language: %s", as)
	}

	for id, q := range map[string]Request{"grt_other": g.Request, "grt_odd": {Kind: KindAPIKey, Tenant: tenant, CatalogEntry: "gmail-key@1", Tools: g.Request.Tools}} {
		odd := &Grant{ID: id, Tenant: tenant, Status: StatusConnected, SignedIn: true, Request: q, Text: "words from long ago"}
		if err := e.s.saveGrant(t.Context(), odd); err != nil {
			t.Fatal(err)
		}
	}
	says("two odd ones", "asked=0 named=0 chosen=0 added=0 decided=1 translated=0 none=1 unmade=1", 3)
}
