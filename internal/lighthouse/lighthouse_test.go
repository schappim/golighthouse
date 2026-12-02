package lighthouse

import (
	"strings"
	"testing"
)

const sampleReport = `{
 "requestedUrl":"https://example.com/","finalDisplayedUrl":"https://example.com/","lighthouseVersion":"13.0.0",
 "categories":{
  "performance":{"score":0.72,"auditRefs":[{"id":"largest-contentful-paint","weight":25},{"id":"diag","weight":0},{"id":"fine","weight":0}]},
  "seo":{"score":1,"auditRefs":[{"id":"robots-txt","weight":1},{"id":"manual-one","weight":0}]}
 },
 "audits":{
  "largest-contentful-paint":{"title":"Largest Contentful Paint","score":0.3,"scoreDisplayMode":"numeric","displayValue":"6.7 s","numericValue":6700.4},
  "cumulative-layout-shift":{"title":"CLS","score":1,"scoreDisplayMode":"numeric","displayValue":"0","numericValue":0},
  "diag":{"title":"Render-blocking requests","score":0,"scoreDisplayMode":"metricSavings"},
  "fine":{"title":"Minor","score":0.6,"scoreDisplayMode":"metricSavings"},
  "robots-txt":{"title":"robots.txt is not valid","score":0,"scoreDisplayMode":"binary"},
  "manual-one":{"title":"Manual","score":null,"scoreDisplayMode":"manual"}
 }}`

func TestParseReport(t *testing.T) {
	var p Page
	if err := ParseReport([]byte(sampleReport), &p); err != nil {
		t.Fatal(err)
	}
	if p.Scores["performance"] != 72 || p.Scores["seo"] != 100 {
		t.Errorf("scores=%v", p.Scores)
	}
	if p.Metrics["lcp"].Display != "6.7 s" || p.Metrics["cls"].Value != 0 {
		t.Errorf("metrics=%v", p.Metrics)
	}
	var ids []string
	for _, a := range p.Failed {
		ids = append(ids, a.ID)
	}
	if strings.Join(ids, ",") != "largest-contentful-paint,robots-txt" {
		t.Errorf("failed audits=%v", ids)
	}
	// "diag" has no weight, so it is a suggestion; "fine" is too minor to list.
	if len(p.Suggestions) != 1 || p.Suggestions[0].ID != "diag" {
		t.Errorf("suggestions=%+v", p.Suggestions)
	}
	err := ParseReport([]byte(`{"runtimeError":{"code":"NO_FCP","message":"The page did not paint any content."},"categories":{}}`), &p)
	if err == nil || !strings.Contains(err.Error(), "NO_FCP") {
		t.Errorf("runtime error not reported: %v", err)
	}
}

func TestSummarizeAndThresholds(t *testing.T) {
	pages := []Page{
		{URL: "https://x.test/a", Scores: map[string]int{"performance": 50, "seo": 100}, Failed: []Audit{{ID: "lcp", Title: "LCP", Category: "performance"}}},
		{URL: "https://x.test/b", Scores: map[string]int{"performance": 90, "seo": 90}, Failed: []Audit{{ID: "lcp", Title: "LCP", Category: "performance"}, {ID: "r", Title: "robots", Category: "seo"}},
			Suggestions: []Audit{{ID: "rb", Title: "Render-blocking requests", Category: "performance"}}},
		{URL: "https://x.test/c", Error: "boom"},
	}
	s := Summarize(pages, nil, "mobile")
	if s.Audited != 2 || s.Failed != 1 || s.Categories[0].Average != 70 || s.Categories[0].Min != 50 {
		t.Fatalf("summary=%+v", s)
	}
	if len(s.Suggested) != 1 || s.Suggested[0].ID != "rb" || len(s.Common) != 2 {
		t.Errorf("suggested=%+v common=%+v", s.Suggested, s.Common)
	}
	if s.Common[0].ID != "lcp" || s.Common[0].Pages != 2 {
		t.Errorf("common=%+v", s.Common)
	}
	th, err := ParseThresholds([]string{"perf=80,seo=95"})
	if err != nil || len(th) != 2 || th[0].Category != "performance" {
		t.Fatalf("thresholds=%v err=%v", th, err)
	}
	if v := Check(pages, th); len(v) != 2 {
		t.Errorf("violations=%+v", v)
	}
	for _, bad := range []string{"speed=80", "performance", "seo=101"} {
		if _, err := ParseThresholds([]string{bad}); err == nil {
			t.Errorf("%q should be rejected", bad)
		}
	}
}

