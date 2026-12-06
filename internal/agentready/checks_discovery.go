package agentready

import (
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"golighthouse/internal/httpx"
)

var acceptJSON = map[string]string{"Accept": "application/json"}

func checkAPICatalog(s *scan, r *Result) {
	const path = "/.well-known/api-catalog"
	resp := s.get(path, map[string]string{"Accept": "application/linkset+json, application/json"})
	m, ok := jsonObject(resp)
	if !ok {
		r.fetched("GET "+path, resp, negative, "%s", whyNotJSON(path, resp))
		r.fail("notFound", "API Catalog not found")
		return
	}
	r.fetched("GET "+path, resp, positive, "Received %d with valid JSON response", resp.Status)
	linkset, isArr := m["linkset"].([]any)
	if !isArr || len(linkset) == 0 {
		r.step("validate", "Validate Linkset structure", negative, `No non-empty "linkset" array (RFC 9264)`)
		r.fail("invalid", `API Catalog is missing a non-empty "linkset" array`)
		return
	}
	r.step("validate", "Validate Linkset structure", positive, `Found "linkset" array with %d entries`, len(linkset))
	apis, hasItems, nested := 0, false, false
	for _, e := range linkset {
		em, _ := e.(map[string]any)
		if em == nil {
			continue
		}
		if len(arr(em, "item")) > 0 {
			hasItems = true
			apis += len(arr(em, "item"))
		}
		if len(arr(em, "api-catalog")) > 0 {
			nested = true
		}
		if len(arr(em, "service-desc"))+len(arr(em, "service-doc"))+len(arr(em, "service-meta")) > 0 {
			apis++
		}
	}
	correctType := resp.ContentType() == "application/linkset+json"
	r.detail("apiCount", apis)
	r.detail("linksetEntries", len(linkset))
	r.detail("hasItems", hasItems)
	r.detail("hasNestedCatalogs", nested)
	r.detail("correctContentType", correctType)
	typeNote := "correct content-type"
	if !correctType {
		typeNote = "content-type is " + resp.ContentType() + ", expected application/linkset+json"
	}
	r.step("validate", "Analyze linkset entries", positive, "%s listed, %s", plural(apis, "API", "APIs"), typeNote)
	r.pass("found", "API Catalog found with %s listed", plural(apis, "API", "APIs"))
}

func checkOAuthDiscovery(s *scan, r *Result) {
	source := ""
	var meta map[string]any
	for _, name := range []string{"openid-configuration", "oauth-authorization-server"} {
		path := "/.well-known/" + name
		resp := s.get(path, nil)
		m, ok := jsonObject(resp)
		if !ok {
			r.fetched("GET "+path, resp, neutral, "%s", whyNotJSON(path, resp))
			continue
		}
		r.fetched("GET "+path, resp, positive, "Received JSON from %s", name)
		if str(m, "issuer") == "" {
			r.step("validate", "Validate "+name+" structure", negative, "Metadata has no issuer")
			continue
		}
		r.step("validate", "Validate "+name+" structure", positive, "Valid metadata with issuer: %s", str(m, "issuer"))
		if source == "" {
			source, meta = name, m
		}
	}
	if source == "" {
		r.fail("notFound", "No OAuth/OIDC discovery metadata found")
		return
	}
	r.detail("source", source)
	r.detail("issuer", str(meta, "issuer"))
	r.detail("hasAuthorizationEndpoint", str(meta, "authorization_endpoint") != "")
	r.detail("hasTokenEndpoint", str(meta, "token_endpoint") != "")
	r.detail("hasJwksUri", str(meta, "jwks_uri") != "")
	r.detail("grantTypes", strs(meta, "grant_types_supported"))
	if source == "openid-configuration" {
		r.pass("found", "OpenID Connect discovery metadata found")
	} else {
		r.pass("found", "OAuth 2.0 Authorization Server metadata found")
	}
}

var resourceMetadataParam = regexp.MustCompile(`resource_metadata="?([^",\s]+)`)

