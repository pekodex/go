package pekodex_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	pekodex "github.com/pekodex/go"
)

func testSourcesDir() string {
	if dir := os.Getenv("PEKODEX_SOURCES_DIR"); dir != "" {
		return dir
	}
	return filepath.Join("..", "sources")
}

type captureHTTPClient struct {
	requests []pekodex.HTTPRequest
	handler  func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error)
}

func (c *captureHTTPClient) Send(_ context.Context, req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
	c.requests = append(c.requests, req)
	return c.handler(req)
}

func TestDefaultHTTPClientPreferHTTP1ForcesHTTP11OverTLS(t *testing.T) {
	var seenProto string
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenProto = r.Proto
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()

	dc := pekodex.NewDefaultHTTPClient(5*time.Second, 0)
	if dc.HTTP1Client == nil {
		t.Fatal("expected HTTP1Client to be initialized")
	}
	tr, ok := dc.HTTP1Client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("expected *http.Transport on HTTP1Client, got %T", dc.HTTP1Client.Transport)
	}
	if tr.ForceAttemptHTTP2 {
		t.Fatal("expected ForceAttemptHTTP2=false on HTTP1Client transport")
	}
	if tr.TLSNextProto == nil || len(tr.TLSNextProto) != 0 {
		t.Fatalf("expected non-nil empty TLSNextProto map to disable ALPN h2, got %#v", tr.TLSNextProto)
	}

	serverTransport := srv.Client().Transport.(*http.Transport)
	tr.TLSClientConfig = serverTransport.TLSClientConfig.Clone()

	resp, err := dc.Send(context.Background(), pekodex.HTTPRequest{
		Method:      http.MethodGet,
		URL:         srv.URL,
		PreferHTTP1: true,
	})
	if err != nil {
		t.Fatalf("Send with PreferHTTP1 failed: %v", err)
	}
	if resp.StatusCode != 200 {
		t.Fatalf("expected 200, got %d", resp.StatusCode)
	}
	if seenProto != "HTTP/1.1" {
		t.Fatalf("expected HTTP/1.1 when PreferHTTP1=true, got %q", seenProto)
	}
}

func TestMangaBallManifestHTTP1OriginAndUniversalFields(t *testing.T) {
	manifestPath := filepath.Join(testSourcesDir(), "sources", "mangaball.json")
	manifest, err := pekodex.LoadFile(manifestPath, "")
	if err != nil {
		t.Fatalf("LoadFile(mangaball.json): %v", err)
	}
	if !manifest.HTTP.PreferHTTP1 {
		t.Fatal("expected mangaball manifest http.preferHttp1 to be true")
	}
	if manifest.HTTP.Headers["Origin"] != "https://mangaball.net" {
		t.Fatalf("expected Origin header https://mangaball.net, got %q", manifest.HTTP.Headers["Origin"])
	}

	client := &captureHTTPClient{
		handler: func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
			return &pekodex.HTTPResponse{
				StatusCode: 200,
				Headers:    map[string]string{"content-type": "application/json"},
				FinalURL:   req.URL,
				Body: `{
					"data": {
						"id": "mb-1",
						"slug": "solo-leveling",
						"name": "Solo Leveling",
						"status": "completed",
						"originalLanguage": "ko",
						"publicationDemographic": "shounen",
						"availableTranslatedLanguages": ["pt-br", "en"],
						"is18plus": false,
						"is_hentai": false
					}
				}`,
			}, nil
		},
	}

	src := pekodex.NewSource(manifest, client, "pt-BR")
	manga, err := src.Details(context.Background(), pekodex.Manga{URL: "solo-leveling"}, "")
	if err != nil {
		t.Fatalf("Details failed: %v", err)
	}
	if len(client.requests) != 1 {
		t.Fatalf("expected 1 request, got %d", len(client.requests))
	}
	if !client.requests[0].PreferHTTP1 {
		t.Fatal("expected PreferHTTP1=true propagated to HTTPRequest")
	}
	if client.requests[0].Headers["Origin"] != "https://mangaball.net" {
		t.Fatalf("expected Origin header on outbound request, got %q", client.requests[0].Headers["Origin"])
	}
	if manga.ContentRating != pekodex.ContentRatingSafe {
		t.Fatalf("ContentRating: got %q, want %q", manga.ContentRating, pekodex.ContentRatingSafe)
	}
	if manga.Demographic != pekodex.DemographicShounen {
		t.Fatalf("Demographic: got %q, want %q", manga.Demographic, pekodex.DemographicShounen)
	}
	if manga.OriginalLanguage != "ko" {
		t.Fatalf("OriginalLanguage: got %q, want %q", manga.OriginalLanguage, "ko")
	}
	if !reflect.DeepEqual(manga.AvailableLanguages, []string{"pt-br", "en"}) {
		t.Fatalf("AvailableLanguages: got %v, want [pt-br en]", manga.AvailableLanguages)
	}
}

