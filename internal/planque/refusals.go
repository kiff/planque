package planque

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

// refusalsLogged logs each refusal of a connection request: the route, the
// entry when the path names one, the status and planque's words, as the
// person's Coach reads them. A taf's failed step then has its reason in
// planque's log too. A 500 is left to fail, which logs its cause. Only
// planque's own answer is logged, never the request's body: it can carry a
// key.
func (s *Server) refusalsLogged(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rec := &answerKept{ResponseWriter: w}
		h(rec, r)
		if rec.status < 400 || rec.status == http.StatusInternalServerError {
			return
		}
		var got struct {
			Error string `json:"error"`
			Code  string `json:"code"`
			Field string `json:"field"`
			Shape string `json:"shape"`
		}
		unread := json.Unmarshal(rec.body.Bytes(), &got) != nil
		attrs := []any{slog.String("path", loggedPath(r.URL.Path)), slog.Int("status", rec.status), slog.String("error", cut(got.Error, loggedReason))}
		if unread {
			attrs = append(attrs, slog.Bool("answer_unread", true)) // never a refusal logged as if it had no reason
		}
		if entry := r.PathValue("entry"); entry != "" {
			attrs = append(attrs, slog.String("entry", entry))
		}
		if got.Code != "" {
			attrs = append(attrs, slog.String("code", got.Code))
		}
		// The field the refusal names (tools, amount_argument): a request's
		// own field name, never a value, so one log read says what Coach
		// was told to fix.
		if got.Field != "" && toolName.MatchString(strings.ReplaceAll(got.Field, ".", "_")) {
			attrs = append(attrs, slog.String("field", got.Field))
		}
		if got.Shape != "" {
			attrs = append(attrs, slog.String("shape", got.Shape))
		}
		s.log().WarnContext(r.Context(), "connection refused", attrs...)
	}
}

// loggedReason is how much of a refusal's words one log line holds. It's the
// words that are cut, never the answer they're read from: an answer cut short
// is no JSON, and its reason, its code and its field are lost with it.
const loggedReason = 2 << 10

// answerKept passes an answer on and keeps its status, and a refusal's body
// to log: planque's own answer, which it has just written whole.
type answerKept struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (a *answerKept) WriteHeader(status int) {
	if a.status == 0 {
		a.status = status
	}
	a.ResponseWriter.WriteHeader(status)
}

func (a *answerKept) Write(b []byte) (int, error) {
	if a.status == 0 {
		a.status = http.StatusOK
	}
	if a.status >= 400 {
		a.body.Write(b)
	}
	return a.ResponseWriter.Write(b)
}

// refusalsLoggedSigned is refusalsLogged for a handler behind a device's
// signature (signed): its refusals are logged as a request's are, after the
// signature checked.
func (s *Server) refusalsLoggedSigned(h func(http.ResponseWriter, *http.Request, signedRequest)) func(http.ResponseWriter, *http.Request, signedRequest) {
	return func(w http.ResponseWriter, r *http.Request, sr signedRequest) {
		s.refusalsLogged(func(w http.ResponseWriter, r *http.Request) { h(w, r, sr) })(w, r)
	}
}
