package planque

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/url"

	"github.com/kiff/planque/internal/browser"
	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/permit"
	"github.com/kiff/planque/internal/store"
)

// A taf's acting steps in the hosted browser are kept as pictures too, for
// the record, beside the owner's Chrome's
// (chrome_screenshot.go) and read through the same routes, marked hosted.
//
//   - One per step that acts, of the page as the step left it, and only of a
//     page on the grant's sites.
//   - It's the worker's covered picture (browser.Picturer), the one the
//     watch and browse_look take: password fields and every other site's
//     frame painted over on the image, never in the page, and none at all of
//     a sensitive site, a page that takes a payment, shows a code field or
//     holds a secret in its text.
//   - Only on a grant approved with the pictures sentence (its Shots), and
//     while the account's AI consent covers pictures, asked at each step.
//   - Sealed (planque's Sealer, bound to the account and the step), under the
//     account, with a TTL of 30 days. Never in the step's answer: the model
//     is given neither the picture nor a reference to it.
//
// Off unless PLANQUE_HOSTED_SCREENSHOTS=on, a switch of its own: it goes on
// with the words that say so.

// hostedShotType is what the worker's covered picture is.
const hostedShotType = "image/jpeg"

// hostedShotsWanted is whether g's acting steps in the hosted browser are
// pictured now: kept pictures are on, the grant was approved with the
// pictures sentence, and the account's AI consent covers pictures.
func (s *Server) hostedShotsWanted(ctx context.Context, g *Grant, sess browser.Session) bool {
	if !s.HostedScreenshots || chromeSess(sess) || !signedShots(g) {
		return false
	}
	return s.Pictures.Yes(ctx, g.Tenant)
}

// keepHostedShot keeps the covered picture of page, which the call's nth
// acting step left, under the step's id (chromeStepID(p.Op, n), so the
// operation's Activity row lists it). Best effort: nothing here changes the
// call, and a stop (a payment page, a code field, a sensitive site) keeps
// nothing. A page on a sensitive site isn't even asked for.
func (s *Server) keepHostedShot(ctx context.Context, g *Grant, p permit.Permit, sess browser.Session, n int, page browser.Page) {
	if !s.hostedShotsWanted(ctx, g, sess) {
		return
	}
	// A sensitive site (browser.SensitiveHost, the owner's Chrome's list) is
	// never pictured. planque reads it here, whatever list the worker that
	// answers was built with, so the grant card's sentence holds before and
	// after a worker rollout.
	if u, err := url.Parse(page.URL); err != nil || browser.SensitiveHost(u.Hostname()) {
		return
	}
	pic, ok := sess.(browser.Picturer)
	if !ok {
		return
	}
	// A worker before covered pictures (contract 5) takes none.
	if !s.workerTakesPictures(ctx) {
		return
	}
	img, why, err := pic.Covered(ctx, "", chromeShotMax)
	if err != nil || why != "" || len(img) == 0 || len(img) > chromeShotMax {
		if err != nil {
			s.log().WarnContext(ctx, "no hosted picture", slog.String("grant", g.ID), slog.String("op", p.Op), logerr.Err(err))
		}
		return
	}
	step := chromeStepID(p.Op, n)
	sealed, err := s.Sealer.Seal(ctx, img, chromeShotBinding(g.Tenant, step))
	if err != nil {
		s.log().WarnContext(ctx, "hosted picture not sealed", slog.String("grant", g.ID), logerr.Err(err))
		return
	}
	sum := sha256.Sum256(img)
	now := s.now().UTC()
	shot := chromeShot{Step: step, Hosted: true, Type: hostedShotType, Grant: g.ID, Run: p.Op,
		SHA256: hex.EncodeToString(sum[:]), Bytes: len(img), At: now, Sealed: sealed}
	item := store.Item{PK: tenantPK(g.Tenant), SK: skChromeShot(step), TTL: now.Add(chromeShotKept).Unix()}
	if err := putDoc(ctx, s.KV, item, shot, store.Cond{NotExists: true}); err != nil {
		s.log().WarnContext(ctx, "hosted picture not kept", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// workerTakesPictures is whether the hosted browser's worker takes covered
// pictures (contract 5): a grant is worded with pictures only then.
func (s *Server) workerTakesPictures(ctx context.Context) bool {
	_, c := s.workerState(ctx)
	return c >= browser.PictureContract
}
