package siteaudit

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const smokeFiller = "Plumbing repairs for homes and small businesses across the north shore, with fixed prices and same day service. "

func smokePage(title, body string) string {
	return fmt.Sprintf(`<!DOCTYPE html><html lang="en"><head><meta charset="utf-8"><title>%s</title>
<meta name="description" content="About %s, in a sentence."><meta name="viewport" content="width=device-width, initial-scale=1">
</head><body><header><nav><a href="/">Home</a> <a href="/about">About us</a> <a href="/services">Our services</a></nav></header>
<main><h1>%s heading</h1><p>%s</p>%s</main><footer>Footer</footer></body></html>`, title, title, title, strings.Repeat(smokeFiller+title+". ", 40), body)
}

func smokeSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	html := func(path, doc string) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, doc)
		})
	}
	html("/{$}", smokePage("Home page of the site", `<a href="/broken">A missing page</a> <a href="/old">Moved page</a> <img src="/missing.png" alt="x">`))
	html("/about", smokePage("About the plumbers", ""))
	html("/services", `<html><head><title>Services we offer here</title></head><body><p>Short.</p><a href="/about"></a><img src="/logo.png"></body></html>`)
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/about", http.StatusFound) })
	mux.HandleFunc("/logo.png", func(w http.ResponseWriter, r *http.Request) { w.Header().Set("Content-Type", "image/png") })
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "User-agent: *\nAllow: /\nnonsense line\n")
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestAuditSmoke(t *testing.T) {
	srv := smokeSite(t)
	start, _ := url.Parse(srv.URL + "/")
	rep := Run(context.Background(), start, []string{srv.URL + "/", srv.URL + "/about", srv.URL + "/services"},
		Options{UserAgent: "test", Timeout: 5 * time.Second})

	found := func(id, page, target string) bool {
		is := rep.Get(id)
		if is == nil {
			return false
		}
		for _, f := range is.Items {
			if f.URL == srv.URL+page && (target == "" || f.Target == srv.URL+target) {
				return true
			}
		}
		return false
	}
	for _, want := range []struct{ id, page, target string }{
		{"linksBrokenInternal", "/", "/broken"},
		{"imagesBrokenInternal", "/", "/missing.png"},
		{"redirectTemporary", "/", "/old"},
		{"h1Missing", "/services", ""},
		{"descriptionMissing", "/services", ""},
		{"viewportMissing", "/services", ""},
		{"doctypeMissing", "/services", ""},
		{"lowWordCount", "/services", ""},
		{"imagesNoAlt", "/services", ""},
		{"linksNoAnchor", "/services", "/about"},
		{"robotsFormat", "/", "/robots.txt"},
		{"sitemapMissing", "/", "/sitemap.xml"},
		{"llmsTxtMissing", "/", "/llms.txt"},
	} {
		if !found(want.id, want.page, want.target) {
			t.Errorf("%s not reported for %s %s", want.id, want.page, want.target)
		}
	}
	// The well-formed page should carry no error or warning of its own.
	for _, is := range rep.Issues {
		// The test server does not compress, which the audit rightly reports.
		if is.Severity == Notice || is.ID == "uncompressedPages" {
			continue
		}
		for _, f := range is.Items {
			if f.URL == srv.URL+"/about" {
				t.Errorf("clean page flagged with %s: %+v", is.ID, f)
			}
		}
	}
	if rep.Health <= 0 || rep.Health >= 100 || rep.Errors == 0 || rep.Warnings == 0 {
		t.Errorf("health=%d errors=%d warnings=%d", rep.Health, rep.Errors, rep.Warnings)
	}
	prompt := rep.FixPrompt(true)
	for _, want := range []string{"### Internal links to missing pages", "`linksBrokenInternal`", "/broken", "golighthouse audit"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("fix prompt lacks %q", want)
		}
	}
	// Every catalogue entry is accounted for exactly once.
	if got := len(rep.Issues) + len(rep.Passed) + len(rep.NotChecked); got != len(Catalog) {
		t.Errorf("%d issues + passed + not checked, catalogue has %d", got, len(Catalog))
	}
}

func TestCatalogIsComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, d := range Catalog {
		if seen[d.ID] {
			t.Errorf("duplicate id %s", d.ID)
		}
		seen[d.ID] = true
		if d.Unsupported == "" && (d.Why == "" || d.Fix == "") {
			t.Errorf("%s has no why or fix", d.ID)
		}
	}
}
