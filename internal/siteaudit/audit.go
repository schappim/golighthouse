package siteaudit

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"math/bits"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/language"

	"golighthouse/internal/agentready"
)

// Options controls an audit.
type Options struct {
	UserAgent   string
	Timeout     time.Duration
	Concurrency int
	// External also requests links, images and files on other sites.
	External    bool
	MaxExternal int // unique external URLs to check; default 2000
	// Sampled says the page list is only part of the site, so checks
	// that need every page (click depth, orphans) are left out.
	Sampled bool
	// Sitemaps are the sitemap files the page list was read from.
	Sitemaps []string
	// FromSitemap says every page in the list was listed in a sitemap.
	FromSitemap bool
	Log         func(format string, args ...any)
	Progress    func(done, total int)
}

func (o *Options) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// asset is what the audit keeps of a script or stylesheet.
type asset struct {
	res        *result
	bytes      int
	compressed bool
	cached     bool
	minified   bool
}

type audit struct {
	ctx    context.Context
	o      Options
	f      *fetcher
	start  *url.URL
	origin string
	host   string

	mu    sync.Mutex
	urls  []string
	index map[string]int

	pages   []*page
	pageAt  map[string]int // URL -> index in pages
	assets  map[int]*asset
	robots  *agentready.Robots
	rules   []agentready.Rule
	extRule map[string][]agentready.Rule // other hosts' robots rules; nil entry = none

	findings map[string][]Finding
	counts   map[string]int
	affected map[string]map[string]bool
	skipped  map[string]string
	notes    []string
	checked  int
}

func (a *audit) intern(u string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	if i, ok := a.index[u]; ok {
		return i
	}
	a.urls = append(a.urls, u)
	a.index[u] = len(a.urls) - 1
	return len(a.urls) - 1
}

func (a *audit) add(id, pageURL, target, detail string) {
	a.counts[id]++
	if a.affected[id] == nil {
		a.affected[id] = map[string]bool{}
	}
	a.affected[id][pageURL] = true
	if len(a.findings[id]) < maxItems {
		a.findings[id] = append(a.findings[id], Finding{URL: pageURL, Target: target, Detail: detail})
	}
}

func (a *audit) internal(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && sameSite(u.Hostname(), a.host)
}

// each runs fn for 0..n-1 on a few goroutines; the fetcher limits how many
// requests are in flight.
func (a *audit) each(n int, fn func(i int)) {
	workers := cap(a.f.sem) * 2
	var wg sync.WaitGroup
	next := make(chan int)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				fn(i)
			}
		}()
	}
	for i := 0; i < n && a.ctx.Err() == nil; i++ {
		next <- i
	}
	close(next)
	wg.Wait()
}

// Run audits the given pages of the site that start belongs to.
func Run(ctx context.Context, start *url.URL, pageURLs []string, o Options) *Report {
	began := time.Now()
	if o.MaxExternal <= 0 {
		o.MaxExternal = 2000
	}
	a := &audit{ctx: ctx, o: o, f: newFetcher(o.UserAgent, o.Timeout, o.Concurrency), start: start,
		origin: start.Scheme + "://" + start.Host, host: strings.ToLower(start.Hostname()),
		index: map[string]int{}, pageAt: map[string]int{}, assets: map[int]*asset{}, extRule: map[string][]agentready.Rule{},
		findings: map[string][]Finding{}, counts: map[string]int{}, affected: map[string]map[string]bool{}, skipped: map[string]string{}}

	startURL := clean(start)
	seen := map[string]bool{}
	var list []string
	for _, p := range pageURLs {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		u, err := url.Parse(p)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			a.add("crawlBadURL", p, "", "not a valid http(s) URL")
			continue
		}
		if c := clean(u); !seen[c] {
			seen[c] = true
			list = append(list, c)
		}
	}
	// Click depth is counted from the start page, so it has to be there.
	if !o.Sampled && !seen[startURL] {
		list = append([]string{startURL}, list...)
	}

	a.siteFiles()
	a.fetchPages(list)
	sitemapLocs := a.sitemaps()
	for _, p := range a.pages {
		p.inSitemap = o.FromSitemap || sitemapLocs[p.url]
		if u, err := url.Parse(p.url); err == nil && a.robots != nil {
			p.robotsBlock = !agentready.Allowed(a.rules, u.RequestURI())
		}
	}
	a.checkTargets()
	a.graph(startURL)
	for _, p := range a.pages {
		a.pageIssues(p)
		a.refIssues(p)
	}
	a.assetIssues()
	a.duplicates()
	a.security()
	return a.report(began, len(list))
}

// siteFiles checks robots.txt and llms.txt.
func (a *audit) siteFiles() {
	home := clean(a.start)
	res := a.f.get(a.ctx, a.origin+"/robots.txt", 1<<20)
	switch {
	case !res.ok() || strings.Contains(res.mediaType(), "html"):
		a.add("robotsMissing", home, a.origin+"/robots.txt", describe(res))
	default:
		a.robots = agentready.ParseRobots(res.Body)
		rules, explicit := a.robots.GroupFor("googlebot")
		if !explicit {
			rules, _ = a.robots.GroupFor("*")
		}
		a.rules = rules
		for _, problem := range robotsProblems(res.Body) {
			a.add("robotsFormat", home, a.origin+"/robots.txt", problem)
		}
	}
	llms := a.f.get(a.ctx, a.origin+"/llms.txt", 1<<20)
	switch {
	case !llms.ok() || strings.Contains(llms.mediaType(), "html"):
		a.add("llmsTxtMissing", home, a.origin+"/llms.txt", describe(llms))
	default:
		for _, problem := range llmsProblems(llms.Body) {
			a.add("llmsTxtFormat", home, a.origin+"/llms.txt", problem)
		}
	}
}

func describe(r *result) string {
	switch {
	case r.Err != nil:
		return "request failed: " + errText(r.Err)
	case r.Loop && len(r.Chain) >= 10:
		return "more than 10 redirects"
	case r.Loop:
		return "redirect loop"
	case r.ok():
		return fmt.Sprintf("returned %d as %s", r.Status, r.mediaType())
	}
	return fmt.Sprintf("returned %d", r.Status)
}

