package analysis

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-regexp/pcre2"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/lsp"
)

func (f *flowCheck) regexCall(call *tree_sitter.Node, fn string) {
	visitPatterns(call, fn, f.v.Src, f.checkPattern)
}

func visitPatterns(call *tree_sitter.Node, fn string, src []byte, visit func(*tree_sitter.Node)) {
	var arrays, keys bool
	label := "$pattern"
	switch fn {
	case "preg_match", "preg_match_all", "preg_split", "preg_grep":
	case "preg_replace", "preg_filter", "preg_replace_callback":
		arrays = true
	case "preg_replace_callback_array":
		arrays, keys = true, true
		label = "$pattern_callback_array"
	default:
		return
	}
	pattern := argumentValue(call, 0, label, src)
	if pattern == nil {
		return
	}
	if pattern.Kind() == "variable_name" {
		pattern = precedingPattern(call, pattern, src)
		if pattern == nil {
			return
		}
	}
	if arrays && pattern.Kind() == "array_creation_expression" {
		for i := uint(0); i < pattern.NamedChildCount(); i++ {
			item := pattern.NamedChild(i)
			if item.Kind() != "array_element_initializer" {
				continue
			}
			if keys {
				for j := uint(0); j < item.ChildCount(); j++ {
					if arrow := item.Child(j); arrow.Kind() == "=>" {
						key := arrow.PrevNamedSibling()
						for key != nil && key.Kind() == "comment" {
							key = key.PrevNamedSibling()
						}
						visit(key)
						break
					}
				}
			} else {
				visit(expressionChild(item))
			}
		}
	} else if !keys {
		visit(pattern)
	}
}

// Only follow an adjacent assignment in the same block. Intervening calls
// can change a variable by reference, even without an explicit assignment.
func precedingPattern(call, variable *tree_sitter.Node, src []byte) *tree_sitter.Node {
	for stmt := call; stmt != nil; stmt = stmt.Parent() {
		parent := stmt.Parent()
		if parent == nil {
			break
		}
		switch parent.Kind() {
		case "compound_statement", "program":
			name := variable.Utf8Text(src)
			if bytes.Contains(src[stmt.StartByte():variable.StartByte()], []byte(name)) {
				return nil
			}
			prev := stmt.PrevNamedSibling()
			for prev != nil && prev.Kind() == "comment" {
				prev = prev.PrevNamedSibling()
			}
			if prev == nil || prev.Kind() != "expression_statement" {
				return nil
			}
			assign := expressionChild(prev)
			if assign == nil || assign.Kind() != "assignment_expression" {
				return nil
			}
			if left := assign.ChildByFieldName("left"); left != nil && left.Utf8Text(src) == name {
				return assign.ChildByFieldName("right")
			}
			return nil
		case "expression_statement", "return_statement", "assignment_expression", "parenthesized_expression", "unary_op_expression", "if_statement":
		default:
			return nil
		}
	}
	return nil
}

func (f *flowCheck) checkPattern(n *tree_sitter.Node) {
	if n == nil || n.EndByte()-n.StartByte() > 32768 || len(f.out) >= 200 {
		return
	}
	pattern, ok := phpLiteral(n, f.v.Src, 0)
	if !ok {
		return
	}
	if reason := patternError(pattern, f.targetVersion); reason != "" {
		f.report(n, "invalid-regex", "Invalid PHP regular expression: "+reason, lsp.SeverityError)
	}
}

// Decode PHP strings before passing the bytes to PCRE. In particular, '\d'
// retains its backslash, while "\n" and "\\" use PHP escape semantics.
func phpLiteral(n *tree_sitter.Node, src []byte, depth int) (string, bool) {
	return literalWithOffsets(n, src, depth, nil)
}

