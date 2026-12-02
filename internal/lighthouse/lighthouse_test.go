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
	if strings.Join(ids, ",") != "diag,largest-contentful-paint,robots-txt" {
		t.Errorf("failed audits=%v", ids)
	}
	err := ParseReport([]byte(`{"runtimeError":{"code":"NO_FCP","message":"The page did not paint any content."},"categories":{}}`), &p)
	if err == nil || !strings.Contains(err.Error(), "NO_FCP") {
		t.Errorf("runtime error not reported: %v", err)
	}
}

func TestSummarizeAndThresholds(t *testing.T) {
	pages := []Page{
		{URL: "https://x.test/a", Scores: map[string]int{"performance": 50, "seo": 100}, Failed: []Audit{{ID: "lcp", Title: "LCP", Category: "performance"}}},
		{URL: "https://x.test/b", Scores: map[string]int{"performance": 90, "seo": 90}, Failed: []Audit{{ID: "lcp", Title: "LCP", Category: "performance"}, {ID: "r", Title: "robots", Category: "seo"}}},
		{URL: "https://x.test/c", Error: "boom"},
	}
	s := Summarize(pages, nil, "mobile")
	if s.Audited != 2 || s.Failed != 1 || s.Categories[0].Average != 70 || s.Categories[0].Min != 50 {
		t.Fatalf("summary=%+v", s)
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
