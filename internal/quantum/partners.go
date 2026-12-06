package quantum

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/publicsuffix"
)

// A site's visitors also connect to every other host its pages load from:
// scripts, frames, stylesheets, fonts and images served by someone else. Those
// connections are negotiated by the other party, so a site can be in good
// order itself while part of each visit is not. Partners finds those hosts on
// the page and checks each one.

// MaxPartnerHosts is how many third-party hosts one survey checks by default.
const MaxPartnerHosts = 40

const (
	partnerFetchTimeout = 15 * time.Second
	partnerPageLimit    = 2 << 20
	quickTimeout        = 5 * time.Second
	surveyAtOnce        = 20
)

// hostPattern is a structural check for a public DNS name: dot-separated
// labels and a top-level label that starts with a letter, which also rules
// out IP address literals.
var hostPattern = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

// normaliseHost lower-cases a host name and checks that it is a public DNS
// name.
func normaliseHost(name string) (string, error) {
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	if len(host) > 253 || !hostPattern.MatchString(host) {
		return "", errors.New("not a public domain name")
	}
	return host, nil
}

// RegistrableDomain returns the domain a host belongs to, such as example.com
// for shop.example.com or example.co.uk for www.example.co.uk.
func RegistrableDomain(host string) (string, error) {
	domain, err := publicsuffix.EffectiveTLDPlusOne(strings.TrimSuffix(strings.ToLower(host), "."))
	if err != nil {
		return "", errors.New("that name has no registrable domain")
	}
	return domain, nil
}

// QuickResult is what one browser-style handshake says about a host. It is
// the cheap survey used for third-party hosts and subdomains; Scan gives the
// full report.
type QuickResult struct {
	Host      string `json:"host"`
	Reachable bool   `json:"reachable"`
	Error     string `json:"error,omitempty"`
	Version   string `json:"version,omitempty"`
	Group     string `json:"group,omitempty"`
	// PostQuantum: the handshake negotiated a hybrid post-quantum group.
	PostQuantum bool `json:"postQuantum"`
	// P256Chain: every trusted path has a CA certificate with a P-256 key.
	P256Chain bool   `json:"p256Chain"`
	P256CA    string `json:"p256CA,omitempty"`
	ServerKey string `json:"serverKey,omitempty"`
	NotAfter  string `json:"notAfter,omitempty"`
}

// Finding reports whether the handshake showed something to raise with
// whoever runs the host.
func (q QuickResult) Finding() bool {
	return q.Reachable && (!q.PostQuantum || q.P256Chain)
}

// Quick makes a single browser-style handshake to host on port 443.
func Quick(ctx context.Context, host string) QuickResult {
	res := QuickResult{Host: host}
	ctx, cancel := context.WithTimeout(ctx, quickTimeout+time.Second)
	defer cancel()
	ip, err := resolve(ctx, host)
	if err != nil {
		res.Error = err.Error()
		return res
	}
	p := probe(ctx, netip.AddrPortFrom(ip, 443), host, probeSpec{min: tls.VersionTLS12, max: tls.VersionTLS13, groups: browserGroups, timeout: quickTimeout})
	if !p.ok() {
		res.Error = firstNonEmpty(p.Err, "no TLS handshake")
		return res
	}
	res.Reachable = true
	res.Version = versionName(p.State.Version)
	res.Group = groupName(p.State.CurveID)
	res.PostQuantum = isHybrid(p.State.CurveID)
	if cert := describeCertificate(host, p.State.PeerCertificates); cert != nil {
		res.ServerKey, res.NotAfter = cert.PublicKey, cert.NotAfter
		if len(cert.P256CAs) > 0 && !cert.CleanPath {
			res.P256Chain, res.P256CA = true, cert.P256CAs[0]
		}
	}
	return res
}

// SurveyHosts makes one handshake to each host, a few at a time, and returns
// the results in the same order.
func SurveyHosts(ctx context.Context, hosts []string) []QuickResult {
	out := make([]QuickResult, len(hosts))
	slots := make(chan struct{}, surveyAtOnce)
	done := make(chan struct{})
	for i, host := range hosts {
		go func() {
			slots <- struct{}{}
			out[i] = Quick(ctx, host)
			<-slots
			done <- struct{}{}
		}()
	}
	for range hosts {
		<-done
	}
	return out
}

// Partner is one third-party host a page loads from, with what a handshake
// to it showed.
type Partner struct {
	QuickResult
	// Kinds says what the page loads from this host: script, frame,
	// stylesheet, font, image, media or connection.
	Kinds []string `json:"kinds"`
}

// PartnerSurvey is every third-party host found on a page.
type PartnerSurvey struct {
	// Page is the address the page was finally served from.
	Page  string `json:"page,omitempty"`
	Error string `json:"error,omitempty"`
	// Total counts the third-party hosts found; Hosts holds those checked.
	Total     int       `json:"total"`
	Hosts     []Partner `json:"hosts"`
	Findings  int       `json:"findings"`
	ScannedAt string    `json:"scannedAt"`
}

// kindRank orders hosts by how much of the page they can affect: code that
// runs in the page first, pictures last.
var kindRank = map[string]int{"script": 0, "frame": 1, "stylesheet": 2, "font": 3, "media": 4, "image": 5, "connection": 6}

