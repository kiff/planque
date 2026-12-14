package planque

import "testing"

// Zoho CRM's variables answer each value unmasked; Zoho's reference says they "can also serve
// as reusable authentication parameters in APIs". KIFF's pinned rows don't hold the list, so on
// an account without KIFF's mark planque must.
func TestAZohoCRMVariablesListIsHeldWithoutKIFFsMark(t *testing.T) {
	heldWithoutKIFFsMark(t, "zoho", "ZOHO_LIST_VARIABLES", "variables that can hold authentication parameters")
}
