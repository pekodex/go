package tools

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	pekodex "github.com/pekodex/go"
)

type SiteProbeResult struct {
	URL          string `json:"url"`
	StatusCode   int    `json:"statusCode"`
	ResponseType string `json:"responseType"`
	Expression   string `json:"expression"`
	MatchCount   int    `json:"matchCount"`
	Samples      []any  `json:"samples"`
}

// ProbeURL fetches a URL and tests a CSS selector (HTML) or JSONPath (JSON).
func ProbeURL(
	ctx context.Context,
	rawURL, expression, responseType, method string,
	extraHeaders map[string]string,
	limit int,
	client pekodex.HTTPClient,
) (*SiteProbeResult, error) {
	normalized := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(normalized, "http://") && !strings.HasPrefix(normalized, "https://") {
		normalized = "https://" + normalized
	}
	if method == "" {
		method = "GET"
	}
	if client == nil {
		client = pekodex.NewDefaultHTTPClient(20*time.Second, 0)
	}
	headers := map[string]string{
		"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	}
	for k, v := range extraHeaders {
		headers[k] = v
	}

	resp, err := client.Send(ctx, pekodex.HTTPRequest{
		Method:  strings.ToUpper(method),
		URL:     normalized,
		Headers: headers,
	})
	if err != nil {
		return nil, err
	}
	return ProbeBody(resp.FinalURL, resp.StatusCode, resp.Body, expression, responseType, limit)
}

// ProbeBody tests a CSS selector or JSONPath against an in-memory response body.
func ProbeBody(rawURL string, statusCode int, body, expression, responseType string, limit int) (*SiteProbeResult, error) {
	if limit < 1 {
		limit = 5
	}
	if limit > 50 {
		limit = 50
	}
	rt := strings.ToLower(strings.TrimSpace(responseType))
	if rt == "" {
		rt = "html"
	}

	if rt == "json" {
		var decoded any
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			return nil, err
		}
		matches := pekodex.EvalJSONPathList(decoded, expression)
		capN := min(limit, len(matches))
		samples := make([]any, capN)
		copy(samples, matches[:capN])
		return &SiteProbeResult{
			URL:          rawURL,
			StatusCode:   statusCode,
			ResponseType: "json",
			Expression:   expression,
			MatchCount:   len(matches),
			Samples:      samples,
		}, nil
	}

	doc, err := pekodex.ParseHTMLDocument(body)
	if err != nil {
		return nil, err
	}
	vals := pekodex.ExtractHTMLValues(doc.Selection, expression)
	capN := min(limit, len(vals))
	samples := make([]any, capN)
	for i := 0; i < capN; i++ {
		samples[i] = vals[i]
	}
	return &SiteProbeResult{
		URL:          rawURL,
		StatusCode:   statusCode,
		ResponseType: "html",
		Expression:   expression,
		MatchCount:   len(vals),
		Samples:      samples,
	}, nil
}