// Partners fetches the page at u with one GET request, lists the other
// organisations' hosts it loads from, and makes one handshake to each.
func Partners(ctx context.Context, u *url.URL, opts Options) (PartnerSurvey, error) {
	out := PartnerSurvey{Hosts: []Partner{}, ScannedAt: time.Now().UTC().Format(time.RFC3339)}
	max := opts.MaxPartners
	if max <= 0 {
		max = MaxPartnerHosts
	}
	page, body, err := fetchPage(ctx, u, opts.UserAgent, opts.Timeout)
	if err != nil {
		return out, err
	}
	out.Page = page.String()

	own := map[string]bool{}
	for _, h := range []string{u.Hostname(), page.Hostname()} {
		if d, err := RegistrableDomain(strings.ToLower(h)); err == nil {
			own[d] = true
		}
	}
	found := pageHosts(body, page)
	var names []string
	for name := range found {
		d, err := RegistrableDomain(name)
		if err != nil || own[d] {
			continue
		}
		names = append(names, name)
	}
	best := func(name string) int {
		rank := len(kindRank)
		for _, k := range found[name] {
			if kindRank[k] < rank {
				rank = kindRank[k]
			}
		}
		return rank
	}
	sort.Slice(names, func(i, j int) bool {
		if a, b := best(names[i]), best(names[j]); a != b {
			return a < b
		}
		return names[i] < names[j]
	})
	out.Total = len(names)
	if len(names) > max {
		names = names[:max]
	}
	for i, res := range SurveyHosts(ctx, names) {
		kinds := found[names[i]]
		sort.Slice(kinds, func(a, b int) bool { return kindRank[kinds[a]] < kindRank[kinds[b]] })
		out.Hosts = append(out.Hosts, Partner{QuickResult: res, Kinds: kinds})
		if res.Finding() {
			out.Findings++
		}
	}
	return out, nil
}

// fetchPage makes one GET request for u, following a few redirects.
func fetchPage(ctx context.Context, u *url.URL, userAgent string, timeout time.Duration) (*url.URL, []byte, error) {
	if timeout <= 0 {
		timeout = partnerFetchTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := &http.Client{
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, errors.New("the page could not be requested")
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	res, err := client.Do(req)
	if err != nil {
		return nil, nil, errors.New("the page could not be fetched")
	}
	defer res.Body.Close()
	if res.StatusCode >= 400 {
		return nil, nil, errors.New("the page answered with an error (HTTP " + res.Status + "), so its contents could not be read")
	}
	if kind := res.Header.Get("Content-Type"); kind != "" && !strings.Contains(kind, "html") {
		return nil, nil, errors.New("the page is not an HTML document")
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, partnerPageLimit))
	if err != nil && len(body) == 0 {
		return nil, nil, errors.New("the page could not be read")
	}
	return res.Request.URL, body, nil
}

// pageHosts reads an HTML document and returns each host it loads something
// from, with the kinds of thing loaded.
func pageHosts(body []byte, page *url.URL) map[string][]string {
	found := map[string][]string{}
	base := page
	add := func(ref, kind string) {
		ref = strings.TrimSpace(ref)
		if ref == "" || kind == "" {
			return
		}
		u, err := base.Parse(ref)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
			return
		}
		name, err := normaliseHost(u.Hostname())
		if err != nil {
			return
		}
		for _, k := range found[name] {
			if k == kind {
				return
			}
		}
		found[name] = append(found[name], kind)
	}
	z := html.NewTokenizer(strings.NewReader(string(body)))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return found
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		t := z.Token()
		attr := map[string]string{}
		for _, a := range t.Attr {
			attr[a.Key] = a.Val
		}
		switch t.Data {
		case "base":
			if u, err := page.Parse(strings.TrimSpace(attr["href"])); err == nil && attr["href"] != "" {
				base = u
			}
		case "script":
			add(attr["src"], "script")
		case "iframe", "frame":
			add(attr["src"], "frame")
		case "embed":
			add(attr["src"], "frame")
		case "object":
			add(attr["data"], "frame")
		case "img":
			add(attr["src"], "image")
		case "video", "audio", "source", "track":
			add(attr["src"], "media")
		case "link":
			add(attr["href"], linkKind(attr["rel"], attr["as"]))
		}
	}
}

// linkKind names what a <link> element makes the browser do. These are the
// fixed keywords of the HTML standard's rel and as attributes.
func linkKind(rel, as string) string {
	for _, word := range strings.Fields(strings.ToLower(rel)) {
		switch word {
		case "stylesheet":
			return "stylesheet"
		case "modulepreload":
			return "script"
		case "preload", "prefetch":
			switch strings.ToLower(as) {
			case "script":
				return "script"
			case "style":
				return "stylesheet"
			case "font":
				return "font"
			case "image":
				return "image"
			}
			return "connection"
		case "preconnect":
			return "connection"
		case "dns-prefetch":
			// Only resolves the name: no TLS connection is made.
			return ""
		case "icon", "apple-touch-icon", "manifest":
			return "image"
		}
	}
	return ""
}