func checkOAuthProtectedResource(s *scan, r *Result) {
	const path = "/.well-known/oauth-protected-resource"
	resp := s.get(path, nil)
	m, ok := jsonObject(resp)
	method := ""
	if ok && str(m, "resource") != "" {
		r.fetched("GET "+path, resp, positive, "Received JSON response (%d)", resp.Status)
		r.step("validate", "Validate resource metadata", positive, "Valid metadata with resource: %s", str(m, "resource"))
		method = "well-known"
	} else if ok {
		r.fetched("GET "+path, resp, negative, "JSON has no resource field")
		m = nil
	} else {
		r.fetched("GET "+path, resp, neutral, "%s", whyNotJSON(path, resp))
	}

	// RFC 9728 section 5.1: a 401 may point at the metadata instead.
	home := s.home()
	if wa := home.Header.Get("WWW-Authenticate"); wa != "" {
		if match := resourceMetadataParam.FindStringSubmatch(wa); match != nil {
			r.fetched("GET "+s.target.Path, home, positive, "WWW-Authenticate advertises resource_metadata=%s", match[1])
			if method == "" {
				linked := s.c.Get(s.ctx, s.resolve(match[1]), acceptJSON)
				if lm, ok := jsonObject(linked); ok && str(lm, "resource") != "" {
					r.fetched("GET "+pathOf(linked.URL), linked, positive, "Valid metadata with resource: %s", str(lm, "resource"))
					m, method = lm, "www-authenticate"
				}
			}
		}
	} else if home.Err == nil {
		r.fetched("GET "+s.target.Path, home, neutral, "Target resource returned %d (no WWW-Authenticate header)", home.Status)
	}
	if method == "" {
		r.fail("notFound", "No OAuth Protected Resource Metadata found")
		return
	}
	r.detail("discoveryMethod", method)
	r.detail("resource", str(m, "resource"))
	r.detail("authorizationServers", strs(m, "authorization_servers"))
	r.detail("scopesSupported", strs(m, "scopes_supported"))
	r.detail("bearerMethodsSupported", strs(m, "bearer_methods_supported"))
	r.pass("found", "OAuth Protected Resource Metadata found (%s)", method)
}

var (
	mdH1         = regexp.MustCompile(`(?m)^#\s+(.+)$`)
	mdEndpointRe = regexp.MustCompile(`\b(GET|POST|PUT|PATCH|DELETE)\s+(https?://\S+|/[^\s` + "`" + `)]+)`)
)

func checkAuthMd(s *scan, r *Result) {
	resp := s.get("/auth.md", map[string]string{"Accept": "text/markdown, text/plain, */*"})
	if !resp.OK() || resp.LooksLikeHTML() {
		r.fetched("GET /auth.md", resp, negative, "/auth.md: %s", describeMissing(resp))
		r.fail("notFound", "auth.md not found")
		return
	}
	r.fetched("GET /auth.md", resp, positive, "Received %d response with content-type: %s", resp.Status, resp.Header.Get("Content-Type"))
	body := string(resp.Body)
	h1 := mdH1.FindStringSubmatch(body)
	if h1 == nil || !strings.Contains(strings.ToLower(h1[1]), "auth.md") {
		r.step("parse", "Detect Auth.md heading", negative, `No H1 heading containing "auth.md"`)
		r.fail("noMarker", `/auth.md exists but has no H1 heading containing "auth.md"`)
		return
	}
	r.step("parse", "Detect Auth.md heading", positive, "H1 heading: %s", strings.TrimSpace(h1[1]))
	r.detail("authMdUrl", s.origin+"/auth.md")

	endpoints := []string{}
	seen := map[string]bool{}
	for _, m := range mdEndpointRe.FindAllStringSubmatch(body, -1) {
		if !seen[m[2]] {
			seen[m[2]] = true
			endpoints = append(endpoints, m[2])
		}
	}
	r.detail("registrationEndpoints", endpoints)
	if len(endpoints) > 0 {
		r.step("parse", "Detect self-contained Auth.md registration flow", positive, "Documents %s", plural(len(endpoints), "endpoint", "endpoints"))
	} else {
		r.step("parse", "Detect self-contained Auth.md registration flow", neutral, "No METHOD /path endpoints documented in the file")
	}

	// OAuth metadata is the preferred, machine-readable half of Auth.md.
	prmResp := s.get("/.well-known/oauth-protected-resource", acceptJSON)
	prm, prmOK := jsonObject(prmResp)
	servers := strs(prm, "authorization_servers")
	prmValid := prmOK && str(prm, "resource") != "" && len(servers) > 0
	if prmValid {
		r.fetched("GET /.well-known/oauth-protected-resource", prmResp, positive, "Valid metadata with resource %s and %d authorization server(s)", str(prm, "resource"), len(servers))
	} else {
		r.fetched("GET /.well-known/oauth-protected-resource", prmResp, neutral, "No valid Protected Resource Metadata")
	}
	// The Authorization Server metadata lives at the advertised server's
	// RFC 8414 well-known URL, or at the site's own when none is advertised.
	asURL, asLabel := s.origin+"/.well-known/oauth-authorization-server", "GET /.well-known/oauth-authorization-server"
	if prmValid {
		if u, ok := authServerMetadataURL(servers[0]); ok && u != asURL {
			asURL, asLabel = u, "GET "+u
		}
	}
	asResp := s.c.Get(s.ctx, asURL, acceptJSON)
	as, asOK := jsonObject(asResp)
	asOK = asOK && str(as, "issuer") != ""
	var methods []string
	agentAuthValid := false
	if asOK {
		r.fetched(asLabel, asResp, positive, "Authorization Server metadata with issuer %s", str(as, "issuer"))
		if aa := obj(as, "agent_auth"); aa != nil {
			var issues, warnings []string
			methods, issues, warnings = validateAgentAuth(aa)
			if prmValid && !containsIssuer(servers, str(as, "issuer")) {
				issues = append(issues, "issuer "+str(as, "issuer")+" is not one of the Protected Resource Metadata's authorization_servers")
			}
			agentAuthValid = len(issues) == 0
			switch {
			case agentAuthValid && len(warnings) > 0:
				r.step("validate", "Validate agent_auth registration methods", positive, "agent_auth declares: %s (%s)", strings.Join(methods, ", "), strings.Join(warnings, "; "))
			case agentAuthValid:
				r.step("validate", "Validate agent_auth registration methods", positive, "agent_auth declares: %s", strings.Join(methods, ", "))
			default:
				r.step("validate", "Validate agent_auth registration methods", negative, "%s", strings.Join(issues, "; "))
			}
		} else {
			r.step("validate", "Validate agent_auth registration methods", negative, "Authorization Server metadata has no agent_auth block")
		}
	} else {
		r.fetched(asLabel, asResp, neutral, "No Authorization Server metadata")
	}
	r.detail("hasProtectedResourceMetadata", prmValid)
	r.detail("hasAuthorizationServerMetadata", asOK)
	r.detail("registrationMethods", methods)

	switch {
	case agentAuthValid:
		r.pass("detected", "Auth.md support detected")
	case !asOK && len(endpoints) > 0:
		// Without OAuth metadata, a self-contained auth.md is enough.
		r.pass("selfContained", "Auth.md support detected (self-contained auth.md, no OAuth metadata)")
	default:
		r.fail("noAgentAuth", "auth.md exists but agent_auth metadata was not found")
	}
}

