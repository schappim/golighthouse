package agentready

// Check describes one check.
type Check struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	// Scored checks count toward the category and overall percentage.
	Scored bool `json:"scored"`
	// Optional checks are reported but never lower the percentage.
	Optional bool `json:"optional"`
	// Extra checks are not part of Cloudflare's scanner.
	Extra bool `json:"extra,omitempty"`
	// Browser checks load the page in Chrome.
	Browser bool   `json:"browser,omitempty"`
	Summary string `json:"summary"`
	Spec    string `json:"spec"`
	Fix     string `json:"fix"`

	// After names a check whose fetched data this one reuses; it runs
	// after the concurrent pass.
	After string               `json:"-"`
	Run   func(*scan, *Result) `json:"-"`
}

// Checks returns every check in display order.
func Checks() []Check { return registry }

// FindCheck returns the check with this id, or nil.
func FindCheck(id string) *Check {
	for i := range registry {
		if registry[i].ID == id {
			return &registry[i]
		}
	}
	return nil
}

var registry = []Check{
	// Discoverability
	{ID: "robotsTxt", Name: "robots.txt", Category: CatDiscoverability, Scored: true, Run: checkRobotsTxt,
		Summary: "/robots.txt exists, is plain text and has User-agent rules",
		Spec:    "https://www.rfc-editor.org/rfc/rfc9309",
		Fix:     "Serve /robots.txt as text/plain with HTTP 200. Give it at least one User-agent group with Allow/Disallow rules, and a Sitemap: line pointing at your sitemap."},
	{ID: "sitemap", Name: "Sitemap", Category: CatDiscoverability, Scored: true, Run: checkSitemap,
		Summary: "An XML sitemap is listed in robots.txt or served at /sitemap.xml",
		Spec:    "https://www.sitemaps.org/protocol.html",
		Fix:     "Publish an XML sitemap (a <urlset> of <url><loc> entries, or a <sitemapindex>) at /sitemap.xml and reference it from robots.txt with a Sitemap: line."},
	{ID: "linkHeaders", Name: "Link headers", Category: CatDiscoverability, Scored: true, Run: checkLinkHeaders,
		Summary: "The page's Link response header points at machine-readable resources",
		Spec:    "https://www.rfc-editor.org/rfc/rfc8288",
		Fix:     `Add a Link response header to the homepage using a registered relation an agent can follow: api-catalog, service-desc, service-doc or describedby. Example: Link: </.well-known/api-catalog>; rel="api-catalog".`},
	{ID: "dnsAid", Name: "DNS for AI Discovery (DNS-AID)", Category: CatDiscoverability, Scored: true, Run: checkDNSAID,
		Summary: "SVCB/HTTPS records under _agents.<domain>, signed with DNSSEC",
		Spec:    "https://datatracker.ietf.org/doc/draft-mozleywilliams-dnsop-dnsaid/",
		Fix:     `Publish ServiceMode SVCB (or HTTPS) records under the _agents namespace, e.g. "_index._agents.example.com. 3600 IN SVCB 1 example.com. alpn=h2 port=443 mandatory=alpn,port", plus _mcp and _a2a where you run those. Then sign the zone with DNSSEC and publish the DS record at your registrar, so validating resolvers return AD=true.`},

	// Content
	{ID: "markdownNegotiation", Name: "Markdown negotiation", Category: CatContent, Scored: true, Run: checkMarkdownNegotiation,
		Summary: "The page is served as Markdown when asked with Accept: text/markdown",
		Spec:    "https://developers.cloudflare.com/fundamentals/reference/markdown-for-agents/",
		Fix:     "When a request carries Accept: text/markdown, respond with a Markdown version of the page and Content-Type: text/markdown (add Vary: Accept, and x-markdown-tokens if you can count tokens). Keep HTML as the default."},
	{ID: "searchForAgents", Name: "Search for Agents", Category: CatContent, Optional: true, Run: checkSearchForAgents,
		Summary: "A site-wide search endpoint at /.well-known/search that returns Markdown",
		Spec:    "https://developers.cloudflare.com/ai-search/how-to/search-for-agents/",
		Fix:     `Serve GET /.well-known/search?q={query} returning Markdown that starts with '# Search results for: "<query>"', with Content-Type: text/markdown and an Accept-Query header. Advertise it with <meta name="agent:endpoint" content="https://YOUR-SITE/.well-known/search?q={query}"> and, on Markdown pages, an agent: block in the front-matter.`},
	{ID: "llmsTxt", Name: "llms.txt", Category: CatContent, Optional: true, Extra: true, Run: checkLLMSTxt("/llms.txt", "llms.txt"),
		Summary: "/llms.txt gives language models a Markdown overview of the site",
		Spec:    "https://llmstxt.org/",
		Fix:     "Publish /llms.txt: a Markdown file with an H1 site name, a short blockquote summary and sections of links to your most useful pages."},
	{ID: "llmsFullTxt", Name: "llms-full.txt", Category: CatContent, Optional: true, Extra: true, Run: checkLLMSTxt("/llms-full.txt", "llms-full.txt"),
		Summary: "/llms-full.txt holds the site's full content in one Markdown file",
		Spec:    "https://llmstxt.org/",
		Fix:     "Publish /llms-full.txt with the full text of your key pages as one Markdown document."},

	// Bot Access Control
	{ID: "robotsTxtAiRules", Name: "AI bot rules in robots.txt", Category: CatBots, Scored: true, Run: checkAIRules,
		Summary: "robots.txt has rules for AI crawlers (GPTBot, ClaudeBot, OAI-SearchBot...)",
		Spec:    "https://www.rfc-editor.org/rfc/rfc9309",
		Fix:     "Add User-agent groups for the AI crawlers you care about, with Allow/Disallow rules that match your policy: search crawlers (OAI-SearchBot, Claude-SearchBot, PerplexityBot), training crawlers (GPTBot, ClaudeBot, Google-Extended, Applebot-Extended, CCBot) and user-triggered fetchers (ChatGPT-User, Claude-User, Perplexity-User)."},
	{ID: "contentSignals", Name: "Content Signals in robots.txt", Category: CatBots, Scored: true, Run: checkContentSignals,
		Summary: "robots.txt declares ai-train, search and ai-input preferences",
		Spec:    "https://contentsignals.org/",
		Fix:     "Add a Content-Signal line under the relevant User-agent group in robots.txt, e.g. Content-Signal: ai-train=no, search=yes, ai-input=yes."},
	{ID: "webBotAuth", Name: "Web Bot Auth request signing", Category: CatBots, Scored: true, Run: checkWebBotAuth,
		Summary: "A JWKS at /.well-known/http-message-signatures-directory for signed bot requests",
		Spec:    "https://datatracker.ietf.org/wg/webbotauth/about/",
		Fix:     `Only needed if your site sends bot or agent requests. Publish a JWKS ({"keys":[{"kty":"OKP","crv":"Ed25519",...}]}) at /.well-known/http-message-signatures-directory with Content-Type application/http-message-signatures-directory+json, and sign outgoing requests with Signature-Agent and Signature-Input headers.`},

	// API, Auth, MCP & Skill Discovery
	{ID: "apiCatalog", Name: "API Catalog", Category: CatDiscovery, Scored: true, Run: checkAPICatalog,
		Summary: "An RFC 9727 linkset at /.well-known/api-catalog",
		Spec:    "https://www.rfc-editor.org/rfc/rfc9727",
		Fix:     `Serve /.well-known/api-catalog as application/linkset+json: {"linkset":[{"anchor":"https://YOUR-SITE/api","service-desc":[{"href":".../openapi.json"}],"service-doc":[{"href":".../docs"}]}]}.`},
	{ID: "oauthDiscovery", Name: "OAuth / OIDC discovery", Category: CatDiscovery, Optional: true, Run: checkOAuthDiscovery,
		Summary: "/.well-known/openid-configuration or oauth-authorization-server metadata",
		Spec:    "https://www.rfc-editor.org/rfc/rfc8414",
		Fix:     "Serve JSON at /.well-known/openid-configuration (OIDC) or /.well-known/oauth-authorization-server (OAuth 2.0) with issuer, authorization_endpoint, token_endpoint, jwks_uri, grant_types_supported and response_types_supported."},
	{ID: "oauthProtectedResource", Name: "OAuth Protected Resource", Category: CatDiscovery, Optional: true, Run: checkOAuthProtectedResource,
		Summary: "RFC 9728 metadata at /.well-known/oauth-protected-resource",
		Spec:    "https://www.rfc-editor.org/rfc/rfc9728",
		Fix:     "Serve JSON at /.well-known/oauth-protected-resource with resource (your resource identifier URL) and authorization_servers (issuer URLs); optionally scopes_supported and bearer_methods_supported. On 401 responses, send WWW-Authenticate with a resource_metadata parameter."},
	{ID: "authMd", Name: "Auth.md agent registration", Category: CatDiscovery, Optional: true, Run: checkAuthMd,
		Summary: "/auth.md explains to an agent how to register and authenticate",
		Spec:    "https://workos.com/auth-md",
		Fix:     `Serve /auth.md at the site root as Markdown with an H1 containing "auth.md" and the agent registration instructions, publish /.well-known/oauth-protected-resource, and include an agent_auth block in /.well-known/oauth-authorization-server with skill, register_uri, identity_types_supported and at least one complete method: for identity_assertion, identity_assertion.assertion_types_supported (urn:ietf:params:oauth:token-type:id-jag or verified_email) and identity_assertion.credential_types_supported, plus claim_uri for verified_email and revocation_uri for ID-JAG; for anonymous, anonymous.credential_types_supported and claim_uri. Without OAuth metadata, keep /auth.md self-contained instead (audience, registration endpoints as METHOD /path, methods, credential use). Guide: https://isitagentready.com/.well-known/agent-skills/auth-md/SKILL.md`},
	{ID: "mcpServerCard", Name: "MCP Server Card", Category: CatDiscovery, Scored: true, Run: checkMCPServerCard,
		Summary: "A server card at /.well-known/mcp/server-card.json (SEP-1649)",
		Spec:    "https://github.com/modelcontextprotocol/modelcontextprotocol/pull/2127",
		Fix:     `Serve JSON at /.well-known/mcp/server-card.json with serverInfo (name, version), the transport endpoint URL of your MCP server and its capabilities (tools, resources, prompts).`},
	{ID: "a2aAgentCard", Name: "A2A Agent Card", Category: CatDiscovery, Optional: true, Run: checkA2AAgentCard,
		Summary: "An Agent Card at /.well-known/agent-card.json (counts toward the readiness level)",
		Spec:    "https://a2a-protocol.org/latest/specification/",
		Fix:     "Serve JSON at /.well-known/agent-card.json with name, version, description, supportedInterfaces (service URL and transport), capabilities and skills (each with id, name, description)."},
	{ID: "agentSkills", Name: "Agent Skills index", Category: CatDiscovery, Scored: true, Run: checkAgentSkills,
		Summary: "A skills index at /.well-known/agent-skills/index.json",
		Spec:    "https://github.com/cloudflare/agent-skills-discovery-rfc",
		Fix:     `Serve JSON at /.well-known/agent-skills/index.json with "$schema": "https://schemas.agentskills.io/discovery/0.2.0/schema.json" and a skills array; each entry has name, type ("skill-md" or "archive"), description, url and digest ("sha256:<hex>" of the artifact).`},
	{ID: "webMcp", Name: "WebMCP", Category: CatDiscovery, Scored: true, Browser: true, Run: checkWebMCP,
		Summary: "The page registers tools with document.modelContext on load",
		Spec:    "https://webmachinelearning.github.io/webmcp/",
		Fix:     "On page load, call document.modelContext.registerTool({name, description, inputSchema, execute}) for each key action (fall back to navigator.modelContext on older Chrome). For existing forms, add toolname and tooldescription attributes to the <form>."},
	{ID: "ard", Name: "ARD (Agentic Resource Discovery)", Category: CatDiscovery, Scored: true, Run: checkARD,
		Summary: "A capability manifest at /.well-known/ai-catalog.json",
		Spec:    "https://agenticresourcediscovery.org/",
		Fix:     `Serve /.well-known/ai-catalog.json (application/json, Access-Control-Allow-Origin: *) with specVersion, a host object (displayName, identifier) and an entries array. Each entry needs identifier ("urn:air:<fqdn>:<namespace>:<name>"), displayName, type (a media type) and exactly one of url or data. Point at it with an Agentmap: line in robots.txt and <link rel="ai-catalog">.`},
	{ID: "personalAgentProtocol", Name: "Personal Agent Protocol (Poppy)", Category: CatDiscovery, Optional: true, Run: checkPoppy,
		Summary: "Discovery metadata at /.well-known/poppy.json bound to the OAuth issuer",
		Spec:    "https://personalagentprotocol.org/docs/spec",
		Fix:     `Serve JSON at /.well-known/poppy.json with protocol_version "0.1", organization {name, domain matching this host} and the interfaces you implement (agent.protocols, apis, web). If you declare agent or API interfaces, add auth.issuer, and have that issuer's /.well-known/oauth-authorization-server list your domain in poppy_domains with HTTPS token_endpoint and revocation_endpoint.`},

	// Commerce
	{ID: "x402", Name: "x402 Protocol", Category: CatCommerce, Scored: true, Run: checkX402,
		Summary: "Paid routes answer HTTP 402 with x402 payment requirements",
		Spec:    "https://docs.x402.org",
		Fix:     "Add x402 middleware (@x402/express, @x402/hono, @x402/next) to paid API routes with a facilitator URL and wallet address, so they answer HTTP 402 with a PAYMENT-REQUIRED header: base64 JSON whose accepts array lists the payment options. Requirements in the response body alone (x402 v1) are not enough."},
	{ID: "mpp", Name: "MPP (Machine Payment Protocol)", Category: CatCommerce, Scored: true, Run: checkMPP,
		Summary: "/openapi.json marks payable operations with x-payment-info",
		Spec:    "https://mpp.dev",
		Fix:     "Publish an OpenAPI document at /openapi.json and add an x-payment-info extension to each payable operation, declaring intent (charge or session), method (tempo, stripe, lightning, card) and amount directly on the extension object (not nested under another key)."},
	{ID: "ucp", Name: "Universal Commerce Protocol", Category: CatCommerce, Scored: true, Run: checkUCP,
		Summary: "A UCP profile at /.well-known/ucp",
		Spec:    "https://ucp.dev/specification/overview/",
		Fix:     "Serve JSON at /.well-known/ucp with the protocol version, services, capabilities and endpoints of your UCP implementation."},
	{ID: "acp", Name: "ACP (Agentic Commerce Protocol)", Category: CatCommerce, Scored: true, Run: checkACP,
		Summary: "An ACP discovery document at /.well-known/acp.json",
		Spec:    "https://agenticcommerce.dev",
		Fix:     `Serve JSON at /.well-known/acp.json with protocol {name: "acp", version}, api_base_url (absolute URL), a non-empty transports array and capabilities.services.`},
	{ID: "ap2", Name: "AP2 (Agent Payments Protocol)", Category: CatCommerce, Optional: true, After: "a2aAgentCard", Run: checkAP2,
		Summary: "The A2A Agent Card declares the AP2 payments extension",
		Spec:    "https://ap2-protocol.org/",
		Fix:     "Declare the AP2 extension in capabilities.extensions of your A2A Agent Card (/.well-known/agent-card.json), with the extension's uri and the roles you support."},
}
