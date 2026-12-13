package planque

import "testing"

// Supabase's auth config read answers the project's OAuth client secrets,
// SMTP password, SMS provider tokens and hook secrets, and its pgsodium
// config read answers the root encryption key (Supabase's management API
// spec). Each hands out a credential, so it goes only where KIFF asks.
func TestASupabaseSecretConfigReadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "supabase", "SUPABASE_GETS_PROJECT_S_AUTH_CONFIG", "SUPABASE_BETA_GET_PROJECT_PGSODIUM_CONFIG")
}
