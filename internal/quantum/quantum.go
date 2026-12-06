// Package quantum checks how ready a site's HTTPS endpoint is for
// post-quantum cryptography: hybrid ML-KEM key exchange, TLS versions, the
// certificate chain (P-256 CA keys, which Chrome has said it will stop
// trusting), DNSSEC, and the third-party hosts and subdomains a site's
// visitors also connect to.
//
// The checks and their wording come from the isitquantumready.com scanner.
// Facts about deadlines and recommendations in the texts come from the NSA
// advisory of 2 December 2026 and the Chrome and Let's Encrypt announcements
// of 3 December 2026, and need revisiting as those change.
package quantum

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status is the outcome of one check. Future marks something that is
// classical today because no post-quantum option can be deployed yet; it is
// reported but not scored.
type Status string

const (
	Pass   Status = "pass"
	Fail   Status = "fail"
	Warn   Status = "warn"
	Info   Status = "info"
	Future Status = "future"
)

// Readiness levels.
const (
	LevelReady       = "ready"
	LevelPartial     = "partial"
	LevelNotReady    = "not-ready"
	LevelUnreachable = "unreachable"
)

const (
	categoryKeyExchange = "Key exchange"
	categoryProtocol    = "Protocol hygiene"
	categoryIdentity    = "Authentication"
)

// ChromeP256Deadline is the date from which Chrome has said it will reject
// certificate chains containing a P-256 CA key (announced 3 December 2026).
const ChromeP256Deadline = "2027-03-15"

// RulesVersion names the set of checks and scoring in force, as in the
// isitquantumready.com scanner they come from.
const RulesVersion = "2026-12-06"

// Check is one result.
type Check struct {
	ID        string    `json:"id"`
	Category  string    `json:"category"`
	Title     string    `json:"title"`
	Status    Status    `json:"status"`
	Summary   string    `json:"summary"`
	Detail    string    `json:"detail,omitempty"`
	Fix       string    `json:"fix,omitempty"`
	FixGuide  *FixGuide `json:"fixGuide,omitempty"`
	Points    int       `json:"points"`
	MaxPoints int       `json:"maxPoints"`
}

// Scored reports whether the check counts toward the score.
func (c Check) Scored() bool { return c.MaxPoints > 0 }

// GroupResult says whether the server accepts one hybrid group.
type GroupResult struct {
	Name string `json:"name"`
	// Supported is "yes", "no" or "unknown" (the probe got no answer).
	Supported string `json:"supported"`
}

// ConnectionInfo describes the connection a browser would get.
// It comes from the browser-style handshake when that worked (Browser),
// else from whichever classical handshake did.
type ConnectionInfo struct {
	Version string `json:"version"`
	Group   string `json:"group"`
	Cipher  string `json:"cipher"`
	ALPN    string `json:"alpn,omitempty"`
	Browser bool   `json:"browser"`
}

// Report is the result of a quantum-readiness scan of one host.
type Report struct {
	Domain       string           `json:"domain"`
	Requested    string           `json:"requested,omitempty"`
	Port         int              `json:"port"`
	Reachable    bool             `json:"reachable"`
	Error        string           `json:"error,omitempty"`
	IP           string           `json:"ip,omitempty"`
	ScannedAt    string           `json:"scannedAt"`
	DurationMs   int64            `json:"durationMs"`
	RulesVersion string           `json:"rulesVersion"`
	Score        int              `json:"score"`
	Level        string           `json:"level"`
	Headline     string           `json:"headline"`
	Summary      string           `json:"summary"`
	Connection   *ConnectionInfo  `json:"connection,omitempty"`
	KeyExchange  []GroupResult    `json:"keyExchange,omitempty"`
	Certificate  *CertificateInfo `json:"certificate,omitempty"`
	Checks       []Check          `json:"checks"`
	// Partners are the other organisations' hosts the page loads from.
	Partners *PartnerSurvey `json:"partners,omitempty"`
	// Subdomains are the hostnames certificate transparency logs list
	// under the site's registrable domain.
	Subdomains *Estate `json:"subdomains,omitempty"`
}

