package siteaudit

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// hop is one redirect on the way to a response.
type hop struct {
	URL    string
	Status int
}

// result is the outcome of requesting a URL without following redirects
// blindly: every hop is recorded.
type result struct {
	URL      string
	Final    string // URL that produced Status
	Chain    []hop  // redirects before Final
	Loop     bool
	Status   int
	Header   http.Header
	Body     []byte
	RawBytes int  // bytes received on the wire for the body
	Encoded  bool // the body arrived compressed
	Err      error
	Millis   int64
}

func (r *result) ok() bool { return r.Err == nil && r.Status >= 200 && r.Status < 300 }

func (r *result) mediaType() string {
	ct := r.Header.Get("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.ToLower(strings.TrimSpace(ct))
}

// dnsFailure reports that the hostname did not resolve.
func (r *result) dnsFailure() bool {
	var dns *net.DNSError
	return errors.As(r.Err, &dns)
}

// fetcher makes requests for the audit, remembering what it has seen so
// each URL is requested once.
type fetcher struct {
	client    *http.Client
	userAgent string
	sem       chan struct{}

	mu    sync.Mutex
	cache map[string]*cached
}

type cached struct {
	once sync.Once
	res  *result
}

func newFetcher(userAgent string, timeout time.Duration, concurrency int) *fetcher {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	if concurrency <= 0 {
		concurrency = 8
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableCompression = true // compression is asked for and measured by hand
	tr.MaxIdleConnsPerHost = concurrency
	return &fetcher{
		client: &http.Client{Timeout: timeout, Transport: tr,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		userAgent: userAgent,
		sem:       make(chan struct{}, concurrency),
		cache:     map[string]*cached{},
	}
}

// get requests a URL, following up to ten redirects, and keeps at most
// limit bytes of the decoded body.
func (f *fetcher) get(ctx context.Context, rawURL string, limit int64) *result {
	res := &result{URL: rawURL, Final: rawURL, Header: http.Header{}}
	seen := map[string]bool{rawURL: true}
	current := rawURL
	for {
		select {
		case f.sem <- struct{}{}:
		case <-ctx.Done():
			res.Err = ctx.Err()
			return res
		}
		// Time only the request itself, not the wait for a free slot.
		start := time.Now()
		done, next := f.once(ctx, current, limit, res)
		res.Millis = time.Since(start).Milliseconds()
		<-f.sem
		if done {
			return res
		}
		res.Chain = append(res.Chain, hop{URL: current, Status: res.Status})
		if seen[next] || len(res.Chain) >= 10 {
			res.Loop = true
			res.Final = next
			return res
		}
		seen[next] = true
		current = next
		res.Final = next
	}
}

// once makes a single request. It reports whether the result is final, and
// otherwise the URL the response redirects to.
func (f *fetcher) once(ctx context.Context, rawURL string, limit int64, res *result) (bool, string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		res.Err = err
		return true, ""
	}
	req.Header.Set("User-Agent", f.userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := f.client.Do(req)
	if err != nil {
		res.Err = err
		return true, ""
	}
	defer resp.Body.Close()
	res.Status, res.Header = resp.StatusCode, resp.Header
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		if loc := resp.Header.Get("Location"); loc != "" {
			if next, err := req.URL.Parse(loc); err == nil {
				next.Fragment = ""
				return false, next.String()
			}
		}
	}
	counter := &countingReader{r: resp.Body}
	var body io.Reader = counter
	if strings.EqualFold(strings.TrimSpace(resp.Header.Get("Content-Encoding")), "gzip") {
		res.Encoded = true
		if zr, err := gzip.NewReader(counter); err == nil {
			defer zr.Close()
			body = zr
		}
	} else if resp.Header.Get("Content-Encoding") != "" {
		res.Encoded = true
	}
	if limit > 0 {
		res.Body, _ = io.ReadAll(io.LimitReader(body, limit))
	}
	res.RawBytes = counter.n
	return true, ""
}

type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// status requests a URL once per audit and keeps only what the link checks
// need: status, redirects and headers.
func (f *fetcher) status(ctx context.Context, rawURL string) *result {
	return f.remember(rawURL, func() *result {
		res := f.get(ctx, rawURL, 0)
		res.Body = nil
		return res
	})
}

func (f *fetcher) remember(key string, load func() *result) *result {
	f.mu.Lock()
	c := f.cache[key]
	if c == nil {
		c = &cached{}
		f.cache[key] = c
	}
	f.mu.Unlock()
	c.once.Do(func() { c.res = load() })
	return c.res
}

// store records a result fetched elsewhere, so later link checks reuse it.
func (f *fetcher) store(key string, res *result) {
	f.remember(key, func() *result { return res })
}

// sameSite treats www.example.com and example.com as one site.
func sameSite(a, b string) bool {
	return strings.EqualFold(strings.TrimPrefix(a, "www."), strings.TrimPrefix(b, "www."))
}

// clean drops the fragment from a URL.
func clean(u *url.URL) string {
	c := *u
	c.Fragment = ""
	c.RawFragment = ""
	if c.Path == "" {
		c.Path = "/"
	}
	return c.String()
}

// gunzipReader decompresses at most limit bytes.
func gunzipReader(r io.Reader, limit int64) ([]byte, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(io.LimitReader(zr, limit))
}
