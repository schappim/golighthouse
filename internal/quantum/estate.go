package quantum

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// MaxEstateHosts caps how many hostnames one subdomain survey checks by
// default.
const MaxEstateHosts = 60

var discoverHTTP = &http.Client{Timeout: 12 * time.Second}

// Discover lists hostnames under domain that appear in public certificate
// transparency logs: every name a publicly trusted certificate was issued
// for. It returns at most max names and the total number found. budget is
// the most time the search may take: the first source gets half, and the
// slower fallback gets the other half to itself.
func Discover(ctx context.Context, domain string, max int, budget time.Duration, userAgent string) (names []string, total int, err error) {
	first, cancel := context.WithTimeout(ctx, budget/2)
	found, err := discoverCertSpotter(first, domain, userAgent)
	cancel()
	if err != nil {
		second, cancel := context.WithTimeout(ctx, budget/2)
		found, err = discoverCrtSh(second, domain, userAgent)
		cancel()
		if err != nil {
			return nil, 0, errors.New("the certificate transparency logs could not be searched right now")
		}
	}
	seen := map[string]bool{}
	// concrete marks names that appear on a certificate as themselves. A
	// name known only as the base of a wildcard (*.dev.example.com) may not
	// be a host at all, so those are checked last.
	concrete := map[string]bool{}
	for _, raw := range found {
		raw = strings.ToLower(strings.TrimSpace(raw))
		name := strings.TrimPrefix(raw, "*.")
		if name != domain && !strings.HasSuffix(name, "."+domain) {
			continue
		}
		if !hostPattern.MatchString(name) {
			continue
		}
		if name == raw {
			concrete[name] = true
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
	}
	// The domain itself and www first, then shorter names before longer.
	rank := func(n string) int {
		switch n {
		case domain:
			return 0
		case "www." + domain:
			return 1
		}
		if !concrete[n] {
			return 100 + strings.Count(n, ".")
		}
		return 2 + strings.Count(n, ".")
	}
	sort.Slice(names, func(i, j int) bool {
		if rank(names[i]) != rank(names[j]) {
			return rank(names[i]) < rank(names[j])
		}
		return names[i] < names[j]
	})
	total = len(names)
	if len(names) > max {
		names = names[:max]
	}
	return names, total, nil
}

func getJSON(ctx context.Context, client *http.Client, target, userAgent string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return err
	}
	if userAgent == "" {
		userAgent = "golighthouse"
	}
	req.Header.Set("User-Agent", userAgent)
	res, err := client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errors.New("unexpected status " + res.Status)
	}
	return json.NewDecoder(res.Body).Decode(out)
}

func discoverCertSpotter(ctx context.Context, domain, userAgent string) ([]string, error) {
	var names []string
	after := ""
	for page := 0; page < 4; page++ {
		q := url.Values{"domain": {domain}, "include_subdomains": {"true"}, "expand": {"dns_names"}}
		if after != "" {
			q.Set("after", after)
		}
		var issuances []struct {
			ID       string   `json:"id"`
			DNSNames []string `json:"dns_names"`
		}
		pageCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		err := getJSON(pageCtx, discoverHTTP, "https://api.certspotter.com/v1/issuances?"+q.Encode(), userAgent, &issuances)
		cancel()
		if err != nil {
			if page == 0 {
				return nil, err
			}
			break // keep what earlier pages returned
		}
		if len(issuances) == 0 {
			break
		}
		for _, issuance := range issuances {
			names = append(names, issuance.DNSNames...)
		}
		after = issuances[len(issuances)-1].ID
	}
	return names, nil
}

func discoverCrtSh(ctx context.Context, domain, userAgent string) ([]string, error) {
	slow := &http.Client{Timeout: 20 * time.Second}
	var rows []struct {
		NameValue string `json:"name_value"`
	}
	target := "https://crt.sh/?output=json&exclude=expired&q=" + url.QueryEscape("%."+domain)
	if err := getJSON(ctx, slow, target, userAgent, &rows); err != nil {
		return nil, err
	}
	var names []string
	for _, row := range rows {
		names = append(names, strings.Split(row.NameValue, "\n")...)
	}
	return names, nil
}

// Estate is a survey of the hostnames found under one registrable domain.
type Estate struct {
	Domain string `json:"domain"`
	Error  string `json:"error,omitempty"`
	// Total is how many hostnames the certificate logs list; Hosts holds
	// the ones that were surveyed.
	Total       int           `json:"total"`
	Hosts       []QuickResult `json:"hosts"`
	Reachable   int           `json:"reachable"`
	PostQuantum int           `json:"postQuantum"`
	P256Chain   int           `json:"p256Chain"`
	ScannedAt   string        `json:"scannedAt"`
	// Incomplete: the survey ran out of time before every host was tried.
	Incomplete bool `json:"incomplete,omitempty"`
}

// Survey discovers the hostnames under the registrable domain of host and
// makes one handshake to each of the first max. discovery is the time
// allowed for the log search.
func Survey(ctx context.Context, host string, max int, discovery time.Duration, userAgent string) (Estate, error) {
	if max <= 0 {
		max = MaxEstateHosts
	}
	est := Estate{Domain: host, Hosts: []QuickResult{}, ScannedAt: time.Now().UTC().Format(time.RFC3339)}
	domain, err := RegistrableDomain(host)
	if err != nil {
		return est, err
	}
	est.Domain = domain
	names, total, err := Discover(ctx, domain, max, discovery, userAgent)
	if err != nil {
		return est, err
	}
	if len(names) == 0 {
		names, total = []string{domain}, 1
	}
	est.Total = total
	est.Hosts = SurveyHosts(ctx, names)
	// A survey cut short by its deadline has hosts that were never reached,
	// which is not the same as hosts that did not answer.
	est.Incomplete = ctx.Err() != nil
	for _, h := range est.Hosts {
		if !h.Reachable {
			continue
		}
		est.Reachable++
		if h.PostQuantum {
			est.PostQuantum++
		}
		if h.P256Chain {
			est.P256Chain++
		}
	}
	return est, nil
}
