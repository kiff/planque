package planque

import "testing"

// Each of these answers a live credential: a leaked secret's literal, or an
// access or refresh token. planque holds each where KIFF asks, until KIFF's
// pinned rows hold them (kiff/cloud's credential rows for batch 63).
func TestCredentialAnswersGoOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "github",
		"GITHUB_LIST_SECRET_SCANNING_ALERTS_FOR_A_REPOSITORY",
		"GITHUB_SECRET_SCANNING_GET_ALERT",
		"GITHUB_SECRET_SCANNING_LIST_ALERTS_FOR_ORG",
		"GITHUB_CREATE_A_REGISTRATION_TOKEN_FOR_A_REPOSITORY")
	heldOnlyWhereKIFFAsks(t, "cal",
		"CAL_REFRESH_OAUTH_TOKEN_FOR_CLIENT_ID",
		"CAL_FORCE_REFRESH_USER_OAUTH_CLIENT",
		"CAL_FETCH_PROVIDER_ACCESS_TOKEN")
	heldOnlyWhereKIFFAsks(t, "supabase",
		"SUPABASE_EXCHANGE_OAUTH_TOKEN",
		"SUPABASE_GET_PROJECT_API_KEY")
}
