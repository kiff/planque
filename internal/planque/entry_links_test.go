package planque

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"

	"github.com/kiff/planque/internal/connector"
)

var madeUpJWT = base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256"}`)) + ".eyJzdWIiOiIxIn0.c2ln"

// Every link here is made up, in the shape its vendor's own page gives.
var entryLinks = []string{
	"https://bucket.s3.eu-west-3.amazonaws.com/a.pdf?X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Expires=900&X-Amz-Signature=0f3a",
	"https://storage.googleapis.com/b/a.pdf?X-Goog-Expires=600&X-Goog-Signature=9be1",
	"https://acct.blob.core.windows.net/c/a.pdf?sv=2024-11-04&se=2026-12-22T12%3A00Z&sp=r&sig=q0%2Bz",
	"https://app.example.com/reset?token=9fK2mQ7xZ1",
	"https://app.example.com/reset?reset_token=abc",
	"https://app.example.com/signin#access_token=ya29&expires_in=3600",
	"https://app.example.com/confirm?code=493021",
	"https://app.example.com/oauth?code=4a9f1c7e2b",
	"https://example.zoom.us/j/84512345678?pwd=UzVkQ2",
	"https://user:hunter2@files.example.com/a.pdf",
	"https://app.example.com/in/" + madeUpJWT,
	"https://app.example.com/in?t=" + madeUpJWT,
	"HTTPS://APP.EXAMPLE.COM/reset?Auth-Token=abc",
	"https://app.example.com/reset/9fK2mQ7xZ1pL",
	"https://app.example.com/invite/3f2a9c1e-7b4d-4e8a-9c10-5d6e7f8a9b0c",
	"https://click.news.example.com/ls/click?upn=u001Kx9Zq2Lm7Rt4",
	"https://track.parcel.example.com/1Z999AA10123456784",
	"https://app.example.com/#/in/9fK2mQ7xZ1pL",
	"https://docs.google.com/document/d/1aB2cD3eF4gH5iJ6kL7/edit?resourcekey=0-abc",
	"https://docs.google.com.evil.example/document/d/1aB2cD3eF4gH5iJ6kL7",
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
}

func TestALinkThatLetsItsHolderInIsLeftOutOfAnyText(t *testing.T) {
	for _, l := range entryLinks {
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
	for _, l := range plainLinks {
		in := "Hi, open " + l + ". Thanks (" + l + ")"
		if got, cut := cutEntryLinks(in); cut || got != in {
			t.Errorf("%q became %q", in, got)
		}
	}
}

// The rule asks nothing of the app: one nobody has looked at is read the same way, in a field nobody listed.
func TestTheRuleHoldsForAnAppNobodyLookedAt(t *testing.T) {
	in := `{"id":1234567890123456789,"n":0.10,"some_field":"` + entryLinks[0] + `","list":["` + entryLinks[3] + `",{"deep":"see ` + entryLinks[8] + `"}],` +
		`"body":"{\"id\":9007199254740993,\"u\":\"` + entryLinks[4] + `\"}","note":"a & b <c>","page":"https://www.example.com/a"}`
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
	for _, in := range []string{`{"a":"` + entryLinks[0], `{"a":1} {"b":"` + entryLinks[0] + `"}`, `<html>`} {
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
	in := `{"u":"` + entryLinks[0] + `"}`
	if out, ok := withoutLinks(app, tool, json.RawMessage(in)); !ok || string(out) != in {
		t.Errorf("%s: %s", tool, out)
	}
}

// What the rule lets by, measured: a pass is usually sixteen bytes or more, written as base64 or as hex.
func TestAPassDrawnAtRandomIsSeen(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for name, write := range map[string]func([]byte) string{"base64": base64.RawURLEncoding.EncodeToString, "hex": hex.EncodeToString} {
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
			if by*100 > tries {
				t.Errorf("%s of %d bytes: %d of %d read as a plain address, more than one in 100", name, bytes, by, tries)
			}
		}
	}
}

func TestTheSameAnswerTwiceReadsTheSame(t *testing.T) {
	in := json.RawMessage(`{"b":"` + entryLinks[0] + `","a":[1,{"z":"x","y":"` + entryLinks[3] + `"}]}`)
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
		"Open https://app.example.com/reset?token=9fK2mQ\n7xZ1pLw8\nThanks":                    "Open " + linkLeftOut + "\nThanks",
		"Open https://app.example.com/reset?token=9fK2mQ=\r\n7xZ1pLw8. Thanks":                 "Open " + linkLeftOut + ". Thanks",
		"Open https://app.example.com/reset?user=4821&to=\nken=9fK2mQ Thanks":                  "Open " + linkLeftOut + " Thanks",
		"Open https://app.example.com/in/\n9fK2mQ7xZ1pL\nThanks":                               "Open " + linkLeftOut + "\nThanks",
		"https://b.s3.amazonaws.com/a.pdf?X-Amz-Date=1\n&X-Amz-Expires=9\n&X-Amz-Signature=0f": linkLeftOut,
		"See https://app.example.com/reset?token=9fK2mQ\nThanks, Ana":                          "See " + linkLeftOut + "\nThanks, Ana",
	} {
		if got, cut := cutEntryLinks(in); !cut || got != want {
			t.Errorf("%q\n got %q\nwant %q", in, got, want)
		}
	}
	for _, in := range []string{
		"See https://www.example.com/a/page\nThanks, Ana",
		"See https://www.example.com/a/page\n2 items, 30 EUR, order 4821",
		"https://www.example.com/a\nhttps://www.example.com/b\n",
		"See https://www.example.com/a/page\nroom12b is yours",
	} {
		if got, cut := cutEntryLinks(in); cut || got != in {
			t.Errorf("%q became %q", in, got)
		}
	}
}