func TestSlug(t *testing.T) {
	a, b := Slug("https://x.test/products/a-b?c=1"), Slug("https://x.test/")
	if !strings.HasPrefix(a, "products_a-b_c_1-") || !strings.HasPrefix(b, "index-") || a == b {
		t.Errorf("slugs %q %q", a, b)
	}
	if Slug("https://x.test/a/b") == Slug("https://x.test/a_b") {
		t.Error("different pages share a slug")
	}
}

func TestFindingsAndFixPrompt(t *testing.T) {
	report := `{"categories":{"performance":{"score":1,"auditRefs":[{"id":"render-blocking-insight","weight":0},{"id":"network-dependency-tree-insight","weight":0}]},
	 "accessibility":{"score":0.9,"auditRefs":[{"id":"color-contrast","weight":7}]}},
	 "audits":{
	  "render-blocking-insight":{"title":"Render-blocking requests","description":"Requests block the render. [Learn more](https://example.com/rb).","score":0,"scoreDisplayMode":"metricSavings","displayValue":"Est savings of 140 ms",
	   "details":{"type":"table","items":[{"url":"https://x.test/assets/site.css","totalBytes":11048,"wastedMs":150}]}},
	  "network-dependency-tree-insight":{"title":"Network dependency tree","score":0,"scoreDisplayMode":"numeric",
	   "details":{"type":"list","items":[{"type":"list-section","value":{"type":"network-tree","longestChain":{"duration":288},
	     "chains":{"a":{"url":"https://x.test/","navStartToEndTime":196,"transferSize":2048,"isLongest":true,"children":{"b":{"url":"https://x.test/assets/site.css","navStartToEndTime":212,"transferSize":1024,"children":{}}}}}}},
	     {"type":"list-section","title":"Preconnected origins","value":{"type":"text","value":"No origins were preconnected"}}]}},
	  "color-contrast":{"title":"Contrast is too low","score":0,"scoreDisplayMode":"binary",
	   "details":{"type":"table","items":[{"node":{"type":"node","selector":"a.btn","snippet":"<a class=\"btn\">","explanation":"Fix any of the following:\n  contrast of 2.1"},
	     "subItems":{"type":"subitems","items":[{"relatedNode":{"type":"node","selector":"div.hero"}}]}}]}}
	 }}`
	var a, b Page
	a.URL, b.URL = "https://x.test/", "https://x.test/faq"
	a.Report = "out/lighthouse/index.report.json"
	for _, p := range []*Page{&a, &b} {
		if err := ParseReport([]byte(report), p); err != nil {
			t.Fatal(err)
		}
	}
	if len(a.Failed) != 1 || len(a.Suggestions) != 2 {
		t.Fatalf("failed=%+v suggestions=%+v", a.Failed, a.Suggestions)
	}
	got := strings.Join(a.Failed[0].Findings, "\n")
	if got != "node: a.btn <a class=\"btn\"> (Fix any of the following: contrast of 2.1)\n  relatedNode: div.hero" {
		t.Errorf("contrast findings:\n%s", got)
	}
	prompt := FixPrompt("https://x.test/", []Page{a, b}, "mobile")
	for _, want := range []string{
		"## Failed audits (these lower the score)", "## Suggestions (no effect on the score)",
		"### Render-blocking requests", "- Audit: `render-blocking-insight` (performance)",
		"[Learn more](https://example.com/rb)", "- Affects 2 of 2 pages: `/`, `/faq`",
		"- Evidence on `/`, `/faq` (same items on each; figures from `/`; Est savings of 140 ms):", "  - url: https://x.test/assets/site.css; totalBytes: 11048; wastedMs: 150",
		"  - Longest request chain: 288 ms", "    - https://x.test/assets/site.css (finished at 212 ms, 1.0 KiB)",
		"    - No origins were preconnected", `jq '.audits["color-contrast"]' 'out/lighthouse/index.report.json'`,
		"golighthouse lighthouse 'https://x.test/' --page --categories accessibility",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("fix prompt lacks %q", want)
		}
	}
	if t.Failed() {
		t.Log(prompt)
	}
}
