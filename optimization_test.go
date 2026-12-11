package pekodex

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type optStubHTTPClient struct {
	fn func(ctx context.Context, req HTTPRequest) (*HTTPResponse, error)
}

func (s optStubHTTPClient) Send(ctx context.Context, req HTTPRequest) (*HTTPResponse, error) {
	return s.fn(ctx, req)
}

type recordingObserver struct {
	mu            sync.Mutex
	metrics       []RequestMetrics
	rateWaits     int
	wafEvents     int
	mirrorSwaps   []string
}

func (o *recordingObserver) OnRequestComplete(m RequestMetrics) {
	o.mu.Lock()
	o.metrics = append(o.metrics, m)
	o.mu.Unlock()
}

func (o *recordingObserver) OnRateLimitWait(host string, wait time.Duration) {
	o.mu.Lock()
	o.rateWaits++
	o.mu.Unlock()
}

func (o *recordingObserver) OnWAFDetected(sourceID, provider, targetURL string, statusCode int) {
	o.mu.Lock()
	o.wafEvents++
	o.mu.Unlock()
}

func (o *recordingObserver) OnMirrorSwitch(sourceID, fromOrigin, toOrigin string, cause error) {
	o.mu.Lock()
	o.mirrorSwaps = append(o.mirrorSwaps, fromOrigin+"->"+toOrigin)
	o.mu.Unlock()
}

