package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/store"
)

// The owner's respectful-use rule, planque's half: one ask opens at most
// pageBudget distinct pages on one site, through this connection, whichever
// browser it uses. The run loop counts its own; a client calling planque
// directly never passes through that loop, so planque counts too. Past the
// budget the page isn't opened, and the taf stops and says what it found.
// A page read again (the same address, without its fragment) isn't counted
// twice: acting on a page, or reading the rest of it, opens no new page.
const pageBudget = 20

// pageBudgetKept is how long an ask's count is kept: longer than any run.
const pageBudgetKept = 12 * time.Hour

// CodePageBudget: the ask has opened its budget of pages on this site.
const CodePageBudget = "page_budget"

func pkPageBudget(grant string) string { return "PAGEBUDGET#" + grant }

// pageCount is an ask's pages on one site: each page's address, hashed.
type pageCount struct {
	Pages []string `json:"pages"`
}

// pageBudgetRefusal counts the page at raw for g's ask (run; with none, the
// connection's current hour stands for the ask) on its site, and says why
// it can't be opened, or "". A count that can't be kept refuses: planque
// never opens a page it couldn't count.
func (s *Server) pageBudgetRefusal(ctx context.Context, g *Grant, run, raw string) (string, string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", "" // the address's own checks refuse it
	}
	// The site is the registrable domain: www.shop.example and
	// shop.example are one site, with one budget.
	site := browser.Site(raw)
	if d, ok := browser.RegistrableDomain(u.Hostname()); ok {
		site = d
	}
	u.Fragment, u.RawFragment = "", ""
	sum := sha256.Sum256([]byte(u.String()))
	page := hex.EncodeToString(sum[:12])
	ask := run
	if ask == "" {
		ask = "hour:" + strconv.FormatInt(s.now().Unix()/3600, 10)
	}
	sk := ask + "#" + strings.ToLower(site)
	for range 4 {
		var c pageCount
		it, err := getDoc(ctx, s.KV, pkPageBudget(g.ID), sk, &c)
		cond := store.Cond{}
		switch {
		case errors.Is(err, errNotFound):
			it = store.Item{PK: pkPageBudget(g.ID), SK: sk}
			cond.NotExists = true
		case err != nil:
			return CodeRecordUnavailable, "planque couldn't count this ask's pages on " + site + ", so the page wasn't opened: try again"
		default:
			ver := it.Ver
			cond.Ver = &ver
			it.Ver = ver + 1
		}
		if slices.Contains(c.Pages, page) {
			return "", ""
		}
		if len(c.Pages) >= pageBudget {
			return CodePageBudget, "this ask has opened " + strconv.Itoa(pageBudget) + " pages on " + site + ", the most one ask may: stop here and tell the person what you found, or ask them before going further"
		}
		c.Pages = append(c.Pages, page)
		it.TTL = s.now().Add(pageBudgetKept).Unix()
		err = putDoc(ctx, s.KV, it, c, cond)
		if err == nil {
			return "", ""
		}
		if !errors.Is(err, store.ErrCondition) {
			return CodeRecordUnavailable, "planque couldn't count this ask's pages on " + site + ", so the page wasn't opened: try again"
		}
	}
	return CodeRecordUnavailable, "planque couldn't count this ask's pages on " + site + " just now: try again"
}
