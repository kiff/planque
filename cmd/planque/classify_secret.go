package main

import (
	"context"
	"errors"
)

// classifySecret is what signs KIFF's classing (POST /v1/classify, kiff.Client
// ClassifySecret): the event secret, as before, when classifyRef is empty; or,
// on a planque that holds no event secret (no PLANQUE_KIFF_EVENT_SECRET and no
// one secret), classifyRef's {secret}, a key KIFF takes on classify alone. The
// test stack holds no production secret, so this is how it reads KIFF's
// classes. Both is refused: a planque that signs KIFF's events never signs its
// classing with another key.
func classifySecret(classifyRef string, eventSecret func(context.Context) (string, error),
	own func(reference, field string) func(context.Context) (string, error)) (func(context.Context) (string, error), error) {
	if classifyRef == "" {
		return eventSecret, nil
	}
	if eventSecret != nil {
		return nil, errors.New("PLANQUE_KIFF_CLASSIFY_SECRET is for a planque with no KIFF event secret: unset it, or PLANQUE_KIFF_EVENT_SECRET and PLANQUE_SECRET")
	}
	return own(classifyRef, "secret"), nil
}
