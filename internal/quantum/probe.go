package quantum

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

const (
	dialTimeout  = 4 * time.Second
	probeTimeout = 6 * time.Second
	// Some servers never answer a ClientHello that offers only a group they
	// don't know, rather than refusing it. The less common hybrid groups get
	// a short wait so one silent probe does not hold up the whole scan.
	rareGroupTimeout = 2500 * time.Millisecond
)

// Outcomes of a single handshake attempt.
const (
	outcomeOK       = "ok"       // handshake completed
	outcomeRejected = "rejected" // the server answered and refused these parameters
	outcomeTimeout  = "timeout"  // no answer in time, so nothing can be concluded
	outcomeNoConn   = "noconn"   // TCP connection could not be opened
	// The run was interrupted (Ctrl-C) before the probe finished, so it
	// says nothing about the server.
	outcomeCancelled = "cancelled"
)

type probeResult struct {
	Outcome string
	Err     string
	State   tls.ConnectionState
}

func (p probeResult) ok() bool { return p.Outcome == outcomeOK }

type probeSpec struct {
	min, max uint16
	groups   []tls.CurveID
	// legacyCiphers also offers cipher suites Go leaves out by default, so
	// that very old server configurations can still be detected.
	legacyCiphers bool
	// timeout overrides probeTimeout when set.
	timeout time.Duration
}

var (
	hybridGroups    = []tls.CurveID{tls.X25519MLKEM768, tls.SecP256r1MLKEM768, tls.SecP384r1MLKEM1024}
	classicalGroups = []tls.CurveID{tls.X25519, tls.CurveP256, tls.CurveP384}
	// browserGroups mirrors what current browsers offer: the X25519MLKEM768
	// hybrid first, then classical curves.
	browserGroups = []tls.CurveID{tls.X25519MLKEM768, tls.X25519, tls.CurveP256, tls.CurveP384}
)

func isHybrid(g tls.CurveID) bool {
	for _, h := range hybridGroups {
		if g == h {
			return true
		}
	}
	return false
}

func allCipherSuiteIDs() []uint16 {
	var ids []uint16
	for _, s := range tls.CipherSuites() {
		ids = append(ids, s.ID)
	}
	for _, s := range tls.InsecureCipherSuites() {
		ids = append(ids, s.ID)
	}
	return ids
}

// probe makes one TLS handshake to addr with the given constraints and closes
// the connection straight away. No HTTP request is sent on it. Certificate
// trust is deliberately not enforced: the scan reports on cryptography in use,
// including on hosts with a misconfigured certificate.
func probe(parent context.Context, addr netip.AddrPort, host string, spec probeSpec) probeResult {
	r := runProbe(parent, addr, host, spec)
	if r.Outcome != outcomeOK && parent.Err() != nil {
		return probeResult{Outcome: outcomeCancelled, Err: "interrupted"}
	}
	return r
}

func runProbe(ctx context.Context, addr netip.AddrPort, host string, spec probeSpec) probeResult {
	timeout := probeTimeout
	if spec.timeout > 0 {
		timeout = spec.timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr.String())
	if err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return probeResult{Outcome: outcomeNoConn, Err: "connection timed out"}
		}
		return probeResult{Outcome: outcomeNoConn, Err: shortError(err)}
	}
	defer conn.Close()

	cfg := &tls.Config{
		ServerName:         host,
		InsecureSkipVerify: true,
		MinVersion:         spec.min,
		MaxVersion:         spec.max,
		CurvePreferences:   spec.groups,
		NextProtos:         []string{"h2", "http/1.1"},
	}
	if spec.legacyCiphers {
		cfg.CipherSuites = allCipherSuiteIDs()
	}
	client := tls.Client(conn, cfg)
	if err := client.HandshakeContext(ctx); err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return probeResult{Outcome: outcomeTimeout, Err: "timed out"}
		}
		return probeResult{Outcome: outcomeRejected, Err: shortError(err)}
	}
	return probeResult{Outcome: outcomeOK, State: client.ConnectionState()}
}

func shortError(err error) string {
	msg := err.Error()
	if i := strings.LastIndex(msg, ": "); i >= 0 && strings.Contains(msg, "dial tcp") {
		msg = msg[i+2:]
	}
	msg = strings.TrimPrefix(msg, "remote error: ")
	return msg
}

func groupName(g tls.CurveID) string {
	switch g {
	case tls.X25519MLKEM768:
		return "X25519MLKEM768"
	case tls.SecP256r1MLKEM768:
		return "SecP256r1MLKEM768"
	case tls.SecP384r1MLKEM1024:
		return "SecP384r1MLKEM1024"
	case tls.X25519:
		return "X25519"
	case tls.CurveP256:
		return "P-256"
	case tls.CurveP384:
		return "P-384"
	case tls.CurveP521:
		return "P-521"
	case 0:
		return "none (RSA key transport)"
	}
	return g.String()
}

