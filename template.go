package pekodex

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var templateRegexCache sync.Map // map[string]*regexp.Regexp

func cachedCompileRegex(pattern string) (*regexp.Regexp, error) {
	if cached, ok := templateRegexCache.Load(pattern); ok {
		return cached.(*regexp.Regexp), nil
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil, err
	}
	templateRegexCache.Store(pattern, re)
	return re, nil
}

// OmitSentinel indicates that a template expression evaluated to `omit` / `omitIfBlank`.
type OmitSentinel struct{}

// Omit is the singleton sentinel returned when a query param or body field should be omitted.
var Omit = OmitSentinel{}

// RenderTemplate renders a string containing zero or more `{{ expr }}` placeholders.
// When the entire string is a single `{{ expr }}`, the typed value (including Omit or []string) is returned.
func RenderTemplate(tpl string, ctx map[string]any, root any) any {
	trimmed := strings.TrimSpace(tpl)
	if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") &&
		strings.Count(trimmed, "{{") == 1 && strings.Count(trimmed, "}}") == 1 {
		inner := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
		return evalExpr(inner, ctx, root)
	}
	if !strings.Contains(tpl, "{{") {
		return tpl
	}

	var sb strings.Builder
	i := 0
	for i < len(tpl) {
		open := strings.Index(tpl[i:], "{{")
		if open < 0 {
			sb.WriteString(tpl[i:])
			break
		}
		sb.WriteString(tpl[i : i+open])
		start := i + open + 2
		closeIdx := strings.Index(tpl[start:], "}}")
		if closeIdx < 0 {
			sb.WriteString(tpl[i+open:])
			break
		}
		expr := strings.TrimSpace(tpl[start : start+closeIdx])
		val := evalExpr(expr, ctx, root)
		if _, isOmit := val.(OmitSentinel); !isOmit && val != nil {
			sb.WriteString(toString(val))
		}
		i = start + closeIdx + 2
	}
	return sb.String()
}

// EvalBool evaluates a boolean expression (e.g. "$.offset + $.limit < $.total" or "$.lang in siteLang").
func EvalBool(expr string, ctx map[string]any, root any) bool {
	return isTruthy(evalExpr(strings.TrimSpace(expr), ctx, root))
}

