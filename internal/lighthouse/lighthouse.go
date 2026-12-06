// Package lighthouse runs the Lighthouse CLI over a list of pages and
// summarises the results.
package lighthouse

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// AllCategories are Lighthouse's categories, in report order.
var AllCategories = []string{"performance", "accessibility", "best-practices", "seo"}

// CategoryShort is the column heading for a category.
var CategoryShort = map[string]string{"performance": "Perf", "accessibility": "A11y", "best-practices": "Best", "seo": "SEO"}

// Options controls a run.
type Options struct {
	Node       string
	CLI        string // path to lighthouse/cli/index.js
	Chrome     string
	OutDir     string   // where reports are written
	Categories []string // default: all four
	Preset     string   // "mobile" (default) or "desktop"
	HTML       bool     // also keep Lighthouse's HTML report per page
	Timeout    time.Duration
	Retries    int
	Workers    int
	Resume     bool     // reuse reports already in OutDir
	NoSandbox  bool     // pass --no-sandbox to Chrome
	ExtraArgs  []string // passed to the Lighthouse CLI as-is
	// RawScores keeps Lighthouse's own scores even when its robots-txt
	// audit only objects to agent directives (see AcceptAgentDirectives).
	RawScores bool
	Progress  func(done, total int, page *Page)
}

// Metric is one lab measurement.
type Metric struct {
	Value   float64 `json:"value"`
	Display string  `json:"display"`
}

// Audit is a failed audit on a page.
type Audit struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Category string `json:"category"`
	Score    int    `json:"score"`
	Display  string `json:"display,omitempty"`
	// Description is Lighthouse's explanation, with its "learn more" link.
	Description string `json:"description,omitempty"`
	// Findings are the items Lighthouse flagged: URLs, elements, savings.
	Findings []string `json:"findings,omitempty"`
}

// Page is the Lighthouse result of one page.
type Page struct {
	URL      string            `json:"url"`
	FinalURL string            `json:"finalUrl,omitempty"`
	Scores   map[string]int    `json:"scores,omitempty"` // category -> 0..100
	Metrics  map[string]Metric `json:"metrics,omitempty"`
	// Failed audits cost the page score. Suggestions are Lighthouse's
	// unweighted insights and diagnostics: room to improve that does not
	// lower any score.
	Failed      []Audit `json:"failedAudits,omitempty"`
	Suggestions []Audit `json:"suggestions,omitempty"`
	Error       string  `json:"error,omitempty"`
	Report      string  `json:"report,omitempty"`
	HTMLReport  string  `json:"htmlReport,omitempty"`
	DurationMs  int64   `json:"durationMs"`
	Reused      bool    `json:"reused,omitempty"`
	// Adjustments lists the category scores golighthouse changed from
	// Lighthouse's own; Scores holds the changed values.
	Adjustments []Adjustment `json:"adjustments,omitempty"`
}

// metricAudits maps the audits that are lab metrics to short names.
var metricAudits = []struct{ ID, Key string }{
	{"first-contentful-paint", "fcp"}, {"largest-contentful-paint", "lcp"}, {"total-blocking-time", "tbt"},
	{"cumulative-layout-shift", "cls"}, {"speed-index", "si"},
}

