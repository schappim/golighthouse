package agentready

import (
	"context"
	"strings"
	"sync"

	"golighthouse/internal/htmlx"
	"golighthouse/internal/httpx"
)

// PageOptions controls the per-page checks.
type PageOptions struct {
	Client      *httpx.Client
	Browser     Browser // set to also run WebMCP on every page
	Concurrency int
	Progress    func(done, total int, res PageResult)
}

// ScanPages runs the checks that can differ from page to page on every
// page: Markdown negotiation, a linked Markdown alternate, agent-useful
// Link headers and, with a browser, WebMCP tools.
func ScanPages(ctx context.Context, pages []string, opts PageOptions) *PageSummary {
	sum := &PageSummary{Pages: len(pages), Results: make([]PageResult, len(pages))}
	workers := opts.Concurrency
	if workers <= 0 {
		workers = 4
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	jobs := make(chan int)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				res := scanPage(ctx, pages[i], opts)
				mu.Lock()
				sum.Results[i] = res
				done++
				if opts.Progress != nil {
					opts.Progress(done, len(pages), res)
				}
				mu.Unlock()
			}
		}()
	}
	for i := range pages {
		if ctx.Err() != nil {
			break
		}
		jobs <- i
	}
	close(jobs)
	wg.Wait()

	// WebMCP uses one browser tab, so pages are loaded one at a time.
	if opts.Browser != nil {
		for i := range sum.Results {
			if ctx.Err() != nil {
				break
			}
			res := &sum.Results[i]
			if res.Error != "" {
				continue
			}
			found, err := opts.Browser.WebMCP(ctx, res.URL)
			if err != nil {
				continue
			}
			n := len(found.Tools)
			res.WebMCPTools = &n
		}
	}
	for _, res := range sum.Results {
		if res.URL == "" || res.Error != "" {
			continue
		}
		sum.Reachable++
		if res.Markdown {
			sum.Markdown++
		}
		if res.MarkdownAlt != "" {
			sum.MarkdownAlt++
		}
		if len(res.LinkRelations) > 0 {
			sum.LinkHeaders++
		}
		if res.WebMCPTools != nil {
			sum.WebMCPChecked++
			if *res.WebMCPTools > 0 {
				sum.WebMCP++
			}
		}
	}
	return sum
}

func scanPage(ctx context.Context, pageURL string, opts PageOptions) PageResult {
	res := PageResult{URL: pageURL}
	html := opts.Client.Fresh(ctx, pageURL, nil)
	if html.Err != nil {
		res.Error = httpx.ErrText(html.Err)
		return res
	}
	res.Status = html.Status
	if !html.OK() {
		res.Error = html.Describe()
		return res
	}
	res.LinkRelations = relNames(agentRelations(ParseLinkHeaders(html.Header.Values("Link"))))
	for _, l := range htmlx.Parse(html.Body).LinksWithRel("alternate") {
		if isMarkdownType(l.Type) {
			res.MarkdownAlt = l.Href
			break
		}
	}
	md := opts.Client.Fresh(ctx, pageURL, map[string]string{"Accept": "text/markdown", "Cache-Control": "no-cache"})
	if md.OK() && isMarkdownType(md.ContentType()) {
		res.Markdown = true
		res.MarkdownType = strings.TrimSpace(md.Header.Get("Content-Type"))
		res.MarkdownTokens = md.Header.Get("X-Markdown-Tokens")
	}
	return res
}
