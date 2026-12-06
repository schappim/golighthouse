package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

func (a *app) mcpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Serve golighthouse as an MCP server over stdio, for AI apps",
		Long: `mcp serves golighthouse as a Model Context Protocol server over stdio, for
AI apps that cannot run commands themselves (for example Claude Desktop).
Add it to the app's MCP configuration with the full path to the binary:

  {"mcpServers": {"golighthouse": {"command": "/opt/homebrew/bin/golighthouse", "args": ["mcp"]}}}

Each tool runs the matching CLI command with --json and returns its output.`,
		Args: noArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			srv := &mcpServer{version: a.version, run: func(ctx context.Context, args []string) (string, error) {
				full := []string{"--quiet"}
				if a.home != "" {
					full = append(full, "--home", a.home)
				}
				full = append(full, args...)
				c := exec.CommandContext(ctx, exe, full...)
				var stdout, stderr bytes.Buffer
				c.Stdout, c.Stderr = &stdout, &stderr
				err := c.Run()
				// Exit code 3 is "below a threshold": the JSON is still the answer.
				if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == exitThreshold {
					err = nil
				}
				if err != nil && stdout.Len() == 0 {
					return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
				}
				return stdout.String(), err
			}}
			return srv.serve(cmd.Context(), os.Stdin, os.Stdout)
		},
	}
}

type mcpParam struct {
	Name string
	Type string // string, integer, boolean or array
	Desc string
	Flag string // CLI flag; "" for the positional URL
	Req  bool
}

type mcpTool struct {
	Name   string
	Desc   string
	Cmd    []string
	Params []mcpParam
	Text   bool // the command prints text, not JSON
}

var urlParam = mcpParam{Name: "url", Type: "string", Desc: "Site or page URL, e.g. https://example.com", Req: true}

var pageParams = []mcpParam{
	{Name: "max_pages", Type: "integer", Desc: "Audit at most this many pages (0 = all)", Flag: "--max-pages"},
	{Name: "per_section", Type: "integer", Desc: "At most this many pages per top-level path", Flag: "--per-section"},
	{Name: "include", Type: "array", Desc: "Only pages whose path matches one of these globs, e.g. /blog/*", Flag: "--include"},
	{Name: "exclude", Type: "array", Desc: "Skip pages whose path matches one of these globs", Flag: "--exclude"},
	{Name: "source", Type: "string", Desc: "Where pages come from: auto, sitemap, crawl or both", Flag: "--source"},
}

var lighthouseParams = []mcpParam{
	{Name: "preset", Type: "string", Desc: "mobile (default) or desktop", Flag: "--preset"},
	{Name: "categories", Type: "array", Desc: "Lighthouse categories: performance, accessibility, best-practices, seo", Flag: "--categories"},
	{Name: "min_score", Type: "array", Desc: "Thresholds such as performance=80", Flag: "--min-score"},
	{Name: "output", Type: "string", Desc: "Directory for the report files", Flag: "--output"},
	{Name: "resume", Type: "boolean", Desc: "Reuse Lighthouse reports already in the output directory", Flag: "--resume"},
}

var agentParams = []mcpParam{
	{Name: "only", Type: "array", Desc: "Run only these check ids (see list_checks)", Flag: "--only"},
	{Name: "skip", Type: "array", Desc: "Skip these check ids", Flag: "--skip"},
	{Name: "commerce", Type: "string", Desc: "Count commerce checks: auto, yes or no", Flag: "--commerce"},
	{Name: "no_browser", Type: "boolean", Desc: "Do not start Chrome (WebMCP is then not checked)", Flag: "--no-browser"},
}

var auditParams = []mcpParam{
	{Name: "page", Type: "boolean", Desc: "Audit only this URL instead of the whole site", Flag: "--page"},
	{Name: "no_external", Type: "boolean", Desc: "Do not request links, images and files on other sites", Flag: "--no-external"},
}

var quantumParams = []mcpParam{
	{Name: "no_partners", Type: "boolean", Desc: "Do not check the third-party hosts the page loads from", Flag: "--no-partners"},
	{Name: "subdomains", Type: "boolean", Desc: "Also check the subdomains listed in certificate transparency logs", Flag: "--subdomains"},
	{Name: "max_partners", Type: "integer", Desc: "Check at most this many third-party hosts (default 40)", Flag: "--max-partners"},
}

// quantumOption adds the quantum-readiness checks to scan and audit.
var quantumOption = []mcpParam{
	{Name: "quantum", Type: "boolean", Desc: "Also run the post-quantum readiness checks (TLS key exchange, certificate chain, third-party hosts)", Flag: "--quantum"},
	{Name: "quantum_subdomains", Type: "boolean", Desc: "With quantum, also check the subdomains listed in certificate transparency logs", Flag: "--quantum-subdomains"},
}