// LookupPath resolves a dotted path such as "manga.memo.id" inside ctx.
func LookupPath(ctx map[string]any, path string) any {
	parts := strings.Split(strings.TrimSpace(path), ".")
	var cur any = ctx
	for _, p := range parts {
		if p == "" {
			continue
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = m[p]
		if cur == nil {
			return nil
		}
	}
	return cur
}

func evalExpr(expr string, ctx map[string]any, root any) any {
	s := strings.TrimSpace(expr)
	if s == "" {
		return ""
	}
	// Strip outer matching parentheses
	for strings.HasPrefix(s, "(") && strings.HasSuffix(s, ")") && matchingParenIndex(s, 0) == len(s)-1 {
		s = strings.TrimSpace(s[1 : len(s)-1])
	}

	// 1. Ternary `cond ? a : b`
	if qIdx, cIdx := findTopLevelTernary(s); qIdx > 0 && cIdx > qIdx {
		cond := evalExpr(s[:qIdx], ctx, root)
		if isTruthy(cond) {
			return evalExpr(s[qIdx+1:cIdx], ctx, root)
		}
		return evalExpr(s[cIdx+1:], ctx, root)
	}

	// 2. Pipes `expr | filter1 | filter2(arg)` (single `|`, not `||`)
	if pipeParts := splitTopLevelPipes(s); len(pipeParts) > 1 {
		val := evalExpr(pipeParts[0], ctx, root)
		for _, stage := range pipeParts[1:] {
			val = applyPipe(val, strings.TrimSpace(stage), ctx, root)
		}
		return val
	}

	// 3. Logical OR `||`
	if parts := splitTopLevelOp(s, "||"); len(parts) > 1 {
		for _, p := range parts {
			if isTruthy(evalExpr(p, ctx, root)) {
				return true
			}
		}
		return false
	}

	// 4. Logical AND `&&`
	if parts := splitTopLevelOp(s, "&&"); len(parts) > 1 {
		for _, p := range parts {
			if !isTruthy(evalExpr(p, ctx, root)) {
				return false
			}
		}
		return true
	}

	// 5. Membership `x in y`
	if idx := findTopLevelKeyword(s, " in "); idx > 0 {
		left := evalExpr(s[:idx], ctx, root)
		right := evalExpr(s[idx+4:], ctx, root)
		needle := strings.ToLower(strings.TrimSpace(toString(left)))
		for _, item := range toStringSlice(right) {
			if strings.ToLower(strings.TrimSpace(item)) == needle {
				return true
			}
		}
		return false
	}

	// 6. Comparisons: ==, !=, <=, >=, <, >
	for _, op := range []string{"==", "!=", "<=", ">=", "<", ">"} {
		if idx := findTopLevelBinaryOp(s, op); idx > 0 {
			left := evalExpr(s[:idx], ctx, root)
			right := evalExpr(s[idx+len(op):], ctx, root)
			return compareValues(left, right, op)
		}
	}

	// 7. Addition / String concatenation / Subtraction
	if idx, op := findLastTopLevelAddSub(s); idx > 0 {
		left := evalExpr(s[:idx], ctx, root)
		right := evalExpr(s[idx+1:], ctx, root)
		if op == '+' {
			lf, lok := toFloat(left)
			rf, rok := toFloat(right)
			if lok && rok {
				return lf + rf
			}
			return toString(left) + toString(right)
		}
		lf, _ := toFloat(left)
		rf, _ := toFloat(right)
		return lf - rf
	}

	// 8. Multiplication / Division
	if idx, op := findLastTopLevelMulDiv(s); idx > 0 {
		left := evalExpr(s[:idx], ctx, root)
		right := evalExpr(s[idx+1:], ctx, root)
		lf, _ := toFloat(left)
		rf, _ := toFloat(right)
		if op == '*' {
			return lf * rf
		}
		if rf == 0 {
			return 0.0
		}
		return lf / rf
	}

	// 9. Unary `!`
	if strings.HasPrefix(s, "!") {
		return !isTruthy(evalExpr(s[1:], ctx, root))
	}

	// 10. Function call `fn(arg1, arg2)`
	if paren := strings.IndexByte(s, '('); paren > 0 && strings.HasSuffix(s, ")") && matchingParenIndex(s, paren) == len(s)-1 {
		fnName := strings.TrimSpace(s[:paren])
		if isIdentifier(fnName) {
			args := splitTopLevelArgs(s[paren+1 : len(s)-1])
			return callFunction(fnName, args, ctx, root)
		}
	}

	// 11. Literals
	if (strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'")) ||
		(strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`)) {
		return unescapeTemplateString(s[1 : len(s)-1])
	}
	switch s {
	case "true":
		return true
	case "false":
		return false
	case "null", "nil":
		return nil
	case "omit":
		return Omit
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f
	}

	// 12. JSONPath `$` / `$.foo`
	if strings.HasPrefix(s, "$") {
		return EvalJSONPath(root, s)
	}

	// 13. Context variable lookup
	return LookupPath(ctx, s)
}

func applyPipe(val any, stage string, ctx map[string]any, root any) any {
	name := stage
	var args []string
	if paren := strings.IndexByte(stage, '('); paren > 0 && strings.HasSuffix(stage, ")") {
		name = strings.TrimSpace(stage[:paren])
		args = splitTopLevelArgs(stage[paren+1 : len(stage)-1])
	}

	switch name {
	case "trim":
		if val == nil {
			return ""
		}
		return strings.TrimSpace(toString(val))
	case "first":
		switch v := val.(type) {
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
			return val
		}
	case "omitIfBlank":
		if isBlank(val) {
			return Omit
		}
		return val
	case "default":
		if !isBlank(val) {
			return val
		}
		if len(args) > 0 {
			return evalExpr(args[0], ctx, root)
		}
		return val
	case "defaultIfBlank":
		// `a | defaultIfBlank(condVal, fallback)`: if `a` is non-blank return `a`; else if `condVal` is blank return `fallback`; else Omit.
		if !isBlank(val) {
			return val
		}
		if len(args) >= 2 {
			condVal := evalExpr(args[0], ctx, root)
			if isBlank(condVal) {
				return evalExpr(args[1], ctx, root)
			}
			return Omit
		}
		return val
	case "stripZero":
		return stripTrailingZero(val)
	case "lower", "lowercase":
		if val == nil {
			return ""
		}
		return strings.ToLower(toString(val))
	case "upper", "uppercase":
		if val == nil {
			return ""
		}
		return strings.ToUpper(toString(val))
	case "regexReplace":
		if val == nil || len(args) == 0 {
			return val
		}
		pattern := toString(evalExpr(args[0], ctx, root))
		if pattern == "" {
			return val
		}
		replacement := ""
		if len(args) > 1 {
			replacement = toString(evalExpr(args[1], ctx, root))
		}
		re, err := cachedCompileRegex(pattern)
		if err != nil {
			return val
		}
		return re.ReplaceAllString(toString(val), replacement)
	}
	return val
}

func callFunction(name string, rawArgs []string, ctx map[string]any, root any) any {
	evalArg := func(i int) any {
		if i >= len(rawArgs) {
			return nil
		}
		return evalExpr(rawArgs[i], ctx, root)
	}

	switch name {
	case "notEmpty":
		return !isBlank(evalArg(0))
	case "empty":
		return isBlank(evalArg(0))
	case "trim":
		return strings.TrimSpace(toString(evalArg(0)))
	case "lower":
		return strings.ToLower(toString(evalArg(0)))
	case "upper":
		return strings.ToUpper(toString(evalArg(0)))
	case "stripZero":
		return stripTrailingZero(evalArg(0))
	case "contains":
		haystack := strings.ToLower(toString(evalArg(0)))
		needle := strings.ToLower(toString(evalArg(1)))
		if needle == "" {
			return false
		}
		return strings.Contains(haystack, needle)
	case "join":
		items := toStringSlice(evalArg(0))
		sep := ","
		if len(rawArgs) > 1 {
			sep = toString(evalArg(1))
		}
		return strings.Join(items, sep)
	}
	return nil
}

func stripTrailingZero(v any) string {
	if v == nil {
		return ""
	}
	if f, ok := toFloat(v); ok {
		if math.Trunc(f) == f {
			return strconv.FormatInt(int64(f), 10)
		}
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	s := strings.TrimSpace(toString(v))
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		if math.Trunc(f) == f {
			return strconv.FormatInt(int64(f), 10)
		}
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return s
}

func compareValues(left, right any, op string) bool {
	if op == "==" || op == "!=" {
		eq := valuesEqual(left, right)
		if op == "==" {
			return eq
		}
		return !eq
	}
	lf, lok := toFloat(left)
	rf, rok := toFloat(right)
	if !lok || !rok {
		ls, rs := toString(left), toString(right)
		switch op {
		case "<":
			return ls < rs
		case "<=":
			return ls <= rs
		case ">":
			return ls > rs
		case ">=":
			return ls >= rs
		}
		return false
	}
	switch op {
	case "<":
		return lf < rf
	case "<=":
		return lf <= rf
	case ">":
		return lf > rf
	case ">=":
		return lf >= rf
	}
	return false
}

func valuesEqual(a, b any) bool {
	if a == nil && b == nil {
		return true
	}
	if ab, okA := a.(bool); okA {
		if bb, okB := b.(bool); okB {
			return ab == bb
		}
	}
	if af, okA := toFloat(a); okA {
		if bf, okB := toFloat(b); okB {
			return af == bf
		}
	}
	return toString(a) == toString(b)
}

func isTruthy(v any) bool {
	if v == nil {
		return false
	}
	switch x := v.(type) {
	case OmitSentinel:
		return false
	case bool:
		return x
	case float64:
		return x != 0
	case int:
		return x != 0
	case string:
		s := strings.TrimSpace(strings.ToLower(x))
		return s != "" && s != "false" && s != "0"
	case []any:
		return len(x) > 0
	case []string:
		return len(x) > 0
	default:
		return true
	}
}

func isBlank(v any) bool {
	if v == nil {
		return true
	}
	switch x := v.(type) {
	case OmitSentinel:
		return true
	case string:
		return strings.TrimSpace(x) == ""
	case []any:
		return len(x) == 0
	case []string:
		return len(x) == 0
	default:
		return strings.TrimSpace(toString(x)) == ""
	}
}

func toString(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		if math.Trunc(x) == x {
			return strconv.FormatInt(int64(x), 10)
		}
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case bool:
		return strconv.FormatBool(x)
	case []string:
		return strings.Join(x, ",")
	case []any:
		parts := make([]string, 0, len(x))
		for _, item := range x {
			if s := toString(item); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ",")
	default:
		return fmt.Sprint(x)
	}
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case float32:
		return float64(x), true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		return f, err == nil
	default:
		return 0, false
	}
}

func toStringMap(v any) map[string]string {
	out := map[string]string{}
	switch m := v.(type) {
	case map[string]string:
		for k, val := range m {
			nk := strings.ToLower(strings.TrimSpace(k))
			nv := strings.TrimSpace(val)
			if nk != "" && nv != "" {
				out[nk] = nv
			}
		}
	case map[string]any:
		for k, val := range m {
			if val == nil {
				continue
			}
			nk := strings.ToLower(strings.TrimSpace(k))
			nv := strings.TrimSpace(toString(val))
			if nk != "" && nv != "" {
				out[nk] = nv
			}
		}
	}
	return out
}

func toStringSlice(v any) []string {
	if v == nil {
		return nil
	}
	switch x := v.(type) {
	case []string:
		out := make([]string, 0, len(x))
		for _, s := range x {
			if t := strings.TrimSpace(s); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(x))
		for _, item := range x {
			if t := strings.TrimSpace(toString(item)); t != "" {
				out = append(out, t)
			}
		}
		return out
	default:
		if t := strings.TrimSpace(toString(x)); t != "" {
			return []string{t}
		}
		return nil
	}
}

// --- Lexing/splitting helpers respecting quotes and nesting ---

func matchingParenIndex(s string, open int) int {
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
		} else if ch == '(' {
			depth++
		} else if ch == ')' {
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func findTopLevelTernary(s string) (int, int) {
	depthP, depthB := 0, 0
	var quote byte
	qIdx := -1
	ternaryDepth := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		case '?':
			if depthP == 0 && depthB == 0 {
				if qIdx < 0 {
					qIdx = i
				} else {
					ternaryDepth++
				}
			}
		case ':':
			if depthP == 0 && depthB == 0 && qIdx >= 0 {
				if ternaryDepth == 0 {
					return qIdx, i
				}
				ternaryDepth--
			}
		}
	}
	return -1, -1
}

func splitTopLevelPipes(s string) []string {
	var parts []string
	depthP, depthB := 0, 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		case '|':
			if depthP == 0 && depthB == 0 {
				if i+1 < len(s) && s[i+1] == '|' {
					i++ // skip `||`
					continue
				}
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	return parts
}

func splitTopLevelOp(s, op string) []string {
	var parts []string
	depthP, depthB := 0, 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		default:
			if depthP == 0 && depthB == 0 && strings.HasPrefix(s[i:], op) {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				i += len(op) - 1
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	return parts
}

func findTopLevelKeyword(s, kw string) int {
	depthP, depthB := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		default:
			if depthP == 0 && depthB == 0 && strings.HasPrefix(s[i:], kw) {
				return i
			}
		}
	}
	return -1
}

func findTopLevelBinaryOp(s, op string) int {
	depthP, depthB := 0, 0
	var quote byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		default:
			if depthP == 0 && depthB == 0 && strings.HasPrefix(s[i:], op) {
				// Avoid matching `<` inside `<=` or `>` inside `>=`
				if (op == "<" || op == ">") && i+1 < len(s) && s[i+1] == '=' {
					continue
				}
				return i
			}
		}
	}
	return -1
}

func findLastTopLevelAddSub(s string) (int, byte) {
	depthP, depthB := 0, 0
	var quote byte
	lastIdx := -1
	var lastOp byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		case '+', '-':
			if depthP == 0 && depthB == 0 && i > 0 {
				prev := strings.TrimSpace(s[:i])
				if prev != "" {
					lastChar := prev[len(prev)-1]
					if lastChar != '(' && lastChar != ',' && lastChar != '?' && lastChar != ':' &&
						lastChar != '+' && lastChar != '-' && lastChar != '*' && lastChar != '/' &&
						lastChar != '=' && lastChar != '!' && lastChar != '<' && lastChar != '>' {
						lastIdx = i
						lastOp = ch
					}
				}
			}
		}
	}
	return lastIdx, lastOp
}

func findLastTopLevelMulDiv(s string) (int, byte) {
	depthP, depthB := 0, 0
	var quote byte
	lastIdx := -1
	var lastOp byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		case '*', '/':
			if depthP == 0 && depthB == 0 && i > 0 {
				lastIdx = i
				lastOp = ch
			}
		}
	}
	return lastIdx, lastOp
}

func splitTopLevelArgs(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var args []string
	depthP, depthB := 0, 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depthP++
		case ')':
			depthP--
		case '[':
			depthB++
		case ']':
			depthB--
		case ',':
			if depthP == 0 && depthB == 0 {
				args = append(args, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	args = append(args, strings.TrimSpace(s[start:]))
	return args
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if i == 0 && !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_') {
			return false
		}
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_') {
			return false
		}
	}
	return true
}

func unescapeTemplateString(s string) string {
	r := strings.NewReplacer(
		`\n`, "\n",
		`\t`, "\t",
		`\"`, `"`,
		`\'`, `'`,
		`\\`, `\`,
	)
	return r.Replace(s)
}
