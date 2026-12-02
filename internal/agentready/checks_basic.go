package agentready

import (
	"bytes"
	"encoding/xml"
	"net/url"
	"strings"

	"golighthouse/internal/httpx"
)

// ---- Discoverability ----

func checkRobotsTxt(s *scan, r *Result) {
	rb, resp := s.robotsTxt()
	switch {
	case resp.Err != nil:
		r.fetched("GET /robots.txt", resp, negative, "Could not fetch robots.txt: %s", httpx.ErrText(resp.Err))
		r.unable("unreachable", "robots.txt could not be fetched: %s", httpx.ErrText(resp.Err))
	case !resp.OK():
		r.fetched("GET /robots.txt", resp, negative, "robots.txt returned %d", resp.Status)
		r.fail("notFound", "robots.txt not found")
	case resp.LooksLikeHTML():
		r.fetched("GET /robots.txt", resp, negative, "robots.txt returned an HTML page (%s)", resp.ContentType())
		r.fail("invalid", "robots.txt returns an HTML page instead of text/plain rules")
	case rb == nil:
		r.fetched("GET /robots.txt", resp, neutral, "Received robots.txt (%d, %s)", resp.Status, resp.Header.Get("Content-Type"))
		r.step("parse", "Validate robots.txt structure", negative, "No User-agent directive found")
		r.fail("invalid", "robots.txt exists but has no User-agent directives")
	default:
		r.fetched("GET /robots.txt", resp, positive, "Received valid robots.txt (%d, %s)", resp.Status, resp.Header.Get("Content-Type"))
		r.step("parse", "Validate robots.txt structure", positive, "Contains %s in %s",
			plural(rb.UserAgents, "User-agent directive", "User-agent directives"), plural(len(rb.Groups), "group", "groups"))
		r.detail("userAgentDirectives", rb.UserAgents)
		r.detail("sitemaps", len(rb.Sitemaps))
		r.pass("valid", "robots.txt exists with valid format")
	}
}

// sitemapKind reports "urlset" or "sitemapindex" for a sitemap body.
func sitemapKind(body []byte) string {
	dec := xml.NewDecoder(bytes.NewReader(httpx.Gunzip(body, 64<<20)))
	dec.Strict = false
	for {
		tok, err := dec.Token()
		if err != nil {
			return ""
		}
		if se, ok := tok.(xml.StartElement); ok {
			switch strings.ToLower(se.Name.Local) {
			case "urlset", "sitemapindex":
				return strings.ToLower(se.Name.Local)
			}
			return ""
		}
	}
}

func checkSitemap(s *scan, r *Result) {
	var candidates []string
	fromRobots := false
	if rb, _ := s.robotsTxt(); rb != nil && len(rb.Sitemaps) > 0 {
		r.step("parse", "Extract Sitemap directives from robots.txt", positive, "Found %s in robots.txt", plural(len(rb.Sitemaps), "Sitemap directive", "Sitemap directives"))
		for _, sm := range rb.Sitemaps {
			candidates = append(candidates, s.resolve(sm))
		}
		fromRobots = true
	} else {
		r.step("parse", "Extract Sitemap directives from robots.txt", neutral, "No Sitemap directive in robots.txt; trying the default locations")
	}
	if !fromRobots {
		candidates = []string{s.origin + "/sitemap.xml", s.origin + "/sitemap_index.xml"}
	}
	for i, u := range candidates {
		if i >= 3 {
			break
		}
		resp := s.c.GetLimit(s.ctx, u, nil, 64<<20)
		label := "GET " + pathOf(u)
		if !resp.OK() {
			r.fetched(label, resp, negative, "%s: %s", u, resp.Describe())
			continue
		}
		kind := sitemapKind(resp.Body)
		if kind == "" {
			r.fetched(label, resp, negative, "%s is not a sitemap (no <urlset> or <sitemapindex> root)", u)
			continue
		}
		r.fetched(label, resp, positive, "Found valid xml sitemap at %s", u)
		r.detail("url", u)
		r.detail("fromRobotsTxt", fromRobots)
		r.detail("format", "xml")
		r.detail("kind", kind)
		r.pass("valid", "sitemap.xml exists with valid structure")
		return
	}
	if fromRobots {
		r.fail("invalid", "robots.txt lists a sitemap, but it could not be read as a sitemap")
		return
	}
	r.fail("notFound", "sitemap.xml not found")
}

func pathOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Path == "" {
		return raw
	}
	return u.Path
}

// LinkValue is one entry of a Link header (RFC 8288).
type LinkValue struct {
	Rel  string `json:"rel"`
	Href string `json:"href"`
	Type string `json:"type,omitempty"`
}

// ParseLinkHeaders reads every link from the Link header values.
func ParseLinkHeaders(values []string) []LinkValue {
	var out []LinkValue
	for _, v := range values {
		for _, part := range splitOutsideQuotes(v, ',') {
			part = strings.TrimSpace(part)
			if !strings.HasPrefix(part, "<") {
				continue
			}
			end := strings.IndexByte(part, '>')
			if end < 0 {
				continue
			}
			l := LinkValue{Href: part[1:end]}
			for _, p := range splitOutsideQuotes(part[end+1:], ';') {
				k, val, ok := strings.Cut(strings.TrimSpace(p), "=")
				if !ok {
					continue
				}
				val = strings.Trim(strings.TrimSpace(val), `"`)
				switch strings.ToLower(strings.TrimSpace(k)) {
				case "rel":
					l.Rel = strings.ToLower(val)
				case "type":
					l.Type = val
				}
			}
			// rel may hold several space-separated relation types.
			for _, rel := range strings.Fields(l.Rel) {
				out = append(out, LinkValue{Rel: rel, Href: l.Href, Type: l.Type})
			}
		}
	}
	return out
}

