package pekodex

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
)

// Source executes declarative scraping operations defined in a SourceManifest.
type Source struct {
	Manifest           *SourceManifest
	HTTPClient         HTTPClient
	DefaultLanguage    string
	DefaultPreferences map[string]any
	Observer           Observer
}

// ChaptersOptions configures incremental chapter pagination and filtering.
type ChaptersOptions struct {
	ScanlatorBlacklist []string
	// StopWhen halts pagination as soon as a chapter matches (e.g. already stored locally).
	// The matching chapter itself is not appended to the returned slice.
	StopWhen func(Chapter) bool
	// MaxPages overrides the manifest pagination.maxPages when > 0.
	MaxPages int
	// OnPage is invoked after each fetched page with the newly added chapters on that page.
	OnPage func([]Chapter)
}

type parsedResponseBody struct {
	isHTML   bool
	htmlDoc  *goquery.Document
	jsonData any
}

func parseResponseBody(responseType, body string) (*parsedResponseBody, error) {
	if responseType == "html" {
		doc, err := ParseHTMLDocument(body)
		if err != nil {
			return nil, &ExtractionError{Message: "failed to parse HTML", Cause: err}
		}
		return &parsedResponseBody{isHTML: true, htmlDoc: doc}, nil
	}
	var decoded any
	if err := json.Unmarshal([]byte(body), &decoded); err != nil {
		return nil, &ExtractionError{Message: "expected JSON response: " + err.Error(), Cause: err}
	}
	return &parsedResponseBody{isHTML: false, jsonData: decoded}, nil
}

// NewSource creates a Source with an optional custom HTTPClient.
func NewSource(manifest *SourceManifest, client HTTPClient, defaultLang string) *Source {
	if client == nil {
		client = NewDefaultHTTPClient(
			time.Duration(manifest.HTTP.TimeoutSeconds)*time.Second,
			manifest.HTTP.RateLimitPerSecond,
		)
	}
	return &Source{
		Manifest:           manifest,
		HTTPClient:         client,
		DefaultLanguage:    defaultLang,
		DefaultPreferences: map[string]any{},
	}
}

func (s *Source) ID() string      { return s.Manifest.ID }
func (s *Source) Name() string    { return s.Manifest.Name }
func (s *Source) BaseURL() string { return s.Manifest.BaseURL }

func (s *Source) Popular(ctx context.Context, page int, language string) (*MangasPage, error) {
	if page <= 0 {
		page = 1
	}
	return s.runMangaListOp(ctx, "popular", "", SearchOptions{Page: page, Language: language})
}

func (s *Source) Latest(ctx context.Context, page int, language string) (*MangasPage, error) {
	if page <= 0 {
		page = 1
	}
	return s.runMangaListOp(ctx, "latest", "", SearchOptions{Page: page, Language: language})
}

func (s *Source) Search(ctx context.Context, query string, opts SearchOptions) (*MangasPage, error) {
	if opts.Page <= 0 {
		opts.Page = 1
	}
	return s.runMangaListOp(ctx, "search", query, opts)
}

func (s *Source) Details(ctx context.Context, manga Manga, language string) (Manga, error) {
	op, err := s.requireOp("details")
	if err != nil {
		return Manga{}, err
	}
	lang := s.resolveLanguage(language, manga.Language)
	evalCtx := s.baseContext(lang, nil, map[string]any{"manga": manga.ToContextMap()})

	resp, reqOrigin, err := s.executeRequestWithOrigin(ctx, "details", lang, op, evalCtx)
	if err != nil {
		return Manga{}, err
	}
	parsed, err := parseResponseBody(op.ResponseType, resp.Body)
	if err != nil {
		return Manga{}, err
	}
	extracted := s.extractSingleObjectParsed(op, parsed, evalCtx, reqOrigin)
	if extracted == nil {
		return Manga{}, &ExtractionError{Message: fmt.Sprintf("details extraction returned empty result for %q", manga.URL)}
	}
	return s.buildManga(extracted, lang, &manga), nil
}

// Chapters fetches chapters for manga, running any `ensure` steps and automatic `pagination`.
func (s *Source) Chapters(ctx context.Context, manga Manga, language string, scanlatorBlacklist []string) ([]Chapter, error) {
	return s.ChaptersWithOptions(ctx, manga, language, ChaptersOptions{
		ScanlatorBlacklist: scanlatorBlacklist,
	})
}

