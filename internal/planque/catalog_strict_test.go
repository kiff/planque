package planque

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A catalog operator's bodies are read strictly, as docs/connections.md names
// them: {entry} to draft or change, {digest} to review, and {operator, digest,
// nonce, signed_at, signature} to publish or retire. A field the docs don't
// name, or a body that could be read two ways, is refused before anything
// changes.
func TestACatalogOperatorsBodiesAreReadStrictly(t *testing.T) {
	e, ledger, devices := catalogEnv(t)
	base := "/v1/catalog-entries"
	entry := ledger
	entry.ID = "ledger-read@1"
	var p map[string]any
	_ = json.Unmarshal(entry.Profile, &p)
	p["catalog_entry"] = entry.ID
	entry.Profile, _ = json.Marshal(p)
	extra := func(m map[string]any) map[string]any {
		out := map[string]any{"zz_not_planque": true}
		for k, v := range m {
			out[k] = v
		}
		return out
	}
	if st, _ := e.do("POST", base, extra(entryBody(t, entry)), nil, "t_agent"); st != 400 {
		t.Fatalf("a draft with a field the docs don't name: %d", st)
	}
	st, out := e.do("POST", base, entryBody(t, entry), nil, "t_agent")
	if st != 201 {
		t.Fatalf("the draft as documented: %d %v", st, out)
	}
	digest := out["digest"].(string)
	if st, _ := e.do("PUT", base+"/"+entry.ID, extra(entryBody(t, entry)), nil, "t_ada"); st != 400 {
		t.Fatalf("a change with a field the docs don't name: %d", st)
	}
	if st, _ := e.do("POST", base+"/"+entry.ID+"/review", extra(map[string]any{"digest": digest}), nil, "t_ada"); st != 400 {
		t.Fatalf("a review with a field the docs don't name: %d", st)
	}
	twice := json.RawMessage(`{"digest":"` + "0" + digest[1:] + `","digest":"` + digest + `"}`)
	if st, _ := e.do("POST", base+"/"+entry.ID+"/review", twice, nil, "t_ada"); st != 400 {
		t.Fatalf("a review read two ways: %d", st)
	}
	if st, out := e.do("POST", base+"/"+entry.ID+"/review", map[string]any{"digest": digest}, nil, "t_ada"); st != 200 {
		t.Fatalf("the review as documented: %d %v", st, out)
	}
	ts := e.s.now().UTC().Format(time.RFC3339)
	body := map[string]any{"operator": "op_ben", "digest": digest, "nonce": "nonce-strict-00001", "signed_at": ts,
		"signature": devices["op_ben"].sign(t, e.url, "publish", entry.ID, digest, "nonce-strict-00001", ts)}
	if st, out := e.do("POST", base+"/"+entry.ID+"/publish", extra(body), nil, ""); st != 400 || !strings.Contains(out["error"].(string), "send {operator, digest, nonce, signed_at, signature}") {
		t.Fatalf("a publish with a field the docs don't name: %d %v", st, out)
	}
	if row, _, err := e.s.catalogRow(t.Context(), entry.ID); err != nil || row.State != CatalogReviewed {
		t.Fatalf("a refused publish changed the revision: %+v %v", row.State, err)
	}
}
