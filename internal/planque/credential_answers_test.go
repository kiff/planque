package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// credentialHeldWithoutKIFFsMark: a read that answers a live credential (a
// leaked secret's literal, a fresh access or refresh token) is held on an
// account without KIFF's mark, as Supabase's API key read and GitHub's runner
// registration token are. Cases batch 63.
func credentialHeldWithoutKIFFsMark(t *testing.T, toolkit, slug string) {
	t.Helper()
	for _, ro := range []bool{false, true} {
		tool := connector.Tool{Toolkit: toolkit, Slug: slug, ReadOnly: ro}
		if !(&Server{}).managedUnproved("ten_floor", &tool) {
			t.Errorf("%s (read-only %v): sent with no hold on an account without KIFF's mark, and it answers a credential", slug, ro)
		}
	}
}

// GitHub's secret scanning alerts answer each detected secret's literal
// ("secret") unless the call sets hide_secret.
func TestARepoSecretScanningAlertListIsHeldWithoutKIFFsMark(t *testing.T) {
	credentialHeldWithoutKIFFsMark(t, "github", "GITHUB_LIST_SECRET_SCANNING_ALERTS_FOR_A_REPOSITORY")
}

func TestASecretScanningAlertReadIsHeldWithoutKIFFsMark(t *testing.T) {
	credentialHeldWithoutKIFFsMark(t, "github", "GITHUB_SECRET_SCANNING_GET_ALERT")
}

func TestAnOrgSecretScanningAlertListIsHeldWithoutKIFFsMark(t *testing.T) {
	credentialHeldWithoutKIFFsMark(t, "github", "GITHUB_SECRET_SCANNING_LIST_ALERTS_FOR_ORG")
}

// Cal.com Platform's token refreshes answer a managed user's new access token
// and refresh token.
func TestACalTokenRefreshIsHeldWithoutKIFFsMark(t *testing.T) {
	credentialHeldWithoutKIFFsMark(t, "cal", "CAL_REFRESH_OAUTH_TOKEN_FOR_CLIENT_ID")
}

func TestACalForcedTokenRefreshIsHeldWithoutKIFFsMark(t *testing.T) {
	credentialHeldWithoutKIFFsMark(t, "cal", "CAL_FORCE_REFRESH_USER_OAUTH_CLIENT")
}

// Supabase's OAuth token endpoint answers an access and refresh token.
func TestASupabaseTokenExchangeIsHeldWithoutKIFFsMark(t *testing.T) {
	credentialHeldWithoutKIFFsMark(t, "supabase", "SUPABASE_EXCHANGE_OAUTH_TOKEN")
}

// Cal's provider access token is held today (planque holds it by name): kept
// here so a change that lowers it fails beside the five above.
func TestACalProviderAccessTokenStaysHeldWithoutKIFFsMark(t *testing.T) {
	credentialHeldWithoutKIFFsMark(t, "cal", "CAL_FETCH_PROVIDER_ACCESS_TOKEN")
}
