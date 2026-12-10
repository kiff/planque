package browser

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"testing"
)

// A field's secret kind for sight joins both browsers' page-read rules.
func TestASecretFieldIsKnownByItsTypeAutocompleteOrName(t *testing.T) {
	for _, c := range []struct{ typ, ac, name, id, aria, data, want string }{
		{"password", "", "", "", "", "", "password"},
		{"PASSWORD", "", "", "", "", "", "password"},
		{"text", "current-password", "", "", "", "", "password"},
		{"text", "cc-number", "", "", "", "", "card"},
		{"tel", "cc-csc", "", "", "", "", "card"},
		{"text", "", "cardnumber", "", "", "", "card"},
		{"text", "", "", "cvv", "", "", "card"},
		{"text", "", "", "", "", "cardNumber", "card"},
		{"text", "", "", "", "Card number", "", "card"},
		{"text", "", "expiry", "", "", "", "card"},
		{"text", "", "security_code", "", "", "", "card"},
		{"text", "one-time-code", "", "", "", "", "code"},
		{"text", "", "otp", "", "", "", "code"},
		{"text", "", "", "sms-code", "", "", "code"},
		{"tel", "", "pin", "", "", "", "code"},
		{"email", "email", "email", "", "", "", ""},
		{"text", "", "company", "", "", "", ""},
		{"", "", "", "", "", "", ""},
	} {
		if got := SecretKind(c.typ, c.ac, c.name, c.id, c.aria, "", c.data, "", false); got != c.want {
			t.Errorf("%+v: %q", c, got)
		}
	}
}

// A page that takes a payment, by each of its signs, gets no picture; a code
// field anywhere means none either.
func TestAPageThatTakesAPaymentOrHasACodeFieldIsKnown(t *testing.T) {
	plain := Page{Text: "Blue pen", Fields: []Field{{Kind: "email"}, {Kind: "card"}}, Controls: []Control{{Label: "Add to cart"}}}
	if TakesPayment(plain) || HasCodeField(plain) {
		t.Fatal("a plain page, an empty card field on it")
	}
	for name, p := range map[string]Page{
		"checkout":      {Checkout: &Checkout{Total: "12.00"}},
		"payment frame": {PaymentFrame: true},
		"pays":          {Controls: []Control{{PlacesOrder: true}}},
		"card filled":   {Fields: []Field{{Kind: "card", Filled: true}}},
	} {
		if !TakesPayment(p) {
			t.Errorf("%s: not read as taking a payment", name)
		}
	}
	if !HasCodeField(Page{Fields: []Field{{Kind: "code"}}}) {
		t.Error("a code field")
	}
}

// What pixels can't be masked of keeps the picture back: a full card number,
// an IBAN, a key, an address written out with a credential. Prices, dates,
// short ids and a link's own address (never drawn) don't.
func TestASecretInThePagesTextKeepsThePictureBack(t *testing.T) {
	for _, s := range []string{
		"Card 4242 4242 4242 4242 on file",
		"Pay to DE89 3704 0044 0532 0130 00",
		"IBAN: GB82WEST12345698765432",
		"key sk_live_51Habcdefghijkl",
		"token ghp_abcdefghijklmnop1234",
		"AKIAIOSFODNN7EXAMPLE",
		"session 9f8e7d6c5b4a39281706f5e4d3c2b1a0aa",
		"Reset it at https://shop.example/reset?token=abc123 today.",
		"Mirror: http://user:hunter2@files.example/x",
	} {
		if !SecretInText(Page{Text: s}) {
			t.Errorf("not caught: %q", s)
		}
	}
	if SecretInText(Page{Text: "Buy two blue pens", Links: []Link{{URL: "http://127.0.0.1:41967/pay"}, {URL: "https://shop.example/reset?token=abc"}}}) {
		t.Error("a link's address, which isn't drawn, kept the picture back")
	}
	for _, s := range []string{"Total 12.99 EUR, 14 Dec 2026", "Order 12345678", "Ref XY12 ABCD", "Blue pen, 3 for 9.99", "product-name-that-is-very-long-but-has-no-digits", "See https://shop.example/pens?color=blue."} {
		if SecretInText(Page{Text: s}) {
			t.Errorf("caught: %q", s)
		}
	}
}

