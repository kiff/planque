package planque

import "net/http"

// tafs on the web (kiff/tafs web/, served at https://tafs.kiff.dev) opens what
// Needs you hands its person in planque's hosted browser, as the phones and
// computers do: a step's live view and Not now (hands/{hand}/view, /decline)
// and a sign-in's live view (grants/{id}/sign-in); and it reads the account's
// connections (GET grants), as the computers do for Coach's "Taking shape"
// panel. Each is signed by the browser's KIFF device key
// (Planque-Device-Signature), which KIFF checks as any device's: the
// signature is the check, as on every client. A browser may
// read those answers only from that one origin, matched whole: echoed, never
// `*`, never with credentials. The live view itself opens on planque's own
// origin, never inside the page.

// webOrigin is tafs on the web's origin, the only one webCORS answers.
const webOrigin = "https://tafs.kiff.dev"

// webHeaders are the request headers the web's signed calls send.
const webHeaders = "content-type, planque-device-signature"

// webReadHeaders are the request headers the web's signed read sends: its
// signature, and the zone planque's words give times in.
const webReadHeaders = "planque-device-signature, x-time-zone"

// allowWeb says a browser may read the answer, when the request comes from
// tafs on the web's origin. It reports whether it did.
func allowWeb(w http.ResponseWriter, r *http.Request) bool {
	w.Header().Add("Vary", "Origin")
	if r.Header.Get("Origin") != webOrigin {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", webOrigin)
	return true
}

// webCORS lets the web read h's answers, refusals included.
func webCORS(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		allowWeb(w, r)
		h(w, r)
	}
}

// webPreflight answers the browser's preflight for one of the web's routes:
// POST only, with its JSON body and signature. Another origin, or a preflight
// for another method, gets no CORS headers, so the browser stops it.
func webPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Access-Control-Request-Method") == http.MethodPost && allowWeb(w, r) {
		w.Header().Set("Access-Control-Allow-Methods", http.MethodPost)
		w.Header().Set("Access-Control-Allow-Headers", webHeaders)
		w.Header().Set("Access-Control-Max-Age", "600")
	}
	w.WriteHeader(http.StatusNoContent)
}

// webReadPreflight answers the browser's preflight for the web's one read, the
// account's connections: GET only, with its signature. Another origin, or a
// preflight for another method, gets no CORS headers, so the browser stops it.
func webReadPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Access-Control-Request-Method") == http.MethodGet && allowWeb(w, r) {
		w.Header().Set("Access-Control-Allow-Methods", http.MethodGet)
		w.Header().Set("Access-Control-Allow-Headers", webReadHeaders)
		w.Header().Set("Access-Control-Max-Age", "600")
	}
	w.WriteHeader(http.StatusNoContent)
}
