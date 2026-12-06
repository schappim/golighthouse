package agentready

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golighthouse/internal/httpx"
)

const robotsSample = `# comment
User-agent: *
Content-Signal: ai-train=no, search=yes, ai-input=yes
Allow: /
Disallow: /admin

User-agent: GPTBot
User-agent: ClaudeBot
Disallow: /private/
Allow: /private/ok$

Sitemap: https://example.com/sitemap.xml
Agentmap: https://example.com/.well-known/ai-catalog.json
`

func TestParseRobots(t *testing.T) {
	r := ParseRobots([]byte(robotsSample))
	if len(r.Groups) != 2 || r.UserAgents != 3 {
		t.Fatalf("groups=%d agents=%d", len(r.Groups), r.UserAgents)
	}
	if len(r.Sitemaps) != 1 || len(r.Agentmaps) != 1 {
		t.Fatalf("sitemaps=%v agentmaps=%v", r.Sitemaps, r.Agentmaps)
	}
	if len(r.Signals) != 1 || r.Signals[0].AITrain != "no" || r.Signals[0].Search != "yes" || r.Signals[0].UserAgent != "*" {
		t.Fatalf("signals=%+v", r.Signals)
	}
	rules, explicit := r.GroupFor("gptbot")
	if !explicit || len(rules) != 2 {
		t.Fatalf("gptbot rules=%v explicit=%v", rules, explicit)
	}
	for path, want := range map[string]bool{"/": true, "/private/x": false, "/private/ok": true, "/private/ok/more": false} {
		if got := Allowed(rules, path); got != want {
			t.Errorf("Allowed(%q)=%v, want %v", path, got, want)
		}
	}
	wild, _ := r.GroupFor("*")
	if Allowed(wild, "/admin/users") || !Allowed(wild, "/products") {
		t.Error("wildcard rules misapplied")
	}
}

func TestParseLinkHeaders(t *testing.T) {
	links := ParseLinkHeaders([]string{
		`</openapi.json>; rel="service-desc"; type="application/openapi+json", </llms.txt>; rel="llms-txt"`,
		`<https://x.test/a,b>; rel="describedby api-catalog"`,
	})
	if len(links) != 4 {
		t.Fatalf("got %d links: %+v", len(links), links)
	}
	if links[0].Type != "application/openapi+json" || links[2].Href != "https://x.test/a,b" {
		t.Errorf("links=%+v", links)
	}
	if names := relNames(agentRelations(links)); strings.Join(names, ",") != "service-desc,describedby,api-catalog" {
		t.Errorf("agent relations=%v", names)
	}
}

func TestParseSVCB(t *testing.T) {
	rec, err := ParseSVCB(`1 example.com. mandatory=alpn,port alpn="a2a,h2" port=443 key65400="x"`)
	if err != nil || rec.Priority != 1 || rec.Target != "example.com" || rec.Port != 443 ||
		strings.Join(rec.ALPN, ",") != "a2a,h2" || len(rec.CustomParamKeys) != 1 {
		t.Fatalf("rec=%+v err=%v", rec, err)
	}
	// 1 example.com. alpn=h2 port=443 in RFC 3597 generic form.
	wire := `\# 26 0001 076578616d706c6503636f6d00 0001 0003 026832 0003 0002 01bb`
	rec, err = ParseSVCB(wire)
	if err != nil || rec.Target != "example.com" || rec.Port != 443 || strings.Join(rec.ALPN, ",") != "h2" {
		t.Fatalf("wire rec=%+v err=%v", rec, err)
	}
}

func TestFrontMatterAgent(t *testing.T) {
	md := "---\ntitle: x\nagent:\n  instructions: \"use it\"\n  endpoint: \"https://x.test/.well-known/search?q={query}\"\nother: y\n---\n# Hi\n"
	ep, instr := frontMatterAgent([]byte(md))
	if ep != "https://x.test/.well-known/search?q={query}" || !instr {
		t.Fatalf("endpoint=%q instructions=%v", ep, instr)
	}
}