// Failing lists the checks that failed or warn, scored failures first.
func (r *Report) Failing() []Check {
	var scored, other []Check
	for _, c := range r.Checks {
		switch {
		case c.Status == Fail && c.Scored():
			scored = append(scored, c)
		case c.Status == Fail || c.Status == Warn:
			other = append(other, c)
		}
	}
	return append(scored, other...)
}

// Options tune a scan.
type Options struct {
	// Port is the TLS port to probe; 0 means 443.
	Port int
	// UserAgent is sent with the HTTP requests: the partner page fetch, the
	// DNSSEC lookup and the certificate transparency searches.
	UserAgent string
	// Timeout bounds the partner page fetch; 0 means 15 seconds.
	Timeout time.Duration
	// Partners also checks the third-party hosts the page loads from.
	Partners bool
	// MaxPartners caps how many third-party hosts are checked (0: 40).
	MaxPartners int
	// Subdomains also surveys the hostnames under the registrable domain
	// found in certificate transparency logs.
	Subdomains bool
	// MaxSubdomains caps how many of those are checked (0: 60).
	MaxSubdomains int
	// SkipDNSSEC leaves out the DNS-over-HTTPS lookup.
	SkipDNSSEC bool
	// Log receives progress lines.
	Log func(format string, args ...any)
}

// Target is where to scan: the host name and port of a URL. The port is
// the URL's own for https URLs that name one, else 443.
func Target(u *url.URL) (host string, port int) {
	host = strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	port = 443
	if u.Scheme == "https" {
		if p, err := strconv.Atoi(u.Port()); err == nil && p > 0 && p < 65536 {
			port = p
		}
	}
	return host, port
}

// Run scans the site at u and, as asked, the hosts it depends on.
func Run(ctx context.Context, u *url.URL, opts Options) *Report {
	host, port := Target(u)
	if opts.Port == 0 {
		opts.Port = port
	}
	logf := opts.Log
	if logf == nil {
		logf = func(string, ...any) {}
	}
	logf("Checking post-quantum readiness of %s...", host)
	rep := Scan(ctx, host, opts)
	if opts.Partners && ctx.Err() == nil {
		logf("Checking the third-party hosts %s loads from...", u.Host)
		page := *u
		if rep.Requested != "" && host == rep.Requested {
			// The name itself did not resolve, so fetch the www host.
			page.Host = rep.Domain
			if p := u.Port(); p != "" {
				page.Host = net.JoinHostPort(rep.Domain, p)
			}
		}
		survey, err := Partners(ctx, &page, opts)
		if err != nil {
			survey.Error = err.Error()
		}
		rep.Partners = &survey
	}
	if opts.Subdomains && ctx.Err() == nil {
		logf("Looking up the subdomains of %s in certificate transparency logs...", host)
		est, err := Survey(ctx, host, opts.MaxSubdomains, 16*time.Second, opts.UserAgent)
		if err != nil {
			est.Error = err.Error()
		}
		rep.Subdomains = &est
	}
	return rep
}

// resolve returns the address to probe for host: the host itself when it is
// an IP address, else its first IPv4 address, else its first IPv6 address.
// Probes then all connect to that one address.
func resolve(ctx context.Context, host string) (netip.Addr, error) {
	if ip, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		return ip.Unmap(), nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return netip.Addr{}, errors.New("no address found for this name")
		}
		return netip.Addr{}, errors.New("DNS lookup failed")
	}
	for _, a := range addrs {
		if a.Unmap().Is4() {
			return a.Unmap(), nil
		}
	}
	if len(addrs) > 0 {
		return addrs[0], nil
	}
	return netip.Addr{}, errors.New("no address found for this name")
}

// isPublicAddr reports whether an address is reachable from the internet:
// not private, loopback, link-local, unspecified or shared address space.
func isPublicAddr(ip netip.Addr) bool {
	ip = ip.Unmap()
	if ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() || ip.IsMulticast() {
		return false
	}
	return !netip.MustParsePrefix("100.64.0.0/10").Contains(ip)
}