type lhr struct {
	RequestedURL      string `json:"requestedUrl"`
	FinalDisplayedURL string `json:"finalDisplayedUrl"`
	FinalURL          string `json:"finalUrl"`
	LighthouseVersion string `json:"lighthouseVersion"`
	RuntimeError      *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"runtimeError"`
	Categories map[string]struct {
		Score     *float64 `json:"score"`
		AuditRefs []struct {
			ID     string  `json:"id"`
			Weight float64 `json:"weight"`
		} `json:"auditRefs"`
	} `json:"categories"`
	Audits map[string]struct {
		Title            string   `json:"title"`
		Score            *float64 `json:"score"`
		ScoreDisplayMode string   `json:"scoreDisplayMode"`
		DisplayValue     string   `json:"displayValue"`
		NumericValue     *float64 `json:"numericValue"`
		Description      string   `json:"description"`
		Details          any      `json:"details"`
	} `json:"audits"`
}

// parse reads a report into a page and, unless RawScores, accepts agent
// directives in robots.txt.
func (o *Options) parse(raw []byte, page *Page) error {
	if err := ParseReport(raw, page); err != nil {
		return err
	}
	if !o.RawScores {
		AcceptAgentDirectives(raw, page)
	}
	return nil
}

// ParseReport reads a Lighthouse JSON report into a Page, with Lighthouse's
// own scores.
func ParseReport(raw []byte, page *Page) error {
	var r lhr
	if err := json.Unmarshal(raw, &r); err != nil {
		return fmt.Errorf("unreadable Lighthouse report: %v", err)
	}
	if r.RuntimeError != nil && r.RuntimeError.Code != "" && r.RuntimeError.Code != "NO_ERROR" {
		return fmt.Errorf("%s: %s", r.RuntimeError.Code, firstLine(r.RuntimeError.Message))
	}
	if len(r.Categories) == 0 {
		return errors.New("Lighthouse report has no categories")
	}
	page.FinalURL = r.FinalDisplayedURL
	if page.FinalURL == "" {
		page.FinalURL = r.FinalURL
	}
	page.Scores = map[string]int{}
	page.Metrics = map[string]Metric{}
	page.Failed, page.Suggestions, page.Adjustments = nil, nil, nil
	seen := map[string]bool{}
	for cat, c := range r.Categories {
		if c.Score != nil {
			page.Scores[cat] = int(math.Round(*c.Score * 100))
		}
		for _, ref := range c.AuditRefs {
			a, ok := r.Audits[ref.ID]
			if !ok || a.Score == nil || seen[cat+"/"+ref.ID] {
				continue
			}
			switch a.ScoreDisplayMode {
			case "informative", "notApplicable", "manual", "error":
				continue
			}
			// An audit with no weight cannot lower the category score, so
			// it is a suggestion; minor ones are left out.
			if ref.Weight == 0 && *a.Score >= 0.5 {
				continue
			}
			if *a.Score < 0.9 {
				seen[cat+"/"+ref.ID] = true
				audit := Audit{ID: ref.ID, Title: a.Title, Category: cat, Score: int(math.Round(*a.Score * 100)), Display: strings.ReplaceAll(a.DisplayValue, "\u00a0", " "),
					Description: a.Description, Findings: findings(a.Details)}
				if ref.Weight == 0 {
					page.Suggestions = append(page.Suggestions, audit)
				} else {
					page.Failed = append(page.Failed, audit)
				}
			}
		}
	}
	for _, list := range [][]Audit{page.Failed, page.Suggestions} {
		sort.Slice(list, func(i, j int) bool {
			if list[i].Category != list[j].Category {
				return list[i].Category < list[j].Category
			}
			if list[i].Score != list[j].Score {
				return list[i].Score < list[j].Score
			}
			return list[i].ID < list[j].ID
		})
	}
	for _, m := range metricAudits {
		if a, ok := r.Audits[m.ID]; ok && a.NumericValue != nil {
			page.Metrics[m.Key] = Metric{Value: math.Round(*a.NumericValue*1000) / 1000, Display: strings.ReplaceAll(a.DisplayValue, " ", " ")}
		}
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 240 {
		s = s[:240] + "..."
	}
	return s
}

var slugUnsafe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

// Slug is a filesystem-safe, unique name for a page URL.
func Slug(pageURL string) string {
	name := "index"
	if u, err := url.Parse(pageURL); err == nil {
		p := strings.Trim(u.Path, "/")
		if u.RawQuery != "" {
			p += "_" + u.RawQuery
		}
		if p != "" {
			name = slugUnsafe.ReplaceAllString(p, "_")
		}
	}
	if len(name) > 80 {
		name = name[:80]
	}
	sum := sha1.Sum([]byte(pageURL))
	return name + "-" + hex.EncodeToString(sum[:4])
}

// Run audits every page and returns the results in page order.
func Run(ctx context.Context, pages []string, o Options) []Page {
	if len(o.Categories) == 0 {
		o.Categories = AllCategories
	}
	if o.Timeout <= 0 {
		o.Timeout = 3 * time.Minute
	}
	workers := o.Workers
	if workers <= 0 {
		workers = 1
	}
	_ = os.MkdirAll(o.OutDir, 0o755)
	results := make([]Page, len(pages))
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	jobs := make(chan int)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				page := runPage(ctx, pages[i], &o)
				mu.Lock()
				results[i] = page
				done++
				if o.Progress != nil {
					o.Progress(done, len(pages), &results[i])
				}
				mu.Unlock()
			}
		}()
	}
	for i := range pages {
		if ctx.Err() != nil {
			results[i] = Page{URL: pages[i], Error: "not run: interrupted"}
			continue
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()
	return results
}

func runPage(ctx context.Context, pageURL string, o *Options) (page Page) {
	page = Page{URL: pageURL}
	start := time.Now()
	defer func() { page.DurationMs = time.Since(start).Milliseconds() }()
	base := filepath.Join(o.OutDir, Slug(pageURL))
	jsonPath, htmlPath := base+".report.json", base+".report.html"

	if o.Resume {
		if raw, err := os.ReadFile(jsonPath); err == nil && o.parse(raw, &page) == nil {
			page.Report, page.Reused = jsonPath, true
			if _, err := os.Stat(htmlPath); err == nil {
				page.HTMLReport = htmlPath
			}
			return page
		}
	}
	var lastErr error
	for attempt := 0; attempt <= o.Retries; attempt++ {
		if ctx.Err() != nil {
			page.Error = "not run: interrupted"
			return page
		}
		if lastErr = runOnce(ctx, pageURL, base, o); lastErr == nil {
			raw, err := os.ReadFile(jsonPath)
			if err == nil {
				err = o.parse(raw, &page)
			}
			if err == nil {
				page.Report = jsonPath
				if o.HTML {
					page.HTMLReport = htmlPath
				}
				return page
			}
			lastErr = err
		}
	}
	page.Error = lastErr.Error()
	return page
}

func runOnce(ctx context.Context, pageURL, base string, o *Options) error {
	chromeFlags := "--headless=new"
	if o.NoSandbox {
		chromeFlags += " --no-sandbox --disable-dev-shm-usage"
	}
	args := []string{o.CLI, pageURL, "--quiet", "--no-enable-error-reporting",
		"--chrome-flags=" + chromeFlags,
		"--only-categories=" + strings.Join(o.Categories, ","),
		"--output=json"}
	if o.HTML {
		args = append(args, "--output=html", "--output-path="+base)
	} else {
		args = append(args, "--output-path="+base+".report.json")
	}
	if o.Preset == "desktop" {
		args = append(args, "--preset=desktop")
	}
	args = append(args, o.ExtraArgs...)

	runCtx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, o.Node, args...)
	cmd.Env = append(os.Environ(), "CI=1")
	if o.Chrome != "" {
		cmd.Env = append(cmd.Env, "CHROME_PATH="+o.Chrome)
	}
	cmd.WaitDelay = 10 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if runCtx.Err() == context.DeadlineExceeded {
		return fmt.Errorf("Lighthouse timed out after %s", o.Timeout)
	}
	if err != nil {
		// Lighthouse still writes a report with a runtimeError for pages it
		// could not load; prefer that message when it exists.
		if raw, rerr := os.ReadFile(base + ".report.json"); rerr == nil {
			var p Page
			if perr := ParseReport(raw, &p); perr != nil {
				return perr
			}
		}
		msg := lastMeaningfulLine(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("Lighthouse failed: %s", msg)
	}
	return nil
}

func lastMeaningfulLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		l := strings.TrimSpace(lines[i])
		if l != "" && !strings.HasPrefix(l, "at ") {
			return firstLine(l)
		}
	}
	return ""
}

// CategoryStats summarises one category across pages.
type CategoryStats struct {
	Category string `json:"category"`
	Average  int    `json:"average"`
	Median   int    `json:"median"`
	Min      int    `json:"min"`
	Max      int    `json:"max"`
	Pages    int    `json:"pages"`
}

// CommonAudit is an audit that failed, or was suggested, on several pages.
type CommonAudit struct {
	ID       string   `json:"id"`
	Title    string   `json:"title"`
	Category string   `json:"category"`
	Pages    int      `json:"pages"`
	Examples []string `json:"examples"`
}

// Summary aggregates a run.
type Summary struct {
	Pages      int             `json:"pages"`
	Audited    int             `json:"audited"`
	Failed     int             `json:"failed"`
	Preset     string          `json:"preset"`
	Version    string          `json:"lighthouseVersion,omitempty"`
	Categories []CategoryStats `json:"categories"`
	Common     []CommonAudit   `json:"commonFailedAudits"`
	Suggested  []CommonAudit   `json:"commonSuggestions"`
	Slowest    []string        `json:"lowestPerformance,omitempty"`
}

// Summarize aggregates page results.
func Summarize(pages []Page, categories []string, preset string) *Summary {
	if len(categories) == 0 {
		categories = AllCategories
	}
	s := &Summary{Pages: len(pages), Preset: preset, Categories: []CategoryStats{}, Common: []CommonAudit{}}
	scores := map[string][]int{}
	common, suggested := map[string]*CommonAudit{}, map[string]*CommonAudit{}
	count := func(into map[string]*CommonAudit, a Audit, pageURL string) {
		key := a.Category + "/" + a.ID
		c := into[key]
		if c == nil {
			c = &CommonAudit{ID: a.ID, Title: a.Title, Category: a.Category}
			into[key] = c
		}
		c.Pages++
		if len(c.Examples) < 3 {
			c.Examples = append(c.Examples, pageURL)
		}
	}
	for _, p := range pages {
		if p.Error != "" {
			s.Failed++
			continue
		}
		s.Audited++
		for cat, v := range p.Scores {
			scores[cat] = append(scores[cat], v)
		}
		for _, a := range p.Failed {
			count(common, a, p.URL)
		}
		for _, a := range p.Suggestions {
			count(suggested, a, p.URL)
		}
	}
	for _, cat := range categories {
		vals := scores[cat]
		if len(vals) == 0 {
			continue
		}
		sort.Ints(vals)
		sum := 0
		for _, v := range vals {
			sum += v
		}
		s.Categories = append(s.Categories, CategoryStats{Category: cat, Average: int(math.Round(float64(sum) / float64(len(vals)))),
			Median: vals[len(vals)/2], Min: vals[0], Max: vals[len(vals)-1], Pages: len(vals)})
	}
	s.Common, s.Suggested = ranked(common), ranked(suggested)
	return s
}

// ranked lists audits by how many pages they affect, most first.
func ranked(m map[string]*CommonAudit) []CommonAudit {
	out := []CommonAudit{}
	for _, c := range m {
		out = append(out, *c)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pages != out[j].Pages {
			return out[i].Pages > out[j].Pages
		}
		return out[i].Category+out[i].ID < out[j].Category+out[j].ID
	})
	return out
}

// Threshold is a minimum category score.
type Threshold struct {
	Category string
	Min      int
}

// ParseThresholds reads "performance=90" style values. Short names (perf,
// a11y, bp, seo) are accepted.
func ParseThresholds(values []string) ([]Threshold, error) {
	alias := map[string]string{"perf": "performance", "a11y": "accessibility", "bp": "best-practices", "best": "best-practices"}
	var out []Threshold
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			k, n, ok := strings.Cut(strings.TrimSpace(part), "=")
			var min int
			if _, err := fmt.Sscanf(n, "%d", &min); !ok || err != nil || min < 0 || min > 100 {
				return nil, fmt.Errorf("bad threshold %q: use category=score, e.g. performance=90", part)
			}
			k = strings.ToLower(strings.TrimSpace(k))
			if a, ok := alias[k]; ok {
				k = a
			}
			known := false
			for _, c := range AllCategories {
				known = known || c == k
			}
			if !known {
				return nil, fmt.Errorf("unknown category %q in threshold (use %s)", k, strings.Join(AllCategories, ", "))
			}
			out = append(out, Threshold{Category: k, Min: min})
		}
	}
	return out, nil
}

// Violation is a page below a threshold.
type Violation struct {
	URL      string `json:"url"`
	Category string `json:"category"`
	Score    int    `json:"score"`
	Min      int    `json:"min"`
}

// Check returns every page that scores below a threshold.
func Check(pages []Page, thresholds []Threshold) []Violation {
	out := []Violation{}
	for _, p := range pages {
		for _, t := range thresholds {
			if v, ok := p.Scores[t.Category]; ok && v < t.Min {
				out = append(out, Violation{URL: p.URL, Category: t.Category, Score: v, Min: t.Min})
			}
		}
	}
	return out
}
