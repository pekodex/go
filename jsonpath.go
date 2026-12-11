package pekodex

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	jpFilterRe   = regexp.MustCompile(`^\?\(@\.([a-zA-Z0-9_\-]+)\s*==\s*['"]([^'"]*)['"]\)$`)
	jpTokenCache sync.Map // map[string][]jpToken
)

// EvalJSONPath evaluates a Pekodex JSONPath expression against root, returning a single value or slice.
func EvalJSONPath(root any, path string) any {
	p := strings.TrimSpace(path)
	if p == "" || p == "$" {
		return root
	}
	if strings.HasPrefix(p, "$.") {
		p = p[2:]
	} else if strings.HasPrefix(p, "$") {
		p = p[1:]
	}
	tokens := cachedTokenizeJSONPath(p)
	if len(tokens) == 0 {
		return root
	}
	results, fanned := evalJSONPathTokens([]any{root}, tokens)
	if fanned {
		return results
	}
	if len(results) == 0 {
		return nil
	}
	return results[0]
}

func cachedTokenizeJSONPath(path string) []jpToken {
	if cached, ok := jpTokenCache.Load(path); ok {
		return cached.([]jpToken)
	}
	tokens := tokenizeJSONPath(path)
	jpTokenCache.Store(path, tokens)
	return tokens
}

// EvalJSONPathList evaluates a JSONPath and always returns a slice of matched values.
func EvalJSONPathList(root any, path string) []any {
	p := strings.TrimSpace(path)
	if p == "" || p == "$" {
		if list, ok := root.([]any); ok {
			return list
		}
		if root == nil {
			return nil
		}
		return []any{root}
	}
	val := EvalJSONPath(root, p)
	if val == nil {
		return nil
	}
	if list, ok := val.([]any); ok {
		return list
	}
	return []any{val}
}

type jpToken struct {
	kind       string // "key", "wildcard", "index", "filter"
	key        string
	index      int
	filterKey  string
	filterVal  string
}

func tokenizeJSONPath(path string) []jpToken {
	var tokens []jpToken
	i := 0
	n := len(path)
	for i < n {
		if path[i] == '.' {
			i++
			continue
		}
		if path[i] == '[' {
			end := findMatchingBracket(path, i)
			if end < 0 {
				break
			}
			inner := strings.TrimSpace(path[i+1 : end])
			i = end + 1
			if inner == "*" {
				tokens = append(tokens, jpToken{kind: "wildcard"})
			} else if m := jpFilterRe.FindStringSubmatch(inner); m != nil {
				tokens = append(tokens, jpToken{kind: "filter", filterKey: m[1], filterVal: m[2]})
			} else if (strings.HasPrefix(inner, "'") && strings.HasSuffix(inner, "'")) ||
				(strings.HasPrefix(inner, `"`) && strings.HasSuffix(inner, `"`)) {
				tokens = append(tokens, jpToken{kind: "key", key: inner[1 : len(inner)-1]})
			} else if idx, err := strconv.Atoi(inner); err == nil {
				tokens = append(tokens, jpToken{kind: "index", index: idx})
			} else {
				tokens = append(tokens, jpToken{kind: "key", key: inner})
			}
			continue
		}
		start := i
		for i < n && path[i] != '.' && path[i] != '[' {
			i++
		}
		if i > start {
			tokens = append(tokens, jpToken{kind: "key", key: path[start:i]})
		}
	}
	return tokens
}

func findMatchingBracket(s string, open int) int {
	depth := 0
	var quote byte
	for i := open; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' {
			quote = ch
		} else if ch == '[' {
			depth++
		} else if ch == ']' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func evalJSONPathTokens(current []any, tokens []jpToken) ([]any, bool) {
	fanned := false
	nodes := current
	for _, tok := range tokens {
		var next []any
		switch tok.kind {
		case "key":
			for _, node := range nodes {
				if m, ok := node.(map[string]any); ok {
					if v, exists := m[tok.key]; exists && v != nil {
						next = append(next, v)
					}
				}
			}
		case "wildcard":
			fanned = true
			for _, node := range nodes {
				switch v := node.(type) {
				case []any:
					next = append(next, v...)
				case map[string]any:
					for _, mv := range v {
						next = append(next, mv)
					}
				}
			}
		case "index":
			for _, node := range nodes {
				if list, ok := node.([]any); ok {
					idx := tok.index
					if idx < 0 {
						idx = len(list) + idx
					}
					if idx >= 0 && idx < len(list) {
						next = append(next, list[idx])
					}
				}
			}
		case "filter":
			fanned = true
			for _, node := range nodes {
				if list, ok := node.([]any); ok {
					for _, item := range list {
						if m, ok := item.(map[string]any); ok {
							if toString(m[tok.filterKey]) == tok.filterVal {
								next = append(next, item)
							}
						}
					}
				}
			}
		}
		nodes = next
		if len(nodes) == 0 {
			break
		}
	}
	return nodes, fanned
}