func errText(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i < len(s)-2 {
		s = s[i+2:]
	}
	return s
}

// robotsProblems lists lines of a robots.txt that crawlers cannot use.
func robotsProblems(body []byte) []string {
	var out []string
	inGroup := false
	for i, line := range strings.Split(strings.TrimPrefix(string(body), "\ufeff"), "\n") {
		if hash := strings.IndexByte(line, '#'); hash >= 0 {
			line = line[:hash]
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if len(out) >= 20 {
			break
		}
		field, value, ok := strings.Cut(line, ":")
		if !ok {
			out = append(out, fmt.Sprintf("line %d has no 'Field: value' pair: %q", i+1, clip(line, 80)))
			continue
		}
		field, value = strings.ToLower(strings.TrimSpace(field)), strings.TrimSpace(value)
		switch field {
		case "user-agent":
			inGroup = true
			if value == "" {
				out = append(out, fmt.Sprintf("line %d: User-agent has no value", i+1))
			}
		case "allow", "disallow":
			if !inGroup {
				out = append(out, fmt.Sprintf("line %d: %s rule comes before any User-agent line", i+1, field))
			} else if value != "" && !strings.HasPrefix(value, "/") && !strings.HasPrefix(value, "*") {
				out = append(out, fmt.Sprintf("line %d: %s path should start with / or *: %q", i+1, field, clip(value, 80)))
			}
		case "sitemap":
			if u, err := url.Parse(value); err != nil || !u.IsAbs() {
				out = append(out, fmt.Sprintf("line %d: Sitemap must be an absolute URL: %q", i+1, clip(value, 80)))
			}
		}
		if len(out) >= 20 {
			break
		}
	}
	return out
}

// llmsProblems checks llms.txt against the structure proposed at
// llmstxt.org: an H1 title first, then optional sections of links.
func llmsProblems(body []byte) []string {
	var out []string
	lines := strings.Split(strings.TrimPrefix(string(body), "\ufeff"), "\n")
	first, h1s := "", 0
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if first == "" {
			first = line
		}
		if strings.HasPrefix(line, "# ") {
			h1s++
		}
		// A list item that opens a link must close it: - [Title](URL)
		if strings.HasPrefix(line, "- [") || strings.HasPrefix(line, "* [") {
			closeText := strings.Index(line, "](")
			if closeText < 0 || !strings.Contains(line[closeText:], ")") {
				out = append(out, fmt.Sprintf("line %d: link is not in the form [Title](URL): %q", i+1, clip(line, 80)))
			}
		}
		if len(out) >= 10 {
			break
		}
	}
	switch {
	case first == "":
		out = append(out, "the file is empty")
	case !strings.HasPrefix(first, "# "):
		out = append(out, fmt.Sprintf("the file should start with an H1 title ('# Name'); it starts with %q", clip(first, 80)))
	}
	if h1s > 1 {
		out = append(out, fmt.Sprintf("the file has %d H1 headings; it should have one", h1s))
	}
	return out
}

// fetchPages downloads and parses every page.
func (a *audit) fetchPages(list []string) {
	a.pages = make([]*page, len(list))
	var done int
	var mu sync.Mutex
	a.each(len(list), func(i int) {
		u := list[i]
		res := a.f.get(a.ctx, u, 8<<20)
		var p *page
		if res.ok() && strings.Contains(res.mediaType(), "html") {
			// Relative links resolve against where the page ended up.
			p = parsePage(res.Final, res.Body, a.intern)
			p.url = u
		} else {
			p = &page{url: u, depth: -1, incoming: map[int]bool{}}
		}
		res.Body = nil
		p.res = res
		a.f.store(u, res)
		a.pages[i] = p
		mu.Lock()
		done++
		if a.o.Progress != nil {
			a.o.Progress(done, len(list))
		}
		mu.Unlock()
	})
	kept := a.pages[:0]
	for _, p := range a.pages {
		if p != nil { // nil when the run was interrupted
			a.pageAt[p.url] = len(kept)
			kept = append(kept, p)
		}
	}
	a.pages = kept
}

// sitemaps checks the sitemap files and returns the URLs they list.
func (a *audit) sitemaps() map[string]bool {
	home := clean(a.start)
	locs := map[string]bool{}
	files := append([]string{}, a.o.Sitemaps...)
	if len(files) == 0 && a.robots != nil {
		files = append(files, a.robots.Sitemaps...)
	}
	if len(files) == 0 {
		res := a.f.get(a.ctx, a.origin+"/sitemap.xml", 1<<10)
		if !res.ok() || strings.Contains(res.mediaType(), "html") {
			a.add("sitemapMissing", home, a.origin+"/sitemap.xml", describe(res))
			return locs
		}
		files = []string{a.origin + "/sitemap.xml"}
	}
	if a.robots != nil && len(a.robots.Sitemaps) == 0 {
		a.add("sitemapNotInRobots", home, a.origin+"/robots.txt", "robots.txt has no Sitemap line")
	}
	seen := map[string]bool{}
	for len(files) > 0 && len(seen) < 200 && a.ctx.Err() == nil {
		file := files[0]
		files = files[1:]
		if seen[file] {
			continue
		}
		seen[file] = true
		res := a.f.get(a.ctx, file, sitemapMaxBytes+1)
		if !res.ok() {
			a.add("sitemapFormat", home, file, "sitemap "+describe(res))
			continue
		}
		body := res.Body
		if bytes.HasPrefix(body, []byte{0x1f, 0x8b}) { // a .gz file served as is
			body = gunzip(body, sitemapMaxBytes+1)
		}
		if len(body) > sitemapMaxBytes {
			a.add("sitemapTooLarge", home, file, "larger than 50 MB uncompressed")
		}
		urls, children, httpURLs, err := readSitemap(body)
		if text := bytes.TrimSpace(body); len(text) > 0 && text[0] != '<' {
			// A plain-text sitemap: one URL per line.
			urls, children, httpURLs, err = nil, nil, 0, nil
			for _, line := range strings.Split(string(text), "\n") {
				if u, e := url.Parse(strings.TrimSpace(line)); e == nil && u.IsAbs() && u.Host != "" {
					urls = append(urls, clean(u))
					if u.Scheme == "http" {
						httpURLs++
					}
				}
			}
		}
		if err != nil {
			a.add("sitemapFormat", home, file, "not well-formed XML: "+err.Error())
		} else if len(urls) == 0 && len(children) == 0 {
			a.add("sitemapFormat", home, file, "lists no <loc> entries")
		}
		if len(urls) > sitemapMaxURLs {
			a.add("sitemapTooLarge", home, file, fmt.Sprintf("lists %d URLs; the limit is 50,000", len(urls)))
		}
		if a.start.Scheme == "https" && httpURLs > 0 {
			a.add("sitemapHTTPUrls", home, file, fmt.Sprintf("%d http:// URLs", httpURLs))
		}
		for _, u := range urls {
			locs[u] = true
		}
		files = append(files, children...)
	}
	return locs
}