func TestCanonicalCacheKeyMatchesSpecVectors(t *testing.T) {
	specDir := os.Getenv("PEKODEX_SPEC_DIR")
	if specDir == "" {
		specDir = filepath.Join("..", "spec")
	}
	contractPath := filepath.Join(specDir, "v1", "client_contract.json")
	raw, err := os.ReadFile(contractPath)
	if err != nil {
		t.Fatalf("read client_contract.json: %v", err)
	}
	var doc struct {
		CanonicalCacheKey struct {
			Vectors []struct {
				Name        string `json:"name"`
				SourceID    string `json:"sourceId"`
				Operation   string `json:"operation"`
				Method      string `json:"method"`
				URL         string `json:"url"`
				BodyType    string `json:"bodyType"`
				Body        any    `json:"body"`
				ExpectedKey string `json:"expectedKey"`
			} `json:"vectors"`
		} `json:"canonicalCacheKey"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal client_contract.json: %v", err)
	}

	for _, v := range doc.CanonicalCacheKey.Vectors {
		req := HTTPRequest{
			SourceID:  v.SourceID,
			Operation: v.Operation,
			Method:    v.Method,
			URL:       v.URL,
			BodyType:  v.BodyType,
			Body:      v.Body,
		}
		got := req.CanonicalCacheKey()
		if v.ExpectedKey != "" && got != v.ExpectedKey {
			t.Fatalf("vector %s: got %q, want %q", v.Name, got, v.ExpectedKey)
		}
		// Order-independent JSON body keys must produce identical hash.
		if v.Name == "readonly_post_json_canonical_keys" {
			req2 := req
			req2.Body = map[string]any{"lang": "en", "title_id": "abc-123"}
			if got2 := req2.CanonicalCacheKey(); got2 != got {
				t.Fatalf("body key ordering changed cache key: %q vs %q", got, got2)
			}
			if !strings.HasPrefix(got, "v1|mangaball|chapters|POST|https://mangaball.net/api/v1/chapter/chapter-listing-by-title-id|") {
				t.Fatalf("unexpected key prefix: %q", got)
			}
			parts := strings.Split(got, "|")
			if len(parts) != 6 || len(parts[5]) != 8 {
				t.Fatalf("expected 8-char fnv1a-32 hex body hash, got %q", got)
			}
		}
	}
}

func TestRequestMetadataAndCacheHintPropagation(t *testing.T) {
	manifestJSON := `{
		"schemaVersion": 1,
		"id": "demo",
		"name": "Demo",
		"baseUrl": "https://api.example.com",
		"operations": {
			"chapters": {
				"method": "POST",
				"path": "/v1/chapters",
				"body": { "id": "{{manga.url}}" },
				"bodyType": "json",
				"cache": {
					"ttlSeconds": 900,
					"staleWhileRevalidateSeconds": 1800,
					"readOnly": true,
					"ephemeralUrls": false
				},
				"items": "$.data[*]",
				"map": { "url": "$.id", "name": "$.name" }
			}
		}
	}`
	m, err := ParseBytes([]byte(manifestJSON), nil)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	var captured HTTPRequest
	src := NewSource(m, optStubHTTPClient{fn: func(_ context.Context, req HTTPRequest) (*HTTPResponse, error) {
		captured = req
		return &HTTPResponse{StatusCode: 200, Body: `{"data":[{"id":"c1","name":"Ch 1"}]}`}, nil
	}}, "en")

	chs, err := src.Chapters(context.Background(), Manga{URL: "m1"}, "en", nil)
	if err != nil {
		t.Fatalf("Chapters: %v", err)
	}
	if len(chs) != 1 {
		t.Fatalf("got %d chapters, want 1", len(chs))
	}
	if captured.SourceID != "demo" || captured.Operation != "chapters" || captured.Language != "en" {
		t.Fatalf("missing semantic metadata: %+v", captured)
	}
	if !captured.IsReadOnly || !captured.EffectiveReadOnly() {
		t.Fatalf("expected POST with cache.readOnly=true to be read-only")
	}
	if captured.CacheHint == nil || captured.CacheHint.TTLSeconds != 900 || captured.CacheHint.StaleWhileRevalidateSeconds != 1800 {
		t.Fatalf("unexpected CacheHint: %+v", captured.CacheHint)
	}
}

func TestSingleflightHTTPClientCoalescesConcurrentReadOnly(t *testing.T) {
	var calls atomic.Int32
	gate := make(chan struct{})
	inner := optStubHTTPClient{fn: func(_ context.Context, req HTTPRequest) (*HTTPResponse, error) {
		calls.Add(1)
		<-gate
		return &HTTPResponse{StatusCode: 200, Body: `{"ok":true}`}, nil
	}}
	sf := NewSingleflightHTTPClient(inner)

	const workers = 12
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			resp, err := sf.Send(context.Background(), HTTPRequest{
				SourceID:   "mangadex",
				Operation:  "details",
				Method:     "GET",
				URL:        "https://api.mangadex.org/manga/1",
				IsReadOnly: true,
			})
			if err != nil || resp.Body != `{"ok":true}` {
				t.Errorf("unexpected response: resp=%+v err=%v", resp, err)
			}
		}()
	}
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected 1 upstream call, got %d", got)
	}
}

func TestCachingHTTPClientHandlesFresh304AndStaleFallback(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	var lastIfNoneMatch string
	failNext := false

	inner := optStubHTTPClient{fn: func(_ context.Context, req HTTPRequest) (*HTTPResponse, error) {
		calls.Add(1)
		lastIfNoneMatch = req.Headers["If-None-Match"]
		if failNext {
			return nil, &HTTPError{StatusCode: 503, URL: req.URL, Message: "Service Unavailable"}
		}
		if lastIfNoneMatch == `"etag-1"` {
			return &HTTPResponse{StatusCode: http.StatusNotModified, ETag: `"etag-1"`, NotModified: true}, nil
		}
		return &HTTPResponse{StatusCode: 200, Body: `{"title":"One Piece"}`, ETag: `"etag-1"`}, nil
	}}

	cacheClient := NewCachingHTTPClient(inner, NewMemoryCacheStore(), 60*time.Second)
	cacheClient.Now = func() time.Time { return now }

	req := HTTPRequest{
		SourceID:   "demo",
		Operation:  "details",
		Method:     "GET",
		URL:        "https://api.example.com/manga/1",
		IsReadOnly: true,
		CacheHint:  &CacheHint{TTLSeconds: 60, StaleWhileRevalidateSeconds: 300},
	}

	// 1. Cold miss -> 200
	r1, err := cacheClient.Send(context.Background(), req)
	if err != nil || r1.FromCache || r1.Body != `{"title":"One Piece"}` {
		t.Fatalf("step 1 failed: %+v %v", r1, err)
	}
	// 2. Fresh hit -> 0 network calls
	r2, err := cacheClient.Send(context.Background(), req)
	if err != nil || !r2.FromCache || calls.Load() != 1 {
		t.Fatalf("step 2 expected cache hit with 1 call, got calls=%d resp=%+v err=%v", calls.Load(), r2, err)
	}
	// 3. Expired -> sends If-None-Match, gets 304, reuses body
	now = now.Add(65 * time.Second)
	r3, err := cacheClient.Send(context.Background(), req)
	if err != nil || !r3.NotModified || !r3.FromCache || r3.Body != `{"title":"One Piece"}` || lastIfNoneMatch != `"etag-1"` {
		t.Fatalf("step 3 expected 304 reuse, got resp=%+v inm=%q err=%v", r3, lastIfNoneMatch, err)
	}
	// 4. Expired again + upstream error -> serves stale fallback
	now = now.Add(65 * time.Second)
	failNext = true
	r4, err := cacheClient.Send(context.Background(), req)
	if err != nil || !r4.FromCache || r4.Body != `{"title":"One Piece"}` {
		t.Fatalf("step 4 expected stale fallback, got resp=%+v err=%v", r4, err)
	}
}

func TestChaptersWithOptionsStopWhenEarlyStop(t *testing.T) {
	manifestJSON := `{
		"schemaVersion": 1,
		"id": "paged",
		"name": "Paged",
		"baseUrl": "https://api.example.com",
		"operations": {
			"chapters": {
				"method": "GET",
				"path": "/chapters?page={{page}}",
				"pagination": {
					"enabled": true,
					"maxPages": 10,
					"startPage": 1,
					"hasNextPage": "$.hasNext == true"
				},
				"items": "$.items[*]",
				"map": { "url": "$.url", "name": "$.name" }
			}
		}
	}`
	m, err := ParseBytes([]byte(manifestJSON), nil)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	var pagesFetched atomic.Int32
	src := NewSource(m, optStubHTTPClient{fn: func(_ context.Context, req HTTPRequest) (*HTTPResponse, error) {
		p := pagesFetched.Add(1)
		if p == 1 {
			return &HTTPResponse{StatusCode: 200, Body: `{"hasNext":true,"items":[{"url":"/c/10","name":"Ch 10"},{"url":"/c/9","name":"Ch 9"},{"url":"/c/8","name":"Ch 8"}]}`}, nil
		}
		return &HTTPResponse{StatusCode: 200, Body: `{"hasNext":false,"items":[{"url":"/c/7","name":"Ch 7"}]}`}, nil
	}}, "en")

	var pageCallbacks int
	chs, err := src.ChaptersWithOptions(context.Background(), Manga{URL: "/m/1"}, "en", ChaptersOptions{
		StopWhen: func(c Chapter) bool { return c.URL == "/c/9" },
		OnPage:   func(batch []Chapter) { pageCallbacks++ },
	})
	if err != nil {
		t.Fatalf("ChaptersWithOptions: %v", err)
	}
	if pagesFetched.Load() != 1 {
		t.Fatalf("expected early stop after 1 page, fetched %d", pagesFetched.Load())
	}
	if len(chs) != 1 || chs[0].URL != "/c/10" || pageCallbacks != 1 {
		t.Fatalf("unexpected chapters=%+v callbacks=%d", chs, pageCallbacks)
	}
}

func TestMirrorFailoverAndObserver(t *testing.T) {
	manifestJSON := `{
		"schemaVersion": 1,
		"id": "mirrored",
		"name": "Mirrored",
		"baseUrl": "https://primary.example.com",
		"mirrors": ["https://mirror1.example.com"],
		"operations": {
			"details": {
				"method": "GET",
				"path": "/manga/{{manga.url}}",
				"map": { "url": "$.url", "title": "$.title" }
			}
		}
	}`
	m, err := ParseBytes([]byte(manifestJSON), nil)
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	obs := &recordingObserver{}
	src := NewSource(m, optStubHTTPClient{fn: func(_ context.Context, req HTTPRequest) (*HTTPResponse, error) {
		if strings.HasPrefix(req.URL, "https://primary.example.com") {
			return nil, &WAFError{StatusCode: 403, Provider: "cloudflare", URL: req.URL}
		}
		return &HTTPResponse{StatusCode: 200, Body: `{"url":"/m/1","title":"Recovered"}`}, nil
	}}, "en")
	src.Observer = obs

	manga, err := src.Details(context.Background(), Manga{URL: "1"}, "en")
	if err != nil {
		t.Fatalf("Details with mirror failover failed: %v", err)
	}
	if manga.Title != "Recovered" {
		t.Fatalf("unexpected title: %q", manga.Title)
	}
	if len(obs.mirrorSwaps) != 1 || obs.mirrorSwaps[0] != "https://primary.example.com->https://mirror1.example.com" {
		t.Fatalf("expected mirror switch event, got %+v", obs.mirrorSwaps)
	}
}

func TestDetectWAFPrefixScanLimit(t *testing.T) {
	padding := strings.Repeat("a", wafScanMaxBytes+256)
	bodyAfterLimit := padding + "just a moment..."
	if got := DetectWAF(200, map[string]string{}, bodyAfterLimit); got != "" {
		t.Fatalf("expected WAF marker past 8KB prefix to be ignored, got %q", got)
	}
	bodyWithinLimit := "<html><title>Just a moment...</title></html>"
	if got := DetectWAF(403, map[string]string{}, bodyWithinLimit); got != "cloudflare" {
		t.Fatalf("expected cloudflare within 8KB prefix, got %q", got)
	}
}

func TestDefaultHTTPClientRetryAfterBackoffAnd304(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1"` {
			w.Header().Set("ETag", `"v1"`)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Cache-Control", "public, max-age=120")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	client := NewDefaultHTTPClient(5*time.Second, 100)
	_, err := client.Send(context.Background(), HTTPRequest{Method: "GET", URL: srv.URL})
	if err == nil {
		t.Fatalf("expected 429 error on first request")
	}

	// Second request with If-None-Match should return NotModified=true without error.
	resp, err := client.Send(context.Background(), HTTPRequest{
		Method:  "GET",
		URL:     srv.URL,
		Headers: map[string]string{"If-None-Match": `"v1"`},
	})
	if err != nil {
		t.Fatalf("expected 304 to succeed, got %v", err)
	}
	if !resp.NotModified || resp.ETag != `"v1"` {
		t.Fatalf("expected NotModified=true and ETag v1, got %+v", resp)
	}
}
