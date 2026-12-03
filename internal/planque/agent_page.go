package planque

import (
	"html/template"
	"net/http"
	"strconv"

	"github.com/kiff/planque/internal/webbotauth"
)

// agentPage is the hosted browser's public page at the agent origin (the
// CDN sends its "/" here): who runs it, how it behaves, how to recognise and
// block it, and whom to write to. Each line is true of the code as it is;
// a rule goes on the page only once planque enforces it.
var agentPage = template.Must(template.New("agent").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<title>KIFF's agent</title>
<style>
:root{color-scheme:light dark;--fg:#1d1d1f;--bg:#fff;--muted:#555}
@media (prefers-color-scheme:dark){:root{--fg:#ececec;--bg:#111;--muted:#aaa}}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.55 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:42rem;margin:0 auto;padding:2.5rem 1rem 3rem}
h1{font-size:1.6rem;margin:0 0 1rem}h2{font-size:1.1rem;margin:2rem 0 .5rem}
code{font-family:ui-monospace,SFMono-Regular,Menlo,monospace;font-size:.92em;overflow-wrap:anywhere}
ul{padding-left:1.25rem}li{margin:.3rem 0}a{color:inherit}
</style></head><body><main>
<h1>KIFF's agent</h1>
<p>This page describes the hosted browser of tafs, made by Kiff Agents OÜ (Estonia). It visits a site only for a person who uses tafs and has allowed that site, and only to do what that person asked: it opens and reads pages, and takes the steps they asked for there, such as a search. People sign in to their own accounts themselves. The agent never reads a password or what they type there.</p>
<h2>How it behaves</h2>
<ul>
<li>One page at a time on a site, at least a second apart.</li>
<li>It obeys robots.txt for <code>{{.Name}}</code>, including its Crawl-delay. A site that asks for more than {{.MaxDelay}} seconds between pages is treated as closed to it.</li>
<li>It never solves or gets around a CAPTCHA or other bot check. It stops and tells the person.</li>
<li>It doesn't hide what it is.</li>
</ul>
<h2>How to recognise it</h2>
<p>Its User-Agent ends in <code>{{.Token}} (+{{.Origin}})</code>. Its page and frame requests are signed with Web Bot Auth (RFC 9421), with its keys at <code>{{.Directory}}</code>. A page's web workers send unsigned requests; it never signs anything falsely.</p>
<h2>How to block it</h2>
<p>In robots.txt: <code>User-agent: {{.Name}}</code> then <code>Disallow: /</code>. Or add a rule on its signature in your bot settings.</p>
<h2>When someone uses tafs in their own Chrome</h2>
<p>A person can also let tafs act in their own Chrome, where they are signed in as themselves. Every request that the tab tafs works in makes itself carries a <code>User-Agent</code> header of Chrome's own followed by <code>{{.UserToken}} (+{{.Origin}})</code>. Only that header says it: the page's <code>navigator.userAgent</code> and Chrome's client hints stay Chrome's own, and what a site's service or shared workers send isn't the tab's and doesn't carry it. The person's other tabs are unchanged. These requests aren't signed.</p>
<ul>
<li>Before each page there, including one reached by a link or a redirect, tafs reads the site's robots.txt for <code>{{.UserName}}</code> and doesn't go on to a page it disallows. If robots.txt answers with a server error, asks to slow down or doesn't answer, it doesn't open the page for now. A site with no robots.txt allows every page.</li>
<li>It never solves or gets around a CAPTCHA or other bot check. It stops and tells the person, who can carry on themselves.</li>
</ul>
<p>In robots.txt: <code>User-agent: {{.UserName}}</code> then <code>Disallow: /</code>, and tafs goes to no page on your site in someone's Chrome.</p>
<h2>Contact</h2>
<p><a href="mailto:support@kiff.dev">support@kiff.dev</a>. Security reports: <a href="mailto:security@kiff.dev">security@kiff.dev</a>.</p>
</main></body></html>
`))

// agentInfo serves the agent's public page, with its token, origin and
// longest honoured crawl-delay as configured. None configured, it's not
// found.
func (s *Server) agentInfo(w http.ResponseWriter, r *http.Request) {
	if s.Agent == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "max-age=300")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	_ = agentPage.Execute(w, map[string]string{
		"Name":      agentName,
		"Token":     webbotauth.AgentToken,
		"Origin":    s.Agent.Agent,
		"Directory": s.Agent.Agent + webbotauth.DirectoryPath,
		"MaxDelay":  strconv.Itoa(agentMaxCrawlDelaySeconds),
		"UserName":  userAgentToken,
		"UserToken": userAgentToken + "/" + userAgentVersion,
	})
}

// userAgentVersion is the version in the owner's Chrome's User-Agent token,
// KIFF-User/1, as the extension sends it on a run's tab (tafs chrome/).
const userAgentVersion = "1"

// agentName is the agent's name as robots.txt groups name it.
const agentName = "KIFF-agent"

// agentMaxCrawlDelaySeconds is the longest crawl-delay the hosted browser
// honours (internal/browserworker MaxCrawlDelay); a test keeps them equal.
const agentMaxCrawlDelaySeconds = 60
