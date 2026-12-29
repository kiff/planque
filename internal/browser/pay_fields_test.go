package browser

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/kiff/cloud/contract"
)

// A case's pay carries KIFF's copy of the checkout, only the contract's
// PayCheckoutFields (KIFF's purchase.CheckoutOf), and planque's pay holds its
// kept read to that copy with Same. A field Same compares that KIFF doesn't
// carry refuses every pay whose read has it (30 Nov, a test purchase:
// tax_included wasn't carried, and a page that stated its VAT was refused
// after the owner approved it). So every field Same compares is one the
// contract carries, or one that's never set on a read a pay runs on; and
// every field the contract carries is one of planque's checkout's.
func TestSameComparesOnlyWhatAPaysCheckoutCarries(t *testing.T) {
	carried := map[string]bool{}
	for _, f := range contract.PayCheckoutFields {
		carried[f] = true
	}
	// Compared, but never set on a read a pay runs on: a read holding a
	// delivery conflict is never described, so both sides read it false.
	neverOnAPay := map[string]bool{"delivery_conflict": true}
	ct := reflect.TypeOf(Checkout{})
	fields := map[string]bool{}
	for i := range ct.NumField() {
		name, _, _ := strings.Cut(ct.Field(i).Tag.Get("json"), ",")
		fields[name] = true
		var set Checkout
		setSome(reflect.ValueOf(&set).Elem().Field(i))
		if set.Same(Checkout{}) && (Checkout{}).Same(set) {
			continue // not compared
		}
		if !carried[name] && !neverOnAPay[name] {
			t.Errorf("Same compares %q, which a case's pay doesn't carry (contract.PayCheckoutFields): every pay whose read has it would be refused", name)
		}
	}
	for f := range carried {
		if !fields[f] {
			t.Errorf("the contract's pay field %q isn't a field of planque's checkout", f)
		}
	}
	// The parts' own fields are the contract's, name for name.
	for _, p := range [][2]any{{Line{}, contract.CheckoutLine{}}, {Merchant{}, contract.BlockMerchant{}}, {Address{}, contract.Address{}}} {
		if a, b := jsonNames(p[0]), jsonNames(p[1]); !reflect.DeepEqual(a, b) {
			t.Errorf("%T's fields %v aren't the contract's %T's %v", p[0], a, p[1], b)
		}
	}
}

// A read with every field set, sent as a case's pay carries it (the
// contract's fields only) and decoded as planque decodes the pay's purchase
// argument, is Same as the read.
func TestACasesCheckoutIsSameAsTheReadItCameFrom(t *testing.T) {
	var read Checkout
	rv := reflect.ValueOf(&read).Elem()
	for i := range rv.NumField() {
		name, _, _ := strings.Cut(rv.Type().Field(i).Tag.Get("json"), ",")
		if name == "delivery_conflict" {
			continue // never on a read a pay runs on
		}
		setSome(rv.Field(i))
	}
	raw, _ := json.Marshal(read)
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		t.Fatal(err)
	}
	carried := map[string]json.RawMessage{}
	for _, f := range contract.PayCheckoutFields {
		if v, ok := all[f]; ok {
			carried[f] = v
		}
	}
	raw, _ = json.Marshal(carried)
	var kiffs Checkout
	if err := json.Unmarshal(raw, &kiffs); err != nil {
		t.Fatal(err)
	}
	if !kiffs.Same(read) || !read.Same(kiffs) {
		t.Errorf("the case's checkout isn't the read it came from:\n read %s\n case %s", asJSON(read), raw)
	}
}

// setSome sets v to a value other than its zero: a string "x", true, one
// element, or a pointer to such a value.
func setSome(v reflect.Value) {
	switch v.Kind() {
	case reflect.String:
		v.SetString("x")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int64:
		v.SetInt(2)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		setSome(v.Elem())
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		setSome(s.Index(0))
		v.Set(s)
	case reflect.Struct:
		for i := range v.NumField() {
			if v.Type().Field(i).IsExported() {
				setSome(v.Field(i))
			}
		}
	}
}

func jsonNames(x any) []string {
	var names []string
	t := reflect.TypeOf(x)
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		names = append(names, name)
	}
	return names
}

func asJSON(x any) string {
	b, _ := json.Marshal(x)
	return string(b)
}

// The numbers a mark may say are KIFF's, value by value: a mark that KIFF refuses would hold a call nobody could let go.
func TestSmallNumbersAreKIFFs(t *testing.T) {
	for _, s := range []string{"", "0", "1", "9", "10", "999", "1000", "01", "00", "+1", "-1", "-0", "1.0", "1,3", "1, 3", "1,  3", " 1", "1 ", "1, ", ", 1", "1, 3, 5", "1, 1000", "1, x", "ten", "1e2", "0x1", "١", "１", "99999999999999999999", "1\n"} {
		for most := range 4 {
			if got, kiffs := SmallNumbers(s, most), contract.SmallNumbers(s, most); got != kiffs {
				t.Errorf("SmallNumbers(%q, %d): %v, KIFF's %v", s, most, got, kiffs)
			}
		}
	}
}
