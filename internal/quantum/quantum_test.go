package quantum

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/http/httptest"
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
