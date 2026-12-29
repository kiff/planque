package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/store"
)

// A masked address the taf passes back. An answer masks every address it
// carries (browser.AnswerURL): the page's url and its links'. A checkout
// whose address holds its session (?checkout_session_id=…) would then be
// reopened without it, and a pay would fail. So planque keeps, sealed, which
// real address each masked one it answered to a grant stands for, for
// maskedKept, and swaps it back in when that grant's taf passes the masked
// one. The taf never sees the real address. A masked address planque didn't
// answer to this grant within the hour is refused (masked_address), never
// opened as written.

const (
	// maskedKept is how long a masked address answered to a grant resolves.
	maskedKept = time.Hour
	// maskedPerAnswer is the most addresses one answer keeps.
	maskedPerAnswer = 50
	// maskedPerGrant is the most a grant keeps: past it, the oldest is dropped.
	maskedPerGrant = 200
	// CodeMaskedAddress refuses a masked address planque can't resolve.
	CodeMaskedAddress = "masked_address"
)

func maskedPrefix(grant string) string { return "MASKED#" + grant + "#" }

func skMasked(grant, masked string) string {
	sum := sha256.Sum256([]byte(masked))
	return maskedPrefix(grant) + hex.EncodeToString(sum[:12])
}

func maskedBinding(g *Grant, masked string) map[string]string {
	return map[string]string{"kind": "masked_url", "tenant": g.Tenant, "grant": g.ID, "masked": masked}
}

// isMasked says an address holds a masked value: one an answer wrote.
func isMasked(u string) bool {
	return strings.Contains(u, "%5Bmasked%5D") || strings.Contains(u, "[masked]")
}

type maskedRecord struct {
	Sealed []byte `json:"sealed,omitempty"`
	// Ambiguous: two different real addresses masked to this one within the
	// hour. It resolves to neither.
	Ambiguous bool `json:"ambiguous,omitempty"`
}

// behind is the real address of one that the hosted browser hid itself: the
// one it says beside it (browser.Page.At), where that differs in nothing but
// what's hidden. A hidden address never stands for one that goes elsewhere.
func behind(at, shown string) string {
	if at != "" && answerURL(at) == answerURL(shown) {
		return at
	}
	return shown
}

// keepMasked keeps, for g, the real address behind each of page's addresses
// that its answer masks: the page's own and its links'. Best effort: a miss
// only means the taf can't pass that address back.
func (s *Server) keepMasked(ctx context.Context, g *Grant, page browser.Page) {
	if s.Sealer == nil {
		return
	}
	// The hosted browser hides them itself, and says the real one beside each
	// (browser.Page.At).
	raws := []string{realURL(page)}
	told := []string{toldURL(ctx, raws[0])}
	for _, l := range page.Links {
		at := behind(l.At, l.URL)
		raws, told = append(raws, at), append(told, answerURL(at))
	}
	kept := 0
	for i, raw := range raws {
		masked := told[i]
		if !isMasked(masked) {
			continue
		}
		// Hidden by the browser, with no real address beside it: one kept before under the same hidden one may be
		// another, and mustn't stand for it.
		if masked == raw {
			s.ambiguousIfKept(ctx, g, masked)
			continue
		}
		// Past the cap, or unsealable: this answer's real address isn't kept, so one kept before under the same masked
		// address mustn't stand for it either.
		if kept >= maskedPerAnswer {
			s.ambiguousIfKept(ctx, g, masked)
			continue
		}
		sealed, err := s.Sealer.Seal(ctx, []byte(raw), maskedBinding(g, masked))
		if err != nil {
			s.markAmbiguous(ctx, g, masked)
			continue
		}
		s.putMasked(ctx, g, masked, raw, sealed)
		kept++
	}
}

