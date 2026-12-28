package browser

// A step that sends a form is held twice at the worker: the form's hold lets
// on only the very request its read's form would send, and the send fence
// lets no send on at all. A person's yes to that step is told to both, so the
// one request they approved goes on that one yes.

// FormYesContract is the worker contract whose step takes a FormYes. An older
// worker isn't sent one, and holds the form's send as it always did.
const FormYesContract = 13

// FormYes says that the call's person approved what this step's form sends,
// as they were shown it. planque alone says it, beside the step and never in
// it: no call can. The worker still reads the form itself, and holds the send
// where the form isn't one the yes can stand for (browserworker/formyes.go).
type FormYes struct {
	// Named are the refs of the fields this call itself typed or chose in: a
	// field of the form that an earlier call filled isn't in what the person
	// was shown of this one, so the send is held.
	Named []string `json:"named,omitempty"`
}
