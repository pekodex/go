package pekodex

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	numberRe   = regexp.MustCompile(`-?\d+(?:\.\d+)?`)
	relativeRe = regexp.MustCompile(`(?i)(\d+)\s*(second|sec|min|minute|hour|hr|day|week|month|year)`)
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

	case "parsedate":
		if t := ParseDate(value); t != nil {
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

// ParseDate parses ISO-8601, common date formats, Unix timestamps, or relative strings ("2 days ago").
func ParseDate(v any) *time.Time {
	if v == nil {
		return nil
	}
	if t, ok := v.(time.Time); ok {
		return &t
	}
	if f, ok := toFloat(v); ok {
		sec := int64(f)
		if sec > 1_000_000_000_000 {
			t := time.UnixMilli(sec).UTC()
			return &t
		}
		if sec > 1_000_000_000 {
			t := time.Unix(sec, 0).UTC()
			return &t
		}
	}
	s := strings.TrimSpace(toString(v))
	if s == "" {
		return nil
	}
	layouts := []string{
		time.RFC3339,
		time.RFC3339Nano,
		"2006-01-02 15:04:05",
		"2006-01-02",
		"January 2, 2006",
		"Jan 2, 2006",
		"02/01/2006",
		"2006/01/02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u
		}
	}
	if m := relativeRe.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err == nil {
			now := time.Now().UTC()
			unit := strings.ToLower(m[2])
			var t time.Time
			switch {
			case strings.HasPrefix(unit, "sec"):
				t = now.Add(-time.Duration(n) * time.Second)
			case strings.HasPrefix(unit, "min"):
				t = now.Add(-time.Duration(n) * time.Minute)
			case strings.HasPrefix(unit, "hour"), strings.HasPrefix(unit, "hr"):
				t = now.Add(-time.Duration(n) * time.Hour)
			case strings.HasPrefix(unit, "day"):
				t = now.AddDate(0, 0, -n)
			case strings.HasPrefix(unit, "week"):
				t = now.AddDate(0, 0, -n*7)
			case strings.HasPrefix(unit, "month"):
				t = now.AddDate(0, -n, 0)
			case strings.HasPrefix(unit, "year"):
				t = now.AddDate(-n, 0, 0)
			}
			if !t.IsZero() {
				return &t
			}
		}
	}
	return nil
}
