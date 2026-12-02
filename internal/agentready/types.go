// Package agentready checks how ready a website is for AI agents. It runs
// the same checks as Cloudflare's "Is Your Site Agent-Ready?" scanner
// (https://isitagentready.com): discovery files, content negotiation, bot
// rules, API/auth/MCP discovery and agentic commerce protocols.
package agentready

import (
	"fmt"
	"strings"

	"golighthouse/internal/httpx"
)

// Status is the outcome of one check.
type Status string

const (
	Pass    Status = "pass"
	Fail    Status = "fail"
	Neutral Status = "neutral"       // informational: not counted either way
	Unable  Status = "unableToCheck" // the check could not run
)

// Categories, in display order.
const (
	CatDiscoverability = "discoverability"
	CatContent         = "contentAccessibility"
	CatBots            = "botAccessControl"
	CatDiscovery       = "discovery"
	CatCommerce        = "commerce"
)

// Categories lists category ids with their titles.
var Categories = []struct{ ID, Title string }{
	{CatDiscoverability, "Discoverability"},
	{CatContent, "Content"},
	{CatBots, "Bot Access Control"},
	{CatDiscovery, "API, Auth, MCP & Skill Discovery"},
	{CatCommerce, "Commerce"},
}

// CategoryTitle returns the display title of a category id.
func CategoryTitle(id string) string {
	for _, c := range Categories {
		if c.ID == id {
			return c.Title
		}
	}
	return id
}

// EvRequest and EvResponse describe the HTTP exchange behind a step.
type EvRequest struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers,omitempty"`
}

