package planque

import "context"

// StepPictures says whether a paired Chrome keeps a picture of each step
// that acts (ChromeRecord): its pairing person turned step pictures on, and
// no admin turned them off for every Chrome on the account. tafs cloud holds
// both, the Chrome's choice and the admin's off. Until planque reads them
// from there, it says no, so no Chrome step is pictured, whatever the grant.
type StepPictures struct {
	// read answers in the tests; nothing sets it in production yet.
	read func(ctx context.Context, tenant, chrome string) bool
}

// On is whether chrome, paired to tenant, keeps step pictures now. Nil, or
// with nothing to read them from, it says no.
func (p *StepPictures) On(ctx context.Context, tenant, chrome string) bool {
	if p == nil || p.read == nil || chrome == "" {
		return false
	}
	return p.read(ctx, tenant, chrome)
}
