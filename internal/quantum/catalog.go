package quantum

import (
	"fmt"
	"strconv"
	"strings"
)

// CheckInfo describes one check for listings.
type CheckInfo struct {
	ID        string `json:"id"`
	Category  string `json:"category"`
	Title     string `json:"title"`
	MaxPoints int    `json:"maxPoints"`
	Summary   string `json:"summary"`
}

// Catalog lists every check a scan can report, in report order.
var Catalog = []CheckInfo{
	{"tls13", categoryKeyExchange, "TLS 1.3", 15, "TLS 1.3 is enabled; post-quantum key exchange only exists in TLS 1.3"},
	{"pq-key-exchange", categoryKeyExchange, "Hybrid post-quantum key exchange", 35, "the server accepts X25519MLKEM768, SecP256r1MLKEM768 or SecP384r1MLKEM1024 (ML-KEM, FIPS 203)"},
	{"pq-negotiated", categoryKeyExchange, "Browsers get post-quantum key exchange", 20, "a browser-style handshake offering hybrid and classical groups ends up with the hybrid one"},
	{"legacy-tls", categoryProtocol, "TLS 1.0 and 1.1 are off", 10, "deprecated protocol versions are refused (RFC 8996)"},
	{"tls12-fallback", categoryProtocol, "TLS 1.2 fallback", 0, "whether TLS 1.2 is still accepted, and with which curve"},
	{"symmetric-cipher", categoryProtocol, "Symmetric encryption", 0, "the cipher suite negotiated, and its margin against Grover's algorithm"},
	{"certificate-chain", categoryIdentity, "No P-256 CA key in the chain", 20, "no CA certificate on the chain has an ECDSA P-256 key, which Chrome will reject from " + ChromeP256Deadline},
	{"certificate", categoryIdentity, "Server certificate key", 0, "the server's key type and signature algorithm (P-256 server keys get a warning)"},
	{"dnssec", categoryIdentity, "DNSSEC", 0, "whether DNS answers are signed, and with which classical algorithm"},
}

// Categories are the check categories in report order.
var Categories = []string{categoryKeyExchange, categoryProtocol, categoryIdentity}

// LevelNames describes each readiness level.
var LevelNames = map[string]string{
	LevelReady:       "Ready: browsers get hybrid post-quantum key exchange",
	LevelPartial:     "Nearly: hybrid key exchange works, but browsers do not get it, or the chain has a P-256 CA key",
	LevelNotReady:    "Not ready: classical key exchange only",
	LevelUnreachable: "Could not be scanned",
}

// Address is the host, with the port when it is not 443, as given to
// golighthouse quantum to scan it again.
func (r *Report) Address() string {
	host := r.Domain
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if r.Port != 0 && r.Port != 443 {
		return host + ":" + strconv.Itoa(r.Port)
	}
	return host
}

// FixPrompt is the Markdown fix list for a coding agent: each failing or
// warning check with what it found and how to fix it on common servers,
// then the third-party hosts and subdomains worth raising.
func (r *Report) FixPrompt() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Post-quantum readiness fixes for %s\n\n", r.Address())
	failing := r.Failing()
	switch {
	case !r.Reachable:
		fmt.Fprintf(&b, "%s\n\n", r.Summary)
	case len(failing) == 0:
		fmt.Fprintf(&b, "Score: %d/100. %s: %s\n\nNo check is failing.\n\n", r.Score, r.Headline, r.Summary)
	default:
		fmt.Fprintf(&b, "Score: %d/100. %s: %s\n\n", r.Score, r.Headline, r.Summary)
	}
	verify := "golighthouse quantum https://" + r.Address()
	for _, c := range failing {
		fmt.Fprintf(&b, "## %s\n\n", c.Title)
		kind := "failing"
		switch {
		case c.Status == Warn:
			kind = "warning"
		case !c.Scored():
			kind = "failing (not scored)"
		}
		fmt.Fprintf(&b, "- Status: %s\n", kind)
		fmt.Fprintf(&b, "- Problem: %s\n", c.Summary)
		if c.Detail != "" {
			fmt.Fprintf(&b, "- Detail: %s\n", c.Detail)
		}
		if g := c.FixGuide; g != nil {
			fmt.Fprintf(&b, "- Fix: %s\n", indent(g.Intro))
			for _, o := range g.Options {
				fmt.Fprintf(&b, "  - %s: %s\n", o.Label, indent(o.Text))
			}
			if g.Outro != "" {
				fmt.Fprintf(&b, "  %s\n", indent(g.Outro))
			}
		}
		fmt.Fprintf(&b, "- Verify: `%s`\n\n", verify)
	}
	if p := r.Partners; p != nil && p.Findings > 0 {
		b.WriteString("## Third-party hosts to raise\n\n")
		b.WriteString("Visitors connect to these hosts too. They are run by someone else, so the fix is to ask them, or to load the resource from a host that does post-quantum key exchange with a chain free of P-256 CA keys.\n\n")
		for _, h := range p.Hosts {
			if h.Finding() {
				fmt.Fprintf(&b, "- `%s` (%s): %s\n", h.Host, strings.Join(h.Kinds, ", "), quickProblem(h.QuickResult))
			}
		}
		b.WriteString("\n")
	}
	if e := r.Subdomains; e != nil {
		var bad []string
		for _, h := range e.Hosts {
			if h.Finding() {
				bad = append(bad, fmt.Sprintf("- `%s`: %s", h.Host, quickProblem(h)))
			}
		}
		if len(bad) > 0 {
			fmt.Fprintf(&b, "## Subdomains of %s to fix\n\n%s\n\n", e.Domain, strings.Join(bad, "\n"))
		}
	}
	return b.String()
}

// quickProblem says what a quick handshake found wrong.
func quickProblem(q QuickResult) string {
	var parts []string
	if !q.PostQuantum {
		parts = append(parts, "classical key exchange only ("+q.Group+")")
	}
	if q.P256Chain {
		parts = append(parts, "P-256 CA key in the chain ("+q.P256CA+")")
	}
	return strings.Join(parts, "; ")
}

func indent(s string) string {
	return strings.ReplaceAll(s, "\n", "\n    ")
}
