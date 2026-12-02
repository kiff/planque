package planque

import (
	"context"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/profile"
)

// The phone signs the language it showed the words in (words_lang) beside
// their digest: planque takes it, and the signed body it hands KIFF keeps it
// as signed. Any other field planque doesn't know there is still refused.
func TestASignedWordsLanguageIsTaken(t *testing.T) {
	e := newBrowserEnv(t)
	st, out := e.ask(map[string]any{"browser": map[string]any{"sites": []string{"shop.example"}, "currency": "EUR"}})
	if st != 201 || out["status"] != StatusPending {
		t.Fatalf("ask: %d %v", st, out)
	}
	id := out["id"].(string)
	g, err := e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	hash, _ := profile.Digest(g.Request.Profile)
	approve := func(signed map[string]any) (int, map[string]any) {
		return e.do("POST", "/v1/accounts/"+tenant+"/grants/"+id+"/approve", map[string]any{"digest": g.Digest, "kiff_profile": signed}, e.phone, "")
	}
	words := strings.Repeat("a", 64)

	if st, out := approve(map[string]any{"profile_sha256": hash, "words_sha256": words, "words_language": "fr"}); st != 400 || !strings.Contains(out["error"].(string), "words_language") {
		t.Fatalf("an unknown field in the signed profile: %d %v", st, out)
	}
	if st, out := approve(map[string]any{"profile_sha256": hash, "words_sha256": words, "words_lang": "fr"}); st != 200 || out["status"] != StatusConnected {
		t.Fatalf("approve with words_lang: %d %v", st, out)
	}
	g, err = e.s.loadGrant(context.Background(), tenant, id)
	if err != nil {
		t.Fatal(err)
	}
	if g.Approval == nil || !strings.Contains(g.Approval.Body, `"words_lang":"fr"`) {
		t.Fatalf("the signed body KIFF checks lost words_lang: %+v", g.Approval)
	}
}
