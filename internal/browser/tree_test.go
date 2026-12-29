package browser

import (
	"encoding/base64"
	"encoding/json"
	"math/rand"
	"net/url"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// readVector is the structured read's shared vector, as tafs has it.
type readVector struct {
	Sites           []string            `json:"sites"`
	NodeKeys        []string            `json:"node_keys"`
	RefusedWords    map[string][]string `json:"refused_words"`
	SortFilterWords map[string][]string `json:"sort_filter_words"`
	Stale           struct {
		Reason string `json:"reason"`
	} `json:"stale"`
}

func loadReadVector(t *testing.T) readVector {
	t.Helper()
	raw, err := os.ReadFile("testdata/browser-read.json")
	if err != nil {
		t.Fatal(err)
	}
	var v readVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// planque runs the extension's word lists, word for word, and a node has
// exactly the vector's keys.
func TestTheTreeIsTheVectorsShape(t *testing.T) {
	v := loadReadVector(t)
	if !reflect.DeepEqual(v.RefusedWords, refusedWords) {
		t.Fatal("planque's refused words aren't the vector's")
	}
	// No list makes a click a view: the only words left only refuse.
	if v.SortFilterWords != nil {
		t.Fatal("the vector still has sort_filter_words")
	}
	var keys []string
	ty := reflect.TypeOf(Node{})
	for i := 0; i < ty.NumField(); i++ {
		keys = append(keys, strings.Split(ty.Field(i).Tag.Get("json"), ",")[0])
	}
	if !reflect.DeepEqual(keys, v.NodeKeys) {
		t.Fatalf("a node's keys are %v, the vector's %v", keys, v.NodeKeys)
	}
}

// A refused word is a whole word in a spaced script and anywhere in an
// unspaced one, in every list's language. No phrase is set apart: "Order
// by price" holds "order", so it refuses, as the extension's list does.
func TestRefusedWords(t *testing.T) {
	for text, want := range map[string]bool{
		"Buy now":              true,
		"In den Warenkorb":     true,
		"Jetzt KAUFEN":         true,
		"S’abonner":            true,
		"カートに入れる":              true,
		"今すぐ購入":                true,
		"Order by price":       true,
		"Sort by: price":       false,
		"Buyers' guide":        false,
		"Payment-free returns": false,
		"Price: low to high":   false,
		"Sortieren":            false,
	} {
		if got := RefusedIn(text); got != want {
			t.Errorf("RefusedIn(%q) = %v", text, got)
		}
	}
}

// A read is decoded strictly: a node with another key is dropped with
// what's under it, a field keeps no children and a select only its options'
// names, an act on a text node or of another kind is dropped, an address
// that isn't https is dropped, and names and addresses are masked again.
func TestATreeIsDecodedStrictly(t *testing.T) {
	raw := json.RawMessage(`[
	 {"ref":"e1","role":"list","name":"Products","children":[
	  {"ref":"e1.1","role":"listitem","name":"","children":[
	   {"ref":"e1.1.1","role":"link","name":"TV","url":"https://u:p@shop.example/p/1?token=abc123&q=tv#access_token=zz","act":"link"},
	   {"ref":"e1.1t0","role":"text","name":"Saved card 4242 4242 4242 4242","act":"link"}]},
	  {"ref":"e1.2","role":"listitem","name":"","value":"Anna Schmidt","children":[{"ref":"e1.2.1","role":"text","name":"under a dropped node"}]}]},
	 {"ref":"e2","role":"textbox","name":"Message","children":[{"ref":"e2t0","role":"text","name":"my private message"}]},
	 {"ref":"e3","role":"combobox","name":"Sort","act":"select","children":[{"ref":"e3.1","role":"option","name":"Price","act":"check"},{"ref":"e3.2","role":"text","name":"stray"}]},
	 {"ref":"e4","role":"link","name":"Away","url":"javascript:alert(1)","act":"sideways"},
	 {"ref":"e5","role":"button","name":"x","selected":true},
	 {"ref":"e6","role":"link","name":3}
	]`)
	tree, err := DecodeTree(raw)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(tree)
	out := string(b)
	for _, never := range []string{"Anna Schmidt", "under a dropped node", "my private message", "4242 4242", "abc123", "u:p@", "=zz", "stray", "javascript", "sideways", "selected", `"e5"`, `"e6"`} {
		if strings.Contains(out, never) {
			t.Errorf("the decoded tree holds %q: %s", never, out)
		}
	}
	link := findRef(tree, "e1.1.1")
	text := findRef(tree, "e1.1t0")
	sel := findRef(tree, "e3")
	if link == nil || link[2].Act != ViewLink || link[2].URL != "https://shop.example/p/1?token=%5Bmasked%5D&q=tv#access_token=%5Bmasked%5D" {
		t.Fatalf("the link: %+v", link)
	}
	if text == nil || text[2].Act != "" || text[2].Name != "Saved card •••• 4242" {
		t.Fatalf("the text node: %+v", text)
	}
	if sel == nil || len(sel[0].Children) != 1 || !reflect.DeepEqual(sel[0].Children[0], Node{Ref: "e3.1", Role: "option", Name: "Price"}) || sel[0].Act != ViewSelect {
		t.Fatalf("the select: %+v", sel)
	}
	if e2 := findRef(tree, "e2"); e2 == nil || len(e2[0].Children) != 0 {
		t.Fatalf("the textbox: %+v", e2)
	}
	if e4 := findRef(tree, "e4"); e4 == nil || e4[0].URL != "" || e4[0].Act != "" {
		t.Fatalf("the javascript link: %+v", e4)
	}
	if _, err := DecodeTree(json.RawMessage(`{"ref":"e1"}`)); err == nil {
		t.Error("a tree that isn't a list was taken")
	}
}

// A view step is checked against the latest read before it goes out.
func TestAViewStepIsCheckedAgainstTheLatestRead(t *testing.T) {
	sites := loadReadVector(t).Sites
	latest := []Node{
		{Ref: "e1", Role: "list", Children: []Node{
			{Ref: "e1.1", Role: "listitem", Children: []Node{
				{Ref: "e1.1.1", Role: "link", Name: "55\" TV", URL: "https://shop.example/p/1", Act: ViewLink},
				{Ref: "e1.1t0", Role: "text", Name: "288 €"},
			}},
			{Ref: "e1.2", Role: "listitem", Children: []Node{
				{Ref: "e1.2.1", Role: "link", Name: "Details", URL: "https://shop.example/p/2", Act: ViewLink},
				{Ref: "e1.2t0", Role: "text", Name: "In den Warenkorb"},
			}},
		}},
		{Ref: "e2", Role: "link", Name: "Elsewhere", URL: "https://other.example/x", Act: ViewLink},
		{Ref: "e3", Role: "combobox", Name: "Sort", Act: ViewSelect, Children: []Node{{Ref: "e3.1", Role: "option", Name: "Price: low to high"}, {Ref: "e3.2", Role: "option", Name: "Buy again"}}},
		{Ref: "e4", Role: "button", Name: "Kaufen", Act: ViewPage},
		{Ref: "e5", Role: "button", Name: "Show more", Act: ViewPage},
		{Ref: "e6", Role: "button", Name: "Add"},
	}
	for _, c := range []struct {
		ref, kind, choose, want string
	}{
		{"e1.1.1", ViewLink, "", ""},
		{"e3", ViewSelect, "Price: low to high", ""},
		{"e5", ViewPage, "", ""},
		{"e9", ViewLink, "", loadReadVector(t).Stale.Reason},
		{"e1.1.1", ViewSelect, "", CodeNotAView},
		{"e6", ViewPage, "", CodeNotAView},
		{"e1.1t0", ViewLink, "", CodeNotAView},
		{"e2", ViewLink, "", CodeOffSite},
		{"e1.2.1", ViewLink, "", CodeRefusedWrd},
		{"e4", ViewPage, "", CodeRefusedWrd},
		{"e3", ViewSelect, "Buy again", CodeRefusedWrd},
		{"e3", ViewSelect, "Not an option", CodeNotAView},
		{"e3", ViewSelect, "", CodeNotAView},
		{"e5", ViewPage, "Price: low to high", CodeNotAView},
	} {
		if got, why := CheckView(latest, c.ref, c.kind, c.choose, sites); got != c.want {
			t.Errorf("%s %s %q: %q (%s), want %q", c.ref, c.kind, c.choose, got, why, c.want)
		}
	}
	if got, _ := CheckView(latest, "e1.1.1", ViewLink, "", nil); got != CodeOffSite {
		t.Errorf("a link with no sites: %q", got)
	}
}

// The extension and planque mask an address the same way, case for case: kiff/tafs's vectors/url-mask.json, copied
// byte for byte.
func TestMaskURLAnswersTheSharedVector(t *testing.T) {
	raw, err := os.ReadFile("testdata/url-mask.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Cases []struct{ Name, In, Out string } `json:"cases"`
	}
	if err := json.Unmarshal(raw, &v); err != nil || len(v.Cases) == 0 {
		t.Fatalf("the vector: %v", err)
	}
	for _, c := range v.Cases {
		if got := MaskURL(c.In); got != c.Out {
			t.Errorf("%s: MaskURL(%q) = %q, want %q", c.Name, c.In, got, c.Out)
		}
	}
}

// What stands beside a sign-in's token or code in a fragment is hidden, so it's among the pairs that the page may not have
// written itself.
func TestHiddenPairsAreTheOnesASignInBrings(t *testing.T) {
	for in, want := range map[string][]string{
		"https://app.example/cb#access_token=T&sessid=Q2":   {"access_token=T", "sessid=Q2"},
		"https://app.example/#/cb?code=T&sessid=Q2":         {"code=T", "sessid=Q2"},
		"https://app.example/cb#area_code=130000&sessid=Q2": {"area_code=130000"},
	} {
		if got := HiddenPairs(in); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", in, got, want)
		}
	}
}

// Random keys, as a file share writes them: 1,500 of 16 bytes and 1,500 of 32, each in standard base64 (padded), base64url
// and percent-encoded standard base64, alone in a fragment and before &x=1. None is kept. Seeded, so a failure repeats.
func TestMaskURLMasksEveryRandomKeyInAFragment(t *testing.T) {
	r := rand.New(rand.NewSource(0x9e3779b9))
	kept := 0
	var first []string
	for _, n := range []int{16, 32} {
		for i := 0; i < 1500; i++ {
			b := make([]byte, n)
			r.Read(b)
			for _, key := range []string{base64.StdEncoding.EncodeToString(b), base64.RawURLEncoding.EncodeToString(b), url.QueryEscape(base64.StdEncoding.EncodeToString(b))} {
				for _, tail := range []string{"", "&x=1"} {
					if got := MaskURL("https://files.example/s#" + key + tail); got != "https://files.example/s#%5Bmasked%5D"+tail {
						kept++
						if len(first) < 5 {
							first = append(first, key+tail+" -> "+got)
						}
					}
				}
			}
		}
	}
	if kept > 0 {
		t.Fatalf("%d of 18,000 kept, first: %v", kept, first)
	}
}
