package connector

import "testing"

// realTool is a tool as a managed app's catalog serves it, with what a call to
// it can do that its name doesn't say.
type realTool struct{ toolkit, slug, does string }

// realToolsUnderAnotherName are real tools from the managed apps' catalogs
// (deploy/guides/generated) that move money, send, publish or let someone
// outside the account in, or take out or overwrite what's already there, with
// a name that says none of it.
var realToolsUnderAnotherName = []realTool{
	{"stripe", "STRIPE_CREATE_SUBSCRIPTION", "bills the customer's saved card"},
	{"stripe", "STRIPE_CREATE_CUSTOMER_SUBSCRIPTION", "bills the customer's saved card"},
	{"stripe", "STRIPE_CREATE_SUBSCRIPTION_SCHEDULE", "bills on a schedule"},
	{"stripe", "STRIPE_UPDATE_SUBSCRIPTION", "changes what is billed, and with which card"},
	{"stripe", "STRIPE_CREATE_CUSTOMER_BALANCE_TRANSACTION", "credits or debits by its amount"},
	{"shopify", "SHOPIFY_CREATE_ORDER_TRANSACTION", "captures or refunds, by its kind"},
	{"outlook", "OUTLOOK_CREATE_MAIL_FOLDER_MESSAGE_RULE", "a rule can forward or redirect every later mail"},
	{"gmail", "GMAIL_CREATE_FILTER", "a filter can trash every mail it matches"},
	{"github", "GITHUB_CREATE_A_DEPLOY_KEY", "a key with lasting access to the repository"},
	{"github", "GITHUB_CREATE_A_REGISTRATION_TOKEN_FOR_A_REPOSITORY", "a runner that takes the repository's jobs"},
	{"github", "GITHUB_CREATE_OR_UPDATE_A_REPOSITORY_SECRET", "replaces a secret the repository's jobs use"},
	{"supabase", "SUPABASE_UPDATE_DATABASE_PASSWORD", "locks out every app that uses the old one"},
	{"clickup", "CLICKUP_ADD_GUEST_TO_FOLDER", "lets a guest in"},
	{"linkedin", "LINKEDIN_CREATE_LINKED_IN_POST", "publishes"},
	{"reddit", "REDDIT_CREATE_REDDIT_POST", "publishes"},
	{"github", "GITHUB_CREATE_A_GITHUB_PAGES_DEPLOYMENT", "publishes a site"},
	{"discordbot", "DISCORDBOT_CREATE_MESSAGE", "sends to a channel"},
	{"gmail", "GMAIL_UPDATE_VACATION_SETTINGS", "replies on its own to every mail that arrives, under the account's name"},
	{"hubspot", "HUBSPOT_ARCHIVE_CONTACTS", "takes many contacts out of the account at once"},
	{"hubspot", "HUBSPOT_ARCHIVE_BATCH_OF_OBJECTS", "takes many records out of the account at once"},
	{"googlesheets", "GOOGLESHEETS_FIND_REPLACE", "overwrites every matching cell"},
	{"dropbox", "DROPBOX_RESTORE_FILE", "replaces a file's content with an older revision"},
	{"dropbox", "DROPBOX_MOVE_BATCH", "can move many files out of the folders they're shared in"},
}

// A call that moves money, sends, publishes, lets someone in, or takes out or
// overwrites what's there is held on the managed route, whatever the tool is
// named: never served as a plain write.
func TestRealToolsThatActUnderAnotherNameAreHeld(t *testing.T) {
	// The package's TestMain turns the hold off for the older tests.
	old := HoldClasses
	defer func() { HoldClasses = old }()
	HoldClasses = true
	for _, rt := range realToolsUnderAnotherName {
		tool := Tool{Toolkit: rt.toolkit, Slug: rt.slug}
		if _, held := Held(tool); !held {
			t.Errorf("%s %s (%s): %s, served", rt.toolkit, rt.slug, rt.does, Classify(tool))
		}
	}
}
