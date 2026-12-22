package planque

import (
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"html/template"
	"net/http"
	"net/url"

	"github.com/kiff/planque/internal/words"
)

// The pages a person's browser ends a sign-in on, in tafs' look: they come
// from tafs and go back to it, so each says whose it is and has the way back.

// view is what one page shows, every line already in the person's language.
type view struct {
	Lang, Dir, Title, Message string
	Mascot                    template.URL
	Open, Hint, Foot          string
	// Link is where Open tafs goes; empty, the page has no button.
	Link template.URL
	// Try follows Link once at load.
	Try bool
}

// page is a page in lang: a title and a line, both already in it, and the way
// back to tafs. Its link is planque's own PLANQUE_APP_RETURN with nothing
// added: no code, no account and no grant.
func (s *Server) page(w http.ResponseWriter, lang string, status int, title, msg string) {
	s.pageWith(w, lang, status, title, msg, needsYouPic)
}

// pageWith is page with its picture: the success one only where the sign-in
// went through.
func (s *Server) pageWith(w http.ResponseWriter, lang string, status int, title, msg string, pic template.URL) {
	l := words.For(lang)
	v := view{Lang: lang, Title: title, Message: msg, Mascot: pic, Open: l.OpenTafs}
	if u, err := url.Parse(s.AppReturn); err == nil && u.Scheme != "" {
		v.Link = template.URL(u.String())
	}
	// These two lines say where to start again themselves.
	if title == l.NotConnected && msg != l.LinkUsedStartAgain && msg != l.LinkUnknown {
		v.Hint = l.StartAgainInTafs
	}
	v.write(w, status)
}

// returnToApp hands a finished sign-in's return link u, which carries its
// one-use code, to the owner's app. An iPhone's or iPad's approval (a) gets a
// redirect, which its browser session (ASWebAuthenticationSession) catches.
// Any other device's, or one whose platform isn't known, gets a page that
// tries the app's link once at load and keeps an Open tafs button for the
// same link. A redirect with no click behind it is dropped by the browser
// (Chrome on Windows, 17 Nov; Chrome on Android, 28 Nov); a page's own try
// has the browser ask the person, or open the app.
//
// Either way the link is in this one answer only (planque keeps the code's
// hash), never cached and never sent onward. The vendor's code is spent, so a
// reload shows no link, and the link confirms nothing without the approving
// device's signature.
func (s *Server) returnToApp(w http.ResponseWriter, r *http.Request, lang string, l words.Lines, a *Approval, app string, u *url.URL) {
	if a != nil && a.Platform != "android" && phonePlatforms[a.Platform] {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		http.Redirect(w, r, u.String(), http.StatusFound)
		return
	}
	// u is planque's own PLANQUE_APP_RETURN with the code added, never a
	// caller's: its scheme (tafs:) is let through as is.
	view{Lang: lang, Title: l.SignedIn, Message: l.SignedInOpen(app), Mascot: successPic,
		Open: l.OpenTafs, Hint: l.BrowserMayAsk, Link: template.URL(u.String()), Try: true}.write(w, http.StatusOK)
}

func (v view) write(w http.ResponseWriter, status int) {
	v.Dir, v.Foot = words.Dir(v.Lang), words.For(v.Lang).MadeByKIFF
	csp := "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	if v.Try {
		csp += "; script-src '" + openScriptHash + "'"
	}
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", csp)
	w.WriteHeader(status)
	_ = pageTmpl.Execute(w, struct {
		view
		Mark template.URL
	}{v, markPic})
}

//go:embed pagepics/*.png
var pagePics embed.FS

// The pictures travel in the page itself, so it asks no other server for one.
var successPic, needsYouPic, markPic = pagePic("success"), pagePic("needs-you"), pagePic("mark")

func pagePic(name string) template.URL {
	b, err := pagePics.ReadFile("pagepics/" + name + ".png")
	if err != nil {
		panic(err)
	}
	return template.URL("data:image/png;base64," + base64.StdEncoding.EncodeToString(b))
}

// openScript follows the page's own button once at load: where the browser
// lets a page open an app, or asks the person, that's enough; where it
// doesn't, the button stays. It reads nothing but the button's link.
const openScript = `location.href=document.getElementById("open").href;`

// openScriptHash is openScript's CSP hash, so the page runs it and nothing else.
var openScriptHash = func() string {
	sum := sha256.Sum256([]byte(openScript))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}()

var pageTmpl = template.Must(template.New("p").Parse(`<!doctype html><html lang="{{.Lang}}" dir="{{.Dir}}"><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><meta name="color-scheme" content="light dark"><title>{{.Title}} · tafs</title><link rel="icon" href="{{.Mark}}">
<style>:root{--bg:#FBF7EE;--panel:#fff;--ink:#1B1726;--soft:#4F4A5E;--line:#1B17261a}
@media(prefers-color-scheme:dark){:root{--bg:#141311;--panel:#1F1E1B;--ink:#F2EFE9;--soft:#A8A49C;--line:#F2EFE91f}}
*{box-sizing:border-box}body{margin:0;min-height:100vh;display:flex;flex-direction:column;gap:24px;padding:28px 22px;background:var(--bg);color:var(--ink);font:17px/1.5 -apple-system,"Segoe UI",system-ui,sans-serif}
.brand{display:flex;align-items:center;gap:10px;font-weight:700;font-size:22px}.brand img{width:36px;height:36px}
main{margin:auto;width:100%;max-width:460px;background:var(--panel);border:1px solid var(--line);border-radius:24px;padding:28px 32px 30px;text-align:center;overflow-wrap:anywhere}
main img{height:112px}h1{font-size:28px;line-height:1.2;margin:10px 0 8px}p{margin:0;color:var(--soft)}
a{display:block;margin-top:22px;padding:15px;border-radius:14px;color:#fff;font-weight:600;text-decoration:none;background:linear-gradient(90deg,#B35C00,#E8003A 50%,#2A64F5)}
a:focus-visible{outline:3px solid var(--ink);outline-offset:3px}.hint{font-size:14px;margin-top:12px}footer{text-align:center;font-size:13px;color:var(--soft)}</style>
<div class="brand"><img src="{{.Mark}}" alt="">tafs</div>
<main><img src="{{.Mascot}}" alt=""><h1>{{.Title}}</h1><p>{{.Message}}</p>{{if .Link}}<a id="open" href="{{.Link}}">{{.Open}}</a>{{end}}{{if .Hint}}<p class="hint">{{.Hint}}</p>{{end}}</main>
<footer>{{.Foot}} · kiff.dev</footer>{{if .Try}}<script>` + openScript + `</script>{{end}}`))
