package siteaudit

import (
	"bytes"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"hash/fnv"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Kinds of reference a page makes to another URL.
const (
	refLink = iota
	refImage
	refScript
	refStyle
	refHreflang
	refCanonical
)

// ref is one outgoing reference of a page.
type ref struct {
	target   int // index into audit.urls
	kind     uint8
	nofollow bool
}

type hreflang struct {
	lang string
	href string // as written
	url  string // resolved, "" when it cannot be
}

// page is what the audit keeps of one fetched page.
type page struct {
	url      string
	res      *result // without the body
	html     bool
	bytes    int
	doctype  bool
	lang     string
	amp      bool
	titles   []string
	descs    []string
	h1s      []string
	canon    []string // resolved canonical URLs
	robots   string   // meta robots content, lower-cased
	refresh  bool
	viewport *string
	charset  bool
	hreflang []hreflang
	refs     []ref
	links    int // <a href> count
	password bool
	frames   int
	plugins  int
	semantic map[atom.Atom]bool

	mixed       []string // http:// resources on an https page
	malformed   []string // hrefs that are not usable URLs
	noAnchor    []string // link targets with no text
	noAlt       []string // image URLs without alt
	longLinks   []string
	badJSONLD   []string
	words       int
	textBytes   int
	textHash    [sha1.Size]byte
	simhash     uint64
	sketch      []uint64 // the smallest three-word-phrase hashes of the text
	depth       int      // clicks from the start page; -1 = not reached
	incoming    map[int]bool
	inSitemap   bool
	robotsBlock bool
}

// semanticElements are the HTML elements that say what a region is for.
var semanticElements = map[atom.Atom]bool{
	atom.Main: true, atom.Article: true, atom.Section: true, atom.Nav: true,
	atom.Header: true, atom.Footer: true, atom.Aside: true, atom.Figure: true,
}

// skipText are elements whose content is not page text.
var skipText = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true, atom.Svg: true, atom.Head: true,
}

func attr(n *html.Node, name string) (string, bool) {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, name) {
			return a.Val, true
		}
	}
	return "", false
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func hasToken(list, want string) bool {
	for _, t := range strings.FieldsFunc(strings.ToLower(list), func(r rune) bool { return r == ',' || unicode.IsSpace(r) }) {
		if t == want {
			return true
		}
	}
	return false
}

