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
	out, ok := withoutLinks("an_app_nobody_knows", "AN_APP_GET_THING", asked{look: true}, json.RawMessage(in))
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
		if out, ok := withoutLinks("notion", "NOTION_FETCH_DATA", asked{look: true}, json.RawMessage(in)); !ok || string(out) != in {
			t.Errorf("%s became %s (%v)", in, out, ok)
		}
	}
}

func TestAnAnswerThatCantBeReadIsPassedOnForNoApp(t *testing.T) {
	for _, in := range []string{`{"a":1}] "` + madeUpEntryLinks[3] + `"`, `{"a":1}} `, `{"a":1}]`, `{"a":"` + madeUpEntryLinks[0], `{"a":1} {"b":"` + madeUpEntryLinks[0] + `"}`, `<html>`} {
		if out, ok := withoutLinks("an_app_nobody_knows", "AN_APP_GET_THING", asked{look: true}, json.RawMessage(in)); ok {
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
	if out, ok := withoutLinks(app, tool, asked{look: true}, json.RawMessage(in)); !ok || string(out) != in {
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
			// base32 is seen by its alphabet, however few its digits: none gets by.
			if by*100 > tries || name == "base32" && by > 0 {
				t.Errorf("%s of %d bytes: %d of %d read as a plain address", name, bytes, by, tries)
			}
		}
	}
}

// A private file's link on GitHub: 29 capitals and digits after "?token=", and nothing else says it's a pass. One drawn with
// a digit or none was read as a plain address, about one in forty. A title in capitals, a number and an id the answer
// gives stay.
func TestAPassInCapitalsIsSeenHoweverFewItsDigits(t *testing.T) {
	const file = "https://raw.githubusercontent.com/o/r/main/a.md"
	for _, token := range []string{"APPWJCIMIZF6XVNWQUCLRDCGMOMFO", "GHSAT0AAAAAACAMBAKLIBQOHESEEVIFBPGBMR", "HQQFXLTSLXXECEKXMVFKMSTRYUTMH"} {
		in := `{"name":"a.md","download_url":"` + file + `?token=` + token + `"}`
		if out, ok := withoutLinks("an_app_nobody_knows", "AN_APP_GET_FILE", asked{look: true}, json.RawMessage(in)); !ok || strings.Contains(string(out), token) {
			t.Errorf("%s stays: %s", token, out)
		}
	}
	for _, in := range []string{
		`{"u":"` + file + `"}`,
		`{"u":"https://shop.example.com/WINTER-SALE-2026-EVERYTHING-MUST-GO"}`,
		`{"u":"https://shop.example.com/p?ref=10000000000000000000000042"}`,
		`{"u":"https://ja.example.org/wiki/週次の請求書まとめ2026年度"}`,
		`{"u":"https://ja.example.org/wiki/%E9%80%B1%E6%AC%A1%E3%81%AE%E8%AB%8B%E6%B1%82%E6%9B%B8%E3%81%BE%E3%81%A8%E3%82%81"}`,
		`{"u":"https://shop.example.com/p?q=DONAUDAMPFSCHIFFFAHRT","id":"DONAUDAMPFSCHIFFFAHRT"}`,
	} {
		if out, ok := withoutLinks("an_app_nobody_knows", "AN_APP_GET_FILE", asked{look: true}, json.RawMessage(in)); !ok || string(out) != in {
			t.Errorf("%s became %s", in, out)
		}
	}
}

func TestTheSameAnswerTwiceReadsTheSame(t *testing.T) {
	in := json.RawMessage(`{"b":"` + madeUpEntryLinks[0] + `","a":[1,{"z":"x","y":"` + madeUpEntryLinks[3] + `"}]}`)
	first, _ := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", asked{look: true}, in)
	again, _ := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", asked{look: true}, in)
	twice, _ := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", asked{look: true}, first)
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
		out, ok := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", asked{look: true}, in)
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
	out, ok := withoutLinks("mailer", "MAILER_CLICKS", asked{look: true}, json.RawMessage(in))
	if want := `{"clicks":{"https://www.example.com/a":7,"` + linkLeftOut + `":3,"` + linkLeftOut + ` 2":5}}`; !ok {
		t.Fatal("withheld")
	} else if got := string(out); got != want && got != strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(want, ":3", ":x"), ":5", ":3"), ":x", ":5") {
		t.Errorf("%s", got)
	}
}