// site serves a fully agent-ready site, or with bare=true one with nothing.
func site(t *testing.T, bare bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var base string
	text := func(path, ctype, body string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", ctype)
			fmt.Fprint(w, strings.ReplaceAll(body, "BASE", base))
		})
	}
	mux.HandleFunc("/dns", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/dns-json")
		q := r.URL.Query()
		if !bare && q.Get("type") == "SVCB" && strings.HasPrefix(q.Get("name"), "_mcp._agents.") {
			fmt.Fprintf(w, `{"Status":0,"AD":true,"Answer":[{"name":%q,"type":64,"TTL":60,"data":"1 example.com. alpn=mcp,h2 port=443"},{"name":%q,"type":46,"TTL":60,"data":"sig"}]}`, q.Get("name"), q.Get("name"))
			return
		}
		fmt.Fprint(w, `{"Status":3,"AD":false}`)
	})
	if bare {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/" {
				// Like a single-page app: every path answers 200 with HTML.
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprint(w, "<!doctype html><html><body>app</body></html>")
				return
			}
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<!doctype html><html><head><title>Bare</title></head><body>hello</body></html>")
		})
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		return srv
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Add("Link", `</.well-known/api-catalog>; rel="api-catalog"`)
		if strings.Contains(r.Header.Get("Accept"), "text/markdown") {
			w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
			fmt.Fprintf(w, "---\nagent:\n  endpoint: \"%s/.well-known/search?q={query}\"\n---\n# Home\n", base)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<!doctype html><html><head><meta name="agent:endpoint" content="%s/.well-known/search?q={query}"><link rel="ai-catalog" href="/.well-known/ai-catalog.json"></head><body><form toolname="search" tooldescription="Search"><input name="q"></form></body></html>`, base)
	})
	text("/robots.txt", "text/plain", "User-agent: *\nAllow: /\nContent-Signal: ai-train=no, search=yes\n\nUser-agent: GPTBot\nDisallow: /x\n\nSitemap: BASE/sitemap.xml\n")
	text("/sitemap.xml", "application/xml", `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>BASE/</loc></url></urlset>`)
	mux.HandleFunc("/.well-known/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown")
		w.Header().Set("Accept-Query", "text/plain")
		fmt.Fprintf(w, "# Search results for: %q\n", r.URL.Query().Get("q"))
	})
	text("/llms.txt", "text/plain", "# Site\n")
	text("/.well-known/http-message-signatures-directory", "application/http-message-signatures-directory+json", `{"keys":[{"kty":"OKP","crv":"Ed25519","x":"abc"}]}`)
	text("/.well-known/api-catalog", "application/linkset+json", `{"linkset":[{"anchor":"BASE/api","service-desc":[{"href":"BASE/openapi.json"}]}]}`)
	text("/.well-known/oauth-authorization-server", "application/json", `{"issuer":"BASE","token_endpoint":"BASE/token","agent_auth":{"skill":"BASE/auth.md","register_uri":"BASE/agent/identity","revocation_uri":"BASE/oauth/revoke","events_supported":["https://schemas.workos.com/agent-auth/events/revocation"],"identity_types_supported":["identity_assertion"],"identity_assertion":{"assertion_types_supported":["urn:ietf:params:oauth:token-type:id-jag"],"credential_types_supported":["access_token"]}}}`)
	text("/.well-known/oauth-protected-resource", "application/json", `{"resource":"BASE","authorization_servers":["BASE"]}`)
	text("/auth.md", "text/markdown", "# auth.md for Test\n\nPOST /auth/login to sign in.\n")
	text("/.well-known/mcp/server-card.json", "application/json", `{"serverInfo":{"name":"test","version":"1.0.0"},"transport":{"type":"streamable-http","url":"BASE/mcp"},"capabilities":{"tools":{}}}`)
	text("/.well-known/agent-card.json", "application/json", `{"name":"Test Agent","version":"1.0.0","description":"d","url":"BASE/a2a","skills":[{"id":"s","name":"S","description":"d"}],"capabilities":{"extensions":[{"uri":"https://github.com/google-agentic-commerce/ap2/tree/v0.1"}]}}`)
	text("/.well-known/agent-skills/index.json", "application/json", `{"$schema":"https://schemas.agentskills.io/discovery/0.2.0/schema.json","skills":[{"name":"s","type":"skill-md","description":"d","url":"/s/SKILL.md","digest":"sha256:00"}]}`)
	text("/.well-known/ai-catalog.json", "application/json", `{"specVersion":"1.0","host":{"displayName":"T","identifier":"did:web:example.com"},"entries":[{"identifier":"urn:air:example.com:mcp:test","displayName":"T","type":"application/mcp-server-card+json","url":"BASE/.well-known/mcp/server-card.json"}]}`)
	text("/.well-known/poppy.json", "application/json", `{"protocol_version":"0.1","organization":{"name":"T","domain":"127.0.0.1"},"web":{}}`)
	mux.HandleFunc("/api", func(w http.ResponseWriter, r *http.Request) {
		// base64 of {"x402Version":2,"accepts":[{"scheme":"exact"}]}
		w.Header().Set("Payment-Required", "eyJ4NDAyVmVyc2lvbiI6MiwiYWNjZXB0cyI6W3sic2NoZW1lIjoiZXhhY3QifV19")
		w.WriteHeader(http.StatusPaymentRequired)
	})
	text("/openapi.json", "application/json", `{"openapi":"3.1.0","paths":{"/pay":{"post":{"x-payment-info":{"intent":"charge","method":"stripe","amount":"100"}}}}}`)
	text("/.well-known/ucp", "application/json", `{"ucp":{"version":"2026-04-08","services":{}}}`)
	text("/.well-known/acp.json", "application/json", `{"protocol":{"name":"acp","version":"2026-01-30"},"api_base_url":"BASE/api","transports":["rest"],"capabilities":{"services":["checkout"]}}`)
	srv := httptest.NewServer(mux)
	base = srv.URL
	t.Cleanup(srv.Close)
	return srv
}

func scanSite(t *testing.T, srv *httptest.Server, opts Options) *Report {
	t.Helper()
	u, _ := url.Parse(srv.URL + "/")
	opts.Client = httpx.New("golighthouse-test", 5*time.Second)
	opts.DoHResolver = srv.URL + "/dns"
	opts.BazaarURL = "-"
	return Scan(context.Background(), u, opts)
}

func TestScanReadySite(t *testing.T) {
	rep := scanSite(t, site(t, false), Options{})
	for _, res := range rep.Ordered() {
		// llms-full.txt is not served; everything else should pass.
		if res.ID == "llmsFullTxt" {
			continue
		}
		if res.Status != Pass {
			t.Errorf("%s: %s (%s)", res.ID, res.Status, res.Message)
		}
	}
	if rep.Score != 100 || rep.Level != 5 || rep.NextLevel != nil {
		t.Errorf("score=%d level=%d next=%+v", rep.Score, rep.Level, rep.NextLevel)
	}
	if !rep.IsCommerce {
		t.Error("a site with commerce protocols should count as commerce")
	}
	if len(rep.Ordered()) != len(Checks()) {
		t.Errorf("ran %d of %d checks", len(rep.Ordered()), len(Checks()))
	}
}

func TestScanBareSite(t *testing.T) {
	rep := scanSite(t, site(t, true), Options{})
	if rep.Score != 0 || rep.Level != 0 {
		t.Errorf("score=%d level=%d", rep.Score, rep.Level)
	}
	for _, res := range rep.Ordered() {
		if res.Status == Pass {
			t.Errorf("%s passed on a site that serves HTML for every path: %s", res.ID, res.Message)
		}
		if res.Status == Fail && res.Fix == "" {
			t.Errorf("%s failed without a fix", res.ID)
		}
		if res.Category == CatCommerce && res.Status != Neutral {
			t.Errorf("%s should be neutral on a non-commerce site, got %s", res.ID, res.Status)
		}
	}
	if rep.NextLevel == nil || rep.NextLevel.Level != 1 {
		t.Errorf("next level=%+v", rep.NextLevel)
	}
	if !strings.Contains(rep.FixPrompt(false), "## robots.txt") {
		t.Error("fix prompt lacks the robots.txt section")
	}
}

// A site that advertises a search endpoint on another host still passes on
// its own /.well-known/search, and a broken advertised endpoint is reported.
func TestSearchAdvertisedElsewhere(t *testing.T) {
	broken := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(broken.Close)
	mux := http.NewServeMux()
	mux.HandleFunc("/{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprintf(w, `<html><head><meta name="agent:endpoint" content="%s/.well-known/search?q={query}"></head></html>`, broken.URL)
	})
	mux.HandleFunc("/.well-known/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/markdown")
		fmt.Fprint(w, "# Search results for: \"about\"\n")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	res := scanSite(t, srv, Options{Only: []string{"searchForAgents"}}).Get("searchForAgents")
	if res.Status != Pass || res.Code != "check.searchForAgents.foundAdvertisedBroken" {
		t.Fatalf("status=%s code=%s message=%s", res.Status, res.Code, res.Message)
	}
}

func TestOnlyMarksReportPartial(t *testing.T) {
	rep := scanSite(t, site(t, false), Options{Only: []string{"robotsTxt", "SITEMAP"}})
	if len(rep.Ordered()) != 2 || !rep.Partial {
		t.Fatalf("ran %d checks, partial=%v", len(rep.Ordered()), rep.Partial)
	}
}

func TestLevels(t *testing.T) {
	mk := func(pass ...string) *Report {
		rep := &Report{}
		for _, c := range Checks() {
			st := Fail
			for _, p := range pass {
				if p == c.ID {
					st = Pass
				}
			}
			rep.ordered = append(rep.ordered, &Result{ID: c.ID, Category: c.Category, Scored: c.Scored, Status: st})
		}
		score(rep)
		return rep
	}
	cases := []struct {
		want int
		pass []string
	}{
		{0, []string{"robotsTxt"}},
		{1, []string{"robotsTxt", "sitemap"}},
		{2, []string{"robotsTxt", "sitemap", "robotsTxtAiRules", "contentSignals"}},
		{3, []string{"robotsTxt", "linkHeaders", "robotsTxtAiRules", "contentSignals", "markdownNegotiation"}},
		{4, []string{"robotsTxt", "sitemap", "robotsTxtAiRules", "contentSignals", "markdownNegotiation", "agentSkills"}},
		{5, []string{"robotsTxt", "sitemap", "robotsTxtAiRules", "contentSignals", "markdownNegotiation", "agentSkills", "webBotAuth", "authMd"}},
	}
	for _, c := range cases {
		if got := mk(c.pass...); got.Level != c.want {
			t.Errorf("pass=%v: level %d, want %d", c.pass, got.Level, c.want)
		}
	}
	// 12 of the 13 scored checks is the 92 that Cloudflare shows.
	rep := mk("robotsTxt", "sitemap", "linkHeaders", "markdownNegotiation", "robotsTxtAiRules", "contentSignals",
		"webBotAuth", "apiCatalog", "mcpServerCard", "agentSkills", "webMcp", "ard")
	if rep.Score != 92 {
		t.Errorf("score=%d, want 92", rep.Score)
	}
}

func TestScanPages(t *testing.T) {
	srv := site(t, false)
	sum := ScanPages(context.Background(), []string{srv.URL + "/", srv.URL + "/missing"}, PageOptions{Client: httpx.New("t", 5*time.Second)})
	if sum.Pages != 2 || sum.Reachable != 1 || sum.Markdown != 1 || sum.LinkHeaders != 1 {
		t.Fatalf("summary=%+v", sum)
	}
	if sum.Results[1].Error == "" {
		t.Error("a 404 page should carry an error")
	}
}

// The agent_auth rules of Cloudflare's scanner. The first case is the
// metadata isitquantumready.com served when Cloudflare reported "auth.md
// exists but agent_auth metadata was not found".
func TestAuthMdAgentAuth(t *testing.T) {
	const cloudflareFailed = `{"skill":"BASE/auth.md","register_uri":"BASE/agent/identity","claim_uri":"BASE/agent/identity/claim","revocation_uri":"BASE/oauth/revoke","identity_types_supported":["service_auth","identity_assertion"],"identity_assertion":{"assertion_types_supported":["verified_email"]},"credential_types_supported":["access_token","identity_assertion"]}`
	for _, tc := range []struct {
		name, as, status, wantStep string
	}{
		{"credential types outside identity_assertion", `{"issuer":"BASE","agent_auth":` + cloudflareFailed + `}`, "fail", "identity_assertion requires identity_assertion.credential_types_supported"},
		{"verified email complete", `{"issuer":"BASE","agent_auth":{"skill":"BASE/auth.md","register_uri":"BASE/r","claim_uri":"BASE/c","identity_types_supported":["service_auth","identity_assertion"],"identity_assertion":{"assertion_types_supported":["verified_email"],"credential_types_supported":["access_token"]}}}`, "pass", "identity_assertion (verified email)"},
		{"verified email without claim_uri", `{"issuer":"BASE","agent_auth":{"skill":"BASE/auth.md","register_uri":"BASE/r","identity_types_supported":["identity_assertion"],"identity_assertion":{"assertion_types_supported":["verified_email"],"credential_types_supported":["access_token"]}}}`, "fail", "verified_email requires agent_auth.claim_uri"},
		{"ID-JAG without revocation warns but passes", `{"issuer":"BASE","agent_auth":{"skill":"BASE/auth.md","register_uri":"BASE/r","identity_types_supported":["identity_assertion"],"identity_assertion":{"assertion_types_supported":["urn:ietf:params:oauth:token-type:id-jag"],"credential_types_supported":["access_token"]}}}`, "pass", "no revocation_uri for ID-JAG"},
		{"anonymous complete", `{"issuer":"BASE","agent_auth":{"skill":"BASE/auth.md","register_uri":"BASE/r","claim_uri":"BASE/c","identity_types_supported":["anonymous"],"anonymous":{"credential_types_supported":["access_token"]}}}`, "pass", "anonymous"},
		{"service_auth alone is not a complete method", `{"issuer":"BASE","agent_auth":{"skill":"BASE/auth.md","register_uri":"BASE/r","identity_types_supported":["service_auth"]}}`, "fail", "no complete registration method"},
		{"missing register_uri", `{"issuer":"BASE","agent_auth":{"skill":"BASE/auth.md","claim_uri":"BASE/c","identity_types_supported":["anonymous"],"anonymous":{"credential_types_supported":["access_token"]}}}`, "fail", "agent_auth.register_uri is missing"},
		{"issuer not advertised", `{"issuer":"https://other.example","agent_auth":{"skill":"BASE/auth.md","register_uri":"BASE/r","claim_uri":"BASE/c","identity_types_supported":["anonymous"],"anonymous":{"credential_types_supported":["access_token"]}}}`, "fail", "is not one of the Protected Resource Metadata's authorization_servers"},
		{"no agent_auth block", `{"issuer":"BASE"}`, "fail", "no agent_auth block"},
		{"no OAuth metadata: self-contained auth.md is enough", "", "pass", "Documents 1 endpoint"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var base string
			mux := http.NewServeMux()
			mux.HandleFunc("/auth.md", func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
				fmt.Fprint(w, "# example auth.md\n\nPOST /agent/identity to register.\n")
			})
			if tc.as != "" {
				mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprintf(w, `{"resource":"%s","authorization_servers":["%s"]}`, base, base)
				})
				mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					fmt.Fprint(w, strings.ReplaceAll(tc.as, "BASE", base))
				})
			}
			srv := httptest.NewServer(mux)
			defer srv.Close()
			base = srv.URL
			rep := scanSite(t, srv, Options{Only: []string{"authMd"}})
			res := rep.Ordered()[0]
			if string(res.Status) != tc.status {
				t.Errorf("status %s (%s), want %s", res.Status, res.Message, tc.status)
			}
			if tc.status == "fail" && res.Message != "auth.md exists but agent_auth metadata was not found" {
				t.Errorf("message %q", res.Message)
			}
			var steps []string
			for _, ev := range res.Evidence {
				steps = append(steps, ev.Finding.Summary)
			}
			if !strings.Contains(strings.Join(steps, "\n"), tc.wantStep) {
				t.Errorf("no step mentions %q:\n%s", tc.wantStep, strings.Join(steps, "\n"))
			}
		})
	}
}
