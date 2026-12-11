package pekodex

import (
	"strings"
	"sync"

	"github.com/PuerkitoBio/goquery"
	"golang.org/x/net/html"
)

type parsedHTMLCandidate struct {
	css  string
	mode string
}

var htmlSelectorCache sync.Map // map[string][]parsedHTMLCandidate

func compiledHTMLCandidates(selector string) []parsedHTMLCandidate {
	if cached, ok := htmlSelectorCache.Load(selector); ok {
		return cached.([]parsedHTMLCandidate)
	}
	alts := splitHTMLFallbacks(selector)
	out := make([]parsedHTMLCandidate, 0, len(alts))
	for _, alt := range alts {
		css, mode := splitSelectorMode(alt)
		out = append(out, parsedHTMLCandidate{css: css, mode: mode})
	}
	htmlSelectorCache.Store(selector, out)
	return out
}

// ParseHTMLDocument parses an HTML string into a goquery Document.
func ParseHTMLDocument(body string) (*goquery.Document, error) {
	return goquery.NewDocumentFromReader(strings.NewReader(body))
}

// SelectHTMLElements selects elements matching a CSS selector (supports `||` fallback chains).
func SelectHTMLElements(sel *goquery.Selection, selector string) []*goquery.Selection {
	for _, cand := range compiledHTMLCandidates(selector) {
		if cand.css == "" {
			continue
		}
		matches := sel.Find(cand.css)
		if matches.Length() > 0 {
			out := make([]*goquery.Selection, 0, matches.Length())
			matches.Each(func(_ int, s *goquery.Selection) {
				out = append(out, s)
			})
			return out
		}
	}
	return nil
}

// HTMLExists returns true if any fallback selector matches at least one element.
func HTMLExists(sel *goquery.Selection, selector string) bool {
	for _, cand := range compiledHTMLCandidates(selector) {
		if cand.css != "" && sel.Find(cand.css).Length() > 0 {
			return true
		}
	}
	return false
}

// ExtractHTMLValue extracts the first non-empty string using Pekodex HTML selector syntax
// (`css@attr`, `css::text`, `css::ownText`, `css::html`, `@attr` on self, and `||` fallbacks).
func ExtractHTMLValue(sel *goquery.Selection, selector string) string {
	for _, cand := range compiledHTMLCandidates(selector) {
		var target *goquery.Selection
		if cand.css == "" {
			target = sel
		} else {
			found := sel.Find(cand.css)
			if found.Length() == 0 {
				continue
			}
			target = found.First()
		}
		val := strings.TrimSpace(readNodeValue(target, cand.mode))
		if val != "" {
			return val
		}
	}
	return ""
}

// ExtractHTMLValues extracts all non-empty strings matching the first successful fallback selector.
func ExtractHTMLValues(sel *goquery.Selection, selector string) []string {
	for _, cand := range compiledHTMLCandidates(selector) {
		var out []string
		if cand.css == "" {
			if v := strings.TrimSpace(readNodeValue(sel, cand.mode)); v != "" {
				out = append(out, v)
			}
		} else {
			sel.Find(cand.css).Each(func(_ int, s *goquery.Selection) {
				if v := strings.TrimSpace(readNodeValue(s, cand.mode)); v != "" {
					out = append(out, v)
				}
			})
		}
		if len(out) > 0 {
			return out
		}
	}
	return nil
}

func splitHTMLFallbacks(selector string) []string {
	parts := strings.Split(selector, "||")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func splitSelectorMode(expr string) (css string, mode string) {
	if idx := strings.LastIndex(expr, "::"); idx >= 0 {
		return strings.TrimSpace(expr[:idx]), strings.TrimSpace(expr[idx:])
	}
	// Check for `@attr` (not inside attribute selector `[...]`)
	inBracket := false
	for i := len(expr) - 1; i >= 0; i-- {
		switch expr[i] {
		case ']':
			inBracket = true
		case '[':
			inBracket = false
		case '@':
			if !inBracket {
				return strings.TrimSpace(expr[:i]), strings.TrimSpace(expr[i:])
			}
		}
	}
	return strings.TrimSpace(expr), "::text"
}

func readNodeValue(sel *goquery.Selection, mode string) string {
	if sel == nil || sel.Length() == 0 {
		return ""
	}
	if strings.HasPrefix(mode, "@") {
		attr := strings.TrimPrefix(mode, "@")
		v, _ := sel.Attr(attr)
		return v
	}
	switch mode {
	case "::ownText":
		var sb strings.Builder
		for _, n := range sel.Nodes {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					sb.WriteString(c.Data)
				}
			}
		}
		return sb.String()
	case "::html":
		h, _ := sel.Html()
		return h
	default:
		return sel.Text()
	}
}