func splitOutsideQuotes(s string, sep byte) []string {
	var out []string
	inQuote, inAngle, start := false, false, 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '"':
			inQuote = !inQuote
		case c == '<' && !inQuote:
			inAngle = true
		case c == '>' && !inQuote:
			inAngle = false
		case c == sep && !inQuote && !inAngle:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// agentLinkRels are the registered relation types that point an agent at
// machine-readable descriptions of a site (RFC 8288, RFC 8631, RFC 9727).
var agentLinkRels = []string{"api-catalog", "service-desc", "service-doc", "describedby"}

func agentRelations(links []LinkValue) []LinkValue {
	var out []LinkValue
	for _, l := range links {
		for _, rel := range agentLinkRels {
			if l.Rel == rel {
				out = append(out, l)
			}
		}
	}
	return out
}

func checkLinkHeaders(s *scan, r *Result) {
	resp := s.home()
	if resp.Err != nil {
		r.fetched("GET "+s.target.Path, resp, negative, "Could not fetch the page: %s", httpx.ErrText(resp.Err))
		r.unable("unreachable", "Target page could not be fetched: %s", httpx.ErrText(resp.Err))
		return
	}
	values := resp.Header.Values("Link")
	if len(values) == 0 {
		r.fetched("GET "+s.target.Path, resp, negative, "Target page returned %d without a Link header", resp.Status)
		r.fail("notFound", "No Link headers found on target page")
		return
	}
	r.fetched("GET "+s.target.Path, resp, positive, "Target page returned %d with Link header", resp.Status)
	links := ParseLinkHeaders(values)
	r.step("parse", "Parse Link header (RFC 8288)", neutral, "Parsed %s from header", plural(len(links), "link", "links"))
	found := agentRelations(links)
	r.detail("totalLinks", len(links))
	if len(found) == 0 {
		var rels []string
		for _, l := range links {
			rels = append(rels, l.Rel)
		}
		r.step("parse", "Match agent-useful relations", negative, "None of %s present (found: %s)", strings.Join(agentLinkRels, ", "), strings.Join(rels, ", "))
		r.fail("noAgentRelations", "Link headers present, but none use an agent-useful relation (%s)", strings.Join(agentLinkRels, ", "))
		return
	}
	names := relNames(found)
	r.detail("relationsFound", found)
	r.step("parse", "Match agent-useful relations", positive, "Found agent-useful relations: %s", strings.Join(names, ", "))
	r.pass("found", "Found agent-useful Link relations: %s", strings.Join(names, ", "))
}

func relNames(links []LinkValue) []string {
	var names []string
	seen := map[string]bool{}
	for _, l := range links {
		if !seen[l.Rel] {
			seen[l.Rel] = true
			names = append(names, l.Rel)
		}
	}
	return names
}

// ---- Content ----

func isMarkdownType(ct string) bool {
	return ct == "text/markdown" || ct == "text/x-markdown"
}

func checkMarkdownNegotiation(s *scan, r *Result) {
	resp := s.homeMarkdown()
	label := "GET target page (Accept: text/markdown)"
	if resp.Err != nil {
		r.fetched(label, resp, negative, "Could not fetch the page: %s", httpx.ErrText(resp.Err))
		r.unable("unreachable", "Target page could not be fetched: %s", httpx.ErrText(resp.Err))
		return
	}
	ct := resp.Header.Get("Content-Type")
	r.detail("contentType", ct)
	if resp.OK() && isMarkdownType(resp.ContentType()) {
		if tok := resp.Header.Get("X-Markdown-Tokens"); tok != "" {
			r.detail("markdownTokens", tok)
		}
		r.fetched(label, resp, positive, "Response content-type is %s -- site supports markdown negotiation", ct)
		r.pass("supported", "Site supports Markdown for Agents")
		return
	}
	r.fetched(label, resp, negative, "Response is %d %s, not text/markdown", resp.Status, ct)
	// Worth telling the user when a Markdown version exists but is not negotiated.
	if alt := markdownAlternate(s); alt != "" {
		r.detail("markdownAlternate", alt)
		r.step("parse", `Look for <link rel="alternate" type="text/markdown">`, neutral, "The page links a Markdown version at %s, but does not serve it for Accept: text/markdown", alt)
	}
	r.fail("unsupported", "Site does not support Markdown for Agents")
}

func markdownAlternate(s *scan) string {
	for _, l := range s.homeDoc().LinksWithRel("alternate") {
		if isMarkdownType(l.Type) {
			return s.resolve(l.Href)
		}
	}
	return ""
}

// frontMatterAgent reads the endpoint from the "agent:" block of a
// Markdown document's YAML front-matter.
func frontMatterAgent(body []byte) (endpoint string, hasInstructions bool) {
	text := strings.ReplaceAll(string(body), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return "", false
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 {
		return "", false
	}
	inAgent := false
	for _, line := range strings.Split(text[4:4+end], "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")
		if !indented {
			inAgent = strings.TrimSpace(line) == "agent:"
			continue
		}
		if !inAgent {
			continue
		}
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.TrimSpace(k) {
		case "endpoint", "search":
			if endpoint == "" {
				endpoint = v
			}
		case "instructions":
			hasInstructions = v != ""
		}
	}
	return endpoint, hasInstructions
}

func checkSearchForAgents(s *scan, r *Result) {
	doc := s.homeDoc()
	advertised := doc.Meta["agent:endpoint"]
	if advertised == "" {
		advertised = doc.Meta["agent:search"]
	}
	if advertised != "" {
		r.step("parse", `Extract <meta name="agent:endpoint"> from page head`, positive, "Page advertises a search endpoint: %s", advertised)
		r.detail("advertisedSearchUrl", advertised)
		r.detail("hasInstructions", doc.Meta["agent:instructions"] != "")
	} else {
		r.step("parse", `Extract <meta name="agent:endpoint"> from page head`, neutral, "No agent:endpoint meta tag in the page head")
	}
	r.detail("advertised", advertised != "")

	mdEndpoint := ""
	if md := s.homeMarkdown(); md.OK() && isMarkdownType(md.ContentType()) {
		r.fetched("GET "+s.target.Path+" (Accept: text/markdown)", md, positive, "Page is served as Markdown")
		var hasInstr bool
		mdEndpoint, hasInstr = frontMatterAgent(md.Body)
		if mdEndpoint != "" {
			r.step("parse", "Extract agent: block from Markdown front-matter", positive, "Markdown front-matter advertises a search endpoint: %s", mdEndpoint)
			r.detail("markdownSearchUrl", mdEndpoint)
			r.detail("markdownHasInstructions", hasInstr)
		} else {
			r.step("parse", "Extract agent: block from Markdown front-matter", neutral, "No agent: block with an endpoint in the Markdown front-matter")
		}
	}
	r.detail("markdownAdvertised", mdEndpoint != "")

	// The well-known path on the scanned site decides the result, as in
	// Cloudflare's scanner. An advertised endpoint that lives elsewhere is
	// tried as well, because agents will follow it, and a broken one is
	// reported without failing the check.
	wellKnown := s.origin + "/.well-known/search?q=about"
	advertisedURL := ""
	for _, template := range []string{advertised, mdEndpoint} {
		if template == "" {
			continue
		}
		t := s.resolve(template)
		for _, ph := range []string{"{query}", "%7Bquery%7D", "{q}"} {
			t = strings.ReplaceAll(t, ph, "about")
		}
		if isHTTPURL(t) && t != wellKnown {
			advertisedURL = t
		}
		break
	}
	r.detail("endpoint", strings.SplitN(wellKnown, "?", 2)[0])
	resp, problem := searchProbe(s, wellKnown)
	r.detail("contentType", resp.Header.Get("Content-Type"))
	if problem == "" {
		r.fetched("GET /.well-known/search", resp, positive, "Search endpoint returned %s results", strings.TrimPrefix(resp.ContentType(), "text/"))
	} else {
		r.fetched("GET /.well-known/search", resp, negative, "%s", problem)
	}
	advertisedProblem := ""
	if advertisedURL != "" {
		aresp, aproblem := searchProbe(s, advertisedURL)
		advertisedProblem = aproblem
		r.detail("advertisedEndpointWorks", aproblem == "")
		if aproblem == "" {
			r.fetched("GET "+advertisedURL, aresp, positive, "Advertised search endpoint returned results")
		} else {
			r.fetched("GET "+advertisedURL, aresp, negative, "Advertised search endpoint does not work: %s", aproblem)
		}
	}
	switch {
	case problem == "" && advertisedProblem != "":
		r.pass("foundAdvertisedBroken", "Site offers Search for Agents at /.well-known/search, but the endpoint it advertises (%s) does not work: %s", strings.SplitN(advertisedURL, "?", 2)[0], advertisedProblem)
	case problem == "":
		r.pass("found", "Site offers Search for Agents")
	case advertisedURL != "" && advertisedProblem == "":
		r.pass("foundAdvertised", "Site offers Search for Agents at its advertised endpoint (%s); /.well-known/search on this host does not answer", strings.SplitN(advertisedURL, "?", 2)[0])
	default:
		r.fail("notFound", "No Search for Agents endpoint found")
	}
}

// searchProbe queries a search endpoint and says what is wrong with the
// answer, or "" when it looks like search results.
func searchProbe(s *scan, searchURL string) (*httpx.Response, string) {
	resp := s.c.Get(s.ctx, searchURL, map[string]string{"Accept": "text/markdown"})
	if !resp.OK() {
		return resp, resp.Describe()
	}
	hasHeading := bytes.HasPrefix(bytes.TrimSpace(resp.Body), []byte("# Search results for:"))
	if resp.LooksLikeHTML() || !(hasHeading || resp.Header.Get("Accept-Query") != "") {
		return resp, "response is not recognisable as search results (needs an Accept-Query header or a '# Search results for:' heading)"
	}
	return resp, ""
}

// llms.txt is not part of Cloudflare's scored checks, but their scanner
// documents it and agents do look for it.
func checkLLMSTxt(path, label string) func(*scan, *Result) {
	return func(s *scan, r *Result) {
		resp := s.get(path, nil)
		if !resp.OK() || resp.LooksLikeHTML() || len(bytes.TrimSpace(resp.Body)) == 0 {
			r.fetched("GET "+path, resp, neutral, "%s: %s", path, describeMissing(resp))
			r.neutral("notFound", "%s not found (informational only)", label)
			return
		}
		r.detail("bytes", len(resp.Body))
		r.detail("hasH1", bytes.HasPrefix(bytes.TrimSpace(resp.Body), []byte("# ")))
		r.fetched("GET "+path, resp, positive, "Found %s (%d bytes)", label, len(resp.Body))
		r.pass("found", "%s found", label)
	}
}

func describeMissing(resp *httpx.Response) string {
	if resp.OK() && resp.LooksLikeHTML() {
		return "returned an HTML page"
	}
	if resp.OK() {
		return "is empty"
	}
	return resp.Describe()
}

// ---- Bot Access Control ----

func checkAIRules(s *scan, r *Result) {
	rb, resp := s.robotsTxt()
	if rb == nil {
		r.fetched("GET /robots.txt", resp, negative, "No usable robots.txt: %s", describeMissing(resp))
		r.fail("robotsTxtUnavailable", "Cannot check AI rules without robots.txt")
		return
	}
	r.fetched("GET /robots.txt", resp, positive, "Received valid robots.txt (%d, %s)", resp.Status, resp.Header.Get("Content-Type"))
	path := s.target.EscapedPath()
	wild, hasWild := rb.GroupFor("*")
	type policy struct {
		UserAgent       string `json:"userAgent"`
		Kind            string `json:"kind"`
		EffectiveAccess string `json:"effectiveAccess"`
		RuleSource      string `json:"ruleSource"`
		Rules           []Rule `json:"rules,omitempty"`
	}
	var policies []policy
	var found []string
	for _, bot := range aiBots {
		rules, explicit := rb.GroupFor(bot.Token)
		p := policy{UserAgent: strings.ToLower(bot.Token), Kind: bot.Kind, RuleSource: "none", EffectiveAccess: "allowed"}
		switch {
		case explicit:
			p.RuleSource, p.Rules = "explicit", rules
			found = append(found, p.UserAgent)
		case hasWild:
			p.RuleSource = "wildcard"
			rules = wild
		}
		if !Allowed(rules, path) {
			p.EffectiveAccess = "blocked"
		}
		policies = append(policies, p)
	}
	r.detail("targetPath", path)
	r.detail("botPolicies", policies)
	r.detail("botsFound", found)
	switch {
	case len(found) > 0:
		r.step("parse", "Scan for AI bot User-agent directives", positive, "Found rules for AI bots: %s", strings.Join(found, ", "))
		r.pass("rulesFound", "Found rules for %s: %s", plural(len(found), "AI bot", "AI bots"), strings.Join(found, ", "))
	case hasWild && len(wild) > 0:
		r.step("parse", "Scan for AI bot User-agent directives", neutral, "No AI-specific User-agent groups; the wildcard group has %s", plural(len(wild), "rule", "rules"))
		r.pass("wildcardRulesOnly", "No AI-specific bot rules; wildcard rules apply to all crawlers including AI bots")
	default:
		r.step("parse", "Scan for AI bot User-agent directives", negative, "No User-agent group names an AI bot and there are no wildcard rules")
		r.fail("noRules", "robots.txt has no rules that apply to AI bots")
	}
}

func checkContentSignals(s *scan, r *Result) {
	rb, resp := s.robotsTxt()
	if rb == nil {
		r.fetched("GET /robots.txt", resp, negative, "No usable robots.txt: %s", describeMissing(resp))
		r.fail("robotsTxtUnavailable", "Cannot check Content Signals without robots.txt")
		return
	}
	r.fetched("GET /robots.txt", resp, positive, "Received valid robots.txt (%d, %s)", resp.Status, resp.Header.Get("Content-Type"))
	if len(rb.Signals) == 0 {
		r.step("parse", "Parse Content-Signal directives", negative, "No Content-Signal directive with ai-train, search or ai-input")
		r.fail("notFound", "No Content Signals found in robots.txt")
		return
	}
	r.detail("signals", rb.Signals)
	r.step("parse", "Parse Content-Signal directives", positive, "Found %s", plural(len(rb.Signals), "Content-Signal directive", "Content-Signal directives"))
	r.pass("found", "Content Signals found in robots.txt")
}

func checkWebBotAuth(s *scan, r *Result) {
	const path = "/.well-known/http-message-signatures-directory"
	resp := s.get(path, nil)
	m, ok := jsonObject(resp)
	if !ok {
		r.fetched("GET "+path, resp, neutral, "%s", whyNotJSON(path, resp))
		r.neutral("notFound", "Web Bot Auth directory not found (informational only)")
		r.Code = "scanner.webBotAuthInformational"
		return
	}
	r.fetched("GET "+path, resp, positive, "Received JSON (%s)", resp.Header.Get("Content-Type"))
	keys, isArr := m["keys"].([]any)
	if !isArr {
		r.step("validate", "Validate JWK key entries", negative, "No 'keys' array")
		r.neutral("invalid", "Web Bot Auth directory is missing required 'keys' array (informational only)")
		r.Code = "scanner.webBotAuthInformational"
		return
	}
	valid := 0
	for _, k := range keys {
		if km, ok := k.(map[string]any); ok && str(km, "kty") != "" {
			valid++
		}
	}
	r.detail("keyCount", valid)
	r.detail("correctContentType", resp.ContentType() == "application/http-message-signatures-directory+json")
	if valid == 0 {
		r.step("validate", "Validate JWK key entries", negative, "'keys' has no entry with a kty field")
		r.fail("noKeys", "Web Bot Auth directory has no valid JWK keys")
		return
	}
	r.step("validate", "Validate JWK key entries", positive, "Found %d valid JWK key(s) with kty field", valid)
	r.pass("valid", "Web Bot Auth directory exists with valid JWKS")
}
