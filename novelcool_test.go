package pekodex

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

type stubHTTPClient struct {
	responses map[string]string
	requests  []string
}

func (c *stubHTTPClient) Send(_ context.Context, req HTTPRequest) (*HTTPResponse, error) {
	c.requests = append(c.requests, req.URL)
	body, ok := c.responses[req.URL]
	if !ok {
		return &HTTPResponse{StatusCode: 404, Body: ""}, fmt.Errorf("unexpected url %s", req.URL)
	}
	return &HTTPResponse{StatusCode: 200, Body: body}, nil
}

func TestNovelCoolManifestFilteringPaginationAndMultiSubdomain(t *testing.T) {
	sourcesDir := os.Getenv("PEKODEX_SOURCES_DIR")
	if sourcesDir == "" {
		sourcesDir = filepath.Join("..", "sources")
	}
	manifestPath := filepath.Join(sourcesDir, "sources", "novelcool.json")
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read novelcool.json: %v", err)
	}

	manifest, err := ParseBytes(raw, nil)
	if err != nil {
		t.Fatalf("parse novelcool.json: %v", err)
	}

	client := &stubHTTPClient{
		responses: map[string]string{
			"https://br.novelcool.com/category/popular.html": `
				<div class="book-list">
					<div class="book-item">
						<div class="book-pic" title="Dandadan">
							<a href="/novel/Dandadan.html"><img src="/files/images/default/default_pic.jpg" lazy_url="https://img.novelcool.com/dandadan.jpg"/></a>
							<div class="book-type book-type-manga">Mangá</div>
							<div class="book-data-view">12,345</div>
						</div>
						<div class="book-info"><a href="/novel/Dandadan.html"><div class="book-name">Dandadan</div></a></div>
					</div>
					<div class="book-item">
						<div class="book-pic" title="Shadow Slave">
							<a href="/novel/Shadow-Slave.html"><img src="https://img.novelcool.com/ss.jpg"/></a>
							<div class="book-type book-type-novel">Romance</div>
							<div class="book-data-view">99,000</div>
						</div>
						<div class="book-info"><a href="/novel/Shadow-Slave.html"><div class="book-name">Shadow Slave</div></a></div>
					</div>
					<div class="book-item">
						<div class="book-pic" title="Polluted Zero Views">
							<a href="/novel/Zero-Views.html"><img src="https://img.novelcool.com/z.jpg"/></a>
							<div class="book-type book-type-manga">Mangá</div>
							<div class="book-data-view">0</div>
						</div>
						<div class="book-info"><a href="/novel/Zero-Views.html"><div class="book-name">Polluted Zero Views</div></a></div>
					</div>
				</div>`,
			"https://br.novelcool.com/chapter/Cap-1/1001-10-1.html": `
				<section class="mangaread-img">
					<img class="mangaread-manga-pic" src="https://wpimg.yx247.com/p1.webp"/>
					<img class="mangaread-manga-pic" src="/files/images/default/default_pic.jpg"/>
					<img class="mangaread-manga-pic" src="https://wpimg.yx247.com/p2.webp"/>
				</section>
				<div class="mangaread-next-btn"><a href="/chapter/Cap-1/1001-10-2.html">Próximo</a></div>`,
			"https://br.novelcool.com/chapter/Cap-1/1001-10-2.html": `
				<section class="mangaread-img">
					<img class="mangaread-manga-pic" src="https://wpimg.yx247.com/p2.webp"/>
					<img class="mangaread-manga-pic" src="https://wpimg.yx247.com/p3.webp"/>
				</section>
				<div class="mangaread-next-btn"><a href="https://br.novelcool.com/chapter/Cap-2/1002-10-1.html">Próximo</a></div>`,
		},
	}

	src := NewSource(manifest, client, "pt-BR")

	pop, err := src.Popular(context.Background(), 1, "pt-BR")
	if err != nil {
		t.Fatalf("Popular failed: %v", err)
	}
	if len(pop.Items) != 1 {
		t.Fatalf("expected 1 manga after filtering novels and 0-view items, got %d: %+v", len(pop.Items), pop.Items)
	}
	if pop.Items[0].URL != "https://br.novelcool.com/novel/Dandadan.html" {
		t.Fatalf("expected relative URL resolved against br.novelcool.com, got %q", pop.Items[0].URL)
	}

	pages, err := src.Pages(context.Background(), Chapter{
		URL: "https://br.novelcool.com/chapter/Cap-1/1001/",
	}, "pt-BR")
	if err != nil {
		t.Fatalf("Pages failed: %v", err)
	}
	if len(pages) != 3 {
		t.Fatalf("expected 3 deduplicated/filtered pages across 2 batches (stopping before next chapter), got %d: %+v", len(pages), pages)
	}
	wantURLs := []string{
		"https://wpimg.yx247.com/p1.webp",
		"https://wpimg.yx247.com/p2.webp",
		"https://wpimg.yx247.com/p3.webp",
	}
	for i, want := range wantURLs {
		if pages[i].Index != i || pages[i].ImageURL != want {
			t.Fatalf("page[%d] = (%d, %q), want (%d, %q)", i, pages[i].Index, pages[i].ImageURL, i, want)
		}
	}
}