// ChaptersWithOptions fetches chapters with optional early-stop (StopWhen),
// MaxPages override, and per-page callback (OnPage).
func (s *Source) ChaptersWithOptions(ctx context.Context, manga Manga, language string, opts ChaptersOptions) ([]Chapter, error) {
	op, err := s.requireOp("chapters")
	if err != nil {
		return nil, err
	}
	lang := s.resolveLanguage(language, manga.Language)
	resolvedManga := manga

	for _, step := range op.Ensure {
		checkCtx := s.baseContext(lang, nil, map[string]any{"manga": resolvedManga.ToContextMap()})
		existing := LookupPath(checkCtx, step.IfMissing)
		if isBlank(existing) && step.Run == "details" {
			updated, err := s.Details(ctx, resolvedManga, lang)
			if err != nil {
				return nil, err
			}
			resolvedManga = updated
		}
	}

	blacklist := map[string]bool{}
	for _, b := range opts.ScanlatorBlacklist {
		if t := strings.ToLower(strings.TrimSpace(b)); t != "" {
			blacklist[t] = true
		}
	}

	pag := op.Pagination
	maxPages := 1
	page := 1
	if pag != nil && pag.Enabled {
		maxPages = pag.MaxPages
		if maxPages < 1 {
			maxPages = 1
		}
		if maxPages > 200 {
			maxPages = 200
		}
		page = pag.StartPage
	}
	if opts.MaxPages > 0 && (maxPages == 1 || opts.MaxPages < maxPages) {
		maxPages = opts.MaxPages
		if maxPages > 200 {
			maxPages = 200
		}
	}

	var nextURL string
	seenURLs := map[string]bool{}
	var result []Chapter

	for fetched := 0; fetched < maxPages; fetched++ {
		offset := 0
		if pag != nil && pag.PageSize > 0 {
			offset = (page - pag.StartPage) * pag.PageSize
		}
		evalCtx := s.baseContext(lang, nil, map[string]any{
			"manga":   resolvedManga.ToContextMap(),
			"page":    page,
			"offset":  offset,
			"nextUrl": nextURL,
		})

		var resp *HTTPResponse
		var reqOrigin string
		if nextURL != "" {
			resp, reqOrigin, err = s.executeRequestToURLWithOrigin(ctx, "chapters", lang, op, nextURL, evalCtx)
		} else {
			resp, reqOrigin, err = s.executeRequestWithOrigin(ctx, "chapters", lang, op, evalCtx)
		}
		if err != nil {
			return nil, err
		}

		parsed, err := parseResponseBody(op.ResponseType, resp.Body)
		if err != nil {
			return nil, err
		}
		rawItems := s.extractItemListParsed(op, parsed, evalCtx, reqOrigin)

		pageItems := make([]Chapter, 0, len(rawItems))
		stoppedEarly := false
		for _, fields := range rawItems {
			ch, ok := s.buildChapter(fields, lang)
			if !ok {
				continue
			}
			if seenURLs[ch.URL] {
				continue
			}
			seenURLs[ch.URL] = true
			if len(blacklist) > 0 && ch.Scanlator != "" && blacklist[strings.ToLower(strings.TrimSpace(ch.Scanlator))] {
				continue
			}
			if opts.StopWhen != nil && opts.StopWhen(ch) {
				stoppedEarly = true
				break
			}
			result = append(result, ch)
			pageItems = append(pageItems, ch)
		}
		if opts.OnPage != nil && len(pageItems) > 0 {
			opts.OnPage(pageItems)
		}
		if stoppedEarly {
			break
		}

		if pag == nil || !pag.Enabled {
			break
		}
		if len(rawItems) == 0 || len(pageItems) == 0 {
			break
		}

		nextLink, hasLinkRule := s.resolveNextPageURLParsed(pag, parsed, reqOrigin)
		if hasLinkRule {
			if nextLink == "" || nextLink == nextURL {
				break
			}
			nextURL = nextLink
			page++
			continue
		}

		if !s.evalPaginationHasNextParsed(op, pag, parsed, evalCtx) {
			break
		}
		page++
	}

	if op.ReverseItems {
		slices.Reverse(result)
	}
	return result, nil
}

func (s *Source) Pages(ctx context.Context, chapter Chapter, language string) ([]Page, error) {
	op, err := s.requireOp("pages")
	if err != nil {
		return nil, err
	}
	lang := s.resolveLanguage(language, chapter.Language)

	pag := op.Pagination
	maxPages := 1
	page := 1
	if pag != nil && pag.Enabled {
		maxPages = pag.MaxPages
		if maxPages < 1 {
			maxPages = 1
		}
		if maxPages > 200 {
			maxPages = 200
		}
		page = pag.StartPage
	}

	var nextURL string
	visitedReqURLs := map[string]bool{}
	seenImages := map[string]bool{}
	var pages []Page
	var lastEvalCtx map[string]any

	for fetched := 0; fetched < maxPages; fetched++ {
		offset := 0
		if pag != nil && pag.PageSize > 0 {
			offset = (page - pag.StartPage) * pag.PageSize
		}
		evalCtx := s.baseContext(lang, nil, map[string]any{
			"chapter": chapter.ToContextMap(),
			"page":    page,
			"offset":  offset,
			"nextUrl": nextURL,
		})
		lastEvalCtx = evalCtx

		var resp *HTTPResponse
		var reqOrigin string
		var reqURL string
		if nextURL != "" {
			reqURL = nextURL
			resp, reqOrigin, err = s.executeRequestToURLWithOrigin(ctx, "pages", lang, op, nextURL, evalCtx)
		} else {
			reqURL, err = s.buildURL(op.Path, op.Query, evalCtx)
			if err != nil {
				return nil, err
			}
			resp, reqOrigin, err = s.executeRequestToURLWithOrigin(ctx, "pages", lang, op, reqURL, evalCtx)
		}
		if err != nil {
			return nil, err
		}
		visitedReqURLs[reqURL] = true

		parsed, err := parseResponseBody(op.ResponseType, resp.Body)
		if err != nil {
			return nil, err
		}
		rawItems := s.extractItemListParsed(op, parsed, evalCtx, reqOrigin)

		addedThisPage := 0
		for _, fields := range rawItems {
			imgURL := strings.TrimSpace(toString(fields["imageUrl"]))
			if imgURL == "" || seenImages[imgURL] {
				continue
			}
			seenImages[imgURL] = true
			pages = append(pages, Page{
				Index:    len(pages),
				ImageURL: imgURL,
				Headers:  s.ImageHeadersFor(imgURL),
			})
			addedThisPage++
		}

		if pag == nil || !pag.Enabled {
			break
		}
		if len(rawItems) == 0 || addedThisPage == 0 {
			break
		}

		nextLink, hasLinkRule := s.resolveNextPageURLParsed(pag, parsed, reqOrigin)
		if hasLinkRule {
			if nextLink == "" || nextLink == nextURL || visitedReqURLs[nextLink] {
				break
			}
			nextURL = nextLink
			page++
			continue
		}

		if !s.evalPaginationHasNextParsed(op, pag, parsed, evalCtx) {
			break
		}
		page++
	}

	if op.ReverseItems {
		slices.Reverse(pages)
		for i := range pages {
			pages[i].Index = i
		}
	}

	if op.AfterFireAndForget != nil && lastEvalCtx != nil {
		go s.fireAndForget(op.AfterFireAndForget, lastEvalCtx)
	}
	return pages, nil
}

