package permit

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"
	"time"
)

// An account deleted from KIFF's dashboard, not the app: KIFF's server tells
// planque to halt it at once, to resume it on a restore inside the grace
// window, and to erase it once the window has ended. Each call carries KIFF's
// signed step for one step on one account, signed with the permit key under a
// typ no permit has, so neither is ever taken for the other.

const (
	deletionStepTyp = "kiff-deletion-step+jwt"
	// deletionStepLifetime is the longest exp-iat a step may have.
	deletionStepLifetime = 60 * time.Second
)

// The steps KIFF signs.
const (
	StepHalt   = "halt"
	StepResume = "resume"
	StepErase  = "erase"
)

// DeletionStep is the step a call must carry: the account, the step and the
// receiver it names (planque's own address, never the Host the caller sent).
type DeletionStep struct {
	Tenant, Step, Audience string
}

// ErrDeletionStep refuses a step that isn't KIFF's, isn't live, or names
// another account, step or receiver.
var ErrDeletionStep = errors.New("this is not KIFF's signed step for that account")

// VerifyDeletionStep checks that token is KIFF's live step want, and returns
// its id (jti) for the log.
func (v *Verifier) VerifyDeletionStep(ctx context.Context, token string, want DeletionStep) (string, error) {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return "", ErrDeletionStep
	}
	var h header
	if !decodePart(parts[0], &h) || h.Typ != deletionStepTyp || h.Alg != alg || h.Kid == "" {
		return "", ErrDeletionStep
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", ErrDeletionStep
	}
	key, err := v.Keys.Key(ctx, h.Kid)
	if err != nil || !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), sig) {
		return "", ErrDeletionStep
	}
	var c struct {
		Iss    string `json:"iss"`
		Aud    string `json:"aud"`
		Iat    *int64 `json:"iat"`
		Exp    *int64 `json:"exp"`
		Jti    string `json:"jti"`
		Tenant string `json:"tenant"`
		Step   string `json:"step"`
	}
	if !decodePart(parts[1], &c) || c.Iat == nil || c.Exp == nil || c.Jti == "" || c.Iss != v.Issuer {
		return "", ErrDeletionStep
	}
	if want.Audience == "" || c.Aud != want.Audience || want.Tenant == "" || c.Tenant != want.Tenant || c.Step != want.Step {
		return "", ErrDeletionStep
	}
	iat, exp, now := time.Unix(*c.Iat, 0), time.Unix(*c.Exp, 0), v.now()
	if exp.Sub(iat) > deletionStepLifetime || exp.Before(iat) || iat.After(now.Add(Tolerance)) || !now.Before(exp.Add(Tolerance)) {
		return "", ErrDeletionStep
	}
	return c.Jti, nil
}
