package pekodex

import (
	"context"
	"net/http"
	"sync"
	"time"
)

// SingleflightHTTPClient wraps an HTTPClient and coalesces concurrent identical
// read-only requests using HTTPRequest.CanonicalCacheKey().
type SingleflightHTTPClient struct {
	Inner HTTPClient

	mu       sync.Mutex
	inflight map[string]*inflightCall
}

type inflightCall struct {
	done chan struct{}
	resp *HTTPResponse
	err  error
}

// NewSingleflightHTTPClient creates a singleflight-coalescing HTTPClient wrapper.
func NewSingleflightHTTPClient(inner HTTPClient) *SingleflightHTTPClient {
	return &SingleflightHTTPClient{
		Inner:    inner,
		inflight: map[string]*inflightCall{},
	}
}

func (c *SingleflightHTTPClient) Send(ctx context.Context, req HTTPRequest) (*HTTPResponse, error) {
	if !req.EffectiveReadOnly() {
		return c.Inner.Send(ctx, req)
	}

	key := req.CanonicalCacheKey()
	c.mu.Lock()
	if c.inflight == nil {
		c.inflight = map[string]*inflightCall{}
	}
	if call, ok := c.inflight[key]; ok {
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-call.done:
			return cloneHTTPResponse(call.resp), call.err
		}
	}
	call := &inflightCall{done: make(chan struct{})}
	c.inflight[key] = call
	c.mu.Unlock()

	resp, err := c.Inner.Send(ctx, req)
	call.resp = resp
	call.err = err
	close(call.done)

	c.mu.Lock()
	delete(c.inflight, key)
	c.mu.Unlock()

	return cloneHTTPResponse(resp), err
}

// CachedEntry stores an HTTPResponse together with expiration timestamps.
type CachedEntry struct {
	Response   *HTTPResponse
	ExpiresAt  time.Time
	StaleUntil time.Time
}

// CacheStore abstracts persistent or in-memory caching for CachingHTTPClient.
type CacheStore interface {
	Get(ctx context.Context, key string) (*CachedEntry, bool)
	Set(ctx context.Context, key string, entry CachedEntry)
}

// MemoryCacheStore is a thread-safe in-memory CacheStore implementation.
type MemoryCacheStore struct {
	mu      sync.RWMutex
	entries map[string]CachedEntry
}

func NewMemoryCacheStore() *MemoryCacheStore {
	return &MemoryCacheStore{entries: map[string]CachedEntry{}}
}

func (m *MemoryCacheStore) Get(_ context.Context, key string) (*CachedEntry, bool) {
	m.mu.RLock()
	e, ok := m.entries[key]
	m.mu.RUnlock()
	if !ok {
		return nil, false
	}
	return &e, true
}

func (m *MemoryCacheStore) Set(_ context.Context, key string, entry CachedEntry) {
	m.mu.Lock()
	if m.entries == nil {
		m.entries = map[string]CachedEntry{}
	}
	m.entries[key] = entry
	m.mu.Unlock()
}

// CachingHTTPClient wraps an HTTPClient with CacheHint-aware caching,
// conditional ETag/Last-Modified 304 revalidation, and stale-on-error fallback.
type CachingHTTPClient struct {
	Inner      HTTPClient
	Store      CacheStore
	DefaultTTL time.Duration
	Now        func() time.Time
}

func NewCachingHTTPClient(inner HTTPClient, store CacheStore, defaultTTL time.Duration) *CachingHTTPClient {
	if store == nil {
		store = NewMemoryCacheStore()
	}
	if defaultTTL <= 0 {
		defaultTTL = 5 * time.Minute
	}
	return &CachingHTTPClient{
		Inner:      inner,
		Store:      store,
		DefaultTTL: defaultTTL,
		Now:        time.Now,
	}
}

