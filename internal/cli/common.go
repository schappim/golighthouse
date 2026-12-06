package cli

import (
	"bufio"
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"golighthouse/internal/agentready"
	"golighthouse/internal/browser"
	"golighthouse/internal/crawl"
	"golighthouse/internal/lighthouse"
	"golighthouse/internal/report"
	"golighthouse/internal/toolchain"
)

// discoverFlags choose which pages of the site are audited.
type discoverFlags struct {
	source     string
	sitemaps   []string
	depth      int
	maxPages   int
	perSection int
	include    []string
	exclude    []string
	keepQuery  bool
	urlsFile   string
}

func (f *discoverFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.source, "source", "auto", "where pages come from: auto (sitemap, else follow links), sitemap, crawl or both")
	fl.StringSliceVar(&f.sitemaps, "sitemap", nil, "sitemap URL to read instead of the ones in robots.txt (repeatable)")
	fl.IntVar(&f.depth, "depth", 3, "how many links deep to follow from the start page when crawling")
	fl.IntVarP(&f.maxPages, "max-pages", "n", 0, "audit at most this many pages (0 = all)")
	fl.IntVar(&f.perSection, "per-section", 0, "audit at most this many pages per top-level path, e.g. 3 of /products/* (0 = all)")
	fl.StringSliceVar(&f.include, "include", nil, "only pages whose path matches this glob, e.g. '/blog/*' (repeatable)")
	fl.StringSliceVar(&f.exclude, "exclude", nil, "skip pages whose path matches this glob (repeatable)")
	fl.BoolVar(&f.keepQuery, "keep-query", false, "treat URLs that differ only in their query string as separate pages")
	fl.StringVar(&f.urlsFile, "urls-file", "", "read the page list from a file, one URL per line (- for stdin), instead of discovering it")
}

func (a *app) discover(ctx context.Context, target *url.URL, f *discoverFlags) (*crawl.Result, error) {
	opts := crawl.Options{Client: a.client(), Source: f.source, Sitemaps: f.sitemaps, Depth: f.depth, MaxPages: f.maxPages,
		PerSection: f.perSection, Include: f.include, Exclude: f.exclude, KeepQuery: f.keepQuery, Log: a.progressf}
	switch f.source {
	case "auto", "sitemap", "crawl", "both":
	default:
		return nil, usageErrorf("--source must be auto, sitemap, crawl or both")
	}
	if f.urlsFile != "" {
		in := os.Stdin
		if f.urlsFile != "-" {
			file, err := os.Open(f.urlsFile)
			if err != nil {
				return nil, err
			}
			defer file.Close()
			in = file
		}
		var pages []string
		sc := bufio.NewScanner(in)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			u, err := target.Parse(line)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				return nil, fmt.Errorf("%s: %q is not a URL", f.urlsFile, line)
			}
			pages = append(pages, u.String())
		}
		found := len(pages)
		pages = crawl.Filter(pages, "", opts)
		if len(pages) == 0 {
			return nil, fmt.Errorf("%s lists no pages", f.urlsFile)
		}
		return &crawl.Result{Pages: pages, Source: "file", Found: found}, nil
	}
	a.progressf("Finding pages of %s...", target.Host)
	res, err := crawl.Discover(ctx, target, opts)
	if err != nil {
		return nil, err
	}
	a.progressf("%d pages to audit (source: %s).", len(res.Pages), res.Source)
	return res, nil
}

// agentFlags tune the agent-readiness checks.
type agentFlags struct {
	only       []string
	skip       []string
	commerce   string
	doh        string
	noBrowser  bool
	pageWebMCP bool
	minScore   int
	minLevel   int
}

func (f *agentFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringSliceVar(&f.only, "only", nil, "run only these agent checks, by id (see: golighthouse checks)")
	fl.StringSliceVar(&f.skip, "skip", nil, "skip these agent checks, by id")
	fl.StringVar(&f.commerce, "commerce", "auto", "count the commerce checks: auto (detect a shop), yes or no")
	fl.StringVar(&f.doh, "doh-resolver", "", "DNS-over-HTTPS JSON resolver for the DNS checks (default: Cloudflare, then Google)")
	fl.BoolVar(&f.noBrowser, "no-browser", false, "do not start Chrome; the WebMCP check is then reported as not checked")
	fl.BoolVar(&f.pageWebMCP, "page-webmcp", false, "with per-page checks, also load every page in Chrome to look for WebMCP tools (slower)")
	fl.IntVar(&f.minScore, "min-agent-score", 0, "exit with code 3 when the agent-readiness score is below this (0-100)")
	fl.IntVar(&f.minLevel, "min-level", 0, "exit with code 3 when the readiness level is below this (0-5)")
}

