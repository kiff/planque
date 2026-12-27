package planque

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/kiff/cloud/contract"
	"github.com/kiff/planque/internal/connector"
	"github.com/kiff/planque/internal/logerr"
)

// mailboxSignIns are the apps, by the provider's name, whose sign-in is to the mailbox itself, so the address that names its
// account is one the mailbox receives on. Outlook isn't one: Microsoft lets somebody sign in with an address that belongs to
// another mailbox, and gives that one as the account's.
var mailboxSignIns = map[string]bool{"gmail": true}

// mailbox is where the mail of the person whose sign-in it is is known to arrive, or "": what they said themselves, or else the
// sign-in's own mailbox.
func (g *Grant) mailbox() string { return cmp.Or(g.ReceivesAt, g.signInsMailbox()) }

// signInsMailbox is an address that g's own mailbox is known to receive on, or "". What names an account is the name somebody
// signs in with, and it says where their mail goes only for an app whose sign-in is to the mailbox.
func (g *Grant) signInsMailbox() string {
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
		return strings.EqualFold(a, g.mailbox()) || strings.EqualFold(a, g.signInsMailbox()) || slices.ContainsFunc(*wrote, func(w string) bool { return strings.EqualFold(a, w) })
	}
	var wrong faults
	for _, t := range tools {
		for _, field := range g.recipientsOf(t) {
			if slices.ContainsFunc(recipientsFixed(t.Fixed, field), func(a string) bool { return !known(a) }) {
				wrong.add(&toolRefusal{Code: refRecipientNotSaid, Tool: t.Tool, Field: field, Want: "an address alone, one that the person wrote or picked in this chat",
					Msg: t.Tool + "'s " + field + " is fixed to an address that the person neither wrote nor picked in this chat. " + whereToAsk(g)})
			}
		}
	}
	return wrong.refusal()
}

// recipientsOf are the fields that say who gets what t sends, none where it isn't a mail tool.
func (g *Grant) recipientsOf(t ToolRequest) []string {
	mail, _ := g.mailTool(t.Tool)
	return slices.Concat(mail.To, mail.Cc, mail.Bcc)
}

// theirsUnsaid refuses an address called the person's own that isn't one of those they wrote or picked. That it's theirs, and not
// a colleague's, is the agent's reading of what they said: it's kept only with their approval of a tool fixed to it.
func theirsUnsaid(theirs string, wrote *[]string) *toolRefusal {
	if theirs == "" || wrote != nil && contract.PlainAddress(theirs) && slices.ContainsFunc(*wrote, func(w string) bool { return strings.EqualFold(theirs, w) }) {
		return nil
	}
	return &toolRefusal{Code: refRecipientNotSaid, Field: "theirs", Want: "the one address of person_wrote that the person said is where their own mail arrives, or nothing",
		Msg: "theirs names an address that the person neither wrote nor picked in this chat"}
}

// keepWhereTheirMailArrives keeps the address that was asked for as the person's own (SaidTheirs), now that g's tools are approved:
// for this connection and for each other one on the same sign-in, so that nobody asks them for it again. Only the yes of the person
// whose sign-in it is counts, and only over a tool that's fixed to that address, since then it stood on what they approved.
func (s *Server) keepWhereTheirMailArrives(ctx context.Context, g *Grant) {
	theirs := g.SaidTheirs
	g.SaidTheirs = ""
	fixed := func(t ToolRequest) bool {
		return slices.ContainsFunc(g.recipientsOf(t), func(field string) bool {
			return slices.ContainsFunc(recipientsFixed(t.Fixed, field), func(a string) bool { return strings.EqualFold(a, theirs) })
		})
	}
	if theirs == "" || g.Connector == nil || g.Approval == nil || g.Approval.Subject == "" || g.Approval.Subject != g.signedInBy() ||
		!slices.ContainsFunc(g.Request.Tools, fixed) || theirs == g.ReceivesAt {
		return
	}
	g.ReceivesAt = theirs
	if err := s.receivesAtElsewhere(ctx, g, theirs); err != nil {
		s.log().WarnContext(ctx, "where a person's mail arrives wasn't kept for each other connection of theirs: it's asked again there", slog.String("grant", g.ID), logerr.Err(err))
	}
}

// receivesAtElsewhere keeps at, or "" for none, on each other connection on g's sign-in: the address goes with the sign-in, and a
// connection made with it later takes it from the one it's made from.
func (s *Server) receivesAtElsewhere(ctx context.Context, g *Grant, at string) error {
	items, err := s.KV.Query(ctx, tenantPK(g.Tenant), "GRANT#")
	if err != nil {
		return err
	}
	// Asked of the list and again of the record: a sign-in made anew in between is another one, and takes nothing.
	takes := func(o *Grant) bool { return o.ID != g.ID && sameSignIn(o, g) && o.ReceivesAt != at }
	for _, it := range items {
		var seen Grant
		if json.Unmarshal(it.Doc, &seen) != nil || !takes(&seen) {
			continue
		}
		o, lerr := s.loadGrant(ctx, g.Tenant, seen.ID) // read again, for its version
		if lerr == nil && takes(o) {
			o.ReceivesAt = at
			lerr = s.saveGrant(ctx, o)
		}
		err = errors.Join(err, lerr)
	}
	return err
}

