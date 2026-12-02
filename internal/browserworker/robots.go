package browserworker

import (
	"bufio"
	"io"
	"strconv"
	"strings"
	"time"
)

// robotsRules is a site's robots.txt as it applies to the agent (RFC 9309):
// the group naming the agent's product token, else the "*" group. The rules
// are path patterns ("*" any run of characters, "$" the end); the longest
// match decides, and an allow wins a tie. Crawl-delay isn't in the RFC, but
// the agent honours it, as the group gives it.
type robotsRules struct {
	allow, disallow []string
	delay           time.Duration
}

// robotsMaxBytes is how much of a robots.txt is read (RFC 9309 asks for at
// least 500 KiB).
const robotsMaxBytes = 512 << 10

// parseRobots reads the rules for token from a robots.txt.
func parseRobots(r io.Reader, token string) robotsRules {
	token = strings.ToLower(token)
	type group struct {
		agents []string
		rules  robotsRules
	}
	var groups []*group
	var cur *group
	inAgents := false
	sc := bufio.NewScanner(io.LimitReader(r, robotsMaxBytes))
	sc.Buffer(make([]byte, 0, 64<<10), robotsMaxBytes)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key, value = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(value)
		switch key {
		case "user-agent":
			if !inAgents {
				cur = &group{}
				groups = append(groups, cur)
				inAgents = true
			}
			cur.agents = append(cur.agents, strings.ToLower(value))
		case "allow", "disallow", "crawl-delay":
			inAgents = false
			if cur == nil {
				continue
			}
			switch key {
			case "allow":
				if value != "" {
					cur.rules.allow = append(cur.rules.allow, value)
				}
			case "disallow":
				if value != "" {
					cur.rules.disallow = append(cur.rules.disallow, value)
				}
			case "crawl-delay":
				if f, err := strconv.ParseFloat(value, 64); err == nil && f > 0 {
					cur.rules.delay = time.Duration(f * float64(time.Second))
				}
			}
		default:
			inAgents = false
		}
	}
	// Every group naming the token applies, merged (RFC 9309 2.2.1); only
	// when none does, every "*" group.
	merge := func(pick func(string) bool) (robotsRules, bool) {
		var out robotsRules
		found := false
		for _, g := range groups {
			for _, a := range g.agents {
				if pick(a) {
					found = true
					out.allow = append(out.allow, g.rules.allow...)
					out.disallow = append(out.disallow, g.rules.disallow...)
					out.delay = max(out.delay, g.rules.delay)
					break
				}
			}
		}
		return out, found
	}
	if rules, ok := merge(func(a string) bool { return a == token }); ok {
		return rules
	}
	rules, _ := merge(func(a string) bool { return a == "*" })
	return rules
}

// allows says whether path (with its query) may be fetched.
func (r robotsRules) allows(path string) bool {
	if path == "/robots.txt" {
		return true
	}
	best, allowed := -1, true
	for _, p := range r.disallow {
		if robotsMatch(p, path) && len(p) > best {
			best, allowed = len(p), false
		}
	}
	for _, p := range r.allow {
		if robotsMatch(p, path) && len(p) >= best {
			best, allowed = len(p), true
		}
	}
	return allowed
}

// robotsMatch matches a rule's pattern against a path from its start: "*"
// is any run of characters, and a final "$" is the path's end.
func robotsMatch(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	pattern = strings.TrimSuffix(pattern, "$")
	parts := strings.Split(pattern, "*")
	if !strings.HasPrefix(path, parts[0]) {
		return false
	}
	rest := path[len(parts[0]):]
	for i, part := range parts[1:] {
		last := i == len(parts)-2
		if last && anchored {
			return strings.HasSuffix(rest, part)
		}
		j := strings.Index(rest, part)
		if j < 0 {
			return false
		}
		rest = rest[j+len(part):]
	}
	return !anchored || rest == ""
}

// RobotsAllows says whether a robots.txt (body) lets token fetch path (with
// its query), by the same rules the hosted browser keeps: what planque
// checks for the owner's Chrome, under its own token.
func RobotsAllows(body io.Reader, token, path string) bool {
	return parseRobots(body, token).allows(path)
}
