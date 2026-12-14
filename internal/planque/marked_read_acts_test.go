package planque

import (
	"testing"

	"github.com/kiff/planque/internal/connector"
)

// markedReadActs: a tool whose name starts with an act that isn't in
// connector's verb lists (forward, cancel, reset, untrash, request, join,
// leave, dismiss, end, lock, unlock, resend, make, unstack) is a read on
// planque whenever the provider marks it read-only, since a noun-first name
// with no write verb follows the mark. Each of these does something: it
// sends, cancels, resets, restores, joins, leaves or asks for a code. KIFF
// holds every one at irreversible or higher with the same mark. planque's
// rule says a provider that tags a write read-only gets a write; on an
// account without KIFF's mark, none of these is sent as a read.
func markedReadActs(t *testing.T, app, slug string) {
	t.Helper()
	tool := connector.Tool{Toolkit: app, Slug: slug, ReadOnly: true}
	if !(&Server{}).managedUnproved("ten", &tool) {
		t.Errorf("%s marked read-only is sent as a read on an account without KIFF's mark", slug)
	}
}

func TestAshbyCancelSequenceMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "ashby", "ASHBY_CANCEL_SEQUENCE")
}

func TestBexioCancelInvoiceMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "bexio", "BEXIO_CANCEL_INVOICE")
}

func TestBitbucketRequestPullRequestChangesMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "bitbucket", "BITBUCKET_REQUEST_PULL_REQUEST_CHANGES")
}

func TestCalRequestEmailVerificationCodeMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "cal", "CAL_REQUEST_EMAIL_VERIFICATION_CODE")
}

func TestDiscordbotJoinThreadMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "discordbot", "DISCORDBOT_JOIN_THREAD")
}

func TestDiscordbotLeaveGuildMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "discordbot", "DISCORDBOT_LEAVE_GUILD")
}

func TestDiscordbotLeaveThreadMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "discordbot", "DISCORDBOT_LEAVE_THREAD")
}

func TestDropboxResendSecondaryEmailVerificationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "dropbox", "DROPBOX_RESEND_SECONDARY_EMAIL_VERIFICATION")
}

func TestGithubCancelGithubPagesDeploymentMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_CANCEL_GITHUB_PAGES_DEPLOYMENT")
}

func TestGithubCancelSponsorshipMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_CANCEL_SPONSORSHIP")
}

func TestGithubCopilotCancelCopilotSeatAssignmentForTeamsMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_COPILOT_CANCEL_COPILOT_SEAT_ASSIGNMENT_FOR_TEAMS")
}

func TestGithubCopilotCancelCopilotSeatAssignmentForUsersMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_COPILOT_CANCEL_COPILOT_SEAT_ASSIGNMENT_FOR_USERS")
}

func TestGithubDismissAReviewForAPullRequestMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_DISMISS_A_REVIEW_FOR_A_PULL_REQUEST")
}

func TestGithubIssuesDismissSuggestionMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_ISSUES_DISMISS_SUGGESTION")
}

func TestGithubLockAnIssueMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_LOCK_AN_ISSUE")
}

func TestGithubOrgsCancelInvitationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_ORGS_CANCEL_INVITATION")
}

func TestGithubPullsRequestCopilotCodeReviewMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_PULLS_REQUEST_COPILOT_CODE_REVIEW")
}

func TestGithubPullRequestStacksUnstackMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_PULL_REQUEST_STACKS_UNSTACK")
}

func TestGithubRequestAGithubPagesBuildMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_REQUEST_A_GITHUB_PAGES_BUILD")
}

func TestGithubRequestReviewersMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_REQUEST_REVIEWERS")
}

func TestGithubRequestReviewersForAPullRequestMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_REQUEST_REVIEWERS_FOR_A_PULL_REQUEST")
}

func TestGithubResetATokenMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_RESET_A_TOKEN")
}

func TestGithubUnlockAnIssueMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_UNLOCK_AN_ISSUE")
}

func TestGithubUnlockOrganizationRepositoryMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_UNLOCK_ORGANIZATION_REPOSITORY")
}

func TestGithubUnlockUserRepositoryMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "github", "GITHUB_UNLOCK_USER_REPOSITORY")
}

func TestGmailForwardMessageMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "gmail", "GMAIL_FORWARD_MESSAGE")
}

func TestGmailUntrashMessageMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "gmail", "GMAIL_UNTRASH_MESSAGE")
}

func TestGmailUntrashThreadMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "gmail", "GMAIL_UNTRASH_THREAD")
}

func TestGoogledriveUntrashFileMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "googledrive", "GOOGLEDRIVE_UNTRASH_FILE")
}

func TestGooglesuperEndActiveConferenceMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "googlesuper", "GOOGLESUPER_END_ACTIVE_CONFERENCE")
}

func TestGooglesuperEndExperimentMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "googlesuper", "GOOGLESUPER_END_EXPERIMENT")
}

func TestGooglesuperForwardMessageMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "googlesuper", "GOOGLESUPER_FORWARD_MESSAGE")
}

func TestGooglesuperUntrashFileMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "googlesuper", "GOOGLESUPER_UNTRASH_FILE")
}

func TestGooglesuperUntrashMessageMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "googlesuper", "GOOGLESUPER_UNTRASH_MESSAGE")
}

func TestGooglesuperUntrashThreadMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "googlesuper", "GOOGLESUPER_UNTRASH_THREAD")
}

func TestOutlookDismissCalendarEventReminderMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_DISMISS_CALENDAR_EVENT_REMINDER")
}

func TestOutlookDismissEventReminderMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_DISMISS_EVENT_REMINDER")
}

func TestOutlookDismissEventReminderFromGroupMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_DISMISS_EVENT_REMINDER_FROM_GROUP")
}

func TestOutlookDismissUserEventReminderMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_DISMISS_USER_EVENT_REMINDER")
}

func TestOutlookForwardMessageMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_FORWARD_MESSAGE")
}

func TestPipedriveCancelRecurringSubscriptionMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "pipedrive", "PIPEDRIVE_CANCEL_RECURRING_SUBSCRIPTION")
}

func TestPipedriveRequestAuthorizationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "pipedrive", "PIPEDRIVE_REQUEST_AUTHORIZATION")
}

func TestSalesforceRequestChatterGroupMembershipMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "salesforce", "SALESFORCE_REQUEST_CHATTER_GROUP_MEMBERSHIP")
}

func TestSalesforceResetSelfServiceUserPasswordMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "salesforce", "SALESFORCE_RESET_SELF_SERVICE_USER_PASSWORD")
}

func TestSevdeskCancelInvoiceMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "sevdesk", "SEVDESK_CANCEL_INVOICE")
}

func TestSevdeskResetInvoiceToOpenMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "sevdesk", "SEVDESK_RESET_INVOICE_TO_OPEN")
}

func TestSevdeskResetVoucherStateMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "sevdesk", "SEVDESK_RESET_VOUCHER_STATE")
}

func TestShopifyCancelAppSubscriptionMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "shopify", "SHOPIFY_CANCEL_APP_SUBSCRIPTION")
}

func TestShopifyCancelFulfillmentMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "shopify", "SHOPIFY_CANCEL_FULFILLMENT")
}

func TestShopifyCancelFulfillmentOrderMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "shopify", "SHOPIFY_CANCEL_FULFILLMENT_ORDER")
}

func TestShopifyCancelOrderMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "shopify", "SHOPIFY_CANCEL_ORDER")
}

func TestSlackEndCallMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slack", "SLACK_END_CALL")
}

func TestSlackEndDndMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slack", "SLACK_END_DND")
}

func TestSlackJoinAnExistingConversationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slack", "SLACK_JOIN_AN_EXISTING_CONVERSATION")
}

func TestSlackLeaveAConversationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slack", "SLACK_LEAVE_A_CONVERSATION")
}

func TestSlackLeaveConversationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slack", "SLACK_LEAVE_CONVERSATION")
}

func TestSlackResetUserSessionsMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slack", "SLACK_RESET_USER_SESSIONS")
}

func TestSlackbotEndCallMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slackbot", "SLACKBOT_END_CALL")
}

func TestSlackbotJoinAnExistingConversationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slackbot", "SLACKBOT_JOIN_AN_EXISTING_CONVERSATION")
}

func TestSlackbotLeaveConversationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "slackbot", "SLACKBOT_LEAVE_CONVERSATION")
}

func TestStripeCancelQuoteMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "stripe", "STRIPE_CANCEL_QUOTE")
}

func TestStripeCancelSetupIntentMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "stripe", "STRIPE_CANCEL_SETUP_INTENT")
}

func TestStripeCancelSubscriptionMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "stripe", "STRIPE_CANCEL_SUBSCRIPTION")
}

func TestStripeCancelTerminalReaderActionMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "stripe", "STRIPE_CANCEL_TERMINAL_READER_ACTION")
}

func TestSupabaseCancelProjectRestorationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "supabase", "SUPABASE_CANCEL_PROJECT_RESTORATION")
}

func TestSupabaseResetDatabaseBranchMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "supabase", "SUPABASE_RESET_DATABASE_BRANCH")
}

func TestWhatsappRequestPreverifiedNumberCodeMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "whatsapp", "WHATSAPP_REQUEST_PREVERIFIED_NUMBER_CODE")
}

func TestWhatsappRequestSolutionDeactivationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "whatsapp", "WHATSAPP_REQUEST_SOLUTION_DEACTIVATION")
}

func TestWhatsappRequestVerificationCodeMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "whatsapp", "WHATSAPP_REQUEST_VERIFICATION_CODE")
}

func TestZendeskMakeEndUserIdentityPrimaryMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "zendesk", "ZENDESK_MAKE_END_USER_IDENTITY_PRIMARY")
}

func TestZendeskRequestEndUserVerificationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "zendesk", "ZENDESK_REQUEST_END_USER_VERIFICATION")
}

func TestZendeskRequestUserVerificationMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "zendesk", "ZENDESK_REQUEST_USER_VERIFICATION")
}

func TestOutlookCancelCalendarEventMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_CANCEL_CALENDAR_EVENT")
}

func TestOutlookCancelCalendarGroupCalendarEventMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_CANCEL_CALENDAR_GROUP_CALENDAR_EVENT")
}

func TestOutlookCancelEventMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_CANCEL_EVENT")
}

func TestOutlookForwardUserCalendarEventMarkedReadOnlyIsntSentAsARead(t *testing.T) {
	markedReadActs(t, "outlook", "OUTLOOK_FORWARD_USER_CALENDAR_EVENT")
}