func (c *CachingHTTPClient) Send(ctx context.Context, req HTTPRequest) (*HTTPResponse, error) {
	if !req.EffectiveReadOnly() {
		return c.Inner.Send(ctx, req)
	}

	nowFn := c.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	key := req.CanonicalCacheKey()

	var stale *CachedEntry
	if entry, ok := c.Store.Get(ctx, key); ok && entry.Response != nil {
		if now.Before(entry.ExpiresAt) {
			hit := cloneHTTPResponse(entry.Response)
			hit.FromCache = true
			return hit, nil
		}
		if entry.StaleUntil.IsZero() || now.Before(entry.StaleUntil) {
			stale = entry
		}
	}

	outReq := req
	if stale != nil && stale.Response != nil {
		if stale.Response.ETag != "" || stale.Response.LastModified != "" {
			headers := make(map[string]string, len(req.Headers)+2)
			for k, v := range req.Headers {
				headers[k] = v
			}
			if stale.Response.ETag != "" {
				headers["If-None-Match"] = stale.Response.ETag
			}
			if stale.Response.LastModified != "" {
				headers["If-Modified-Since"] = stale.Response.LastModified
			}
			outReq.Headers = headers
		}
	}

	resp, err := c.Inner.Send(ctx, outReq)
	if err != nil {
		if stale != nil && stale.Response != nil {
			fallback := cloneHTTPResponse(stale.Response)
			fallback.FromCache = true
			return fallback, nil
		}
		return nil, err
	}

	ttl, swr := c.resolveTTLs(req, resp)
	if resp.StatusCode == http.StatusNotModified || resp.NotModified {
		if stale != nil && stale.Response != nil {
			reused := cloneHTTPResponse(stale.Response)
			if resp.ETag != "" {
				reused.ETag = resp.ETag
			}
			if resp.LastModified != "" {
				reused.LastModified = resp.LastModified
			}
			reused.FromCache = true
			reused.NotModified = true
			c.storeEntry(ctx, key, reused, now, ttl, swr)
			return reused, nil
		}
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 && ttl > 0 {
		c.storeEntry(ctx, key, resp, now, ttl, swr)
	}
	return resp, nil
}

func (c *CachingHTTPClient) resolveTTLs(req HTTPRequest, resp *HTTPResponse) (time.Duration, time.Duration) {
	ttl := c.DefaultTTL
	var swr time.Duration
	if req.CacheHint != nil {
		if req.CacheHint.TTLSeconds > 0 {
			ttl = time.Duration(req.CacheHint.TTLSeconds) * time.Second
		}
		if req.CacheHint.StaleWhileRevalidateSeconds > 0 {
			swr = time.Duration(req.CacheHint.StaleWhileRevalidateSeconds) * time.Second
		}
	}
	if resp != nil && resp.CacheControlMaxAge > 0 {
		headerTTL := time.Duration(resp.CacheControlMaxAge) * time.Second
		if req.CacheHint == nil || req.CacheHint.TTLSeconds <= 0 || headerTTL < ttl {
			ttl = headerTTL
		}
	}
	return ttl, swr
}

func (c *CachingHTTPClient) storeEntry(ctx context.Context, key string, resp *HTTPResponse, now time.Time, ttl, swr time.Duration) {
	expiresAt := now.Add(ttl)
	staleUntil := expiresAt.Add(swr)
	if swr == 0 {
		staleUntil = expiresAt.Add(ttl)
	}
	c.Store.Set(ctx, key, CachedEntry{
		Response:   cloneHTTPResponse(resp),
		ExpiresAt:  expiresAt,
		StaleUntil: staleUntil,
	})
}

func cloneHTTPResponse(resp *HTTPResponse) *HTTPResponse {
	if resp == nil {
		return nil
	}
	cp := *resp
	if resp.Headers != nil {
		cp.Headers = make(map[string]string, len(resp.Headers))
		for k, v := range resp.Headers {
			cp.Headers[k] = v
		}
	}
	return &cp
}