func TestMangaDexDataSaverAndUniversalFields(t *testing.T) {
	manifestPath := filepath.Join(testSourcesDir(), "sources", "mangadex.json")
	manifest, err := pekodex.LoadFile(manifestPath, "")
	if err != nil {
		t.Fatalf("LoadFile(mangadex.json): %v", err)
	}
	if ds, ok := manifest.Defaults["dataSaver"].(bool); !ok || ds {
		t.Fatalf("expected mangadex defaults.dataSaver=false, got %#v", manifest.Defaults["dataSaver"])
	}

	atHomeBody := `{
		"baseUrl": "https://uploads.mangadex.org",
		"chapter": {
			"hash": "abc123",
			"data": ["1.png", "2.png"],
			"dataSaver": ["1-saver.jpg", "2-saver.jpg"]
		}
	}`
	detailsBody := `{
		"data": {
			"id": "md-uuid-1",
			"attributes": {
				"title": {"en": "Frieren"},
				"description": {"pt-br": "Uma elfa."},
				"status": "ongoing",
				"contentRating": "suggestive",
				"publicationDemographic": "shounen",
				"originalLanguage": "ja",
				"availableTranslatedLanguages": ["pt-br", "en", "es"],
				"tags": []
			},
			"relationships": []
		}
	}`

	client := &captureHTTPClient{
		handler: func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
			body := detailsBody
			if strings.Contains(req.URL, "/at-home/server/") {
				body = atHomeBody
			}
			return &pekodex.HTTPResponse{
				StatusCode: 200,
				Headers:    map[string]string{"content-type": "application/json"},
				FinalURL:   req.URL,
				Body:       body,
			}, nil
		},
	}

	src := pekodex.NewSource(manifest, client, "pt-BR")

	pagesFull, err := src.Pages(context.Background(), pekodex.Chapter{URL: "ch-1"}, "pt-BR")
	if err != nil {
		t.Fatalf("Pages(full) failed: %v", err)
	}
	if len(pagesFull) != 2 || pagesFull[0].ImageURL != "https://uploads.mangadex.org/data/abc123/1.png" {
		t.Fatalf("unexpected full pages: %+v", pagesFull)
	}

	src.DefaultPreferences["dataSaver"] = true
	pagesSaver, err := src.Pages(context.Background(), pekodex.Chapter{URL: "ch-1"}, "pt-BR")
	if err != nil {
		t.Fatalf("Pages(dataSaver) failed: %v", err)
	}
	if len(pagesSaver) != 2 || pagesSaver[0].ImageURL != "https://uploads.mangadex.org/data-saver/abc123/1-saver.jpg" {
		t.Fatalf("unexpected dataSaver pages: %+v", pagesSaver)
	}

	manga, err := src.Details(context.Background(), pekodex.Manga{URL: "md-uuid-1", ID: "md-uuid-1"}, "pt-BR")
	if err != nil {
		t.Fatalf("Details failed: %v", err)
	}
	if manga.ContentRating != pekodex.ContentRatingSuggestive {
		t.Fatalf("ContentRating: got %q, want SUGGESTIVE", manga.ContentRating)
	}
	if manga.Demographic != pekodex.DemographicShounen {
		t.Fatalf("Demographic: got %q, want SHOUNEN", manga.Demographic)
	}
	if manga.OriginalLanguage != "ja" {
		t.Fatalf("OriginalLanguage: got %q, want ja", manga.OriginalLanguage)
	}
	if !reflect.DeepEqual(manga.AvailableLanguages, []string{"pt-br", "en", "es"}) {
		t.Fatalf("AvailableLanguages: got %v", manga.AvailableLanguages)
	}

	minimal := pekodex.Manga{URL: "x", Title: "X", SourceID: "test", Status: pekodex.StatusUnknown}
	rawJSON, err := json.Marshal(minimal)
	if err != nil {
		t.Fatalf("Marshal failed: %v", err)
	}
	var decoded map[string]any
	_ = json.Unmarshal(rawJSON, &decoded)
	for _, k := range []string{"contentRating", "demographic", "originalLanguage", "availableLanguages", "externalIds"} {
		if _, exists := decoded[k]; exists {
			t.Fatalf("expected %q to be omitted from JSON when empty, got %s", k, string(rawJSON))
		}
	}
}

func TestMangaDexExternalIDs(t *testing.T) {
	manifestPath := filepath.Join(testSourcesDir(), "sources", "mangadex.json")
	manifest, err := pekodex.LoadFile(manifestPath, "")
	if err != nil {
		t.Fatalf("LoadFile(mangadex.json): %v", err)
	}
	client := &captureHTTPClient{
		handler: func(req pekodex.HTTPRequest) (*pekodex.HTTPResponse, error) {
			return &pekodex.HTTPResponse{
				StatusCode: 200,
				Headers:    map[string]string{"content-type": "application/json"},
				FinalURL:   req.URL,
				Body: `{
					"data": {
						"id": "md-uuid-1",
						"attributes": {
							"title": {"en": "Frieren"},
							"status": "ongoing",
							"links": {"al": "118586", "mal": "126287", "mu": "165944", "kt": "56674"}
						},
						"relationships": []
					}
				}`,
			}, nil
		},
	}
	src := pekodex.NewSource(manifest, client, "pt-BR")
	manga, err := src.Details(context.Background(), pekodex.Manga{URL: "md-uuid-1", ID: "md-uuid-1"}, "pt-BR")
	if err != nil {
		t.Fatalf("Details failed: %v", err)
	}
	want := map[string]string{"al": "118586", "mal": "126287", "mu": "165944", "kt": "56674"}
	if !reflect.DeepEqual(manga.ExternalIDs, want) {
		t.Fatalf("ExternalIDs: got %v, want %v", manga.ExternalIDs, want)
	}
}
