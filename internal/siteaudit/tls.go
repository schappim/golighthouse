package siteaudit

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"time"
)

// tlsFacts is what connecting to a host over TLS shows.
type tlsFacts struct {
	err          error
	notAfter     time.Time
	nameProblem  string
	oldProtocols []string
	weakCipher   string
}

func handshake(ctx context.Context, addr string, cfg *tls.Config, timeout time.Duration) (*tls.ConnectionState, error) {
	d := &tls.Dialer{NetDialer: &net.Dialer{Timeout: timeout}, Config: cfg}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	state := conn.(*tls.Conn).ConnectionState()
	return &state, nil
}

// inspectTLS looks at the certificate a host presents and at whether it
// still accepts protocol versions and cipher suites that are no longer safe.
func inspectTLS(ctx context.Context, host, port string, timeout time.Duration) *tlsFacts {
	if port == "" {
		port = "443"
	}
	addr := net.JoinHostPort(host, port)
	facts := &tlsFacts{}
	// Verification is done by hand below so that an expired or misnamed
	// certificate can be described instead of just failing the handshake.
	state, err := handshake(ctx, addr, &tls.Config{ServerName: host, InsecureSkipVerify: true}, timeout)
	if err != nil {
		facts.err = err
		return facts
	}
	if len(state.PeerCertificates) > 0 {
		leaf := state.PeerCertificates[0]
		facts.notAfter = leaf.NotAfter
		if err := leaf.VerifyHostname(host); err != nil {
			facts.nameProblem = err.Error()
		}
	}
	for _, v := range []struct {
		id   uint16
		name string
	}{{tls.VersionTLS10, "TLS 1.0"}, {tls.VersionTLS11, "TLS 1.1"}} {
		if _, err := handshake(ctx, addr, &tls.Config{ServerName: host, InsecureSkipVerify: true, MinVersion: v.id, MaxVersion: v.id}, timeout); err == nil {
			facts.oldProtocols = append(facts.oldProtocols, v.name)
		}
	}
	var weak []uint16
	for _, s := range tls.InsecureCipherSuites() {
		weak = append(weak, s.ID)
	}
	if st, err := handshake(ctx, addr, &tls.Config{ServerName: host, InsecureSkipVerify: true, MinVersion: tls.VersionTLS12,
		MaxVersion: tls.VersionTLS12, CipherSuites: weak}, timeout); err == nil {
		facts.weakCipher = tls.CipherSuiteName(st.CipherSuite)
	}
	return facts
}

func daysUntil(t time.Time) int { return int(time.Until(t).Hours() / 24) }

func expiryText(t time.Time) string {
	days := daysUntil(t)
	if time.Now().After(t) {
		return fmt.Sprintf("certificate expired on %s", t.Format("2006-01-02"))
	}
	return fmt.Sprintf("certificate expires on %s (in %d days)", t.Format("2006-01-02"), days)
}
