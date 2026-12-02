// Package httpx is a small HTTP client for scanning: it never returns a nil
// response, caps body sizes, and remembers identical requests so a scan
// that reads /robots.txt five times only fetches it once.
package httpx

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultBodyLimit caps how much of a response body is kept.
const DefaultBodyLimit = 4 << 20

// Response is the outcome of one request. Err is set when the request never
// produced an HTTP response (DNS failure, timeout, TLS error...).
type Response struct {
	Method     string
	URL        string
	FinalURL   string
	ReqHeaders map[string]string
	Status     int
	Header     http.Header
	Body       []byte
	Truncated  bool
	Err        error
	Duration   time.Duration
}

// OK reports a 2xx response.
func (r *Response) OK() bool { return r.Err == nil && r.Status >= 200 && r.Status < 300 }

// ContentType is the lower-cased media type without parameters.
func (r *Response) ContentType() string {
	ct := r.Header.Get("Content-Type")
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.ToLower(strings.TrimSpace(ct))
}

// LooksLikeHTML reports whether the body is an HTML document, which is what
// single-page apps return for every unknown path.
func (r *Response) LooksLikeHTML() bool {
	if strings.Contains(r.ContentType(), "html") {
		return true
	}
	head := bytes.ToLower(bytes.TrimSpace(r.Body[:min(len(r.Body), 512)]))
	return bytes.HasPrefix(head, []byte("<!doctype html")) || bytes.HasPrefix(head, []byte("<html"))
}

// Describe is a short human description of a failed request.
func (r *Response) Describe() string {
	if r.Err != nil {
		return ErrText(r.Err)
	}
	return fmt.Sprintf("HTTP %d", r.Status)
}

// ErrText turns a transport error into a short sentence.
func ErrText(err error) string {
	if err == nil {
		return ""
	}
	var ne interface{ Timeout() bool }
	if errors.As(err, &ne) && ne.Timeout() || errors.Is(err, context.DeadlineExceeded) {
		return "request timed out"
	}
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i+2 < len(s) {
		s = s[i+2:]
	}
	return s
}

// Client fetches URLs with a shared cache.
type Client struct {
	HTTP      *http.Client
	UserAgent string
	Delay     time.Duration // pause before each uncached request

	mu    sync.Mutex
	cache map[string]*entry
	last  time.Time
}

type entry struct {
	once sync.Once
	resp *Response
}

// New builds a client with the given per-request timeout.
func New(userAgent string, timeout time.Duration) *Client {
	return &Client{
		UserAgent: userAgent,
		HTTP: &http.Client{
			Timeout: timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 10 {
					return errors.New("stopped after 10 redirects")
				}
				return nil
			},
		},
		cache: map[string]*entry{},
	}
}

// Get fetches a URL, reusing an earlier identical request.
func (c *Client) Get(ctx context.Context, url string, headers map[string]string) *Response {
	return c.GetLimit(ctx, url, headers, DefaultBodyLimit)
}

// GetLimit is Get with a custom body size cap.
func (c *Client) GetLimit(ctx context.Context, url string, headers map[string]string, limit int64) *Response {
	key := cacheKey(url, headers)
	c.mu.Lock()
	e := c.cache[key]
	if e == nil {
		e = &entry{}
		c.cache[key] = e
	}
	c.mu.Unlock()
	e.once.Do(func() { e.resp = c.do(ctx, url, headers, limit) })
	return e.resp
}

// Fresh fetches a URL without reading or filling the cache.
func (c *Client) Fresh(ctx context.Context, url string, headers map[string]string) *Response {
	return c.do(ctx, url, headers, DefaultBodyLimit)
}

func cacheKey(url string, headers map[string]string) string {
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, strings.ToLower(k)+"="+headers[k])
	}
	sort.Strings(keys)
	return url + "\x00" + strings.Join(keys, "\x00")
}

func (c *Client) wait(ctx context.Context) {
	if c.Delay <= 0 {
		return
	}
	c.mu.Lock()
	next := c.last.Add(c.Delay)
	now := time.Now()
	if next.Before(now) {
		next = now
	}
	c.last = next
	c.mu.Unlock()
	if d := time.Until(next); d > 0 {
		select {
		case <-time.After(d):
		case <-ctx.Done():
		}
	}
}

func (c *Client) do(ctx context.Context, url string, headers map[string]string, limit int64) *Response {
	c.wait(ctx)
	r := &Response{Method: http.MethodGet, URL: url, FinalURL: url, ReqHeaders: headers, Header: http.Header{}}
	start := time.Now()
	defer func() { r.Duration = time.Since(start) }()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		r.Err = err
		return r
	}
	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "*/*")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		r.Err = err
		return r
	}
	defer resp.Body.Close()
	r.Status = resp.StatusCode
	r.Header = resp.Header
	if resp.Request != nil && resp.Request.URL != nil {
		r.FinalURL = resp.Request.URL.String()
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(body)) > limit {
		body = body[:limit]
		r.Truncated = true
	}
	r.Body = body
	if err != nil && len(body) == 0 {
		r.Err = err
	}
	return r
}

// Gunzip returns the decompressed body when it is gzip data (as .xml.gz
// sitemaps are), otherwise the body unchanged.
func Gunzip(body []byte, limit int64) []byte {
	if len(body) < 2 || body[0] != 0x1f || body[1] != 0x8b {
		return body
	}
	zr, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		return body
	}
	defer zr.Close()
	out, _ := io.ReadAll(io.LimitReader(zr, limit))
	if len(out) == 0 {
		return body
	}
	return out
}