// idJAG is the ID-JAG assertion type (Identity Assertion JWT Authorization
// Grant).
const idJAG = "urn:ietf:params:oauth:token-type:id-jag"

// validateAgentAuth checks an agent_auth block the way Cloudflare's scanner
// documents it: skill and register_uri, and at least one complete
// registration method. ID-JAG needs identity_assertion with the id-jag
// assertion type and its credential types; verified email needs the
// verified_email assertion type, credential types and claim_uri; anonymous
// needs anonymous.credential_types_supported and claim_uri. It returns the
// complete methods, the problems that stop it counting, and warnings that
// do not.
func validateAgentAuth(aa map[string]any) (complete, issues, warnings []string) {
	for _, k := range []string{"skill", "register_uri"} {
		if str(aa, k) == "" {
			issues = append(issues, "agent_auth."+k+" is missing")
		}
	}
	types := strs(aa, "identity_types_supported")
	var methodIssues []string
	for _, t := range types {
		switch t {
		case "identity_assertion":
			ia := obj(aa, "identity_assertion")
			assertions := strs(ia, "assertion_types_supported")
			switch {
			case len(assertions) == 0:
				methodIssues = append(methodIssues, "identity_assertion requires identity_assertion.assertion_types_supported")
				continue
			case len(strs(ia, "credential_types_supported")) == 0:
				methodIssues = append(methodIssues, "identity_assertion requires identity_assertion.credential_types_supported")
				continue
			}
			for _, at := range assertions {
				switch at {
				case idJAG:
					complete = append(complete, "identity_assertion (ID-JAG)")
					if str(aa, "revocation_uri") == "" {
						warnings = append(warnings, "no revocation_uri for ID-JAG")
					}
					if !anyContains(strs(aa, "events_supported"), "revoc") {
						warnings = append(warnings, "no revocation event in events_supported")
					}
				case "verified_email":
					if str(aa, "claim_uri") == "" {
						methodIssues = append(methodIssues, "verified_email requires agent_auth.claim_uri")
						continue
					}
					complete = append(complete, "identity_assertion (verified email)")
				}
			}
		case "anonymous":
			an := obj(aa, "anonymous")
			switch {
			case len(strs(an, "credential_types_supported")) == 0:
				methodIssues = append(methodIssues, "anonymous requires anonymous.credential_types_supported")
			case str(aa, "claim_uri") == "":
				methodIssues = append(methodIssues, "anonymous requires agent_auth.claim_uri")
			default:
				complete = append(complete, "anonymous")
			}
		}
	}
	if len(complete) == 0 {
		if len(methodIssues) > 0 {
			issues = append(issues, methodIssues...)
		} else {
			issues = append(issues, "agent_auth declares no complete registration method (identity_assertion with ID-JAG or verified_email, or anonymous)")
		}
	}
	return complete, issues, warnings
}