// Anybody can send the person a mail: none may hold the server for more than its length deserves.
func TestAMailMadeToBeSlowIsReadInTimeWithItsLength(t *testing.T) {
	pieces := map[string][2]string{
		"closing brackets": {"https://a.example/", ")"}, "square brackets": {"https://a.example/", "]"}, "full stops": {"https://a.example/", "."},
		"links": {"", "https://a.example/?token=abc "}, "schemes": {"", "https://"}, "nested": {"https://a.example/?u=", "https%3A%2F%2Fa.example%2F%3Fu%3D"},
		"lines": {"https://a.example/", "\na=1"}, "broken lines": {"", "https://a.example/a\n"}, "lines that look like more": {"", "https://a.example/?\n" + strings.Repeat(strings.Repeat("a%25", 18)+"\n", 66)}, "entities": {"https://a.example/?", "&amp;"},
		"percent": {"https://a.example/?a=", "%25"}, "random": {"https://a.example/", "9f"}, "base64": {"", "aHR0cHM6Ly9h"}, "lines of base64": {"", "aHR0cHM6Ly9hLmV4YW1wbGUvP3Rva2VuPTlmSzJtUTd4WjFwTHc4UnQg\n"}, "codes": {"", "&#104;ttps&#58//a.example/?a=1 "}, "ampersands": {"", "&"}, "quoted": {"", "=3D=\n"}, "broken schemes": {"", "h\nt"}, "a code of digits": {"&#", "1"}, "escaped": {"https://a.example/", `\\/`},
	}
	// Judged against itself and against plain links, never against a clock. A busy machine makes a reading long and
	// never short, so each is the shortest of its tries, and one that looks slow is read again before it's called so.
	quarter, whole := map[string]time.Duration{}, map[string]time.Duration{}
	read := func(name string) {
		for size, best := range map[int]map[string]time.Duration{1 << 16: quarter, 1 << 18: whole} {
			piece := pieces[name]
			// In words: a field that's one link alone is judged whole, and never read piece by piece.
			in, _ := json.Marshal(map[string]string{"body": "see " + piece[0] + strings.Repeat(piece[1], size/len(piece[1]))})
			start := time.Now()
			withoutLinks("gmail", "GMAIL_FETCH_EMAILS", asked{look: true}, in)
			if took := time.Since(start); best[name] == 0 || took < best[name] {
				best[name] = took
			}
		}
	}
	for name := range pieces {
		read(name)
		// In line with its length is four times, and with its square sixteen.
		slow := func() bool { return whole[name] > 8*quarter[name] || whole[name] > 5*whole["links"] }
		for try := 0; try < 8 && slow(); try++ {
			read("links")
			read(name)
		}
		if slow() {
			t.Errorf("%s: %v, after %v for a quarter of it, where as many plain links take %v", name, whole[name], quarter[name], whole["links"])
		}
		t.Logf("%s: %v, after %v for a quarter of it", name, whole[name], quarter[name])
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
		out, ok := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", asked{look: true}, in)
		var a, b map[string]string
		if !ok || json.Unmarshal(out, &a) != nil || json.Unmarshal(want, &b) != nil || a["raw"] != b["raw"] {
			t.Errorf("%s:\n got %s\nwant %s", name, a["raw"], b["raw"])
		}
		plain, _ := json.Marshal(map[string]string{"raw": wrap(mail("https://www.example.com/a/page"))})
		if out, ok := withoutLinks("gmail", "GMAIL_FETCH_EMAILS", asked{look: true}, plain); !ok || string(out) != string(plain) {
			t.Errorf("%s: a mail with nothing to take out changed", name)
		}
	}
}