func (f *agentFlags) validate() error {
	for _, id := range append(append([]string{}, f.only...), f.skip...) {
		found := false
		for _, c := range agentready.Checks() {
			found = found || strings.EqualFold(c.ID, strings.TrimSpace(id))
		}
		if !found {
			return usageErrorf("unknown check %q (see: golighthouse checks)", id)
		}
	}
	switch f.commerce {
	case "auto", "yes", "no":
	default:
		return usageErrorf("--commerce must be auto, yes or no")
	}
	if f.minScore < 0 || f.minScore > 100 || f.minLevel < 0 || f.minLevel > 5 {
		return usageErrorf("--min-agent-score is 0-100 and --min-level is 0-5")
	}
	return nil
}

// startBrowser launches Chrome for the WebMCP check. When there is no
// Chrome it returns a nil browser and the reason.
func (a *app) startBrowser(ctx context.Context, f *agentFlags, chromePath string) (agentready.Browser, string, func()) {
	if f.noBrowser {
		return nil, "--no-browser was given", func() {}
	}
	needs := len(f.only) == 0 || containsFold(f.only, "webMcp") || f.pageWebMCP
	if !needs || containsFold(f.skip, "webMcp") && !f.pageWebMCP {
		return nil, "the WebMCP check was not selected", func() {}
	}
	if chromePath == "" {
		chromePath = toolchain.Inspect(a.toolOptions()).Chrome
	}
	if chromePath == "" {
		return nil, "no Chrome, Chromium or Edge found (run: golighthouse setup)", func() {}
	}
	sess, err := browser.Start(ctx, chromePath, "")
	if err != nil {
		return nil, err.Error(), func() {}
	}
	return sess, "", sess.Close
}

func containsFold(list []string, s string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), s) {
			return true
		}
	}
	return false
}

func (a *app) runAgent(ctx context.Context, target *url.URL, f *agentFlags, br agentready.Browser, note string) *agentready.Report {
	a.progressf("Checking agent readiness of %s...", target.String())
	return agentready.Scan(ctx, target, agentready.Options{Client: a.client(), Browser: br, BrowserNote: note,
		Only: f.only, Skip: f.skip, Commerce: f.commerce, DoHResolver: f.doh})
}

func (a *app) runAgentPages(ctx context.Context, pages []string, f *agentFlags, br agentready.Browser) *agentready.PageSummary {
	a.progressf("Running per-page agent checks on %d pages...", len(pages))
	opts := agentready.PageOptions{Client: a.client(), Concurrency: 4}
	if f.pageWebMCP {
		opts.Browser = br
	}
	opts.Progress = func(done, total int, res agentready.PageResult) {
		if done%25 == 0 || done == total {
			a.progressf("  %d/%d pages", done, total)
		}
	}
	return agentready.ScanPages(ctx, pages, opts)
}

func agentFailures(rep *agentready.Report, f *agentFlags) []string {
	var out []string
	if f.minScore > 0 && rep.Score < f.minScore {
		out = append(out, fmt.Sprintf("agent-readiness score %d is below --min-agent-score %d", rep.Score, f.minScore))
	}
	if f.minLevel > 0 && rep.Level < f.minLevel {
		out = append(out, fmt.Sprintf("readiness level %d (%s) is below --min-level %d", rep.Level, rep.LevelName, f.minLevel))
	}
	return out
}

// lhFlags tune the Lighthouse runs.
type lhFlags struct {
	preset     string
	rawScores  bool
	categories []string
	html       bool
	workers    int
	timeout    time.Duration
	retries    int
	resume     bool
	minScores  []string
	extra      []string
	version    string
}

func (f *lhFlags) add(cmd *cobra.Command) {
	fl := cmd.Flags()
	fl.StringVar(&f.preset, "preset", "mobile", "device to emulate: mobile (Lighthouse's default) or desktop")
	fl.StringSliceVar(&f.categories, "categories", lighthouse.AllCategories, "Lighthouse categories to run")
	fl.BoolVar(&f.html, "html", true, "keep Lighthouse's own HTML report for every page, next to the JSON")
	fl.IntVarP(&f.workers, "workers", "w", 1, "pages to audit at the same time (more than 1 makes performance scores less reliable)")
	fl.DurationVar(&f.timeout, "page-timeout", 3*time.Minute, "give up on a page after this long")
	fl.IntVar(&f.retries, "retries", 1, "retry a page this many times when Lighthouse fails on it")
	fl.BoolVar(&f.resume, "resume", false, "reuse Lighthouse reports already in the output directory instead of re-running those pages")
	fl.StringSliceVar(&f.minScores, "min-score", nil, "exit with code 3 when any page scores below this, e.g. performance=80,seo=95 (repeatable)")
	fl.StringArrayVar(&f.extra, "lighthouse-arg", nil, "extra argument passed to the Lighthouse CLI as-is, e.g. --lighthouse-arg=--throttling-method=provided (repeatable)")
	fl.StringVar(&f.version, "lighthouse-version", "", "Lighthouse version to install and use (default: keep the installed one, or latest)")
	fl.BoolVar(&f.rawScores, "raw-scores", false, "report Lighthouse's own scores, without counting robots.txt agent directives (Content-Signal, Agentmap) as valid")
}