type EvResponse struct {
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"bodyPreview,omitempty"`
	Error   string            `json:"error,omitempty"`
}

// Finding is what a step concluded.
type Finding struct {
	Outcome string `json:"outcome"` // positive, negative or neutral
	Summary string `json:"summary"`
}

// Evidence is one step of a check: a fetch, a parse, a validation or the
// conclusion.
type Evidence struct {
	Action   string      `json:"action"`
	Label    string      `json:"label"`
	Request  *EvRequest  `json:"request,omitempty"`
	Response *EvResponse `json:"response,omitempty"`
	Finding  Finding     `json:"finding"`
}

// Result is the outcome of one check.
type Result struct {
	ID         string         `json:"id"`
	Name       string         `json:"name"`
	Category   string         `json:"category"`
	Status     Status         `json:"status"`
	Message    string         `json:"message"`
	Code       string         `json:"code"`
	Scored     bool           `json:"scored"`
	Optional   bool           `json:"optional,omitempty"`
	Details    map[string]any `json:"details,omitempty"`
	Evidence   []Evidence     `json:"evidence,omitempty"`
	Fix        string         `json:"fix,omitempty"`
	Spec       string         `json:"spec,omitempty"`
	DurationMs int64          `json:"durationMs"`
}

const (
	positive = "positive"
	negative = "negative"
	neutral  = "neutral"
)

func (r *Result) detail(k string, v any) {
	if r.Details == nil {
		r.Details = map[string]any{}
	}
	r.Details[k] = v
}

// step records a parse or validation step.
func (r *Result) step(action, label, outcome, format string, args ...any) {
	r.Evidence = append(r.Evidence, Evidence{Action: action, Label: label, Finding: Finding{Outcome: outcome, Summary: fmt.Sprintf(format, args...)}})
}

var evidenceHeaders = []string{"Content-Type", "Content-Length", "Link", "WWW-Authenticate", "Accept-Query", "Payment-Required", "X-Markdown-Tokens", "Vary", "Location"}

// fetched records an HTTP exchange.
func (r *Result) fetched(label string, resp *httpx.Response, outcome, format string, args ...any) {
	ev := Evidence{Action: "fetch", Label: label, Finding: Finding{Outcome: outcome, Summary: fmt.Sprintf(format, args...)}}
	ev.Request = &EvRequest{URL: resp.URL, Method: resp.Method, Headers: resp.ReqHeaders}
	er := &EvResponse{Status: resp.Status}
	if resp.Err != nil {
		er.Error = httpx.ErrText(resp.Err)
	} else {
		er.Headers = map[string]string{}
		for _, h := range evidenceHeaders {
			if v := resp.Header.Values(h); len(v) > 0 {
				er.Headers[strings.ToLower(h)] = strings.Join(v, ", ")
			}
		}
		body := string(resp.Body[:min(len(resp.Body), 500)])
		if len(resp.Body) > 500 {
			body += "..."
		}
		er.Body = strings.ToValidUTF8(body, "")
	}
	ev.Response = er
	r.Evidence = append(r.Evidence, ev)
}

func (r *Result) conclude(st Status, code, format string, args ...any) {
	r.Status = st
	r.Code = "check." + r.ID + "." + code
	r.Message = fmt.Sprintf(format, args...)
	outcome := neutral
	switch st {
	case Pass:
		outcome = positive
	case Fail:
		outcome = negative
	}
	r.Evidence = append(r.Evidence, Evidence{Action: "conclude", Label: "Conclusion", Finding: Finding{Outcome: outcome, Summary: r.Message}})
}

func (r *Result) pass(code, format string, args ...any) { r.conclude(Pass, code, format, args...) }
func (r *Result) fail(code, format string, args ...any) { r.conclude(Fail, code, format, args...) }
func (r *Result) neutral(code, format string, args ...any) {
	r.conclude(Neutral, code, format, args...)
}
func (r *Result) unable(code, format string, args ...any) { r.conclude(Unable, code, format, args...) }

// CategoryScore is the pass count of one category.
type CategoryScore struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Passed   int    `json:"passed"`
	Total    int    `json:"total"`
	Score    *int   `json:"score"` // percentage, null when nothing was scored
	Optional bool   `json:"optional,omitempty"`
}

// NextLevel says what would lift the site to the next readiness level.
type NextLevel struct {
	Level        int      `json:"level"`
	Name         string   `json:"name"`
	Requirements []string `json:"requirements"`
}

// PageResult is the outcome of the per-page checks on one page.
type PageResult struct {
	URL            string   `json:"url"`
	Status         int      `json:"status"`
	Markdown       bool     `json:"markdown"`
	MarkdownType   string   `json:"markdownContentType,omitempty"`
	MarkdownTokens string   `json:"markdownTokens,omitempty"`
	MarkdownAlt    string   `json:"markdownAlternate,omitempty"`
	LinkRelations  []string `json:"linkRelations,omitempty"`
	WebMCPTools    *int     `json:"webMcpTools,omitempty"`
	Error          string   `json:"error,omitempty"`
}

// PageSummary aggregates the per-page checks.
type PageSummary struct {
	Pages         int          `json:"pages"`
	Reachable     int          `json:"reachable"`
	Markdown      int          `json:"markdown"`
	MarkdownAlt   int          `json:"markdownAlternate"`
	LinkHeaders   int          `json:"linkHeaders"`
	WebMCPChecked int          `json:"webMcpChecked"`
	WebMCP        int          `json:"webMcp"`
	Results       []PageResult `json:"results"`
}

// Report is a whole scan.
type Report struct {
	URL       string `json:"url"`
	TargetURL string `json:"targetUrl"`
	ScannedAt string `json:"scannedAt"`
	// Partial is set when --only or --skip left checks out; the score and
	// level then describe only the checks that ran.
	Partial         bool                          `json:"partial,omitempty"`
	Score           int                           `json:"score"`
	Level           int                           `json:"level"`
	LevelName       string                        `json:"levelName"`
	NextLevel       *NextLevel                    `json:"nextLevel,omitempty"`
	Categories      []CategoryScore               `json:"categories"`
	IsCommerce      bool                          `json:"isCommerce"`
	CommerceSignals []string                      `json:"commerceSignals"`
	Checks          map[string]map[string]*Result `json:"checks"`
	Pages           *PageSummary                  `json:"pages,omitempty"`
	DurationMs      int64                         `json:"durationMs"`

	ordered []*Result
}

// Ordered returns the results in display order.
func (r *Report) Ordered() []*Result { return r.ordered }

// Get returns the result of one check, or nil.
func (r *Report) Get(id string) *Result {
	for _, c := range r.ordered {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func (r *Report) passed(id string) bool {
	c := r.Get(id)
	return c != nil && c.Status == Pass
}
