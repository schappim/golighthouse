package quantum

import (
	"strconv"
	"strings"
)

// FixOption is one way of applying a fix, for one kind of server or tool.
type FixOption struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Text  string `json:"text"`
}

// FixGuide is a fix split into what applies to everyone and what depends on
// the software in use, so a reader can be shown only their own instructions.
type FixGuide struct {
	Intro   string      `json:"intro"`
	Options []FixOption `json:"options,omitempty"`
	Outro   string      `json:"outro,omitempty"`
}

// Text is the whole guide as one block, every option included.
func (g FixGuide) Text() string {
	var b strings.Builder
	b.WriteString(g.Intro)
	for _, o := range g.Options {
		b.WriteString("\n- " + o.Label + ": " + o.Text)
	}
	if g.Outro != "" {
		b.WriteString("\n" + g.Outro)
	}
	return b.String()
}

// then joins two guides into one that does the first and then the second,
// pairing up the options they have in common.
func (g FixGuide) then(next FixGuide) FixGuide {
	out := FixGuide{Intro: g.Intro + "\n\nThen: " + next.Intro, Outro: strings.TrimSpace(g.Outro + "\n" + next.Outro)}
	first := map[string]string{}
	for _, o := range g.Options {
		first[o.ID] = o.Text
	}
	for _, o := range next.Options {
		if before, ok := first[o.ID]; ok {
			o.Text = before + "\nThen: " + o.Text
		}
		out.Options = append(out.Options, o)
	}
	return out
}

func (c *Check) setFix(g FixGuide) {
	c.Fix = g.Text()
	c.FixGuide = &g
}

const (
	optNginx   = "nginx"
	optApache  = "apache"
	optHAProxy = "haproxy"
	optManaged = "managed"
)

