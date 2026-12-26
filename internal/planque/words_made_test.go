package planque

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/store"
	"github.com/kiff/planque/internal/words"
)

// wordsIn is g's words in lang, as somebody reads them.
func wordsIn(g *Grant, lang string) string {
	_, text := g.shown(lang)
	return text
}

// storedAs is what the store keeps of a grant, field by field.
func storedAs(t *testing.T, s *Server, id string) (map[string]json.RawMessage, int) {
	t.Helper()
	it, ok, err := s.KV.Get(t.Context(), tenantPK(tenant), skGrant(id))
	if err != nil || !ok {
		t.Fatalf("%s: %v %v", id, ok, err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(it.Doc, &doc); err != nil {
		t.Fatal(err)
	}
	return doc, len(it.Doc)
}

// Invariant: a connection's record doesn't grow with the languages planque speaks, and an app with many tools can be connected
// Category: reliability
// Attack: 90 tools asked at once, signed in, the account named: the record held its words in 44 languages twice, past what the
// store takes for one, and a list of forty was megabytes
// Refused: the record says which sentence its words are, and has them once, in English
func TestAConnectionsRecordHoldsNoLanguages(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	id, _ := e.request()
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	for len(g.Request.Tools) < 90 {
		one := g.Request.Tools[0]
		one.Name = fmt.Sprintf("tool_%d", len(g.Request.Tools))
		one.Title = strings.Repeat("a long title ", 6)
		g.Request.Tools = append(g.Request.Tools, one)
	}
	g.Account, g.Status, g.SignedIn = "ana@example.com", StatusSignedIn, true
	nameAccountInWords(g)
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	doc, size := storedAs(t, e.s, id)
	if size > 64<<10 || doc["texts"] != nil || doc["asked_texts"] != nil || string(doc["said"]) != `"named"` || string(doc["said_before"]) != `"asked"` {
		t.Fatalf("the record is %d bytes, said %s, before %s", size, doc["said"], doc["said_before"])
	}
	g, _ = e.s.loadGrant(t.Context(), tenant, id)
	for _, lang := range words.Languages {
		want := accountWords(words.Approve(lang), g.Request, "ana@example.com") + "\n" + words.MoneyModeIn(lang).Unknown
		if l, text := g.shown(lang); l != lang || text != want {
			t.Fatalf("%s: read in %s %q", lang, l, text)
		}
	}
}

// Invariant: a record from before leaves its kept words at the next list, and says what it said, under the same digests
// Category: evidence
// Attack: a connection made before, at each of its steps, waits for a yes as planque's version changes
// Refused: its words in each language are the ones it kept, with the line on whether the money is real that they lacked, so
// that a yes to the words without it is none; and what was signed isn't touched
func TestARecordFromBeforeSaysWhatItSaid(t *testing.T) {
	e := newEnv(t)
	e.s.DigestV2 = true
	id := e.connectedRefunds()
	list := map[string]any{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/tools", map[string]any{"tools": []any{list}}, nil, "k_setup"); st != 200 {
		t.Fatalf("add: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil || g.Said != saidAdded {
		t.Fatalf("%v %q", err, g.Said)
	}
	kept, digests := map[string]string{}, map[string]string{}
	request, _ := json.Marshal(g.Request)
	for _, lang := range words.Languages {
		_, kept[lang] = g.sentenceIn(g.saying(), lang)
		digests[lang], _ = asAPhoneDigests(request, lang, kept[lang])
	}
	signed := *g.Approval
	// As the version before wrote it.
	it, _, _ := e.s.KV.Get(t.Context(), tenantPK(tenant), skGrant(id))
	var doc map[string]any
	_ = json.Unmarshal(it.Doc, &doc)
	delete(doc, "said")
	doc["texts"], doc["text"] = kept, kept["en"]
	it.Doc, _ = json.Marshal(doc)
	if err := e.s.KV.Put(t.Context(), it, store.Cond{}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := listed(t, e, ""); len(got) != 1 {
			t.Fatalf("listed: %v", got)
		}
	}
	after, _ := storedAs(t, e.s, id)
	if after["texts"] != nil || string(after["said"]) != `"added"` {
		t.Fatalf("after a list: said %s, texts %.40s", after["said"], after["texts"])
	}
	if g, err = e.s.loadGrant(t.Context(), tenant, id); err != nil {
		t.Fatal(err)
	}
	if g.ver != it.Ver+1 {
		t.Errorf("written %d times, want once", g.ver-it.Ver)
	}
	for lang, text := range kept {
		if want := text + "\n" + words.MoneyModeIn(lang).Unknown; wordsIn(g, lang) != want {
			t.Fatalf("%s: %q, want %q", lang, wordsIn(g, lang), want)
		}
		if _, _, ok := g.signed(digests[lang]); ok {
			t.Fatalf("%s: a yes to the words without the line was taken", lang)
		}
	}
	if g.Approval.Text != signed.Text || g.Approval.Lang != signed.Lang || g.Approval.Signature != signed.Signature {
		t.Fatalf("what was signed changed: %+v", g.Approval)
	}
}

// A record from before its names stood between marks is told by its words all the same, and not by its steps.
func TestARecordFromBeforeItsNamesHadMarksSaysWhatItSaid(t *testing.T) {
	for _, said := range []string{saidAsked, saidNamed, saidAdded} {
		g := &Grant{Status: StatusSignedIn, SignedIn: true, Connector: &ConnectorState{AccountName: "Demo Shop"},
			Request: Request{AgentName: "Refunds (Paris)", Connector: &ConnectorRequest{Title: "Slack"}}}
		if said == saidAdded {
			g.Status, g.Request.Tools = StatusPending, []ToolRequest{{Tool: "T", Title: "Post", Name: "post"}}
		}
		g.says(said)
		g.Text = strings.NewReplacer(`"Refunds Paris"`, "Refunds (Paris)", `"Demo Shop"`, "Demo Shop").Replace(g.Text)
		if strings.Contains(g.Text, `"`) {
			t.Fatalf("%s: %q still has its marks", said, g.Text)
		}
		g.Said = ""
		doc, _ := json.Marshal(g)
		var read Grant
		if err := json.Unmarshal(doc, &read); err != nil || read.Said != said {
			t.Errorf("%s was read as %q: %v", said, read.Said, err)
		}
	}
}

// Invariant: a sign-in half way as planque's version changes ends in the words it was asked in
// Category: authority
// Attack: the callback named the account, a list is read, and the person cancels: the words went on naming the account whose
// sign-in was just revoked, and the next yes would have signed them
// Refused: what was asked comes back, and the digest signed first is taken, whether or not a list was read in between
func TestASignInHalfWayAcrossAVersionGoesBackToWhatWasAsked(t *testing.T) {
	for _, list := range []bool{true, false} {
		e := newEnv(t)
		e.s.DigestV2 = true
		e.enrol()
		id, _ := e.request()
		g, err := e.s.loadGrant(t.Context(), tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		asked := wordsIn(g, "de")
		first, _ := g.digestIn("de")
		g.Account, g.Status, g.SignedIn, g.ConfirmBy = "ana@example.com", StatusSignedIn, true, e.s.now().Add(10*time.Minute)
		nameAccountInWords(g)
		named := wordsIn(g, "de")
		// As the version before wrote it.
		_, g.Text = g.sentenceIn(saidNamed, "en")
		g.Said, g.SaidBefore = "", ""
		if err := e.s.saveGrant(t.Context(), g); err != nil {
			t.Fatal(err)
		}
		if list {
			if got := listed(t, e, ""); got[id] != StatusSignedIn {
				t.Fatalf("listed: %v", got)
			}
		}
		g, _ = e.s.loadGrant(t.Context(), tenant, id)
		if named == asked || wordsIn(g, "de") != named {
			t.Fatalf("list %v: it says %q, want %q", list, wordsIn(g, "de"), named)
		}
		if _, text, ok := g.signed(first); !ok || text != asked {
			t.Fatalf("list %v: the digest signed first gives %q %v", list, text, ok)
		}
		if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/sign-in/cancel", map[string]any{}, e.phone, ""); st != 200 {
			t.Fatalf("list %v: cancel %d %v", list, st, out)
		}
		if g, _ = e.s.loadGrant(t.Context(), tenant, id); g.Status == StatusSignedIn || wordsIn(g, "de") != asked {
			t.Fatalf("list %v: cancelled, it is %s and says %q, want %q", list, g.Status, wordsIn(g, "de"), asked)
		}
	}
}

// Invariant: a digest is taken only over the words the record makes as it stands
// Category: authority
// Attack: the account's name, or a tool, changes between what a person read and their yes
// Refused: the digest they read is none of the connection's any more, and approves nothing
func TestADigestOfWordsTheRecordNoLongerMakesIsRefused(t *testing.T) {
	g := &Grant{Status: StatusSignedIn, SignedIn: true, Account: "ana@example.com", Request: Request{Agent: "agt_taf", Server: "https://mcp.example.com/mcp",
		Tools: []ToolRequest{{Tool: "read_mail", Title: "Read mail", ReadOnly: true}}}}
	g.says(saidNamed)
	read, _ := g.digestIn("de")
	if lang, _, ok := g.signed(read); !ok || lang != "de" {
		t.Fatalf("its own words: %q %v", lang, ok)
	}
	for what, change := range map[string]func(*Grant){
		"the account": func(g *Grant) { g.Account = "ben@example.com" },
		"a tool":      func(g *Grant) { g.Request.Tools = []ToolRequest{{Tool: "send_mail", Title: "Send mail"}} },
	} {
		now := *g
		change(&now)
		if lang, _, ok := now.signed(read); ok {
			t.Errorf("%s changed, and what was read in %s is taken", what, lang)
		}
	}
}

// Invariant: one record nobody can make words from doesn't take an owner's list down
// Category: reliability
// Attack: a record of a shape planque no longer writes, among others
// Refused: the list comes whole, and that one reads in the English words it keeps
func TestAListComesWithARecordNoWordsAreMadeFrom(t *testing.T) {
	e := newEnv(t)
	id := e.connectedRefunds()
	odd := &Grant{ID: "grt_odd", Tenant: tenant, Status: StatusConnected, SignedIn: true, Text: "words from long ago",
		Request: Request{Kind: KindAPIKey, Tenant: tenant, CatalogEntry: "gmail-key@1", Tools: []ToolRequest{{Tool: "a", Name: "a"}}}}
	if err := e.s.saveGrant(t.Context(), odd); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got := listed(t, e, ""); got[id] != StatusConnected || got["grt_odd"] != StatusConnected {
			t.Fatalf("listed: %v", got)
		}
	}
	if g, _ := e.s.loadGrant(t.Context(), tenant, "grt_odd"); wordsIn(g, "fr") != "words from long ago" {
		t.Fatalf("it reads: %q", wordsIn(g, "fr"))
	}
}
