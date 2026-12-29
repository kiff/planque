package browserworker

import (
	"net/url"
	"strings"
	"unicode/utf8"
)

// What a call typed of a person's details leaves the browser only for where it
// was typed, or for the host the step's form names. The send fence holds every
// request that posts or carries a body; a GET goes on, and a GET can carry a
// value too: an image's address, a beacon's, a script's fetch, a redirect. So
// each value a step fills into a person's detail, or into any field of a form
// that holds one, is kept with the origin of the page it was typed on
// (typedOn; planque says which by the read, browser.TypedFree), and a step that
// names a form that says its host alone adds that host for what was typed on
// its page (sendsTo). While the fence is armed, a request of any method whose
// address carries a kept value to any other origin is failed before it leaves,
// and the step answers it as a held send. A value shorter than typedAnywhere
// counts only as a whole value of the query or a whole segment of the path, as
// written or URL-encoded once or twice, so "Paris" typed as a city leaves
// paris-skyline.jpg alone; a longer one counts anywhere in the address.
//
// A search box, or a field of a form the read can say ahead, is free: what's
// typed there is the site's to send where its page does.
//
// The limit: a value a script encodes otherwise, or sends a part of, isn't
// seen here. What bounds that is the browser's proxy, which reaches only the
// session's sites and page hosts.
type typedValue struct {
	value string
	to    map[string]bool
}

// typedMost is how many values a session keeps; past it a step that types a
// new one is refused, so a value held is never let go while its session lives.
// typedLeast is the fewest characters a value is kept with: one shorter
// stands in too many an address by chance.
// typedAnywhere is the length from which a value counts anywhere in an address.
const (
	typedMost     = 256
	typedLeast    = 3
	typedAnywhere = 10
)

// typedOn keeps value as typed on a page of origin. It says false, keeping
// nothing, when the session holds as many values as it may and this one is
// new, or the page's origin can't be read, so there's nowhere to hold it to:
// the step mustn't type it unheld.
func (f *sendFence) typedOn(value, origin string) bool {
	value = strings.ToLower(strings.TrimSpace(value))
	switch {
	case utf8.RuneCountInString(value) < typedLeast:
		return true
	case origin == "":
		return false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.typed {
		if t.value == value {
			t.to[origin] = true
			return true
		}
	}
	if len(f.typed) >= typedMost {
		return false
	}
	f.typed = append(f.typed, &typedValue{value: value, to: map[string]bool{origin: true}})
	return true
}

// sendsTo lets the values typed on a page of from go to origin as well: a
// step named a form of that page that sends there. A value typed on another
// site earlier in the session stays where it was typed.
func (f *sendFence) sendsTo(origin, from string) {
	if origin == "" || from == "" {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, t := range f.typed {
		if t.to[from] {
			t.to[origin] = true
		}
	}
}

// typedLeaves says a request to raw, at origin, carries a value kept for
// other origins.
func (f *sendFence) typedLeaves(raw, origin string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.typed) == 0 {
		return false
	}
	seen, whole := readings(raw), wholes(raw)
	for _, t := range f.typed {
		if t.to[origin] {
			continue
		}
		if utf8.RuneCountInString(t.value) < typedAnywhere {
			if whole[t.value] {
				return true
			}
			continue
		}
		for _, s := range seen {
			if strings.Contains(s, t.value) {
				return true
			}
		}
	}
	return false
}

// wholes are raw's query values and path segments, each as written and
// URL-decoded once and twice, in lower case.
func wholes(raw string) map[string]bool {
	out := map[string]bool{}
	u, err := url.Parse(raw)
	if err != nil {
		return out
	}
	add := func(s string, unescape func(string) (string, error)) {
		for range 3 {
			out[strings.ToLower(s)] = true
			d, err := unescape(s)
			if err != nil || d == s {
				return
			}
			s = d
		}
	}
	for _, pair := range strings.Split(u.RawQuery, "&") {
		if _, v, ok := strings.Cut(pair, "="); ok {
			add(v, url.QueryUnescape)
		}
	}
	for _, seg := range strings.Split(u.EscapedPath(), "/") {
		add(seg, url.PathUnescape)
	}
	return out
}

// readings are raw as written and URL-decoded once and twice, as a query and
// as a path, in lower case.
func readings(raw string) []string {
	out := []string{strings.ToLower(raw)}
	for _, s := range []string{raw} {
		for range 2 {
			q, errQ := url.QueryUnescape(s)
			p, errP := url.PathUnescape(s)
			if errQ == nil {
				out = append(out, strings.ToLower(q))
			}
			if errP == nil {
				out = append(out, strings.ToLower(p))
			}
			if errQ != nil {
				break
			}
			s = q
		}
	}
	return out
}
