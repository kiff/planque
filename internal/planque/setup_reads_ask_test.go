package planque

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

// reaskGrant is a connected Stripe grant asked for by Setup, with two Setup
// reads and a refund: its id, and KIFF's names of the two reads, sorted.
func (e *env) reaskGrant() (string, []string) {
	e.t.Helper()
	e.enrol()
	details := map[string]any{"tool": "stripe_api_details", "title": "Look up an operation's fields", "read_only": true, "setup_reads": true}
	read := map[string]any{"tool": "stripe_api_read", "name": "get_charge", "title": "Get charge", "read_only": true, "setup_reads": true,
		"fixed_arguments": map[string]any{"stripe_api_operation_id": "GetChargesCharge"},
		"arguments":       map[string]any{"charge": map[string]any{"path": "parameters.id", "type": "string", "required": true}}}
	refund := map[string]any{"tool": "create_refund", "title": "Refund a charge", "amount_argument": "amount"}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{details, read, refund}}, nil, "k_setup")
	if st != 201 {
		e.t.Fatalf("request: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.approveAndSignIn(id, out["digest"].(string)); st != 200 {
		e.t.Fatalf("confirm: %d %v", st, out)
	}
	if len(e.kiff.SetupReads) != 1 {
		e.t.Fatalf("read Cards asked at the connect: %+v", e.kiff.SetupReads)
	}
	reads := slices.Clone(e.kiff.SetupReads[0].Tools)
	slices.Sort(reads)
	return id, reads
}

