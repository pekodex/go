package pekodex

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const wafScanMaxBytes = 8192

// HTTPRequest describes an outbound request executed by Peko.
type HTTPRequest struct {
	Method                string
	URL                   string
	Headers               map[string]string
	Body                  any
	BodyType              string // "none", "json", "form", "text"
	StrictJSONContentType bool
	PreferHTTP1           bool

	// Semantic metadata populated by Source so clients can optimize caching,
	// singleflight coalescing, and telemetry without fragile URL heuristics.
	SourceID    string
	Operation   string
	Language    string
	IsReadOnly  bool
	IsTelemetry bool
	CacheHint   *CacheHint
}

// EffectiveReadOnly reports whether the request can be safely cached/coalesced.
func (r HTTPRequest) EffectiveReadOnly() bool {
	if r.IsTelemetry {
		return false
	}
	if r.CacheHint != nil && r.CacheHint.ReadOnly != nil {
		return *r.CacheHint.ReadOnly
	}
	if r.IsReadOnly {
		return true
	}
	m := strings.ToUpper(strings.TrimSpace(r.Method))
	return m == "" || m == http.MethodGet || m == http.MethodHead
}

// CanonicalCacheKey returns the cross-language v1 deterministic cache key:
// v1|<sourceId>|<operation>|<METHOD>|<normalizedUrl>|<bodyHash>
func (r HTTPRequest) CanonicalCacheKey() string {
	src := strings.ToLower(strings.TrimSpace(r.SourceID))
	if src == "" {
		src = "_"
	}
	op := strings.ToLower(strings.TrimSpace(r.Operation))
	if op == "" {
		op = "_"
	}
	method := strings.ToUpper(strings.TrimSpace(r.Method))
	if method == "" {
		method = http.MethodGet
	}
	normURL := normalizeCanonicalURL(r.URL)
	bodyHash := canonicalBodyHash(r.Body, r.BodyType)
	return "v1|" + src + "|" + op + "|" + method + "|" + normURL + "|" + bodyHash
}

func normalizeCanonicalURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return strings.TrimSpace(raw)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	u.Host = strings.ToLower(u.Host)
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			sort.Strings(q[k])
		}
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func canonicalBodyHash(body any, bodyType string) string {
	if body == nil || strings.EqualFold(strings.TrimSpace(bodyType), "none") {
		return "-"
	}
	var canonical string
	switch strings.ToLower(strings.TrimSpace(bodyType)) {
	case "form":
		if m, ok := body.(map[string]any); ok {
			vals := url.Values{}
			for k, v := range m {
				vals.Set(k, toString(v))
			}
			canonical = vals.Encode()
		} else {
			canonical = toString(body)
		}
	case "text":
		canonical = toString(body)
	default: // json or unspecified
		if s, ok := body.(string); ok {
			canonical = s
		} else if b, err := json.Marshal(body); err == nil {
			// encoding/json sorts map keys lexicographically.
			canonical = string(b)
		} else {
			canonical = toString(body)
		}
	}
	if canonical == "" {
		return "-"
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(canonical))
	return fmt.Sprintf("%08x", h.Sum32())
}

// HTTPResponse represents a completed HTTP exchange.
type HTTPResponse struct {
	StatusCode         int
	Body               string
	Headers            map[string]string
	FinalURL           string
	ETag               string
	LastModified       string
	CacheControlMaxAge int
	FromCache          bool
	NotModified        bool
}

// RequestMetrics summarizes a completed HTTP request for telemetry/observability.
type RequestMetrics struct {
	SourceID   string
	Operation  string
	Method     string
	URL        string
	StatusCode int
	Duration   time.Duration
	BodyBytes  int
	FromCache  bool
	Error      error
}

// Observer receives lightweight lifecycle events from Source and HTTP transports.
type Observer interface {
	OnRequestComplete(metrics RequestMetrics)
	OnRateLimitWait(host string, wait time.Duration)
	OnWAFDetected(sourceID, provider, targetURL string, statusCode int)
	OnMirrorSwitch(sourceID, fromOrigin, toOrigin string, cause error)
}

// HTTPClient abstracts network transport so callers can plug custom clients, cookie jars, or mocks.
type HTTPClient interface {
	Send(ctx context.Context, req HTTPRequest) (*HTTPResponse, error)
}

// RateLimiter enforces a minimum interval between requests per host and supports Retry-After backoff.
type RateLimiter struct {
	interval time.Duration
	observer Observer
	mu       sync.Mutex
	last     map[string]time.Time
	backoff  map[string]time.Time
}

func NewRateLimiter(requestsPerSecond float64) *RateLimiter {
	if requestsPerSecond <= 0 {
		return nil
	}
	return &RateLimiter{
		interval: time.Duration(float64(time.Second) / requestsPerSecond),
		last:     map[string]time.Time{},
		backoff:  map[string]time.Time{},
	}
}

// SetObserver attaches an Observer to report rate-limit wait events.
func (r *RateLimiter) SetObserver(obs Observer) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.observer = obs
	r.mu.Unlock()
}