// ImageHeadersFor returns all manifest image headers matching the host of imageURL.
func (s *Source) ImageHeadersFor(imageURL string) map[string]string {
	u, _ := url.Parse(imageURL)
	host := ""
	if u != nil {
		host = u.Hostname()
	}
	headers := map[string]string{}
	for _, rule := range s.Manifest.ImageHeaders {
		if rule.MatchesHost(host) {
			for k, v := range rule.Headers {
				headers[k] = v
			}
		}
	}
	return headers
}

func (s *Source) MangaWebURL(manga Manga) string {
	if s.Manifest.WebURLs.Manga == "" {
		return ""
	}
	ctx := s.baseContext(s.resolveLanguage(manga.Language, ""), nil, map[string]any{"manga": manga.ToContextMap()})
	return strings.TrimSpace(toString(RenderTemplate(s.Manifest.WebURLs.Manga, ctx, nil)))
}

func (s *Source) ChapterWebURL(chapter Chapter) string {
	if s.Manifest.WebURLs.Chapter == "" {
		return ""
	}
	ctx := s.baseContext(s.resolveLanguage(chapter.Language, ""), nil, map[string]any{"chapter": chapter.ToContextMap()})
	return strings.TrimSpace(toString(RenderTemplate(s.Manifest.WebURLs.Chapter, ctx, nil)))
}

func (s *Source) runMangaListOp(ctx context.Context, opName, query string, opts SearchOptions) (*MangasPage, error) {
	op, err := s.requireOp(opName)
	if err != nil {
		return nil, err
	}
	extraVars := map[string]any{}
	if op.DelegateTo != "" {
		for k, v := range op.OverrideVars {
			extraVars[k] = v
		}
		op, err = s.requireOp(op.DelegateTo)
		if err != nil {
			return nil, err
		}
	}

	lang := s.resolveLanguage(opts.Language, "")
	filtersMap := s.buildFiltersContext(opts)

	extra := map[string]any{
		"page":      opts.Page,
		"cursor":    opts.Cursor,
		"query":     query,
		"sortBy":    opts.SortBy,
		"sortOrder": opts.SortOrder,
		"filters":   filtersMap,
	}
	for k, v := range extraVars {
		extra[k] = v
	}

	evalCtx := s.baseContext(lang, opts.Preferences, extra)
	resp, reqOrigin, err := s.executeRequestWithOrigin(ctx, opName, lang, op, evalCtx)
	if err != nil {
		return nil, err
	}
	parsed, err := parseResponseBody(op.ResponseType, resp.Body)
	if err != nil {
		return nil, err
	}
	rawItems := s.extractItemListParsed(op, parsed, evalCtx, reqOrigin)

	mangas := make([]Manga, 0, len(rawItems))
	for _, fields := range rawItems {
		u := strings.TrimSpace(toString(fields["url"]))
		t := strings.TrimSpace(toString(fields["title"]))
		if u == "" || t == "" {
			continue
		}
		mangas = append(mangas, s.buildManga(fields, lang, nil))
	}
	if op.ReverseItems {
		slices.Reverse(mangas)
	}

	return &MangasPage{
		Items:       mangas,
		HasNextPage: s.evalHasNextPageParsed(op, parsed, evalCtx),
		Page:        opts.Page,
		NextCursor:  s.extractNextCursorParsed(op, parsed),
	}, nil
}

func (s *Source) buildFiltersContext(opts SearchOptions) map[string]any {
	m := map[string]any{}
	for _, f := range s.Manifest.Filters {
		if f.DefaultValue != nil {
			m[f.ID] = f.DefaultValue
		}
	}
	for k, v := range opts.Selects {
		m[k] = v
	}
	for k, v := range opts.Flags {
		m[k] = v
	}
	m["includedTags"] = opts.IncludedTags
	m["excludedTags"] = opts.ExcludedTags
	return m
}

