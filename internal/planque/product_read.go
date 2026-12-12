package planque

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
)

// GET /v1/accounts/{tenant}/products/{read_id}: one kept product read, for
// tafs cloud to build a products item from (the facts by the shop, never
// the taf's text). Its caller is tafs cloud alone, with a key of its own
// (the bundle's part tafs_products), kept apart from every other key: one
// key per direction and purpose, so a leak of one opens nothing else.
//
//   - With no key set, or a part that holds none, the route answers 503 and
//     serves nothing.
//   - The key alone can name any account, so the answer is only ever that
//     account's read: another account's read and a missing or expired one
//     get the same 404, word for word.
//   - There's no list: a read is reached only by the id the taf was given.
//   - The answer holds the facts the card draws and the read's own taf, run,
//     site, address and time: never the page, its snapshot, its links, the
//     grant or the call.
//   - Neither the key nor whether one was sent is logged.

// MinProductsKey is the shortest key the part may hold: a part set by
// mistake ("", "x") opens nothing.
const MinProductsKey = 32

// MaxProductsKeys is how many keys the part holds at once: the one in use
// and the next, while tafs cloud moves to it.
const MaxProductsKeys = 2

// productsKeyChars is a key's characters: a token's (base64, base64url or
// hex, and _), so a JSON value pasted whole is never one.
var productsKeyChars = regexp.MustCompile(`^[A-Za-z0-9_\-.~+/=]+$`)

// readIDShape is a read_id as productReadID makes one.
var readIDShape = regexp.MustCompile(`^prd_[A-Za-z0-9]{1,64}$`)

// ProductsKeys reads the part's keys: one key as text, or a JSON list of up
// to MaxProductsKeys. Anything else (a key too short, a character a token
// doesn't have, more keys than that, a list that isn't one) holds none.
func ProductsKeys(raw string) []string {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil
	}
	list := []string{text}
	if strings.HasPrefix(text, "[") {
		if err := json.Unmarshal([]byte(text), &list); err != nil {
			return nil
		}
	}
	if len(list) == 0 || len(list) > MaxProductsKeys {
		return nil
	}
	for _, k := range list {
		if len(k) < MinProductsKey || !productsKeyChars.MatchString(k) {
			return nil
		}
	}
	return list
}

// isProductsKey says whether given is one of keys, comparing hashes in
// constant time, every key each time, so neither a length nor which key
// matched shows in the time taken.
func isProductsKey(given string, keys []string) bool {
	if given == "" {
		return false
	}
	got := sha256.Sum256([]byte(given))
	found := 0
	for _, k := range keys {
		want := sha256.Sum256([]byte(k))
		found |= subtle.ConstantTimeCompare(got[:], want[:])
	}
	return found == 1
}

// productReadAnswer is a kept read as tafs cloud takes it.
type productReadAnswer struct {
	ReadID  string          `json:"read_id"`
	Agent   string          `json:"agent"`
	Run     string          `json:"run,omitempty"`
	Site    string          `json:"site"`
	URL     string          `json:"url"`
	ReadAt  string          `json:"read_at"`
	Product browser.Product `json:"product"`
}

const productReadGone = "no such product read in this account"

func (s *Server) readProduct(w http.ResponseWriter, r *http.Request) {
	var keys []string
	if s.ProductsKeys != nil {
		raw, err := s.ProductsKeys(r.Context())
		if err == nil {
			keys = ProductsKeys(raw)
		}
	}
	if len(keys) == 0 {
		writeErr(w, http.StatusServiceUnavailable, "product reads aren't served here")
		return
	}
	key, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer || !isProductsKey(key, keys) {
		writeErr(w, http.StatusUnauthorized, "tafs cloud's product key is required")
		return
	}
	tenant, id := r.PathValue("tenant"), r.PathValue("read_id")
	if !tenantName.MatchString(tenant) || !readIDShape.MatchString(id) {
		writeErr(w, http.StatusNotFound, productReadGone)
		return
	}
	rec, err := s.keptProduct(r.Context(), tenant, id)
	switch {
	case errors.Is(err, errNotFound):
		writeErr(w, http.StatusNotFound, productReadGone)
		return
	case err != nil:
		s.log().WarnContext(r.Context(), "product read unread", "err", "store")
		writeErr(w, http.StatusServiceUnavailable, "the product read couldn't be read; try again")
		return
	}
	writeJSON(w, http.StatusOK, productReadAnswer{ReadID: rec.ID, Agent: rec.Agent, Run: rec.Run, Site: rec.Site,
		URL: answerURL(rec.URL), ReadAt: rec.ReadAt.UTC().Format(time.RFC3339), Product: rec.Product})
}

// keptProduct is tenant's read id, while it counts: errNotFound when it's
// missing, another account's, or past its hour (the store's TTL may not
// have taken it yet).
func (s *Server) keptProduct(ctx context.Context, tenant, id string) (productRecord, error) {
	var rec productRecord
	if _, err := getDoc(ctx, s.KV, tenantPK(tenant), skProduct(id), &rec); err != nil {
		return productRecord{}, err
	}
	if rec.Tenant != tenant || rec.ID != id || !s.now().Before(rec.ReadAt.Add(productKept)) {
		return productRecord{}, errNotFound
	}
	return rec, nil
}
