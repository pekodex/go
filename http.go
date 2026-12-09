package pekodex

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// HTTPRequest describes an outbound request executed by Peko.
type HTTPRequest struct {
	Method                string
	URL                   string
	Headers               map[string]string
	Body                  any
	BodyType              string // "none", "json", "form", "text"
	StrictJSONContentType bool
	PreferHTTP1           bool
}

// HTTPResponse represents a completed HTTP exchange.
type HTTPResponse struct {
	StatusCode int
	Body       string
	Headers    map[string]string
	FinalURL   string
}

// HTTPClient abstracts network transport so callers can plug custom clients, cookie jars, or mocks.
type HTTPClient interface {
	Send(ctx context.Context, req HTTPRequest) (*HTTPResponse, error)
}

// RateLimiter enforces a minimum interval between requests per host.
type RateLimiter struct {
	interval time.Duration
	mu       sync.Mutex
	last     map[string]time.Time
}

func NewRateLimiter(requestsPerSecond float64) *RateLimiter {
	if requestsPerSecond <= 0 {
		return nil
	}
	return &RateLimiter{
		interval: time.Duration(float64(time.Second) / requestsPerSecond),
		last:     map[string]time.Time{},
	}
}

func (r *RateLimiter) Wait(ctx context.Context, host string) error {
	if r == nil || r.interval <= 0 {
		return nil
	}
	r.mu.Lock()
	lastTime := r.last[host]
	now := time.Now()
	wait := r.interval - now.Sub(lastTime)
	if wait > 0 {
		r.last[host] = now.Add(wait)
	} else {
		r.last[host] = now
	}
	r.mu.Unlock()

	if wait <= 0 {
		return nil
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

	http1Once sync.Once
}

func newHTTP1Transport() *http.Transport {
	var tr *http.Transport
	if dt, ok := http.DefaultTransport.(*http.Transport); ok {
		tr = dt.Clone()
	} else {
		tr = &http.Transport{}
	}
	tr.ForceAttemptHTTP2 = false
	tr.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
	return tr
}

func NewDefaultHTTPClient(timeout time.Duration, rateLimitPerSecond float64) *DefaultHTTPClient {
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &DefaultHTTPClient{
		Client:      &http.Client{Timeout: timeout},
		HTTP1Client: &http.Client{Timeout: timeout, Transport: newHTTP1Transport()},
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
			c.HTTP1Client = &http.Client{Timeout: timeout, Transport: newHTTP1Transport()}
		})
		return c.HTTP1Client
	}
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (c *DefaultHTTPClient) Send(ctx context.Context, req HTTPRequest) (*HTTPResponse, error) {
	parsedURL, err := url.Parse(req.URL)
	if err != nil {
		return nil, &HTTPError{URL: req.URL, Message: "invalid URL", Cause: err}
	}
	if err := c.RateLimiter.Wait(ctx, parsedURL.Host); err != nil {
		return nil, &HTTPError{URL: req.URL, Message: "rate limit cancelled", Cause: err}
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
		return nil, &HTTPError{URL: req.URL, Message: err.Error(), Cause: err}
	}
	defer resp.Body.Close()

	rawBody, err := io.ReadAll(resp.Body)
	if err != nil {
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

	if provider := DetectWAF(resp.StatusCode, respHeaders, bodyStr); provider != "" {
		return nil, &WAFError{StatusCode: resp.StatusCode, Provider: provider, URL: finalURL}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return nil, &HTTPError{StatusCode: resp.StatusCode, URL: finalURL, Message: http.StatusText(resp.StatusCode)}
	}

	return &HTTPResponse{
		StatusCode: resp.StatusCode,
		Body:       bodyStr,
		Headers:    respHeaders,
		FinalURL:   finalURL,
	}, nil
}

// DetectWAF checks HTTP status, server header, and body for Cloudflare/DDoS-Guard challenges.
func DetectWAF(statusCode int, headers map[string]string, body string) string {
	lower := strings.ToLower(body)
	server := strings.ToLower(headers["server"])
	if strings.Contains(lower, "cf-browser-verification") ||
		strings.Contains(lower, "just a moment...") ||
		strings.Contains(lower, "challenge-platform") ||
		(statusCode == 403 && strings.Contains(server, "cloudflare") && strings.Contains(lower, "cloudflare")) {
		return "cloudflare"
	}
	if strings.Contains(lower, "ddos-guard") || strings.Contains(server, "ddos-guard") {
		return "ddos-guard"
	}
	return ""
}