func anyContains(list []string, part string) bool {
	for _, v := range list {
		if strings.Contains(strings.ToLower(v), part) {
			return true
		}
	}
	return false
}

// authServerMetadataURL is the RFC 8414 metadata URL of an issuer: the
// well-known path goes between the host and any path of the issuer.
func authServerMetadataURL(issuer string) (string, bool) {
	u, err := url.Parse(issuer)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", false
	}
	return u.Scheme + "://" + u.Host + "/.well-known/oauth-authorization-server" + strings.TrimSuffix(u.Path, "/"), true
}

func containsIssuer(servers []string, issuer string) bool {
	for _, s := range servers {
		if strings.TrimSuffix(s, "/") == strings.TrimSuffix(issuer, "/") {
			return true
		}
	}
	return false
}

func checkMCPServerCard(s *scan, r *Result) {
	paths := []string{"/.well-known/mcp/server-card.json", "/.well-known/mcp/server-cards.json", "/.well-known/mcp.json"}
	foundPath, format, name := "", "", ""
	var card map[string]any
	for _, path := range paths {
		resp := s.get(path, nil)
		if !resp.OK() {
			r.fetched("GET "+path, resp, negative, "%s: %s", path, resp.Describe())
			continue
		}
		c, f := mcpCard(resp.Body)
		if c == nil {
			r.fetched("GET "+path, resp, negative, "%s", notACard(path, resp))
			continue
		}
		r.fetched("GET "+path, resp, positive, "Found valid MCP Server Card (%s format) at %s", f, path)
		if foundPath == "" {
			foundPath, format, card = path, f, c
		}
	}
	if foundPath == "" {
		r.fail("notFound", "MCP Server Card not found")
		return
	}
	info := obj(card, "serverInfo")
	if info != nil {
		name = str(info, "name")
	} else {
		name = str(card, "name")
		info = card
	}
	r.detail("path", foundPath)
	r.detail("format", format)
	r.detail("name", name)
	r.detail("hasVersion", str(info, "version") != "")
	r.detail("hasTransport", card["transport"] != nil || card["endpoint"] != nil || card["remotes"] != nil || card["url"] != nil)
	r.detail("hasCapabilities", card["capabilities"] != nil)
	r.detail("hasTools", len(arr(card, "tools")) > 0)
	r.step("validate", "Validate Server Card", positive, "%s-format card found at %s", strings.ToUpper(format), foundPath)
	r.pass("found", "MCP Server Card found at %s", foundPath)
}

func notACard(path string, resp *httpx.Response) string {
	if resp.LooksLikeHTML() {
		return path + " returned an HTML page, not JSON"
	}
	return path + " returned JSON without a server name"
}

// mcpCard recognises a server card: the SEP-1649 shape with serverInfo, a
// flat card with a name, or a list of either.
func mcpCard(body []byte) (map[string]any, string) {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return nil, ""
	}
	one := func(m map[string]any) (map[string]any, string) {
		if si := obj(m, "serverInfo"); si != nil && str(si, "name") != "" {
			return m, "sep"
		}
		if str(m, "name") != "" && (m["endpoint"] != nil || m["url"] != nil || m["transport"] != nil || m["remotes"] != nil || m["capabilities"] != nil) {
			return m, "flat"
		}
		return nil, ""
	}
	switch t := v.(type) {
	case map[string]any:
		if c, f := one(t); c != nil {
			return c, f
		}
		for _, key := range []string{"servers", "cards", "mcpServers"} {
			switch list := t[key].(type) {
			case []any:
				for _, e := range list {
					if em, ok := e.(map[string]any); ok {
						if c, f := one(em); c != nil {
							return c, f
						}
					}
				}
			case map[string]any:
				for name, e := range list {
					if em, ok := e.(map[string]any); ok && (em["url"] != nil || em["endpoint"] != nil) {
						em["name"] = name
						return em, "flat"
					}
				}
			}
		}
	case []any:
		for _, e := range t {
			if em, ok := e.(map[string]any); ok {
				if c, f := one(em); c != nil {
					return c, f
				}
			}
		}
	}
	return nil, ""
}

// agentCard fetches the A2A Agent Card once; the AP2 check reads it too.
func (s *scan) agentCard() (map[string]any, *httpx.Response) {
	s.cardOnce.Do(func() {
		for _, path := range []string{"/.well-known/agent-card.json", "/.well-known/agent.json"} {
			resp := s.get(path, nil)
			if s.cardResp == nil {
				s.cardResp = resp
			}
			if m, ok := jsonObject(resp); ok && str(m, "name") != "" {
				s.card, s.cardResp = m, resp
				return
			}
		}
	})
	return s.card, s.cardResp
}

