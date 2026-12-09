package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	pekodex "github.com/pekodex/go"
)

type LiveStepReport struct {
	Step      string         `json:"step"`
	OK        bool           `json:"ok"`
	ElapsedMs int64          `json:"elapsedMs"`
	Summary   string         `json:"summary,omitempty"`
	Error     string         `json:"error,omitempty"`
	Details   map[string]any `json:"details,omitempty"`
}

type LiveTestReport struct {
	SourceID   string           `json:"sourceId"`
	SourceName string           `json:"sourceName"`
	BaseURL    string           `json:"baseUrl"`
	Passed     bool             `json:"passed"`
	Steps      []LiveStepReport `json:"steps"`
}

// TestFileLive validates and runs a chained live verification pipeline on a manifest file.
func TestFileLive(ctx context.Context, filePath, presetsDir, language string, client pekodex.HTTPClient, checkImageHead bool) *LiveTestReport {
	val := pekodex.ValidateFile(filePath, presetsDir)
	if !val.IsValid() {
		errs := make([]string, 0, len(val.Errors()))
		for _, e := range val.Errors() {
			errs = append(errs, e.String())
		}
		sid := val.SourceID
		if sid == "" {
			sid = "unknown"
		}
		return &LiveTestReport{
			SourceID:   sid,
			SourceName: filePath,
			Passed:     false,
			Steps: []LiveStepReport{{
				Step:  "validate",
				OK:    false,
				Error: strings.Join(errs, "; "),
			}},
		}
	}

	manifest, err := pekodex.LoadFile(filePath, presetsDir)
	if err != nil {
		return &LiveTestReport{
			SourceID:   "unknown",
			SourceName: filePath,
			Passed:     false,
			Steps: []LiveStepReport{{
				Step:  "load",
				OK:    false,
				Error: err.Error(),
			}},
		}
	}
	return TestManifestLive(ctx, manifest, language, client, checkImageHead)
}

