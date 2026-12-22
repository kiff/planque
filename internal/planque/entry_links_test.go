package planque

import (
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
	"time"

	"github.com/kiff/planque/internal/connector"
)

var madeUpJWT = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`)) + ".eyJzdWIiOiIxIn0.c2ln"

// Every link here is made up, in the shape its vendor's own page gives.
var madeUpEntryLinks = []string{
	"https://bucket.s3.eu-west-3.amazonaws.com/a.pdf?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=900&X-Amz-Signature=0f3a",
	"https://storage.googleapis.com/b/a.pdf?X-Goog-Expires=600&X-Goog-Signature=9be1",
	"https://acct.blob.core.windows.net/c/a.pdf?sv=2024-11-04&se=2026-12-22T12%3A00Z&sp=r&sig=q0%2Bz",
	"https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt",
	"https://app.example.com/reset?reset_token=9fK2mQ7xZ1pLw8Rt",
	"https://app.example.com/signin#access_token=ya29&expires_in=3600",
	"https://app.example.com/confirm?code=493021",
	"https://app.example.com/oauth?code=4a9f1c7e2b",
	"https://example.zoom.us/j/84512345678?pwd=UzVkQ2pLbTdYd1RzNG5B",
	"https://user:hunter2@files.example.com/a.pdf",
	"https://app.example.com/in/" + madeUpJWT,
	"https://app.example.com/in?t=" + madeUpJWT,
	"HTTPS://APP.EXAMPLE.COM/reset?clave=9fK2mQ7xZ1pLw8Rt",
	"https://app.example.com/reset/9fK2mQ7xZ1pL",
	"https://app.example.com/invite/3f2a9c1e-7b4d-4e8a-9c10-5d6e7f8a9b0c",
	"https://click.news.example.com/ls/click?upn=u001Kx9Zq2Lm7Rt4",
	"https://track.parcel.example.com/1Z999AA10123456784",
	"https://app.example.com/#/in/9fK2mQ7xZ1pL",
	"https://docs.google.com/document/d/1aB2cD3eF4gH5iJ6kL7/edit?resourcekey=0-9fK2mQ7xZ1pLw8Rt",
	"https://docs.google.com.evil.example/document/d/1aB2cD3eF4gH5iJ6kL7",
	"https://app.example.com/reset?token=9fK2mQ7xZ1pL;x=1",
	"https://app.example.com/reset?user=4821;token=9fK2mQ7xZ1pL",
	"https://app.example.com/reset?token=9fK2mQ7xZ1pL%",
	"https://app.example.com/#/in?sig=abc",
	"https://app.example.com/in;sid=9fK2mQ7xZ1pLw8Rt",
	// The pass in every part of a link: the query itself, a parameter's name, a path that can't be read.
	"https://app.example.com/reset?9fK2mQ7xZ1pLw8Rt",
	"https://app.example.com/reset?9fK2mQ7xZ1pLw8Rt&lang=fr",
	"https://app.example.com/reset?9fK2mQ7xZ1pLw8Rt=1",
	"https://app.example.com/reset?" + madeUpJWT,
	"https://app.example.com/reset/9fK2mQ7xZ1pLw8Rt%",
	"https://app.example.com/%zz/9fK2mQ7xZ1pLw8Rt",
	"https://app.example.com/#9fK2mQ7xZ1pLw8Rt",
	// The pass is seen only by reading the link inside: a name and password, and Azure's signature.
	"https://go.example.com/?url=https%3A%2F%2Fana%3Ahunter%40files.example.com%2Fa.pdf",
	"https://go.example.com/?url=https%3A%2F%2Facct.blob.core.windows.net%2Fa.pdf%3Fsig%3Dq0z",
	"https://safelinks.example.com/?url=https%3A%2F%2Fapp.example.com%2Freset%3Ftoken%3D9fK2mQ7xZ1pLw8Rt&data=05",
	"https://a.example.com/?u=https%3A%2F%2Fb.example.com%2F%3Fu%3Dhttps%253A%252F%252Fc.example.com%252F%253Fkod%253D9fK2mQ7xZ1pLw8Rt",
}

// letBy are links whose pass looks like any short word or an order's number: no shape tells them apart, and a name
// alone never decides. They come through, and what a taf may send where is what holds them.
var letBy = []string{
	"https://app.example.com/reset?verification_code=493021",
	"https://app.example.com/verify/493021",
	"https://app.example.com/in?pin=4930",
	"https://app.example.com/in?pass=hunter",
	"https://app.example.com/reset?token=abc",
}

var plainLinks = []string{
	"https://www.example.com/a/page",
	"https://shop.example.com/?promo=SPRING&id=4821",
	"https://shop.example.com/?code=WELCOME",
	"https://sheet.example.com/?key=name&sort=asc",
	"https://conf.example.com/talks?session=keynote",
	"https://graph.example.com/v1.0/me/messages?$skiptoken=X%27445%27",
	"https://api.example.com/items?page_token=CAUQAA",
	"https://en.example.org/wiki/Token_(film)",
	"https://meet.google.com/abc-defg-hij",
	"https://docs.google.com/document/d/1aB2cD3eF4gH5iJ6kL7/edit",
	"https://drive.google.com/file/d/1aB2cD3eF4gH5iJ6kL7/view?usp=sharing",
	"https://github.com/example/repo/commit/3f2a9c1e7b4d4e8a9c105d6e7f8a9b0c1d2e3f4a",
	"https://www.notion.so/Plan-3f2a9c1e7b4d4e8a9c105d6e7f8a9b0c",
	"https://shop.example.com/dp/B08N5WRWNW",
	"https://news.example.com/2026/12/22/the-15-best-laptops-of-2026-reviewed",
	"https://video.example.com/watch?v=dQw4w9WgXcQ",
	"https://shop.example.com/orders/20261222000123456789",
	"https://shop.example.com/iPhone15ProMax",
	"https://share.example.com/?url=https%3A%2F%2Fwww.example.com%2Fa%2Fpage",
	"https://shop.example.com/?country_code=FR&page=2#reviews",
	"https://www.example.com/a/page#:~:text=50%25",
}

func TestALinkThatLetsItsHolderInIsLeftOutOfAnyText(t *testing.T) {
	for _, l := range madeUpEntryLinks {
		for _, around := range []string{"%s", "Hi, open %s. Thanks", "(see %s)", `<a href="%s">Here</a>`, "one %s, two", "[here](%s)", "line\n%s\nline"} {
			in := strings.ReplaceAll(around, "%s", l)
			want := strings.ReplaceAll(around, "%s", linkLeftOut)
			if got, cut := cutEntryLinks(in); !cut || got != want {
				t.Errorf("%q\n got %q\nwant %q", in, got, want)
			}
		}
		// As HTML writes it, and with its marks around it read as a mail client would.
		if got, _ := cutEntryLinks(`<a href="` + strings.ReplaceAll(l, "&", "&amp;") + `">`); got != `<a href="`+linkLeftOut+`">` {
			t.Errorf("in HTML: %q", got)
		}
	}
}

func TestAPlainAddressStaysAsItWasWritten(t *testing.T) {
	for _, l := range append(letBy, plainLinks...) {
		in := "Hi, open " + l + ". Thanks (" + l + ")"
		if got, cut := cutEntryLinks(in); cut || got != in {
			t.Errorf("%q became %q", in, got)
		}
	}
}

// Quoted-printable breaks a line wherever it lands, in the scheme and in a character's code too, and a browser drops a tab
// or a line's end there.
func TestALinkBrokenAnywhereByAMailIsLeftOut(t *testing.T) {
	link := "https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt"
	quoted := strings.ReplaceAll(link, "=", "=3D")
	for _, end := range []string{"\r\n", "\n"} {
		for i := 1; i < len(quoted); i++ {
			// Never inside "=3D": an encoder keeps a code whole.
			if quoted[i-1] == '=' || quoted[max(i-2, 0)] == '=' {
				continue
			}
			in := `Caf=C3=A9 <a href=3D"` + quoted[:i] + "=" + end + quoted[i:] + `">a =3D b</a>`
			if got, cut := cutLinks(in); !cut || got != `Caf=C3=A9 <a href=3D"`+linkLeftOut+`">a =3D b</a>` {
				t.Fatalf("broken after %q: %q", quoted[:i], got)
			}
		}
	}
	for _, in := range []string{
		"<a href=3D\"&#1=\r\n04;ttps://app.example.com/reset?token=3D9fK2mQ7xZ1pLw8Rt\">",
		"<a href=\"https&NewLine;://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt\">",
		"<a href=\"https:&Tab;//app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt\">",
		"<a href=\"ht\ntps://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt\">",
	} {
		if got, cut := cutLinks(in); !cut || !strings.HasSuffix(got, `"`+linkLeftOut+`">`) {
			t.Errorf("%q became %q", in, got)
		}
	}
	for _, in := range []string{
		`Caf=C3=A9 <a href=3D"https://www.exam=` + "\r\n" + `ple.com/a/page?id=3D4821">a =3D b</a>`,
		"x=12&y=AB https://www.example.com/?x=12&y=AB\nh\nThanks",
	} {
		if got, cut := cutLinks(in); cut || got != in {
			t.Errorf("%q became %q", in, got)
		}
	}
}

// The rule asks nothing of the app: one nobody has looked at is read the same way, in a field nobody listed.
func TestTheRuleHoldsForAnAppNobodyLookedAt(t *testing.T) {
	in := `{"id":1234567890123456789,"n":0.10,"some_field":"` + madeUpEntryLinks[0] + `","list":["` + madeUpEntryLinks[3] + `",{"deep":"see ` + madeUpEntryLinks[8] + `"}],` +
		`"body":"{\"id\":9007199254740993,\"u\":\"` + madeUpEntryLinks[4] + `\"}","note":"a & b <c>","page":"https://www.example.com/a"}`
	out, ok := withoutLinks("an_app_nobody_knows", "AN_APP_GET_THING", json.RawMessage(in))
	if !ok {
		t.Fatal("withheld")
	}
	got := string(out)
	for _, l := range []string{"X-Amz", "reset", "pwd="} {
		if strings.Contains(got, l) {
			t.Errorf("%s is still in %s", l, got)
		}
	}
	// Every number as it was written, at any depth, and every other word.
	for _, keeps := range []string{`"id":1234567890123456789`, `"n":0.10`, `\"id\":9007199254740993`, `"note":"a & b <c>"`, `"page":"https://www.example.com/a"`} {
		if !strings.Contains(got, keeps) {
			t.Errorf("%s isn't in %s", keeps, got)
		}
	}
	if n := strings.Count(got, linkLeftOut); n != 4 {
		t.Errorf("the taf is told of %d links, want 4: %s", n, got)
	}
}