// putMasked records masked → raw for g, on a version condition, so two
// answers racing never leave one real address where two were answered: the
// first write wins only while no other has been made; a second for another
// real address, or a write that loses a race, makes the record Ambiguous,
// and nothing ever makes an Ambiguous record resolve again within its hour.
func (s *Server) putMasked(ctx context.Context, g *Grant, masked, raw string, sealed []byte) {
	pk, sk := tenantPK(g.Tenant), skMasked(g.ID, masked)
	ttl := s.now().Add(maskedKept).Unix()
	for attempt := 0; attempt < 4; attempt++ {
		var cur maskedRecord
		prev, err := getDoc(ctx, s.KV, pk, sk, &cur)
		switch {
		case errors.Is(err, errNotFound):
			s.capMasked(ctx, g)
			err = putDoc(ctx, s.KV, store.Item{PK: pk, SK: sk, Ver: 1, TTL: ttl}, maskedRecord{Sealed: sealed}, store.Cond{NotExists: true})
		case err != nil:
			s.markAmbiguous(ctx, g, masked)
			return
		default:
			rec := maskedRecord{Sealed: sealed}
			if prev.TTL >= s.now().Unix() {
				// Still in its hour: the same real address keeps it; any other, or one already ambiguous, is ambiguous.
				if old, oerr := s.Sealer.Open(ctx, cur.Sealed, maskedBinding(g, masked)); cur.Ambiguous || oerr != nil || string(old) != raw {
					rec = maskedRecord{Ambiguous: true}
				}
			}
			ver := prev.Ver
			err = putDoc(ctx, s.KV, store.Item{PK: pk, SK: sk, Ver: ver + 1, TTL: ttl}, rec, store.Cond{Ver: &ver})
		}
		if err == nil {
			return
		}
		if !errors.Is(err, store.ErrCondition) {
			// A write that failed for another reason: whatever stands mustn't resolve.
			s.markAmbiguous(ctx, g, masked)
			return
		}
		// Another answer wrote first: read it again, and decide against it.
	}
	// Still losing after every try: the address resolves to nothing, whatever landed.
	s.markAmbiguous(ctx, g, masked)
}

// markAmbiguous makes g's masked address resolve to nothing for maskedKept,
// whatever stands, with no condition: every path that couldn't record an
// answer's real address ends here.
func (s *Server) markAmbiguous(ctx context.Context, g *Grant, masked string) {
	pk, sk := tenantPK(g.Tenant), skMasked(g.ID, masked)
	var cur maskedRecord
	ver := int64(0)
	if prev, err := getDoc(ctx, s.KV, pk, sk, &cur); err == nil {
		ver = prev.Ver
	}
	_ = putDoc(ctx, s.KV, store.Item{PK: pk, SK: sk, Ver: ver + 1, TTL: s.now().Add(maskedKept).Unix()}, maskedRecord{Ambiguous: true}, store.Cond{})
}

// ambiguousIfKept is markAmbiguous only where a record stands, so an answer
// past the cap writes nothing for addresses never kept.
func (s *Server) ambiguousIfKept(ctx context.Context, g *Grant, masked string) {
	var cur maskedRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skMasked(g.ID, masked), &cur); errors.Is(err, errNotFound) {
		return
	}
	s.markAmbiguous(ctx, g, masked)
}

// capMasked makes room for one more of g's masked addresses: past
// maskedPerGrant, the one that ends soonest is dropped.
func (s *Server) capMasked(ctx context.Context, g *Grant) {
	items, err := s.KV.Query(ctx, tenantPK(g.Tenant), maskedPrefix(g.ID))
	for err == nil && len(items) >= maskedPerGrant {
		oldest := 0
		for i, it := range items {
			if it.TTL < items[oldest].TTL {
				oldest = i
			}
		}
		_, _, _ = s.KV.Delete(ctx, items[oldest].PK, items[oldest].SK)
		items = append(items[:oldest], items[oldest+1:]...)
	}
}

// dropMasked forgets every masked address g was answered: with its sign-ins.
func (s *Server) dropMasked(ctx context.Context, g *Grant) {
	if items, err := s.KV.Query(ctx, tenantPK(g.Tenant), maskedPrefix(g.ID)); err == nil {
		for _, it := range items {
			_, _, _ = s.KV.Delete(ctx, it.PK, it.SK)
		}
	}
}

// unmaskURL is the address to open for u: u itself when nothing in it is
// masked; the real address behind it when planque answered it to g within
// maskedKept; else ok is false, and nothing is opened.
func (s *Server) unmaskURL(ctx context.Context, g *Grant, u string) (string, bool) {
	if !isMasked(u) {
		return u, true
	}
	if s.Sealer == nil {
		return "", false
	}
	var rec maskedRecord
	it, err := getDoc(ctx, s.KV, tenantPK(g.Tenant), skMasked(g.ID, u), &rec)
	// The table may keep an expired item a while: its time is checked here.
	if err != nil || it.TTL < s.now().Unix() || rec.Ambiguous {
		return "", false
	}
	raw, err := s.Sealer.Open(ctx, rec.Sealed, maskedBinding(g, u))
	// An address told with the taf's own words in it (toldURL) is held against the same rule, masked whole.
	if err != nil || answerURL(string(raw)) != answerURL(u) {
		return "", false
	}
	return string(raw), true
}
