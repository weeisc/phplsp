package analysis

import (
	"bytes"
	"context"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

var EditorTokenTypes = []string{"phpTodo", "phpFixme", "phpRegexDelimiter", "phpRegexEscape", "phpRegexClass", "phpRegexOperator", "phpRegexGroup", "phpRegexModifier", "namespace", "class", "interface", "enum", "type", "function", "method", "property", "variable", "parameter", "enumMember"}

var EditorTokenModifiers = []string{"declaration", "static", "readonly", "abstract"}

const (
	todoToken uint32 = iota
	fixmeToken
	delimiterToken
	escapeToken
	classToken
	operatorToken
	groupToken
	modifierToken
	namespaceToken
	classNameToken
	interfaceToken
	enumToken
	typeToken
	functionToken
	methodToken
	propertyToken
	variableToken
	parameterToken
	enumMemberToken
)

var commentMarker = regexp.MustCompile(`(?i)\b(?:TODO|FIXME)\b`)
var quantifier = regexp.MustCompile(`^\{(?:[0-9]+(?:,[0-9]*)?|,[0-9]+)\}`)

type tokenSpan struct {
	start, end      int
	kind, modifiers uint32
}

func SemanticTokens(ctx context.Context, v document.View, idx *index.Index) lsp.SemanticTokens {
	return DocumentTokens(ctx, v, idx, false)
}

func DocumentTokens(ctx context.Context, v document.View, idx *index.Index, php bool) lsp.SemanticTokens {
	out, _ := collectTokens(ctx, v, idx, php, TokenCache{}, false)
	return out
}

// Each reusable syntax unit owns relative byte offsets, never AST pointers.
// Equal text at a different offset can be reused after edits above the unit.
type tokenKey struct{ kind, text string }
type tokenBlock struct {
	spans   []tokenSpan
	params  map[string]bool
	imports map[string]string
}
type TokenCache struct {
	blocks map[tokenKey]tokenBlock
	reused int
}

func IncrementalTokens(ctx context.Context, v document.View, idx *index.Index, php bool, prior TokenCache) (lsp.SemanticTokens, TokenCache) {
	return collectTokens(ctx, v, idx, php, prior, php && len(v.Src) >= 16*1024)
}

func collectTokens(ctx context.Context, v document.View, idx *index.Index, php bool, prior TokenCache, incremental bool) (lsp.SemanticTokens, TokenCache) {
	var next TokenCache
	if incremental {
		next.blocks = make(map[tokenKey]tokenBlock)
	}
	out := lsp.SemanticTokens{Data: []uint32{}}
	if v.Root == nil {
		return out, next
	}
	var spans []tokenSpan
	// Calls in the same namespace share imports until the next use clause.
	var scope *index.FileScope
	var params map[string]bool
	var walk func(*tree_sitter.Node, bool)
	var caching, pattern bool
	walk = func(n *tree_sitter.Node, statement bool) {
		if ctx.Err() != nil {
			return
		}
		kind := n.Kind()
		if incremental && !caching && (kind == "method_declaration" || kind == "function_definition" || statement && strings.HasSuffix(kind, "_statement")) && !n.HasError() {
			start, end := int(n.StartByte()), int(n.EndByte())
			if end-start <= 32*1024 {
				if scope == nil {
					scope = index.ParseFileScope(v.Root, v.Src, n.StartByte())
				}
				key := tokenKey{kind, string(v.Src[start:end])}
				if cached, ok := prior.blocks[key]; ok && maps.Equal(cached.params, params) && maps.Equal(cached.imports, scope.FunctionImports) {
					for _, span := range cached.spans {
						span.start += start
						span.end += start
						spans = append(spans, span)
					}
					next.blocks[key] = cached
					next.reused++
					return
				}
				caching, pattern = true, false
				first := len(spans)
				inputs, imports := params, scope.FunctionImports
				defer func() {
					caching = false
					// preg_* may use a preceding assignment or a shadowed function
					// in another file. Always resolve those calls against the live index.
					if pattern || ctx.Err() != nil {
						return
					}
					local := slices.Clone(spans[first:])
					for i := range local {
						local[i].start -= start
						local[i].end -= start
					}
					next.blocks[key] = tokenBlock{local, inputs, imports}
				}()
			}
		}
		if php {
			if isCallable(n) {
				previous := params
				defer func() { params = previous }()
				params = map[string]bool{}
				if args := n.ChildByFieldName("parameters"); args != nil {
					for i := uint(0); i < args.NamedChildCount(); i++ {
						if name := args.NamedChild(i).ChildByFieldName("name"); name != nil {
							params[name.Utf8Text(v.Src)] = true
						}
					}
				}
			}
			if kind == "variable_name" || kind == "name" {
				if token, mods := phpNameToken(n, v.Src, params); token != 0 {
					spans = append(spans, tokenSpan{int(n.StartByte()), int(n.EndByte()), token, mods})
				}
				return
			}
		}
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
				spans = append(spans, tokenSpan{int(n.StartByte()) + m[0], int(n.StartByte()) + m[1], k, 0})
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
					pattern = true
					if sym := idx.FindFunction(names); sym == nil || sym.IsBuiltin {
						visitPatterns(n, strings.ToLower(names[len(names)-1]), v.Src, func(p *tree_sitter.Node) { regexSpans(v, p, &spans) })
					}
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), kind == "compound_statement" || kind == "program")
		}
		if kind == "namespace_definition" {
			scope = nil
		}
	}
	walk(v.Root, false)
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
		out.Data = append(out.Data, at.Line-prev.Line, delta, locus.Character-at.Character, s.kind, s.modifiers)
		prev = at
	}
	return out, next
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
	emit := func(i, j int, k uint32) { *out = append(*out, tokenSpan{base + offsets[i], base + offsets[j], k, 0}) }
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