func TestAnAnswerWithNoSuchLinkIsPassedOnByteForByte(t *testing.T) {
	for _, in := range []string{`{ "b": 1.0, "a": "https://www.example.com/?id=1" , "c":"{ \"x\" : 1 }"}`, `"plain"`, `[]`, `null`, ``} {
		if out, ok := withoutLinks("notion", "NOTION_FETCH_DATA", json.RawMessage(in)); !ok || string(out) != in {
			t.Errorf("%s became %s (%v)", in, out, ok)
		}
	}
}

func TestAnAnswerThatCantBeReadIsPassedOnForNoApp(t *testing.T) {
	for _, in := range []string{`{"a":1}] "` + madeUpEntryLinks[3] + `"`, `{"a":1}} `, `{"a":1}]`, `{"a":"` + madeUpEntryLinks[0], `{"a":1} {"b":"` + madeUpEntryLinks[0] + `"}`, `<html>`} {
		if out, ok := withoutLinks("an_app_nobody_knows", "AN_APP_GET_THING", json.RawMessage(in)); ok {
			t.Errorf("%s was passed on as %s", in, out)
		}
	}
}

// A tool the person approved for its link still gives it.
func TestAToolWhoseJobIsTheLinkHandsItOver(t *testing.T) {
	app, tool := "airtable", "AIRTABLE_GET_ATTACHMENT_INFO"
	if !connector.KIFFHandsOut(app, tool) {
		for _, c := range [][2]string{{"one_drive", "ONE_DRIVE_DOWNLOAD_FILE"}, {"dropbox", "DROPBOX_GET_TEMPORARY_LINK"}, {"googledrive", "GOOGLEDRIVE_DOWNLOAD_FILE"}} {
			if connector.KIFFHandsOut(c[0], c[1]) {
				app, tool = c[0], c[1]
			}
		}
	}
	if !connector.KIFFHandsOut(app, tool) {
		t.Fatal("no tool here hands out a link: pick one from the list")
	}
	in := `{"u":"` + madeUpEntryLinks[0] + `"}`
	if out, ok := withoutLinks(app, tool, json.RawMessage(in)); !ok || string(out) != in {
		t.Errorf("%s: %s", tool, out)
	}
}

