package fakes

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
)

// CardMACs is the deployed shop's list of the test cards it may charge, each
// held as HMAC-SHA256(key, number) in lowercase hex: the shop checks the full
// number typed, which the charge itself (last four and expiry) doesn't, and
// never holds a card number or a key that could read one. The key and the
// list are in the shop's own secret, never in its settings.
type CardMACs struct {
	key  []byte
	macs [][]byte
}

// NewCardMACs refuses a key shorter than 32 bytes, an entry that isn't a
// SHA-256 in hex, or an empty list.
func NewCardMACs(key string, macs []string) (*CardMACs, error) {
	if len(key) < 32 {
		return nil, errors.New("the card key is shorter than 32 bytes")
	}
	c := &CardMACs{key: []byte(key)}
	for _, m := range macs {
		b, err := hex.DecodeString(strings.TrimSpace(m))
		if err != nil || len(b) != sha256.Size {
			return nil, errors.New("a card entry isn't a SHA-256 in hex")
		}
		c.macs = append(c.macs, b)
	}
	if len(c.macs) == 0 {
		return nil, errors.New("no test card is listed")
	}
	return c, nil
}

// CardMAC is the list's entry for number (its digits alone) under key.
func CardMAC(key, number string) string {
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte(digitsOf(number)))
	return hex.EncodeToString(m.Sum(nil))
}

// Known says whether number (its digits alone) is one of the listed cards.
// Every entry is compared, in constant time.
func (c *CardMACs) Known(number string) bool {
	if c == nil {
		return false
	}
	m := hmac.New(sha256.New, c.key)
	m.Write([]byte(digitsOf(number)))
	sum := m.Sum(nil)
	found := false
	for _, want := range c.macs {
		if hmac.Equal(sum, want) {
			found = true
		}
	}
	return found
}

// digitsOf is s's digits alone.
func digitsOf(s string) string {
	return strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, s)
}
