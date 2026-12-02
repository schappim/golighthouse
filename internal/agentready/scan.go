package agentready

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"golighthouse/internal/htmlx"
	"golighthouse/internal/httpx"
)

// WebMCPTool is a tool a page registered through the WebMCP API.
type WebMCPTool struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	HasSchema   bool   `json:"hasSchema"`
	Via         string `json:"via,omitempty"`
}

// WebMCPResult is what loading a page in a browser found.
type WebMCPResult struct {
	Tools  []WebMCPTool `json:"tools"`
	Native bool         `json:"native"` // the browser has the WebMCP API itself
}

// Browser loads pages in a real browser. The WebMCP check needs one.
type Browser interface {
	WebMCP(ctx context.Context, pageURL string) (*WebMCPResult, error)
}

// Options controls a scan.
type Options struct {
	Client      *httpx.Client
	Browser     Browser  // nil: the WebMCP check reports unableToCheck
	BrowserNote string   // why there is no browser, for the report
	Only        []string // run only these check ids
	Skip        []string // skip these check ids
	Commerce    string   // "auto" (default), "yes" or "no"
	DoHResolver string   // DNS-over-HTTPS JSON endpoint; default Cloudflare, then Google
	BazaarURL   string   // x402 Bazaar listing; default Coinbase's, "-" to skip the lookup
	Concurrency int
}

type scan struct {
	ctx    context.Context
	c      *httpx.Client
	opts   Options
	target *url.URL // the page being scanned
	origin string   // scheme://host
	host   string   // hostname without port

	robotsOnce sync.Once
	robots     *Robots
	robotsResp *httpx.Response

	docOnce sync.Once
	doc     *htmlx.Doc

	cardOnce sync.Once
	card     map[string]any
	cardResp *httpx.Response
}

// get fetches a path on the scanned origin.
func (s *scan) get(path string, headers map[string]string) *httpx.Response {
	return s.c.Get(s.ctx, s.origin+path, headers)
}

// home fetches the target page as a browser would.
func (s *scan) home() *httpx.Response {
	return s.c.Get(s.ctx, s.target.String(), nil)
}

func (s *scan) homeDoc() *htmlx.Doc {
	s.docOnce.Do(func() {
		r := s.home()
		if r.OK() {
			s.doc = htmlx.Parse(r.Body)
		} else {
			s.doc = htmlx.Parse(nil)
		}
	})
	return s.doc
}

// homeMarkdown asks for the target page as Markdown.
func (s *scan) homeMarkdown() *httpx.Response {
	return s.c.Get(s.ctx, s.target.String(), map[string]string{"Accept": "text/markdown", "Cache-Control": "no-cache"})
}

// robotsTxt returns the parsed robots.txt, or nil when the site has none.
func (s *scan) robotsTxt() (*Robots, *httpx.Response) {
	s.robotsOnce.Do(func() {
		r := s.get("/robots.txt", nil)
		s.robotsResp = r
		if r.OK() && !r.LooksLikeHTML() {
			if p := ParseRobots(r.Body); p.UserAgents > 0 {
				s.robots = p
			}
		}
	})
	return s.robots, s.robotsResp
}

// resolve makes a possibly relative reference absolute against the target.
func (s *scan) resolve(ref string) string {
	u, err := s.target.Parse(strings.TrimSpace(ref))
	if err != nil {
		return ref
	}
	return u.String()
}

// jsonObject decodes a response body as a JSON object.
func jsonObject(r *httpx.Response) (map[string]any, bool) {
	if !r.OK() {
		return nil, false
	}
	var m map[string]any
	if err := json.Unmarshal(r.Body, &m); err != nil || m == nil {
		return nil, false
	}
	return m, true
}

