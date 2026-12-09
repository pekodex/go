package pekodex

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

type ValidationSeverity string

const (
	SeverityError   ValidationSeverity = "ERROR"
	SeverityWarning ValidationSeverity = "WARNING"
)

type ValidationIssue struct {
	Severity ValidationSeverity `json:"severity"`
	Path     string             `json:"path"`
	Message  string             `json:"message"`
}

func (i ValidationIssue) String() string {
	return fmt.Sprintf("[%s] %s: %s", i.Severity, i.Path, i.Message)
}

type ValidationResult struct {
	SourcePath string            `json:"sourcePath,omitempty"`
	SourceID   string            `json:"sourceId,omitempty"`
	Issues     []ValidationIssue `json:"issues"`
}

func (r ValidationResult) Errors() []ValidationIssue {
	var out []ValidationIssue
	for _, i := range r.Issues {
		if i.Severity == SeverityError {
			out = append(out, i)
		}
	}
	return out
}

func (r ValidationResult) Warnings() []ValidationIssue {
	var out []ValidationIssue
	for _, i := range r.Issues {
		if i.Severity == SeverityWarning {
			out = append(out, i)
		}
	}
	return out
}

func (r ValidationResult) IsValid() bool { return len(r.Errors()) == 0 }

var (
	idPattern            = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]*$`)
	validMethods         = map[string]bool{"GET": true, "POST": true, "PUT": true, "PATCH": true, "DELETE": true}
	validResponseTypes   = map[string]bool{"json": true, "html": true}
	validContentWarnings = map[string]bool{"SAFE": true, "MIXED": true, "NSFW": true}
	validBodyTypes       = map[string]bool{"none": true, "json": true, "form": true, "text": true}
	requiredCoreOps      = []string{"details", "chapters", "pages"}
	listingOps           = []string{"popular", "latest", "search"}
)

// ValidateFile validates a Pekodex v1 manifest JSON file on disk, resolving relative `extends`.
func ValidateFile(filePath, presetsDir string) ValidationResult {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return ValidationResult{
			SourcePath: filePath,
			Issues: []ValidationIssue{{
				Severity: SeverityError,
				Path:     "$",
				Message:  "file not found: " + filePath,
			}},
		}
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return ValidationResult{
			SourcePath: filePath,
			Issues: []ValidationIssue{{
				Severity: SeverityError,
				Path:     "$",
				Message:  "invalid JSON syntax: " + err.Error(),
			}},
		}
	}
	if decoded == nil {
		return ValidationResult{
			SourcePath: filePath,
			Issues: []ValidationIssue{{
				Severity: SeverityError,
				Path:     "$",
				Message:  "root of manifest JSON must be an object",
			}},
		}
	}
	return ValidateMap(decoded, filePresetResolver(filepath.Dir(filePath), presetsDir), filePath)
}

// ValidateMap validates a decoded manifest JSON map (including `extends` inheritance).
func ValidateMap(raw map[string]any, resolver PresetResolver, sourcePath string) ValidationResult {
	var issues []ValidationIssue
	rawID := strings.TrimSpace(toString(raw["id"]))

	resolved, err := ResolveInheritanceMap(raw, resolver, map[string]bool{})
	if err != nil {
		issues = append(issues, ValidationIssue{
			Severity: SeverityError,
			Path:     "extends",
			Message:  err.Error(),
		})
		return ValidationResult{SourcePath: sourcePath, SourceID: rawID, Issues: issues}
	}

	id := strings.TrimSpace(toString(resolved["id"]))
	name := strings.TrimSpace(toString(resolved["name"]))
	baseURL := strings.TrimSpace(toString(resolved["baseUrl"]))

	sv, okSV := toFloat(resolved["schemaVersion"])
	if !okSV || int(sv) != 1 || sv != 1 {
		issues = append(issues, ValidationIssue{
			Severity: SeverityError,
			Path:     "schemaVersion",
			Message:  fmt.Sprintf("expected integer schemaVersion 1, got %v", resolved["schemaVersion"]),
		})
	}
	if id == "" {
		issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "id", Message: `missing required field "id"`})
	} else if !idPattern.MatchString(id) {
		issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "id", Message: fmt.Sprintf("invalid id %q", id)})
	}
	if name == "" {
		issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "name", Message: `missing required field "name"`})
	}
	if !isValidHTTPURL(baseURL) {
		issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "baseUrl", Message: fmt.Sprintf("invalid or missing baseUrl %q", baseURL)})
	}

	if rawMirrors, exists := resolved["mirrors"]; exists && rawMirrors != nil {
		list, ok := rawMirrors.([]any)
		if !ok {
			issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "mirrors", Message: `expected "mirrors" to be an array`})
		} else {
			for i, item := range list {
				if !isValidHTTPURL(strings.TrimSpace(toString(item))) {
					issues = append(issues, ValidationIssue{Severity: SeverityError, Path: fmt.Sprintf("mirrors[%d]", i), Message: fmt.Sprintf("invalid mirror URL %q", toString(item))})
				}
			}
		}
	}

	if cw, exists := resolved["contentWarning"]; exists && cw != nil {
		cws := toString(cw)
		if !validContentWarnings[cws] {
			issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "contentWarning", Message: fmt.Sprintf("invalid contentWarning %q", cws)})
		}
	}

	if webURLs, ok := resolved["webUrls"].(map[string]any); ok {
		for k, v := range webURLs {
			checkTemplateBalance(v, "webUrls."+k, &issues)
		}
	}

	rawOps, okOps := resolved["operations"].(map[string]any)
	if !okOps || len(rawOps) == 0 {
		issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "operations", Message: `manifest must declare at least one operation in "operations"`})
	} else {
		for _, req := range requiredCoreOps {
			if _, ok := rawOps[req]; !ok {
				issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "operations." + req, Message: fmt.Sprintf("missing required core operation %q", req)})
			}
		}
		hasListing := false
		for _, l := range listingOps {
			if _, ok := rawOps[l]; ok {
				hasListing = true
				break
			}
		}
		if !hasListing {
			issues = append(issues, ValidationIssue{Severity: SeverityWarning, Path: "operations", Message: "manifest defines none of popular/latest/search"})
		}
		for opName, opVal := range rawOps {
			opMap, ok := opVal.(map[string]any)
			if !ok {
				issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "operations." + opName, Message: "operation must be a JSON object"})
				continue
			}
			validateOperation(opName, opMap, rawOps, &issues)
		}
	}

	if len(ValidationResult{Issues: issues}.Errors()) == 0 {
		if _, err := ParseMap(raw, resolver); err != nil {
			issues = append(issues, ValidationIssue{Severity: SeverityError, Path: "$", Message: "loader parse failed: " + err.Error()})
		}
	}

	finalID := id
	if finalID == "" {
		finalID = rawID
	}
	return ValidationResult{SourcePath: sourcePath, SourceID: finalID, Issues: issues}
}

func validateOperation(opName string, op map[string]any, allOps map[string]any, issues *[]ValidationIssue) {
	opPath := "operations." + opName
	if delegateTo := strings.TrimSpace(toString(op["delegateTo"])); delegateTo != "" {
		if delegateTo == opName {
			*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".delegateTo", Message: "operation cannot delegate to itself"})
		} else if _, ok := allOps[delegateTo]; !ok {
			*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".delegateTo", Message: fmt.Sprintf("delegated target %q does not exist", delegateTo)})
		}
		return
	}

	method := strings.ToUpper(toString(op["method"]))
	if method == "" {
		method = "GET"
	}
	if !validMethods[method] {
		*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".method", Message: fmt.Sprintf("unsupported HTTP method %q", method)})
	}

	path := strings.TrimSpace(toString(op["path"]))
	if path == "" {
		*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".path", Message: `missing non-empty "path"`})
	} else {
		checkTemplateBalance(path, opPath+".path", issues)
	}

	respType := strings.ToLower(toString(op["responseType"]))
	if respType == "" {
		respType = "json"
	}
	if !validResponseTypes[respType] {
		*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".responseType", Message: fmt.Sprintf("invalid responseType %q", respType)})
	}

	if bt := strings.ToLower(toString(op["bodyType"])); bt != "" && !validBodyTypes[bt] {
		*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".bodyType", Message: fmt.Sprintf("invalid bodyType %q", bt)})
	}

	if m, ok := op["map"].(map[string]any); !ok || len(m) == 0 {
		*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".map", Message: `must define a non-empty "map" object`})
	} else {
		checkTemplateBalance(m, opPath+".map", issues)
	}

	checkTemplateBalance(op["query"], opPath+".query", issues)
	checkTemplateBalance(op["headers"], opPath+".headers", issues)
	checkTemplateBalance(op["body"], opPath+".body", issues)
	checkTemplateBalance(op["items"], opPath+".items", issues)

	if rawEnsure, ok := op["ensure"].([]any); ok {
		for i, item := range rawEnsure {
			step, ok := item.(map[string]any)
			if !ok {
				*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: fmt.Sprintf("%s.ensure[%d]", opPath, i), Message: "ensure step must be an object"})
				continue
			}
			if strings.TrimSpace(toString(step["ifMissing"])) == "" {
				*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: fmt.Sprintf("%s.ensure[%d].ifMissing", opPath, i), Message: `missing "ifMissing" path`})
			}
			run := strings.TrimSpace(toString(step["run"]))
			if run == "" || allOps[run] == nil {
				*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: fmt.Sprintf("%s.ensure[%d].run", opPath, i), Message: fmt.Sprintf("referenced ensure operation %q does not exist", run)})
			}
		}
	}

	if pag, ok := op["pagination"].(map[string]any); ok {
		if mp, exists := pag["maxPages"]; exists && mp != nil {
			f, okF := toFloat(mp)
			if !okF || f < 1 || f > 200 {
				*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".pagination.maxPages", Message: "maxPages must be between 1 and 200"})
			}
		}
		if sp, exists := pag["startPage"]; exists && sp != nil {
			f, okF := toFloat(sp)
			if !okF || f < 0 {
				*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".pagination.startPage", Message: "startPage must be >= 0"})
			}
		}
		if ps, exists := pag["pageSize"]; exists && ps != nil {
			f, okF := toFloat(ps)
			if !okF || f < 0 {
				*issues = append(*issues, ValidationIssue{Severity: SeverityError, Path: opPath + ".pagination.pageSize", Message: "pageSize must be >= 0"})
			}
		}
		enabled := true
		if b, okB := pag["enabled"].(bool); okB {
			enabled = b
		}
		hasCont := false
		for _, v := range []any{pag["hasNextPage"], pag["hasNextSelector"], pag["nextUrlSelector"], pag["nextUrlPath"], op["hasNextPage"], op["hasNextSelector"]} {
			if strings.TrimSpace(toString(v)) != "" {
				hasCont = true
				break
			}
		}
		if enabled && !hasCont {
			*issues = append(*issues, ValidationIssue{Severity: SeverityWarning, Path: opPath + ".pagination", Message: "pagination is enabled without hasNextPage/hasNextSelector/nextUrlSelector/nextUrlPath"})
		}
	}
}

func checkTemplateBalance(val any, path string, issues *[]ValidationIssue) {
	switch v := val.(type) {
	case string:
		if strings.Count(v, "{{") != strings.Count(v, "}}") {
			*issues = append(*issues, ValidationIssue{
				Severity: SeverityError,
				Path:     path,
				Message:  fmt.Sprintf(`unbalanced template braces "{{ ... }}" in %q`, v),
			})
		}
	case map[string]any:
		for k, item := range v {
			checkTemplateBalance(item, path+"."+k, issues)
		}
	case []any:
		for i, item := range v {
			checkTemplateBalance(item, fmt.Sprintf("%s[%d]", path, i), issues)
		}
	}
}

func isValidHTTPURL(raw string) bool {
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}
