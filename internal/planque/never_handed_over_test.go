package planque

import "testing"

// Invariant: a field that lets whoever holds it act never reaches a taf, wherever in an answer it stands
// Category: exfiltration
// Attack: a read brings a payment's client_secret with expand, or a task's share token beside its own address
// Refused: both are out of the answer, and the rest of it is as it came
func TestAFieldThatLetsItsHolderActIsNeverHandedOver(t *testing.T) {
	const failed = `{"data":{"id":"in_1","total":4200,"last_finalization_error":{"code":"x","payment_intent":{"id":"pi_1","client_secret":"pi_1_secret_AbC"}},"confirmation_secret":{"client_secret":"pi_2_secret_DeF","type":"payment_intent"}}}`
	noLinkSurvives(t, "stripe", failed, []string{"in_1", "4200", "pi_1", "payment_intent"}, []string{"secret_AbC", "secret_DeF"}, "STRIPE_GET_INVOICES_INVOICE", "STRIPE_LIST_INVOICES", "STRIPE_GET_CUSTOMERS_CUSTOMER")
	const task = `{"data":{"tasks":[{"id":"9hx","name":"Sprint","url":"https://app.clickup.com/t/9hx","sharing":{"public":true,"token":"h-9hx-qwerty"}}]}}`
	noLinkSurvives(t, "clickup", task, []string{"9hx", "Sprint", "https://app.clickup.com/t/9hx", `"public":true`}, []string{"h-9hx-qwerty"}, "CLICKUP_GET_TASK", "CLICKUP_GET_TASKS", "CLICKUP_GET_FILTERED_TEAM_TASKS")
	// Another app's token is its own: a page's, a card's.
	noLinkSurvives(t, "an_app", `{"token":"page two"}`, []string{"page two"}, nil, "AN_APP_LIST")
}
