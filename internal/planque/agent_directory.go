package planque

import (
	"net/http"

	"github.com/kiff/planque/internal/webbotauth"
)

// agentDirectory serves the hosted browser's key directory: the agent's
// public keys, each signing the answer over the request's own authority,
// so a copy served elsewhere doesn't verify. None configured, it's not
// found.
func (s *Server) agentDirectory(w http.ResponseWriter, r *http.Request) {
	if s.Agent == nil {
		http.NotFound(w, r)
		return
	}
	body, headers := s.Agent.Directory(webbotauth.Authority("https", r.Host))
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