var (
	fixTLS13 = FixGuide{
		Intro: "Turn on TLS 1.3 on whatever terminates HTTPS for this host. Post-quantum key exchange only exists in TLS 1.3.",
		Options: []FixOption{
			{optNginx, "nginx", "ssl_protocols TLSv1.2 TLSv1.3;"},
			{optApache, "Apache", "SSLProtocol -all +TLSv1.2 +TLSv1.3"},
			{optHAProxy, "HAProxy", "ssl-default-bind-options ssl-min-ver TLSv1.2 (TLS 1.3 is then on by default)"},
			{optManaged, "CDN / managed hosting", "Choose a TLS policy that includes TLS 1.3."},
		},
	}

	fixHybrid = FixGuide{
		Intro: "Enable the X25519MLKEM768 hybrid group on whatever terminates HTTPS for this host. It combines classical X25519 with ML-KEM-768 (FIPS 203), so it is no weaker than what you run today. This is the group the NSA's advisory of 2 December 2026 names for internet-facing servers.",
		Options: []FixOption{
			{optNginx, "nginx", "ssl_ecdh_curve X25519MLKEM768:SecP384r1MLKEM1024:secp384r1:X25519; (needs nginx built against OpenSSL 3.5 or later)"},
			{optApache, "Apache", "SSLOpenSSLConfCmd Groups X25519MLKEM768:SecP384r1MLKEM1024:secp384r1:X25519 (needs OpenSSL 3.5 or later)"},
			{optHAProxy, "HAProxy", "ssl-default-bind-curves X25519MLKEM768:SecP384r1MLKEM1024:P-384:X25519 (needs OpenSSL 3.5 or later)"},
			{"go", "Caddy or Go", "Caddy, and servers written in Go 1.24 or later, have it on by default, so upgrading is enough."},
			{optManaged, "CDN / managed hosting", "Check that the TLS policy includes post-quantum key exchange and switch to one that does."},
		},
		Outro: "The classical fallbacks above leave out P-256 (prime256v1), the curve named in public reporting on the weaknesses disclosed in December 2026. If the TLS library is older than OpenSSL 3.5, upgrade it first: earlier versions have no built-in ML-KEM.",
	}

	fixPreferred = FixGuide{
		Intro: "The server accepts a hybrid post-quantum group but picks a classical one when a client offers both, so browsers never get it. List the hybrid group first and let the server's order win.",
		Options: []FixOption{
			{optNginx, "nginx", "ssl_ecdh_curve X25519MLKEM768:SecP384r1MLKEM1024:secp384r1:X25519; (hybrids first)"},
			{optApache, "Apache", "SSLOpenSSLConfCmd Groups X25519MLKEM768:SecP384r1MLKEM1024:secp384r1:X25519"},
			{optHAProxy, "HAProxy", "ssl-default-bind-curves X25519MLKEM768:SecP384r1MLKEM1024:P-384:X25519"},
			{optManaged, "CDN / managed hosting", "The provider sets the order. Check whether its TLS policy offers a post-quantum option, and ask its support if the one you are on does not prefer it."},
		},
		Outro: "Browsers offer X25519MLKEM768, so that is the group to put first.",
	}

	// fixIntolerant names port 443; intolerantFix puts in the port probed.
	fixIntolerant = FixGuide{
		Intro: `Handshakes that include a post-quantum key share got no usable answer, while classical handshakes worked. A post-quantum ClientHello is larger than one network packet, and some firewalls, load balancers and older TLS stacks mishandle that.
- Update or reconfigure any middlebox in front of the server (firewall, DDoS appliance, layer 4 load balancer) so it reassembles a ClientHello split across TCP segments.
- Update the TLS library on the server.
- Test again with: openssl s_client -groups X25519MLKEM768 -connect HOST:443 (OpenSSL 3.5 or later).`,
	}

	fixChain = FixGuide{
		Intro: "Chrome has announced that from 15 March 2027 it will reject certificates whose chain contains a CA certificate with an ECDSA P-256 key. Replace this certificate with one whose chain has no P-256 CA key before then.",
		Options: []FixOption{
			{"ca", "Bought from a CA", "Ask your certificate authority which of its intermediates and roots use RSA or ECDSA P-384, and reissue from one of those."},
			{"acme", "ACME client", "The issuing chain usually follows the key type or profile you request. Check your CA's documentation, reissue, then scan again."},
			{optManaged, "CDN / managed hosting", "Look for your provider's notice about the Chrome deadline. You may need to reissue or choose a different certificate authority in its settings."},
		},
		Outro: "A certificate issued today can still be valid on 15 March 2027, so renewing on the old chain does not help.",
	}

	fixServerKey = FixGuide{
		Intro: "The server's own key is ECDSA P-256. Chrome's March 2027 deadline covers CA keys, not server keys, and Let's Encrypt says existing certificates need not be replaced early. Both now recommend moving off P-256, so choose a different key at your next renewal.",
		Options: []FixOption{
			{"certbot", "certbot", "--key-type ecdsa --elliptic-curve secp384r1 (or --key-type rsa --rsa-key-size 3072)"},
			{"acmesh", "acme.sh", "--keylength ec-384 (or --keylength 3072)"},
			{optManaged, "CDN / managed hosting", "Pick P-384 or RSA 3072 if your provider offers a choice."},
		},
	}

	fixLegacy = FixGuide{
		Intro: "Turn off TLS 1.0 and TLS 1.1. Both are deprecated (RFC 8996) and neither can carry post-quantum key exchange.",
		Options: []FixOption{
			{optNginx, "nginx", "ssl_protocols TLSv1.2 TLSv1.3;"},
			{optApache, "Apache", "SSLProtocol -all +TLSv1.2 +TLSv1.3"},
			{optHAProxy, "HAProxy", "ssl-default-bind-options ssl-min-ver TLSv1.2"},
			{optManaged, "CDN / managed hosting", "Choose a TLS policy with a minimum of TLS 1.2."},
		},
	}
)

// intolerantFix is fixIntolerant with the port that was probed.
func intolerantFix(port int) FixGuide {
	g := fixIntolerant
	g.Intro = strings.Replace(g.Intro, "HOST:443", "HOST:"+strconv.Itoa(port), 1)
	return g
}
