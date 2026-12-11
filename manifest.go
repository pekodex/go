package pekodex

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// PresetResolver loads a base preset raw JSON map when a manifest declares "extends".
type PresetResolver func(presetRef string) (map[string]any, error)

// SourceManifest describes a declarative Pekodex v1 source.
type SourceManifest struct {
	SchemaVersion  int                        `json:"schemaVersion"`
	ID             string                     `json:"id"`
	Name           string                     `json:"name"`
	BaseURL        string                     `json:"baseUrl"`
	Mirrors        []string                   `json:"mirrors,omitempty"`
	Languages      []string                   `json:"languages,omitempty"`
	LangMap        map[string][]string        `json:"langMap,omitempty"`
	ContentWarning string                     `json:"contentWarning,omitempty"`
	HTTP           HTTPConfig                 `json:"http,omitempty"`
	ImageHeaders   []ImageHeaderRule          `json:"imageHeaders,omitempty"`
	WebURLs        WebURLTemplates            `json:"webUrls,omitempty"`
	Filters        []FilterDefinition         `json:"filters,omitempty"`
	Operations     map[string]*OperationSpec  `json:"operations"`
	Defaults       map[string]any             `json:"defaults,omitempty"`
}

// ResolveSiteLanguages maps an app language code (e.g. "pt-BR") to site codes.
func (m *SourceManifest) ResolveSiteLanguages(language string) []string {
	target := strings.TrimSpace(language)
	if target == "" && len(m.Languages) > 0 {
		target = m.Languages[0]
	}
	if target == "" {
		target = "en"
	}
	if vals, ok := m.LangMap[target]; ok && len(vals) > 0 {
		return vals
	}
	lower := strings.ToLower(target)
	for k, vals := range m.LangMap {
		if strings.ToLower(k) == lower && len(vals) > 0 {
			return vals
		}
	}
	return []string{target}
}

type HTTPConfig struct {
	Headers               map[string]string `json:"headers,omitempty"`
	StrictJSONContentType bool              `json:"strictJsonContentType,omitempty"`
	PreferHTTP1           bool              `json:"preferHttp1,omitempty"`
	RateLimitPerSecond    float64           `json:"rateLimitPerSecond,omitempty"`
	TimeoutSeconds        int               `json:"timeoutSeconds,omitempty"`
}

type ImageHeaderRule struct {
	HostSuffixes []string          `json:"hostSuffixes,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
}

func (r ImageHeaderRule) MatchesHost(host string) bool {
	if len(r.HostSuffixes) == 0 {
		return true
	}
	lower := strings.ToLower(host)
	for _, s := range r.HostSuffixes {
		sl := strings.ToLower(s)
		if lower == sl || strings.HasSuffix(lower, "."+sl) {
			return true
		}
	}
	return false
}

type WebURLTemplates struct {
	Manga   string `json:"manga,omitempty"`
	Chapter string `json:"chapter,omitempty"`
}

type EnsureStep struct {
	IfMissing string `json:"ifMissing"`
	Run       string `json:"run"`
}

type FireAndForgetSpec struct {
	Method   string            `json:"method"`
	Path     string            `json:"path"`
	Headers  map[string]string `json:"headers,omitempty"`
	Query    map[string]any    `json:"query,omitempty"`
	Body     any               `json:"body,omitempty"`
	BodyType string            `json:"bodyType,omitempty"`
}

type PaginationSpec struct {
	Enabled         bool   `json:"enabled"`
	MaxPages        int    `json:"maxPages"`
	StartPage       int    `json:"startPage"`
	PageSize        int    `json:"pageSize"`
	HasNextPage     string `json:"hasNextPage,omitempty"`
	HasNextSelector string `json:"hasNextSelector,omitempty"`
	NextURLSelector string `json:"nextUrlSelector,omitempty"`
	NextURLPath     string `json:"nextUrlPath,omitempty"`
}

type CacheHint struct {
	TTLSeconds                  int      `json:"ttlSeconds,omitempty"`
	StaleWhileRevalidateSeconds int      `json:"staleWhileRevalidateSeconds,omitempty"`
	EphemeralUrls               bool     `json:"ephemeralUrls,omitempty"`
	ReadOnly                    *bool    `json:"readOnly,omitempty"`
	VaryBy                      []string `json:"varyBy,omitempty"`
}

type OperationSpec struct {
	DelegateTo         string             `json:"delegateTo,omitempty"`
	OverrideVars       map[string]any     `json:"overrideVars,omitempty"`
	Ensure             []EnsureStep       `json:"ensure,omitempty"`
	Method             string             `json:"method,omitempty"`
	Path               string             `json:"path,omitempty"`
	Headers            map[string]string  `json:"headers,omitempty"`
	Query              map[string]any     `json:"query,omitempty"`
	Body               any                `json:"body,omitempty"`
	BodyType           string             `json:"bodyType,omitempty"`
	ResponseType       string             `json:"responseType,omitempty"`
	Root               string             `json:"root,omitempty"`
	Items              string             `json:"items,omitempty"`
	Filter             string             `json:"filter,omitempty"`
	HasNextPage        string             `json:"hasNextPage,omitempty"`
	HasNextSelector    string             `json:"hasNextSelector,omitempty"`
	NextCursor         string             `json:"nextCursor,omitempty"`
	ReverseItems       bool               `json:"reverseItems,omitempty"`
	Pagination         *PaginationSpec    `json:"pagination,omitempty"`
	Cache              *CacheHint         `json:"cache,omitempty"`
	Map                map[string]any     `json:"map,omitempty"`
	AfterFireAndForget *FireAndForgetSpec `json:"afterFireAndForget,omitempty"`
}

// LoadFile reads a manifest file from disk, resolving relative "extends" presets.
func LoadFile(filePath string, presetsDir string) (*SourceManifest, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, &ManifestError{Message: fmt.Sprintf("manifest file not found: %s", filePath), Cause: err}
	}
	parentDir := filepath.Dir(filePath)
	return ParseBytes(data, filePresetResolver(parentDir, presetsDir))
}

func filePresetResolver(parentDir, presetsDir string) PresetResolver {
	return func(ref string) (map[string]any, error) {
		candidates := []string{
			filepath.Join(parentDir, ref),
		}
		if !strings.HasSuffix(ref, ".json") {
			candidates = append(candidates, filepath.Join(parentDir, ref+".json"))
		}
		if presetsDir != "" {
			candidates = append(candidates, filepath.Join(presetsDir, ref))
			if !strings.HasSuffix(ref, ".json") {
				candidates = append(candidates, filepath.Join(presetsDir, ref+".json"))
			}
		}
		for _, c := range candidates {
			b, err := os.ReadFile(c)
			if err == nil {
				var m map[string]any
				if err := json.Unmarshal(b, &m); err != nil {
					return nil, err
				}
				return m, nil
			}
		}
		return nil, nil
	}
}

// ParseBytes parses a JSON manifest byte slice, resolving any "extends" inheritance.
func ParseBytes(raw []byte, resolver PresetResolver) (*SourceManifest, error) {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, &ManifestError{Message: "invalid JSON manifest: " + err.Error(), Cause: err}
	}
	if m == nil {
		return nil, &ManifestError{Message: "root of manifest JSON must be an object"}
	}
	return ParseMap(m, resolver)
}

// ParseMap resolves inheritance and builds a validated SourceManifest.
func ParseMap(raw map[string]any, resolver PresetResolver) (*SourceManifest, error) {
	resolved, err := ResolveInheritanceMap(raw, resolver, map[string]bool{})
	if err != nil {
		return nil, err
	}
	return manifestFromMap(resolved)
}

// ResolveInheritanceMap recursively resolves "extends" using deep merge.
func ResolveInheritanceMap(child map[string]any, resolver PresetResolver, visited map[string]bool) (map[string]any, error) {
	parentRef := strings.TrimSpace(toString(child["extends"]))
	if parentRef == "" {
		return child, nil
	}
	if visited[parentRef] {
		return nil, &ManifestError{Message: fmt.Sprintf("circular \"extends\" reference detected: %s", parentRef)}
	}
	visited[parentRef] = true
	if resolver == nil {
		return nil, &ManifestError{Message: fmt.Sprintf("manifest declares \"extends\": %q, but no PresetResolver was provided", parentRef)}
	}
	baseRaw, err := resolver(parentRef)
	if err != nil {
		return nil, &ManifestError{Message: fmt.Sprintf("failed to load preset %q: %v", parentRef, err), Cause: err}
	}
	if baseRaw == nil {
		return nil, &ManifestError{Message: fmt.Sprintf("referenced preset not found: %q", parentRef)}
	}
	resolvedBase, err := ResolveInheritanceMap(baseRaw, resolver, visited)
	if err != nil {
		return nil, err
	}
	merged := DeepMerge(resolvedBase, child)
	delete(merged, "extends")
	return merged, nil
}

// DeepMerge recursively merges two JSON maps. Maps merge; slices and scalars override.
func DeepMerge(base, override map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, newVal := range override {
		if oldMap, okOld := out[k].(map[string]any); okOld {
			if newMap, okNew := newVal.(map[string]any); okNew {
				out[k] = DeepMerge(oldMap, newMap)
				continue
			}
		}
		out[k] = newVal
	}
	return out
}

func manifestFromMap(raw map[string]any) (*SourceManifest, error) {
	schemaVersion := 1
	if v, ok := raw["schemaVersion"]; ok {
		if n, ok := toFloat(v); ok {
			schemaVersion = int(n)
		} else {
			schemaVersion = 0
		}
	}
	id := strings.TrimSpace(toString(raw["id"]))
	name := strings.TrimSpace(toString(raw["name"]))
	baseURL := strings.TrimRight(strings.TrimSpace(toString(raw["baseUrl"])), "/")

	if schemaVersion != 1 {
		return nil, &ManifestError{SourceID: id, Message: fmt.Sprintf("unsupported schemaVersion: %d (expected 1)", schemaVersion)}
	}
	if id == "" {
		return nil, &ManifestError{Message: `manifest is missing required field "id"`}
	}
	if name == "" {
		return nil, &ManifestError{SourceID: id, Message: `manifest is missing required field "name"`}
	}
	if baseURL == "" {
		return nil, &ManifestError{SourceID: id, Message: `manifest is missing required field "baseUrl"`}
	}

	b, err := json.Marshal(raw)
	if err != nil {
		return nil, &ManifestError{SourceID: id, Message: err.Error(), Cause: err}
	}
	var m SourceManifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, &ManifestError{SourceID: id, Message: err.Error(), Cause: err}
	}

	m.ID = id
	m.Name = name
	m.BaseURL = baseURL
	if m.ContentWarning == "" {
		m.ContentWarning = "SAFE"
	}
	if m.HTTP.TimeoutSeconds <= 0 {
		m.HTTP.TimeoutSeconds = 20
	}
	if len(m.Languages) == 0 {
		if len(m.LangMap) > 0 {
			for k := range m.LangMap {
				m.Languages = append(m.Languages, k)
			}
		} else {
			m.Languages = []string{"en"}
		}
	}
	for i, mirror := range m.Mirrors {
		m.Mirrors[i] = strings.TrimRight(strings.TrimSpace(mirror), "/")
	}
	if m.Operations == nil {
		m.Operations = map[string]*OperationSpec{}
	}
	for _, op := range m.Operations {
		if op == nil {
			continue
		}
		if op.Method == "" {
			op.Method = "GET"
		} else {
			op.Method = strings.ToUpper(op.Method)
		}
		if op.ResponseType == "" {
			op.ResponseType = "json"
		} else {
			op.ResponseType = strings.ToLower(op.ResponseType)
		}
		if op.BodyType == "" {
			if op.Body != nil {
				op.BodyType = "json"
			} else {
				op.BodyType = "none"
			}
		}
		if op.Pagination != nil {
			if rawOp, ok := raw["operations"].(map[string]any); ok {
				_ = rawOp
			}
			if op.Pagination.MaxPages <= 0 {
				op.Pagination.MaxPages = 20
			}
		}
		if op.AfterFireAndForget != nil && op.AfterFireAndForget.Method == "" {
			op.AfterFireAndForget.Method = "POST"
		}
	}
	// Preserve pagination.enabled default=true when omitted in JSON.
	if rawOps, ok := raw["operations"].(map[string]any); ok {
		for opName, rawOp := range rawOps {
			opMap, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			pagMap, ok := opMap["pagination"].(map[string]any)
			if !ok {
				continue
			}
			if op := m.Operations[opName]; op != nil && op.Pagination != nil {
				if _, hasEnabled := pagMap["enabled"]; !hasEnabled {
					op.Pagination.Enabled = true
				}
				if _, hasStart := pagMap["startPage"]; !hasStart {
					op.Pagination.StartPage = 1
				}
			}
		}
	}
	return &m, nil
}
