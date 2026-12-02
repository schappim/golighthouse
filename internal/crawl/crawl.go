// Package crawl finds the pages of a website: from its sitemaps, by
// following links, or both.
package crawl

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strings"

	"golighthouse/internal/agentready"
	"golighthouse/internal/htmlx"
	"golighthouse/internal/httpx"
)

// Options controls page discovery.
type Options struct {
	Client     *httpx.Client
	Source     string   // "auto" (sitemap, else crawl), "sitemap", "crawl" or "both"
	Sitemaps   []string // explicit sitemap URLs; default: robots.txt, then /sitemap.xml
	Depth      int      // link-crawl depth from the start page
	MaxPages   int      // 0 = no limit
	PerSection int      // at most this many pages per first path segment; 0 = no limit
	Include    []string // keep only paths matching one of these globs
	Exclude    []string // drop paths matching one of these globs
	KeepQuery  bool     // treat ?a=b variants as separate pages
	Log        func(format string, args ...any)
}

// Result is the discovered page list.
type Result struct {
	Pages    []string `json:"pages"`
	Source   string   `json:"source"`
	Sitemaps []string `json:"sitemaps,omitempty"`
	Found    int      `json:"found"` // before filters and limits
	Notes    []string `json:"notes,omitempty"`
}

func (o *Options) logf(format string, args ...any) {
	if o.Log != nil {
		o.Log(format, args...)
	}
}

// nonPageExt are file types that are not HTML pages.
var nonPageExt = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true, ".webp": true, ".avif": true, ".svg": true, ".ico": true,
	".pdf": true, ".zip": true, ".gz": true, ".tar": true, ".mp4": true, ".mp3": true, ".mov": true, ".webm": true,
	".css": true, ".js": true, ".mjs": true, ".json": true, ".xml": true, ".rss": true, ".atom": true, ".txt": true,
	".md": true, ".csv": true, ".woff": true, ".woff2": true, ".ttf": true, ".eot": true, ".dmg": true, ".exe": true,
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true, ".stl": true, ".ics": true,
}

func sameSite(a, b string) bool {
	return strings.EqualFold(strings.TrimPrefix(a, "www."), strings.TrimPrefix(b, "www."))
}

// normalize resolves a reference against base and returns the canonical
// page URL, or "" when it is not a page on the same site.
func normalize(base *url.URL, ref string, keepQuery bool) string {
	u, err := base.Parse(strings.TrimSpace(ref))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !sameSite(u.Hostname(), base.Hostname()) {
		return ""
	}
	u.Fragment = ""
	if !keepQuery {
		u.RawQuery = ""
	}
	// A sitemap on https://example.com may list www or http URLs of the
	// same site; audit them on the origin the user gave.
	u.Scheme, u.Host = base.Scheme, base.Host
	if u.Path == "" {
		u.Path = "/"
	}
	if nonPageExt[strings.ToLower(path.Ext(u.Path))] {
		return ""
	}
	return u.String()
}

// globToRegexp turns a path glob into a regular expression: * matches
// anything, including slashes.
func globToRegexp(glob string) *regexp.Regexp {
	parts := strings.Split(glob, "*")
	for i, p := range parts {
		parts[i] = regexp.QuoteMeta(p)
	}
	re, err := regexp.Compile("^" + strings.Join(parts, ".*") + "$")
	if err != nil {
		return regexp.MustCompile(`$^`)
	}
	return re
}

func matchAny(globs []string, p string) bool {
	for _, g := range globs {
		if globToRegexp(g).MatchString(p) {
			return true
		}
	}
	return false
}

// section is the first path segment, the unit --per-section samples by.
func section(pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil {
		return "/"
	}
	seg := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 2)
	if len(seg) < 2 {
		return "/"
	}
	return "/" + seg[0]
}

// Filter applies the include/exclude globs and the limits, keeping the
// start page first.
func Filter(pages []string, start string, o Options) []string {
	seen := map[string]bool{}
	perSection := map[string]int{}
	var out []string
	add := func(p string, force bool) {
		if p == "" || seen[p] {
			return
		}
		u, err := url.Parse(p)
		if err != nil {
			return
		}
		if !force {
			if len(o.Include) > 0 && !matchAny(o.Include, u.Path) {
				return
			}
			if matchAny(o.Exclude, u.Path) {
				return
			}
			if o.PerSection > 0 && perSection[section(p)] >= o.PerSection {
				return
			}
		}
		if o.MaxPages > 0 && len(out) >= o.MaxPages {
			return
		}
		seen[p] = true
		perSection[section(p)]++
		out = append(out, p)
	}
	if start != "" && len(o.Include) == 0 {
		add(start, true)
	}
	for _, p := range pages {
		add(p, false)
	}
	return out
}

