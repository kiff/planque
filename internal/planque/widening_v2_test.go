package planque

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A widening (a site change, tools added to a connected grant) is signed over
// the words the phone showed with it, never over the request alone: a v1
// signature, which carries no words, proves nobody read what it widens.

func TestASiteChangeSignedOverTheRequestAloneChangesNothing(t *testing.T) {
	e := newBrowserEnv(t)
	g := e.connect()
	st, offer := e.askSitesOn(g, "shop.example", "other.example")
	if st != 200 {
		t.Fatalf("ask: %d %v", st, offer)
	}
	var request Request
	if err := json.Unmarshal(mustJSON(offer["request"]), &request); err != nil {
		t.Fatal(err)
	}
	v1, err := digest(request)
	if err != nil {
		t.Fatal(err)
	}
	if st, out := e.approveSitesOn(g, v1); st != 409 || !strings.Contains(out["error"].(string), "digest_v 2") {
		t.Fatalf("a site change signed over the request alone: %d %v", st, out)
	}
	if w := e.reload(g); !slices.Equal(w.Request.Browser.Sites, []string{"shop.example"}) || w.SitesApproval != nil || w.SitesChange == nil {
		t.Fatalf("the grant changed on a signature with no words: %v %+v", w.Request.Browser.Sites, w.SitesApproval)
	}
	// The words shown, signed, still change it.
	if st, out := e.approveSitesOn(g, offer["digest"].(string)); st != 200 {
		t.Fatalf("approve with the offered digest: %d %v", st, out)
	}
	if w := e.reload(g); w.SitesApproval == nil || w.SitesApproval.Text != offer["text"] {
		t.Fatalf("the receipt isn't the words signed: %+v", w.SitesApproval)
	}
}

func TestToolsAddedToAConnectedGrantAreNotApprovedOverTheRequestAlone(t *testing.T) {
	e := newEnv(t)
	id := e.connectedRefunds()
	e.s.DigestV2 = true
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	list := map[string]any{"tool": "list_charges", "title": "List charges", "name": "list_charges", "read_only": true}
	st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{list}}, nil, "k_setup")
	if st != 200 || out["status"] != StatusPending || out["digest_v"] != float64(2) {
		t.Fatalf("add: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.Digest == out["digest"] {
		t.Fatal("the view's digest is the request-only one")
	}
	if st, res := e.do("POST", acct+"/approve", map[string]string{"digest": g.Digest}, e.phone, ""); st != 409 || !strings.Contains(res["error"].(string), "digest_v 2") {
		t.Fatalf("tools added, signed over the request alone: %d %v", st, res)
	}
	if w, _ := e.s.loadGrant(t.Context(), tenant, id); w.Status != StatusPending || slices.ContainsFunc(w.Tools, func(x GrantedTool) bool { return x.Name == "list_charges" }) {
		t.Fatalf("the tool was added on a signature with no words: %s %v", w.Status, w.Tools)
	}
	// The words shown, signed, add it.
	if st, res := e.do("POST", acct+"/approve", map[string]string{"digest": out["digest"].(string)}, e.phone, ""); st != 200 || res["status"] != StatusConnected {
		t.Fatalf("approve with the view's digest: %d %v", st, res)
	}
}

// A first approval isn't a widening of a connection: it still takes either
// digest, so a build from before digest_v 2 connects as before.
func TestAFirstApprovalStillTakesTheRequestOnlyDigest(t *testing.T) {
	e := newEnv(t)
	e.s.DigestV2 = true
	id := e.listedGrant()
	acct := "/v1/accounts/" + tenant + "/grants/" + id
	refund := map[string]any{"tool": "create_refund", "title": "Refund a charge", "name": "create_refund", "amount_argument": "amount", "amount_unit": "EUR", "amount_scale": 2}
	if st, out := e.do("POST", acct+"/tools", map[string]any{"tools": []any{refund}}, nil, "k_setup"); st != 200 {
		t.Fatalf("set tools: %d %v", st, out)
	}
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if st, out := e.do("POST", acct+"/approve", map[string]string{"digest": g.Digest}, e.phone, ""); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("a first approval over the request alone: %d %v", st, out)
	}
}
