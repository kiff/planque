package planque

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/kiff"
	"github.com/kiff/planque/internal/openapi"
	"github.com/kiff/planque/internal/profile"
)

// What a request fixes whole, by the vendor's schema: its words fixed and none left to the taf. A tool that declares the
// amount it moves is a payment, and may fix its description.
func TestAToolFixedWholeLeavesItsTafNoWords(t *testing.T) {
	const mail = `{"properties": {"recipient": {"type": "object", "properties": {"id": {"type": "string"}}}, "subject": {"type": "string"}, "body": {"type": "string"}, "template_id": {"type": "string"}}}`
	const pay = `{"properties": {"amount": {"type": "integer"}, "customer": {"type": "string"}, "description": {"type": "string"}, "receipt_email": {"type": "string"}}}`
	const comment = `{"properties": {"issue": {"type": "string"}, "body": {"type": "string"}}}`
	raw := func(s string) json.RawMessage { return json.RawMessage(s) }
	str := func(path string) Argument { return Argument{Path: path, Type: "string"} }
	type fixed = map[string]json.RawMessage
	type args = map[string]Argument
	amount := Argument{Path: "amount", Type: "integer"}
	for name, c := range map[string]struct {
		schema string
		tool   ToolRequest
		whole  bool
	}{
		"a mail, the taf says to whom":               {mail, ToolRequest{Arguments: args{"who": str("recipient.id")}, Fixed: fixed{"body": raw(`"Thank you."`)}}, true},
		"a mail, fixed whole":                        {mail, ToolRequest{Fixed: fixed{"recipient.id": raw(`"u1"`), "body": raw(`"Thank you."`)}}, true},
		"the taf writes the subject":                 {mail, ToolRequest{Arguments: args{"about": str("subject")}, Fixed: fixed{"body": raw(`"Thank you."`)}}, false},
		"the taf writes it all":                      {mail, ToolRequest{}, false},
		"no words in it":                             {mail, ToolRequest{Arguments: args{"who": str("recipient.id")}, Fixed: fixed{"template_id": raw(`"t1"`)}}, false},
		"a comment":                                  {comment, ToolRequest{Arguments: args{"issue": str("issue")}, Fixed: fixed{"body": raw(`"Done."`)}}, true},
		"a payment, its note fixed":                  {pay, ToolRequest{AmountArg: "amount", Arguments: args{"amount": amount, "customer": str("customer")}, Fixed: fixed{"description": raw(`"Deposit"`)}}, false},
		"a payment, its amount read from the answer": {pay, ToolRequest{AmountPath: "amount", Arguments: args{"customer": str("customer")}, Fixed: fixed{"description": raw(`"Deposit"`)}}, false},
		"the same, no amount declared":               {pay, ToolRequest{Arguments: args{"amount": amount, "customer": str("customer")}, Fixed: fixed{"description": raw(`"Deposit"`)}}, true},
		"a read":                                     {mail, ToolRequest{ReadOnly: true, Fixed: fixed{"body": raw(`"Thank you."`)}}, false},
		"no schema":                                  {``, ToolRequest{Fixed: fixed{"body": raw(`"Thank you."`)}}, false},
	} {
		if got := c.tool.fixedWhole(raw(c.schema)); got != c.whole {
			t.Errorf("%s: %v, want %v", name, got, c.whole)
		}
	}
}

const entryProfile = `{"v":"kiff.profile.v1","vendor":"X","transport":"rest","pin":{"kind":"none"},"source":"catalog","catalog_entry":"x@1","operations":[OPERATION]}`

// refusedLogged is, for each line e logs from now on with the code of a tool fixed whole, what was refused: a connection's
// setup or a taf's call.
func refusedLogged(e *env) func() []string {
	var l logLines
	e.s.Logger = slog.New(slog.NewJSONHandler(&l, nil))
	return func() (out []string) {
		for _, b := range strings.Split(l.String(), "\n") {
			var m map[string]any
			if json.Unmarshal([]byte(b), &m) == nil && m["code"] == refWordsFixed {
				out = append(out, m["msg"].(string))
			}
		}
		return out
	}
}

// signedProfile is a connection's profile whose one operation, by its name in KIFF, has this effect.
func signedProfile(tool, effect, outside string) json.RawMessage {
	resource := `{"arg":"id","noun":"message"`
	if outside != "" {
		resource += `,"outside":` + outside
	}
	return json.RawMessage(strings.Replace(entryProfile, `OPERATION`, `{"tool":"`+tool+`","title":"Write","kind":"write","effect":"`+effect+`","shape":"single","resource":`+resource+`}}`, 1))
}