func gunzip(body []byte, limit int64) []byte {
	out, err := gunzipReader(bytes.NewReader(body), limit)
	if err != nil {
		return body
	}
	return out
}

// readSitemap parses a sitemap or sitemap index, tolerating any namespace.
func readSitemap(body []byte) (urls, children []string, httpURLs int, err error) {
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = true
	var stack []string
	for {
		tok, e := dec.Token()
		if e == io.EOF {
			break
		}
		if e != nil {
			return urls, children, httpURLs, e
		}
		switch t := tok.(type) {
		case xml.StartElement:
			stack = append(stack, strings.ToLower(t.Name.Local))
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) < 2 || stack[len(stack)-1] != "loc" {
				continue
			}
			loc := strings.TrimSpace(string(t))
			if loc == "" {
				continue
			}
			u, e := url.Parse(loc)
			if e != nil || !u.IsAbs() {
				continue
			}
			switch stack[len(stack)-2] {
			case "url":
				urls = append(urls, clean(u))
				if u.Scheme == "http" {
					httpURLs++
				}
			case "sitemap":
				children = append(children, u.String())
			}
		}
	}
	if len(stack) != 0 {
		return urls, children, httpURLs, fmt.Errorf("unclosed <%s>", stack[len(stack)-1])
	}
	return urls, children, httpURLs, nil
}

// checkTargets requests everything the pages point at that is not itself
// an audited page.
func (a *audit) checkTargets() {
	type want struct {
		id    int
		asset bool
	}
	need := map[int]*want{}
	var order []int
	external := 0
	skippedExternal := 0
	for _, p := range a.pages {
		for _, r := range p.refs {
			u := a.urls[r.target]
			isAsset := r.kind == refScript || r.kind == refStyle
			if w := need[r.target]; w != nil {
				w.asset = w.asset || isAsset
				continue
			}
			if _, isPage := a.pageAt[u]; isPage && !isAsset {
				continue
			}
			if !a.internal(u) {
				if !a.o.External {
					continue
				}
				if external >= a.o.MaxExternal {
					skippedExternal++
					continue
				}
				external++
			}
			need[r.target] = &want{id: r.target, asset: isAsset}
			order = append(order, r.target)
		}
	}
	if skippedExternal > 0 {
		a.notes = append(a.notes, fmt.Sprintf("Only the first %d external URLs were checked; %d references to others were not.", a.o.MaxExternal, skippedExternal))
	}
	if len(order) > 0 {
		a.o.logf("Checking %d links, images and files...", len(order))
	}
	a.checked = len(order)
	var mu sync.Mutex
	a.each(len(order), func(i int) {
		w := need[order[i]]
		u := a.urls[w.id]
		if !w.asset {
			a.f.status(a.ctx, u)
			return
		}
		res := a.f.get(a.ctx, u, 6<<20)
		as := &asset{res: res, bytes: len(res.Body), compressed: res.Encoded, cached: cacheable(res.Header), minified: minified(res.Body)}
		res.Body = nil
		a.f.store(u, res)
		mu.Lock()
		a.assets[w.id] = as
		mu.Unlock()
	})
	a.externalRobots()
}

// cacheable reports whether a response may be kept by a browser.
func cacheable(h http.Header) bool {
	cc := strings.ToLower(h.Get("Cache-Control"))
	fresh := false
	for _, part := range strings.Split(cc, ",") {
		part = strings.TrimSpace(part)
		switch {
		case part == "no-store" || part == "no-cache" || part == "max-age=0":
			return false
		case strings.HasPrefix(part, "max-age=") || part == "immutable" || strings.HasPrefix(part, "s-maxage="):
			fresh = true
		}
	}
	if fresh {
		return true
	}
	t, err := http.ParseTime(h.Get("Expires"))
	return err == nil && t.After(time.Now())
}

// minified judges a script or stylesheet by its shape: source written for
// people spends a good share of its bytes on indentation and line breaks.
func minified(body []byte) bool {
	if len(body) < 2048 {
		return true // too small to matter
	}
	layout, atLineStart := 0, true
	for _, c := range body {
		switch {
		case c == '\n' || c == '\r':
			layout++
			atLineStart = true
		case atLineStart && (c == ' ' || c == '\t'):
			layout++
		default:
			atLineStart = false
		}
	}
	return float64(layout)/float64(len(body)) < 0.10
}

// externalRobots reads the robots.txt of other hosts that serve the
// pages' scripts, stylesheets and images.
func (a *audit) externalRobots() {
	hosts := map[string]string{}
	for _, p := range a.pages {
		for _, r := range p.refs {
			if r.kind != refScript && r.kind != refStyle && r.kind != refImage {
				continue
			}
			u, err := url.Parse(a.urls[r.target])
			if err != nil || u.Scheme+"://"+u.Host == a.origin {
				continue
			}
			// Other sites are only asked when external checks are on.
			if !a.o.External && !sameSite(u.Hostname(), a.host) {
				continue
			}
			hosts[u.Host] = u.Scheme + "://" + u.Host
		}
	}
	var names []string
	for h := range hosts {
		names = append(names, h)
	}
	sort.Strings(names)
	if len(names) > 100 {
		names = names[:100]
	}
	var mu sync.Mutex
	a.each(len(names), func(i int) {
		res := a.f.get(a.ctx, hosts[names[i]]+"/robots.txt", 1<<20)
		var rules []agentready.Rule
		if res.ok() && !strings.Contains(res.mediaType(), "html") {
			parsed := agentready.ParseRobots(res.Body)
			var explicit bool
			if rules, explicit = parsed.GroupFor("googlebot"); !explicit {
				rules, _ = parsed.GroupFor("*")
			}
		}
		mu.Lock()
		a.extRule[names[i]] = rules
		mu.Unlock()
	})
}

