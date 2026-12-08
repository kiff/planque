package planque

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/kiff/planque/internal/store"
)

// The account's export also carries, for whoever may export the account,
// what planque did for each connection (its operation records) and the
// pictures it keeps of acting steps in the owner's Chrome.
//
//   - An operation record says when, which tool, how it ended and what became
//     of a hand-over: never the call's arguments, and never the vendor's
//     answer, which is sealed and gone after a day.
//   - The pictures can't ride in one answer (a month of them is hundreds of
//     megabytes), and a device signature is good for one request. So the
//     signed export lists them and mints a picture token: a random value
//     planque keeps, hashed, under the account, with the steps it lists and
//     its end. It reads those pictures only, one GET each, until its end.
//     It's never in a URL and never logged; anything it doesn't cover answers
//     404, as a step that doesn't exist does. The account's erasure deletes
//     it with the rest of the account's records.

// The most one export carries; variables only so a test can reach them.
var (
	// exportOpsMax is the most operation records one export carries, the
	// newest; past it, operations_truncated says so.
	exportOpsMax = 10000
	// exportPicturesMax is the most pictures one export lists, the newest,
	// so the token's list stays one small record; past it,
	// pictures_truncated says so.
	exportPicturesMax = 5000
)

const (
	// pictureTokenFor is how long a picture token reads.
	pictureTokenFor = 15 * time.Minute
	// PictureTokenHeader carries a picture token.
	PictureTokenHeader = "Planque-Export-Token"
	// pictureTokenMax bounds a token's length as read.
	pictureTokenMax = 64
)

func skPictureToken(hash string) string { return "EXPORTPICS#" + hash }

// pictureToken is a kept picture token: what it may read, until when, and
// who asked for it.
type pictureToken struct {
	Tenant  string    `json:"tenant"`
	Subject string    `json:"subject"`
	Steps   []string  `json:"steps"`
	Until   time.Time `json:"until"`
}

// exportOp is one operation record as the export gives it.
type exportOp struct {
	Grant     string       `json:"grant"`
	Op        string       `json:"op"`
	Tool      string       `json:"tool"`
	State     string       `json:"state"`
	Decision  string       `json:"decision,omitempty"`
	StartedAt time.Time    `json:"started_at"`
	Hand      *handOutcome `json:"hand,omitempty"`
}

// exportPicture is one kept picture as the export lists it, without its
// bytes.
type exportPicture struct {
	Step    string    `json:"step"`
	Grant   string    `json:"grant"`
	Run     string    `json:"run"`
	TakenAt time.Time `json:"taken_at"`
	SHA256  string    `json:"sha256"`
	Bytes   int       `json:"bytes"`
	// Hosted marks a picture the hosted browser took (a JPEG), not the
	// owner's Chrome.
	Hosted bool `json:"hosted,omitempty"`
}

// exportOperations is the account's operation records, newest first, at most
// exportOpsMax, and whether there were more.
func (s *Server) exportOperations(ctx context.Context, tenant string) ([]exportOp, bool, error) {
	items, err := s.KV.Query(ctx, tenantPK(tenant), "OP#")
	if err != nil {
		return nil, false, err
	}
	ops := make([]exportOp, 0, len(items))
	for _, it := range items {
		grant, op, ok := strings.Cut(strings.TrimPrefix(it.SK, "OP#"), "#")
		var o operation
		if !ok || json.Unmarshal(it.Doc, &o) != nil {
			continue
		}
		ops = append(ops, exportOp{Grant: grant, Op: op, Tool: o.Tool, State: o.State, Decision: o.Decision, StartedAt: o.StartedAt, Hand: o.Hand})
	}
	slices.SortStableFunc(ops, func(a, b exportOp) int { return b.StartedAt.Compare(a.StartedAt) })
	if len(ops) > exportOpsMax {
		return ops[:exportOpsMax], true, nil
	}
	return ops, false, nil
}