// The line is due where tafs cloud asks for it: any write by a key; on an app signed in to, one its signed profile says
// goes to people outside. Nothing else is stopped, whatever its words.
func TestTheLineIsDueByTheSignedProfileAlone(t *testing.T) {
	tool := ToolRequest{Tool: "vendor_send", Name: "say_thanks"}
	for name, c := range map[string]struct {
		byKey  bool
		signed json.RawMessage
		due    bool
	}{
		"by a key":                      {true, nil, true},
		"signed in, no profile":         {false, nil, false},
		"signed in, one it can't read":  {false, json.RawMessage(`{"operations":`), false},
		"sends outside":                 {false, signedProfile("say_thanks", "sends", "true"), true},
		"sends inside":                  {false, signedProfile("say_thanks", "sends", "false"), false},
		"sends, and doesn't say where":  {false, signedProfile("say_thanks", "sends", ""), false},
		"drafts":                        {false, signedProfile("say_thanks", "none_until_approved", ""), true},
		"drafts, and says it's inside":  {false, signedProfile("say_thanks", "none_until_approved", "false"), false},
		"writes a row":                  {false, signedProfile("say_thanks", "writes", ""), false},
		"another tool is the one it is": {false, signedProfile("vendor_send", "sends", "true"), false},
	} {
		var l logLines
		s := &Server{Logger: slog.New(slog.NewJSONHandler(&l, nil))}
		if got := s.lineDue(context.Background(), c.byKey, c.signed, tool); got != c.due {
			t.Errorf("%s: %v, want %v", name, got, c.due)
		}
		if said := strings.Contains(l.String(), "can't be read"); said != (name == "signed in, one it can't read") {
			t.Errorf("%s: the log says it can't be read: %v", name, said)
		}
	}
}