// target is what requesting a referenced URL returned, or nil when it was
// not requested.
func (a *audit) target(id int) *result {
	u := a.urls[id]
	if i, ok := a.pageAt[u]; ok {
		return a.pages[i].res
	}
	a.f.mu.Lock()
	c := a.f.cache[u]
	a.f.mu.Unlock()
	if c == nil {
		return nil
	}
	return c.res
}

// pageOf maps a referenced URL to the audited page it leads to, following
// redirects; -1 when it is not an audited page.
func (a *audit) pageOf(id int) int {
	u := a.urls[id]
	if i, ok := a.pageAt[u]; ok {
		p := a.pages[i]
		if p.res != nil && len(p.res.Chain) > 0 {
			if j, ok := a.pageAt[p.res.Final]; ok {
				return j
			}
		}
		return i
	}
	if r := a.target(id); r != nil {
		if j, ok := a.pageAt[r.Final]; ok {
			return j
		}
	}
	return -1
}

// graph works out incoming links and click depth.
func (a *audit) graph(startURL string) {
	out := make([][]int, len(a.pages))
	for i, p := range a.pages {
		if a.alias(p) {
			continue // its links are those of the page it redirects to
		}
		seen := map[int]bool{}
		for _, r := range p.refs {
			if r.kind != refLink {
				continue
			}
			j := a.pageOf(r.target)
			if j < 0 || j == i || seen[j] {
				continue
			}
			seen[j] = true
			out[i] = append(out[i], j)
			a.pages[j].incoming[i] = true
		}
	}
	root, ok := a.pageAt[startURL]
	if !ok {
		return
	}
	if p := a.pages[root]; p.res != nil && len(p.res.Chain) > 0 {
		if j, ok := a.pageAt[p.res.Final]; ok {
			a.pages[root].depth = 0
			root = j
		}
	}
	a.pages[root].depth = 0
	queue := []int{root}
	for len(queue) > 0 {
		i := queue[0]
		queue = queue[1:]
		for _, j := range out[i] {
			if a.pages[j].depth < 0 {
				a.pages[j].depth = a.pages[i].depth + 1
				queue = append(queue, j)
			}
		}
	}
}

// alias reports that the page redirects to another audited page, which is
// judged under its own URL.
func (a *audit) alias(p *page) bool {
	if p.res == nil || len(p.res.Chain) == 0 {
		return false
	}
	j, ok := a.pageAt[p.res.Final]
	return ok && a.pages[j] != p
}

// headerNoindex reads every X-Robots-Tag header of a response.
func headerNoindex(h http.Header) bool {
	v := strings.Join(h.Values("X-Robots-Tag"), ", ")
	return hasToken(v, "noindex") || hasToken(v, "none")
}

func (p *page) noindex() bool { return hasToken(p.robots, "noindex") || hasToken(p.robots, "none") }

// canonicalElsewhere reports that the page names another URL as canonical.
func (p *page) canonicalElsewhere() bool {
	return len(p.canon) > 0 && p.canon[0] != p.url && strings.TrimSuffix(p.canon[0], "/") != strings.TrimSuffix(p.url, "/")
}

// indexable pages are the ones meant to appear in search results.
func (p *page) indexable() bool {
	return p.html && p.res.ok() && len(p.res.Chain) == 0 && !p.noindex() && !p.canonicalElsewhere() &&
		!headerNoindex(p.res.Header)
}

func redirectText(r *result) string {
	var parts []string
	for _, h := range r.Chain {
		parts = append(parts, fmt.Sprintf("%s (%d)", h.URL, h.Status))
	}
	return strings.Join(append(parts, r.Final), " -> ")
}

// redirectIssue files a redirected URL under the right issue.
func (a *audit) redirectIssue(pageURL, target string, r *result) {
	if len(r.Chain) == 0 {
		return
	}
	switch {
	case r.Loop && len(r.Chain) >= 10:
		a.add("redirectChains", pageURL, target, "more than 10 redirects: "+redirectText(r))
	case r.Loop:
		a.add("redirectChains", pageURL, target, "redirect loop: "+redirectText(r))
	case len(r.Chain) > 1:
		a.add("redirectChains", pageURL, target, fmt.Sprintf("%d redirects: %s", len(r.Chain), redirectText(r)))
	case r.Chain[0].Status == 301 || r.Chain[0].Status == 308:
		a.add("redirectPermanent", pageURL, target, fmt.Sprintf("%d to %s", r.Chain[0].Status, r.Final))
	default:
		a.add("redirectTemporary", pageURL, target, fmt.Sprintf("%d to %s", r.Chain[0].Status, r.Final))
	}
}