// The covers are drawn onto the image: whatever the page drew there, the
// box's pixels are the cover's.
func TestACoverIsPaintedOverItsBoxOnTheImage(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	for y := 0; y < 100; y++ {
		for x := 0; x < 200; x++ {
			img.SetRGBA(x, y, color.RGBA{0xff, 0xff, 0xff, 0xff})
		}
	}
	out, ok := Covered(img, []Box{{X: 50, Y: 20, W: 40, H: 10}}, 1, 0)
	if !ok {
		t.Fatal("not encoded")
	}
	dec, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	dark := func(x, y int) bool {
		r, g, b, _ := dec.At(x, y).RGBA()
		return r>>8 < 0x60 && g>>8 < 0x60 && b>>8 < 0x60
	}
	for _, p := range [][2]int{{50, 20}, {89, 29}, {70, 25}, {49, 19}, {90, 30}} {
		if !dark(p[0], p[1]) {
			t.Errorf("(%d,%d) isn't covered", p[0], p[1])
		}
	}
	if dark(10, 10) || dark(150, 80) {
		t.Error("a cover outside its box")
	}
	if !SameBoxes([]Box{{1, 2, 3, 4}}, []Box{{1.5, 2, 3, 4}}) || SameBoxes([]Box{{1, 2, 3, 4}}, []Box{{4, 2, 3, 4}}) || SameBoxes(nil, []Box{{}}) {
		t.Error("SameBoxes")
	}
	if b, ok := BoxOfQuad([]float64{10, 20, 50, 20, 50, 40, 10, 40}); !ok || b != (Box{10, 20, 40, 20}) {
		t.Errorf("BoxOfQuad: %+v", b)
	}
}

// A picture's scale is the window's, scrollbar included, and both axes agree.
func TestPictureScale(t *testing.T) {
	for _, c := range []struct {
		name         string
		imgW, imgH   int
		innerW, innH float64
		want         float64
		ok           bool
	}{
		{"one to one", 1280, 757, 1280, 757, 1, true},
		{"a 2x screen", 2560, 1514, 1280, 757, 2, true},
		{"a scrollbar shown: innerWidth holds it", 1280, 900, 1280, 900, 1, true},
		{"measured without the scrollbar (clientWidth 1265)", 1280, 900, 1265, 900, 0, false},
		{"a page that lied about its height", 1280, 757, 1280, 400, 0, false},
		{"no window", 1280, 757, 0, 757, 0, false},
		{"no picture", 0, 0, 1280, 757, 0, false},
		{"not a number", 1280, 757, math.NaN(), 757, 0, false},
		{"infinite", 1280, 757, math.Inf(1), 757, 0, false},
	} {
		got, ok := PictureScale(c.imgW, c.imgH, c.innerW, c.innH)
		if ok != c.ok || (ok && math.Abs(got-c.want) > 1e-9) {
			t.Errorf("%s: %v %v, want %v %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

// A cover lands where its box is at the picture's scale: on a picture taken at
// twice the window's CSS pixels, the box's pixels are at twice its place.
func TestACoverFollowsThePicturesScale(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := 0; y < 200; y++ {
		for x := 0; x < 400; x++ {
			img.SetRGBA(x, y, color.RGBA{0xff, 0xff, 0xff, 0xff})
		}
	}
	out, ok := Covered(img, []Box{{X: 50, Y: 20, W: 40, H: 10}}, 2, 0)
	if !ok {
		t.Fatal("not encoded")
	}
	dec, err := jpeg.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	dark := func(x, y int) bool {
		r, g, b, _ := dec.At(x, y).RGBA()
		return r>>8 < 0x60 && g>>8 < 0x60 && b>>8 < 0x60
	}
	for _, p := range [][2]int{{100, 40}, {179, 59}, {140, 50}} {
		if !dark(p[0], p[1]) {
			t.Errorf("(%d,%d), inside the box at scale 2, isn't covered", p[0], p[1])
		}
	}
	if dark(60, 25) {
		t.Error("the cover was drawn at scale 1")
	}
}

// A picture is never larger than it's allowed to be: what Covered answers is
// at most maxBytes, or nothing.
func TestACoveredPictureIsNeverOverItsBytes(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 1280, 800))
	seed := uint32(1)
	for i := range img.Pix {
		seed = seed*1664525 + 1013904223
		img.Pix[i] = byte(seed >> 24)
	}
	for _, most := range []int{40 << 10, 150 << 10} {
		out, ok := Covered(img, nil, 1, most)
		if ok && len(out) > most {
			t.Errorf("at most %d bytes: answered %d", most, len(out))
		}
		if !ok && out != nil {
			t.Errorf("at most %d bytes: none, but with %d bytes", most, len(out))
		}
	}
}

// A secret in the page's title counts as one in its text: the title is drawn
// in the tab, and a picture shows it.
func TestASecretInThePagesTitleIsSeen(t *testing.T) {
	if !SecretInText(Page{Title: "Order for card 4242 4242 4242 4242", Text: "Buy two blue pens"}) {
		t.Fatal("a card number in the title wasn't seen")
	}
	if SecretInText(Page{Title: "Order 4242", Text: "Buy two blue pens"}) {
		t.Fatal("a short number in the title was taken for a secret")
	}
}