// Twenty things people ask a taf for, each with the answer its app gives, made up in the vendor's own shape: what they
// asked for is whole in it.
func TestWhatAPersonAskedForIsWholeInTheAnswer(t *testing.T) {
	const look, change = true, false
	for _, c := range []struct {
		ask, app, tool string
		look           bool
		answer         string
		args           string
	}{
		{"make me a payment link", "stripe", "STRIPE_CREATE_PAYMENT_LINK", change, `{"id":"plink_1A2b3C4d5E6f","url":"https://buy.stripe.com/test_9AQ4hN2vG8bT3kI7ss"}`, ""},
		{"open a checkout for this order", "stripe", "STRIPE_CREATE_CHECKOUT_SESSION", change, `{"id":"cs_test_x","url":"https://checkout.stripe.com/c/pay/cs_test_a1B2c3D4e5F6g7H8i9J0#fidkdWxOYHwnPyd1blpxYHZxWjA0"}`, ""},
		{"send the invoice when the job is done", "stripe", "STRIPE_FINALIZE_INVOICE", change, `{"id":"in_1","hosted_invoice_url":"https://invoice.stripe.com/i/acct_1A2b3C/test_YWNjdF8xQTJiM0M?s=ap"}`, ""},
		{"set up a call", "zoom", "ZOOM_CREATE_A_MEETING", change, `{"id":84512345678,"join_url":"https://us02web.zoom.us/j/84512345678?pwd=UzVkQ2pLbTdYd1RzNG5B"}`, ""},
		{"put it in the calendar", "googlecalendar", "GOOGLECALENDAR_CREATE_EVENT", change, `{"id":"7a9f4k3j8l2m6p1qr5t0","htmlLink":"https://www.google.com/calendar/event?eid=N2E5ZjRrM2o4bDJtNnAxcXI1dDAgYW5hQGV4YW1wbGUuY29t"}`, ""},
		{"what's on this week", "googlecalendar", "GOOGLECALENDAR_EVENTS_LIST", look, `{"items":[{"id":"7a9f4k3j8l2m6p1qr5t0","summary":"Dentist","htmlLink":"https://www.google.com/calendar/event?eid=N2E5ZjRrM2o4bDJtNnAxcXI1dDAgYW5hQGV4YW1wbGUuY29t"}]}`, ""},
		{"a booking link for Ana", "calendly", "CALENDLY_CREATE_SINGLE_USE_SCHEDULING_LINK", change, `{"booking_url":"https://calendly.com/d/ckx9-2fm-7hq/30min"}`, ""},
		{"share this file with the team", "dropbox", "DROPBOX_CREATE_SHARED_LINK", change, `{"url":"https://www.dropbox.com/scl/fi/9fk2mq7xz1plw8rt/a.pdf?rlkey=k2j3h4g5f6d7s8a9"}`, ""},
		{"write it up in a doc", "googledocs", "GOOGLEDOCS_CREATE_DOCUMENT", change, `{"document_id":"1aB2cD3eF4gH5iJ6kL7mN8","display_url":"https://docs.google.com/document/d/1aB2cD3eF4gH5iJ6kL7mN8/edit"}`, ""},
		{"where's my sheet of orders", "googlesheets", "GOOGLESHEETS_SEARCH", look, `{"files":[{"id":"1aB2cD3eF4gH5iJ6kL7mN8","webViewLink":"https://docs.google.com/spreadsheets/d/1aB2cD3eF4gH5iJ6kL7mN8/edit?usp=drivesdk"}]}`, ""},
		{"the link to the plan in Notion", "notion", "NOTION_FETCH_DATA", look, `{"id":"3f2a9c1e-7b4d-4e8a-9c10-5d6e7f8a9b0c","url":"https://www.notion.so/Plan-3f2a9c1e7b4d4e8a9c105d6e7f8a9b0c","public_url":"https://acme.notion.site/Plan-3f2a9c1e7b4d4e8a9c105d6e7f8a9b0c"}`, ""},
		{"which records are late", "airtable", "AIRTABLE_LIST_RECORDS", look, `{"records":[{"id":"recUv9Wx0Yz1Ab2Cd","url":"https://airtable.com/appAb1Cd2Ef3Gh4Ij/tblKl5Mn6Op7Qr8St/recUv9Wx0Yz1Ab2Cd"}]}`, `{"baseId":"appAb1Cd2Ef3Gh4Ij","tableIdOrName":"tblKl5Mn6Op7Qr8St"}`},
		{"open the design", "figma", "FIGMA_GET_FILE", look, `{"key":"aB3dE5fG7hI9jK1lM3nO5p","link":"https://www.figma.com/design/aB3dE5fG7hI9jK1lM3nO5p/Site"}`, ""},
		{"find Ana's mail", "outlook", "OUTLOOK_LIST_MESSAGES", look, `{"value":[{"id":"AAMkAGI2TG93AAA=","webLink":"https://outlook.office365.com/owa/?ItemID=AAMkAGI2TG93AAA%3D&exvsurl=1&viewmodel=ReadMessageItem"}]}`, ""},
		{"open an issue for this", "linear", "LINEAR_CREATE_LINEAR_ISSUE", change, `{"id":"9b1d2c3e-4f5a-4b6c-8d7e-0f1a2b3c4d5e","url":"https://linear.app/acme/issue/ENG-123/fix-the-login"}`, ""},
		{"what changed in the last commit", "github", "GITHUB_GET_A_COMMIT", look, `{"sha":"3f2a9c1e7b4d4e8a9c105d6e7f8a9b0c1d2e3f4a","html_url":"https://github.com/example/repo/commit/3f2a9c1e7b4d4e8a9c105d6e7f8a9b0c1d2e3f4a"}`, ""},
		{"tell the channel", "slack", "SLACK_SEND_MESSAGE", change, `{"ok":true,"ts":"1766404800.000100","permalink":"https://acme.slack.com/archives/C0123ABCD45/p1766404800000100"}`, ""},
		{"add this lead", "hubspot", "HUBSPOT_CREATE_CONTACT", change, `{"id":"98765432101","url":"https://app.hubspot.com/contacts/1234567/record/0-1/98765432101"}`, ""},
		{"where's my order", "shopify", "SHOPIFY_GET_ORDER", look, `{"id":5432109876543,"name":"#1042","total_price":"30.00","note":"leave it with Sam, see https://www.example.com/hours?day=2"}`, ""},
		{"what does this ticket say", "zendesk", "ZENDESK_GET_TICKET", look, `{"id":4821,"url":"https://acme.zendesk.com/api/v2/tickets/4821.json","description":"The parcel 1Z999AA10123456784 never came"}`, ""},
	} {
		// As a managed app answers it, and as a vendor's own server does, in a text.
		if out, ok := withoutLinks(c.app, c.tool, asked{look: c.look, args: json.RawMessage(c.args)}, json.RawMessage(c.answer)); !ok || string(out) != c.answer {
			t.Errorf("%q lost some of it: %s", c.ask, out)
		}
		res := toolResult(c.answer, false)
		if out := mustJSONString(withoutLinksIn(c.app, c.app, c.tool, asked{look: c.look, args: json.RawMessage(c.args)}, res)); out != mustJSONString(res) {
			t.Errorf("%q lost some of it from the vendor's own server: %s", c.ask, out)
		}
	}
}

