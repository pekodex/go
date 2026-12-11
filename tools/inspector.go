package tools

import (
	"context"
	"errors"
	"math"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	pekodex "github.com/pekodex/go"
)

type SiteInspectionReport struct {
	RequestedURL         string           `json:"requestedUrl"`
	FinalURL             string           `json:"finalUrl"`
	StatusCode           int              `json:"statusCode"`
	ContentType          string           `json:"contentType"`
	WAFDetected          bool             `json:"wafDetected"`
	WAFProvider          string           `json:"wafProvider,omitempty"`
	Title                string           `json:"title,omitempty"`
	HTMLLang             string           `json:"htmlLang,omitempty"`
	DetectedTheme        string           `json:"detectedTheme,omitempty"`
	RecommendedPreset    string           `json:"recommendedPreset,omitempty"`
	ThemeConfidence      float64          `json:"themeConfidence"`
	ThemeSignals         []string         `json:"themeSignals"`
	EmbeddedDataSignals  []string         `json:"embeddedDataSignals"`
	DiscoveredAPIPaths   []string         `json:"discoveredApiPaths"`
	RepeatingContainers  []map[string]any `json:"repeatingContainers"`
	PaginationCandidates []map[string]any `json:"paginationCandidates"`
}

var (
	apiPathRe    = regexp.MustCompile(`['"]((?:https?://[^'"\s]+)?/(?:api|wp-json|ajax|v1|v2)/[a-zA-Z0-9_\-/.]+)['"]`)
	digitsOnlyRe = regexp.MustCompile(`^\d+$`)
	whitespaceRe = regexp.MustCompile(`\s+`)
)

// InspectSite fetches url and analyzes WAF, CMS theme, embedded JSON, APIs, and DOM structure.
func InspectSite(ctx context.Context, rawURL string, client pekodex.HTTPClient, extraHeaders map[string]string) (*SiteInspectionReport, error) {
	normalized := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(normalized, "http://") && !strings.HasPrefix(normalized, "https://") {
		normalized = "https://" + normalized
	}
	if client == nil {
		client = pekodex.NewDefaultHTTPClient(20*time.Second, 0)
	}
	headers := map[string]string{
		"Accept":     "text/html,application/xhtml+xml,application/json;q=0.9,*/*;q=0.8",
		"User-Agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36",
	}
	for k, v := range extraHeaders {
		headers[k] = v
	}

	resp, err := client.Send(ctx, pekodex.HTTPRequest{
		Method:  "GET",
		URL:     normalized,
		Headers: headers,
	})
	if err != nil {
		var wafErr *pekodex.WAFError
		if errors.As(err, &wafErr) {
			return &SiteInspectionReport{
				RequestedURL:         normalized,
				FinalURL:             wafErr.URL,
				StatusCode:           wafErr.StatusCode,
				ContentType:          "text/html",
				WAFDetected:          true,
				WAFProvider:          wafErr.Provider,
				ThemeSignals:         []string{},
				EmbeddedDataSignals:  []string{},
				DiscoveredAPIPaths:   []string{},
				RepeatingContainers:  []map[string]any{},
				PaginationCandidates: []map[string]any{},
			}, nil
		}
		return nil, err
	}

	return AnalyzeHTML(normalized, resp.FinalURL, resp.StatusCode, resp.Headers, resp.Body), nil
}

