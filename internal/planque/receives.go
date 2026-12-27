package planque

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/connector"
)

// mailboxSignIns are the apps, by the provider's name, whose sign-in is to the mailbox itself, so the address that names its
// account is one the mailbox receives on. Outlook isn't one: Microsoft lets somebody sign in with an address that belongs to
// another mailbox, and gives that one as the account's.
var mailboxSignIns = map[string]bool{"gmail": true}

// mailbox is an address that g's own mailbox is known to receive on, or "". What names an account is the name somebody signs
// in with, and it says where their mail goes only for an app whose sign-in is to the mailbox.
func (g *Grant) mailbox() string {
	if g.Request.Connector == nil || !mailboxSignIns[strings.ToLower(g.Request.Connector.Toolkit)] {
		return ""
	}
	if name := accountLabel(g); contract.PlainAddress(name) {
		return name
	}
	return ""
}

// sentWhereNobodySaid refuses each of tools, asked on g, that's fixed to send mail to an address its person didn't give.
// wrote are the addresses that the agent's own program found in what the person wrote or picked, never what a model says of
// them; nil where it doesn't say, and then nothing is refused. The mailbox's own address needs no saying. Sent on a guess, a
// mail to its own person goes to another mailbox, and nobody is told.
func sentWhereNobodySaid(g *Grant, tools []ToolRequest, wrote *[]string) *toolRefusal {
	if wrote == nil || g.Connector == nil {
		return nil
	}
	known := func(a string) bool {
		return strings.EqualFold(a, g.mailbox()) || slices.ContainsFunc(*wrote, func(w string) bool { return strings.EqualFold(a, w) })
	}
	var wrong faults
	for _, t := range tools {
		slug := t.Tool
		if i := slices.IndexFunc(g.Connector.Tools, func(d connector.Tool) bool { return d.Alias() == t.Tool }); i >= 0 {
			slug = g.Connector.Tools[i].Slug
		}
		mail, ok := contract.MailToolNamed(slug)
		if !ok {
			continue
		}
		for _, field := range slices.Concat(mail.To, mail.Cc, mail.Bcc) {
			if slices.ContainsFunc(recipientsFixed(t.Fixed, field), func(a string) bool { return !known(a) }) {
				wrong.add(&toolRefusal{Code: refRecipientNotSaid, Tool: t.Tool, Field: field, Want: "an address alone, one that the person wrote or picked in this chat",
					Msg: t.Tool + "'s " + field + " is fixed to an address that the person neither wrote nor picked in this chat. " + whereToAsk(g)})
			}
		}
	}
	return wrong.refusal()
}

// whereToAsk is how an agent gets the address: from its person. It names none, since a refusal's words go to planque's log: the
// connection's view has the account's name and the mailbox.
func whereToAsk(g *Grant) string {
	if g.mailbox() != "" {
		return "To the person themselves it may go to this connection's mailbox, as its view says it. For anybody else, ask the person which address it should go to, with whatever else you still have to ask, and fix the one they give"
	}
	words := "Ask the person which address it should go to, with whatever else you still have to ask, and fix the one they give: an account's name says how they sign in, and not where their mail arrives"
	if contract.PlainAddress(accountLabel(g)) {
		words += ". This connection's account_name may be one of the choices"
	}
	return words
}

// recipientsFixed is everything a recipient's field is fixed to, one or a list of them, at the field itself or under it.
// What can't be read as addresses is given as it stands, and is nobody's.
func recipientsFixed(fixed map[string]json.RawMessage, field string) []string {
	var all []string
	for path, v := range fixed {
		if top, _, _ := strings.Cut(path, "."); top != field {
			continue
		}
		var one string
		var more []string
		switch {
		case json.Unmarshal(v, &one) == nil:
			more = []string{one}
		case json.Unmarshal(v, &more) != nil:
			more = []string{string(v)}
		}
		all = append(all, more...)
	}
	return slices.DeleteFunc(all, func(a string) bool { return strings.TrimSpace(a) == "" })
}
