package agentready

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"golighthouse/internal/httpx"
)

// DNS record type numbers.
const (
	typeTXT   = 16
	typeSRV   = 33
	typeSVCB  = 64
	typeHTTPS = 65
)

var dnsTypes = map[string]int{"TXT": typeTXT, "SRV": typeSRV, "SVCB": typeSVCB, "HTTPS": typeHTTPS}

type dohAnswer struct {
	Name string `json:"name"`
	Type int    `json:"type"`
	TTL  int    `json:"TTL"`
	Data string `json:"data"`
}

type dohReply struct {
	Status int         `json:"Status"`
	AD     bool        `json:"AD"`
	Answer []dohAnswer `json:"Answer"`
}

var defaultResolvers = []string{"https://cloudflare-dns.com/dns-query", "https://dns.google/resolve"}

// doh asks a DNS-over-HTTPS JSON resolver for records of one type and
// returns only the answers of that type (signatures come back with them).
func (s *scan) doh(name, rrtype string) (*dohReply, *httpx.Response) {
	resolvers := defaultResolvers
	if s.opts.DoHResolver != "" {
		resolvers = []string{s.opts.DoHResolver}
	}
	var last *httpx.Response
	for _, base := range resolvers {
		u := base + "?name=" + url.QueryEscape(name) + "&type=" + rrtype + "&do=1"
		resp := s.c.Get(s.ctx, u, map[string]string{"Accept": "application/dns-json"})
		last = resp
		if !resp.OK() {
			continue
		}
		var reply dohReply
		if err := json.Unmarshal(resp.Body, &reply); err != nil {
			continue
		}
		want := dnsTypes[rrtype]
		var kept []dohAnswer
		for _, a := range reply.Answer {
			if a.Type == want {
				kept = append(kept, a)
			}
		}
		reply.Answer = kept
		return &reply, resp
	}
	return nil, last
}

func rcodeName(code int) string {
	switch code {
	case 0:
		return "NOERROR"
	case 2:
		return "SERVFAIL"
	case 3:
		return "NXDOMAIN"
	case 5:
		return "REFUSED"
	}
	return "RCODE " + strconv.Itoa(code)
}

// SvcRecord is a parsed SVCB or HTTPS record (RFC 9460).
type SvcRecord struct {
	OwnerName        string   `json:"ownerName"`
	RRType           string   `json:"rrType"`
	Priority         int      `json:"priority"`
	Mode             string   `json:"mode"` // "service" or "alias"
	Target           string   `json:"target"`
	ALPN             []string `json:"alpn"`
	Port             int      `json:"port,omitempty"`
	Mandatory        []string `json:"mandatory,omitempty"`
	CustomParamKeys  []string `json:"customParamKeys,omitempty"`
	DNSSECValidated  bool     `json:"dnssecValidated"`
	ValidServiceMode bool     `json:"validServiceMode"`
	ValidationIssues []string `json:"validationIssues,omitempty"`
}

// ParseSVCB reads the data of an SVCB/HTTPS answer, in presentation format
// ("1 host. alpn=h2 port=443") or RFC 3597 generic format ("\# 20 0001...").
func ParseSVCB(data string) (SvcRecord, error) {
	data = strings.TrimSpace(data)
	if strings.HasPrefix(data, `\#`) {
		return parseSVCBWire(data)
	}
	fields := splitSvcFields(data)
	if len(fields) < 2 {
		return SvcRecord{}, fmt.Errorf("too few fields")
	}
	prio, err := strconv.Atoi(fields[0])
	if err != nil {
		return SvcRecord{}, fmt.Errorf("bad priority %q", fields[0])
	}
	rec := SvcRecord{Priority: prio, Target: strings.TrimSuffix(fields[1], ".")}
	for _, f := range fields[2:] {
		k, v, _ := strings.Cut(f, "=")
		v = strings.Trim(v, `"`)
		switch k = strings.ToLower(k); k {
		case "alpn":
			rec.ALPN = splitNonEmpty(v, ",")
		case "port":
			rec.Port, _ = strconv.Atoi(v)
		case "mandatory":
			rec.Mandatory = splitNonEmpty(v, ",")
		case "ipv4hint", "ipv6hint", "no-default-alpn", "ech", "dohpath":
		default:
			rec.CustomParamKeys = append(rec.CustomParamKeys, k)
		}
	}
	return rec, nil
}

