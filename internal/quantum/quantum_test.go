package quantum

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// tlsServer starts a local HTTPS server with the given TLS settings and
// trusts its certificate for the duration of the test.
func tlsServer(t *testing.T, cfg *tls.Config) (host string, port int) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	srv.TLS = cfg
	srv.StartTLS()
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	old := roots
	roots = pool
	t.Cleanup(func() { roots = old })
	u, _ := url.Parse(srv.URL)
	p, _ := strconv.Atoi(u.Port())
	return u.Hostname(), p
}

func check(t *testing.T, rep *Report, id string) Check {
	t.Helper()
	for _, c := range rep.Checks {
		if c.ID == id {
			return c
		}
	}
	t.Fatalf("no check %s in %+v", id, rep.Checks)
	return Check{}
}

func scanLocal(t *testing.T, cfg *tls.Config) *Report {
	host, port := tlsServer(t, cfg)
	return Scan(context.Background(), host, Options{Port: port, SkipDNSSEC: true})
}

func TestScanReadyServer(t *testing.T) {
	rep := scanLocal(t, &tls.Config{})
	if !rep.Reachable || rep.Level != LevelReady {
		t.Fatalf("level %q, reachable %v: %s", rep.Level, rep.Reachable, rep.Summary)
	}
	for _, id := range []string{"tls13", "pq-key-exchange", "pq-negotiated", "legacy-tls", "certificate-chain"} {
		if c := check(t, rep, id); c.Status != Pass {
			t.Errorf("%s: %s (%s)", id, c.Status, c.Summary)
		}
	}
	if rep.Score != 100 {
		t.Errorf("score %d, want 100", rep.Score)
	}
	if rep.Connection == nil || rep.Connection.Group != "X25519MLKEM768" {
		t.Errorf("connection %+v", rep.Connection)
	}
	if !rep.Certificate.Trusted {
		t.Error("the test certificate should be trusted")
	}
	if len(rep.Failing()) != 0 {
		t.Errorf("failing: %+v", rep.Failing())
	}
}

func TestScanClassicalOnly(t *testing.T) {
	rep := scanLocal(t, &tls.Config{CurvePreferences: []tls.CurveID{tls.X25519, tls.CurveP256}})
	if rep.Level != LevelNotReady {
		t.Fatalf("level %q: %s", rep.Level, rep.Summary)
	}
	c := check(t, rep, "pq-key-exchange")
	if c.Status != Fail || c.FixGuide == nil || !strings.Contains(c.Fix, "ssl_ecdh_curve X25519MLKEM768") {
		t.Errorf("pq-key-exchange: %+v", c)
	}
	if c := check(t, rep, "pq-negotiated"); c.Status != Fail {
		t.Errorf("pq-negotiated: %+v", c)
	}
	if rep.Score != 15+10+20 {
		t.Errorf("score %d", rep.Score)
	}
	prompt := rep.FixPrompt()
	for _, want := range []string{"# Post-quantum readiness fixes for 127.0.0.1:", "## Hybrid post-quantum key exchange", "  - nginx: ssl_ecdh_curve", "- Verify: `golighthouse quantum https://127.0.0.1:"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("fix prompt lacks %q:\n%s", want, prompt)
		}
	}
}

func TestScanTLS12Only(t *testing.T) {
	rep := scanLocal(t, &tls.Config{MaxVersion: tls.VersionTLS12})
	if c := check(t, rep, "tls13"); c.Status != Fail {
		t.Errorf("tls13: %+v", c)
	}
	c := check(t, rep, "pq-key-exchange")
	if c.Status != Fail || !strings.Contains(c.FixGuide.Intro, "Then:") {
		t.Errorf("pq-key-exchange should say to turn on TLS 1.3 first: %+v", c)
	}
	if !strings.Contains(c.Fix, "TLSv1.3;\nThen: ssl_ecdh_curve") {
		t.Errorf("nginx steps should be joined: %q", c.Fix)
	}
	if rep.Level != LevelNotReady || rep.Headline != "No" {
		t.Errorf("level %q headline %q", rep.Level, rep.Headline)
	}
}

func TestScanLegacyTLS(t *testing.T) {
	rep := scanLocal(t, &tls.Config{MinVersion: tls.VersionTLS10})
	if c := check(t, rep, "legacy-tls"); c.Status != Fail || c.Points != 0 {
		t.Errorf("legacy-tls: %+v", c)
	}
	if !strings.Contains(rep.Summary, "worth turning off") {
		t.Errorf("summary: %s", rep.Summary)
	}
}

func TestScanUnreachable(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	rep := Scan(context.Background(), "127.0.0.1", Options{Port: port, SkipDNSSEC: true})
	if rep.Reachable || rep.Level != LevelUnreachable || rep.Error == "" {
		t.Fatalf("%+v", rep)
	}
	if !strings.Contains(rep.FixPrompt(), "Could not open an HTTPS connection") {
		t.Error(rep.FixPrompt())
	}
}

func TestTarget(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Example.com/x":      "example.com:443",
		"https://example.com:8443/":  "example.com:8443",
		"http://example.com:8080/":   "example.com:443",
		"https://[::1]:9443/":        "::1:9443",
		"https://example.com.:443/a": "example.com:443",
	} {
		u, _ := url.Parse(raw)
		h, p := Target(u)
		if got := h + ":" + strconv.Itoa(p); got != want {
			t.Errorf("%s: got %s, want %s", raw, got, want)
		}
	}
	r := &Report{Domain: "::1", Port: 9443}
	if r.Address() != "[::1]:9443" {
		t.Errorf("address %s", r.Address())
	}
}

