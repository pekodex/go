package pekodex

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	numberRe = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
)

// ApplyTransforms sequentially applies a list of transform specs to value.
func ApplyTransforms(value any, steps []map[string]any, baseURL string) any {
	current := value
	for _, step := range steps {
		current = ApplyTransform(current, step, baseURL)
	}
	return current
}

// ApplyTransform applies a single declarative transform operation.
func ApplyTransform(value any, step map[string]any, baseURL string) any {
	op := strings.ToLower(strings.TrimSpace(toString(step["op"])))
	switch op {
	case "trim":
		if value == nil {
			return nil
		}
		return strings.TrimSpace(toString(value))

	case "replace":
		if value == nil {
			return nil
		}
		from := toString(step["from"])
		to := toString(step["to"])
		return strings.ReplaceAll(toString(value), from, to)

	case "prefixifnotstartswith":
		if value == nil {
			return nil
		}
		s := toString(value)
		if s == "" {
			return ""
		}
		check := toString(step["check"])
		prefix := toString(step["prefix"])
		if check != "" && strings.HasPrefix(s, check) {
			return s
		}
		return prefix + s

	case "stripbaseurl":
		if value == nil {
			return nil
		}
		s := strings.TrimSpace(toString(value))
		if s == "" {
			return ""
		}
		base := strings.TrimRight(baseURL, "/")
		if base != "" && strings.HasPrefix(s, base) {
			rest := strings.TrimPrefix(s, base)
			if rest == "" {
				return "/"
			}
			return rest
		}
		if u, err := url.Parse(s); err == nil && u.Scheme != "" {
			out := u.Path
			if u.RawQuery != "" {
				out += "?" + u.RawQuery
			}
			return out
		}
		return s

	case "urlresolve":
		if value == nil {
			return nil
		}
		s := strings.TrimSpace(toString(value))
		if s == "" {
			return ""
		}
		if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
			return s
		}
		base, err := url.Parse(baseURL)
		if err != nil {
			return s
		}
		ref, err := url.Parse(s)
		if err != nil {
			return s
		}
		return base.ResolveReference(ref).String()

	case "join":
		sep := toString(step["sep"])
		if sep == "" {
			if _, ok := step["sep"]; !ok {
				sep = ", "
			}
		}
		parts := toStringSlice(value)
		return strings.Join(parts, sep)

	case "first":
		switch v := value.(type) {
		case []any:
			if len(v) > 0 {
				return v[0]
			}
			return nil
		case []string:
			if len(v) > 0 {
				return v[0]
			}
			return nil
		default:
			return value
		}

	case "last":
		switch v := value.(type) {
		case []any:
			if len(v) > 0 {
				return v[len(v)-1]
			}
			return nil
		case []string:
			if len(v) > 0 {
				return v[len(v)-1]
			}
			return nil
		default:
			return value
		}

	case "parsenumber":
		if n, ok := ParseNumber(value); ok {
			return n
		}
		return nil

	case "regex", "regexextract":
		if value == nil {
			return nil
		}
		pattern := toString(step["pattern"])
		if pattern == "" {
			return ""
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return ""
		}
		group := 1
		if g, ok := toFloat(step["group"]); ok {
			group = int(g)
		}
		m := re.FindStringSubmatch(toString(value))
		if m == nil {
			return ""
		}
		if group >= 0 && group < len(m) {
			return m[group]
		}
		return m[0]

	case "regexreplace":
		if value == nil {
			return nil
		}
		pattern := toString(step["pattern"])
		to := toString(step["to"])
		re, err := regexp.Compile(pattern)
		if err != nil {
			return toString(value)
		}
		return re.ReplaceAllString(toString(value), to)

	case "parsedate":
		dateOrder := toString(step["dateOrder"])
		if dateOrder == "" {
			dateOrder = "dmy"
		}
		if t := ParseDateWithOptions(value, dateOrder, time.Time{}); t != nil {
			return *t
		}
		return nil

	case "mapvalues":
		raw := strings.ToLower(strings.TrimSpace(toString(value)))
		if values, ok := step["values"].(map[string]any); ok {
			for k, v := range values {
				if strings.ToLower(strings.TrimSpace(k)) == raw {
					return v
				}
			}
		}
		if def, ok := step["default"]; ok {
			return def
		}
		return value
	}
	return value
}

// ParseNumber extracts the first numeric value from a number or string (e.g. "Chapter 12.5" -> 12.5).
func ParseNumber(v any) (float64, bool) {
	if v == nil {
		return 0, false
	}
	if f, ok := toFloat(v); ok {
		return f, true
	}
	m := numberRe.FindString(toString(v))
	if m == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(m, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

// ParseDate parses ISO-8601, Unix timestamps, numeric slash/dot/dash dates,
// localized month names (EN, PT, ES, FR, DE, IT, RU), and multilingual relative strings.
func ParseDate(v any) *time.Time {
	return ParseDateWithOptions(v, "dmy", time.Time{})
}
