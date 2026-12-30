package analysis

import (
	"bytes"
	"context"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

var EditorTokenTypes = []string{"phpTodo", "phpFixme", "phpRegexDelimiter", "phpRegexEscape", "phpRegexClass", "phpRegexOperator", "phpRegexGroup", "phpRegexModifier"}

const (
	todoToken uint32 = iota
	fixmeToken
	delimiterToken
	escapeToken
	classToken
	operatorToken
	groupToken
	modifierToken
)

var commentMarker = regexp.MustCompile(`(?i)\b(?:TODO|FIXME)\b`)
var quantifier = regexp.MustCompile(`^\{(?:[0-9]+(?:,[0-9]*)?|,[0-9]+)\}`)

type tokenSpan struct {
	start, end int
	kind       uint32
}

func SemanticTokens(ctx context.Context, v document.View, idx *index.Index) lsp.SemanticTokens {
	out := lsp.SemanticTokens{Data: []uint32{}}
	if v.Root == nil {
		return out
	}
	var spans []tokenSpan
	// Calls in the same namespace share imports until the next use clause.
	var scope *index.FileScope
	var walk func(*tree_sitter.Node)
	walk = func(n *tree_sitter.Node) {
		if ctx.Err() != nil {
			return
		}
		kind := n.Kind()
		switch kind {
		case "namespace_definition", "namespace_use_declaration":
			scope = nil
		case "comment":
			raw := v.Src[n.StartByte():n.EndByte()]
			for _, m := range commentMarker.FindAllIndex(raw, -1) {
				k := todoToken
				if bytes.EqualFold(raw[m[0]:m[1]], []byte("FIXME")) {
					k = fixmeToken
				}
				spans = append(spans, tokenSpan{int(n.StartByte()) + m[0], int(n.StartByte()) + m[1], k})
			}
			return
		case "function_call_expression":
			fn := n.ChildByFieldName("function")
			if fn != nil && (fn.Kind() == "name" || fn.Kind() == "qualified_name") {
				if scope == nil {
					scope = index.ParseFileScope(v.Root, v.Src, fn.StartByte())
				}
				names := scope.ResolveFunctionCandidates(fn.Utf8Text(v.Src))
				if len(names) > 0 && strings.HasPrefix(strings.ToLower(names[len(names)-1]), "preg_") {
					if sym := idx.FindFunction(names); sym == nil || sym.IsBuiltin {
						visitPatterns(n, strings.ToLower(names[len(names)-1]), v.Src, func(p *tree_sitter.Node) { regexSpans(v, p, &spans) })
					}
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i))
		}
		if kind == "namespace_definition" {
			scope = nil
		}
	}
	walk(v.Root)
	// A pattern passed by variable can precede the comment just visited.
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	var prev, locus lsp.Position
	offset := 0
	// Advance once through the text, even for long patterns on one line.
	advance := func(end int) {
		for offset < end {
			r, size := utf8.DecodeRune(v.Src[offset:end])
			offset += size
			switch {
			case r == '\n':
				locus.Line++
				locus.Character = 0
			case v.Encoding == document.EncodingUTF8:
				locus.Character += uint32(size)
			case r > 0xffff:
				locus.Character += 2
			default:
				locus.Character++
			}
		}
	}
	for _, s := range spans {
		if ctx.Err() != nil {
			break
		}
		if s.start < offset || s.start >= s.end || s.end > len(v.Src) {
			continue
		}
		advance(s.start)
		at := locus
		advance(s.end)
		if at.Line != locus.Line {
			continue
		}
		delta := at.Character
		if at.Line == prev.Line {
			delta -= prev.Character
		}
		out.Data = append(out.Data, at.Line-prev.Line, delta, locus.Character-at.Character, s.kind, 0)
		prev = at
	}
	return out
}

func regexSpans(v document.View, n *tree_sitter.Node, out *[]tokenSpan) {
	for n != nil && n.Kind() == "parenthesized_expression" {
		n = expressionChild(n)
	}
	if n == nil || n.EndByte()-n.StartByte() > 32768 || n.Kind() != "string" && n.Kind() != "encapsed_string" {
		return
	}
	var offsets []int
	decoded, ok := literalWithOffsets(n, v.Src, 0, &offsets)
	if !ok || len(offsets) != len(decoded)+1 {
		return
	}
	pattern := strings.TrimLeft(decoded, " \t\v\r\n\f")
	end, err := patternEnd(pattern)
	if err != "" || pattern[0] >= 128 {
		return
	}
	base := int(n.StartByte()) + 1
	if v.Src[n.StartByte()] == 'b' || v.Src[n.StartByte()] == 'B' {
		base++
	}
	offsets = offsets[len(decoded)-len(pattern):]
	emit := func(i, j int, k uint32) { *out = append(*out, tokenSpan{base + offsets[i], base + offsets[j], k}) }
	emit(0, 1, delimiterToken)
	for i := 1; i < end; {
		start := i
		c := pattern[i]
		i++
		switch c {
		case '\\':
			if i < end {
				_, size := utf8.DecodeRuneInString(pattern[i:end])
				i += size
			}
			emit(start, i, escapeToken)
		case '[':
			if i < end && pattern[i] == '^' {
				i++
			}
			if i < end && pattern[i] == ']' {
				i++
			}
			for i < end {
				b := pattern[i]
				i++
				if b == '\\' && i < end {
					i++
					continue
				}
				if b == ']' {
					break
				}
			}
			emit(start, i, classToken)
		case '(', ')':
			if c == '(' && i < end && pattern[i] == '?' {
				i++
				if i < end && strings.ContainsRune(":=!>", rune(pattern[i])) {
					i++
				}
			}
			emit(start, i, groupToken)
		case '{':
			if text := quantifier.FindString(pattern[start:end]); text != "" {
				i = start + len(text)
				emit(start, i, operatorToken)
			}
		case '^', '$', '|', '?', '*', '+', '.':
			emit(start, i, operatorToken)
		}
	}
	emit(end, end+1, delimiterToken)
	for i := end + 1; i < len(pattern); i++ {
		if _, ok := pregOptions[pattern[i]]; ok && pattern[i] > ' ' {
			emit(i, i+1, modifierToken)
		}
	}
}