// textOf is the visible text under a node, with image alt text standing in
// for images.
func textOf(n *html.Node, b *strings.Builder) {
	switch n.Type {
	case html.TextNode:
		b.WriteString(n.Data)
		b.WriteByte(' ')
	case html.ElementNode:
		if skipText[n.DataAtom] {
			return
		}
		if n.DataAtom == atom.Img {
			if alt, _ := attr(n, "alt"); alt != "" {
				b.WriteString(alt)
				b.WriteByte(' ')
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		textOf(c, b)
	}
}

// parsePage reads the facts the checks need out of an HTML document.
// intern turns a URL into its index in the audit's URL table.
func parsePage(pageURL string, body []byte, intern func(string) int) *page {
	p := &page{url: pageURL, html: true, bytes: len(body), semantic: map[atom.Atom]bool{}, depth: -1, incoming: map[int]bool{}}
	base, err := url.Parse(pageURL)
	if err != nil {
		return p
	}
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return p
	}
	secure := base.Scheme == "https"
	resolve := func(raw string) (*url.URL, bool) {
		raw = strings.TrimSpace(raw)
		u, err := base.Parse(raw)
		if err != nil {
			return nil, false
		}
		return u, true
	}
	addRef := func(raw string, kind uint8, nofollow bool) {
		u, ok := resolve(raw)
		if !ok || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return
		}
		if secure && u.Scheme == "http" && kind != refLink && kind != refHreflang && kind != refCanonical {
			p.mixed = append(p.mixed, u.String())
		}
		p.refs = append(p.refs, ref{target: intern(clean(u)), kind: kind, nofollow: nofollow})
	}
	var text strings.Builder
	var walk func(n *html.Node, inBody bool)
	walk = func(n *html.Node, inBody bool) {
		switch n.Type {
		case html.DoctypeNode:
			p.doctype = true
		case html.TextNode:
			if inBody {
				text.WriteString(n.Data)
				text.WriteByte(' ')
			}
		case html.ElementNode:
			if semanticElements[n.DataAtom] {
				p.semantic[n.DataAtom] = true
			}
			switch n.DataAtom {
			case atom.Html:
				p.lang, _ = attr(n, "lang")
				p.lang = strings.TrimSpace(p.lang)
				_, amp := attr(n, "amp")
				_, bolt := attr(n, "⚡")
				p.amp = amp || bolt
			case atom.Base:
				if href, ok := attr(n, "href"); ok {
					if u, ok := resolve(href); ok {
						base = u
					}
				}
			case atom.Title:
				// Only the document title, not <title> inside inline SVG.
				if n.Parent != nil && n.Parent.DataAtom == atom.Head {
					var b strings.Builder
					for c := n.FirstChild; c != nil; c = c.NextSibling {
						if c.Type == html.TextNode {
							b.WriteString(c.Data)
						}
					}
					p.titles = append(p.titles, oneLine(b.String()))
				}
			case atom.Meta:
				name, _ := attr(n, "name")
				content, _ := attr(n, "content")
				equiv, _ := attr(n, "http-equiv")
				if _, ok := attr(n, "charset"); ok {
					p.charset = true
				}
				switch strings.ToLower(strings.TrimSpace(name)) {
				case "description":
					p.descs = append(p.descs, oneLine(content))
				case "robots", "googlebot":
					p.robots += " " + strings.ToLower(content)
				case "viewport":
					v := content
					p.viewport = &v
				}
				switch strings.ToLower(strings.TrimSpace(equiv)) {
				case "refresh":
					p.refresh = true
				case "content-type":
					if strings.Contains(strings.ToLower(content), "charset=") {
						p.charset = true
					}
				}
			case atom.Link:
				rel, _ := attr(n, "rel")
				href, hasHref := attr(n, "href")
				if !hasHref {
					break
				}
				switch {
				case hasToken(rel, "canonical"):
					if u, ok := resolve(href); ok && strings.TrimSpace(href) != "" {
						p.canon = append(p.canon, clean(u))
						addRef(href, refCanonical, false)
					}
				case hasToken(rel, "alternate"):
					if lang, ok := attr(n, "hreflang"); ok {
						h := hreflang{lang: strings.TrimSpace(lang), href: strings.TrimSpace(href)}
						if u, err := url.Parse(h.href); err == nil && u.IsAbs() {
							h.url = clean(u)
							addRef(href, refHreflang, false)
						}
						p.hreflang = append(p.hreflang, h)
					}
				case hasToken(rel, "stylesheet"):
					addRef(href, refStyle, false)
				}
			case atom.Script:
				if src, ok := attr(n, "src"); ok && strings.TrimSpace(src) != "" {
					addRef(src, refScript, false)
				} else if typ, _ := attr(n, "type"); strings.EqualFold(strings.TrimSpace(typ), "application/ld+json") && n.FirstChild != nil {
					if problem := jsonLDProblem(n.FirstChild.Data); problem != "" {
						p.badJSONLD = append(p.badJSONLD, problem)
					}
				}
			case atom.Img:
				src, _ := attr(n, "src")
				if _, ok := attr(n, "alt"); !ok {
					p.noAlt = append(p.noAlt, clip(src, 200))
				}
				if strings.TrimSpace(src) != "" && !strings.HasPrefix(strings.TrimSpace(src), "data:") {
					addRef(src, refImage, false)
				}
			case atom.Iframe, atom.Video, atom.Audio, atom.Source:
				if src, ok := attr(n, "src"); ok && secure {
					if u, ok := resolve(src); ok && u.Scheme == "http" {
						p.mixed = append(p.mixed, u.String())
					}
				}
			case atom.Frame, atom.Frameset:
				p.frames++
			case atom.Object, atom.Embed, atom.Applet:
				p.plugins++
			case atom.Input:
				if typ, _ := attr(n, "type"); strings.EqualFold(strings.TrimSpace(typ), "password") {
					p.password = true
				}
			case atom.H1:
				var b strings.Builder
				textOf(n, &b)
				p.h1s = append(p.h1s, oneLine(b.String()))
			case atom.A:
				href, ok := attr(n, "href")
				if !ok {
					break
				}
				p.links++
				p.anchor(n, href, resolve, addRef)
			}
		}
		if n.Type == html.ElementNode && skipText[n.DataAtom] && n.DataAtom != atom.Head {
			return // nothing inside counts as text or links
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inBody || (n.Type == html.ElementNode && n.DataAtom == atom.Body))
		}
	}
	walk(doc, false)

	words := strings.Fields(text.String())
	p.words = len(words)
	joined := strings.ToLower(strings.Join(words, " "))
	p.textBytes = len(joined)
	p.textHash = sha1.Sum([]byte(joined))
	p.simhash, p.sketch = fingerprint(strings.Fields(joined))
	return p
}

