package pekodex_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	pekodex "github.com/pekodex/go"
)

type fixtureMockClient struct {
	mocks []map[string]any
}

func (c *fixtureMockClient) Send(_ context.Context, req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
	for _, mock := range c.mocks {
		method := strings.ToUpper(strOr(mock["method"], "GET"))
		if method != strings.ToUpper(req.Method) {
			continue
		}
		if uc := strOr(mock["urlContains"], ""); uc != "" && !strings.Contains(req.URL, uc) {
			continue
		}
		if all, ok := mock["urlContainsAll"].([]any); ok {
			matched := true
			for _, part := range all {
				if !strings.Contains(req.URL, fmt.Sprint(part)) {
					matched = false
					break
				}
			}
			if !matched {
				continue
			}
		}
		rawBody := mock["body"]
		var bodyStr string
		contentType := "application/json"
		if s, ok := rawBody.(string); ok {
			bodyStr = s
			contentType = "text/html; charset=utf-8"
		} else {
			b, _ := json.Marshal(rawBody)
			bodyStr = string(b)
		}
		headers := map[string]string{"content-type": contentType}
		if mh, ok := mock["headers"].(map[string]any); ok {
			for k, v := range mh {
				headers[strings.ToLower(k)] = fmt.Sprint(v)
			}
		}
		status := 200
		if f, ok := mock["statusCode"].(float64); ok {
			status = int(f)
		}
		return &pekodex.HTTPResponse{
			StatusCode: status,
			Body:       bodyStr,
			Headers:    headers,
			FinalURL:   req.URL,
		}, nil
	}
	return nil, fmt.Errorf("no conformance mock matched %s %s", req.Method, req.URL)
}