// whyNotJSON explains a response that was meant to be a JSON document.
func whyNotJSON(path string, r *httpx.Response) string {
	switch {
	case r.Err != nil:
		return fmt.Sprintf("%s could not be fetched: %s", path, httpx.ErrText(r.Err))
	case !r.OK():
		return fmt.Sprintf("%s returned %d", path, r.Status)
	case r.LooksLikeHTML():
		return fmt.Sprintf("%s returned an HTML page, not JSON", path)
	default:
		return fmt.Sprintf("%s returned %d but the body is not a JSON object", path, r.Status)
	}
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func obj(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}

func arr(m map[string]any, key string) []any {
	a, _ := m[key].([]any)
	return a
}

func strs(m map[string]any, key string) []string {
	var out []string
	for _, v := range arr(m, key) {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func isHTTPURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// NormalizeURL accepts "example.com" as well as full URLs.
func NormalizeURL(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("no URL given")
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid URL %q: %v", raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return nil, fmt.Errorf("invalid URL %q: need an http or https address", raw)
	}
	u.Fragment = ""
	if u.Path == "" {
		u.Path = "/"
	}
	return u, nil
}

// Scan runs the checks against one URL.
func Scan(ctx context.Context, target *url.URL, opts Options) *Report {
	start := time.Now()
	s := &scan{ctx: ctx, c: opts.Client, opts: opts, target: target,
		origin: target.Scheme + "://" + target.Host, host: strings.ToLower(target.Hostname())}

	selected := selectChecks(opts.Only, opts.Skip)
	results := make([]*Result, len(selected))
	workers := opts.Concurrency
	if workers <= 0 {
		workers = 8
	}
	sem := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, def := range selected {
		res := &Result{ID: def.ID, Name: def.Name, Category: def.Category, Scored: def.Scored, Optional: def.Optional}
		results[i] = res
		if def.After != "" {
			continue // derived from another check; run below
		}
		wg.Add(1)
		go func(def *Check, res *Result) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			runCheck(s, def, res)
		}(def, res)
	}
	wg.Wait()
	for i, def := range selected {
		if def.After != "" {
			runCheck(s, def, results[i])
		}
	}

	rep := &Report{
		URL:       target.String(),
		TargetURL: target.String(),
		ScannedAt: start.UTC().Format(time.RFC3339),
		Checks:    map[string]map[string]*Result{},
		ordered:   results,
		Partial:   len(selected) < len(registry),
	}
	rep.IsCommerce, rep.CommerceSignals = s.detectCommerce(rep)
	for _, res := range results {
		def := FindCheck(res.ID)
		// Commerce checks only count on sites that sell things.
		if res.Category == CatCommerce && !rep.IsCommerce && res.Status == Fail {
			res.Status = Neutral
			res.Code = "scanner.commerceCheckNotApplicable"
			res.Message += " (not a commerce site)"
		}
		if res.Status == Fail || res.Status == Unable {
			res.Fix, res.Spec = def.Fix, def.Spec
		}
		if rep.Checks[res.Category] == nil {
			rep.Checks[res.Category] = map[string]*Result{}
		}
		rep.Checks[res.Category][res.ID] = res
	}
	score(rep)
	rep.DurationMs = time.Since(start).Milliseconds()
	return rep
}

func runCheck(s *scan, def *Check, res *Result) {
	t := time.Now()
	defer func() {
		if p := recover(); p != nil {
			res.unable("internalError", "%s check failed unexpectedly: %v", def.Name, p)
		}
		res.DurationMs = time.Since(t).Milliseconds()
	}()
	if s.ctx.Err() != nil {
		res.unable("cancelled", "Scan was cancelled before this check ran")
		return
	}
	def.Run(s, res)
	if res.Status == "" {
		res.unable("noResult", "%s check produced no result", def.Name)
	}
}

func selectChecks(only, skip []string) []*Check {
	want := func(id string) bool {
		if len(only) > 0 && !containsFold(only, id) {
			return false
		}
		return !containsFold(skip, id)
	}
	var out []*Check
	for i := range registry {
		if want(registry[i].ID) {
			out = append(out, &registry[i])
		}
	}
	return out
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), s) {
			return true
		}
	}
	return false
}