// Attack: an agent widens a connection through Setup's re-ask (a tool, a use, another agent, a write, a grant not held), or a
// person's "it only reads" is taken outside the signed approve of a re-ask (kinds alone, a tool not asked, a first request's
// approve), or a re-ask that lapsed, was replaced or was refused by KIFF is approved anyway
// Refused: each is refused and KIFF isn't asked; the owner's signed approve of the re-ask re-issues Setup's read Card at KIFF with
// the re-ask's id and the body as signed, kinds in it, and the grant's tools and approval stay as they were
func TestSetupReadsAskedAgainAreApprovedByTheOwnerAndNothingMore(t *testing.T) {
	e := newEnv(t)
	id, reads := e.reaskGrant()
	grants := "/v1/accounts/" + tenant + "/grants/"
	_, before := e.do("GET", grants+id, nil, nil, "k_setup")
	stored, _ := e.s.loadGrant(t.Context(), tenant, id)
	approval := *stored.Approval
	ask := func(body any, key string) (int, map[string]any) {
		t.Helper()
		return e.do("POST", grants+id+"/setup-reads", body, nil, key)
	}
	for name, c := range map[string]struct {
		body any
		key  string
	}{
		"tools beside the reads":   {map[string]any{"setup_reads": []string{"stripe_api_details"}, "tools": []any{}}, "k_setup"},
		"a use beside the reads":   {map[string]any{"setup_reads": []string{"stripe_api_details"}, "uses": []any{}}, "k_setup"},
		"an agent named":           {map[string]any{"setup_reads": []string{"stripe_api_details"}, "agent": "agt_taf"}, "k_setup"},
		"no reads":                 {map[string]any{"setup_reads": []string{}}, "k_setup"},
		"a write":                  {map[string]any{"setup_reads": []string{"create_refund"}}, "k_setup"},
		"a tool it doesn't have":   {map[string]any{"setup_reads": []string{"list_charges"}}, "k_setup"},
		"a read twice":             {map[string]any{"setup_reads": []string{"stripe_api_details", "stripe_api_details"}}, "k_setup"},
		"another agent's key":      {map[string]any{"setup_reads": []string{"stripe_api_details"}}, "k_taf"},
		"another account's key":    {map[string]any{"setup_reads": []string{"stripe_api_details"}}, "k_other"},
		"a session that isn't one": {map[string]any{"setup_reads": []string{"stripe_api_details"}, "session": "not a session\n"}, "k_setup"},
	} {
		if st, out := ask(c.body, c.key); st < 400 {
			t.Errorf("%s: %d %v", name, st, out)
		}
	}
	if s, _ := e.s.loadGrant(t.Context(), tenant, id); s.SetupReadsAsk != nil {
		t.Fatalf("a refused re-ask was kept: %+v", s.SetupReadsAsk)
	}

	// Asked again, by the vendor's name of one read: the Card's every read waits for the owner, and KIFF isn't asked yet.
	st, out := ask(map[string]any{"setup_reads": []string{"stripe_api_details"}}, "k_setup")
	if st != 202 || out["id"] != id || out["status"] != "reads_pending" {
		t.Fatalf("re-ask: %d %v", st, out)
	}
	digest, _ := out["digest"].(string)
	_, g := e.do("GET", grants+id, nil, nil, "k_setup")
	a, _ := g["setup_reads_ask"].(map[string]any)
	if a == nil || a["digest"] != digest || mustJSONString(a["tools"]) != mustJSONString(reads) {
		t.Fatalf("the grant's re-ask: %v, want %v and %s", a, reads, digest)
	}
	if len(e.kiff.SetupReads) != 1 {
		t.Fatalf("KIFF asked before the owner approved: %+v", e.kiff.SetupReads)
	}
	pending, _ := e.s.loadGrant(t.Context(), tenant, id)
	if digest != setupReadsAskDigest(tenant, id, reads, pending.SetupReadsAsk.ID) {
		t.Fatalf("the re-ask's digest %s isn't KIFF's", digest)
	}

	approve := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		return e.do("POST", grants+id+"/approve", body, e.phone, "")
	}
	card := map[string]string{"setup-reads-" + id: "sha256:" + strings.Repeat("a", 64)}
	for name, body := range map[string]map[string]any{
		"kinds with no kinds_said":          {"digest": digest, "kinds": map[string]string{reads[0]: "read"}},
		"kinds_said with no kinds":          {"digest": digest, "kinds_said": card},
		"a kind for a tool not asked":       {"digest": digest, "kinds": map[string]string{"create_refund": "read"}, "kinds_said": card},
		"a profile beside it":               {"digest": digest, "kiff_profile": map[string]any{}},
		"kinds with the grant's own digest": {"digest": before["digest"], "kinds": map[string]string{reads[0]: "read"}, "kinds_said": card},
	} {
		if st, out := approve(body); st < 400 {
			t.Errorf("approve, %s: %d %v", name, st, out)
		}
	}
	if len(e.kiff.SetupReads) != 1 {
		t.Fatalf("a refused approve asked KIFF: %+v", e.kiff.SetupReads)
	}

	// The owner's approve, saying the first read only reads: KIFF re-issues the Card on the re-ask, the body as signed.
	signed := map[string]any{"digest": digest, "kinds": map[string]string{reads[0]: "read"}, "kinds_said": card}
	if st, out := approve(signed); st != 200 {
		t.Fatalf("the owner's approve: %d %v", st, out)
	}
	if len(e.kiff.SetupReads) != 2 {
		t.Fatalf("read Cards asked: %+v", e.kiff.SetupReads)
	}
	got := e.kiff.SetupReads[1]
	var body struct {
		Digest    string            `json:"digest"`
		Kinds     map[string]string `json:"kinds"`
		KindsSaid map[string]string `json:"kinds_said"`
	}
	if err := json.Unmarshal([]byte(got.Approval.Body), &body); err != nil {
		t.Fatal(err)
	}
	if got.Agent != "agt_setup" || got.Grant != id || got.Reask != pending.SetupReadsAsk.ID || !slices.Equal(got.Tools, reads) ||
		body.Digest != setupReadsAskDigest(tenant, id, got.Tools, got.Reask) || body.Kinds[reads[0]] != "read" || body.KindsSaid["setup-reads-"+id] == "" ||
		!strings.Contains(got.Approval.Message, "/grants/"+id+"/approve") || got.Approval.Signature == "" || got.Approval.DeviceID == "" {
		t.Fatalf("KIFF was asked: %+v (body %s)", got, got.Approval.Body)
	}
	after, _ := e.s.loadGrant(t.Context(), tenant, id)
	if after.SetupReadsAsk != nil || after.Status != StatusConnected || mustJSONString(after.Tools) != mustJSONString(stored.Tools) ||
		after.Approval.Message != approval.Message || after.Digest != stored.Digest {
		t.Fatalf("the grant after: ask %+v, status %s, approval changed %v", after.SetupReadsAsk, after.Status, after.Approval.Message != approval.Message)
	}
	// The same approve again: nothing waits, and KIFF isn't asked.
	if st, _ := approve(signed); st < 400 || len(e.kiff.SetupReads) != 2 {
		t.Errorf("the same approve again: %d, KIFF asked %d times", st, len(e.kiff.SetupReads))
	}

	// A re-ask replaced by a newer one: the first's approve is refused.
	_, first := ask(map[string]any{"setup_reads": []string{"get_charge"}}, "k_setup")
	_, second := ask(map[string]any{"setup_reads": []string{"get_charge"}}, "k_setup")
	if first["digest"] == second["digest"] {
		t.Fatal("two re-asks with one digest")
	}
	if st, _ := approve(map[string]any{"digest": first["digest"]}); st < 400 || len(e.kiff.SetupReads) != 2 {
		t.Errorf("a replaced re-ask's approve: %d", st)
	}
	// Refused by KIFF: the approve says so, and the re-ask still waits.
	e.kiff.SetupReadsRefused = true
	if st, out := approve(map[string]any{"digest": second["digest"]}); st != 502 || !strings.Contains(mustJSONString(out), "KIFF didn't set Setup's reads up again") {
		t.Errorf("refused by KIFF: %d %v", st, out)
	}
	if _, g := e.do("GET", grants+id, nil, nil, "k_setup"); g["setup_reads_ask"] == nil {
		t.Error("the re-ask went with KIFF's refusal")
	}
	e.kiff.SetupReadsRefused = false
	// Lapsed: a day on, the approve is refused and the grant no longer shows it.
	e.later(setupReadsAskTTL + time.Minute)
	if st, _ := approve(map[string]any{"digest": second["digest"]}); st < 400 || len(e.kiff.SetupReads) != 2 {
		t.Errorf("a lapsed re-ask's approve: %d", st)
	}
	if _, g := e.do("GET", grants+id, nil, nil, "k_setup"); g["setup_reads_ask"] != nil {
		t.Errorf("a lapsed re-ask is shown: %v", g["setup_reads_ask"])
	}
}