func TestGoldenConformance(t *testing.T) {
	specDir := os.Getenv("PEKODEX_SPEC_DIR")
	if specDir == "" {
		specDir = "../spec"
	}
	confDir := filepath.Join(specDir, "v1", "conformance")
	entries, err := os.ReadDir(confDir)
	if err != nil {
		t.Fatalf("failed to read conformance directory %s: %v", confDir, err)
	}

	var fixtures []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			fixtures = append(fixtures, filepath.Join(confDir, e.Name()))
		}
	}
	sort.Strings(fixtures)
	if len(fixtures) < 3 {
		t.Fatalf("expected at least 3 golden fixtures in %s, got %d", confDir, len(fixtures))
	}

	for _, fpath := range fixtures {
		raw, err := os.ReadFile(fpath)
		if err != nil {
			t.Fatalf("read %s: %v", fpath, err)
		}
		var fixture map[string]any
		if err := json.Unmarshal(raw, &fixture); err != nil {
			t.Fatalf("parse %s: %v", fpath, err)
		}
		name := strOr(fixture["name"], filepath.Base(fpath))

		t.Run(name, func(t *testing.T) {
			presets := map[string]map[string]any{}
			if pm, ok := fixture["presets"].(map[string]any); ok {
				for k, v := range pm {
					pb, err := os.ReadFile(filepath.Join(confDir, fmt.Sprint(v)))
					if err != nil {
						t.Fatalf("load preset %s: %v", k, err)
					}
					var decoded map[string]any
					if err := json.Unmarshal(pb, &decoded); err != nil {
						t.Fatalf("parse preset %s: %v", k, err)
					}
					presets[k] = decoded
				}
			}

			var manifest *pekodex.SourceManifest
			if mp, ok := fixture["manifestPath"].(string); ok && mp != "" {
				manifest, err = pekodex.LoadFile(filepath.Join(confDir, mp), "")
			} else {
				mMap := fixture["manifest"].(map[string]any)
				manifest, err = pekodex.ParseMap(mMap, func(ref string) (map[string]any, error) {
					return presets[ref], nil
				})
			}
			if err != nil {
				t.Fatalf("load manifest: %v", err)
			}

			rawMocks := fixture["mocks"].([]any)
			mocks := make([]map[string]any, len(rawMocks))
			for i, rm := range rawMocks {
				mocks[i] = rm.(map[string]any)
			}

			source := pekodex.NewSource(manifest, &fixtureMockClient{mocks: mocks}, strOr(fixture["language"], ""))
			ctx := context.Background()

			for _, rawCall := range fixture["calls"].([]any) {
				call := rawCall.(map[string]any)
				op := fmt.Sprint(call["operation"])
				input, _ := call["input"].(map[string]any)
				expected, _ := call["expect"].(map[string]any)

				switch op {
				case "popular", "latest":
					pageNum := 1
					if f, ok := input["page"].(float64); ok {
						pageNum = int(f)
					}
					var res *pekodex.MangasPage
					if op == "popular" {
						res, err = source.Popular(ctx, pageNum, strOr(input["language"], ""))
					} else {
						res, err = source.Latest(ctx, pageNum, strOr(input["language"], ""))
					}
					if err != nil {
						t.Fatalf("%s failed: %v", op, err)
					}
					assertMangaPage(t, res, expected)

				case "details":
					mIn := input["manga"].(map[string]any)
					res, err := source.Details(ctx, pekodex.Manga{
						URL:      strOr(mIn["url"], ""),
						ID:       strOr(mIn["id"], ""),
						Title:    strOr(mIn["title"], ""),
						SourceID: source.ID(),
						Memo:     mapOrNil(mIn["memo"]),
					}, "")
					if err != nil {
						t.Fatalf("details failed: %v", err)
					}
					if expTitle, ok := expected["title"].(string); ok && res.Title != expTitle {
						t.Fatalf("title: got %q, want %q", res.Title, expTitle)
					}
					if expStatus, ok := expected["status"].(string); ok && string(res.Status) != expStatus {
						t.Fatalf("status: got %q, want %q", res.Status, expStatus)
					}
					if expThumb, ok := expected["thumbnailUrl"].(string); ok && res.ThumbnailURL != expThumb {
						t.Fatalf("thumbnailUrl: got %q, want %q", res.ThumbnailURL, expThumb)
					}
					if expAuthors, ok := expected["authors"].([]any); ok && len(res.Authors) != len(expAuthors) {
						t.Fatalf("authors: got %v, want %v", res.Authors, expAuthors)
					}
					if expGenres, ok := expected["genres"].([]any); ok && len(res.Genres) != len(expGenres) {
						t.Fatalf("genres: got %v, want %v", res.Genres, expGenres)
					}

				case "chapters":
					mIn := input["manga"].(map[string]any)
					var bl []string
					if rawBL, ok := input["scanlatorBlacklist"].([]any); ok {
						for _, b := range rawBL {
							bl = append(bl, fmt.Sprint(b))
						}
					}
					res, err := source.Chapters(ctx, pekodex.Manga{
						URL:      strOr(mIn["url"], ""),
						ID:       strOr(mIn["id"], ""),
						Title:    strOr(mIn["title"], ""),
						SourceID: source.ID(),
						Memo:     mapOrNil(mIn["memo"]),
					}, "", bl)
					if err != nil {
						t.Fatalf("chapters failed: %v", err)
					}
					if expCount, ok := expected["itemCount"].(float64); ok && len(res) != int(expCount) {
						t.Fatalf("chapters count: got %d, want %d", len(res), int(expCount))
					}
					if expItems, ok := expected["items"].([]any); ok {
						for i, rawExp := range expItems {
							exp := rawExp.(map[string]any)
							got := res[i]
							if u, ok := exp["url"].(string); ok && got.URL != u {
								t.Fatalf("chapter[%d].url: got %q, want %q", i, got.URL, u)
							}
							if n, ok := exp["name"].(string); ok && got.Name != n {
								t.Fatalf("chapter[%d].name: got %q, want %q", i, got.Name, n)
							}
							if num, ok := exp["number"].(float64); ok && (got.Number == nil || *got.Number != num) {
								t.Fatalf("chapter[%d].number: got %v, want %v", i, got.Number, num)
							}
							if sc, ok := exp["scanlator"].(string); ok && got.Scanlator != sc {
								t.Fatalf("chapter[%d].scanlator: got %q, want %q", i, got.Scanlator, sc)
							}
						}
					}

				case "pages":
					chIn := input["chapter"].(map[string]any)
					res, err := source.Pages(ctx, pekodex.Chapter{
						URL:      strOr(chIn["url"], ""),
						Name:     strOr(chIn["name"], ""),
						SourceID: source.ID(),
					}, "")
					if err != nil {
						t.Fatalf("pages failed: %v", err)
					}
					if expCount, ok := expected["itemCount"].(float64); ok && len(res) != int(expCount) {
						t.Fatalf("pages count: got %d, want %d", len(res), int(expCount))
					}
					if expItems, ok := expected["items"].([]any); ok {
						for i, rawExp := range expItems {
							exp := rawExp.(map[string]any)
							got := res[i]
							if idx, ok := exp["index"].(float64); ok && got.Index != int(idx) {
								t.Fatalf("page[%d].index: got %d, want %d", i, got.Index, int(idx))
							}
							if iu, ok := exp["imageUrl"].(string); ok && got.ImageURL != iu {
								t.Fatalf("page[%d].imageUrl: got %q, want %q", i, got.ImageURL, iu)
							}
							if hdrs, ok := exp["headers"].(map[string]any); ok {
								for hk, hv := range hdrs {
									if got.Headers[hk] != fmt.Sprint(hv) {
										t.Fatalf("page[%d].headers[%s]: got %q, want %q", i, hk, got.Headers[hk], fmt.Sprint(hv))
									}
								}
							}
						}
					}
				default:
					t.Fatalf("unsupported op: %s", op)
				}
			}
		})
	}
}

func assertMangaPage(t *testing.T, got *pekodex.MangasPage, expected map[string]any) {
	t.Helper()
	if hn, ok := expected["hasNextPage"].(bool); ok && got.HasNextPage != hn {
		t.Fatalf("hasNextPage: got %v, want %v", got.HasNextPage, hn)
	}
	if cnt, ok := expected["itemCount"].(float64); ok && len(got.Items) != int(cnt) {
		t.Fatalf("itemCount: got %d, want %d", len(got.Items), int(cnt))
	}
	if items, ok := expected["items"].([]any); ok {
		for i, rawExp := range items {
			exp := rawExp.(map[string]any)
			m := got.Items[i]
			if u, ok := exp["url"].(string); ok && m.URL != u {
				t.Fatalf("item[%d].url: got %q, want %q", i, m.URL, u)
			}
			if title, ok := exp["title"].(string); ok && m.Title != title {
				t.Fatalf("item[%d].title: got %q, want %q", i, m.Title, title)
			}
			if thumb, ok := exp["thumbnailUrl"].(string); ok && m.ThumbnailURL != thumb {
				t.Fatalf("item[%d].thumbnailUrl: got %q, want %q", i, m.ThumbnailURL, thumb)
			}
		}
	}
}

func strOr(v any, def string) string {
	if v == nil {
		return def
	}
	if s, ok := v.(string); ok && s != "" {
		return s
	}
	return def
}

func mapOrNil(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return nil
}