// pageIssues applies the checks that concern one page by itself.
func (a *audit) pageIssues(p *page) {
	u, res := p.url, p.res
	parsed, _ := url.Parse(u)
	if parsed != nil {
		if strings.Contains(parsed.Path, "_") {
			a.add("urlUnderscore", u, "", "")
		}
		n := 0
		for _, values := range parsed.Query() {
			n += len(values)
		}
		if n > maxURLParams {
			a.add("urlTooManyParams", u, "", fmt.Sprintf("%d parameters", n))
		}
	}
	if len(u) > longURL {
		a.add("urlTooLong", u, "", fmt.Sprintf("%d characters", len(u)))
	}
	if p.robotsBlock {
		a.add("blockedFromCrawling", u, "", "disallowed by robots.txt")
	}
	switch {
	case res.Err != nil && res.dnsFailure():
		a.add("crawlDNS", u, "", errText(res.Err))
		return
	case res.Err != nil:
		a.add("crawlFailed", u, "", errText(res.Err))
		return
	case res.Status >= 500:
		a.add("status5xx", u, "", fmt.Sprintf("returned %d", res.Status))
	case res.Status >= 400:
		a.add("status4xx", u, "", fmt.Sprintf("returned %d", res.Status))
	case res.Status >= 300 && !res.Loop:
		a.add("crawlFailed", u, "", fmt.Sprintf("returned %d without a usable Location header", res.Status))
	}
	a.redirectIssue(u, "", res)
	if p.inSitemap {
		switch {
		case len(res.Chain) > 0:
			a.add("sitemapIncorrectPages", u, "", "listed in the sitemap but redirects to "+res.Final)
		case !res.ok():
			a.add("sitemapIncorrectPages", u, "", fmt.Sprintf("listed in the sitemap but returns %d", res.Status))
		case headerNoindex(res.Header) || (p.html && p.noindex() && !a.alias(p)):
			a.add("sitemapIncorrectPages", u, "", "listed in the sitemap but marked noindex")
		case p.html && p.canonicalElsewhere() && !a.alias(p):
			a.add("sitemapIncorrectPages", u, "", "listed in the sitemap but its canonical is "+p.canon[0])
		}
	}
	if headerNoindex(res.Header) {
		a.add("xRobotsNoindex", u, "", "X-Robots-Tag: "+strings.Join(res.Header.Values("X-Robots-Tag"), ", "))
	}
	if !p.html || !res.ok() || a.alias(p) {
		return
	}

	// Head
	title := ""
	if len(p.titles) > 0 {
		title = p.titles[0]
	}
	switch n := len([]rune(title)); {
	case title == "":
		a.add("titleMissing", u, "", "")
	case n > titleMaxChars:
		a.add("titleTooLong", u, "", fmt.Sprintf("%d characters: %q", n, clip(title, 120)))
	case n < titleMinChars:
		a.add("titleTooShort", u, "", fmt.Sprintf("%d characters: %q", n, title))
	}
	if len(p.descs) == 0 || p.descs[0] == "" {
		a.add("descriptionMissing", u, "", "")
	}
	switch {
	case len(p.h1s) == 0:
		a.add("h1Missing", u, "", "")
	case len(p.h1s) > 1:
		a.add("h1Multiple", u, "", fmt.Sprintf("%d h1 headings", len(p.h1s)))
	}
	if title != "" && len(p.h1s) > 0 && strings.EqualFold(p.h1s[0], title) {
		a.add("h1EqualsTitle", u, "", fmt.Sprintf("both are %q", clip(title, 120)))
	}
	switch {
	case p.viewport == nil:
		a.add("viewportMissing", u, "", "")
	case !strings.Contains(strings.ToLower(strings.ReplaceAll(*p.viewport, " ", "")), "width="):
		a.add("viewportNoWidth", u, "", fmt.Sprintf("content=%q", *p.viewport))
	}
	distinct := map[string]bool{}
	for _, c := range p.canon {
		distinct[c] = true
	}
	if len(distinct) > 1 {
		a.add("canonicalMultiple", u, "", fmt.Sprintf("%d different canonical URLs", len(distinct)))
	}
	if p.amp && len(p.canon) == 0 {
		a.add("ampNoCanonical", u, "", "")
	}
	if p.refresh {
		a.add("metaRefresh", u, "", "")
	}
	if !p.charset && !strings.Contains(strings.ToLower(res.Header.Get("Content-Type")), "charset=") {
		a.add("charsetMissing", u, "", "")
	}
	if !p.doctype {
		a.add("doctypeMissing", u, "", "")
	}
	if p.noindex() {
		a.add("blockedFromCrawling", u, "", "meta robots: "+strings.TrimSpace(p.robots))
	}

	// Body
	if p.plugins > 0 {
		a.add("pluginContent", u, "", fmt.Sprintf("%d <object>, <embed> or <applet> elements", p.plugins))
	}
	if p.frames > 0 {
		a.add("frames", u, "", fmt.Sprintf("%d <frame> or <frameset> elements", p.frames))
	}
	if p.links > maxOnPageLinks {
		a.add("tooManyLinks", u, "", fmt.Sprintf("%d links", p.links))
	}
	if p.password && strings.HasPrefix(u, "http://") {
		a.add("nonSecurePages", u, "", "password field on a page served over HTTP")
	}
	for _, m := range uniq(p.mixed, 10) {
		a.add("mixedContent", u, m, "")
	}
	for _, m := range uniq(p.malformed, 10) {
		a.add("linksMalformed", u, "", fmt.Sprintf("href=%q", m))
	}
	for _, m := range uniq(p.noAnchor, 10) {
		a.add("linksNoAnchor", u, m, "")
	}
	for _, m := range uniq(p.longLinks, 5) {
		a.add("linkURLTooLong", u, m, "")
	}
	if n := len(p.noAlt); n > 0 {
		a.add("imagesNoAlt", u, "", fmt.Sprintf("%d images, e.g. %s", n, strings.Join(uniq(p.noAlt, 3), ", ")))
	}
	for _, problem := range uniq(p.badJSONLD, 5) {
		a.add("structuredDataInvalid", u, "", problem)
	}

	// Size, speed and content
	if p.bytes > hugeHTMLBytes {
		a.add("htmlTooLarge", u, "", fmt.Sprintf("%.1f MB of HTML", float64(p.bytes)/(1<<20)))
	}
	if res.Millis > slowPage {
		a.add("slowPages", u, "", fmt.Sprintf("HTML took %.1f s to download", float64(res.Millis)/1000))
	}
	if !res.Encoded && p.bytes > 1024 {
		a.add("uncompressedPages", u, "", fmt.Sprintf("%d KB sent without Content-Encoding", p.bytes/1024))
	}
	if p.bytes > 0 {
		if ratio := float64(p.textBytes) / float64(p.bytes); ratio < lowTextRatio {
			a.add("lowTextRatio", u, "", fmt.Sprintf("%.0f%% text", ratio*100))
		}
	}
	switch {
	case p.words < lowWordCount:
		a.add("lowWordCount", u, "", fmt.Sprintf("%d words", p.words))
	case p.words > tooMuchContent:
		a.add("tooMuchContent", u, "", fmt.Sprintf("%d words", p.words))
	}
	if lm := res.Header.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil && time.Since(t) > outdatedAfterDays*24*time.Hour {
			a.add("outdatedContent", u, "", "Last-Modified: "+t.Format("2006-01-02"))
		}
	}
	if len(p.semantic) < minSemanticElement {
		a.add("lowSemanticHTML", u, "", fmt.Sprintf("%d kinds of semantic element (main, article, section, nav, header, footer, aside, figure)", len(p.semantic)))
	}
	a.languageIssues(p)

	// Place in the site
	if !a.o.Sampled {
		isStart := p.depth == 0
		switch n := len(p.incoming); {
		case n == 0 && p.inSitemap && !isStart:
			a.add("orphanedSitemap", u, "", "no audited page links to it")
		case n == 1 && !isStart:
			for from := range p.incoming {
				a.add("oneIncomingLink", u, "", "only linked from "+pathOf(a.pages[from].url))
			}
		}
		if p.depth > maxClickDepth {
			a.add("deepPages", u, "", fmt.Sprintf("%d clicks from the start page", p.depth))
		}
	}
}