// forgetWhereTheirMailArrives takes away the address that a person said is theirs (ReceivesAt), on every connection on this
// sign-in, so that they're asked again. Whoever may decline what waits on the connection may ask it (withdrawTools): it takes
// away and never adds, and a tool that's fixed to the address stays as its person approved it.
func (s *Server) forgetWhereTheirMailArrives(w http.ResponseWriter, r *http.Request) {
	tenant := r.PathValue("tenant")
	me, err := s.agentKey(r, tenant)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.loadGrant(r.Context(), tenant, r.PathValue("id"))
	if errors.Is(err, errNotFound) {
		writeErr(w, http.StatusNotFound, "no such grant")
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !saysNo(me) && !mayAct(me, g) {
		writeErr(w, http.StatusForbidden, "only the agent that may set this grant's tools, or a person who connects this account's tools, in their own session, may have the address forgotten")
		return
	}
	if err = s.receivesAtElsewhere(r.Context(), g, ""); err == nil {
		g.ReceivesAt, g.SaidTheirs = "", ""
		err = s.saveGrant(r.Context(), g)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// unsaidWhoItReaches refuses each of tools, asked on g, that sends mail, is fixed to nobody and comes with no reason in open,
// where the person gave an address in the chat. One sentence with one address in it gave a card for that address alone, and
// then a card for anyone: whichever the person meant, the agent says it. No reason is judged here, since the agent has read
// the person and planque hasn't. gave says that there is an address, and never which: the agent's own program has it.
func unsaidWhoItReaches(g *Grant, tools []ToolRequest, gave bool, open map[string]string) *toolRefusal {
	if !gave || g.Connector == nil {
		return nil
	}
	var wrong faults
	for _, t := range tools {
		mail, ok := g.mailTool(t.Tool)
		if !ok || mail.Draft || strings.TrimSpace(open[t.Tool]) != "" ||
			slices.ContainsFunc(mail.To, func(field string) bool { return len(recipientsFixed(t.Fixed, field)) > 0 }) {
			continue
		}
		wrong.add(&toolRefusal{Code: refRecipientOpenUnsaid, Tool: t.Tool, Field: mail.To[0], Want: "the address that the person gave, or the reason in open_to",
			Msg: t.Tool + " may write to anyone, and the person gave an address in this chat. If their job writes to that address alone, fix " + mail.To[0] +
				" to it. If it writes to others too, leave it open and say why in open_to, by the tool's name. Ask the person nothing for this"})
	}
	return wrong.refusal()
}

// openAsServed is open by the names that the catalog lists its tools by, as the request's own tools are read.
func openAsServed(toolkit string, open map[string]string) map[string]string {
	served := map[string]string{}
	for tool, why := range open {
		served[connectorToolName(toolkit, tool)] = why
	}
	return served
}

// mailTool is the mail tool that g serves as tool. Its definition is among those just read for a request, or, once that's asked for,
// among those it's approved with.
func (g *Grant) mailTool(tool string) (contract.MailTool, bool) {
	defs := g.Connector.Tools
	if g.Request.Connector != nil {
		defs = slices.Concat(defs, g.Request.Connector.Tools)
	}
	if i := slices.IndexFunc(defs, func(d connector.Tool) bool { return d.Alias() == tool }); i >= 0 {
		tool = defs[i].Slug
	}
	return contract.MailToolNamed(tool)
}

// besideTheName is what a person reads beside an account's name, where it's offered as the address a mail goes to. It says
// only what isn't known: a provider's name for an account may be how its person signs in, or an address that takes no mail.
const besideTheName = "tafs can't tell whether mail sent to this address reaches you. Pick it only if your mail arrives there."

// whereToAsk is how an agent gets the address: from its person. It names none, since a refusal's words go to planque's log: the
// connection's view has the account's name and the mailbox.
func whereToAsk(g *Grant) string {
	if g.mailbox() != "" {
		return "To the person themselves it may go to this connection's mailbox, as its view says it. For anybody else, ask the person which address it should go to, with whatever else you still have to ask, and fix the one they give"
	}
	words := "Ask the person which address it should go to, with whatever else you still have to ask, and fix the one they give: an account's name says how they sign in, and may not be where their mail arrives"
	if contract.PlainAddress(accountLabel(g)) {
		words += ". This connection's account_name may be one of the choices, with these words beside it, in the person's own language: \"" + besideTheName + "\""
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