// ap2Extension finds the Agent Payments Protocol extension in a card.
func ap2Extension(card map[string]any) string {
	for _, e := range arr(obj(card, "capabilities"), "extensions") {
		if em, ok := e.(map[string]any); ok {
			if uri := str(em, "uri"); strings.Contains(strings.ToLower(uri), "ap2") {
				return uri
			}
		}
	}
	return ""
}

func checkA2AAgentCard(s *scan, r *Result) {
	card, resp := s.agentCard()
	path := pathOf(resp.URL)
	if card == nil {
		r.fetched("GET /.well-known/agent-card.json", resp, negative, "%s", whyNotJSON("/.well-known/agent-card.json", resp))
		r.fail("notFound", "A2A Agent Card not found")
		return
	}
	r.fetched("GET "+path, resp, positive, "Received %d with valid JSON response", resp.Status)
	skills, ifaces := arr(card, "skills"), arr(card, "supportedInterfaces")
	var missing []string
	for _, k := range []string{"version", "description"} {
		if str(card, k) == "" {
			missing = append(missing, k)
		}
	}
	if len(ifaces) == 0 && str(card, "url") == "" {
		missing = append(missing, "supportedInterfaces")
	}
	r.detail("path", path)
	r.detail("name", str(card, "name"))
	r.detail("version", str(card, "version"))
	r.detail("skillCount", len(skills))
	r.detail("interfaceCount", len(ifaces))
	r.detail("missingFields", missing)
	note := ""
	if len(missing) > 0 {
		note = "; missing recommended fields: " + strings.Join(missing, ", ")
	}
	r.step("validate", "Validate AgentCard structure", positive, "AgentCard %q, version %s, %s, %s%s",
		str(card, "name"), orDash(str(card, "version")), plural(len(skills), "skill", "skills"), plural(len(ifaces), "interface", "interfaces"), note)
	if uri := ap2Extension(card); uri != "" {
		r.detail("ap2Extension", uri)
		r.step("validate", "Check AP2 extension", positive, "AP2 extension declared: %s", uri)
	} else {
		r.step("validate", "Check AP2 extension", neutral, "No AP2 extension declared")
	}
	if path != "/.well-known/agent-card.json" {
		r.step("validate", "Check card location", neutral, "Card is served at the older %s; current A2A uses /.well-known/agent-card.json", path)
	}
	r.pass("found", "A2A Agent Card found: %q (v%s)", str(card, "name"), orDash(str(card, "version")))
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func checkAgentSkills(s *scan, r *Result) {
	paths := []string{"/.well-known/agent-skills/index.json", "/.well-known/skills/index.json"}
	for _, path := range paths {
		resp := s.get(path, nil)
		m, ok := jsonObject(resp)
		if !ok {
			r.fetched("GET "+path, resp, negative, "%s", whyNotJSON(path, resp))
			continue
		}
		r.fetched("GET "+path, resp, positive, "Received %d response with content-type: %s", resp.Status, resp.Header.Get("Content-Type"))
		skills, isArr := m["skills"].([]any)
		if !isArr {
			r.step("validate", "Count skills", negative, `No "skills" array`)
			r.fail("invalid", `Agent Skills index is missing a "skills" array`)
			return
		}
		version := "0.1.0"
		if schema := str(m, "$schema"); strings.Contains(schema, "/discovery/") {
			if parts := strings.Split(schema, "/discovery/"); len(parts) == 2 {
				version = strings.SplitN(parts[1], "/", 2)[0]
			}
			r.step("validate", "Detect spec version", positive, "Found $schema field — v%s format detected", version)
		} else {
			r.step("validate", "Detect spec version", neutral, "No $schema field — treating the index as the older v0.1 format")
		}
		valid := 0
		for _, e := range skills {
			em, _ := e.(map[string]any)
			if em != nil && str(em, "name") != "" && str(em, "description") != "" && str(em, "url") != "" &&
				str(em, "type") != "" && strings.HasPrefix(str(em, "digest"), "sha256:") {
				valid++
			}
		}
		r.detail("skillCount", len(skills))
		r.detail("specVersion", version)
		r.detail("path", path)
		r.detail("v2ValidEntries", valid == len(skills) && valid > 0)
		r.step("validate", "Count skills", neutral, `Found "skills" array with %s (%d with name, type, description, url and sha256 digest)`, plural(len(skills), "entry", "entries"), valid)
		if len(skills) == 0 {
			r.fail("empty", "Agent Skills index exists but lists no skills")
			return
		}
		r.pass("valid", "Agent Skills index exists with valid JSON")
		return
	}
	r.fail("notFound", "Agent Skills index not found")
}

func checkWebMCP(s *scan, r *Result) {
	r.step("parse", "WebMCP detection", neutral, "Checking page for WebMCP tool registrations")
	forms := s.homeDoc().Forms
	if s.opts.Browser == nil {
		if len(forms) > 0 {
			r.detail("toolCount", len(forms))
			r.detail("declarativeForms", forms)
			r.step("parse", "Check declarative WebMCP forms", positive, "Found %s with a toolname attribute", plural(len(forms), "form", "forms"))
			r.pass("toolsDetected", "Found %s declared on HTML forms", plural(len(forms), "WebMCP tool", "WebMCP tools"))
			return
		}
		note := s.opts.BrowserNote
		if note == "" {
			note = "no browser available"
		}
		r.unable("browserUnavailable", "WebMCP needs a browser to load the page: %s", note)
		return
	}
	res, err := s.opts.Browser.WebMCP(s.ctx, s.target.String())
	if err != nil {
		r.step("fetch", "Navigate to "+s.target.String(), negative, "Browser could not load the page: %v", err)
		r.unable("browserError", "WebMCP could not be checked: %v", err)
		return
	}
	r.step("fetch", "Navigate to "+s.target.String(), neutral, "Loaded page to detect WebMCP tool registrations")
	tools := res.Tools
	for _, f := range forms {
		dup := false
		for _, t := range tools {
			dup = dup || t.Name == f.ToolName
		}
		if !dup {
			tools = append(tools, WebMCPTool{Name: f.ToolName, Description: f.ToolDescription, Via: "form[toolname]"})
		}
	}
	r.detail("toolCount", len(tools))
	r.detail("nativeApi", res.Native)
	if len(tools) == 0 {
		r.step("parse", "Check imperative and declarative WebMCP APIs", negative, "No registerTool()/provideContext() calls and no form[toolname] on page load")
		r.fail("noToolsDetected", "No WebMCP tools detected on page load")
		return
	}
	r.detail("tools", tools)
	names := make([]string, 0, len(tools))
	via := map[string]bool{}
	for _, t := range tools {
		names = append(names, t.Name)
		via[t.Via] = true
	}
	var apis []string
	for _, v := range []string{"document.modelContext", "navigator.modelContext", "form[toolname]"} {
		if via[v] {
			apis = append(apis, v)
		}
	}
	r.step("parse", "Check imperative and declarative WebMCP APIs", positive, "Found %s via %s", plural(len(tools), "tool", "tools"), strings.Join(apis, ", "))
	if !res.Native {
		r.step("parse", "Browser support", neutral, "This Chrome has no native WebMCP API; registrations were recorded through a stand-in modelContext object")
	}
	r.pass("toolsDetected", "Found %s via %s: %s", plural(len(tools), "WebMCP tool", "WebMCP tools"), strings.Join(apis, ", "), strings.Join(names, ", "))
}

var urnAIR = regexp.MustCompile(`^urn:air:[a-z0-9.-]+\.[a-z]{2,}(:[^:\s]+){2,}$`)

func checkARD(s *scan, r *Result) {
	manifestURL, source := s.origin+"/.well-known/ai-catalog.json", "well-known"
	var pointers []string
	if rb, _ := s.robotsTxt(); rb != nil && len(rb.Agentmaps) > 0 {
		r.step("parse", "Extract Agentmap directives from robots.txt", positive, "Found %s", plural(len(rb.Agentmaps), "Agentmap directive", "Agentmap directives"))
		pointers = append(pointers, s.resolve(rb.Agentmaps[0]))
	} else {
		r.step("parse", "Extract Agentmap directives from robots.txt", neutral, "No Agentmap directive in robots.txt")
	}
	if links := s.homeDoc().LinksWithRel("ai-catalog"); len(links) > 0 {
		r.step("parse", `Extract <link rel="ai-catalog"> from page head`, positive, "Found %s", plural(len(links), "catalog link", "catalog links"))
		pointers = append(pointers, s.resolve(links[0].Href))
	} else {
		r.step("parse", `Extract <link rel="ai-catalog"> from page head`, neutral, "No ai-catalog link in the page head")
	}
	r.detail("hasAgentmapDirective", len(pointers) > 0)

	resp := s.c.Get(s.ctx, manifestURL, acceptJSON)
	m, ok := jsonObject(resp)
	if ok {
		r.fetched("GET /.well-known/ai-catalog.json", resp, positive, "Received %d with valid JSON response", resp.Status)
	} else {
		r.fetched("GET /.well-known/ai-catalog.json", resp, negative, "%s", whyNotJSON("/.well-known/ai-catalog.json", resp))
		for _, p := range pointers {
			if p == manifestURL {
				continue
			}
			alt := s.c.Get(s.ctx, p, acceptJSON)
			if am, aok := jsonObject(alt); aok {
				r.fetched("GET "+pathOf(p), alt, positive, "Manifest found at the advertised location %s", p)
				m, ok, resp, source = am, true, alt, "advertised"
				break
			}
			r.fetched("GET "+pathOf(p), alt, negative, "%s", whyNotJSON(p, alt))
		}
	}

	// DNS pointers are reported, never required.
	for _, domain := range s.dnsDomains()[:1] {
		if reply, dr := s.doh("_catalog._agents."+domain, "TXT"); reply != nil {
			if len(reply.Answer) > 0 {
				r.fetched("DoH TXT _catalog._agents."+domain, dr, positive, "Found catalog TXT record: %s", reply.Answer[0].Data)
			} else {
				r.fetched("DoH TXT _catalog._agents."+domain, dr, neutral, "No TXT answers (%s)", rcodeName(reply.Status))
			}
		}
		if reply, dr := s.doh("_search._agents."+domain, "SRV"); reply != nil {
			if len(reply.Answer) > 0 {
				r.fetched("DoH SRV _search._agents."+domain, dr, positive, "Found search SRV record: %s", reply.Answer[0].Data)
			} else {
				r.fetched("DoH SRV _search._agents."+domain, dr, neutral, "No SRV answers (%s)", rcodeName(reply.Status))
			}
		}
	}

	if !ok {
		r.fail("notFound", "ARD capability manifest not found")
		return
	}
	entries := arr(m, "entries")
	if str(m, "specVersion") == "" || len(entries) == 0 {
		r.step("validate", "Validate manifest structure", negative, "Manifest needs a specVersion string and a non-empty entries array")
		r.fail("invalid", "ARD capability manifest is missing specVersion or entries")
		return
	}
	valid, conformant := 0, 0
	var issues []string
	for i, e := range entries {
		em, _ := e.(map[string]any)
		if em == nil {
			continue
		}
		_, hasURL := em["url"]
		_, hasData := em["data"]
		switch {
		case str(em, "identifier") == "" || str(em, "displayName") == "" || str(em, "type") == "":
			issues = append(issues, fmt.Sprintf("entry %d lacks identifier, displayName or type", i+1))
		case hasURL == hasData:
			issues = append(issues, fmt.Sprintf("entry %d must have exactly one of url or data", i+1))
		default:
			valid++
		}
		if urnAIR.MatchString(str(em, "identifier")) {
			conformant++
		}
	}
	host := obj(m, "host")
	r.detail("manifestSource", source)
	r.detail("contentType", resp.Header.Get("Content-Type"))
	r.detail("specVersion", str(m, "specVersion"))
	r.detail("hostDisplayName", str(host, "displayName"))
	r.detail("hostIdentifier", str(host, "identifier"))
	r.detail("entryCount", len(entries))
	r.detail("validEntries", valid)
	r.detail("corsAllowsAnyOrigin", resp.Header.Get("Access-Control-Allow-Origin") == "*")
	if len(issues) > 0 {
		r.detail("entryIssues", issues)
	}
	outcome := positive
	if valid == 0 {
		outcome = negative
	}
	r.step("validate", "Validate manifest entries", outcome, "%d of %d entries valid; %d use a conformant urn:air identifier", valid, len(entries), conformant)
	if valid == 0 {
		r.fail("invalid", "ARD capability manifest found, but none of its entries is valid")
		return
	}
	r.pass("found", "ARD capability manifest found with %s", plural(len(entries), "agentic resource", "agentic resources"))
}

func checkPoppy(s *scan, r *Result) {
	const path = "/.well-known/poppy.json"
	resp := s.get(path, acceptJSON)
	m, ok := jsonObject(resp)
	if !ok {
		r.fetched("GET "+path, resp, negative, "%s", whyNotJSON(path, resp))
		if resp.Err != nil {
			r.unable("unreachable", "Personal Agent Protocol manifest could not be fetched: %s", httpx.ErrText(resp.Err))
			return
		}
		r.fail("notFound", "Personal Agent Protocol manifest not found")
		return
	}
	r.fetched("GET "+path, resp, positive, "Received JSON manifest")
	r.detail("manifestDetected", true)
	version := str(m, "protocol_version")
	org := obj(m, "organization")
	domain := strings.ToLower(str(org, "domain"))
	r.detail("protocolVersion", version)
	r.detail("organizationName", str(org, "name"))
	r.detail("organizationDomain", domain)
	if version != "" && !strings.HasPrefix(version, "0.") {
		r.step("validate", "Validate Poppy manifest", neutral, "protocol_version %s is newer than the 0.x draft this check understands", version)
		r.unable("unsupportedVersion", "Personal Agent Protocol version %s is not supported by this check", version)
		return
	}
	var issues []string
	if version == "" {
		issues = append(issues, "protocol_version is missing")
	}
	if str(org, "name") == "" {
		issues = append(issues, "organization.name is missing")
	}
	// The domain must be the host that served the manifest, ignoring www.
	finalHost := s.host
	if u, err := url.Parse(resp.URL); err == nil {
		finalHost = strings.ToLower(u.Hostname())
	}
	if domain == "" {
		issues = append(issues, "organization.domain is missing")
	} else if strings.TrimPrefix(domain, "www.") != strings.TrimPrefix(finalHost, "www.") {
		issues = append(issues, "organization.domain "+domain+" does not match "+finalHost)
	}
	var interfaces []string
	needsIssuer := false
	agent, apis, web := obj(m, "agent"), arr(m, "apis"), obj(m, "web")
	if agent != nil {
		interfaces = append(interfaces, "agent")
		needsIssuer = needsIssuer || len(arr(agent, "protocols")) > 0
	}
	if len(apis) > 0 {
		interfaces = append(interfaces, "apis")
		needsIssuer = true
	}
	if _, hasWeb := m["web"]; hasWeb {
		interfaces = append(interfaces, "web")
		needsIssuer = needsIssuer || str(web, "browser_session_endpoint") != ""
	}
	if len(interfaces) == 0 {
		issues = append(issues, "no interface declared (agent, apis or web)")
	}
	r.detail("interfaces", interfaces)
	if len(issues) > 0 {
		r.step("validate", "Validate Poppy manifest", negative, "%s", strings.Join(issues, "; "))
		r.detail("issuerValidation", "notChecked")
		r.fail("invalid", "Personal Agent Protocol manifest is invalid: %s", strings.Join(issues, "; "))
		return
	}
	r.step("validate", "Validate Poppy manifest", positive, "Required discovery fields and domain binding are valid")

	auth := obj(m, "auth")
	issuer := str(auth, "issuer")
	if issuer == "" {
		if needsIssuer {
			r.step("validate", "Validate Poppy OAuth binding", negative, "Declared agent/API interfaces require auth.issuer")
			r.detail("issuerValidation", "invalid")
			r.fail("issuerMissing", "Personal Agent Protocol manifest declares interfaces that need auth.issuer, but has none")
			return
		}
		r.detail("issuerValidation", "notRequired")
		r.pass("found", "Personal Agent Protocol discovery is valid")
		return
	}
	// RFC 8414: metadata for https://host/tenant lives at
	// https://host/.well-known/oauth-authorization-server/tenant.
	iu, err := url.Parse(issuer)
	if err != nil || iu.Scheme != "https" || iu.Host == "" {
		r.step("validate", "Validate Poppy OAuth binding", negative, "auth.issuer %q is not an HTTPS URL", issuer)
		r.detail("issuerValidation", "invalid")
		r.fail("issuerInvalid", "Personal Agent Protocol auth.issuer is not an HTTPS URL")
		return
	}
	metaURL := "https://" + iu.Host + "/.well-known/oauth-authorization-server" + strings.TrimSuffix(iu.Path, "/")
	asResp := s.c.Get(s.ctx, metaURL, acceptJSON)
	as, asOK := jsonObject(asResp)
	if !asOK {
		r.fetched("GET "+pathOf(metaURL), asResp, negative, "%s", whyNotJSON(metaURL, asResp))
		r.detail("issuerValidation", "unverified")
		if asResp.Err != nil {
			r.unable("issuerUnreachable", "Personal Agent Protocol issuer metadata could not be fetched: %s", httpx.ErrText(asResp.Err))
			return
		}
		r.fail("issuerUnverified", "Personal Agent Protocol issuer does not publish Authorization Server metadata at %s", metaURL)
		return
	}
	r.fetched("GET "+pathOf(metaURL), asResp, positive, "Received Authorization Server metadata")
	var bind []string
	if str(as, "issuer") != issuer {
		bind = append(bind, "issuer "+str(as, "issuer")+" does not match auth.issuer "+issuer)
	}
	if !containsFold(strs(as, "poppy_domains"), domain) {
		bind = append(bind, "poppy_domains does not contain "+domain)
	}
	required := []string{"token_endpoint", "revocation_endpoint"}
	if auth["direct"] != nil {
		required = append(required, "authorization_endpoint")
	}
	if auth["device"] != nil {
		required = append(required, "device_authorization_endpoint")
	}
	for _, k := range required {
		if !strings.HasPrefix(str(as, k), "https://") {
			bind = append(bind, k+" is missing or not HTTPS")
		}
	}
	if len(bind) > 0 {
		r.step("validate", "Validate Poppy OAuth binding", negative, "%s", strings.Join(bind, "; "))
		r.detail("issuerValidation", "invalid")
		r.fail("issuerInvalid", "Personal Agent Protocol issuer binding is invalid: %s", strings.Join(bind, "; "))
		return
	}
	r.step("validate", "Validate Poppy OAuth binding", positive, "Issuer, poppy_domains, and required endpoints are valid")
	r.detail("issuerValidation", "verified")
	r.pass("found", "Personal Agent Protocol discovery is valid")
}