// RecordBackoff pushes out the earliest allowed request time for host (e.g. from Retry-After).
func (r *RateLimiter) RecordBackoff(host string, delay time.Duration) {
	if r == nil || delay <= 0 || host == "" {
		return
	}
	until := time.Now().Add(delay)
	r.mu.Lock()
	if r.backoff == nil {
		r.backoff = map[string]time.Time{}
	}
	if cur, ok := r.backoff[host]; !ok || until.After(cur) {
		r.backoff[host] = until
	}
	r.mu.Unlock()
}

func (r *RateLimiter) Wait(ctx context.Context, host string) error {
	if r == nil || (r.interval <= 0 && len(r.backoff) == 0) {
		return nil
	}
	r.mu.Lock()
	now := time.Now()
	var wait time.Duration
	if r.interval > 0 {
		lastTime := r.last[host]
		if w := r.interval - now.Sub(lastTime); w > wait {
			wait = w
		}
	}
	if until, ok := r.backoff[host]; ok {
		if until.After(now) {
			if w := until.Sub(now); w > wait {
				wait = w
			}
		} else {
			delete(r.backoff, host)
		}
	}
	if wait > 0 {
		r.last[host] = now.Add(wait)
	} else {
		r.last[host] = now
	}
	obs := r.observer
	r.mu.Unlock()

	if wait <= 0 {
		return nil
	}
	if obs != nil {
		obs.OnRateLimitWait(host, wait)
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// DefaultHTTPClient is the built-in net/http implementation of HTTPClient.
type DefaultHTTPClient struct {
	Client      *http.Client
	HTTP1Client *http.Client
	RateLimiter *RateLimiter
	Observer    Observer

	http1Once sync.Once
}

func newDefaultTransport(forceHTTP1 bool) *http.Transport {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.MaxIdleConns = 100
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 90 * time.Second
	if forceHTTP1 {
		tr.ForceAttemptHTTP2 = false
		tr.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
	}
	return tr
}

func NewDefaultHTTPClient(timeout time.Duration, rateLimitPerSecond float64) *DefaultHTTPClient {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &DefaultHTTPClient{
		Client:      &http.Client{Timeout: timeout, Transport: newDefaultTransport(false)},
		HTTP1Client: &http.Client{Timeout: timeout, Transport: newDefaultTransport(true)},
		RateLimiter: NewRateLimiter(rateLimitPerSecond),
	}
}

func (c *DefaultHTTPClient) resolveHTTPClient(preferHTTP1 bool) *http.Client {
	if preferHTTP1 {
		if c.HTTP1Client != nil {
			return c.HTTP1Client
		}
		c.http1Once.Do(func() {
			timeout := 20 * time.Second
			if c.Client != nil && c.Client.Timeout > 0 {
				timeout = c.Client.Timeout
			}
			c.HTTP1Client = &http.Client{Timeout: timeout, Transport: newDefaultTransport(true)}
		})
		return c.HTTP1Client
	}
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 20 * time.Second, Transport: newDefaultTransport(false)}
}

func (c *DefaultHTTPClient) Send(ctx context.Context, req HTTPRequest) (*HTTPResponse, error) {
	start := time.Now()
	parsedURL, err := url.Parse(req.URL)
	if err != nil {
		return nil, &HTTPError{URL: req.URL, Message: "invalid URL", Cause: err}
	}
	if c.RateLimiter != nil {
		if c.Observer != nil {
			c.RateLimiter.SetObserver(c.Observer)
		}
		if err := c.RateLimiter.Wait(ctx, parsedURL.Host); err != nil {
			return nil, &HTTPError{URL: req.URL, Message: "rate limit cancelled", Cause: err}
		}
	}

	var bodyReader io.Reader
	var contentType string
	if req.Body != nil && req.BodyType != "none" {
		switch strings.ToLower(req.BodyType) {
		case "json", "":
			var b []byte
			if s, ok := req.Body.(string); ok {
				b = []byte(s)
			} else {
				var err error
				b, err = json.Marshal(req.Body)
				if err != nil {
					return nil, &HTTPError{URL: req.URL, Message: "failed to marshal JSON body", Cause: err}
				}
			}
			bodyReader = bytes.NewReader(b)
			if req.StrictJSONContentType {
				contentType = "application/json"
			} else {
				contentType = "application/json; charset=utf-8"
			}
		case "form":
			values := url.Values{}
			if m, ok := req.Body.(map[string]any); ok {
				for k, v := range m {
					values.Set(k, toString(v))
				}
			}
			bodyReader = strings.NewReader(values.Encode())
			contentType = "application/x-www-form-urlencoded"
		case "text":
			bodyReader = strings.NewReader(toString(req.Body))
			contentType = "text/plain; charset=utf-8"
		}
	}

	httpReq, err := http.NewRequestWithContext(ctx, req.Method, req.URL, bodyReader)
	if err != nil {
		return nil, &HTTPError{URL: req.URL, Message: "failed to create request", Cause: err}
	}
	for k, v := range req.Headers {
		httpReq.Header.Set(k, v)
	}
	if contentType != "" && httpReq.Header.Get("Content-Type") == "" {
		httpReq.Header.Set("Content-Type", contentType)
	}
	if httpReq.Header.Get("User-Agent") == "" {
		httpReq.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	}

	client := c.resolveHTTPClient(req.PreferHTTP1)
	resp, err := client.Do(httpReq)
	if err != nil {
		c.emitMetrics(req, 0, 0, false, time.Since(start), err)
		return nil, &HTTPError{URL: req.URL, Message: err.Error(), Cause: err}
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
		c.emitMetrics(req, resp.StatusCode, 0, false, time.Since(start), err)
		return nil, &HTTPError{StatusCode: resp.StatusCode, URL: req.URL, Message: err.Error(), Cause: err}
	}

	respHeaders := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		respHeaders[strings.ToLower(k)] = strings.Join(vals, ", ")
	}
	bodyStr := string(rawBody)
	finalURL := req.URL
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		if delay := parseRetryAfter(respHeaders["retry-after"]); delay > 0 && c.RateLimiter != nil {
			c.RateLimiter.RecordBackoff(parsedURL.Host, delay)
		}
	}

	if provider := DetectWAF(resp.StatusCode, respHeaders, bodyStr); provider != "" {
		wafErr := &WAFError{StatusCode: resp.StatusCode, Provider: provider, URL: finalURL}
		if c.Observer != nil {
			c.Observer.OnWAFDetected(req.SourceID, provider, finalURL, resp.StatusCode)
		}
		c.emitMetrics(req, resp.StatusCode, len(rawBody), false, time.Since(start), wafErr)
		return nil, wafErr
	}
	if resp.StatusCode == http.StatusNotModified {
		out := &HTTPResponse{
			StatusCode:         http.StatusNotModified,
			Headers:            respHeaders,
			FinalURL:           finalURL,
			ETag:               respHeaders["etag"],
			LastModified:       respHeaders["last-modified"],
			CacheControlMaxAge: parseCacheControlMaxAge(respHeaders["cache-control"]),
			NotModified:        true,
		}
		c.emitMetrics(req, resp.StatusCode, 0, true, time.Since(start), nil)
		return out, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		httpErr := &HTTPError{StatusCode: resp.StatusCode, URL: finalURL, Message: http.StatusText(resp.StatusCode)}
		c.emitMetrics(req, resp.StatusCode, len(rawBody), false, time.Since(start), httpErr)
		return nil, httpErr
	}

	out := &HTTPResponse{
		StatusCode:         resp.StatusCode,
		Body:               bodyStr,
		Headers:            respHeaders,
		FinalURL:           finalURL,
		ETag:               respHeaders["etag"],
		LastModified:       respHeaders["last-modified"],
		CacheControlMaxAge: parseCacheControlMaxAge(respHeaders["cache-control"]),
	}
	c.emitMetrics(req, resp.StatusCode, len(rawBody), false, time.Since(start), nil)
	return out, nil
}