// What must never come through, on any way in, by where the link sits.
func TestWhatIsLeftOutByWhereTheLinkSits(t *testing.T) {
	const reset = "https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt"
	const signed = "https://b.s3.amazonaws.com/a.pdf?X-Amz-Signature=0f3a"
	for _, c := range []struct {
		what   string
		look   bool
		answer string
		cut    bool
	}{
		{"words, in a look", true, `{"id":"m1","text":"open ` + reset + `"}`, true},
		{"words, in what a change answers", false, `{"id":"m1","thread":[{"text":"open ` + reset + `"}]}`, true},
		{"alone, in a look, and given nowhere", true, `{"id":"m1","link":"` + reset + `"}`, true},
		{"alone, what a change made", false, `{"id":"m1","link":"` + reset + `"}`, false},
		{"a signature, alone, in a look", true, `{"id":"m1","link":"` + signed + `"}`, true},
		{"a signature, alone, what a change made", false, `{"id":"m1","link":"` + signed + `"}`, true},
		{"the thing's id and a secret beside it", true, `{"id":"3f2a9c1e7b4d4e8a","link":"https://app.example.com/3f2a9c1e7b4d4e8a?k=9fK2mQ7xZ1pLw8Rt"}`, true},
		// The taf holds these already, in the field beside: leaving out the link alone would hide nothing. Which tools
		// answer with a key at all is KIFF's to hold, by its rows.
		{"a file open to anybody with its link, whose id is the key", true, `{"id":"9fK2mQ7xZ1pLw8Rt","link":"https://share.example.com/f/9fK2mQ7xZ1pLw8Rt"}`, false},
		{"the key in one field and the link in another", true, `{"token":"9fK2mQ7xZ1pLw8Rt","link":"` + reset + `"}`, false},
		{"the thing's id in words is still words", true, `{"id":"9fK2mQ7xZ1pLw8Rt","text":"open ` + reset + `"}`, true},
	} {
		for way, out := range map[string]string{
			"managed": func() string {
				b, _ := withoutLinks("an_app", "AN_APP_TOOL", asked{look: c.look}, json.RawMessage(c.answer))
				return string(b)
			}(),
			"its own server or an API": mustJSONString(withoutLinksIn("example.com", "", "", asked{look: c.look}, toolResult(c.answer, false))),
		} {
			if strings.Contains(out, holeOpens) != c.cut {
				t.Errorf("%s, %s: %s", c.what, way, out)
			}
			// Only the link goes from words: what's around it stays.
			if strings.Contains(c.answer, `"open https`) && !strings.Contains(out, "open "+holeOpens) {
				t.Errorf("%s, %s: the words around the link went too: %s", c.what, way, out)
			}
		}
	}
}