func splitNonEmpty(s, sep string) []string {
	var out []string
	for _, p := range strings.Split(s, sep) {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// splitSvcFields splits on spaces, keeping quoted values together.
func splitSvcFields(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for _, c := range s {
		switch {
		case c == '"':
			inQuote = !inQuote
			cur.WriteRune(c)
		case (c == ' ' || c == '\t') && !inQuote:
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

func parseSVCBWire(data string) (SvcRecord, error) {
	fields := strings.Fields(data)
	if len(fields) < 3 {
		return SvcRecord{}, fmt.Errorf("bad generic record")
	}
	b, err := hex.DecodeString(strings.Join(fields[2:], ""))
	if err != nil || len(b) < 3 {
		return SvcRecord{}, fmt.Errorf("bad generic record data")
	}
	rec := SvcRecord{Priority: int(binary.BigEndian.Uint16(b))}
	i := 2
	var labels []string
	for i < len(b) {
		n := int(b[i])
		i++
		if n == 0 {
			break
		}
		if i+n > len(b) {
			return rec, fmt.Errorf("truncated target name")
		}
		labels = append(labels, string(b[i:i+n]))
		i += n
	}
	rec.Target = strings.Join(labels, ".")
	for i+4 <= len(b) {
		key := int(binary.BigEndian.Uint16(b[i:]))
		n := int(binary.BigEndian.Uint16(b[i+2:]))
		i += 4
		if i+n > len(b) {
			break
		}
		val := b[i : i+n]
		i += n
		switch key {
		case 0:
			for j := 0; j+2 <= len(val); j += 2 {
				rec.Mandatory = append(rec.Mandatory, svcKeyName(int(binary.BigEndian.Uint16(val[j:]))))
			}
		case 1:
			for j := 0; j < len(val); {
				l := int(val[j])
				j++
				if j+l > len(val) {
					break
				}
				rec.ALPN = append(rec.ALPN, string(val[j:j+l]))
				j += l
			}
		case 3:
			if len(val) == 2 {
				rec.Port = int(binary.BigEndian.Uint16(val))
			}
		case 2, 4, 5, 6, 7:
		default:
			rec.CustomParamKeys = append(rec.CustomParamKeys, svcKeyName(key))
		}
	}
	return rec, nil
}

func svcKeyName(k int) string {
	names := []string{"mandatory", "alpn", "no-default-alpn", "port", "ipv4hint", "ech", "ipv6hint", "dohpath"}
	if k < len(names) {
		return names[k]
	}
	return "key" + strconv.Itoa(k)
}

// dnsDomains are the names to look under: the host, and the bare domain
// when the host is its www. alias.
func (s *scan) dnsDomains() []string {
	d := []string{s.host}
	if bare := strings.TrimPrefix(s.host, "www."); bare != s.host && strings.Contains(bare, ".") {
		d = append(d, bare)
	}
	return d
}

func checkDNSAID(s *scan, r *Result) {
	var records []SvcRecord
	var attempted []string
	answered, failed := 0, 0
	allValidated := true
	txtEntries := []string{}
	domains := s.dnsDomains()
	for _, domain := range domains {
		for _, label := range []string{"_index", "_a2a", "_mcp"} {
			owner := label + "._agents." + domain
			for _, rrtype := range []string{"SVCB", "HTTPS"} {
				attempted = append(attempted, rrtype+" "+owner)
				reply, resp := s.doh(owner, rrtype)
				evLabel := "DoH " + rrtype + " " + owner
				if reply == nil {
					failed++
					r.fetched(evLabel, resp, negative, "Resolver query failed: %s", resp.Describe())
					continue
				}
				answered++
				if len(reply.Answer) == 0 {
					r.fetched(evLabel, resp, neutral, "No %s answers (%s)", rrtype, rcodeName(reply.Status))
					continue
				}
				r.fetched(evLabel, resp, positive, "Found %s", plural(len(reply.Answer), rrtype+" answer", rrtype+" answers"))
				for _, a := range reply.Answer {
					rec, err := ParseSVCB(a.Data)
					rec.OwnerName, rec.RRType, rec.DNSSECValidated = owner, rrtype, reply.AD
					if err != nil {
						rec.ValidationIssues = append(rec.ValidationIssues, "could not parse record data: "+err.Error())
					}
					if rec.Priority == 0 {
						rec.Mode = "alias"
					} else {
						rec.Mode = "service"
						if len(rec.ALPN) == 0 {
							rec.ValidationIssues = append(rec.ValidationIssues, "ServiceMode record has no alpn parameter")
						}
						rec.ValidServiceMode = err == nil && len(rec.ALPN) > 0
					}
					if !reply.AD {
						allValidated = false
					}
					records = append(records, rec)
				}
			}
		}
		owner := "_index._agents." + domain
		attempted = append(attempted, "TXT "+owner)
		if reply, resp := s.doh(owner, "TXT"); reply != nil {
			if len(reply.Answer) == 0 {
				r.fetched("DoH TXT "+owner, resp, neutral, "No TXT answers (%s)", rcodeName(reply.Status))
			} else {
				r.fetched("DoH TXT "+owner, resp, positive, "Found %s", plural(len(reply.Answer), "TXT answer", "TXT answers"))
				for _, a := range reply.Answer {
					txtEntries = append(txtEntries, strings.Trim(a.Data, `"`))
				}
			}
		}
	}
	service, alias := 0, 0
	for _, rec := range records {
		if rec.ValidServiceMode {
			service++
		} else if rec.Mode == "alias" {
			alias++
		}
	}
	r.detail("domainsChecked", domains)
	r.detail("queriesAttempted", attempted)
	r.detail("serviceRecordCount", service)
	r.detail("aliasRecordCount", alias)
	r.detail("txtIndexEntries", txtEntries)
	r.detail("records", records)

	if answered == 0 && failed > 0 {
		r.unable("resolverUnavailable", "DNS for AI Discovery (DNS-AID) could not be checked: the DNS-over-HTTPS resolver did not answer")
		return
	}
	if len(records) == 0 {
		r.fail("notFound", "DNS for AI Discovery (DNS-AID) well-known entrypoint records not found")
		return
	}
	if service == 0 {
		r.step("parse", "Parse DNS for AI Discovery (DNS-AID) SVCB/HTTPS records", negative, "Found %s, but none is a valid ServiceMode record with an alpn parameter", plural(len(records), "record", "records"))
		r.fail("invalid", "DNS for AI Discovery (DNS-AID) records found, but none is a valid ServiceMode record")
		return
	}
	r.step("parse", "Parse DNS for AI Discovery (DNS-AID) SVCB/HTTPS records", positive, "Found %s", plural(service, "ServiceMode record", "ServiceMode records"))
	r.detail("dnssecValidated", allValidated)
	if !allValidated {
		r.step("validate", "Validate DNSSEC requirement", negative, "DNS-AID draft-01 requires public discovery records to be DNSSEC-signed and validated, but the resolver did not return AD=true")
		r.fail("dnssecNotValidated", "DNS for AI Discovery (DNS-AID) records found, but DNSSEC was not validated")
		return
	}
	r.step("validate", "Validate DNSSEC requirement", positive, "Resolver returned authenticated data (AD=true) for every record")
	r.pass("found", "DNS for AI Discovery (DNS-AID) records found and DNSSEC-validated (%s)", plural(service, "ServiceMode record", "ServiceMode records"))
}
