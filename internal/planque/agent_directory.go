package planque

import (
	"net/http"
	"net/url"

	"github.com/kiff/planque/internal/webbotauth"
)

// agentDirectory serves the hosted browser's key directory: the agent's
// public keys, each signing the answer over the agent origin's authority,
// the one a verifier fetched it from, so a copy served elsewhere doesn't
// verify. Not the request's Host: behind the CDN, planque is reached at its
// function's own address, which no verifier ever asks. None configured,
// it's not found.
func (s *Server) agentDirectory(w http.ResponseWriter, r *http.Request) {
	if s.Agent == nil {
		http.NotFound(w, r)
		return
	}
	origin, err := url.Parse(s.Agent.Agent)
	if err != nil || origin.Host == "" {
		http.NotFound(w, r)
		return
	}
	body, headers := s.Agent.Directory(webbotauth.Authority(origin.Scheme, origin.Host))
	for k, v := range headers {
		w.Header().Set(k, v)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}
