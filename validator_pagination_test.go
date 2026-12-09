package pekodex_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	pekodex "github.com/pekodex/go"
)

type recordingClient struct {
	urls    []string
	handler func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error)
}

func (c *recordingClient) Send(_ context.Context, req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
	c.urls = append(c.urls, req.URL)
	return c.handler(req)
}

func TestChapterPaginationHTMLNextURLSelectorAndMaxPages(t *testing.T) {
	manifest, err := pekodex.ParseMap(map[string]any{
		"schemaVersion": 1,
		"id":            "paginated-html",
		"name":          "Paginated HTML",
		"baseUrl":       "https://html.example.com",
		"operations": map[string]any{
			"details": map[string]any{
				"method":       "GET",
				"path":         "{{manga.url}}",
				"responseType": "html",
				"map":          map[string]any{"title": "h1"},
			},
			"chapters": map[string]any{
				"method":       "GET",
				"path":         "{{manga.url}}",
				"responseType": "html",
				"items":        "li.ch",
				"pagination": map[string]any{
					"enabled":         true,
					"maxPages":        2,
					"nextUrlSelector": "a.next-ch@href",
				},
				"map": map[string]any{
					"url":  "a@href",
					"name": "a",
				},
			},
			"pages": map[string]any{
				"method":       "GET",
				"path":         "{{chapter.url}}",
				"responseType": "html",
				"items":        "img",
				"map":          map[string]any{"imageUrl": "@src"},
			},
		},
	}, nil)
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}

	client := &recordingClient{
		handler: func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
			u, _ := url.Parse(req.URL)
			body := `<ul><li class="ch"><a href="/c/1">Ch 1</a></li></ul>`
			switch u.Path {
			case "/m/1":
				body = `<ul><li class="ch"><a href="/c/3">Ch 3</a></li></ul><a class="next-ch" href="/m/1/page/2">Next</a>`
			case "/m/1/page/2":
				body = `<ul><li class="ch"><a href="/c/2">Ch 2</a></li></ul><a class="next-ch" href="/m/1/page/3">Next</a>`
			}
			return &pekodex.HTTPResponse{StatusCode: 200, Body: body, FinalURL: req.URL}, nil
		},
	}

	src := pekodex.NewSource(manifest, client, "en")
	chapters, err := src.Chapters(context.Background(), pekodex.Manga{URL: "/m/1", Title: "Test", SourceID: "paginated-html"}, "en", nil)
	if err != nil {
		t.Fatalf("chapters failed: %v", err)
	}
	if len(client.urls) != 2 {
		t.Fatalf("expected 2 requests (maxPages=2), got %d", len(client.urls))
	}
	if len(chapters) != 2 || chapters[0].URL != "/c/3" || chapters[1].URL != "/c/2" {
		t.Fatalf("unexpected chapters: %+v", chapters)
	}
}

func TestValidateMapErrorsAndCircularExtends(t *testing.T) {
	res := pekodex.ValidateMap(map[string]any{
		"schemaVersion":  2,
		"id":             "Bad ID!",
		"name":           "",
		"baseUrl":        "not-a-url",
		"contentWarning": "EXTREME",
		"operations": map[string]any{
			"popular": map[string]any{"delegateTo": "missing_op"},
			"details": map[string]any{
				"method":       "GET",
				"path":         "/manga/{{manga.url",
				"responseType": "xml",
				"map":          map[string]any{},
			},
		},
	}, nil, "")

	if res.IsValid() {
		t.Fatalf("expected validation errors, got valid")
	}
	errPaths := map[string]bool{}
	for _, e := range res.Errors() {
		errPaths[e.Path] = true
	}
	for _, must := range []string{"schemaVersion", "id", "name", "baseUrl", "contentWarning", "operations.pages", "operations.popular.delegateTo", "operations.details.path"} {
		if !errPaths[must] {
			t.Errorf("expected error at path %q, got %v", must, res.Errors())
		}
	}

	presets := map[string]map[string]any{
		"a.json": {"extends": "b.json", "id": "a"},
		"b.json": {"extends": "a.json", "id": "b"},
	}
	circ := pekodex.ValidateMap(map[string]any{"extends": "a.json", "id": "child"}, func(ref string) (map[string]any, error) {
		return presets[ref], nil
	}, "")
	if circ.IsValid() || !strings.Contains(circ.Errors()[0].Message, "circular") {
		t.Fatalf("expected circular extends error, got %+v", circ.Errors())
	}
}
