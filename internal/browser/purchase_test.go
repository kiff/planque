package browser

import "testing"

// A saved card is read from its masking marks and last four digits, in any
// language; a page that shows none, and a figure that isn't one, are not.
func TestASavedCardIsReadByItsMarksNotItsWords(t *testing.T) {
	for _, c := range []struct {
		page Page
		want bool
	}{
		{Page{Text: "お支払い方法 •••• 4242 有効期限 12/29"}, true},
		{Page{Text: "Payment method •••• 4242"}, true},
		{Page{Fields: []Field{{Ref: "p1", Kind: "radio", Label: "VISA **** **** 4242"}}}, true},
		{Page{Fields: []Field{{Ref: "p1", Kind: "select", Options: []string{"xxxx-4242", "新しいカード"}}}}, true},
		{Page{Controls: []Control{{Ref: "c1", Label: "…4242"}}}, true},
		{Page{Fields: []Field{{Ref: "p1", Kind: "select", Options: []string{"Visa •••• 4242", "Add a card"}}}}, true},
		{Page{Text: "Order 4242 4242, call +33 1 23 45 67 89, ¥1,200"}, false},
		{Page{Text: "Rating ★★★★ 4.5 (1234 reviews)"}, false},
	} {
		if got := SavedMethodShown(c.page); got != c.want {
			t.Errorf("%+v: %v, want %v", c.page, got, c.want)
		}
	}
	jp := Page{URL: "https://shop.example/kounyuu", Text: "ご注文内容 ¥1,200 お支払い •••• 4242", Controls: []Control{{Ref: "c1", Label: "注文を確定する"}}}
	if Payment(jp) {
		t.Fatal("the plant needs a page no payment word reads")
	}
	if !CanPay(jp) {
		t.Fatal("a Japanese shop showing a saved card can pay")
	}
}

// A price is read by its currency's mark next to a figure, in any
// language; a figure with no currency, and a page with none, are not.
func TestAPriceIsReadByItsCurrencyNotItsWords(t *testing.T) {
	for _, c := range []struct {
		text string
		want bool
	}{
		{"合計 1,200円", true}, {"¥1,200", true}, {"12,50 €", true}, {"$9.99", true}, {"EUR 12.50", true},
		{"49,90 zł", true}, {"₹ 499", true}, {"1 299 kr", true},
		{"Order 1200, 3 items, 4.5 stars", false}, {"Call 0800 123 456", false}, {"", false},
	} {
		if got := PriceShown(Page{Text: c.text}); got != c.want {
			t.Errorf("%q: %v, want %v", c.text, got, c.want)
		}
	}
}