// anchor records one <a href>.
func (p *page) anchor(n *html.Node, href string, resolve func(string) (*url.URL, bool), addRef func(string, uint8, bool)) {
	raw := strings.TrimSpace(href)
	if raw == "" || strings.HasPrefix(raw, "#") {
		return
	}
	u, ok := resolve(raw)
	if !ok {
		// Browsers follow relative references that Go's parser rejects
		// ("12:30-talk.html", "100%-cotton"); only a reference that sets
		// out to be an absolute web URL and fails is malformed.
		lower := strings.ToLower(raw)
		if strings.HasPrefix(lower, "http:") || strings.HasPrefix(lower, "https:") || strings.HasPrefix(lower, "//") {
			p.malformed = append(p.malformed, clip(raw, 200))
		}
		return
	}
	switch u.Scheme {
	case "http", "https":
	default:
		return // mailto:, tel:, javascript: and the like are not page links
	}
	// A scheme typed without its slashes ("https:/x", "http:example.com")
	// parses, but leaves no host or an opaque part.
	if u.Host == "" || u.Opaque != "" || strings.ContainsAny(u.Host, " \t\n") {
		p.malformed = append(p.malformed, clip(raw, 200))
		return
	}
	if len(u.String()) > longLinkURL {
		p.longLinks = append(p.longLinks, clip(u.String(), 200))
	}
	rel, _ := attr(n, "rel")
	addRef(raw, refLink, hasToken(rel, "nofollow"))

	var b strings.Builder
	textOf(n, &b)
	label, _ := attr(n, "aria-label")
	title, _ := attr(n, "title")
	if strings.TrimSpace(b.String()) == "" && strings.TrimSpace(label) == "" && strings.TrimSpace(title) == "" {
		p.noAnchor = append(p.noAnchor, clip(u.String(), 200))
	}
}

// jsonLDProblem says what is wrong with a JSON-LD block, or "".
func jsonLDProblem(raw string) string {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		return "JSON-LD is not valid JSON: " + err.Error()
	}
	var check func(v any, top bool) string
	check = func(v any, top bool) string {
		switch t := v.(type) {
		case []any:
			for _, item := range t {
				if s := check(item, top); s != "" {
					return s
				}
			}
		case map[string]any:
			if graph, ok := t["@graph"]; ok {
				if top && t["@context"] == nil {
					return "JSON-LD has no @context"
				}
				return check(graph, false)
			}
			if top && t["@context"] == nil {
				return "JSON-LD has no @context"
			}
			if t["@type"] == nil && t["@id"] == nil {
				return "JSON-LD item has no @type"
			}
		default:
			return "JSON-LD is not an object"
		}
		return ""
	}
	return check(v, true)
}

func clip(s string, n int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// sketchSize is how many phrase hashes are kept per page.
const sketchSize = 128

// simhash is a 64-bit fingerprint of a text: texts that share most of
// their three-word phrases get fingerprints that differ in few bits.
func simhash(words []string) uint64 {
	h, _ := fingerprint(words)
	return h
}

// fingerprint returns the simhash of a text and a sketch of it: the
// smallest hashes of its three-word phrases, sorted. Two sketches estimate
// how many phrases two texts share without keeping the texts.
func fingerprint(words []string) (uint64, []uint64) {
	if len(words) < 3 {
		return 0, nil
	}
	var weights [64]int
	seen := map[uint64]bool{}
	var hashes []uint64
	h := fnv.New64a()
	for i := 0; i+3 <= len(words); i++ {
		h.Reset()
		h.Write([]byte(words[i]))
		h.Write([]byte{' '})
		h.Write([]byte(words[i+1]))
		h.Write([]byte{' '})
		h.Write([]byte(words[i+2]))
		var sum [8]byte
		v := binary.BigEndian.Uint64(h.Sum(sum[:0]))
		for bit := 0; bit < 64; bit++ {
			if v&(1<<bit) != 0 {
				weights[bit]++
			} else {
				weights[bit]--
			}
		}
		if !seen[v] {
			seen[v] = true
			hashes = append(hashes, v)
		}
	}
	var out uint64
	for bit := 0; bit < 64; bit++ {
		if weights[bit] > 0 {
			out |= 1 << bit
		}
	}
	sort.Slice(hashes, func(i, j int) bool { return hashes[i] < hashes[j] })
	if len(hashes) > sketchSize {
		hashes = append([]uint64(nil), hashes[:sketchSize]...)
	}
	return out, hashes
}

// similarity estimates the share of three-word phrases two texts have in
// common (their Jaccard similarity) from their sketches.
func similarity(a, b []uint64) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	limit := min(sketchSize, len(a)+len(b))
	i, j, taken, shared := 0, 0, 0, 0
	for taken < limit && (i < len(a) || j < len(b)) {
		switch {
		case j >= len(b) || (i < len(a) && a[i] < b[j]):
			i++
		case i >= len(a) || b[j] < a[i]:
			j++
		default:
			shared++
			i++
			j++
		}
		taken++
	}
	return float64(shared) / float64(taken)
}