// What the rule lets by, measured: a pass is usually sixteen bytes or more, written as base64, hex or base32.
func TestAPassDrawnAtRandomIsSeen(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for name, write := range map[string]func([]byte) string{"base64": base64.RawURLEncoding.EncodeToString, "hex": hex.EncodeToString, "base32": base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString} {
		for _, bytes := range []int{16, 24, 32} {
			const tries = 5000
			by := 0
			for range tries {
				b := make([]byte, bytes)
				r.Read(b)
				if _, cut := cutEntryLinks("https://app.example.com/in/" + write(b)); !cut {
					by++
				}
			}
			t.Logf("%s of %d bytes: %d of %d", name, bytes, by, tries)
			// base32 has fewer digits to be seen by.
			most := 100
			if name == "base32" {
				most = 20
			}
			if by*most > tries {
				t.Errorf("%s of %d bytes: %d of %d read as a plain address, more than one in %d", name, bytes, by, tries, most)
			}
		}
	}
}

func TestTheSameAnswerTwiceReadsTheSame(t *testing.T) {
	in := json.RawMessage(`{"b":"` + madeUpEntryLinks[0] + `","a":[1,{"z":"x","y":"` + madeUpEntryLinks[3] + `"}]}`)
	first, _ := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", in)
	again, _ := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", in)
	twice, _ := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", first)
	if string(first) != string(again) || string(first) != string(twice) {
		t.Errorf("%s\n%s\n%s", first, again, twice)
	}
}