func versionName(v uint16) string {
	switch v {
	case tls.VersionTLS13:
		return "TLS 1.3"
	case tls.VersionTLS12:
		return "TLS 1.2"
	case tls.VersionTLS11:
		return "TLS 1.1"
	case tls.VersionTLS10:
		return "TLS 1.0"
	}
	return "unknown"
}

// ChainCert is one certificate on the path that authenticates the server.
type ChainCert struct {
	Role      string `json:"role"` // "server", "intermediate" or "root"
	Subject   string `json:"subject"`
	PublicKey string `json:"publicKey"`
	P256      bool   `json:"p256"`
}

// CertificateInfo describes the leaf certificate the server presented and
// the chain behind it.
type CertificateInfo struct {
	Subject            string      `json:"subject"`
	Issuer             string      `json:"issuer"`
	PublicKey          string      `json:"publicKey"`
	SignatureAlgorithm string      `json:"signatureAlgorithm"`
	NotAfter           string      `json:"notAfter"`
	NotBefore          string      `json:"notBefore"`
	Trusted            bool        `json:"trusted"`
	Chain              []ChainCert `json:"chain"`
	// P256CAs names the CA certificates with an ECDSA P-256 key on the
	// chain shown in Chain. CleanPath reports whether some other trusted
	// path avoids every such key.
	P256CAs   []string `json:"p256CAs"`
	CleanPath bool     `json:"cleanPath"`
}

func isP256(cert *x509.Certificate) bool {
	key, ok := cert.PublicKey.(*ecdsa.PublicKey)
	return ok && key.Curve == elliptic.P256()
}

func certName(cert *x509.Certificate) string {
	return firstNonEmpty(cert.Subject.CommonName, strings.Join(cert.Subject.Organization, ", "), "unnamed certificate")
}

func p256CAs(chain []*x509.Certificate) []string {
	names := []string{}
	for _, c := range chain[1:] {
		if isP256(c) {
			names = append(names, certName(c))
		}
	}
	return names
}

func publicKeyName(cert *x509.Certificate) string {
	switch key := cert.PublicKey.(type) {
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d-bit", key.N.BitLen())
	case *ecdsa.PublicKey:
		return "ECDSA " + key.Curve.Params().Name
	case ed25519.PublicKey:
		return "Ed25519"
	}
	if cert.PublicKeyAlgorithm == x509.UnknownPublicKeyAlgorithm {
		return "Unknown"
	}
	return cert.PublicKeyAlgorithm.String()
}

// roots is the pool chains are verified against; nil means the system's.
// Tests replace it.
var roots *x509.CertPool

func describeCertificate(host string, presented []*x509.Certificate) *CertificateInfo {
	if len(presented) == 0 {
		return nil
	}
	leaf := presented[0]
	info := &CertificateInfo{
		Subject:            leaf.Subject.CommonName,
		Issuer:             firstNonEmpty(leaf.Issuer.CommonName, strings.Join(leaf.Issuer.Organization, ", ")),
		PublicKey:          publicKeyName(leaf),
		SignatureAlgorithm: leaf.SignatureAlgorithm.String(),
		NotAfter:           leaf.NotAfter.UTC().Format("2006-01-02"),
		NotBefore:          leaf.NotBefore.UTC().Format("2006-01-02"),
	}
	intermediates := x509.NewCertPool()
	for _, c := range presented[1:] {
		intermediates.AddCert(c)
	}
	// Prefer a path verified up to a trusted root, since that includes the
	// root certificate the server does not send. CleanPath records whether
	// any of the valid paths avoids every P-256 CA key.
	path := presented
	paths, err := leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: intermediates, Roots: roots})
	if err == nil && len(paths) > 0 {
		info.Trusted = true
		path = paths[0]
		for _, candidate := range paths {
			if len(p256CAs(candidate)) == 0 {
				info.CleanPath = true
			}
		}
	}
	info.P256CAs = p256CAs(path)
	if !info.Trusted {
		info.CleanPath = len(info.P256CAs) == 0
	}
	for i, c := range path {
		role := "intermediate"
		switch {
		case i == 0:
			role = "server"
		case info.Trusted && i == len(path)-1:
			role = "root"
		}
		info.Chain = append(info.Chain, ChainCert{Role: role, Subject: certName(c), PublicKey: publicKeyName(c), P256: isP256(c)})
	}
	return info
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
