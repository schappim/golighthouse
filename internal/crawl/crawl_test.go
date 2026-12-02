package crawl

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"golighthouse/internal/httpx"
)

func server(t *testing.T, withSitemap bool) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	var base string
	mux.HandleFunc("/robots.txt", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "User-agent: *\nDisallow: /secret\n")
		if withSitemap {
			fmt.Fprintf(w, "Sitemap: %s/index.xml\n", base)
		}
	})
	mux.HandleFunc("/index.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>%s/pages.xml</loc></sitemap></sitemapindex>`, base)
	})
	mux.HandleFunc("/pages.xml", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `<urlset><url><loc>%[1]s/</loc></url><url><loc>%[1]s/products/a</loc></url><url><loc>%[1]s/products/b</loc></url><url><loc>%[1]s/products/c#frag</loc></url><url><loc>%[1]s/blog/one?utm=1</loc></url><url><loc>%[1]s/file.pdf</loc></url><url><loc>https://elsewhere.test/x</loc></url></urlset>`, base)
	})
	page := func(links ...string) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html><body>")
			for _, l := range links {
				fmt.Fprintf(w, `<a href="%s">x</a>`, l)
			}
			fmt.Fprint(w, "</body></html>")
		}
	}
	mux.HandleFunc("/{$}", page("/about", "/products/a", "/secret/x", "https://elsewhere.test/", "mailto:a@b.c", "/logo.png"))
	mux.HandleFunc("/about", page("/deep"))
	mux.HandleFunc("/deep", page("/deeper"))
	mux.HandleFunc("/deeper", page())
	mux.HandleFunc("/products/a", page("/"))
	mux.HandleFunc("/secret/x", page())
	srv := httptest.NewServer(mux)
	base = srv.URL
	t.Cleanup(srv.Close)
	return srv
}

func paths(pages []string) string {
	var out []string
	for _, p := range pages {
		u, _ := url.Parse(p)
		out = append(out, u.Path)
	}
	return strings.Join(out, " ")
}

func TestDiscoverFromSitemap(t *testing.T) {
	srv := server(t, true)
	u, _ := url.Parse(srv.URL + "/")
	res, err := Discover(context.Background(), u, Options{Client: httpx.New("t", 5*time.Second)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Source != "sitemap" || paths(res.Pages) != "/ /products/a /products/b /products/c /blog/one" {
		t.Fatalf("source=%s pages=%s", res.Source, paths(res.Pages))
	}
	res, _ = Discover(context.Background(), u, Options{Client: httpx.New("t", 5*time.Second), PerSection: 1, Exclude: []string{"/blog/*"}})
	if paths(res.Pages) != "/ /products/a" {
		t.Fatalf("filtered pages=%s", paths(res.Pages))
	}
	res, _ = Discover(context.Background(), u, Options{Client: httpx.New("t", 5*time.Second), MaxPages: 2})
	if len(res.Pages) != 2 || res.Found != 5 {
		t.Fatalf("pages=%d found=%d", len(res.Pages), res.Found)
	}
}

func TestDiscoverByCrawling(t *testing.T) {
	srv := server(t, false)
	u, _ := url.Parse(srv.URL + "/")
	res, err := Discover(context.Background(), u, Options{Client: httpx.New("t", 5*time.Second), Depth: 2})
	if err != nil {
		t.Fatal(err)
	}
	// /secret is disallowed, /deeper is three links away, the rest are not pages.
	if res.Source != "crawl" || paths(res.Pages) != "/ /about /products/a /deep" {
		t.Fatalf("source=%s pages=%s", res.Source, paths(res.Pages))
	}
}