// Attack: a re-ask on a grant whose sign-in planque doesn't hold, or a person's kinds on a first request's approve, before KIFF
// has its tools' classes
// Refused: both are refused, and nothing is connected or asked of KIFF
func TestSetupReadsAreAskedAgainOnlyOnAHeldConnection(t *testing.T) {
	e := newEnv(t)
	e.enrol()
	details := map[string]any{"tool": "stripe_api_details", "title": "Look up an operation's fields", "read_only": true, "setup_reads": true}
	st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants", map[string]any{"server": e.vendor.MCPURL(), "agent": "agt_taf", "tools": []any{details}}, nil, "k_setup")
	if st != 201 {
		t.Fatalf("request: %d %v", st, out)
	}
	id := out["id"].(string)
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/setup-reads", map[string]any{"setup_reads": []string{"stripe_api_details"}}, nil, "k_setup"); st != 409 {
		t.Errorf("a re-ask on a pending grant: %d %v", st, out)
	}
	kinds := map[string]any{"digest": out["digest"], "kinds": map[string]string{"stripe_api_details": "read"}, "kinds_said": map[string]string{"setup-reads-" + id: "sha256:" + strings.Repeat("b", 64)}}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", kinds, e.phone, ""); st != 400 {
		t.Errorf("kinds on a first request's approve: %d %v", st, out)
	}
	if g, _ := e.s.loadGrant(t.Context(), tenant, id); g.Status != StatusPending || len(e.kiff.SetupReads) != 0 {
		t.Errorf("after the refusals: %s, KIFF asked %d times", g.Status, len(e.kiff.SetupReads))
	}
}

