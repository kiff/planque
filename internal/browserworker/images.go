package browserworker

import (
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
)

// maxImageHosts is how many image hosts a page keeps: a shop's own, its
// image service and a few more. browse_product sends KIFF at most 10.
const maxImageHosts = 32

// imageHost is the host an image response came from when it counts as one
// the page loaded: an https image that answered 2xx with an image type.
// The host is lower case without a trailing dot; an address literal, a
// port other than https's, or any other answer is "". A page can name any
// host in its markup; only what answered counts (row 24).
func imageHost(raw string, status int64, mime string) string {
	if status < 200 || status > 299 || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(mime)), "image/") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	if port := u.Port(); port != "" && port != "443" {
		return ""
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if h == "" || net.ParseIP(h) != nil || !strings.Contains(h, ".") {
		return ""
	}
	for _, r := range h {
		if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.') {
			return ""
		}
	}
	return h
}

// imageHosts is a page's image hosts in load order, each once.
type imageHosts struct {
	mu    sync.Mutex
	hosts []string
}

func (i *imageHosts) add(h string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if len(i.hosts) < maxImageHosts && !slices.Contains(i.hosts, h) {
		i.hosts = append(i.hosts, h)
	}
}

func (i *imageHosts) reset() {
	i.mu.Lock()
	i.hosts = nil
	i.mu.Unlock()
}

func (i *imageHosts) list() []string {
	i.mu.Lock()
	defer i.mu.Unlock()
	return slices.Clone(i.hosts)
}