func (s *Source) baseContext(language string, prefs map[string]any, extra map[string]any) map[string]any {
	mergedPrefs := map[string]any{}
	for k, v := range s.Manifest.Defaults {
		mergedPrefs[k] = v
	}
	for k, v := range s.DefaultPreferences {
		mergedPrefs[k] = v
	}
	for k, v := range prefs {
		mergedPrefs[k] = v
	}
	ctx := map[string]any{
		"baseUrl":  s.Manifest.BaseURL,
		"lang":     language,
		"siteLang": s.Manifest.ResolveSiteLanguages(language),
		"prefs":    mergedPrefs,
	}
	for k, v := range extra {
		ctx[k] = v
	}
	return ctx
}

func (s *Source) resolveLanguage(primary, secondary string) string {
	if t := strings.TrimSpace(primary); t != "" {
		return t
	}
	if t := strings.TrimSpace(secondary); t != "" {
		return t
	}
	if t := strings.TrimSpace(s.DefaultLanguage); t != "" {
		return t
	}
	if len(s.Manifest.Languages) > 0 {
		return s.Manifest.Languages[0]
	}
	return "en"
}

func (s *Source) requireOp(name string) (*OperationSpec, error) {
	op, ok := s.Manifest.Operations[name]
	if !ok || op == nil {
		return nil, &OperationNotSupportedError{SourceID: s.Manifest.ID, Operation: name}
	}
	return op, nil
}

func (s *Source) executeRequestWithOrigin(ctx context.Context, opName, lang string, op *OperationSpec, evalCtx map[string]any) (*HTTPResponse, string, error) {
	targetURL, err := s.buildURL(op.Path, op.Query, evalCtx)
	if err != nil {
		return nil, s.Manifest.BaseURL, err
	}
	return s.sendOpRequestWithMirrors(ctx, opName, lang, op, targetURL, evalCtx)
}

func (s *Source) executeRequestToURLWithOrigin(ctx context.Context, opName, lang string, op *OperationSpec, targetURL string, evalCtx map[string]any) (*HTTPResponse, string, error) {
	full := targetURL
	if !strings.HasPrefix(full, "http://") && !strings.HasPrefix(full, "https://") {
		if !strings.HasPrefix(full, "/") {
			full = "/" + full
		}
		full = s.Manifest.BaseURL + full
	}
	return s.sendOpRequestWithMirrors(ctx, opName, lang, op, full, evalCtx)
}

func requestOrigin(rawURL, fallback string) string {
	u, err := url.Parse(rawURL)
	if err == nil && u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return fallback
}

func (s *Source) sendOpRequestWithMirrors(ctx context.Context, opName, lang string, op *OperationSpec, targetURL string, evalCtx map[string]any) (*HTTPResponse, string, error) {
	resp, err := s.sendOpRequest(ctx, opName, lang, op, targetURL, evalCtx)
	if err == nil || len(s.Manifest.Mirrors) == 0 || !isMirrorFailoverEligible(err) {
		return resp, requestOrigin(targetURL, s.Manifest.BaseURL), err
	}
	primaryBase := strings.TrimRight(s.Manifest.BaseURL, "/")
	if primaryBase == "" || !strings.HasPrefix(targetURL, primaryBase) {
		return nil, requestOrigin(targetURL, s.Manifest.BaseURL), err
	}
	suffix := strings.TrimPrefix(targetURL, primaryBase)
	lastErr := err
	prevOrigin := primaryBase
	for _, mirror := range s.Manifest.Mirrors {
		mirrorBase := strings.TrimRight(strings.TrimSpace(mirror), "/")
		if mirrorBase == "" || mirrorBase == primaryBase {
			continue
		}
		if s.Observer != nil {
			s.Observer.OnMirrorSwitch(s.Manifest.ID, prevOrigin, mirrorBase, lastErr)
		}
		mirrorURL := mirrorBase + suffix
		mResp, mErr := s.sendOpRequest(ctx, opName, lang, op, mirrorURL, evalCtx)
		if mErr == nil {
			return mResp, requestOrigin(mirrorURL, mirrorBase), nil
		}
		lastErr = mErr
		prevOrigin = mirrorBase
		if !isMirrorFailoverEligible(mErr) {
			break
		}
	}
	return nil, requestOrigin(targetURL, s.Manifest.BaseURL), lastErr
}

func isMirrorFailoverEligible(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := err.(*WAFError); ok {
		return true
	}
	if httpErr, ok := err.(*HTTPError); ok {
		return httpErr.StatusCode == 0 || httpErr.StatusCode >= 500 || httpErr.StatusCode == 429
	}
	return false
}

func isOperationReadOnly(op *OperationSpec) bool {
	if op == nil {
		return false
	}
	if op.Cache != nil && op.Cache.ReadOnly != nil {
		return *op.Cache.ReadOnly
	}
	m := strings.ToUpper(strings.TrimSpace(op.Method))
	return m == "" || m == "GET" || m == "HEAD"
}

func (s *Source) sendOpRequest(ctx context.Context, opName, lang string, op *OperationSpec, targetURL string, evalCtx map[string]any) (*HTTPResponse, error) {
	headers := map[string]string{}
	for k, v := range s.Manifest.HTTP.Headers {
		headers[k] = v
	}
	for k, v := range op.Headers {
		headers[k] = toString(RenderTemplate(v, evalCtx, nil))
	}
	renderedBody := renderBody(op.Body, evalCtx)
	bodyType := op.BodyType
	if renderedBody == nil {
		bodyType = "none"
	}
	return s.HTTPClient.Send(ctx, HTTPRequest{
		Method:                op.Method,
		URL:                   targetURL,
		Headers:               headers,
		Body:                  renderedBody,
		BodyType:              bodyType,
		StrictJSONContentType: s.Manifest.HTTP.StrictJSONContentType,
		PreferHTTP1:           s.Manifest.HTTP.PreferHTTP1,
		SourceID:              s.Manifest.ID,
		Operation:             opName,
		Language:              lang,
		IsReadOnly:            isOperationReadOnly(op),
		IsTelemetry:           false,
		CacheHint:             op.Cache,
	})
}