func uniq(list []string, limit int) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
			if len(out) == limit {
				break
			}
		}
	}
	return out
}

// languageIssues checks the lang attribute and hreflang annotations.
func (a *audit) languageIssues(p *page) {
	u := p.url
	if p.lang == "" && len(p.hreflang) == 0 {
		a.add("noLangOrHreflang", u, "", "")
	}
	if len(p.hreflang) == 0 {
		return
	}
	byLang := map[string]map[string]bool{}
	self := ""
	for _, h := range p.hreflang {
		code := strings.ToLower(h.lang)
		if code != "x-default" {
			// BCP 47 separates subtags with hyphens; the registry decides
			// which languages and regions exist.
			if !validHreflang(h.lang) {
				a.add("hreflangInvalid", u, h.href, fmt.Sprintf("hreflang=%q is not a valid language code", h.lang))
			}
		}
		if h.url == "" {
			a.add("hreflangBrokenLinks", u, h.href, "hreflang URL is not absolute")
			continue
		}
		if byLang[code] == nil {
			byLang[code] = map[string]bool{}
		}
		byLang[code][h.url] = true
		if h.url == u && code != "x-default" {
			self = h.lang
		}
	}
	for code, urls := range byLang {
		if len(urls) > 1 {
			a.add("hreflangConflicts", u, "", fmt.Sprintf("hreflang=%q points at %d different URLs", code, len(urls)))
		}
	}
	switch {
	case p.canonicalElsewhere():
		a.add("hreflangConflicts", u, "", "page has hreflang but its canonical is "+p.canon[0])
	case self == "":
		selfListed := false
		for _, urls := range byLang {
			selfListed = selfListed || urls[u]
		}
		if !selfListed {
			a.add("hreflangConflicts", u, "", "no self-referencing hreflang")
		}
	}
	if self != "" && p.lang != "" {
		want, err1 := language.Parse(self)
		have, err2 := language.Parse(p.lang)
		if err1 == nil && err2 == nil {
			wb, _ := want.Base()
			hb, _ := have.Base()
			if wb != hb {
				a.add("hreflangLangMismatch", u, "", fmt.Sprintf("hreflang=%q for this page, but <html lang=%q>", self, p.lang))
			}
		}
	}
}

// validHreflang accepts a language code with an optional script and
// country: "en", "en-AU", "zh-Hant-TW". Deprecated aliases such as en-UK
// and regions that are not countries, such as es-419, are not accepted,
// because search engines ignore them.
func validHreflang(code string) bool {
	if code == "" || strings.Contains(code, "_") {
		return false
	}
	raw, err := language.Raw.Parse(code)
	if err != nil {
		return false
	}
	canon, err := language.Parse(code)
	if err != nil {
		return false
	}
	_, _, region := raw.Raw()
	_, _, canonRegion := canon.Raw()
	if region.String() == "ZZ" {
		return true // no region given
	}
	return region.IsCountry() && region == canonRegion
}

// broken reports whether an external URL is certainly gone. Timeouts and
// refusals are not counted: other sites often turn automated requests away.
func gone(r *result) bool {
	return r.dnsFailure() || r.Status == 404 || r.Status == 410
}

// refIssues applies the checks on what a page links to and loads.
func (a *audit) refIssues(p *page) {
	if !p.html || !p.res.ok() || a.alias(p) {
		return
	}
	u := p.url
	secure := strings.HasPrefix(u, "https://")
	seen := map[[2]int]bool{}
	assetBytes, assetFiles := 0, 0
	for _, r := range p.refs {
		key := [2]int{r.target, int(r.kind)}
		if seen[key] {
			continue
		}
		seen[key] = true
		target := a.urls[r.target]
		internal := a.internal(target)
		res := a.target(r.target)
		switch r.kind {
		case refLink:
			if secure && strings.HasPrefix(target, "http://") {
				a.add("linksToHTTP", u, target, "")
			}
			if r.nofollow {
				if internal {
					a.add("linksInternalNofollow", u, target, "")
				} else {
					a.add("externalNofollow", u, target, "")
				}
			}
			if res == nil {
				continue
			}
			if !internal {
				switch {
				case res.Status == 403:
					a.add("external403", u, target, "")
				case gone(res):
					a.add("linksBrokenExternal", u, target, describe(res))
				}
				continue
			}
			switch {
			case res.Err != nil || res.Status >= 400:
				a.add("linksBrokenInternal", u, target, describe(res))
			case res.ok() && res.mediaType() != "" && !strings.Contains(res.mediaType(), "html"):
				a.add("resourcesAsLinks", u, target, res.mediaType())
			}
			a.redirectIssue(u, target, res)
		case refImage:
			a.blocked(u, target, internal)
			if res == nil {
				continue
			}
			if internal && (res.Err != nil || res.Status >= 400) {
				a.add("imagesBrokenInternal", u, target, describe(res))
			} else if !internal && gone(res) {
				a.add("imagesBrokenExternal", u, target, describe(res))
			}
		case refScript, refStyle:
			a.blocked(u, target, internal)
			as := a.assets[r.target]
			if as == nil {
				continue
			}
			if internal && (as.res.Err != nil || as.res.Status >= 400) {
				a.add("assetsBrokenInternal", u, target, describe(as.res))
			} else if !internal && gone(as.res) {
				a.add("assetsBrokenExternal", u, target, describe(as.res))
			}
			if as.res.ok() {
				assetFiles++
				assetBytes += as.bytes
			}
		case refHreflang:
			if res == nil {
				continue
			}
			switch {
			case res.Err != nil || res.Status >= 400:
				a.add("hreflangBrokenLinks", u, target, "hreflang URL "+describe(res))
			case len(res.Chain) > 0:
				a.add("hreflangBrokenLinks", u, target, "hreflang URL redirects to "+res.Final)
			}
		case refCanonical:
			if res != nil && (res.Err != nil || res.Status >= 400) {
				a.add("canonicalBroken", u, target, "canonical URL "+describe(res))
			}
		}
	}
	if assetFiles > maxAssetFiles {
		a.add("assetsTooMany", u, "", fmt.Sprintf("%d JavaScript and CSS files", assetFiles))
	}
	if assetBytes > maxAssetBytes {
		a.add("assetsTooLarge", u, "", fmt.Sprintf("%.1f MB of JavaScript and CSS", float64(assetBytes)/(1<<20)))
	}
}

