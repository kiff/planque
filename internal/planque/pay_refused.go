package planque

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/kiff/cloud/contract"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/payjob"
	"github.com/kiff/planque/internal/stepkey"
	"github.com/kiff/planque/internal/store"
)

// payRefusal is why a case's pay was refused for good before anything was handed over, as its card's record keeps it: the
// pay's own call, the case's digest as the pay carried it, and the code.
type payRefusal struct {
	Holder string `json:"holder"`
	Digest string `json:"digest"`
	Code   string `json:"code"`
}

// noteRefused keeps on the record of the card that l's refused pay had, once that card is canceled for it, whose pay it was
// and why. A record that isn't of such a card, or can't be written, keeps none, and planque then has no word of it.
func (s *Server) noteRefused(ctx context.Context, l payjob.Lease, code string) {
	var card issuedCard
	it, err := getDoc(ctx, s.KV, pkIssuing, skCaseCard(l.Tenant, l.Case, l.Version), &card)
	if err != nil || !card.endedRefused() || card.Refused != nil {
		return
	}
	card.Refused = &payRefusal{Holder: l.Holder, Digest: l.Digest, Code: code}
	ver := it.Ver
	it.Ver = ver + 1
	if err := putDoc(ctx, s.KV, it, card, store.Cond{Ver: &ver}); err != nil {
		s.log().WarnContext(ctx, "pay: why the case's pay was refused wasn't kept", slog.String("case", l.Case), logerr.Err(err))
	}
}

// endedRefused is that planque canceled the card for its pay's refusal, and handed no pay of it over.
func (c issuedCard) endedRefused() bool {
	return !c.EndedAt.IsZero() && c.Ended == cardEndedRefused && c.PayingAt.IsZero()
}

// signedPayRefusal is planque's word on a pay it refused, as KIFF checks it.
type signedPayRefusal struct {
	Block contract.PayRefused `json:"block"`
	Sig   string              `json:"sig"`
}

// payRefused is the relay's planque/pay_refused: planque's signed word that it refused the pay of g's case under holder before
// anything left, and has canceled the card it had made for it. errOutcomeNotFound where there's no such word, whatever the
// reason: a pay that was handed over, one that may be sent again, a card that couldn't be canceled, another's pay.
func (s *Server) payRefused(ctx context.Context, g *Grant, caseID string, version int, holder string) (signedPayRefusal, error) {
	if s.ChromeSigner == nil || caseID == "" || holder == "" {
		return signedPayRefusal{}, errOutcomeNotFound
	}
	var card issuedCard
	if _, err := getDoc(ctx, s.KV, pkIssuing, skCaseCard(g.Tenant, caseID, version), &card); errors.Is(err, errNotFound) {
		return signedPayRefusal{}, errOutcomeNotFound
	} else if err != nil {
		return signedPayRefusal{}, err
	}
	if !card.endedRefused() || card.Refused == nil || subtle.ConstantTimeCompare([]byte(card.Refused.Holder), []byte(holder)) != 1 {
		return signedPayRefusal{}, errOutcomeNotFound
	}
	said := contract.PayRefused{V: contract.PayRefusedLabel, Tenant: g.Tenant, Case: caseID, Version: version,
		Holder: card.Refused.Holder, Digest: card.Refused.Digest, Code: card.Refused.Code}
	if _, nothing := said.NothingLeft(); !nothing {
		return signedPayRefusal{}, errOutcomeNotFound
	}
	sig, err := stepkey.SignBody(ctx, s.ChromeSigner, contract.PayRefusedLabel, said)
	if err != nil {
		return signedPayRefusal{}, err
	}
	return signedPayRefusal{Block: said, Sig: sig}, nil
}

// refusalCode is the code of a refused call's answer, or "".
func refusalCode(out any) string {
	r, _ := out.(map[string]any)
	sc, _ := r["structuredContent"].(map[string]any)
	code, _ := sc["code"].(string)
	return code
}

// relayPayRefused answers KIFF's ask for that word.
func (s *Server) relayPayRefused(ctx context.Context, g *Grant, params json.RawMessage) (signedPayRefusal, error) {
	var p struct {
		Case    string `json:"case"`
		Version int    `json:"version"`
		Holder  string `json:"holder"`
	}
	if json.Unmarshal(params, &p) != nil {
		return signedPayRefusal{}, errOutcomeNotFound
	}
	return s.payRefused(ctx, g, p.Case, p.Version, p.Holder)
}