func (s *Source) fireAndForget(spec *FireAndForgetSpec, evalCtx map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	targetURL, err := s.buildURL(spec.Path, spec.Query, evalCtx)
	if err != nil {
		return
	}
	headers := map[string]string{}
	for k, v := range s.Manifest.HTTP.Headers {
		headers[k] = v
	}
	for k, v := range spec.Headers {
		headers[k] = toString(RenderTemplate(v, evalCtx, nil))
	}
	renderedBody := renderBody(spec.Body, evalCtx)
	_, _ = s.HTTPClient.Send(ctx, HTTPRequest{
		Method:                spec.Method,
		URL:                   targetURL,
		Headers:               headers,
		Body:                  renderedBody,
		BodyType:              spec.BodyType,
		StrictJSONContentType: s.Manifest.HTTP.StrictJSONContentType,
		PreferHTTP1:           s.Manifest.HTTP.PreferHTTP1,
		SourceID:              s.Manifest.ID,
		Operation:             "fireAndForget",
		IsReadOnly:            false,
		IsTelemetry:           true,
	})
}

func (s *Source) buildURL(pathTpl string, queryTpls map[string]any, evalCtx map[string]any) (string, error) {
	renderedPath := toString(RenderTemplate(pathTpl, evalCtx, nil))
	full := renderedPath
	if !strings.HasPrefix(full, "http://") && !strings.HasPrefix(full, "https://") {
		if !strings.HasPrefix(full, "/") {
			full = "/" + full
		}
		full = s.Manifest.BaseURL + full
	}
	u, err := url.Parse(full)
	if err != nil {
		return "", err
	}
	if len(queryTpls) == 0 {
		return u.String(), nil
	}
	q := u.Query()
	for key, rawVal := range queryTpls {
		switch v := rawVal.(type) {
		case []any:
			for _, item := range v {
				rendered := RenderTemplate(toString(item), evalCtx, nil)
				if rendered == nil {
					continue
				}
				if _, isOmit := rendered.(OmitSentinel); isOmit {
					continue
				}
				for _, elem := range toStringSlice(rendered) {
					q.Add(key, elem)
				}
			}
		default:
			rendered := RenderTemplate(toString(rawVal), evalCtx, nil)
			if rendered == nil {
				continue
			}
			if _, isOmit := rendered.(OmitSentinel); isOmit {
				continue
			}
			switch rv := rendered.(type) {
			case []string:
				for _, elem := range rv {
					if elem != "" {
						q.Add(key, elem)
					}
				}
			case []any:
				for _, elem := range toStringSlice(rv) {
					q.Add(key, elem)
				}
			default:
				q.Set(key, toString(rendered))
			}
		}
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func renderBody(body any, evalCtx map[string]any) any {
	if body == nil {
		return nil
	}
	switch v := body.(type) {
	case string:
		res := RenderTemplate(v, evalCtx, nil)
		if _, isOmit := res.(OmitSentinel); isOmit {
			return nil
		}
		return res
	case map[string]any:
		out := map[string]any{}
		for k, val := range v {
			r := renderBody(val, evalCtx)
			if r == nil {
				continue
			}
			if _, isOmit := r.(OmitSentinel); isOmit {
				continue
			}
			out[k] = r
		}
		return out
	case []any:
		var out []any
		for _, item := range v {
			r := renderBody(item, evalCtx)
			if r == nil {
				continue
			}
			if _, isOmit := r.(OmitSentinel); isOmit {
				continue
			}
			out = append(out, r)
		}
		return out
	default:
		return body
	}
}

func (s *Source) extractItemListParsed(op *OperationSpec, parsed *parsedResponseBody, evalCtx map[string]any, baseURL string) []map[string]any {
	if parsed.isHTML {
		elements := SelectHTMLElements(parsed.htmlDoc.Selection, op.Items)
		out := make([]map[string]any, 0, len(elements))
		for _, el := range elements {
			mapped := s.mapHTMLNode(el, op.Map, evalCtx, baseURL)
			if op.Filter != "" {
				merged := mergeCtx(evalCtx, mapped)
				if !EvalBool(op.Filter, merged, mapped) {
					continue
				}
			}
			out = append(out, mapped)
		}
		return out
	}

	decoded := parsed.jsonData
	listCtx := mergeCtx(evalCtx, map[string]any{"doc": decoded})
	var items []any
	if op.Items != "" {
		itemsExpr := op.Items
		if strings.Contains(itemsExpr, "{{") {
			itemsExpr = strings.TrimSpace(toString(RenderTemplate(itemsExpr, listCtx, decoded)))
		}
		items = EvalJSONPathList(decoded, itemsExpr)
	} else if arr, ok := decoded.([]any); ok {
		items = arr
	} else if decoded != nil {
		items = []any{decoded}
	}

	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		if op.Filter != "" {
			itemCtx := listCtx
			if m, ok := item.(map[string]any); ok {
				itemCtx = mergeCtx(listCtx, m)
			}
			if !EvalBool(op.Filter, itemCtx, item) {
				continue
			}
		}
		out = append(out, s.mapJSONNode(item, op.Map, listCtx, baseURL))
	}
	return out
}

func (s *Source) extractSingleObjectParsed(op *OperationSpec, parsed *parsedResponseBody, evalCtx map[string]any, baseURL string) map[string]any {
	if parsed.isHTML {
		target := parsed.htmlDoc.Selection
		if op.Root != "" {
			if els := SelectHTMLElements(parsed.htmlDoc.Selection, op.Root); len(els) > 0 {
				target = els[0]
			}
		}
		return s.mapHTMLNode(target, op.Map, evalCtx, baseURL)
	}

	rootNode := parsed.jsonData
	if op.Root != "" {
		rootNode = EvalJSONPath(parsed.jsonData, op.Root)
	}
	if rootNode == nil {
		return nil
	}
	return s.mapJSONNode(rootNode, op.Map, evalCtx, baseURL)
}

func (s *Source) mapJSONNode(node any, mapSpec map[string]any, evalCtx map[string]any, baseURL string) map[string]any {
	itemCtx := evalCtx
	if m, ok := node.(map[string]any); ok {
		itemCtx = mergeCtx(evalCtx, m)
	}
	result := make(map[string]any, len(mapSpec))
	for k, spec := range mapSpec {
		result[k] = s.resolveJSONField(node, spec, itemCtx, baseURL)
	}
	return result
}

func (s *Source) resolveJSONField(node any, spec any, itemCtx map[string]any, baseURL string) any {
	if spec == nil {
		return nil
	}
	if str, ok := spec.(string); ok {
		return EvalJSONPath(node, str)
	}
	m, ok := spec.(map[string]any)
	if !ok {
		return spec
	}
	if coalesce, ok := m["coalesce"].([]any); ok {
		for _, cand := range coalesce {
			v := s.resolveJSONField(node, cand, itemCtx, baseURL)
			if !isBlank(v) {
				return s.applyFieldPost(v, m, baseURL)
			}
		}
		return m["default"]
	}
	if tpl, ok := m["template"].(string); ok {
		rendered := RenderTemplate(tpl, itemCtx, node)
		return s.applyFieldPost(rendered, m, baseURL)
	}
	var raw any
	if p, ok := m["path"].(string); ok {
		raw = EvalJSONPath(node, p)
	}
	return s.applyFieldPost(raw, m, baseURL)
}

func (s *Source) mapHTMLNode(sel *goquery.Selection, mapSpec map[string]any, evalCtx map[string]any, baseURL string) map[string]any {
	result := make(map[string]any, len(mapSpec))
	type deferred struct {
		key  string
		spec map[string]any
	}
	var templates []deferred
	for k, spec := range mapSpec {
		if m, ok := spec.(map[string]any); ok {
			if _, hasTpl := m["template"].(string); hasTpl {
				templates = append(templates, deferred{key: k, spec: m})
				continue
			}
		}
		result[k] = s.resolveHTMLField(sel, spec, baseURL)
	}
	if len(templates) > 0 {
		itemCtx := mergeCtx(evalCtx, result)
		for _, d := range templates {
			rendered := RenderTemplate(d.spec["template"].(string), itemCtx, result)
			result[d.key] = s.applyFieldPost(rendered, d.spec, baseURL)
		}
	}
	return result
}

func (s *Source) resolveHTMLField(sel *goquery.Selection, spec any, baseURL string) any {
	if spec == nil {
		return nil
	}
	if str, ok := spec.(string); ok {
		return ExtractHTMLValue(sel, str)
	}
	m, ok := spec.(map[string]any)
	if !ok {
		return spec
	}
	if coalesce, ok := m["coalesce"].([]any); ok {
		for _, cand := range coalesce {
			v := s.resolveHTMLField(sel, cand, baseURL)
			if !isBlank(v) {
				return s.applyFieldPost(v, m, baseURL)
			}
		}
		return m["default"]
	}
	selector := toString(m["selector"])
	if selector == "" {
		selector = toString(m["path"])
	}
	var raw any
	if isAll, _ := m["all"].(bool); isAll {
		raw = ExtractHTMLValues(sel, selector)
	} else {
		raw = ExtractHTMLValue(sel, selector)
	}
	return s.applyFieldPost(raw, m, baseURL)
}

func (s *Source) applyFieldPost(val any, spec map[string]any, baseURL string) any {
	cur := val
	if baseURL == "" {
		baseURL = s.Manifest.BaseURL
	}
	if rawSteps, ok := spec["transforms"].([]any); ok {
		steps := make([]map[string]any, 0, len(rawSteps))
		for _, st := range rawSteps {
			if sm, ok := st.(map[string]any); ok {
				steps = append(steps, sm)
			}
		}
		cur = ApplyTransforms(cur, steps, baseURL)
	}
	if mv, ok := spec["mapValues"].(map[string]any); ok {
		step := map[string]any{"op": "mapValues", "values": mv}
		if def, hasDef := spec["default"]; hasDef {
			step["default"] = def
		}
		cur = ApplyTransform(cur, step, baseURL)
	}
	if cur == nil {
		if def, hasDef := spec["default"]; hasDef {
			return def
		}
	}
	return cur
}

func (s *Source) evalHasNextPageParsed(op *OperationSpec, parsed *parsedResponseBody, evalCtx map[string]any) bool {
	if parsed.isHTML {
		if op.HasNextSelector == "" {
			return false
		}
		return HTMLExists(parsed.htmlDoc.Selection, op.HasNextSelector)
	}
	if op.HasNextPage == "" {
		return false
	}
	return EvalBool(op.HasNextPage, evalCtx, parsed.jsonData)
}

func (s *Source) evalPaginationHasNextParsed(op *OperationSpec, pag *PaginationSpec, parsed *parsedResponseBody, evalCtx map[string]any) bool {
	if parsed.isHTML {
		sel := pag.HasNextSelector
		if sel == "" {
			sel = op.HasNextSelector
		}
		if sel == "" {
			return false
		}
		return HTMLExists(parsed.htmlDoc.Selection, sel)
	}
	expr := pag.HasNextPage
	if expr == "" {
		expr = op.HasNextPage
	}
	if expr == "" {
		return false
	}
	return EvalBool(expr, evalCtx, parsed.jsonData)
}

func (s *Source) resolveNextPageURLParsed(pag *PaginationSpec, parsed *parsedResponseBody, baseURL string) (string, bool) {
	if baseURL == "" {
		baseURL = s.Manifest.BaseURL
	}
	if pag.NextURLSelector != "" && parsed.isHTML {
		raw := strings.TrimSpace(ExtractHTMLValue(parsed.htmlDoc.Selection, pag.NextURLSelector))
		if raw == "" {
			return "", true
		}
		return resolveURL(baseURL, raw), true
	}
	if pag.NextURLPath != "" && !parsed.isHTML {
		raw := strings.TrimSpace(toString(EvalJSONPath(parsed.jsonData, pag.NextURLPath)))
		if raw == "" {
			return "", true
		}
		return resolveURL(baseURL, raw), true
	}
	return "", false
}

func (s *Source) extractNextCursorParsed(op *OperationSpec, parsed *parsedResponseBody) string {
	if op.NextCursor == "" {
		return ""
	}
	if parsed.isHTML {
		return strings.TrimSpace(ExtractHTMLValue(parsed.htmlDoc.Selection, op.NextCursor))
	}
	return strings.TrimSpace(toString(EvalJSONPath(parsed.jsonData, op.NextCursor)))
}

func (s *Source) buildManga(fields map[string]any, language string, fallback *Manga) Manga {
	memo := map[string]any{}
	externalIDs := map[string]string{}
	if fallback != nil {
		for k, v := range fallback.Memo {
			memo[k] = v
		}
		for k, v := range fallback.ExternalIDs {
			externalIDs[k] = v
		}
	}
	for k, v := range fields {
		if strings.HasPrefix(k, "memo.") && v != nil {
			memo[strings.TrimPrefix(k, "memo.")] = v
		} else if strings.HasPrefix(k, "externalIds.") && v != nil {
			ns := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(k, "externalIds.")))
			val := strings.TrimSpace(toString(v))
			if ns != "" && val != "" {
				externalIDs[ns] = val
			}
		}
	}
	for k, v := range toStringMap(fields["externalIds"]) {
		externalIDs[k] = v
	}
	if len(externalIDs) == 0 {
		externalIDs = nil
	}

	pickStr := func(key string, fb string) string {
		if v := strings.TrimSpace(toString(fields[key])); v != "" {
			return v
		}
		return fb
	}
	var fbURL, fbID, fbTitle, fbThumb, fbSyn, fbOrigLang string
	var fbAuthors, fbArtists, fbGenres, fbAlt, fbAvailLangs []string
	fbStatus := StatusUnknown
	fbContentRating := ContentRatingUnknown
	fbDemographic := DemographicUnknown
	var fbRating *float64
	var fbRatingCount *int
	if fallback != nil {
		fbURL, fbID, fbTitle = fallback.URL, fallback.ID, fallback.Title
		fbThumb, fbSyn = fallback.ThumbnailURL, fallback.Synopsis
		fbAuthors, fbArtists = fallback.Authors, fallback.Artists
		fbGenres, fbAlt = fallback.Genres, fallback.AltTitles
		fbStatus = fallback.Status
		fbContentRating = fallback.ContentRating
		fbDemographic = fallback.Demographic
		fbOrigLang = fallback.OriginalLanguage
		fbAvailLangs = fallback.AvailableLanguages
		fbRating, fbRatingCount = fallback.Rating, fallback.RatingCount
	}

	id := pickStr("id", strings.TrimSpace(toString(memo["id"])))
	if id == "" {
		id = fbID
	}
	synopsis := pickStr("synopsis", pickStr("description", fbSyn))
	authors := toStringSlice(fields["authors"])
	if len(authors) == 0 {
		authors = fbAuthors
	}
	artists := toStringSlice(fields["artists"])
	if len(artists) == 0 {
		artists = fbArtists
	}
	genres := toStringSlice(fields["genres"])
	if len(genres) == 0 {
		genres = fbGenres
	}
	altTitles := toStringSlice(fields["altTitles"])
	if len(altTitles) == 0 {
		altTitles = fbAlt
	}
	status := fbStatus
	if sr := strings.TrimSpace(toString(fields["status"])); sr != "" {
		status = NormalizeMangaStatus(sr)
	}
	contentRating := fbContentRating
	if cr := strings.TrimSpace(toString(fields["contentRating"])); cr != "" {
		if normalized := NormalizeContentRating(cr); normalized != ContentRatingUnknown {
			contentRating = normalized
		}
	}
	demographic := fbDemographic
	if dm := strings.TrimSpace(toString(fields["demographic"])); dm != "" {
		if normalized := NormalizeMangaDemographic(dm); normalized != DemographicUnknown {
			demographic = normalized
		}
	}
	origLang := pickStr("originalLanguage", fbOrigLang)
	availLangs := toStringSlice(fields["availableLanguages"])
	if len(availLangs) == 0 {
		availLangs = fbAvailLangs
	}
	rating := fbRating
	if rf, ok := toFloat(fields["rating"]); ok {
		rating = &rf
	}
	ratingCount := fbRatingCount
	if rc, ok := toFloat(fields["ratingCount"]); ok {
		i := int(rc)
		ratingCount = &i
	}

	m := Manga{
		URL:                pickStr("url", fbURL),
		ID:                 id,
		Title:              pickStr("title", fbTitle),
		SourceID:           s.Manifest.ID,
		Language:           language,
		ThumbnailURL:       pickStr("thumbnailUrl", fbThumb),
		Synopsis:           synopsis,
		Authors:            authors,
		Artists:            artists,
		Genres:             genres,
		AltTitles:          altTitles,
		Status:             status,
		ContentRating:      contentRating,
		Demographic:        demographic,
		OriginalLanguage:   origLang,
		AvailableLanguages: availLangs,
		Rating:             rating,
		RatingCount:        ratingCount,
		ExternalIDs:        externalIDs,
		Memo:               memo,
	}
	if su := strings.TrimSpace(toString(fields["sourceUrl"])); su != "" {
		m.SourceURL = su
	} else {
		m.SourceURL = s.MangaWebURL(m)
	}
	return m
}