// AnalyzeHTML runs pure offline analysis of an HTML/HTTP response body.
func AnalyzeHTML(requestedURL, finalURL string, statusCode int, headers map[string]string, body string) *SiteInspectionReport {
	ct := headers["content-type"]
	if ct == "" {
		ct = headers["Content-Type"]
	}
	if provider := pekodex.DetectWAF(statusCode, headers, body); provider != "" {
		return &SiteInspectionReport{
			RequestedURL:         requestedURL,
			FinalURL:             finalURL,
			StatusCode:           statusCode,
			ContentType:          ct,
			WAFDetected:          true,
			WAFProvider:          provider,
			ThemeSignals:         []string{},
			EmbeddedDataSignals:  []string{},
			DiscoveredAPIPaths:   []string{},
			RepeatingContainers:  []map[string]any{},
			PaginationCandidates: []map[string]any{},
		}
	}

	doc, _ := goquery.NewDocumentFromReader(strings.NewReader(body))
	// steward:allow-pekodex.waf-no-full-body-lowercase (theme fingerprinting tool, not WAF detection)
	lower := strings.ToLower(body)
	title := ""
	htmlLang := ""
	if doc != nil {
		title = strings.TrimSpace(doc.Find("title").First().Text())
		htmlLang, _ = doc.Find("html").First().Attr("lang")
		htmlLang = strings.TrimSpace(htmlLang)
	}

	theme, preset, confidence, signals := fingerprintTheme(doc, lower)
	embedded := detectEmbeddedData(doc, body)
	apis := discoverAPIPaths(body)
	containers := findRepeatingContainers(doc)
	pagination := findPaginationCandidates(doc)

	return &SiteInspectionReport{
		RequestedURL:         requestedURL,
		FinalURL:             finalURL,
		StatusCode:           statusCode,
		ContentType:          ct,
		WAFDetected:          false,
		Title:                title,
		HTMLLang:             htmlLang,
		DetectedTheme:        theme,
		RecommendedPreset:    preset,
		ThemeConfidence:      confidence,
		ThemeSignals:         signals,
		EmbeddedDataSignals:  embedded,
		DiscoveredAPIPaths:   apis,
		RepeatingContainers:  containers,
		PaginationCandidates: pagination,
	}
}

func fingerprintTheme(doc *goquery.Document, lower string) (string, string, float64, []string) {
	scores := map[string][]string{
		"madara":        {},
		"mangathemesia": {},
		"zeistmanga":    {},
		"keyoapp":       {},
	}

	if strings.Contains(lower, "wp-manga") {
		scores["madara"] = append(scores["madara"], "wp-manga marker")
	}
	if doc != nil && doc.Find("div.page-item-detail, div.c-tabs-item__content").Length() > 0 {
		scores["madara"] = append(scores["madara"], "madara card selector")
	}
	if strings.Contains(lower, "madara-core") || strings.Contains(lower, "themes/madara") {
		scores["madara"] = append(scores["madara"], "madara theme asset")
	}
	if doc != nil && doc.Find("li.wp-manga-chapter").Length() > 0 {
		scores["madara"] = append(scores["madara"], "li.wp-manga-chapter")
	}

	if doc != nil && doc.Find("div.listupd div.bs div.bsx").Length() > 0 {
		scores["mangathemesia"] = append(scores["mangathemesia"], "div.listupd div.bs div.bsx")
	}
	if doc != nil && doc.Find("div#chapterlist, div#readerarea").Length() > 0 {
		scores["mangathemesia"] = append(scores["mangathemesia"], "#chapterlist/#readerarea")
	}
	if strings.Contains(lower, "themesia") || strings.Contains(lower, "ts_reader") {
		scores["mangathemesia"] = append(scores["mangathemesia"], "themesia/ts_reader script")
	}

	if strings.Contains(lower, "feeds/posts/default") && strings.Contains(lower, "blogger") {
		scores["zeistmanga"] = append(scores["zeistmanga"], "blogger feeds/posts/default")
	}
	if strings.Contains(lower, "zeistmanga") {
		scores["zeistmanga"] = append(scores["zeistmanga"], "zeistmanga marker")
	}

	if strings.Contains(lower, "cdn.keyoapp.com") || strings.Contains(lower, "keyoapp") {
		scores["keyoapp"] = append(scores["keyoapp"], "keyoapp marker")
	}

	bestTheme := ""
	bestSignals := []string{}
	for _, k := range []string{"madara", "mangathemesia", "zeistmanga", "keyoapp"} {
		if len(scores[k]) > len(bestSignals) {
			bestTheme = k
			bestSignals = scores[k]
		}
	}
	if bestTheme == "" || len(bestSignals) == 0 {
		return "", "", 0, []string{}
	}

	preset := ""
	switch bestTheme {
	case "madara":
		preset = "presets/madara.json"
	case "mangathemesia":
		preset = "presets/mangathemesia.json"
	}
	conf := math.Min(1.0, math.Max(0.35, float64(len(bestSignals))/3.0))
	conf = math.Round(conf*100) / 100
	return bestTheme, preset, conf, bestSignals
}