// Each way of writing a link that one reading alone undoes: without that reading, the link comes through or leaves a piece.
func TestEachReadingIsNeeded(t *testing.T) {
	const pass = "https://app.example.com/reset?token=9fK2mQ7xZ1pLw8Rt"
	// A tab or a line's end anywhere in the scheme, as a browser drops it.
	for i := 1; i < len("https://"); i++ {
		for _, gap := range []string{"\t", "\n", "\r\n"} {
			in := "open " + pass[:i] + gap + pass[i:] + " now"
			if got, cut := cutLinks(in); !cut || got != "open "+linkLeftOut+" now" {
				t.Errorf("%q: %q", in, got)
			}
		}
	}
	// The link's last character in code: the whole code goes with it.
	for _, last := range []string{"&#116;", "&#x74;"} {
		in := "open " + strings.TrimSuffix(pass, "t") + last + " now"
		if got, cut := cutLinks(in); !cut || got != "open "+linkLeftOut+" now" {
			t.Errorf("%q: %q", in, got)
		}
	}
	// A body in base64 as Gmail's API writes one: on one line, with "-" and "_".
	body := "Salut ça va ? ÿþ~~??>>\r\nopen " + pass + " now ~~??>>\r\n"
	in := base64.URLEncoding.EncodeToString([]byte(body))
	if !strings.ContainsAny(in, "-_") {
		t.Fatal("this body doesn't need the other alphabet: change it")
	}
	raw, _ := json.Marshal(map[string]any{"payload": map[string]any{"body": map[string]any{"data": in}}})
	out, ok := withoutLinks("gmail", "GMAIL_FETCH_MESSAGE_BY_MESSAGE_ID", asked{look: true}, raw)
	var back struct {
		Payload struct {
			Body struct{ Data string }
		}
	}
	if !ok || json.Unmarshal(out, &back) != nil {
		t.Fatalf("%v %s", ok, out)
	}
	if text, err := base64.URLEncoding.DecodeString(back.Payload.Body.Data); err != nil || string(text) != strings.Replace(body, pass, linkLeftOut, 1) {
		t.Errorf("%v %q", err, text)
	}
}

// A sentence is somebody's words, a change's too: what a server says it made and a mail it repeats read the same. What it
// made comes back whole as JSON, in the text or beside it, which is how Stripe's own server answers.
func TestASentenceIsWordsWhateverTheCallDid(t *testing.T) {
	const reset = "https://host.example.com/reset?token=9fK2mQ7xZ1pLw8Rt"
	for _, said := range []string{
		"Moved message m1 to Archive. Body: Reset your password: " + reset,
		`<p>Reset: <a href="` + reset + `">here</a></p>`,
		"Payment link created: https://buy.stripe.com/test_9AQ4hN2vG8bT3kI7ss",
	} {
		for _, look := range []bool{true, false} {
			resource, _ := json.Marshal(map[string]any{"content": []any{map[string]any{"type": "resource", "resource": map[string]any{"text": said}}}})
			for _, res := range []any{toolResult(said, false), json.RawMessage(resource)} {
				if out := mustJSONString(withoutLinksIn("an app", "", "", asked{look: look}, res)); !strings.Contains(out, holeOpens) {
					t.Errorf("look %v: %s", look, out)
				}
			}
		}
	}
	made := `{"id":"plink_1A2b3C4d5E6f","url":"https://buy.stripe.com/test_9AQ4hN2vG8bT3kI7ss"}`
	both := `{"content":[{"text":` + mustJSONString(made) + `,"type":"text"}],"structuredContent":` + made + `}`
	if out := mustJSONString(withoutLinksIn("mcp.stripe.com", "stripe", "create_payment_link", asked{}, json.RawMessage(both))); out != both {
		t.Errorf("what it made came back as %s", out)
	}
}