func (s *Source) buildChapter(fields map[string]any, language string) (Chapter, bool) {
	u := strings.TrimSpace(toString(fields["url"]))
	name := strings.TrimSpace(toString(fields["name"]))
	if u == "" || name == "" {
		return Chapter{}, false
	}
	memo := map[string]any{}
	for k, v := range fields {
		if strings.HasPrefix(k, "memo.") && v != nil {
			memo[strings.TrimPrefix(k, "memo.")] = v
		}
	}
	var num *float64
	if f, ok := toFloat(fields["chapterNumber"]); ok {
		num = &f
	} else if f, ok := toFloat(fields["number"]); ok {
		num = &f
	}
	var vol *float64
	if f, ok := toFloat(fields["volume"]); ok {
		vol = &f
	}
	uploadedAt := ParseDate(fields["dateUpload"])
	if uploadedAt == nil {
		uploadedAt = ParseDate(fields["uploadedAt"])
	}
	lang := strings.TrimSpace(toString(fields["language"]))
	if lang == "" {
		lang = language
	}
	id := strings.TrimSpace(toString(fields["id"]))
	if id == "" {
		id = strings.TrimSpace(toString(memo["id"]))
	}
	ch := Chapter{
		URL:        u,
		ID:         id,
		Name:       name,
		SourceID:   s.Manifest.ID,
		Number:     num,
		Volume:     vol,
		Scanlator:  strings.TrimSpace(toString(fields["scanlator"])),
		Language:   lang,
		UploadedAt: uploadedAt,
		Memo:       memo,
	}
	if su := strings.TrimSpace(toString(fields["sourceUrl"])); su != "" {
		ch.SourceURL = su
	} else {
		ch.SourceURL = s.ChapterWebURL(ch)
	}
	return ch, true
}

