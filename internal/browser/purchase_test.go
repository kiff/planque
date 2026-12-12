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