// Through planque's own routes: a reply fixed whole is refused when it's asked for, with the way on; and on a
// connection approved before that, its call is refused and nothing reaches the vendor.
func TestAReplyFixedWholeIsRefusedAtSetupAndAtTheCall(t *testing.T) {
	e := newEnv(t)
	v := newRESTVendor(t)
	v.mu.Lock()
	v.desc = textsDesc
	v.mu.Unlock()
	snap, err := openapi.Parse([]byte(textsDesc), openapi.Auth{In: "header", Name: "X-API-Key"})
	if err != nil {
		t.Fatal(err)
	}
	reply := ""
	for _, o := range snap.Operations {
		if o.Summary == "Reply to a ticket" {
			reply = o.Name
		}
	}
	id := map[string]any{"path": "id", "type": "string", "required": true}
	e.enrol()
	logged := refusedLogged(e)
	st, out := e.askAPIGrant(v, []map[string]any{{"tool": reply, "name": "say_thanks", "title": "Say thank you",
		"fixed_arguments": map[string]any{"body": "Thank you."}, "arguments": map[string]any{"id": id}}}, nil)
	if st != 400 || out["code"] != refWordsFixed || !strings.Contains(out["error"].(string), "leave its text open") {
		t.Fatalf("a reply fixed whole: %d %v", st, out)
	}
	// The same when the tools are set once the app is listed.
	_, out = e.askAPIGrant(v, []map[string]any{}, nil)
	later := out["id"].(string)
	if st, out := e.giveKey(later, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	if st, out := e.do("POST", "/v1/accounts/"+tenant+"/grants/"+later+"/tools", map[string]any{"tools": []any{map[string]any{"tool": reply, "name": "say_thanks", "title": "Say thank you",
		"fixed_arguments": map[string]any{"body": "Thank you."}, "arguments": map[string]any{"id": id}}}}, nil, "k_setup"); st != 400 || out["code"] != refWordsFixed {
		t.Fatalf("a reply fixed whole, set later: %d %v", st, out)
	}
	st, out = e.askAPIGrant(v, []map[string]any{{"tool": reply, "name": "say_thanks", "title": "Say thank you",
		"arguments": map[string]any{"id": id, "words": map[string]any{"path": "body", "type": "string"}}}}, nil)
	if st != 201 {
		t.Fatalf("a reply the taf writes: %d %v", st, out)
	}
	grant := out["id"].(string)
	if st, out := e.giveKey(grant, out["digest"].(string), v.key); st != 200 {
		t.Fatalf("key: %d %v", st, out)
	}
	e.kiff.Cards["k_taf"] = map[string]int64{"say_thanks": 0}
	sent := func() (n int) {
		for _, c := range v.seen() {
			if c.Method == "POST" && strings.HasSuffix(c.Path, "/replies") {
				n++
			}
		}
		return n
	}
	ctx := context.Background()
	call := func(args map[string]any) (string, bool) {
		t.Helper()
		res, err := e.kiff.Call(ctx, "k_taf", "say_thanks", args)
		if err != nil {
			t.Fatal(err)
		}
		return resultText(t, res.Result)
	}
	if text, isErr := call(map[string]any{"id": "t1", "words": "Thanks!"}); isErr || sent() != 1 {
		t.Fatalf("the taf's own words: %s (%d sent)", text, sent())
	}
	// As a connection approved before setup refused it: the words are the grant's.
	g, err := e.s.loadGrant(ctx, tenant, grant)
	if err != nil {
		t.Fatal(err)
	}
	delete(g.Tools[0].Arguments, "words")
	g.Tools[0].Fixed = map[string]json.RawMessage{"body": json.RawMessage(`"Thank you."`)}
	if err := e.s.saveGrant(ctx, g); err != nil {
		t.Fatal(err)
	}
	// Told to KIFF as the registration pass tells a grant approved before, so it's the words' own refusal that's met.
	if !e.kiff.TellPins(tenant, "say_thanks", toolPins(g, g.Tools[0])) {
		t.Fatal("say_thanks isn't connected in KIFF")
	}
	if text, isErr := call(map[string]any{"id": "t1"}); !isErr || !strings.Contains(text, "leave its text open") || !strings.Contains(text, "Nothing was sent") || sent() != 1 {
		t.Fatalf("fixed whole, approved before: %s (%d sent)", text, sent())
	}
	if got := logged(); !slices.Equal(got, []string{"connection refused", "connection refused", "call refused"}) {
		t.Fatalf("the refusals logged: %v", got)
	}
}

// On an app signed in to, a call fixed whole is refused only where its signed profile says it goes outside: a calendar
// entry always called "Delivery" goes on.
func TestOnASignedInAppOnlyWhatGoesOutsideIsHeldToTheLine(t *testing.T) {
	const mail = `{"type":"object","properties":{"charge":{"type":"string"},"amount":{"type":"integer"},"body":{"type":"string"}}}`
	for effect, refused := range map[string]bool{"sends": true, "writes": false} {
		e := newEnv(t)
		g := e.connect()
		ctx := context.Background()
		outside := ""
		if refused {
			outside = "true"
		}
		signed := signedProfile("create_refund", effect, outside)
		digest, err := profile.Digest(signed)
		if err != nil {
			t.Fatal(err)
		}
		g.Request.Profile, g.ConnectedProfile = signed, signed
		g.ProfileRevision = &kiff.ProfileRevision{ProfileSHA256: digest}
		for i := range g.Tools {
			if g.Tools[i].Name != "create_refund" {
				continue
			}
			// As a tool that declares no amount, its words the grant's.
			g.Tools[i].AmountArg, g.Tools[i].AmountPath, g.Tools[i].AmountLookup = "", "", nil
			g.Tools[i].Arguments = map[string]Argument{"charge": {Path: "charge", Type: "string"}, "amount": {Path: "amount", Type: "integer"}}
			g.Tools[i].Fixed = map[string]json.RawMessage{"body": json.RawMessage(`"Delivery"`)}
			g.Tools[i].VendorInputSchema = json.RawMessage(mail)
			for j := range g.Catalog {
				if g.Catalog[j].Name == g.Tools[i].Tool {
					g.Catalog[j].InputSchema = json.RawMessage(mail)
				}
			}
		}
		if err := e.s.saveGrant(ctx, g); err != nil {
			t.Fatal(err)
		}
		logged := refusedLogged(e)
		res, err := e.kiff.Call(ctx, "k_taf", "create_refund", map[string]any{"charge": "ch_1", "amount": 100})
		if err != nil {
			t.Fatal(err)
		}
		if text, _ := resultText(t, res.Result); strings.Contains(text, "leave its text open") != refused {
			t.Errorf("%s: %s, want refused %v", effect, text, refused)
		}
		if got := logged(); refused != slices.Equal(got, []string{"call refused"}) || !refused && len(got) > 0 {
			t.Errorf("%s: the refusals logged: %v", effect, got)
		}
	}
}