func isIPLiteral(host string) bool {
	_, err := netip.ParseAddr(strings.Trim(host, "[]"))
	return err == nil
}

// Scan runs every probe against host and builds the report.
func Scan(ctx context.Context, host string, opts Options) *Report {
	port := opts.Port
	if port == 0 {
		port = 443
	}
	started := time.Now()
	rep := &Report{Domain: host, Port: port, ScannedAt: started.UTC().Format(time.RFC3339), RulesVersion: RulesVersion, Checks: []Check{}}
	finish := func() *Report {
		rep.DurationMs = time.Since(started).Milliseconds()
		return rep
	}
	unreachable := func(reason string) *Report {
		rep.Level = LevelUnreachable
		rep.Headline = "Couldn't scan it"
		rep.Error = reason
		rep.Summary = fmt.Sprintf("Could not open an HTTPS connection to %s on port %d: %s.", host, port, reason)
		return finish()
	}

	ip, err := resolve(ctx, host)
	if err != nil && !isIPLiteral(host) && !strings.HasPrefix(host, "www.") {
		if wwwIP, wwwErr := resolve(ctx, "www."+host); wwwErr == nil {
			rep.Requested, rep.Domain = host, "www."+host
			host, ip, err = "www."+host, wwwIP, nil
		}
	}
	if err != nil {
		return unreachable(err.Error())
	}
	rep.IP = ip.String()
	addr := netip.AddrPortFrom(ip, uint16(port))
	// An IP address is not a valid SNI name.
	sni := host
	if isIPLiteral(host) {
		sni = ""
	}

	specs := map[string]probeSpec{
		"browser":   {min: tls.VersionTLS12, max: tls.VersionTLS13, groups: browserGroups},
		"classical": {min: tls.VersionTLS13, max: tls.VersionTLS13, groups: classicalGroups},
		"tls12":     {min: tls.VersionTLS12, max: tls.VersionTLS12, groups: classicalGroups},
		"legacy":    {min: tls.VersionTLS10, max: tls.VersionTLS11, groups: classicalGroups, legacyCiphers: true},
	}
	for _, g := range hybridGroups {
		spec := probeSpec{min: tls.VersionTLS13, max: tls.VersionTLS13, groups: []tls.CurveID{g}}
		if g != tls.X25519MLKEM768 {
			spec.timeout = rareGroupTimeout
		}
		specs["pq:"+groupName(g)] = spec
	}

	results := make(map[string]probeResult, len(specs))
	dnssec := dnssecResult{Err: "not looked up"}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, spec := range specs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := probe(ctx, addr, sni, spec)
			mu.Lock()
			results[name] = r
			mu.Unlock()
		}()
	}
	// Names that resolve to private addresses are internal: their DNS is
	// not public, and their names are not sent to a public resolver.
	lookDNSSEC := !opts.SkipDNSSEC && !isIPLiteral(host) && isPublicAddr(ip)
	if lookDNSSEC {
		wg.Add(1)
		go func() {
			defer wg.Done()
			dnssec = lookupDNSSEC(ctx, host, opts.UserAgent)
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		// An interrupted probe says nothing about the server, so score
		// nothing rather than read it as a refusal.
		return unreachable("the scan was interrupted before every probe finished")
	}

	browser, classical, tls12, legacy := results["browser"], results["classical"], results["tls12"], results["legacy"]

	connected := false
	anyHandshake := false
	for _, r := range results {
		connected = connected || r.Outcome != outcomeNoConn
		anyHandshake = anyHandshake || r.ok()
	}
	if !connected {
		return unreachable(firstNonEmpty(browser.Err, "connection failed"))
	}
	if !anyHandshake {
		return unreachable("the server accepted the connection but no TLS handshake completed (" + firstNonEmpty(browser.Err, "no answer") + ")")
	}
	rep.Reachable = true

	// Facts drawn from the probes.
	var supported []string
	pqInconclusive := false
	for _, g := range hybridGroups {
		r := results["pq:"+groupName(g)]
		state := "no"
		switch {
		case r.ok():
			state = "yes"
			supported = append(supported, groupName(g))
		case r.Outcome == outcomeTimeout || r.Outcome == outcomeNoConn:
			state = "unknown"
			pqInconclusive = true
		}
		rep.KeyExchange = append(rep.KeyExchange, GroupResult{Name: groupName(g), Supported: state})
	}
	hasTLS13 := classical.ok() || len(supported) > 0 || (browser.ok() && browser.State.Version == tls.VersionTLS13)
	negotiatedHybrid := browser.ok() && isHybrid(browser.State.CurveID)
	// A handshake that offers a post-quantum share fails while plain classical
	// ones succeed: the larger ClientHello is being mishandled on the way.
	intolerant := !browser.ok() && (classical.ok() || tls12.ok())

	// Describe the connection a browser would get, falling back to whichever
	// handshake did complete.
	basis := browser
	for _, alt := range []probeResult{classical, tls12, legacy} {
		if basis.ok() {
			break
		}
		basis = alt
	}
	if basis.ok() {
		rep.Connection = &ConnectionInfo{
			Version: versionName(basis.State.Version),
			Group:   groupName(basis.State.CurveID),
			Cipher:  tls.CipherSuiteName(basis.State.CipherSuite),
			ALPN:    basis.State.NegotiatedProtocol,
			Browser: browser.ok(),
		}
		rep.Certificate = describeCertificate(host, basis.State.PeerCertificates)
	}

	// 1. TLS 1.3.
	c := Check{ID: "tls13", Category: categoryKeyExchange, Title: "TLS 1.3", MaxPoints: 15}
	if hasTLS13 {
		c.Status, c.Points = Pass, c.MaxPoints
		c.Summary = "TLS 1.3 is enabled, which post-quantum key exchange requires."
	} else {
		c.Status = Fail
		c.Summary = "TLS 1.3 is not available. Post-quantum key exchange is only defined for TLS 1.3."
		c.setFix(fixTLS13)
	}
	rep.Checks = append(rep.Checks, c)

	// 2. Hybrid post-quantum key exchange on offer.
	c = Check{ID: "pq-key-exchange", Category: categoryKeyExchange, Title: "Hybrid post-quantum key exchange", MaxPoints: 35}
	switch {
	case len(supported) > 0:
		c.Status, c.Points = Pass, c.MaxPoints
		c.Summary = "The server accepts " + joinAnd(supported) + "."
		c.Detail = "Each group was tested with its own TLS 1.3 handshake offering nothing else."
	case intolerant:
		c.Status = Fail
		c.Summary = "Handshakes that offer a post-quantum key share fail, while classical ones succeed."
		c.Detail = "Browser-style handshake: " + firstNonEmpty(browser.Err, "no answer") + "."
		c.setFix(intolerantFix(port))
	case pqInconclusive && hasTLS13:
		c.Status = Warn
		c.Summary = "The post-quantum handshakes got no answer in time, so this could not be determined."
		c.Detail = "Scan again in a minute. If it keeps happening, something on the path may be dropping the larger post-quantum ClientHello."
	default:
		c.Status = Fail
		c.Summary = "None of X25519MLKEM768, SecP256r1MLKEM768 or SecP384r1MLKEM1024 is accepted."
		c.Detail = "Traffic recorded today is not protected against a future quantum computer. The NSA's advisory of 2 December 2026 recommends hybrid key exchange on internet-facing servers."
		c.setFix(fixHybrid)
		if !hasTLS13 {
			c.setFix(fixTLS13.then(fixHybrid))
		}
	}
	rep.Checks = append(rep.Checks, c)

	// 3. Does a browser actually get it?
	c = Check{ID: "pq-negotiated", Category: categoryKeyExchange, Title: "Browsers get post-quantum key exchange", MaxPoints: 20}
	switch {
	case negotiatedHybrid:
		c.Status, c.Points = Pass, c.MaxPoints
		c.Summary = "A browser-style handshake negotiated " + groupName(browser.State.CurveID) + "."
		c.Detail = "The scanner offered X25519MLKEM768 alongside classical curves, as current browsers do, and the server chose the hybrid group."
	case len(supported) > 0 && browser.ok():
		c.Status = Fail
		c.Summary = "The server supports a hybrid group but chose " + groupName(browser.State.CurveID) + " when offered both."
		c.Detail = "Browsers offer X25519MLKEM768 together with classical curves. This server picked the classical one, so real visitors are not protected."
		c.setFix(fixPreferred)
	case len(supported) > 0:
		c.Status = Fail
		c.Summary = "A hybrid group works on its own, but a browser-style handshake offering several groups failed."
		c.Detail = "Browser-style handshake: " + firstNonEmpty(browser.Err, "no answer") + "."
		c.setFix(intolerantFix(port))
	default:
		c.Status = Fail
		c.Summary = "Visitors' browsers fall back to classical key exchange" + classicalSuffix(basis) + "."
	}
	rep.Checks = append(rep.Checks, c)

	// 4. Legacy protocol versions.
	c = Check{ID: "legacy-tls", Category: categoryProtocol, Title: "TLS 1.0 and 1.1 are off", MaxPoints: 10}
	switch {
	case legacy.ok():
		c.Status = Fail
		c.Summary = "The server still accepts " + versionName(legacy.State.Version) + "."
		c.Detail = "Old protocol versions can't carry post-quantum key exchange and have known weaknesses of their own."
		c.setFix(fixLegacy)
	case legacy.Outcome == outcomeTimeout:
		c.Status, c.Points = Info, c.MaxPoints
		c.Summary = "The TLS 1.0/1.1 handshake got no answer, which usually means these versions are off."
	default:
		c.Status, c.Points = Pass, c.MaxPoints
		c.Summary = "TLS 1.0 and 1.1 are refused."
	}
	rep.Checks = append(rep.Checks, c)

	// 5. TLS 1.2 fallback (not scored).
	c = Check{ID: "tls12-fallback", Category: categoryProtocol, Title: "TLS 1.2 fallback", Status: Info}
	switch {
	case tls12.ok():
		c.Summary = "TLS 1.2 is still accepted, with " + groupName(tls12.State.CurveID) + " key exchange."
		c.Detail = "That keeps older clients working, but TLS 1.2 has no post-quantum key exchange, so those clients rely on elliptic curves alone. Plan to retire it once your traffic allows."
		if tls12.State.CurveID == tls.CurveP256 {
			c.Status = Warn
			c.Detail += " This server chose P-256 here, the curve named in public reporting on the weaknesses disclosed in December 2026; prefer P-384."
		}
	case tls12.Outcome == outcomeTimeout:
		c.Summary = "The TLS 1.2 handshake got no answer, so this could not be determined."
	default:
		c.Status = Pass
		c.Summary = "TLS 1.2 is refused: every connection uses TLS 1.3."
	}
	rep.Checks = append(rep.Checks, c)

	// 6. Symmetric cipher (not scored).
	if basis.ok() {
		name := tls.CipherSuiteName(basis.State.CipherSuite)
		c = Check{ID: "symmetric-cipher", Category: categoryProtocol, Title: "Symmetric encryption", Status: Info}
		c.Summary = "This scan negotiated " + name + "."
		if strings.Contains(name, "AES_128") {
			c.Detail = "Grover's algorithm weakens symmetric ciphers far less than Shor's algorithm breaks RSA and elliptic curves. AES-128 is still considered adequate; 256-bit keys leave more margin. The server may well offer a 256-bit suite to clients that ask for it first."
		} else {
			c.Detail = "A 256-bit symmetric key keeps a comfortable margin against Grover's algorithm."
		}
		rep.Checks = append(rep.Checks, c)
	}

	// 7. Certificate chain: P-256 CA keys, which Chrome will stop trusting.
	if cert := rep.Certificate; cert != nil {
		c = Check{ID: "certificate-chain", Category: categoryIdentity, Title: "No P-256 CA key in the chain", MaxPoints: 20}
		switch {
		case len(cert.P256CAs) == 0:
			c.Status, c.Points = Pass, c.MaxPoints
			c.Summary = "No CA certificate on this chain has an ECDSA P-256 key."
			c.Detail = "Chrome has announced it will reject chains that contain one from 15 March 2027."
			if !cert.Trusted {
				c.Status = Warn
				c.Summary = "The CA certificates the server sent have no P-256 key, but the chain did not validate, so the root could not be checked."
			}
		case cert.CleanPath:
			c.Status, c.Points = Warn, c.MaxPoints/2
			c.Summary = "One trusted path avoids P-256 CA keys, but another goes through " + joinAnd(cert.P256CAs) + "."
			c.Detail = "Chrome has announced it will reject chains containing a P-256 CA key from 15 March 2027. Which path a browser builds can vary, so serve only the intermediates of the path without one."
			c.setFix(fixChain)
		default:
			c.Status = Fail
			c.Summary = "This chain includes a CA certificate with an ECDSA P-256 key: " + joinAnd(cert.P256CAs) + "."
			c.Detail = "Chrome has announced that from 15 March 2027 it will reject certificates whose chain contains a P-256 CA key, and the NSA's advisory of 2 December 2026 says to check for them."
			c.setFix(fixChain)
		}
		rep.Checks = append(rep.Checks, c)

		c = Check{ID: "certificate", Category: categoryIdentity, Title: "Server certificate key", Status: Info}
		c.Summary = "The server's key is " + cert.PublicKey + " and the certificate's signature is " + cert.SignatureAlgorithm + "."
		switch {
		case strings.HasPrefix(cert.PublicKey, "Unknown"):
			c.Summary = "The certificate uses a key type this scanner does not recognise."
		case cert.PublicKey == "ECDSA P-256":
			c.Status = Warn
			c.Detail = "Not urgent, and not scored. P-256 is the curve named in public reporting on the weaknesses disclosed in December 2026. Chrome and Let's Encrypt now recommend P-384 or RSA 3072 for server keys, and Let's Encrypt says existing certificates need not be replaced early."
			c.setFix(fixServerKey)
		default:
			c.Detail = "Classical, like every publicly trusted certificate today. Post-quantum (ML-DSA) certificates are not generally available yet: Let's Encrypt is aiming for early February 2027."
		}
		if !cert.Trusted {
			c.Detail = strings.TrimSpace(c.Detail + " Separately, this certificate did not validate for " + host + " against the public root store.")
		}
		rep.Checks = append(rep.Checks, c)
	}

	// 8. DNSSEC (not scored).
	if lookDNSSEC {
		c = Check{ID: "dnssec", Category: categoryIdentity, Title: "DNSSEC", Status: Future}
		switch {
		case dnssec.Err != "":
			c.Status = Info
			c.Summary = "DNSSEC status could not be looked up."
			c.Detail = dnssec.Err
		case dnssec.Signed:
			c.Summary = "DNS answers for this name are signed" + dnssec.algorithmSuffix() + ", a classical algorithm."
			c.Detail = "Nothing to change yet. No post-quantum signature algorithm has been standardised for DNSSEC."
			if dnssec.Algorithm == 13 {
				c.Detail += " ECDSA P-256 is the most common DNSSEC algorithm and the curve named in public reporting in December 2026, so watch for guidance from your DNS provider."
			}
		default:
			c.Status = Info
			c.Summary = "DNS answers for this name are not signed with DNSSEC."
			c.Detail = "DNSSEC has no post-quantum algorithms yet, so this does not affect the score."
		}
		rep.Checks = append(rep.Checks, c)
	}

	for _, ch := range rep.Checks {
		rep.Score += ch.Points
	}
	chainBlocked := rep.Certificate != nil && len(rep.Certificate.P256CAs) > 0 && !rep.Certificate.CleanPath
	switch {
	case negotiatedHybrid && chainBlocked:
		rep.Level = LevelPartial
		rep.Headline = "Nearly"
		rep.Summary = host + " negotiates " + groupName(browser.State.CurveID) + " with current browsers, but its certificate chain includes a P-256 CA key, which Chrome has said it will stop trusting on 15 March 2027."
	case negotiatedHybrid:
		rep.Level = LevelReady
		rep.Headline = "Yes"
		rep.Summary = host + " negotiates " + groupName(browser.State.CurveID) + " with current browsers, so traffic recorded today stays private even if its elliptic-curve half is broken later."
		if legacy.ok() {
			rep.Summary += " It still accepts " + versionName(legacy.State.Version) + ", which is worth turning off."
		}
	case len(supported) > 0:
		rep.Level = LevelPartial
		rep.Headline = "Nearly"
		rep.Summary = host + " can do hybrid post-quantum key exchange, but a browser-style handshake did not end up using it."
	case !hasTLS13:
		rep.Level = LevelNotReady
		rep.Headline = "No"
		rep.Summary = host + " does not offer TLS 1.3, so it cannot do post-quantum key exchange at all."
	case intolerant:
		rep.Level = LevelNotReady
		rep.Headline = "No"
		rep.Summary = host + " fails handshakes that include a post-quantum key share. Classical handshakes work."
	case pqInconclusive:
		rep.Level = LevelNotReady
		rep.Headline = "Unclear"
		rep.Summary = "The post-quantum handshakes to " + host + " got no answer in time. Try again in a minute."
	default:
		rep.Level = LevelNotReady
		rep.Headline = "Not yet"
		rep.Summary = host + " uses classical key exchange only. The NSA's advisory of 2 December 2026 recommends hybrid key exchange on internet-facing servers."
	}
	return finish()
}