func mergeCtx(base, extra map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func resolveURL(baseURL, raw string) string {
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	b, err := url.Parse(baseURL)
	if err != nil {
		return raw
	}
	r, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return b.ResolveReference(r).String()
}

// Registry manages loaded presets and concrete Source instances.
type Registry struct {
	HTTPClient      HTTPClient
	DefaultLanguage string
	presets         map[string]map[string]any
	sources         map[string]*Source
}

func NewRegistry(client HTTPClient, defaultLang string) *Registry {
	return &Registry{
		HTTPClient:      client,
		DefaultLanguage: defaultLang,
		presets:         map[string]map[string]any{},
		sources:         map[string]*Source{},
	}
}

func (r *Registry) RegisterPresetJSON(key string, raw []byte) error {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	r.presets[key] = m
	return nil
}

func (r *Registry) RegisterSourceJSON(raw []byte) (*Source, error) {
	manifest, err := ParseBytes(raw, func(ref string) (map[string]any, error) {
		if m, ok := r.presets[ref]; ok {
			return m, nil
		}
		if m, ok := r.presets[ref+".json"]; ok {
			return m, nil
		}
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	src := NewSource(manifest, r.HTTPClient, r.DefaultLanguage)
	r.sources[manifest.ID] = src
	return src, nil
}

func (r *Registry) Get(id string) (*Source, bool) {
	s, ok := r.sources[id]
	return s, ok
}

func (r *Registry) All() []*Source {
	out := make([]*Source, 0, len(r.sources))
	for _, s := range r.sources {
		out = append(out, s)
	}
	return out
}