func (f *lhFlags) validate() ([]lighthouse.Threshold, error) {
	if f.preset != "mobile" && f.preset != "desktop" {
		return nil, usageErrorf("--preset must be mobile or desktop")
	}
	for _, c := range f.categories {
		known := false
		for _, k := range lighthouse.AllCategories {
			known = known || k == c
		}
		if !known {
			return nil, usageErrorf("unknown Lighthouse category %q (use %s)", c, strings.Join(lighthouse.AllCategories, ", "))
		}
	}
	th, err := lighthouse.ParseThresholds(f.minScores)
	if err != nil {
		return nil, usageError{err}
	}
	return th, nil
}

func (a *app) ensureTools(ctx context.Context, f *lhFlags) (*toolchain.Tools, error) {
	opts := a.toolOptions()
	opts.LighthouseVersion = f.version
	tools, err := toolchain.Ensure(ctx, opts)
	if err != nil {
		return nil, fmt.Errorf("could not set up Lighthouse: %w", err)
	}
	a.progressf("Using Lighthouse %s, Node.js %s (%s), Chrome (%s).", tools.LighthouseVersion, tools.NodeVersion, tools.NodeSource, tools.ChromeSource)
	return tools, nil
}

func (a *app) runLighthouse(ctx context.Context, pages []string, outDir string, f *lhFlags, th []lighthouse.Threshold, tools *toolchain.Tools) *report.LighthouseSection {
	p := report.Painter{}
	a.progressf("Running Lighthouse on %d page(s) (%s)...", len(pages), f.preset)
	if len(pages) > 50 && !f.resume {
		workers := max(f.workers, 1)
		est := time.Duration(len(pages)/workers) * 20 * time.Second
		a.progressf("  At roughly 20s a page this takes about %s. Ctrl-C stops cleanly and --resume continues; --max-pages or --per-section audit a sample.", est.Round(time.Minute))
	}
	results := lighthouse.Run(ctx, pages, lighthouse.Options{
		Node: tools.Node, CLI: tools.LighthouseCLI, Chrome: tools.Chrome, OutDir: filepath.Join(outDir, "lighthouse"),
		Categories: f.categories, Preset: f.preset, HTML: f.html, Timeout: f.timeout, Retries: f.retries, Workers: f.workers,
		Resume: f.resume, NoSandbox: browser.NoSandbox(), ExtraArgs: f.extra, RawScores: f.rawScores,
		Progress: func(done, total int, pg *lighthouse.Page) {
			if pg.Error != "" {
				a.progressf("  [%d/%d] failed  %s  %s", done, total, report.PathOf(pg.URL), pg.Error)
				return
			}
			var cells []string
			for _, c := range f.categories {
				if v, ok := pg.Scores[c]; ok {
					cells = append(cells, fmt.Sprintf("%s %s", lighthouse.CategoryShort[c], strings.TrimSpace(p.Score(v))))
				}
			}
			note := fmt.Sprintf("%.0fs", float64(pg.DurationMs)/1000)
			if pg.Reused {
				note = "reused"
			}
			a.progressf("  [%d/%d] %s  %s  (%s)", done, total, strings.Join(cells, "  "), report.PathOf(pg.URL), note)
		},
	})
	sum := lighthouse.Summarize(results, f.categories, f.preset)
	sum.Version = tools.LighthouseVersion
	return &report.LighthouseSection{Summary: sum, Pages: results, Violations: lighthouse.Check(results, th)}
}

func lighthouseFailures(ls *report.LighthouseSection) []string {
	var out []string
	if len(ls.Violations) > 0 {
		out = append(out, fmt.Sprintf("%d page scores are below the --min-score thresholds", len(ls.Violations)))
	}
	if ls.Summary.Audited == 0 && ls.Summary.Pages > 0 {
		out = append(out, "Lighthouse could not audit any page")
	}
	return out
}

func defaultOutDir(target *url.URL) string {
	return filepath.Join("golighthouse-report", strings.ReplaceAll(target.Host, ":", "_"))
}

func openInBrowser(path string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", path)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", path)
	default:
		cmd = exec.Command("xdg-open", path)
	}
	_ = cmd.Start()
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }
