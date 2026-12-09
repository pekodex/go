package tools

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type MultisrcGenerateOptions struct {
	HealthFilePath      string
	OutputDir           string
	Themes              map[string]bool
	IncludeNSFW         bool
	IncludeProtected    bool
	PresetsRelativePath string
}

type MultisrcGenerateReport struct {
	TotalScanned     int            `json:"totalScanned"`
	TotalGenerated   int            `json:"totalGenerated"`
	GeneratedByTheme map[string]int `json:"generatedByTheme"`
	GeneratedFiles   []string       `json:"generatedFiles"`
}

var (
	nonSlugRe    = regexp.MustCompile(`[^a-z0-9._-]+`)
	multiDashRe  = regexp.MustCompile(`-{2,}`)
	trimEdgeRe   = regexp.MustCompile(`^[^a-z0-9]+|[^a-z0-9]+$`)
)

// GenerateMultisrc generates lean Pekodex v1 source manifests extending shared theme presets
// from data/sources-health.json.
func GenerateMultisrc(opts MultisrcGenerateOptions) (*MultisrcGenerateReport, error) {
	if len(opts.Themes) == 0 {
		opts.Themes = map[string]bool{"madara": true, "mangathemesia": true}
	}
	if opts.PresetsRelativePath == "" {
		opts.PresetsRelativePath = "../../presets"
	}

	raw, err := os.ReadFile(opts.HealthFilePath)
	if err != nil {
		return nil, fmt.Errorf("health inventory not found: %w", err)
	}
	var doc struct {
		Extensions []map[string]any `json:"extensions"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("invalid sources-health.json: %w", err)
	}

	allowedStatuses := map[string]bool{"up": true}
	if opts.IncludeProtected {
		allowedStatuses["up_protected"] = true
	}

	report := &MultisrcGenerateReport{
		GeneratedByTheme: map[string]int{},
	}
	usedIDs := map[string]bool{}

	for _, ext := range doc.Extensions {
		report.TotalScanned++
		theme := strings.ToLower(strings.TrimSpace(strVal(ext["theme"])))
		if theme == "" || !opts.Themes[theme] {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(strVal(ext["status"])))
		if !allowedStatuses[status] {
			continue
		}
		cw := mapContentWarning(strVal(ext["contentWarning"]))
		if !opts.IncludeNSFW && cw == "NSFW" {
			continue
		}
		liveURLs := extractLiveURLs(ext["urls"], allowedStatuses)
		if len(liveURLs) == 0 {
			continue
		}
		rawID := strings.TrimSpace(strVal(ext["id"]))
		name := strings.TrimSpace(strVal(ext["name"]))
		if rawID == "" || name == "" {
			continue
		}
		id := sanitizeID(rawID)
		if id == "" {
			continue
		}
		if usedIDs[id] {
			suffix := 2
			for usedIDs[fmt.Sprintf("%s-%d", id, suffix)] {
				suffix++
			}
			id = fmt.Sprintf("%s-%d", id, suffix)
		}
		usedIDs[id] = true

		manifest := map[string]any{
			"schemaVersion":  1,
			"extends":        fmt.Sprintf("%s/%s.json", opts.PresetsRelativePath, theme),
			"id":             id,
			"name":           name,
			"baseUrl":        liveURLs[0],
			"languages":      extractLanguages(ext["languages"]),
			"contentWarning": cw,
		}
		if len(liveURLs) > 1 {
			manifest["mirrors"] = liveURLs[1:]
		}

		themeDir := filepath.Join(opts.OutputDir, theme)
		if err := os.MkdirAll(themeDir, 0o755); err != nil {
			return nil, err
		}
		outPath := filepath.Join(themeDir, id+".json")
		encoded, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(outPath, append(encoded, '\n'), 0o644); err != nil {
			return nil, err
		}

		report.GeneratedByTheme[theme]++
		report.GeneratedFiles = append(report.GeneratedFiles, outPath)
	}
	report.TotalGenerated = len(report.GeneratedFiles)
	return report, nil
}

func sanitizeID(raw string) string {
	s := strings.ToLower(strings.ReplaceAll(raw, "/", "-"))
	s = nonSlugRe.ReplaceAllString(s, "-")
	s = multiDashRe.ReplaceAllString(s, "-")
	return trimEdgeRe.ReplaceAllString(s, "")
}

func mapContentWarning(raw string) string {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "CONTENT_WARNING_NSFW", "NSFW":
		return "NSFW"
	case "CONTENT_WARNING_MIXED", "MIXED":
		return "MIXED"
	default:
		return "SAFE"
	}
}

func extractLanguages(raw any) []string {
	if list, ok := raw.([]any); ok {
		seen := map[string]bool{}
		var out []string
		for _, item := range list {
			s := strings.TrimSpace(strVal(item))
			if s != "" && !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return []string{"en"}
}

func extractLiveURLs(raw any, allowed map[string]bool) []string {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	var preferred, secondary []string
	seen := map[string]bool{}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(strVal(m["status"])))
		if !allowed[status] {
			continue
		}
		u := normalizeBaseURL(strVal(m["url"]))
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		if status == "up" {
			preferred = append(preferred, u)
		} else {
			secondary = append(secondary, u)
		}
	}
	return append(preferred, secondary...)
}

func normalizeBaseURL(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return s
}

func strVal(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}
