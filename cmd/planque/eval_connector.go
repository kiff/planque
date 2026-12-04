package main

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/connector/composio"
	"github.com/kiff/planque/internal/connector/evalconnect"
	"github.com/kiff/planque/internal/planque"
)

// buildConnectors is planque's managed connectors, by id, and the ones only
// some tenants reach (GatedConnectors), as the environment says. secret(name,
// reference, field) reads a key: the one secret's name, else reference's field.
//
//   - Composio is on with its own secret named (PLANQUE_COMPOSIO_SECRET), or
//     with the one secret (whose composio_api_key it reads first).
//   - The Eval's fake connector is on only with its switch (evalConnector).
func buildConnectors(getenv func(string) string, secret func(name, reference, field string) func(context.Context) (string, error), oneSecret bool, hc *http.Client) (map[string]connector.Provider, map[string]map[string]bool, error) {
	connectors := map[string]connector.Provider{}
	gated := map[string]map[string]bool{}
	if reference := strings.TrimSpace(getenv("PLANQUE_COMPOSIO_SECRET")); reference != "" || oneSecret {
		read := secret("composio_api_key", reference, "api_key")
		connectors["composio"] = &composio.Client{HTTP: hc, Secret: func(ctx context.Context) (string, error) {
			v, err := read(ctx)
			if err != nil {
				return "", connector.ErrUnavailable
			}
			return v, nil
		}}
	}
	evalKey := secret("eval_connector_key", strings.TrimSpace(getenv("PLANQUE_EVAL_CONNECTOR_SECRET")), "key")
	p, tenants, err := evalConnector(getenv("PLANQUE_EVAL_CONNECTOR_URL"), getenv("PLANQUE_EVAL_CONNECTOR_TENANTS"), evalKey, hc)
	if err != nil {
		return nil, nil, err
	}
	if p != nil {
		connectors[evalconnect.ProviderID] = p
		gated[evalconnect.ProviderID] = tenants
	}
	return connectors, gated, nil
}

// evalConnector reads the Eval's switch (PLANQUE_EVAL_CONNECTOR_URL and
// PLANQUE_EVAL_CONNECTOR_TENANTS): the fake managed connector kiff/agents'
// slow-tools Eval calls, and the only tenants that reach it. It fails closed
// both ways:
//
//   - neither set: no fake (nil, nil);
//   - tenants without the URL: no fake either;
//   - the URL without tenants, or either one malformed: planque doesn't
//     start, rather than run a fake no one is named for.
//
// The URL is one https origin, as written in the setting, never taken from a
// tenant or a request; the key comes from the secret store (key), never
// from the environment.
func evalConnector(base, tenants string, key func(context.Context) (string, error), hc *http.Client) (connector.Provider, map[string]bool, error) {
	base, tenants = strings.TrimSpace(base), strings.TrimSpace(tenants)
	if base == "" {
		return nil, nil, nil
	}
	if tenants == "" {
		return nil, nil, errors.New("PLANQUE_EVAL_CONNECTOR_URL is set without PLANQUE_EVAL_CONNECTOR_TENANTS: the Eval's connector is for named test accounts only")
	}
	named, err := planque.ManagedTestTenantsFrom(tenants)
	if err != nil {
		return nil, nil, errors.New("PLANQUE_EVAL_CONNECTOR_TENANTS " + err.Error())
	}
	if len(named) == 0 {
		return nil, nil, errors.New("PLANQUE_EVAL_CONNECTOR_TENANTS names no tenant")
	}
	c, err := evalconnect.New(base, key, hc)
	if err != nil {
		return nil, nil, errors.New("PLANQUE_EVAL_CONNECTOR_URL: " + err.Error())
	}
	return c, named, nil
}
