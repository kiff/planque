package browserworker

import (
	"testing"

	"github.com/kiff/planque/internal/payjob"
)

// Every step a payment can end at before anything is clicked is a word
// planque keeps and answers (payjob.Ended): a step added here and not
// there would be dropped on its way to KIFF.
func TestEveryStepIsOnTheEndedList(t *testing.T) {
	for step := range stepSentences {
		if !payjob.Ended[step] {
			t.Errorf("%s isn't on payjob.Ended", step)
		}
	}
	for word := range payjob.Ended {
		if _, ok := stepSentences[word]; !ok && word != "card_unread" && word != "card_not_this_case" {
			t.Errorf("%s is on payjob.Ended but isn't a step", word)
		}
	}
}