func joinParams(sets ...[]mcpParam) []mcpParam {
	var out []mcpParam
	for _, s := range sets {
		out = append(out, s...)
	}
	return out
}

var mcpTools = []mcpTool{
	{Name: "agent_scan", Cmd: []string{"agent"},
		Desc:   "Check how ready a site is for AI agents: the checks of Cloudflare's Is Your Site Agent-Ready scanner (robots.txt, sitemap, Link headers, DNS-AID, Markdown negotiation, AI bot rules, Content Signals, Web Bot Auth, API catalog, OAuth, Auth.md, MCP, A2A, Agent Skills, WebMCP, ARD, Poppy, x402, MPP, UCP, ACP). Returns score, level and every check with evidence and fixes.",
		Params: joinParams([]mcpParam{urlParam, {Name: "all_pages", Type: "boolean", Desc: "Also run the per-page checks (Markdown negotiation, Link headers) on every page", Flag: "--all-pages"}}, agentParams, pageParams)},
	{Name: "agent_fix_prompt", Cmd: []string{"agent", "--prompt"}, Text: true,
		Desc:   "Markdown instructions for fixing a site's failing agent-readiness checks.",
		Params: joinParams([]mcpParam{urlParam, {Name: "include_optional", Type: "boolean", Desc: "Include failing optional checks", Flag: "--include-optional"}}, agentParams)},
	{Name: "lighthouse_page", Cmd: []string{"lighthouse", "--page"},
		Desc:   "Run Lighthouse on one page: category scores, lab metrics and failed audits.",
		Params: joinParams([]mcpParam{urlParam}, lighthouseParams)},
	{Name: "lighthouse_site", Cmd: []string{"lighthouse"},
		Desc:   "Run Lighthouse on every page of a site (10-30 seconds per page; use max_pages or per_section to sample). Returns per-page scores, site averages and the most common failed audits.",
		Params: joinParams([]mcpParam{urlParam}, pageParams, lighthouseParams)},
	{Name: "lighthouse_fix_prompt", Cmd: []string{"lighthouse", "--prompt"}, Text: true,
		Desc:   "Markdown instructions for fixing a site's Lighthouse results: every failed audit and suggestion with what it means, the pages affected, the offending URLs, elements and source locations, and how to verify. Give it one page URL with page=true, or sample a site with max_pages or per_section.",
		Params: joinParams([]mcpParam{urlParam, {Name: "page", Type: "boolean", Desc: "Audit only this URL instead of the whole site", Flag: "--page"}}, pageParams, lighthouseParams)},
	{Name: "site_audit", Cmd: []string{"audit"},
		Desc:   "Technical SEO audit of every page of a site (no downloads needed): errors, warnings and notices for titles, descriptions, headings, canonicals, hreflang, duplicate content, broken links and images, redirects, robots.txt, sitemap, HTTPS and certificate, JavaScript and CSS files, and AI-search signals. Returns site health and every issue with where it occurs. Sample big sites with max_pages or per_section.",
		Params: joinParams([]mcpParam{urlParam}, auditParams, pageParams, quantumOption)},
	{Name: "site_audit_fix_prompt", Cmd: []string{"audit", "--prompt"}, Text: true,
		Desc:   "Markdown instructions for fixing the issues a site audit finds: what each issue is, why it matters, the pages and links affected, and how to verify the fix.",
		Params: joinParams([]mcpParam{urlParam}, auditParams, pageParams)},
	{Name: "site_scan", Cmd: []string{"scan"},
		Desc:   "Everything for a site: agent-readiness checks, the technical SEO site audit and Lighthouse on every page, with HTML, Markdown and JSON report files.",
		Params: joinParams([]mcpParam{urlParam}, pageParams, lighthouseParams, agentParams, quantumOption)},
	{Name: "quantum_scan", Cmd: []string{"quantum"},
		Desc:   "Check how ready a site's HTTPS is for post-quantum cryptography (fast, no downloads): TLS 1.3, hybrid ML-KEM key exchange (X25519MLKEM768 and others) and whether browsers get it, TLS 1.0/1.1 off, P-256 CA keys in the certificate chain (Chrome rejects them from 15 March 2027), the server key, DNSSEC, and the third-party hosts the page loads from. Returns score (0-100), level and every check with server-specific fixes.",
		Params: joinParams([]mcpParam{urlParam}, quantumParams)},
	{Name: "quantum_fix_prompt", Cmd: []string{"quantum", "--prompt"}, Text: true,
		Desc:   "Markdown instructions for fixing a site's post-quantum readiness: each failing check with fixes for nginx, Apache, HAProxy, Caddy/Go and managed hosting, and the third-party hosts to raise.",
		Params: joinParams([]mcpParam{urlParam}, quantumParams)},
	{Name: "list_pages", Cmd: []string{"pages"},
		Desc:   "List the pages of a site that would be audited, from its sitemap or by following links.",
		Params: joinParams([]mcpParam{urlParam}, pageParams)},
	{Name: "list_checks", Cmd: []string{"checks"}, Desc: "List every agent-readiness check with its id, category, and whether it is scored. With quantum=true, list the post-quantum readiness checks instead.",
		Params: []mcpParam{{Name: "quantum", Type: "boolean", Desc: "List the post-quantum readiness checks instead", Flag: "--quantum"}}},
	{Name: "doctor", Cmd: []string{"doctor"}, Desc: "Show which Node.js, Lighthouse and Chrome golighthouse will use, and what it would download."},
}

