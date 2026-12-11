package pekodex

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func BenchmarkDetectWAF1MB(b *testing.B) {
	body := strings.Repeat("<div class=\"item\">Normal manga page content</div>", 22000)
	headers := map[string]string{"server": "nginx"}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if got := DetectWAF(200, headers, body); got != "" {
			b.Fatalf("unexpected WAF match: %q", got)
		}
	}
}

func BenchmarkEvalJSONPathCached(b *testing.B) {
	root := map[string]any{
		"attributes": map[string]any{
			"title": map[string]any{"en": "One Piece"},
		},
		"relationships": []any{
			map[string]any{"type": "author", "attributes": map[string]any{"name": "Eiichiro Oda"}},
			map[string]any{"type": "scanlation_group", "attributes": map[string]any{"name": "TCB"}},
		},
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = EvalJSONPath(root, "$.relationships[?(@.type=='scanlation_group')].attributes.name")
		_ = EvalJSONPath(root, "$.attributes.title.en")
	}
}

func BenchmarkExtractHTMLCached(b *testing.B) {
	html := `<div class="card"><a class="title" href="/m/1">Title</a><img data-src="https://img.example.com/1.jpg" /></div>`
	doc, err := ParseHTMLDocument(html)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = ExtractHTMLValue(doc.Selection, "a.title@href || a@href")
		_ = ExtractHTMLValue(doc.Selection, "img@data-src || img@src")
	}
}

func BenchmarkSingleParseListOp(b *testing.B) {
	var sb strings.Builder
	sb.WriteString(`{"hasNext":true,"nextCursor":"cur-2","items":[`)
	for i := 0; i < 100; i++ {
		if i > 0 {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"url":"/m/%d","title":"Manga %d","cover":"https://img.example.com/%d.jpg"}`, i, i, i)
	}
	sb.WriteString(`]}`)
	payload := sb.String()

	manifestJSON := `{
		"schemaVersion": 1,
		"id": "bench",
		"name": "Bench",
		"baseUrl": "https://api.example.com",
		"operations": {
			"popular": {
				"method": "GET",
				"path": "/popular?page={{page}}",
				"items": "$.items[*]",
				"hasNextPage": "$.hasNext == true",
				"nextCursor": "$.nextCursor",
				"map": { "url": "$.url", "title": "$.title", "coverUrl": "$.cover" }
			}
		}
	}`
	m, err := ParseBytes([]byte(manifestJSON), nil)
	if err != nil {
		b.Fatal(err)
	}
	src := NewSource(m, optStubHTTPClient{fn: func(_ context.Context, _ HTTPRequest) (*HTTPResponse, error) {
		return &HTTPResponse{StatusCode: 200, Body: payload}, nil
	}}, "en")

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		page, err := src.Popular(context.Background(), 1, "en")
		if err != nil || len(page.Items) != 100 || !page.HasNextPage || page.NextCursor != "cur-2" {
			b.Fatalf("unexpected page: %+v err=%v", page, err)
		}
	}
}
