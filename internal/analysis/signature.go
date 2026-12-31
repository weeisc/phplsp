package analysis

import (
	"strings"
	"unicode"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// SignatureHelp resolves the active call signature and active parameter index
// (supporting PHP 8.0+ named arguments like `foo(needle: |)`).
func SignatureHelp(v document.View, idx *index.Index, pos lsp.Position) *lsp.SignatureHelp {
	if v.Root == nil || idx == nil {
		return nil
	}
	off := v.Lines.OffsetFromPosition(pos, v.Encoding)
	if off <= 0 || off > len(v.Src) {
		return nil
	}

	callOpen, commaCount, namedArg := findOpenCall(v.Src[:off])
	if callOpen < 0 {
		return nil
	}

	sc := index.ParseFileScope(v.Root, v.Src, uint(off))
	node := nodeAtOffset(v.Root, uint(callOpen))
	enclosingClass := enclosingClassFQN(node, v.Src, sc)

	calleeSym := resolveCalleeBeforeParen(v.Src[:callOpen], node, v.Src, sc, enclosingClass, idx)
	if calleeSym == nil {
		return nil
	}

	params := make([]lsp.ParameterInformation, 0, len(calleeSym.Params))
	activeParam := uint32(commaCount)
	if namedArg != "" {
		for i, p := range calleeSym.Params {
			if p.Name == namedArg {
				activeParam = uint32(i)
				break
			}
		}
	}
	help := describeSymbol(calleeSym)
	for _, p := range calleeSym.Params {
		info := lsp.ParameterInformation{Label: p.Label}
		if doc := help.paramDocs[p.Name]; doc != "" {
			info.Documentation = &lsp.MarkupContent{Kind: lsp.MarkupMarkdown, Value: doc}
		}
		params = append(params, info)
	}
	if len(params) > 0 && int(activeParam) >= len(params) {
		activeParam = uint32(len(params) - 1)
	}

	sig := lsp.SignatureInformation{
		Label:           help.detail,
		Documentation:   help.documentation(len(help.paramDocs) == 0),
		Parameters:      params,
		ActiveParameter: &activeParam,
	}

	return &lsp.SignatureHelp{
		Signatures:      []lsp.SignatureInformation{sig},
		ActiveSignature: 0,
		ActiveParameter: activeParam,
	}
}

// findOpenCall scans forward up to the cursor, ignoring strings and comments,
// to find the innermost unmatched '(', its top-level comma count, and any
// active PHP 8.0+ named argument label (e.g. `needle:`).
func findOpenCall(before []byte) (openIdx int, commas int, namedArg string) {
	type callFrame struct {
		openIdx  int
		commas   int
		segStart int
		depthBrk int
		depthBrc int
	}
	var stack []callFrame
	inSingle := false
	inDouble := false
	inLineComment := false
	inBlockComment := false

	for i := 0; i < len(before); i++ {
		ch := before[i]
		next := byte(0)
		if i+1 < len(before) {
			next = before[i+1]
		}

		if inLineComment {
			if ch == '\n' {
				inLineComment = false
			}
			continue
		}
		if inBlockComment {
			if ch == '*' && next == '/' {
				inBlockComment = false
				i++
			}
			continue
		}
		if inSingle {
			if ch == '\\' {
				i++
				continue
			}
			if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if ch == '\\' {
				i++
				continue
			}
			if ch == '"' {
				inDouble = false
			}
			continue
		}

		switch {
		case ch == '/' && next == '/':
			inLineComment = true
			i++
		case ch == '#':
			// Skip PHP 8.0+ attributes `#[...]` rather than treating them as comments.
			if next != '[' {
				inLineComment = true
			}
		case ch == '/' && next == '*':
			inBlockComment = true
			i++
		case ch == '\'':
			inSingle = true
		case ch == '"':
			inDouble = true
		case ch == '(':
			stack = append(stack, callFrame{openIdx: i, segStart: i + 1})
		case ch == ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case ch == '[':
			if len(stack) > 0 {
				stack[len(stack)-1].depthBrk++
			}
		case ch == ']':
			if len(stack) > 0 && stack[len(stack)-1].depthBrk > 0 {
				stack[len(stack)-1].depthBrk--
			}
		case ch == '{':
			if len(stack) > 0 {
				stack[len(stack)-1].depthBrc++
			}
		case ch == '}':
			if len(stack) > 0 && stack[len(stack)-1].depthBrc > 0 {
				stack[len(stack)-1].depthBrc--
			}
		case ch == ',':
			if len(stack) > 0 {
				top := &stack[len(stack)-1]
				if top.depthBrk == 0 && top.depthBrc == 0 {
					top.commas++
					top.segStart = i + 1
				}
			}
		}
	}

	if len(stack) == 0 {
		return -1, 0, ""
	}
	top := stack[len(stack)-1]
	seg := strings.TrimSpace(string(before[top.segStart:]))
	return top.openIdx, top.commas, extractNamedArgLabel(seg)
}

func extractNamedArgLabel(argSeg string) string {
	// Match leading `identifier:` (not `::`).
	ident, rest := splitLeadingIdent(argSeg)
	if ident == "" {
		return ""
	}
	rest = strings.TrimLeft(rest, " \t")
	if strings.HasPrefix(rest, ":") && !strings.HasPrefix(rest, "::") {
		return ident
	}
	return ""
}

func resolveCalleeBeforeParen(beforeParen []byte, cursorNode *tree_sitter.Node, src []byte, sc *index.FileScope, enclosingClass string, idx *index.Index) *index.Symbol {
	trimmed := strings.TrimRight(string(beforeParen), " \t\r\n")
	name, rest := splitTrailingIdent(trimmed)
	if name == "" {
		return nil
	}

	// Constructor: `new Foo(`
	if strings.HasSuffix(rest, "new") {
		r := strings.TrimSuffix(rest, "new")
		if r == "" || !isIdentChar(rune(r[len(r)-1])) {
			cls := sc.ResolveClass(name)
			switch strings.ToLower(name) {
			case "self", "static", "parent":
				cls = resolveStaticTargetClass(name, sc, enclosingClass, idx)
			}
			if m := idx.FindMethod(cls, "__construct"); m != nil {
				return m
			}
			return nil
		}
	}

	// Member call: `$obj->foo(` or `$obj?->foo(`
	if strings.HasSuffix(rest, "->") {
		expr := strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(rest, "?->"), "->"), " \t")
		if cls := resolveMemberCompletionClass(expr, cursorNode, src, sc, enclosingClass, idx); cls != "" {
			return idx.FindMethodFrom(cls, name, enclosingClass)
		}
		return nil
	}

	// Static call: `Foo::bar(`
	if strings.HasSuffix(rest, "::") {
		expr := strings.TrimRight(strings.TrimSuffix(rest, "::"), " \t")
		if cls := staticReceiver(expr, cursorNode, src, sc, enclosingClass, idx); cls != "" {
			return idx.FindMethodFrom(cls, name, enclosingClass)
		}
		return nil
	}

	// Constructor with qualified class name: `new App\Models\User(`
	tok := trailingClassToken(trimmed)
	if strings.Contains(tok, `\`) {
		beforeTok := strings.TrimRight(strings.TrimSuffix(trimmed, tok), " \t")
		if strings.HasSuffix(beforeTok, "new") {
			return idx.FindMethod(sc.ResolveClass(tok), "__construct")
		}
		return idx.FindFunction(sc.ResolveFunctionCandidates(tok))
	}

	return idx.FindFunction(sc.ResolveFunctionCandidates(name))
}

func isIdentChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}
