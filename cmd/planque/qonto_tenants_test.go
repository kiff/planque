package main

import "testing"

// Qonto is available only to the accounts PLANQUE_FULL_SCOPES names: "all",
// meant for every account's scopes, never opens Qonto to every account.
func TestQontoIsTheNamedFullScopeAccountsOnly(t *testing.T) {
	if got := namedTenants(tenantsOrAll("tenants:tnt_owner")); len(got) != 1 || !got["tnt_owner"] {
		t.Fatalf("named: %v", got)
	}
	for _, v := range []string{"all", "", "nonsense"} {
		if got := namedTenants(tenantsOrAll(v)); len(got) != 0 {
			t.Fatalf("%q opened Qonto to %v", v, got)
		}
	}
}