func TestPageHosts(t *testing.T) {
	page, _ := url.Parse("https://www.example.com/shop/")
	doc := `<html><head>
<link rel="stylesheet" href="https://fonts.example.net/css">
<link rel="preload" as="font" href="//fonts.example.net/a.woff2">
<link rel="canonical" href="https://other.example.org/">
<script src="https://widgets.example.io/chat.js"></script>
<script src="/local.js"></script>
</head><body>
<img src="https://IMG.example.net/a.png">
<iframe src="https://pay.example.io/frame"></iframe>
<a href="https://linked.example.org/">a link is not a load</a>
<script src="data:text/javascript,1"></script>
</body></html>`
	got := pageHosts([]byte(doc), page)
	want := map[string][]string{
		"fonts.example.net":  {"stylesheet", "font"},
		"widgets.example.io": {"script"},
		"www.example.com":    {"script"},
		"img.example.net":    {"image"},
		"pay.example.io":     {"frame"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestPartnersSkipsOwnHosts(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(`<script src="https://cdn.no-such-host.invalid/a.js"></script><img src="https://img.no-such-host.invalid/a.png"><script src="/own.js"></script>`))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL + "/")
	survey, err := Partners(context.Background(), u, Options{UserAgent: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if survey.Total != 2 || len(survey.Hosts) != 2 {
		t.Fatalf("%+v", survey)
	}
	if survey.Hosts[0].Host != "cdn.no-such-host.invalid" || survey.Hosts[0].Kinds[0] != "script" {
		t.Errorf("scripts should come first: %+v", survey.Hosts)
	}
	if survey.Hosts[0].Reachable || survey.Findings != 0 {
		t.Errorf("an unresolvable host is not a finding: %+v", survey)
	}
}

func TestRegistrableDomain(t *testing.T) {
	for host, want := range map[string]string{
		"shop.example.com": "example.com", "example.com": "example.com",
		"www.example.co.uk": "example.co.uk", "a.b.example.com.au": "example.com.au",
	} {
		if got, err := RegistrableDomain(host); err != nil || got != want {
			t.Errorf("%s: got %q, %v; want %q", host, got, err, want)
		}
	}
}

// An interrupted scan scores nothing: cancelled probes are not refusals.
func TestScanInterrupted(t *testing.T) {
	host, port := tlsServer(t, &tls.Config{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	rep := Scan(ctx, host, Options{Port: port, SkipDNSSEC: true})
	if rep.Reachable || rep.Level != LevelUnreachable || len(rep.Checks) != 0 || rep.Score != 0 {
		t.Fatalf("an interrupted scan should report nothing: %+v", rep)
	}
}

func TestIntolerantFixNamesPort(t *testing.T) {
	if g := intolerantFix(8443); !strings.Contains(g.Intro, "-connect HOST:8443") {
		t.Error(g.Intro)
	}
	if !strings.Contains(fixIntolerant.Intro, "HOST:443") {
		t.Error("the shared guide must not change")
	}
}

func TestRegistrableDomainNormalises(t *testing.T) {
	if d, err := RegistrableDomain("CDN.Example.com."); err != nil || d != "example.com" {
		t.Errorf("got %q, %v", d, err)
	}
}

func TestDNSPrefetchIsNotAConnection(t *testing.T) {
	page, _ := url.Parse("https://example.com/")
	got := pageHosts([]byte(`<link rel="dns-prefetch" href="//a.example.net"><link rel="preconnect" href="https://b.example.net">`), page)
	if _, ok := got["a.example.net"]; ok || len(got["b.example.net"]) != 1 {
		t.Errorf("%v", got)
	}
}

func TestLookupDNSSEC(t *testing.T) {
	answers := map[string]string{
		"signed.example":  `{"Status":0,"AD":true,"Answer":[{"type":1,"data":"192.0.2.1"},{"type":46,"data":"A 13 2 300 x"}]}`,
		"plain.example":   `{"Status":0,"AD":false,"Answer":[{"type":1,"data":"192.0.2.1"}]}`,
		"missing.example": `{"Status":3,"AD":true}`,
		"broken.example":  `{"Status":2,"AD":false}`,
	}
	var ua string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ua = r.UserAgent()
		w.Write([]byte(answers[r.URL.Query().Get("name")]))
	}))
	defer srv.Close()
	old := dohEndpoint
	dohEndpoint = srv.URL
	defer func() { dohEndpoint = old }()
	ctx := context.Background()
	if r := lookupDNSSEC(ctx, "signed.example", "ua-test"); !r.Signed || r.Algorithm != 13 || r.Err != "" {
		t.Errorf("signed: %+v", r)
	}
	if ua != "ua-test" {
		t.Errorf("user agent %q", ua)
	}
	if r := lookupDNSSEC(ctx, "plain.example", ""); r.Signed || r.Err != "" {
		t.Errorf("plain: %+v", r)
	}
	if r := lookupDNSSEC(ctx, "missing.example", ""); r.Signed || !strings.Contains(r.Err, "does not exist") {
		t.Errorf("a name that does not exist is not signed: %+v", r)
	}
	if r := lookupDNSSEC(ctx, "broken.example", ""); r.Signed || !strings.Contains(r.Err, "SERVFAIL") {
		t.Errorf("broken: %+v", r)
	}
}

func TestIsPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{"127.0.0.1": false, "10.1.2.3": false, "100.64.0.1": false, "::1": false, "fe80::1": false, "1.1.1.1": true, "2606:4700::1111": true} {
		if got := isPublicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("%s: %v", addr, got)
		}
	}
}

// Target lower-cases the host and drops a trailing dot, which Run relies on
// to fetch the partner page from www when only www resolves.
func TestTargetNormalises(t *testing.T) {
	u, _ := url.Parse("https://Example.COM.:8443/x")
	host, _ := Target(u)
	if host != "example.com" {
		t.Fatal(host)
	}
}