// exportPictures lists the account's readable pictures, oldest first, the
// newest exportPicturesMax at most, and mints the token that reads them, for
// subject. No pictures, no token.
func (s *Server) exportPictures(ctx context.Context, tenant, subject string) (pics []exportPicture, token string, until time.Time, truncated bool, err error) {
	pics = []exportPicture{}
	if !s.ChromeScreenshots && !s.HostedScreenshots {
		return pics, "", time.Time{}, false, nil
	}
	items, err := s.KV.Query(ctx, tenantPK(tenant), "CHROMESHOT#")
	if err != nil {
		return nil, "", time.Time{}, false, err
	}
	readable := map[[2]string]bool{}
	for _, it := range items {
		var shot chromeShot
		if json.Unmarshal(it.Doc, &shot) != nil || shot.Step == "" || s.now().Sub(shot.At) > chromeShotKept {
			continue
		}
		k := [2]string{shot.Chrome, shot.Grant}
		ok, seen := readable[k]
		if !seen {
			if ok, err = s.shotReadable(ctx, tenant, shot); err != nil {
				return nil, "", time.Time{}, false, err
			}
			readable[k] = ok
		}
		if ok {
			pics = append(pics, exportPicture{Step: shot.Step, Grant: shot.Grant, Run: shot.Run, TakenAt: shot.At, SHA256: shot.SHA256, Bytes: shot.Bytes, Hosted: shot.Hosted})
		}
	}
	slices.SortStableFunc(pics, func(a, b exportPicture) int { return a.TakenAt.Compare(b.TakenAt) })
	if len(pics) > exportPicturesMax {
		pics, truncated = pics[len(pics)-exportPicturesMax:], true
	}
	if len(pics) == 0 {
		return pics, "", time.Time{}, false, nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, "", time.Time{}, false, err
	}
	token = base64.RawURLEncoding.EncodeToString(raw)
	until = s.now().UTC().Add(pictureTokenFor)
	steps := make([]string, len(pics))
	for i, p := range pics {
		steps[i] = p.Step
	}
	item := store.Item{PK: tenantPK(tenant), SK: skPictureToken(pictureTokenHash(token)), TTL: until.Add(time.Minute).Unix()}
	if err := putDoc(ctx, s.KV, item, pictureToken{Tenant: tenant, Subject: subject, Steps: steps, Until: until}, store.Cond{NotExists: true}); err != nil {
		return nil, "", time.Time{}, false, err
	}
	return pics, token, until, truncated, nil
}

func pictureTokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// exportPicture is GET /v1/accounts/{tenant}/export/pictures/{step}, one
// picture the account's export listed, read with its picture token in
// PictureTokenHeader: {step, run, grant, taken_at, sha256, image}, as the
// owner's own read gives it. A missing, unknown or ended token, another
// account's, or a step it doesn't list all answer the same 404.
func (s *Server) exportPicture(w http.ResponseWriter, r *http.Request) {
	none := func() { writeErr(w, http.StatusNotFound, "no such picture") }
	tenant, step := r.PathValue("tenant"), r.PathValue("step")
	token := r.Header.Get(PictureTokenHeader)
	if (!s.ChromeScreenshots && !s.HostedScreenshots) || token == "" || len(token) > pictureTokenMax {
		none()
		return
	}
	var pt pictureToken
	if _, err := getDoc(r.Context(), s.KV, tenantPK(tenant), skPictureToken(pictureTokenHash(token)), &pt); err != nil {
		if !errors.Is(err, errNotFound) {
			s.fail(w, r, err)
			return
		}
		none()
		return
	}
	if pt.Tenant != tenant || !s.now().Before(pt.Until) || !slices.Contains(pt.Steps, step) {
		none()
		return
	}
	shot, img, found, err := s.openShot(r.Context(), tenant, step)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !found {
		none()
		return
	}
	writeShot(w, shot, img)
}