// Discover finds the pages of the site that start belongs to.
func Discover(ctx context.Context, start *url.URL, o Options) (*Result, error) {
	res := &Result{}
	source := o.Source
	if source == "" {
		source = "auto"
	}
	startURL := normalize(start, start.String(), o.KeepQuery)
	var pages []string
	if source != "crawl" {
		found, maps := fromSitemaps(ctx, start, &o)
		res.Sitemaps = maps
		pages = append(pages, found...)
		if len(found) > 0 {
			res.Source = "sitemap"
		} else if source == "sitemap" {
			return nil, fmt.Errorf("no pages found in a sitemap for %s (try --source crawl)", start.Host)
		} else {
			res.Notes = append(res.Notes, "No sitemap with pages found; followed links instead.")
		}
	}
	if source == "crawl" || source == "both" || (source == "auto" && len(pages) == 0) {
		limit := o.MaxPages
		if limit <= 0 {
			limit = 5000
		}
		crawled := followLinks(ctx, start, &o, limit)
		pages = append(pages, crawled...)
		if res.Source == "" {
			res.Source = "crawl"
		} else {
			res.Source = "sitemap+crawl"
		}
	}
	unique := map[string]bool{}
	for _, p := range pages {
		unique[p] = true
	}
	res.Found = len(unique)
	res.Pages = Filter(pages, startURL, o)
	if len(res.Pages) == 0 {
		return nil, fmt.Errorf("no pages found for %s", start.Host)
	}
	if res.Found > len(res.Pages) {
		res.Notes = append(res.Notes, fmt.Sprintf("%d pages found; %d selected by the filters and limits.", res.Found, len(res.Pages)))
	}
	return res, nil
}

type sitemapXML struct {
	XMLName xml.Name
	URLs    []struct {
		Loc string `xml:"loc"`
	} `xml:"url"`
	Sitemaps []struct {
		Loc string `xml:"loc"`
	} `xml:"sitemap"`
}

// fromSitemaps reads every sitemap of the site, following sitemap indexes.
func fromSitemaps(ctx context.Context, start *url.URL, o *Options) (pages, read []string) {
	origin := start.Scheme + "://" + start.Host
	queue := append([]string{}, o.Sitemaps...)
	if len(queue) == 0 {
		if rb := o.Client.Get(ctx, origin+"/robots.txt", nil); rb.OK() && !rb.LooksLikeHTML() {
			for _, sm := range agentready.ParseRobots(rb.Body).Sitemaps {
				if u, err := start.Parse(sm); err == nil {
					queue = append(queue, u.String())
				}
			}
		}
	}
	if len(queue) == 0 {
		queue = []string{origin + "/sitemap.xml", origin + "/sitemap_index.xml"}
	}
	seenMap := map[string]bool{}
	seenPage := map[string]bool{}
	for len(queue) > 0 && len(read) < 2000 && ctx.Err() == nil {
		sm := queue[0]
		queue = queue[1:]
		if seenMap[sm] {
			continue
		}
		seenMap[sm] = true
		resp := o.Client.GetLimit(ctx, sm, nil, 64<<20)
		if !resp.OK() {
			continue
		}
		body := httpx.Gunzip(resp.Body, 256<<20)
		var doc sitemapXML
		dec := xml.NewDecoder(bytes.NewReader(body))
		dec.Strict = false
		if err := dec.Decode(&doc); err != nil {
			// A plain-text sitemap is one URL per line.
			if !resp.LooksLikeHTML() && bytes.HasPrefix(bytes.TrimSpace(body), []byte("http")) {
				for _, line := range strings.Split(string(body), "\n") {
					if p := normalize(start, line, o.KeepQuery); p != "" && !seenPage[p] {
						seenPage[p] = true
						pages = append(pages, p)
					}
				}
				read = append(read, sm)
			}
			continue
		}
		read = append(read, sm)
		for _, s := range doc.Sitemaps {
			if loc := strings.TrimSpace(s.Loc); loc != "" {
				queue = append(queue, loc)
			}
		}
		for _, u := range doc.URLs {
			if p := normalize(start, u.Loc, o.KeepQuery); p != "" && !seenPage[p] {
				seenPage[p] = true
				pages = append(pages, p)
			}
		}
		o.logf("  sitemap %s: %d pages so far", sm, len(pages))
	}
	return pages, read
}

// followLinks walks the site breadth-first from the start page.
func followLinks(ctx context.Context, start *url.URL, o *Options, limit int) []string {
	depth := o.Depth
	if depth <= 0 {
		depth = 3
	}
	var rules []agentready.Rule
	origin := start.Scheme + "://" + start.Host
	if rb := o.Client.Get(ctx, origin+"/robots.txt", nil); rb.OK() && !rb.LooksLikeHTML() {
		rules, _ = agentready.ParseRobots(rb.Body).GroupFor("*")
	}
	first := normalize(start, start.String(), o.KeepQuery)
	seen := map[string]bool{first: true}
	level := []string{first}
	var pages []string
	for d := 0; d <= depth && len(level) > 0; d++ {
		var next []string
		for _, page := range level {
			if ctx.Err() != nil || len(pages) >= limit {
				return pages
			}
			resp := o.Client.Get(ctx, page, map[string]string{"Accept": "text/html,application/xhtml+xml"})
			if !resp.OK() || !strings.Contains(resp.ContentType(), "html") {
				continue
			}
			pages = append(pages, page)
			if len(pages)%25 == 0 {
				o.logf("  crawled %d pages", len(pages))
			}
			if d == depth {
				continue
			}
			base, err := url.Parse(resp.FinalURL)
			if err != nil || !sameSite(base.Hostname(), start.Hostname()) {
				base = start
			}
			doc := htmlx.Parse(resp.Body)
			if doc.Base != "" {
				if b, err := base.Parse(doc.Base); err == nil {
					base = b
				}
			}
			var links []string
			for _, a := range doc.Anchors {
				abs, err := base.Parse(a)
				if err != nil {
					continue
				}
				p := normalize(start, abs.String(), o.KeepQuery)
				if p == "" || seen[p] {
					continue
				}
				if u, _ := url.Parse(p); u != nil && !agentready.Allowed(rules, u.EscapedPath()) {
					continue
				}
				seen[p] = true
				links = append(links, p)
			}
			sort.Strings(links)
			next = append(next, links...)
		}
		level = next
	}
	return pages
}