// Attack: the grant changes between the re-ask and its approve, or the re-ask names a read the vendor no longer marks
// read-only: a Setup read withdrawn, the sign-in no longer held (at the ask or the approve), the grant no longer connected
// Refused: each is refused, KIFF isn't asked, and a re-ask on a grant no longer connected isn't shown
func TestSetupReadsAskedAgainFollowTheGrantAsItIsNow(t *testing.T) {
	grants := "/v1/accounts/" + tenant + "/grants/"
	change := func(e *env, id string, f func(g *Grant)) {
		t.Helper()
		g, err := e.s.loadGrant(t.Context(), tenant, id)
		if err != nil {
			t.Fatal(err)
		}
		f(g)
		if err := e.s.saveGrant(t.Context(), g); err != nil {
			t.Fatal(err)
		}
	}
	reask := func(e *env, id string) string {
		t.Helper()
		st, out := e.do("POST", grants+id+"/setup-reads", map[string]any{"setup_reads": []string{"stripe_api_details"}}, nil, "k_setup")
		if st != 202 {
			t.Fatalf("re-ask: %d %v", st, out)
		}
		return out["digest"].(string)
	}
	approve := func(e *env, id, digest string) (int, map[string]any) {
		t.Helper()
		return e.do("POST", grants+id+"/approve", map[string]any{"digest": digest}, e.phone, "")
	}
	for name, c := range map[string]struct {
		between func(g *Grant)
		want    int
	}{
		"a Setup read withdrawn after the ask": {func(g *Grant) {
			for i := range g.Tools {
				if g.Tools[i].Tool == "stripe_api_read" {
					g.Tools = slices.Delete(g.Tools, i, i+1)
					return
				}
			}
			t.Fatal("no get_charge read on the grant")
		}, 409},
		"the sign-in no longer held at the approve": {func(g *Grant) { g.SignedIn = false }, 409},
		"the grant no longer connected":             {func(g *Grant) { g.Status = StatusNeedsReconnect }, 409},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			id, _ := e.reaskGrant()
			digest := reask(e, id)
			change(e, id, c.between)
			if st, out := approve(e, id, digest); st != c.want || len(e.kiff.SetupReads) != 1 {
				t.Errorf("approve: %d %v, want %d; KIFF asked %d times", st, out, c.want, len(e.kiff.SetupReads))
			}
			if name == "the grant no longer connected" {
				if _, g := e.do("GET", grants+id, nil, nil, "k_setup"); g["setup_reads_ask"] != nil {
					t.Errorf("a re-ask is shown on a grant no longer connected: %v", g["setup_reads_ask"])
				}
			}
		})
	}
	for name, f := range map[string]func(g *Grant){
		"the sign-in no longer held": func(g *Grant) { g.SignedIn = false },
		"a read the server's list no longer marks read-only": func(g *Grant) {
			// The server's list as read now: it names the read, without its read-only mark.
			i := slices.IndexFunc(g.Catalog, func(c CatalogTool) bool { return c.Name == "stripe_api_details" })
			if i < 0 {
				g.Catalog = append(g.Catalog, CatalogTool{Name: "stripe_api_details"})
			} else {
				g.Catalog[i].ReadOnly = false
			}
		},
	} {
		t.Run("re-ask: "+name, func(t *testing.T) {
			e := newEnv(t)
			id, _ := e.reaskGrant()
			change(e, id, f)
			if st, out := e.do("POST", grants+id+"/setup-reads", map[string]any{"setup_reads": []string{"stripe_api_details"}}, nil, "k_setup"); st < 400 {
				t.Errorf("re-ask: %d %v", st, out)
			}
			if g, _ := e.s.loadGrant(t.Context(), tenant, id); g.SetupReadsAsk != nil {
				t.Errorf("a refused re-ask was kept: %+v", g.SetupReadsAsk)
			}
		})
	}
}

// Attack: a Setup read stored without its read-only mark is asked for again, or put on the re-issued Card; the Card is
// re-issued for another reader than the grant's own
// Refused: a read that isn't read-only is never asked for or carried; the Card goes to the grant's proposer when it has one
func TestSetupReadsAskedAgainTakeOnlyReadOnlyReadsForTheGrantsReader(t *testing.T) {
	grants := "/v1/accounts/" + tenant + "/grants/"
	e := newEnv(t)
	id, reads := e.reaskGrant()
	g, err := e.s.loadGrant(t.Context(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	// stripe_api_details as stored with its Setup mark but not read-only; a proposer, as for a grant an account key asked.
	var unmarked string
	for i := range g.Tools {
		if g.Tools[i].Tool == "stripe_api_details" {
			g.Tools[i].ReadOnly = false
			unmarked = g.Tools[i].Name
		}
	}
	g.Proposer = "agt_proposer"
	if err := e.s.saveGrant(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	if st, out := e.do("POST", grants+id+"/setup-reads", map[string]any{"setup_reads": []string{"stripe_api_details"}}, nil, "k_setup"); st != 400 {
		t.Errorf("a re-ask of a read not marked read-only: %d %v", st, out)
	}
	st, out := e.do("POST", grants+id+"/setup-reads", map[string]any{"setup_reads": []string{"get_charge"}}, nil, "k_setup")
	if st != 202 {
		t.Fatalf("re-ask: %d %v", st, out)
	}
	_, view := e.do("GET", grants+id, nil, nil, "k_setup")
	a, _ := view["setup_reads_ask"].(map[string]any)
	if a == nil || strings.Contains(mustJSONString(a["tools"]), unmarked) || len(a["tools"].([]any)) != len(reads)-1 {
		t.Fatalf("the re-ask's tools: %v, want every read but %s", a, unmarked)
	}
	if st, out := e.do("POST", grants+id+"/approve", map[string]any{"digest": out["digest"]}, e.phone, ""); st != 200 {
		t.Fatalf("approve: %d %v", st, out)
	}
	got := e.kiff.SetupReads[len(e.kiff.SetupReads)-1]
	if got.Agent != "agt_proposer" || slices.Contains(got.Tools, unmarked) {
		t.Errorf("KIFF was asked for %s's Card with %v, want agt_proposer's without %s", got.Agent, got.Tools, unmarked)
	}
}