// Classify from syntax and lexical scope. Avoid type inference or disk I/O
// for each identifier during an edit.
func phpNameToken(n *tree_sitter.Node, src []byte, params map[string]bool) (uint32, uint32) {
	p := n.Parent()
	if p == nil {
		return 0, 0
	}
	const (
		declaration = 1
		static      = 2
		readonly    = 4
		abstract    = 8
	)
	decl := func(k, flags uint32) (uint32, uint32) {
		flags |= declaration
		for i := uint(0); i < p.NamedChildCount(); i++ {
			switch p.NamedChild(i).Kind() {
			case "static_modifier":
				flags |= static
			case "readonly_modifier":
				flags |= readonly
			case "abstract_modifier":
				flags |= abstract
			}
		}
		return k, flags
	}
	if n.Kind() == "variable_name" {
		switch p.Kind() {
		case "simple_parameter", "variadic_parameter", "property_promotion_parameter":
			if fieldEqual(p, "name", n) {
				return decl(parameterToken, 0)
			}
		case "property_element":
			if fieldEqual(p, "name", n) {
				p = p.Parent()
				return decl(propertyToken, 0)
			}
		case "scoped_property_access_expression":
			if fieldEqual(p, "name", n) {
				return propertyToken, static
			}
		}
		if params[n.Utf8Text(src)] {
			return parameterToken, 0
		}
		return variableToken, 0
	}
	switch p.Kind() {
	case "class_declaration":
		return decl(classNameToken, 0)
	case "trait_declaration":
		return decl(typeToken, 0)
	case "interface_declaration":
		return decl(interfaceToken, 0)
	case "enum_declaration":
		return decl(enumToken, 0)
	case "enum_case":
		if fieldEqual(p, "name", n) {
			return decl(enumMemberToken, readonly)
		}
	case "function_definition":
		return decl(functionToken, 0)
	case "method_declaration":
		return decl(methodToken, 0)
	case "const_element":
		if p.NamedChild(0).Id() == n.Id() {
			return decl(variableToken, readonly)
		}
	case "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression":
		if fieldEqual(p, "name", n) {
			if p.Kind() == "scoped_call_expression" {
				return methodToken, static
			}
			return methodToken, 0
		}
	case "member_access_expression", "nullsafe_member_access_expression":
		if fieldEqual(p, "name", n) {
			return propertyToken, 0
		}
	case "class_constant_access_expression":
		if p.NamedChild(0).Id() != n.Id() {
			return propertyToken, static | readonly
		}
	case "namespace_name":
		return namespaceToken, 0
	case "qualified_name", "relative_name":
		n = p
	}
	if clause := n.Parent(); clause != nil && clause.Kind() == "namespace_use_clause" {
		if decl := findAncestorKind(clause, "namespace_use_declaration"); decl != nil {
			switch index.ImportKind(decl, clause) {
			case "function":
				return functionToken, 0
			case "const":
				return variableToken, readonly
			default:
				return classNameToken, 0
			}
		}
	}
	switch nameUseKind(n) {
	case "class":
		return classNameToken, 0
	case "function":
		return functionToken, 0
	}
	return 0, 0
}