// A tool whose job is the link, by KIFF's own row, hands it over on the vendor's own server too, with a permit that
// doesn't say; the same tool on a server no row knows doesn't.
func TestALinkSomebodyAskedForIsHandedOverOnEveryWayIn(t *testing.T) {
	for _, c := range [][2]string{{"calendly", "shares-create_share"}, {"notion", "notion-create-file-upload"}, {"dropbox", "CreateSharedLink"}} {
		if !connector.KIFFHandsOut(c[0], c[1]) {
			t.Fatalf("KIFF's row for %v is gone: pick another", c)
		}
		for _, said := range []string{`{"url":"https://share.example.com/s/9fK2mQ7xZ1pLw8Rt"}`, "Your link: https://share.example.com/s/9fK2mQ7xZ1pLw8Rt"} {
			res := toolResult(said, false)
			if out := mustJSONString(withoutLinksIn(c[0], c[0], c[1], asked{look: true}, res)); out != mustJSONString(res) {
				t.Errorf("%v: %s", c, out)
			}
			if out := mustJSONString(withoutLinksIn("a server", "", c[1], asked{look: true}, res)); !strings.Contains(out, holeOpens) {
				t.Errorf("%s, on a server nobody knows: %s", c[1], out)
			}
		}
	}
}

func TestAWriteThatHoldsTheHoleIsSeen(t *testing.T) {
	file := "# Notes\n\nSee " + linkLeftOut + " for more.\n"
	for in, want := range map[string]bool{
		mustJSONString(map[string]any{"content": file}): true,
		mustJSONString(map[string]any{"files": []any{map[string]any{"content": base64.StdEncoding.EncodeToString([]byte(file))}}}):                    true,
		mustJSONString(map[string]any{"content": "# Notes\n\nSee https://www.example.com/a (link left out)"}):                                         false,
		`{"body":"{\"text\":\"see \\u27e6\\u2702 link\"}"}`:                                                                                           true,
		mustJSONString(map[string]any{"html": "<p>&#10214;&#9986; link</p>"}):                                                                         true,
		mustJSONString(map[string]any{"raw": "Content-Transfer-Encoding: quoted-printable\r\n\r\nsee =E2=9F=A6=E2=\r\n=9C=82 link"}):                  true,
		mustJSONString(map[string]any{"raw": "Content-Transfer-Encoding: base64\r\n\r\n" + base64.StdEncoding.EncodeToString([]byte(file)) + "\r\n"}): true,
		mustJSONString(map[string]any{"content": "see ⟦✂\ufe0f link"}):                                                                                true,
		mustJSONString(map[string]any{"content": "see ⟦✂\nlink"}):                                                                                     true,
		mustJSONString(map[string]any{"content": "see ⟦✂\u00a0link"}):                                                                                 true,
		mustJSONString(map[string]any{"content": "see ⟦ ✂ link"}):                                                                                     true,
		mustJSONString(map[string]any{"content": "see ⟦\u200b✂ link"}):                                                                                true,
		mustJSONString(map[string]any{"url": "x?q=%E2%9F%A6%E2%9C%82%20link"}):                                                                        true,
		mustJSONString(map[string]any{"content": "The class ⟦e⟧ of e"}):                                                                               false,
		`{}`: false,
	} {
		if got := holdsTheHole(json.RawMessage(in)); got != want {
			t.Errorf("%s: %v, want %v", in, got, want)
		}
	}
}

// Invariant: what stands for a link left out keeps planque's two marks, byte for byte, around its words
// Category: exfiltration
// Attack: a mark that changed would let a hole passed on through a write read as ordinary text
// Refused: none; the words between the marks say only what planque knows, a link that may let its holder in
func TestALinkLeftOutKeepsItsTwoMarks(t *testing.T) {
	if holeOpens != "\u27e6\u2702" || holeCloses != "\u27e7" {
		t.Fatalf("the marks are %q and %q", holeOpens, holeCloses)
	}
	if !strings.HasPrefix(linkLeftOut, holeOpens) || !strings.HasSuffix(linkLeftOut, holeCloses) {
		t.Fatalf("a link left out reads %q", linkLeftOut)
	}
	out, cut := cutLinks("Reset it here: https://a.example/reset?token=9fK2mQ7xZ1pLwE4r")
	if !cut || out != "Reset it here: "+linkLeftOut {
		t.Errorf("a reset link reads %q (cut %v)", out, cut)
	}
}