// blocked files a resource that robots.txt keeps crawlers away from.
func (a *audit) blocked(pageURL, target string, internal bool) {
	u, err := url.Parse(target)
	if err != nil {
		return
	}
	// robots.txt belongs to an origin: another port has its own.
	if u.Scheme+"://"+u.Host == a.origin {
		if a.robots != nil && !agentready.Allowed(a.rules, u.RequestURI()) {
			a.add("resourcesBlockedInternal", pageURL, target, "disallowed by robots.txt")
		}
		return
	}
	rules := a.extRule[u.Host]
	if rules == nil || agentready.Allowed(rules, u.RequestURI()) {
		return
	}
	if internal {
		a.add("resourcesBlockedInternal", pageURL, target, "disallowed by "+u.Host+"/robots.txt")
	} else {
		a.add("resourcesBlockedExternal", pageURL, target, "disallowed by "+u.Host+"/robots.txt")
	}
}

// assetIssues reports each script and stylesheet once, with a page that
// uses it, rather than once per page.
func (a *audit) assetIssues() {
	firstUse := map[int]string{}
	uses := map[int]int{}
	for _, p := range a.pages {
		if a.alias(p) {
			continue
		}
		seen := map[int]bool{}
		for _, r := range p.refs {
			if (r.kind == refScript || r.kind == refStyle) && !seen[r.target] {
				seen[r.target] = true
				uses[r.target]++
				if _, ok := firstUse[r.target]; !ok {
					firstUse[r.target] = p.url
				}
			}
		}
	}
	ids := make([]int, 0, len(a.assets))
	for id := range a.assets {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	for _, id := range ids {
		as := a.assets[id]
		if !as.res.ok() || as.bytes < 1024 {
			continue
		}
		target := a.urls[id]
		where := fmt.Sprintf("%d KB, used on %d page(s)", as.bytes/1024, uses[id])
		if !as.compressed {
			a.add("assetsUncompressed", firstUse[id], target, where)
		}
		// Caching and minification are yours to fix only on your own files.
		if !a.internal(target) {
			continue
		}
		if !as.cached {
			a.add("assetsUncached", firstUse[id], target, where+"; Cache-Control: "+orNone(as.res.Header.Get("Cache-Control")))
		}
		if !as.minified {
			a.add("assetsUnminified", firstUse[id], target, where)
		}
	}
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// duplicates finds indexable pages that share a title, a description or
// their text.
func (a *audit) duplicates() {
	var idx []int
	for i, p := range a.pages {
		if p.indexable() {
			idx = append(idx, i)
		}
	}
	group := func(id, what string, key func(*page) string) {
		groups := map[string][]int{}
		for _, i := range idx {
			if k := strings.ToLower(key(a.pages[i])); k != "" {
				groups[k] = append(groups[k], i)
			}
		}
		for _, i := range idx {
			p := a.pages[i]
			members := groups[strings.ToLower(key(p))]
			if len(members) < 2 {
				continue
			}
			a.add(id, p.url, "", fmt.Sprintf("same %s as %s: %q", what, a.others(members, i), clip(key(p), 100)))
		}
	}
	group("titleDuplicate", "title", func(p *page) string {
		if len(p.titles) == 0 {
			return ""
		}
		return p.titles[0]
	})
	group("descriptionDuplicate", "meta description", func(p *page) string {
		if len(p.descs) == 0 {
			return ""
		}
		return p.descs[0]
	})

	// Text: identical, or fingerprints within a few bits of each other.
	parent := make([]int, len(a.pages))
	for i := range parent {
		parent[i] = i
	}
	var find func(int) int
	find = func(i int) int {
		for parent[i] != i {
			parent[i] = parent[parent[i]]
			i = parent[i]
		}
		return i
	}
	var texts []int
	for _, i := range idx {
		if a.pages[i].words >= 20 {
			texts = append(texts, i)
		}
	}
	for x := 0; x < len(texts); x++ {
		px := a.pages[texts[x]]
		for y := x + 1; y < len(texts); y++ {
			py := a.pages[texts[y]]
			same := px.textHash == py.textHash
			// The fingerprint is a cheap first look; the sketches decide.
			if !same && px.words >= 50 && py.words >= 50 && bits.OnesCount64(px.simhash^py.simhash) <= 16 {
				same = similarity(px.sketch, py.sketch) >= 0.9
			}
			if same {
				parent[find(texts[x])] = find(texts[y])
			}
		}
	}
	clusters := map[int][]int{}
	for _, i := range texts {
		clusters[find(i)] = append(clusters[find(i)], i)
	}
	for _, i := range texts {
		if members := clusters[find(i)]; len(members) > 1 {
			a.add("contentDuplicate", a.pages[i].url, "", "text is the same or nearly the same as "+a.others(members, i))
		}
	}
}

// others names the other pages of a group, shortest list first.
func (a *audit) others(members []int, self int) string {
	var names []string
	for _, m := range members {
		if m != self {
			names = append(names, pathOf(a.pages[m].url))
		}
	}
	sort.Strings(names)
	if len(names) > 3 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:3], ", "), len(names)-3)
	}
	return strings.Join(names, ", ")
}