func (c *DefaultHTTPClient) emitMetrics(req HTTPRequest, status int, bodyBytes int, fromCache bool, dur time.Duration, err error) {
	if c.Observer == nil {
		return
	}
	c.Observer.OnRequestComplete(RequestMetrics{
		SourceID:   req.SourceID,
		Operation:  req.Operation,
		Method:     req.Method,
		URL:        req.URL,
		StatusCode: status,
		Duration:   dur,
		BodyBytes:  bodyBytes,
		FromCache:  fromCache,
		Error:      err,
	})
}

func parseRetryAfter(raw string) time.Duration {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0
	}
	if secs, err := strconv.Atoi(s); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(s); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func parseCacheControlMaxAge(raw string) int {
	if raw == "" {
		return 0
	}
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(strings.ToLower(part))
		if strings.HasPrefix(p, "max-age=") {
			if secs, err := strconv.Atoi(strings.TrimPrefix(p, "max-age=")); err == nil && secs > 0 {
				return secs
			}
		}
	}
	return 0
}

// DetectWAF checks HTTP status, server header, and the first 8192 bytes of body
// for Cloudflare/DDoS-Guard/Sucuri challenges without allocating a full-body lowercase copy.
func DetectWAF(statusCode int, headers map[string]string, body string) string {
	sample := body
	if len(sample) > wafScanMaxBytes {
		sample = sample[:wafScanMaxBytes]
	}
	lower := strings.ToLower(sample)
	server := strings.ToLower(headers["server"])
	cfMitigated := strings.ToLower(headers["cf-mitigated"])
	if cfMitigated == "challenge" ||
		strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "just a moment...") ||
		strings.Contains(lower, "challenge-platform") ||
		strings.Contains(lower, "challenges.cloudflare.com") ||
		(statusCode == 403 && strings.Contains(server, "cloudflare") && strings.Contains(lower, "cloudflare")) {
		return "cloudflare"
	}
	if (strings.Contains(lower, "ddos-guard") || strings.Contains(server, "ddos-guard")) &&
		(statusCode == 403 || statusCode == 503 || strings.Contains(lower, "ddos-guard")) {
		return "ddos-guard"
	}
	if (strings.Contains(server, "sucuri") || strings.Contains(lower, "sucuri website firewall")) &&
		statusCode == 403 {
		return "sucuri"
	}
	return ""
}