// TestManifestLive runs popular/latest -> details -> chapters -> pages -> image HEAD.
func TestManifestLive(ctx context.Context, manifest *pekodex.SourceManifest, language string, client pekodex.HTTPClient, checkImageHead bool) *LiveTestReport {
	if client == nil {
		client = pekodex.NewDefaultHTTPClient(
			time.Duration(manifest.HTTP.TimeoutSeconds)*time.Second,
			manifest.HTTP.RateLimitPerSecond,
		)
	}
	source := pekodex.NewSource(manifest, client, language)

	var steps []LiveStepReport
	var sampleManga *pekodex.Manga
	var sampleChapter *pekodex.Chapter
	var samplePage *pekodex.Page

	// 1. Listing
	listOp := ""
	if _, ok := manifest.Operations["popular"]; ok {
		listOp = "popular"
	} else if _, ok := manifest.Operations["latest"]; ok {
		listOp = "latest"
	}
	if listOp != "" {
		start := time.Now()
		var page *pekodex.MangasPage
		var err error
		if listOp == "popular" {
			page, err = source.Popular(ctx, 1, language)
		} else {
			page, err = source.Latest(ctx, 1, language)
		}
		elapsed := time.Since(start).Milliseconds()
		if err != nil {
			steps = append(steps, LiveStepReport{Step: listOp, OK: false, ElapsedMs: elapsed, Error: err.Error()})
		} else {
			ok := len(page.Items) > 0
			details := map[string]any{"count": len(page.Items), "hasNextPage": page.HasNextPage}
			if ok {
				m := page.Items[0]
				sampleManga = &m
				details["sampleTitle"] = m.Title
				details["sampleUrl"] = m.URL
			}
			errMsg := ""
			if !ok {
				errMsg = "listing returned 0 items"
			}
			steps = append(steps, LiveStepReport{
				Step:      listOp,
				OK:        ok,
				ElapsedMs: elapsed,
				Summary:   fmt.Sprintf("%d item(s), hasNextPage=%v", len(page.Items), page.HasNextPage),
				Error:     errMsg,
				Details:   details,
			})
		}
	}

	// 2. Details
	if sampleManga != nil {
		start := time.Now()
		detailed, err := source.Details(ctx, *sampleManga, language)
		elapsed := time.Since(start).Milliseconds()
		if err != nil {
			steps = append(steps, LiveStepReport{Step: "details", OK: false, ElapsedMs: elapsed, Error: err.Error()})
		} else {
			sampleManga = &detailed
			ok := strings.TrimSpace(detailed.Title) != ""
			errMsg := ""
			if !ok {
				errMsg = "details returned empty title"
			}
			steps = append(steps, LiveStepReport{
				Step:      "details",
				OK:        ok,
				ElapsedMs: elapsed,
				Summary:   fmt.Sprintf("title=%q, status=%s, genres=%d", detailed.Title, detailed.Status, len(detailed.Genres)),
				Error:     errMsg,
				Details: map[string]any{
					"title":       detailed.Title,
					"status":      detailed.Status,
					"genresCount": len(detailed.Genres),
					"hasSynopsis": detailed.Synopsis != "",
					"hasCover":    detailed.ThumbnailURL != "",
				},
			})
		}
	}

	// 3. Chapters
	if sampleManga != nil {
		start := time.Now()
		chapters, err := source.Chapters(ctx, *sampleManga, language, nil)
		elapsed := time.Since(start).Milliseconds()
		if err != nil {
			steps = append(steps, LiveStepReport{Step: "chapters", OK: false, ElapsedMs: elapsed, Error: err.Error()})
		} else {
			ok := len(chapters) > 0
			details := map[string]any{"count": len(chapters)}
			if ok {
				c := chapters[0]
				sampleChapter = &c
				details["sampleName"] = c.Name
				details["sampleUrl"] = c.URL
			}
			errMsg := ""
			if !ok {
				errMsg = "chapters returned 0 items"
			}
			steps = append(steps, LiveStepReport{
				Step:      "chapters",
				OK:        ok,
				ElapsedMs: elapsed,
				Summary:   fmt.Sprintf("%d chapter(s)", len(chapters)),
				Error:     errMsg,
				Details:   details,
			})
		}
	}

	// 4. Pages
	if sampleChapter != nil {
		start := time.Now()
		pages, err := source.Pages(ctx, *sampleChapter, language)
		elapsed := time.Since(start).Milliseconds()
		if err != nil {
			steps = append(steps, LiveStepReport{Step: "pages", OK: false, ElapsedMs: elapsed, Error: err.Error()})
		} else {
			ok := len(pages) > 0
			details := map[string]any{"count": len(pages)}
			if ok {
				p := pages[0]
				samplePage = &p
				details["sampleImageUrl"] = p.ImageURL
				details["imageHeaders"] = p.Headers
			}
			errMsg := ""
			if !ok {
				errMsg = "pages returned 0 items"
			}
			steps = append(steps, LiveStepReport{
				Step:      "pages",
				OK:        ok,
				ElapsedMs: elapsed,
				Summary:   fmt.Sprintf("%d page(s)", len(pages)),
				Error:     errMsg,
				Details:   details,
			})
		}
	}

	// 5. Image HEAD
	if checkImageHead && samplePage != nil {
		start := time.Now()
		hdrs := map[string]string{"User-Agent": "Pekodex-Go/0.1"}
		for k, v := range samplePage.Headers {
			hdrs[k] = v
		}
		resp, err := client.Send(ctx, pekodex.HTTPRequest{
			Method:  "HEAD",
			URL:     samplePage.ImageURL,
			Headers: hdrs,
		})
		elapsed := time.Since(start).Milliseconds()
		if err != nil {
			steps = append(steps, LiveStepReport{Step: "imageHead", OK: false, ElapsedMs: elapsed, Error: err.Error()})
		} else {
			ok := resp.StatusCode >= 200 && resp.StatusCode < 400
			errMsg := ""
			if !ok {
				errMsg = fmt.Sprintf("image request returned HTTP %d (check imageHeaders/Referer)", resp.StatusCode)
			}
			steps = append(steps, LiveStepReport{
				Step:      "imageHead",
				OK:        ok,
				ElapsedMs: elapsed,
				Summary:   fmt.Sprintf("HTTP %d", resp.StatusCode),
				Error:     errMsg,
				Details:   map[string]any{"statusCode": resp.StatusCode, "imageUrl": samplePage.ImageURL},
			})
		}
	}

	passed := len(steps) > 0
	for _, s := range steps {
		if !s.OK {
			passed = false
			break
		}
	}
	return &LiveTestReport{
		SourceID:   manifest.ID,
		SourceName: manifest.Name,
		BaseURL:    manifest.BaseURL,
		Passed:     passed,
		Steps:      steps,
	}
}