func classicalSuffix(basis probeResult) string {
	if !basis.ok() {
		return ""
	}
	return " (" + groupName(basis.State.CurveID) + " in this scan)"
}

func joinAnd(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

type dnssecResult struct {
	Signed    bool
	Algorithm int
	Err       string
}

var dnssecAlgorithms = map[int]string{
	5: "RSA/SHA-1", 7: "RSA/SHA-1", 8: "RSA/SHA-256", 10: "RSA/SHA-512",
	13: "ECDSA P-256", 14: "ECDSA P-384", 15: "Ed25519", 16: "Ed448",
}

func (d dnssecResult) algorithmSuffix() string {
	if name, ok := dnssecAlgorithms[d.Algorithm]; ok {
		return " with " + name
	}
	return ""
}

// dohEndpoint is the DNS-over-HTTPS resolver asked about DNSSEC.
var dohEndpoint = "https://cloudflare-dns.com/dns-query"

// lookupDNSSEC asks a validating public resolver over DNS-over-HTTPS whether
// the answer for host is DNSSEC-authenticated, and which algorithm signed it.
func lookupDNSSEC(ctx context.Context, host, userAgent string) dnssecResult {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	endpoint := dohEndpoint + "?type=A&do=1&name=" + url.QueryEscape(host)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return dnssecResult{Err: err.Error()}
	}
	req.Header.Set("Accept", "application/dns-json")
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return dnssecResult{Err: "The public DNS-over-HTTPS resolver could not be reached."}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return dnssecResult{Err: "The public DNS-over-HTTPS resolver could not be reached."}
	}
	var body struct {
		Status int  `json:"Status"`
		AD     bool `json:"AD"`
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return dnssecResult{Err: "The public DNS-over-HTTPS resolver gave an answer that could not be read."}
	}
	// A name that does not exist is "authenticated" too when its parent
	// zone is signed, so only a real answer counts.
	switch body.Status {
	case 0:
	case 2:
		return dnssecResult{Err: "The public resolver could not validate this name (SERVFAIL), which can mean its DNSSEC is broken."}
	case 3:
		return dnssecResult{Err: "This name does not exist in public DNS."}
	default:
		return dnssecResult{Err: fmt.Sprintf("The public resolver answered with DNS error %d.", body.Status)}
	}
	if len(body.Answer) == 0 {
		return dnssecResult{Err: "The public resolver returned no address for this name."}
	}
	out := dnssecResult{Signed: body.AD}
	for _, rr := range body.Answer {
		// RRSIG rdata: "<type covered> <algorithm> <labels> ...".
		if fields := strings.Fields(rr.Data); rr.Type == 46 && len(fields) > 1 {
			fmt.Sscanf(fields[1], "%d", &out.Algorithm)
			break
		}
	}
	return out
}
