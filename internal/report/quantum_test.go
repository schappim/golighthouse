package report

import (
	"bytes"
	"strings"
	"testing"

	"golighthouse/internal/lighthouse"
	"golighthouse/internal/quantum"
)

func quantumSites() map[string]*Site {
	partners := &quantum.PartnerSurvey{Total: 1, Findings: 1, Hosts: []quantum.Partner{{
		QuickResult: quantum.QuickResult{Host: "cdn.example.net", Reachable: true, Group: "X25519MLKEM768", PostQuantum: true, P256Chain: true, P256CA: "WE1"},
		Kinds:       []string{"script"}}}}
	return map[string]*Site{
		"unreachable with partners": {URL: "https://example.com/", Quantum: &quantum.Report{Domain: "example.com", Port: 443, Level: quantum.LevelUnreachable,
			Error: "connection refused", Summary: "Could not open an HTTPS connection to example.com on port 443: connection refused.", Checks: []quantum.Check{}, Partners: partners,
			Subdomains: &quantum.Estate{Domain: "example.com", Error: "the certificate transparency logs could not be searched right now"}}},
		"reachable, no connection or certificate": {URL: "https://example.com:8443/", Quantum: &quantum.Report{Domain: "example.com", Port: 8443, Reachable: true, Level: quantum.LevelPartial,
			Headline: "Nearly", Score: 50, Checks: []quantum.Check{
				{ID: "tls13", Title: "TLS 1.3", Status: quantum.Pass, MaxPoints: 15, Points: 15},
				{ID: "pq-negotiated", Title: "Browsers get it", Status: quantum.Fail, MaxPoints: 20, Fix: "do it"},
				{ID: "dnssec", Title: "DNSSEC", Status: quantum.Future}},
			Partners: &quantum.PartnerSurvey{Hosts: []quantum.Partner{}}}},
	}
}

func TestQuantumRendering(t *testing.T) {
	for name, site := range quantumSites() {
		page, err := HTML(site)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		md, fixes := Markdown(site), Fixes(site)
		var text bytes.Buffer
		QuantumText(&text, site.Quantum, Painter{}, true)
		all := string(page) + md + fixes + text.String()
		if !strings.Contains(string(page), `id="quantum"`) {
			t.Errorf("%s: no quantum section", name)
		}
		if strings.Contains(string(page), "without post-quantum protection") {
			t.Errorf("%s: a P-256 chain is not missing post-quantum protection", name)
		}
		if name == "unreachable with partners" {
			for _, want := range []string{"cdn.example.net", "could not be scanned for quantum readiness"} {
				if !strings.Contains(all, want) {
					t.Errorf("%s: output lacks %q", name, want)
				}
			}
			if strings.Contains(string(page), "Nothing is failing") {
				t.Errorf("%s: the verdict contradicts the headline", name)
			}
			if !strings.Contains(fixes, "## Third-party hosts to raise") || !strings.Contains(text.String(), "cdn.example.net") {
				t.Errorf("%s: partner findings missing from the fix list or text:\n%s\n%s", name, fixes, text.String())
			}
		}
	}
}

func TestAdjustmentNote(t *testing.T) {
	site := &Site{URL: "https://example.com/", Lighthouse: &LighthouseSection{
		Summary: &lighthouse.Summary{Audited: 1, Preset: "mobile", Categories: []lighthouse.CategoryStats{{Category: "seo", Average: 100, Median: 100, Min: 100, Max: 100}}},
		Pages: []lighthouse.Page{{URL: "https://example.com/", Scores: map[string]int{"seo": 100},
			Adjustments: []lighthouse.Adjustment{{Category: "seo", Audit: "robots-txt", Lighthouse: 92, Score: 100, Reason: "Lighthouse's only complaint about robots.txt is the agent directive Agentmap"}}}}}}
	page, err := HTML(site)
	if err != nil {
		t.Fatal(err)
	}
	want := "SEO counts robots.txt as valid on 1 page: Lighthouse&#39;s only complaint about robots.txt is the agent directive Agentmap. Lighthouse and PageSpeed Insights show SEO 92 where this report shows 100."
	if !strings.Contains(string(page), want) {
		t.Errorf("HTML lacks the note")
	}
	if !strings.Contains(Markdown(site), "PageSpeed Insights show SEO 92") {
		t.Error("Markdown lacks the note")
	}
}