// A mail breaks a long link at the line's end, or as quoted-printable does, with "=": the whole of it goes.
func TestALinkSplitAcrossLinesIsLeftOutWhole(t *testing.T) {
	for in, want := range map[string]string{
		"Open https://app.example.com/reset?\ntoken=9fK2mQ7xZ1pLw8Rt\nThanks":                  "Open " + linkLeftOut + "\nThanks",
		"Open https://app.example.com/reset?token=9fK2mQ7xZ1pL\n7xZ1pLw8\nThanks":              "Open " + linkLeftOut + "\nThanks",
		"Open https://app.example.com/reset?token=9fK2mQ=\r\n7xZ1pLw8. Thanks":                 "Open " + linkLeftOut + ". Thanks",
		"Open https://app.example.com/reset?user=4821&to=\nken=9fK2mQ7xZ1pLw8Rt Thanks":        "Open " + linkLeftOut + " Thanks",
		"Open https://app.example.com/in/\n9fK2mQ7xZ1pL\nThanks":                               "Open " + linkLeftOut + "\nThanks",
		"https://b.s3.amazonaws.com/a.pdf?X-Amz-Date=1\n&X-Amz-Expires=9\n&X-Amz-Signature=0f": linkLeftOut,
		"See https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt\nThanks, Ana":                "See " + linkLeftOut + "\nThanks, Ana",
	} {
		if got, cut := cutEntryLinks(in); !cut || got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
	for _, in := range []string{
		"See https://www.example.com/a/page\nThanks, Ana",
		"Did you see https://www.example.com/a/page?\nThanks, Ana",
		"See https://www.example.com/a/page\n2 items, 30 EUR, order 4821",
		"https://www.example.com/a\nhttps://www.example.com/b\n",
		"See https://www.example.com/a/page\nroom12b is yours",
		"See https://shop.example.com/B08N5W\nThanks, Ana",
	} {
		if got, cut := cutEntryLinks(in); cut || got != in {
			t.Errorf("%q became %q", in, got)
		}
	}
}

func TestALinkIsReadHoweverItsWritten(t *testing.T) {
	for in, want := range map[string]string{
		`<a href="https://app.example.com/reset?token&#61;9fK2mQ7xZ1pLw8Rt&#38;x=1">`:                               `<a href="` + linkLeftOut + `">`,
		`<a href="https:&#x2F;&#x2F;app.example.com&#x2F;reset&#x2F;9fK2mQ7xZ1pLw8Rt">`:                             `<a href="` + linkLeftOut + `">`,
		`<a href="https&#58;//app.example.com/reset/9fK2mQ7xZ1pLw8Rt">`:                                             `<a href="` + linkLeftOut + `">`,
		`<a href="https&colon;&sol;&sol;app.example.com&sol;9fK2mQ7xZ1pLw8Rt">`:                                     `<a href="` + linkLeftOut + `">`,
		`<b>A &amp; B&nbsp;</b> <a href="https&#58&#47&#47app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt">x&lt;y</a>`: `<b>A &amp; B&nbsp;</b> <a href="` + linkLeftOut + `">x&lt;y</a>`,
		`&#104;ttps://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt &amp; more`:                                      linkLeftOut + ` &amp; more`,
		`&#x68;&#x74;&#x74;&#x70;&#x73;&#x3a;//app.example.com/9fK2mQ7xZ1pLw8Rt&quot; &gt; b`:                       linkLeftOut + `&quot; &gt; b`,
		`https://app.example.com/?a=1&lt=9fK2mQ7xZ1pLw8Rt &amp; b`:                                                  linkLeftOut + ` &amp; b`,
		`https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt&#10;Thanks &eacute;`:                                  linkLeftOut + `&#10;Thanks &eacute;`,
		`&amp; https&#58//www.example.com/a?x=1&amp;y=2 &copy 2026`:                                                 "",
		`<a href="https:&#x2F;&#x2F;www.example.com&#x2F;a">`:                                                       "",
		`in {\"u\":\"https:\\/\\/app.example.com\\/9fK2mQ7xZ1pLw8Rt`:                                                `in {\"u\":\"` + linkLeftOut,
		`<a href="https://www.example.com/?a=1&amp;b=2">`:                                                           "",
		`go: https:\/\/app.example.com\/reset?token=9fK2mQ7xZ1pLw8Rt now`:                                           "go: " + linkLeftOut + " now",
		`Resethttps://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt now`:                                             "Reset" + linkLeftOut + " now",
	} {
		got, cut := cutEntryLinks(in)
		if want == "" {
			want = in
		}
		if got != want || cut != (want != in) {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
}

// A mail's own body often comes in base64, beside its text.
func TestAMailsEncodedBodyIsReadToo(t *testing.T) {
	mail := "Hello Ana,\r\nopen <a href=\"" + madeUpEntryLinks[3] + "\">this</a> – merci\r\n"
	for name, enc := range map[string]*base64.Encoding{"url": base64.URLEncoding, "raw url": base64.RawURLEncoding, "std": base64.StdEncoding, "raw std": base64.RawStdEncoding} {
		in, _ := json.Marshal(map[string]any{"payload": map[string]any{"parts": []any{map[string]any{"body": map[string]any{"data": enc.EncodeToString([]byte(mail))}}}}})
		out, ok := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", in)
		var v struct {
			Payload struct {
				Parts []struct{ Body struct{ Data string } }
			}
		}
		if err := json.Unmarshal(out, &v); !ok || err != nil {
			t.Fatal(name, ok, err)
		}
		got, err := base64.RawURLEncoding.DecodeString(strings.NewReplacer("+", "-", "/", "_", "=", "").Replace(v.Payload.Parts[0].Body.Data))
		if want := strings.ReplaceAll(mail, madeUpEntryLinks[3], linkLeftOut); err != nil || string(got) != want {
			t.Errorf("%s: %q, want %q (%v)", name, got, want, err)
		}
	}
	// The link in a long line's first part: the whole line is read, and the whole of it written back.
	long := "Open " + madeUpEntryLinks[3] + " " + strings.Repeat("and then read on, ", 20)
	line, _ := cutLinks("Body:\r\n" + base64.StdEncoding.EncodeToString([]byte(long)) + "\r\nEnd")
	if want := "Body:\r\n" + base64.StdEncoding.EncodeToString([]byte(strings.ReplaceAll(long, madeUpEntryLinks[3], linkLeftOut))) + "\r\nEnd"; line != want {
		t.Errorf("got %q\nwant %q", line, want)
	}
	// One odd character doesn't make a letter a picture.
	if got, cut := cutEncoded(base64.StdEncoding.EncodeToString([]byte("Hello\a Ana, a long enough letter to be read as one: " + madeUpEntryLinks[3]))); !cut || got == "" {
		t.Error("a letter with one odd character wasn't read")
	}
	// Encoded again inside itself, more often than any mail: it goes whole, never unread.
	deep := strings.Repeat("a long letter to be read as text, ", 3)
	for range layersRead + 1 {
		deep = base64.StdEncoding.EncodeToString([]byte(deep))
	}
	if got, cut := cutEncoded(deep); !cut || strings.Contains(got, deep[:20]) {
		t.Errorf("a text %d layers deep was passed on unread", layersRead+1)
	}
	// A picture, a hash and a plain letter stay as they came.
	for _, in := range []string{base64.StdEncoding.EncodeToString([]byte("\x89PNG\x00 " + madeUpEntryLinks[3])), strings.Repeat("9f", 32), base64.StdEncoding.EncodeToString([]byte("Hello, see https://www.example.com/a"))} {
		if got, cut := cutEncoded(in); cut || got != in {
			t.Errorf("%q became %q", in, got)
		}
	}
}

func TestAFieldNamedByALinkIsReadToo(t *testing.T) {
	in := `{"clicks":{"` + madeUpEntryLinks[3] + `":3,"` + madeUpEntryLinks[4] + `":5,"https://www.example.com/a":7}}`
	out, ok := withoutLinks("mailer", "MAILER_CLICKS", json.RawMessage(in))
	if want := `{"clicks":{"` + linkLeftOut + `":3,"` + linkLeftOut + ` 2":5,"https://www.example.com/a":7}}`; !ok {
		t.Fatal("withheld")
	} else if got := string(out); got != want && got != strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(want, ":3", ":x"), ":5", ":3"), ":x", ":5") {
		t.Errorf("%s", got)
	}
}

// Anybody can send the person a mail: none may hold the server for more than its length deserves.
func TestAMailMadeToBeSlowIsReadInTimeWithItsLength(t *testing.T) {
	for name, piece := range map[string][2]string{
		"closing brackets": {"https://a.example/", ")"}, "square brackets": {"https://a.example/", "]"}, "full stops": {"https://a.example/", "."},
		"links": {"", "https://a.example/?token=abc "}, "schemes": {"", "https://"}, "nested": {"https://a.example/?u=", "https%3A%2F%2Fa.example%2F%3Fu%3D"},
		"lines": {"https://a.example/", "\na=1"}, "broken lines": {"", "https://a.example/a\n"}, "entities": {"https://a.example/?", "&amp;"},
		"percent": {"https://a.example/?a=", "%25"}, "random": {"https://a.example/", "9f"}, "base64": {"", "aHR0cHM6Ly9h"}, "lines of base64": {"", "aHR0cHM6Ly9hLmV4YW1wbGUvP3Rva2VuPTlmSzJtUTd4WjFwTHc4UnQg\n"}, "codes": {"", "&#104;ttps&#58//a.example/?a=1 "}, "ampersands": {"", "&"}, "quoted": {"", "=3D=\n"}, "broken schemes": {"", "h\nt"}, "a code of digits": {"&#", "1"}, "escaped": {"https://a.example/", `\\/`},
	} {
		in, _ := json.Marshal(map[string]string{"body": piece[0] + strings.Repeat(piece[1], (1<<20)/len(piece[1]))})
		start := time.Now()
		withoutLinks("gmail", "GMAIL_FETCH_EMAILS", in)
		// About a second at worst for a megabyte on a small laptop; the square of it would be minutes.
		if took := time.Since(start); took > 8*time.Second {
			t.Errorf("%s: a megabyte took %v", name, took)
		} else {
			t.Logf("%s: %v", name, took)
		}
	}
}

// A new mail that starts a taf carries the mail: the same links are left out of it, and its key is still the vendor's.
func TestAnAppsEventLosesTheSameLinks(t *testing.T) {
	g := &Grant{ID: "grt_1", Tenant: "tnt_1"}
	var e connector.Event
	e.Metadata.Slug = "GMAIL_NEW_GMAIL_MESSAGE"
	e.Data = json.RawMessage(`{"id":1234567890123456789,"text":"open ` + madeUpEntryLinks[3] + ` or https://www.example.com/a"}`)
	var route triggerRecord
	route.AppEvent, route.Definition.Slug, route.Definition.Toolkit = true, e.Metadata.Slug, "gmail"
	ev, ok := appEvent(g, route, e)
	if want := `{"id":1234567890123456789,"text":"open ` + linkLeftOut + ` or https://www.example.com/a"}`; !ok || string(ev.Payload) != want {
		t.Errorf("%v %s\nwant %s", ok, ev.Payload, want)
	}
}

func TestAChannelsMessageLosesTheSameLinks(t *testing.T) {
	g := &Grant{ID: "grt_1", Tenant: "tnt_1"}
	var route triggerRecord
	route.Definition.Slug, route.Definition.Toolkit, route.Channels = "SLACKBOT_CHANNEL_MESSAGE_RECEIVED", "slackbot", []string{"C0123456789"}
	var e connector.Event
	e.Data, _ = json.Marshal(map[string]string{"channel": "C0123456789", "user": "U0123456789", "ts": "1766404800.000100", "text": "open <" + madeUpEntryLinks[3] + "|here>"})
	m, ok := slackDoorMessage(g, route, e)
	if !ok || strings.Contains(m.Text, "token=") || !strings.HasPrefix(m.Text, "open <"+linkLeftOut) {
		t.Errorf("%v %q", ok, m.Text)
	}
}

// A mail as it was sent, whole and in base64, holds its parts in base64 again.
func TestAMailAsItWasSentIsReadInEveryPart(t *testing.T) {
	part := func(body string) string {
		var lines []string
		for enc := base64.StdEncoding.EncodeToString([]byte(body)); enc != ""; {
			n := min(76, len(enc))
			lines, enc = append(lines, enc[:n]), enc[n:]
		}
		return strings.Join(lines, "\r\n")
	}
	mail := func(link string) string {
		return "From: a@example.com\r\nContent-Type: multipart/alternative; boundary=\"b1\"\r\n\r\n--b1\r\nContent-Type: text/plain\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
			part("Hello Ana,\r\n\r\nyou asked for a new password. Open "+link+" within the hour, and tell us if it wasn't you.\r\n") +
			"\r\n--b1\r\nContent-Type: text/html\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n<a href=3D\"" + link + "\">here</a>\r\n--b1--\r\n"
	}
	for name, wrap := range map[string]func(string) string{"raw": func(s string) string { return base64.URLEncoding.EncodeToString([]byte(s)) }, "as text": func(s string) string { return s }} {
		in, _ := json.Marshal(map[string]string{"raw": wrap(mail(madeUpEntryLinks[3]))})
		want, _ := json.Marshal(map[string]string{"raw": wrap(mail(linkLeftOut))})
		out, ok := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", in)
		var a, b map[string]string
		if !ok || json.Unmarshal(out, &a) != nil || json.Unmarshal(want, &b) != nil || a["raw"] != b["raw"] {
			t.Errorf("%s:\n got %s\nwant %s", name, a["raw"], b["raw"])
		}
		plain, _ := json.Marshal(map[string]string{"raw": wrap(mail("https://www.example.com/a/page"))})
		if out, ok := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", plain); !ok || string(out) != string(plain) {
			t.Errorf("%s: a mail with nothing to take out changed", name)
		}
	}
}
