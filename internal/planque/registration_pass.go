package planque

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/kiff/planque/internal/logerr"
	"github.com/kiff/planque/internal/store"
)

// A grant's tools are told to KIFF again when what planque tells it changes (kiffRegistration). Its own calls and its own
// read do it, but a call that KIFF holds or refuses never reaches planque, and a grant nobody opens is never read: those
// would stay as KIFF had them. So planque's own pass tells each, where nobody waits: once for each version, every grant
// on the table, in pages, keeping its place between runs, through the same few slots every refresh takes
// (registrationSlots). A person's list of connections only reads.

// registrationPassItem is where the pass keeps its place.
var registrationPassItem = store.Item{PK: "KIFFREGPASS", SK: "-"}

// registrationPass is the pass's place: the version it tells, the page it's on, whether a grant was left this time round
// the table, and whether it's done.
type registrationPass struct {
	Version string `json:"version"`
	Cursor  string `json:"cursor,omitempty"`
	Again   bool   `json:"again,omitempty"`
	Done    bool   `json:"done,omitempty"`
	// Rounds is how many rounds of the table this version has taken; a round after one that left a grant waits for
	// NextRound, when a retry is due, so a grant that never can be told costs one round in each registrationRetry.
	Rounds    int       `json:"rounds,omitempty"`
	NextRound time.Time `json:"next_round,omitzero"`
}

// passWithin bounds one run of the pass, beside the rest of the five-minute sweep; passPage is how many records it reads
// at once.
const (
	passWithin = 20 * time.Second
	passPage   = 100
	// passRounds is the most rounds of the table one version takes: what's left then waits for its own call or read.
	passRounds = 8
	// passLast is the most a refresh begun just before the pass's end can take, and the write of its place after it.
	passLast = registrationTimeout + registrationRecordTimeout + 2*time.Second
)

// passRegistrations tells KIFF, within passWithin, the grants whose registration is older than kiffRegistration, from
// where the last run stopped. A grant it can't tell now (no slot free, a retry not due, a failure) is passed and counted,
// so one that keeps failing holds up no other, and the pass goes round the table again until a whole round leaves none:
// then it's done for that version, and a run reads nothing but its place. A grant told already costs one read of its stamp.
func (s *Server) passRegistrations(ctx context.Context) {
	if s.KIFF == nil {
		return
	}
	var at registrationPass
	if _, err := getDoc(ctx, s.KV, registrationPassItem.PK, registrationPassItem.SK, &at); err != nil && !errors.Is(err, errNotFound) {
		s.log().WarnContext(ctx, "registration pass: its place not read", logerr.Err(err))
		return
	}
	if at.Version != kiffRegistration {
		at = registrationPass{Version: kiffRegistration}
	}
	if at.Done || (at.Cursor == "" && s.now().Before(at.NextRound)) {
		return
	}
	// Within passWithin, and done before the run's own end: a refresh under way runs on past it (passLast), and the
	// place is kept after each page, so a run cut short loses no more than the page it was in.
	end := time.Now().Add(passWithin)
	if d, ok := ctx.Deadline(); ok && d.Add(-passLast).Before(end) {
		end = d.Add(-passLast)
	}
	if !time.Now().Before(end) {
		s.log().WarnContext(ctx, "registration pass: no time left in this run", slog.String("version", at.Version))
		return
	}
	ctx, cancel := context.WithDeadline(ctx, end)
	defer cancel()
	keep := func() {
		if err := putDoc(context.WithoutCancel(ctx), s.KV, registrationPassItem, at, store.Cond{}); err != nil {
			s.log().WarnContext(ctx, "registration pass: its place not kept", logerr.Err(err))
		}
	}
	read, left := 0, 0
	for ctx.Err() == nil {
		items, next, err := s.KV.ScanPage(ctx, "GRANT#", at.Cursor, passPage)
		if err != nil {
			s.log().WarnContext(ctx, "registration pass: a page not read", logerr.Err(err))
			break
		}
		for _, it := range items {
			var seen Grant
			if json.Unmarshal(it.Doc, &seen) != nil || seen.ID == "" || seen.Tenant == "" || seen.Status != StatusConnected {
				continue
			}
			// The page is what the table held a moment ago: the grant is read again as it stands, and ended if its
			// time is out, as any read of it does, before KIFF is told of it.
			g, err := s.loadRecord(ctx, seen.Tenant, seen.ID)
			if err != nil {
				if !errors.Is(err, errNotFound) {
					left++
				}
				continue
			}
			if ended, err := s.expire(ctx, g); err != nil || ended || g.Status != StatusConnected {
				if err != nil {
					left++
				}
				continue
			}
			read++
			if s.refreshRegistration(ctx, g) {
				left++
			}
		}
		if ctx.Err() != nil {
			// Out of time inside a page: the next run reads it again.
			break
		}
		at.Cursor, at.Again = next, at.Again || left > 0
		if next == "" {
			at.Rounds++
			at.Done = !at.Again || at.Rounds >= passRounds
			if at.Again && at.Done {
				s.log().WarnContext(ctx, "registration pass: grants left after its last round", slog.String("version", at.Version),
					slog.Int("rounds", at.Rounds))
			}
			at.Again, at.NextRound = false, s.now().Add(registrationRetry)
			keep()
			break
		}
		keep()
	}
	s.log().InfoContext(ctx, "registration pass", slog.String("version", at.Version), slog.Int("connected", read),
		slog.Int("left", left), slog.Bool("done", at.Done))
}

// toldAgain tells KIFF of a connection that's connected again, by a new sign-in or a new key: its tools stood as KIFF had
// them when it was signed out, and the pass of this version may be done, coming round to no connection that's left. Told
// now where it can be (refreshRegistration, which tells nothing when its stamp is current); where it can't, the pass goes
// round the table again for it, so its first call isn't the first to find what KIFF doesn't know.
func (s *Server) toldAgain(ctx context.Context, g *Grant) {
	if !s.refreshRegistration(ctx, g) {
		return
	}
	s.passAgain(ctx)
}

// passAgain has the pass of this version go round the table once more: from the start where it was done, and once more after
// the round under way where it isn't, since its place may be past the connection already. A run of the pass under way keeps
// its own place over this one when it ends a page: then the connection's next call or read tells KIFF, as before the pass,
// and a fixed value it carries goes as before, unsigned and logged (pinsTaken).
func (s *Server) passAgain(ctx context.Context) {
	var at registrationPass
	if _, err := getDoc(ctx, s.KV, registrationPassItem.PK, registrationPassItem.SK, &at); err != nil {
		if !errors.Is(err, errNotFound) {
			s.log().WarnContext(ctx, "registration pass: its place not read", logerr.Err(err))
		}
		return
	}
	switch {
	case at.Version != kiffRegistration:
		return
	case at.Done:
		at = registrationPass{Version: at.Version}
	case at.Again:
		return
	default:
		at.Again = true
	}
	if err := putDoc(context.WithoutCancel(ctx), s.KV, registrationPassItem, at, store.Cond{}); err != nil {
		s.log().WarnContext(ctx, "registration pass: its place not kept", logerr.Err(err))
		return
	}
	s.log().InfoContext(ctx, "registration pass: round again, for a connection connected again", slog.String("version", at.Version))
}