func (t *mcpTool) schema() map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, p := range t.Params {
		s := map[string]any{"type": p.Type, "description": p.Desc}
		if p.Type == "array" {
			s["items"] = map[string]any{"type": "string"}
		}
		props[p.Name] = s
		if p.Req {
			required = append(required, p.Name)
		}
	}
	return map[string]any{"type": "object", "properties": props, "required": required, "additionalProperties": false}
}

// cmdArgs turns tool arguments into a CLI command line.
func (t *mcpTool) cmdArgs(in map[string]any) ([]string, error) {
	args := append([]string{}, t.Cmd...)
	var positional []string
	for _, p := range t.Params {
		v, ok := in[p.Name]
		if !ok || v == nil {
			if p.Req {
				return nil, fmt.Errorf("%s is required", p.Name)
			}
			continue
		}
		switch p.Type {
		case "boolean":
			if b, _ := v.(bool); b {
				args = append(args, p.Flag)
			}
		case "integer":
			n, ok := v.(float64)
			if !ok {
				return nil, fmt.Errorf("%s must be a number", p.Name)
			}
			args = append(args, p.Flag+"="+strconv.Itoa(int(n)))
		case "array":
			list, ok := v.([]any)
			if !ok {
				return nil, fmt.Errorf("%s must be a list", p.Name)
			}
			for _, e := range list {
				args = append(args, p.Flag+"="+fmt.Sprint(e))
			}
		default:
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("%s must be a string", p.Name)
			}
			if p.Flag == "" {
				positional = append(positional, s)
				continue
			}
			args = append(args, p.Flag+"="+s)
		}
	}
	if !t.Text {
		args = append(args, "--json")
	}
	if len(positional) > 0 {
		// "--" keeps a URL that starts with a dash from being read as a flag.
		args = append(append(args, "--"), positional...)
	}
	return args, nil
}

type mcpServer struct {
	version string
	run     func(ctx context.Context, args []string) (string, error)
}

type mcpRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (s *mcpServer) serve(ctx context.Context, r io.Reader, w io.Writer) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 1<<20), 16<<20)
	enc := json.NewEncoder(w)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req mcpRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "parse error"}})
			continue
		}
		result, rpcErr := s.handle(ctx, req)
		if len(req.ID) == 0 {
			continue // a notification gets no reply
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		if rpcErr != nil {
			resp["error"] = rpcErr
		} else {
			resp["result"] = result
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return sc.Err()
}

func (s *mcpServer) handle(ctx context.Context, req mcpRequest) (any, map[string]any) {
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		return map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "golighthouse", "version": s.version},
			"instructions":    "Audit websites: agent_scan for AI agent readiness (fast), quantum_scan for post-quantum TLS readiness (fast), lighthouse_page for one page, lighthouse_site and site_scan for whole sites (slow: sample with max_pages or per_section).",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		list := []map[string]any{}
		for i := range mcpTools {
			t := &mcpTools[i]
			list = append(list, map[string]any{"name": t.Name, "description": t.Desc, "inputSchema": t.schema(),
				"annotations": map[string]any{"readOnlyHint": true, "openWorldHint": true}})
		}
		return map[string]any{"tools": list}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return nil, map[string]any{"code": -32602, "message": "invalid params"}
		}
		for i := range mcpTools {
			t := &mcpTools[i]
			if t.Name != p.Name {
				continue
			}
			args, err := t.cmdArgs(p.Arguments)
			if err != nil {
				return toolResult(err.Error(), true), nil
			}
			out, err := s.run(ctx, args)
			if err != nil && out == "" {
				return toolResult(err.Error(), true), nil
			}
			return toolResult(out, err != nil), nil
		}
		return nil, map[string]any{"code": -32602, "message": "unknown tool: " + p.Name}
	}
	if strings.HasPrefix(req.Method, "notifications/") {
		return nil, nil
	}
	return nil, map[string]any{"code": -32601, "message": "method not found: " + req.Method}
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isError}
}
