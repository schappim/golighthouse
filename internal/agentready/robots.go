package agentready

import (
	"bufio"
	"regexp"
	"strings"
)

// Rule is one Allow or Disallow line.
type Rule struct {
	Directive string `json:"directive"` // "allow" or "disallow"
	Pattern   string `json:"pattern"`
}

// agentRobotsDirectives are the robots.txt extensions the agent-readiness
// checks read, beyond RFC 9309 and Sitemap.
var agentRobotsDirectives = map[string]bool{"content-signal": true, "agentmap": true}

// IsAgentRobotsDirective reports whether a lower-cased robots.txt directive
// name is one of the agent extensions the checks read (Content-Signal,
// Agentmap).
func IsAgentRobotsDirective(name string) bool { return agentRobotsDirectives[name] }

// ContentSignal is one Content-Signal line (https://contentsignals.org).
type ContentSignal struct {
	UserAgent string  `json:"userAgent"`
	Path      *string `json:"path"`
	AITrain   string  `json:"aiTrain,omitempty"`
	Search    string  `json:"search,omitempty"`
	AIInput   string  `json:"aiInput,omitempty"`
	Raw       string  `json:"-"`
}

// Group is a set of user agents sharing rules.
type Group struct {
	Agents []string
	Rules  []Rule
}

// Robots is a parsed robots.txt.
type Robots struct {
	Groups     []Group
	Sitemaps   []string
	Agentmaps  []string
	Signals    []ContentSignal
	UserAgents int // number of User-agent lines
}

// ParseRobots reads robots.txt per RFC 9309, plus the Sitemap, Agentmap and
// Content-Signal extensions.
func ParseRobots(body []byte) *Robots {
	r := &Robots{}
	var cur *Group
	lastWasAgent := false
	sc := bufio.NewScanner(strings.NewReader(strings.TrimPrefix(string(body), "\ufeff")))
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if i := strings.IndexByte(line, '#'); i >= 0 {
			line = line[:i]
		}
		key, val, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		val = strings.TrimSpace(val)
		switch key {
		case "user-agent":
			if val == "" {
				continue
			}
			r.UserAgents++
			if cur == nil || !lastWasAgent {
				r.Groups = append(r.Groups, Group{})
				cur = &r.Groups[len(r.Groups)-1]
			}
			cur.Agents = append(cur.Agents, val)
			lastWasAgent = true
			continue
		case "allow", "disallow":
			if cur != nil {
				cur.Rules = append(cur.Rules, Rule{Directive: key, Pattern: val})
			}
		case "sitemap":
			if val != "" {
				r.Sitemaps = append(r.Sitemaps, val)
			}
		case "agentmap":
			if val != "" {
				r.Agentmaps = append(r.Agentmaps, val)
			}
		case "content-signal":
			agents := []string{"*"}
			if cur != nil && len(cur.Agents) > 0 {
				agents = cur.Agents
			}
			for _, ua := range agents {
				if s, ok := parseSignal(val); ok {
					s.UserAgent = ua
					r.Signals = append(r.Signals, s)
				}
			}
		}
		lastWasAgent = false
	}
	return r
}

// parseSignal reads "ai-train=no, search=yes" optionally preceded by a path.
func parseSignal(val string) (ContentSignal, bool) {
	s := ContentSignal{Raw: val}
	found := false
	for _, part := range strings.FieldsFunc(val, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			if strings.HasPrefix(part, "/") {
				p := part
				s.Path = &p
			}
			continue
		}
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "yes" && v != "no" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "ai-train":
			s.AITrain, found = v, true
		case "search":
			s.Search, found = v, true
		case "ai-input":
			s.AIInput, found = v, true
		}
	}
	return s, found
}

// GroupFor returns the group naming this exact user agent, and whether one
// exists. Matching is case-insensitive on the product token.
func (r *Robots) GroupFor(agent string) (rules []Rule, explicit bool) {
	for _, g := range r.Groups {
		for _, a := range g.Agents {
			if strings.EqualFold(a, agent) {
				rules = append(rules, g.Rules...)
				explicit = true
			}
		}
	}
	return rules, explicit
}

// Allowed applies the longest-match rule of RFC 9309 to a path.
func Allowed(rules []Rule, path string) bool {
	best, allow := -1, true
	for _, rule := range rules {
		if rule.Pattern == "" {
			continue // "Disallow:" with no value allows everything
		}
		if !robotsMatch(rule.Pattern, path) {
			continue
		}
		n := len(rule.Pattern)
		isAllow := rule.Directive == "allow"
		if n > best || (n == best && isAllow) {
			best, allow = n, isAllow
		}
	}
	return allow
}

func robotsMatch(pattern, path string) bool {
	anchored := strings.HasSuffix(pattern, "$")
	pattern = strings.TrimSuffix(pattern, "$")
	if !strings.Contains(pattern, "*") {
		if anchored {
			return path == pattern
		}
		return strings.HasPrefix(path, pattern)
	}
	parts := strings.Split(pattern, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	expr := "^" + strings.Join(parts, ".*")
	if anchored {
		expr += "$"
	}
	re, err := regexp.Compile(expr)
	return err == nil && re.MatchString(path)
}

// aiBots are the product tokens AI companies document for their crawlers.
// They are identifiers to look up in robots.txt, in three groups by purpose.
var aiBots = []struct{ Token, Kind string }{
	{"OAI-SearchBot", "search"}, {"Claude-SearchBot", "search"}, {"PerplexityBot", "search"},
	{"DuckAssistBot", "search"},
	{"GPTBot", "training"}, {"ClaudeBot", "training"}, {"Claude-Web", "training"}, {"anthropic-ai", "training"},
	{"Google-Extended", "training"}, {"Applebot-Extended", "training"}, {"CCBot", "training"},
	{"Bytespider", "training"}, {"Amazonbot", "training"}, {"cohere-ai", "training"},
	{"Meta-ExternalAgent", "training"}, {"FacebookBot", "training"}, {"Diffbot", "training"},
	{"ChatGPT-User", "user"}, {"Claude-User", "user"}, {"Perplexity-User", "user"},
	{"MistralAI-User", "user"}, {"Meta-ExternalFetcher", "user"},
}