// security checks HTTPS, the certificate and the www/non-www pair.
func (a *audit) security() {
	home := clean(a.start)
	local := net.ParseIP(a.host) != nil || a.host == "localhost"
	if a.start.Scheme != "https" {
		if !local {
			a.add("homepageNoHTTPS", home, "", "the site was audited over http://")
		}
		for _, id := range []string{"certificateExpiring", "certificateName", "oldSecurityProtocol", "weakCiphers", "noHSTS", "noHTTPSRedirect"} {
			a.skipped[id] = "the site is not served over HTTPS"
		}
	} else {
		facts := inspectTLS(a.ctx, a.host, a.start.Port(), 10*time.Second)
		if facts.err != nil {
			for _, id := range []string{"certificateExpiring", "certificateName", "oldSecurityProtocol", "weakCiphers"} {
				a.skipped[id] = "TLS connection failed: " + errText(facts.err)
			}
		} else {
			if daysUntil(facts.notAfter) <= certExpiringDays {
				a.add("certificateExpiring", home, a.host, expiryText(facts.notAfter))
			}
			if facts.nameProblem != "" {
				a.add("certificateName", home, a.host, facts.nameProblem)
			}
			if len(facts.oldProtocols) > 0 {
				a.add("oldSecurityProtocol", home, a.host, "accepts "+strings.Join(facts.oldProtocols, " and "))
			}
			if facts.weakCipher != "" {
				a.add("weakCiphers", home, a.host, "accepts "+facts.weakCipher)
			}
		}
		if i, ok := a.pageAt[home]; ok && a.pages[i].res.ok() && a.pages[i].res.Header.Get("Strict-Transport-Security") == "" {
			a.add("noHSTS", home, a.host, "no Strict-Transport-Security header")
		}
		if a.start.Port() != "" {
			a.skipped["noHTTPSRedirect"] = "not checked when the start URL has a port"
		} else {
			plain := a.f.get(a.ctx, "http://"+a.start.Host+"/", 1<<20)
			if plain.ok() && strings.HasPrefix(plain.Final, "http://") {
				canonical := ""
				if strings.Contains(plain.mediaType(), "html") {
					if p := parsePage(plain.Final, plain.Body, a.intern); len(p.canon) > 0 {
						canonical = p.canon[0]
					}
				}
				if !strings.HasPrefix(canonical, "https://") {
					a.add("noHTTPSRedirect", home, "http://"+a.start.Host+"/", "answers 200 without redirecting or canonicalising to HTTPS")
				}
			}
		}
	}
	if local || a.start.Port() != "" {
		a.skipped["wwwResolve"] = "not applicable to this host"
		return
	}
	other := "www." + a.host
	if strings.HasPrefix(a.host, "www.") {
		other = strings.TrimPrefix(a.host, "www.")
	}
	alt := a.f.get(a.ctx, a.start.Scheme+"://"+other+"/", 1<<20)
	if !alt.ok() {
		return // the other hostname does not serve a site
	}
	final, err := url.Parse(alt.Final)
	if err != nil || !strings.EqualFold(final.Hostname(), other) {
		return // it redirects to the audited hostname
	}
	canonical := ""
	if strings.Contains(alt.mediaType(), "html") {
		if p := parsePage(alt.Final, alt.Body, a.intern); len(p.canon) > 0 {
			canonical = p.canon[0]
		}
	}
	// A canonical that points away from the other hostname settles which
	// copy counts, wherever it points.
	if cu, err := url.Parse(canonical); canonical == "" || err != nil || strings.EqualFold(cu.Hostname(), other) {
		a.add("wwwResolve", home, alt.Final, fmt.Sprintf("%s and %s both serve the site, with no redirect or canonical between them", a.host, other))
	}
}

// report assembles the result.
func (a *audit) report(began time.Time, requested int) *Report {
	rep := &Report{URL: clean(a.start), Pages: requested, Sampled: a.o.Sampled, Notes: a.notes,
		Issues: []Issue{}, Passed: []string{}, NotChecked: []Skipped{}, LinksChecked: a.checked}
	for _, p := range a.pages {
		if p.html {
			rep.HTML++
		}
	}
	errPages, warnPages := map[string]bool{}, map[string]bool{}
	for i := range Catalog {
		def := Catalog[i]
		reason := def.Unsupported
		if reason == "" {
			reason = a.skipped[def.ID]
		}
		if reason == "" && def.Needs == needsGraph && a.o.Sampled {
			reason = "needs " + def.Needs
		}
		if reason == "" && def.Needs == needsExtern && !a.o.External {
			reason = "needs " + def.Needs
		}
		if reason != "" {
			rep.NotChecked = append(rep.NotChecked, Skipped{ID: def.ID, Title: def.Title, Reason: reason})
			continue
		}
		n := a.counts[def.ID]
		if n == 0 {
			rep.Passed = append(rep.Passed, def.ID)
			continue
		}
		rep.Issues = append(rep.Issues, Issue{Def: def, Count: n, Pages: len(a.affected[def.ID]), Items: a.findings[def.ID]})
		switch def.Severity {
		case Error:
			rep.Errors += n
			for u := range a.affected[def.ID] {
				errPages[u] = true
			}
		case Warning:
			rep.Warnings += n
			for u := range a.affected[def.ID] {
				warnPages[u] = true
			}
		default:
			rep.Notices += n
		}
	}
	sort.SliceStable(rep.Issues, func(i, j int) bool {
		if ri, rj := severityRank(rep.Issues[i].Severity), severityRank(rep.Issues[j].Severity); ri != rj {
			return ri < rj
		}
		return rep.Issues[i].Count > rep.Issues[j].Count
	})
	rep.PagesWithErrors = len(errPages)
	for u := range warnPages {
		if !errPages[u] {
			rep.PagesWithWarns++
		}
	}
	// Each kind of error on a page costs that page 25 points and each kind
	// of warning 5; health is the average over all pages. Notices are free.
	lost := map[string]float64{}
	for _, is := range rep.Issues {
		cost := map[Severity]float64{Error: 0.25, Warning: 0.05}[is.Severity]
		for u := range a.affected[is.ID] {
			lost[u] += cost
		}
	}
	total := 0.0
	for _, l := range lost {
		total += min(l, 1)
	}
	rep.Health = int(100*(1-min(total/float64(max(requested, 1)), 1)) + 0.5)
	rep.DurationMs = time.Since(began).Milliseconds()
	return rep
}