func literalWithOffsets(n *tree_sitter.Node, src []byte, depth int, offsets *[]int) (string, bool) {
	if n == nil || depth > 24 || n.HasError() {
		return "", false
	}
	switch n.Kind() {
	case "parenthesized_expression":
		return phpLiteral(expressionChild(n), src, depth+1)
	case "binary_expression":
		if op := n.ChildByFieldName("operator"); op != nil && op.Kind() == "." {
			a, ok := phpLiteral(n.ChildByFieldName("left"), src, depth+1)
			if !ok {
				return "", false
			}
			b, ok := phpLiteral(n.ChildByFieldName("right"), src, depth+1)
			return a + b, ok
		}
		return "", false
	case "encapsed_string":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			switch n.NamedChild(i).Kind() {
			case "string_content", "escape_sequence":
			default:
				return "", false
			}
		}
	case "string":
	default:
		return "", false
	}
	raw := n.Utf8Text(src)
	if len(raw) == 0 {
		return "", false
	}
	if raw[0] == 'b' || raw[0] == 'B' {
		raw = raw[1:]
	}
	if len(raw) < 2 {
		return "", false
	}
	quote := raw[0]
	raw = raw[1 : len(raw)-1]
	// Carry decoded byte boundaries back to PHP source offsets for highlighting.
	if offsets == nil && !strings.Contains(raw, "\\") {
		return raw, true
	}
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		if offsets != nil {
			for len(*offsets) <= b.Len() {
				*offsets = append(*offsets, i)
			}
		}
		c := raw[i]
		if c != '\\' || i+1 == len(raw) {
			b.WriteByte(c)
			continue
		}
		i++
		c = raw[i]
		if c == quote || c == '\\' {
			b.WriteByte(c)
			continue
		}
		if quote == '"' {
			if j := strings.IndexByte("nrtvef$", c); j >= 0 {
				b.WriteByte("\n\r\t\v\x1b\f$"[j])
				continue
			}
			if c == 'u' && i+1 < len(raw) && raw[i+1] == '{' {
				digits, _, found := strings.Cut(raw[i+2:], "}")
				r, err := strconv.ParseUint(digits, 16, 32)
				if !found || err != nil || !utf8.ValidRune(rune(r)) {
					return "", false
				}
				b.WriteRune(rune(r))
				i += len(digits) + 2
				continue
			}
			if c == 'x' || c == 'X' || c >= '0' && c <= '7' {
				start, base := i, 8
				if c == 'x' || c == 'X' {
					start++
					base = 16
				}
				end := start
				for end < min(i+3, len(raw)) {
					if _, err := strconv.ParseUint(raw[end:end+1], base, 8); err != nil {
						break
					}
					end++
				}
				if end > start {
					v, _ := strconv.ParseUint(raw[start:end], base, 16)
					b.WriteByte(byte(v))
					i = end - 1
					continue
				}
			}
		}
		b.WriteByte('\\')
		b.WriteByte(c)
	}
	if offsets != nil {
		for len(*offsets) <= b.Len() {
			*offsets = append(*offsets, len(raw))
		}
	}
	return b.String(), true
}

var pregOptions = map[byte]uint32{
	'i': pcre2.PCRE2_CASELESS, 'm': pcre2.PCRE2_MULTILINE, 's': pcre2.PCRE2_DOTALL,
	'x': pcre2.PCRE2_EXTENDED, 'A': pcre2.PCRE2_ANCHORED, 'D': pcre2.PCRE2_DOLLAR_ENDONLY,
	'U': pcre2.PCRE2_UNGREEDY, 'J': pcre2.PCRE2_DUPNAMES, 'u': pcre2.PCRE2_UTF | pcre2.PCRE2_UCP,
	'n': pcre2.PCRE2_NO_AUTO_CAPTURE, 'S': 0, 'X': 0, 'r': 0, ' ': 0, '\n': 0, '\r': 0,
}

// PHP splits delimiters before PCRE sees the pattern, even in character
// classes. Paired delimiters nest and escaped delimiters do not close it.
func patternError(pattern string, target config.PHPVersion) string {
	pattern = strings.TrimLeft(pattern, " \t\v\r\n\f")
	end, reason := patternEnd(pattern)
	if reason != "" {
		return reason
	}
	var options, extra uint32
	for i := end + 1; i < len(pattern); i++ {
		mod := pattern[i]
		flag, ok := pregOptions[mod]
		if !ok {
			return fmt.Sprintf("unknown modifier %q", mod)
		}
		if mod == 'n' && target.LessThan(config.PHP82) {
			return "modifier 'n' requires PHP 8.2+"
		}
		if mod == 'r' {
			if target.LessThan(config.PHP84) {
				return "modifier 'r' requires PHP 8.4+"
			}
			extra |= pcre2.PCRE2_EXTRA_CASELESS_RESTRICT
		}
		options |= flag
	}
	body := pattern[1:end]
	ctx := pcre2.NewCompileContext()
	if target.LessThan(config.PHP84) {
		ctx.SetMaxVarlookbehind(0)
	}
	if target.LessThan(config.PHP82) {
		extra |= pcre2.PCRE2_EXTRA_ALLOW_LOOKAROUND_BSK
	}
	ctx.SetCompileExtraOptions(extra)
	// Compile only. Never run the expression against any subject.
	if re, code, offset := pcre2.Compile([]byte(body), options, ctx); re == nil {
		return fmt.Sprintf("%s at byte %d", pcre2.GetErrorMessage(code), offset)
	}
	return ""
}

func patternEnd(pattern string) (int, string) {
	if pattern == "" {
		return 0, "empty pattern"
	}
	open := pattern[0]
	if open == '\\' || open == 0 || open >= '0' && open <= '9' || open >= 'a' && open <= 'z' || open >= 'A' && open <= 'Z' {
		return 0, "invalid delimiter"
	}
	close := open
	if j := strings.IndexByte("({[<", open); j >= 0 {
		close = ")}]>"[j]
	}
	depth, end := 1, 1
	for ; end < len(pattern); end++ {
		c := pattern[end]
		if c == '\\' {
			end++
			continue
		}
		if c == close {
			depth--
			if depth == 0 {
				break
			}
		} else if c == open {
			depth++
		}
	}
	if depth != 0 {
		return 0, fmt.Sprintf("missing closing delimiter %q", close)
	}
	return end, ""
}
