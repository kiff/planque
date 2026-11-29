package profile

import "strings"

// ISO 4217's minor-unit exponents for its active currencies (list one, as
// published): a checkout block's scale is its currency's exponent, never a
// vendor's or a page's, so 1200 at scale 2 is 12.00 EUR on both sides.
var (
	isoZero       = strings.Fields(`BIF CLP DJF GNF ISK JPY KMF KRW PYG RWF UGX UYI VND VUV XAF XOF XPF`)
	isoThree      = strings.Fields(`BHD IQD JOD KWD LYD OMR TND`)
	isoFour       = strings.Fields(`CLF UYW`)
	isoHundredths = strings.Fields(`AED AFN ALL AMD ANG AOA ARS AUD AWG AZN BAM BBD BDT BGN BMD BND BOB BOV BRL
BSD BTN BWP BYN BZD CAD CDF CHE CHF CHW CNY COP COU CRC CUP CVE CZK DKK DOP DZD EGP ERN ETB EUR FJD FKP GBP
GEL GHS GIP GMD GTQ GYD HKD HNL HTG HUF IDR ILS INR IRR JMD KES KGS KHR KPW KYD KZT LAK LBP LKR LRD LSL MAD
MDL MKD MMK MNT MOP MRU MUR MVR MWK MXN MXV MYR MZN NAD NGN NIO NOK NPR NZD PAB PEN PGK PHP PKR PLN QAR
RON RSD RUB SAR SBD SCR SDG SEK SGD SHP SLE SOS SRD SSP STN SVC SYP SZL THB TJS TMT TOP TRY TTD TWD TZS UAH
USD USN UYU UZS VES WST XCD YER ZAR ZMW ZWG`)
)

// ISOExponent is currency's ISO 4217 minor-unit exponent (EUR 2, JPY 0, KWD
// 3), and whether ISO lists one for it. The code is matched upper case.
func ISOExponent(currency string) (int, bool) {
	for e, list := range [][]string{isoZero, nil, isoHundredths, isoThree, isoFour} {
		for _, c := range list {
			if c == currency {
				return e, true
			}
		}
	}
	return 0, false
}