func detectEmbeddedData(doc *goquery.Document, body string) []string {
	out := []string{}
	if doc != nil && doc.Find("script#__NEXT_DATA__").Length() > 0 {
		out = append(out, "next.js:__NEXT_DATA__")
	}
	if strings.Contains(body, "window.__NUXT__") || strings.Contains(body, "__NUXT_DATA__") {
		out = append(out, "nuxt:__NUXT__")
	}
	if strings.Contains(body, "ts_reader.run(") {
		out = append(out, "mangathemesia:ts_reader.run")
	}
	if doc != nil && doc.Find(`script[type="application/ld+json"]`).Length() > 0 {
		out = append(out, "json-ld")
	}
	return out
}

func discoverAPIPaths(body string) []string {
	matches := apiPathRe.FindAllStringSubmatch(body, -1)
	seen := map[string]bool{}
	out := []string{}
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		cand := m[1]
		if len(cand) <= 120 && !seen[cand] {
			seen[cand] = true
			out = append(out, cand)
			if len(out) >= 12 {
				break
			}
		}
	}
	return out
}

func findRepeatingContainers(doc *goquery.Document) []map[string]any {
	if doc == nil {
		return []map[string]any{}
	}
	type bucket struct {
		selector string
		count    int
		first    *goquery.Selection
	}
	buckets := map[string]*bucket{}
	doc.Find("div, article, li").Each(func(_ int, s *goquery.Selection) {
		classAttr, _ := s.Attr("class")
		rawClasses := strings.Fields(classAttr)
		var classes []string
		for _, c := range rawClasses {
			if c != "" && !digitsOnlyRe.MatchString(c) {
				classes = append(classes, c)
				if len(classes) == 2 {
					break
				}
			}
		}
		if len(classes) == 0 || s.Find("a[href]").Length() == 0 {
			return
		}
		tag := goquery.NodeName(s)
		key := tag + "." + strings.Join(classes, ".")
		b, exists := buckets[key]
		if !exists {
			buckets[key] = &bucket{selector: key, count: 1, first: s}
		} else {
			b.count++
		}
	})

	var ranked []*bucket
	for _, b := range buckets {
		if b.count >= 3 {
			ranked = append(ranked, b)
		}
	}
	sort.Slice(ranked, func(i, j int) bool {
		if ranked[i].count != ranked[j].count {
			return ranked[i].count > ranked[j].count
		}
		return ranked[i].selector < ranked[j].selector
	})

	out := []map[string]any{}
	for i, b := range ranked {
		if i >= 8 {
			break
		}
		link := b.first.Find("a[href]").First()
		href, _ := link.Attr("href")
		text := compactText(link.Text())
		if text == "" {
			text = compactText(b.first.Text())
		}
		out = append(out, map[string]any{
			"selector":   b.selector,
			"count":      b.count,
			"hasImage":   b.first.Find("img").Length() > 0,
			"sampleHref": href,
			"sampleText": text,
		})
	}
	return out
}

func findPaginationCandidates(doc *goquery.Document) []map[string]any {
	if doc == nil {
		return []map[string]any{}
	}
	selectors := []string{
		"a.nextpostslink",
		"a.next",
		`a[rel="next"]`,
		"a.r",
		"div.nav-previous a",
		"li.next a",
		".pagination a",
	}
	out := []map[string]any{}
	for _, sel := range selectors {
		el := doc.Find(sel).First()
		if el.Length() == 0 {
			continue
		}
		href, _ := el.Attr("href")
		out = append(out, map[string]any{
			"selector": sel,
			"href":     href,
			"text":     compactText(el.Text()),
		})
	}
	return out
}

func compactText(raw string) string {
	s := strings.TrimSpace(whitespaceRe.ReplaceAllString(raw, " "))
	if len(s) > 80 {
		return s[:77] + "..."
	}
	return s
}
