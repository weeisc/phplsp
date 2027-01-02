package analysis

import (
	"bytes"
	"slices"
	"sort"
	"strings"
	"unicode"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

var phpKeywords = []string{
	"abstract", "array", "as", "break", "callable", "case", "catch", "class",
	"clone", "const", "continue", "declare", "default", "do", "echo", "else",
	"elseif", "enum", "extends", "false", "final", "finally", "fn", "for",
	"foreach", "function", "global", "goto", "if", "implements", "include",
	"include_once", "instanceof", "interface", "match", "mixed", "namespace",
	"never", "new", "null", "object", "parent", "private", "protected",
	"public", "readonly", "require", "require_once", "return", "self", "static",
	"string", "switch", "throw", "trait", "true", "try", "use", "var", "void",
	"while", "yield",
}

// Completion computes context-aware LSP completion items for pos.
func Completion(v document.View, idx *index.Index, target config.PHPVersion, pos lsp.Position) lsp.CompletionList {
	list := lsp.CompletionList{Items: make([]lsp.CompletionItem, 0)}
	if v.Root == nil || idx == nil {
		return list
	}

	off := v.Lines.OffsetFromPosition(pos, v.Encoding)
	if off < 0 {
		off = 0
	}
	if off > len(v.Src) {
		off = len(v.Src)
	}

	if key, ok := LaravelCompletionKey(v, idx, pos); ok {
		return laravelCompletion(v, idx, key, off)
	}
	sc := index.ParseFileScope(v.Root, v.Src, uint(off))
	node := nodeAtOffset(v.Root, uint(off))
	enclosingClass := enclosingClassFQN(node, v.Src, sc)

	before := string(v.Src[:off])
	prefix, rest := splitTrailingIdent(before)
	if base, key := keySite(node, uint(off)); key != nil {
		typ := inferExprClass(base, v.Src, sc, enclosingClass, idx)
		list.Items = append(list.Items, keySuggestions(typ, string(v.Src[key.StartByte()+1:off]))...)
		return list
	}

	if class, method := routeAction(node, v.Src, sc, idx, uint(off)); class != "" && method != "__invoke" && method != "::class" {
		list.Items = routeCompletions(idx, class, prefix)
		return list
	}

	if inCompletionLiteral(v.Root, off) {
		return list
	}
	after := bytes.TrimLeft(v.Src[off:], " \t")
	hasParen := len(after) > 0 && after[0] == '('

	// 1. Instance member completion: $obj->|  or  $obj?->|
	if strings.HasSuffix(rest, "->") {
		expr := strings.TrimRight(strings.TrimSuffix(strings.TrimSuffix(rest, "?->"), "->"), " \t")
		cls := resolveMemberCompletionClass(expr, node, v.Src, sc, enclosingClass, idx)
		if cls != "" {
			list.Items = completeInstanceMembers(idx, cls, prefix, enclosingClass, hasParen)
		}
		return list
	}

	// 2. Static / enum / constant completion: Foo::|  self::|  parent::|
	if strings.HasSuffix(rest, "::") {
		expr := strings.TrimRight(strings.TrimSuffix(rest, "::"), " \t")
		scopeTok := trailingClassToken(expr)
		cls := staticReceiver(expr, node, v.Src, sc, enclosingClass, idx)
		if cls != "" {
			allowInstance := false
			if strings.EqualFold(scopeTok, "parent") || strings.EqualFold(scopeTok, "self") || strings.EqualFold(scopeTok, "static") {
				if fn := findEnclosingCallable(node); fn != nil && fn.Kind() == "method_declaration" {
					allowInstance = true
					for i := uint(0); i < fn.NamedChildCount(); i++ {
						if fn.NamedChild(i).Kind() == "static_modifier" {
							allowInstance = false
							break
						}
					}
				}
			}
			list.Items = completeStaticMembers(idx, cls, prefix, enclosingClass, allowInstance, hasParen)
		}
		return list
	}

	// 3. Variable completion: $|  or  $us|
	if strings.HasSuffix(rest, "$") {
		list.Items = completeLocalVariables(node, v.Src, prefix, uint(off-len(prefix)-1))
		return list
	}

	// 4. `use App\...|` namespace / class import completion.
	if usePrefix, ok := extractUseLinePrefix(before); ok {
		list.Items = completeUseImports(idx, usePrefix)
		return list
	}

	// 5. General completion: workspace/builtin classes (with auto-import use), functions, constants, keywords.
	lowerPrefix := strings.ToLower(prefix)
	last, _ := splitTrailingIdent(rest)
	newClass := strings.EqualFold(last, "new") && len(rest) < off-len(prefix)
	insertUse := useInsertion(v, uint(off))

	for _, ts := range idx.AllTypes() {
		label := ts.Name
		if alias := sc.ClassAliases[ts.FQN]; alias != "" {
			label = alias
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(label), lowerPrefix) {
			continue
		}
		if newClass && (ts.IsTrait || ts.IsAbstract || ts.IsEnum || ts.Kind == lsp.SymbolInterface) {
			continue
		}
		imported := sc.ClassImports[strings.ToLower(label)]
		if imported != "" && !strings.EqualFold(imported, ts.FQN) {
			continue
		}
		rank := "3"
		switch {
		case imported != "":
			rank = "1"
		case strings.EqualFold(ts.Container, sc.Namespace):
			rank = "2"
		case ts.IsBuiltin:
			rank = "4"
		}
		kind := lsp.CompletionClass
		switch ts.Kind {
		case lsp.SymbolInterface:
			kind = lsp.CompletionInterface
		case lsp.SymbolEnum:
			kind = lsp.CompletionEnum
		}
		item := lsp.CompletionItem{
			Label:    label,
			Kind:     kind,
			Detail:   ts.FQN,
			SortText: rank + "_" + strings.ToLower(label) + "_" + ts.FQN,
		}
		item.Documentation = describeSymbol(&ts.Symbol).documentation(true)
		if insertUse != nil && !ts.IsBuiltin && needsUseImport(ts.FQN, sc) {
			item.AdditionalTextEdits = []lsp.TextEdit{insertUse(ts.FQN)}
		}
		list.Items = append(list.Items, item)
	}

	if newClass {
		sortCompletions(list.Items, prefix)
		return list
	}
	for _, fn := range idx.AllFunctions() {
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(fn.Name), lowerPrefix) {
			continue
		}
		help := describeSymbol(fn)
		item := lsp.CompletionItem{
			Label:    fn.Name,
			Kind:     lsp.CompletionFunction,
			Detail:   help.detail,
			SortText: "4_" + strings.ToLower(fn.Name),
		}
		callInsertion(&item, fn.Params, hasParen)
		item.Documentation = help.documentation(true)
		list.Items = append(list.Items, item)
	}

	for _, cn := range idx.AllConsts() {
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(cn.Name), lowerPrefix) {
			continue
		}
		list.Items = append(list.Items, lsp.CompletionItem{
			Label:    cn.Name,
			Kind:     lsp.CompletionConstant,
			Detail:   cn.Detail,
			SortText: "5_" + cn.Name,
		})
	}

	for _, kw := range phpKeywords {
		if kw == "readonly" && target.LessThan(config.PHP81) {
			continue
		}
		if kw == "enum" && target.LessThan(config.PHP81) {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(kw, lowerPrefix) {
			continue
		}
		it := lsp.CompletionItem{Label: kw, Kind: lsp.CompletionKeyword, SortText: "6_" + kw}
		if !hasParen && (len(after) == 0 || after[0] == '\r' || after[0] == '\n' || after[0] == ';' || after[0] == ')') {
			if body := keywordSnippet(kw, prefix, before, node, v.Src); body != "" {
				makeSnippet(&it, body)
			}
		}
		list.Items = append(list.Items, it)
	}
	sortCompletions(list.Items, prefix)
	return list
}

func completeInstanceMembers(idx *index.Index, classFQN, prefix, caller string, hasParen bool) []lsp.CompletionItem {
	methods, props, _ := idx.CallableMembers(classFQN, caller, false)
	lowerPrefix := strings.ToLower(prefix)
	items := make([]lsp.CompletionItem, 0, len(methods)+len(props))

	for _, m := range methods {
		if m == nil || strings.EqualFold(m.Name, "__construct") {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(m.Name), lowerPrefix) {
			continue
		}
		help := describeSymbol(m)
		detail := help.detail
		sortText := memberRank(m, classFQN, "1")
		if m.IsStatic {
			// In PHP, static methods are callable via $instance->method(),
			// so surface them below instance members instead of letting the
			// editor fall back to plain word completion without parentheses.
			detail = "static " + help.detail
			sortText = "6_" + m.Name
		}
		it := lsp.CompletionItem{
			Label:    m.Name,
			Kind:     lsp.CompletionMethod,
			Detail:   detail,
			SortText: sortText,
		}
		callInsertion(&it, m.Params, hasParen)
		it.Documentation = help.documentation(true)
		items = append(items, it)
	}
	for _, p := range props {
		if p == nil || p.IsStatic {
			continue
		}
		clean := strings.TrimPrefix(p.Name, "$")
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(clean), lowerPrefix) {
			continue
		}
		it := lsp.CompletionItem{
			Label:    clean,
			Kind:     lsp.CompletionProperty,
			Detail:   p.Detail,
			SortText: memberRank(p, classFQN, "2"),
		}
		it.Documentation = describeSymbol(p).documentation(true)
		items = append(items, it)
	}
	sortCompletions(items, prefix)
	return items
}

func completeStaticMembers(idx *index.Index, classFQN, prefix, caller string, allowInstance, hasParen bool) []lsp.CompletionItem {
	methods, props, consts := idx.CallableMembers(classFQN, caller, true)
	lowerPrefix := strings.ToLower(prefix)
	items := make([]lsp.CompletionItem, 0)

	if lowerPrefix == "" || strings.HasPrefix("class", lowerPrefix) {
		items = append(items, lsp.CompletionItem{
			Label:    "class",
			Kind:     lsp.CompletionKeyword,
			Detail:   "class-string<" + classFQN + ">",
			SortText: "0_class",
		})
	}
	for _, c := range consts {
		if c == nil {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(c.Name), lowerPrefix) {
			continue
		}
		kind := lsp.CompletionConstant
		if c.Kind == lsp.SymbolEnumMember {
			kind = lsp.CompletionEnumMember
		}
		it := lsp.CompletionItem{
			Label:    c.Name,
			Kind:     kind,
			Detail:   c.Detail,
			SortText: "1_" + c.Name,
		}
		it.Documentation = describeSymbol(c).documentation(true)
		items = append(items, it)
	}
	for _, m := range methods {
		if m == nil || !m.IsStatic && !allowInstance {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(m.Name), lowerPrefix) {
			continue
		}
		help := describeSymbol(m)
		it := lsp.CompletionItem{
			Label:         m.Name,
			Kind:          lsp.CompletionMethod,
			Detail:        help.detail,
			Documentation: help.documentation(true),
			SortText:      memberRank(m, classFQN, "2"),
		}
		callInsertion(&it, m.Params, hasParen)
		items = append(items, it)
	}
	for _, p := range props {
		if p == nil || !p.IsStatic {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(strings.TrimPrefix(p.Name, "$")), lowerPrefix) {
			continue
		}
		items = append(items, lsp.CompletionItem{
			Label:         p.Name,
			Kind:          lsp.CompletionProperty,
			Detail:        p.Detail,
			SortText:      "3_" + p.Name,
			Documentation: describeSymbol(p).documentation(true),
		})
	}
	sortCompletions(items, prefix)
	return items
}

func completeUseImports(idx *index.Index, usePrefix string) []lsp.CompletionItem {
	norm := strings.ToLower(strings.TrimLeft(usePrefix, `\`))
	items := make([]lsp.CompletionItem, 0)
	for _, ts := range idx.AllTypes() {
		if ts.IsBuiltin {
			continue
		}
		if norm != "" && !strings.HasPrefix(strings.ToLower(ts.FQN), norm) && !strings.HasPrefix(strings.ToLower(ts.Name), norm) {
			continue
		}
		insert := ts.FQN
		if idxSep := strings.LastIndexByte(usePrefix, '\\'); idxSep >= 0 {
			prefixDir := usePrefix[:idxSep+1]
			if strings.HasPrefix(strings.ToLower(ts.FQN), strings.ToLower(strings.TrimLeft(prefixDir, `\`))) {
				insert = ts.FQN[len(strings.TrimLeft(prefixDir, `\`)):]
			}
		}
		kind := lsp.CompletionClass
		if ts.Kind == lsp.SymbolInterface {
			kind = lsp.CompletionInterface
		} else if ts.Kind == lsp.SymbolEnum {
			kind = lsp.CompletionEnum
		}
		items = append(items, lsp.CompletionItem{
			Label:      insert,
			Kind:       kind,
			Detail:     ts.FQN,
			FilterText: insert,
			SortText:   ts.FQN,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}

func resolveMemberCompletionClass(expr string, cursorNode *tree_sitter.Node, src []byte, sc *index.FileScope, enclosingClass string, idx *index.Index) string {
	// Use the expression ending just before the arrow, even when the
	// member name is still missing and the parser recovered with ERROR.
	end := uint(len(strings.TrimRight(expr, " \t\r\n")))
	if end == 0 || cursorNode == nil {
		return ""
	}
	root := cursorNode
	for p := root.Parent(); p != nil; p = root.Parent() {
		root = p
	}
	node := root.NamedDescendantForByteRange(end-1, end)
	for node != nil && node.Kind() == "comment" {
		end = uint(len(bytes.TrimRight(src[:node.StartByte()], " \r\n\t")))
		if end == 0 {
			return ""
		}
		node = root.NamedDescendantForByteRange(end-1, end)
	}
	for node != nil && node.EndByte() == end {
		switch node.Kind() {
		case "variable_name", "name", "arguments":
			if p := node.Parent(); p != nil && p.EndByte() == end {
				node = p
				continue
			}
		}
		return inferExprClass(node, src, sc, enclosingClass, idx)
	}
	return ""
}

func staticReceiver(expr string, node *tree_sitter.Node, src []byte, sc *index.FileScope, caller string, idx *index.Index) string {
	tok := trailingClassToken(expr)
	if !strings.HasSuffix(strings.TrimSuffix(expr, tok), "$") {
		return resolveStaticTargetClass(tok, sc, caller, idx)
	}
	if node == nil || len(expr) == 0 {
		return ""
	}
	for node.Parent() != nil {
		node = node.Parent()
	}
	end := uint(len(expr))
	scope := node.NamedDescendantForByteRange(end-1, end)
	if prop := findAncestorKind(scope, "scoped_property_access_expression"); prop != nil && prop.EndByte() == end {
		return resolveScopeClass(prop, src, sc, caller, idx)
	}
	if v := findAncestorKind(scope, "variable_name"); v != nil && v.EndByte() == end {
		return resolveScopeClass(v, src, sc, caller, idx)
	}
	return ""
}

func resolveStaticTargetClass(tok string, sc *index.FileScope, enclosingClass string, idx *index.Index) string {
	if tok == "" {
		return ""
	}
	keyword := strings.ToLower(tok)
	if base, ok := strings.CutPrefix(enclosingClass, index.AnonymousScope); ok && (keyword == "parent" || keyword == "self" || keyword == "static") {
		return base
	}
	switch keyword {
	case "self", "static":
		return idx.TraitReceiver(enclosingClass)
	case "parent":
		var parents []string
		for _, host := range index.SplitType(idx.TraitReceiver(enclosingClass), '|') {
			ts := idx.FindType(host)
			if ts == nil || ts.Parent == "" {
				return ""
			}
			parents = append(parents, ts.Parent)
		}
		return index.MergeTypes(parents...)
	default:
		return sc.ResolveClass(tok)
	}
}

func needsUseImport(fqn string, sc *index.FileScope) bool {
	if fqn == "" || !strings.Contains(fqn, `\`) {
		return false
	}
	idx := strings.LastIndexByte(fqn, '\\')
	ns := fqn[:idx]
	if strings.EqualFold(ns, sc.Namespace) {
		return false
	}
	for _, imp := range sc.ClassImports {
		if strings.EqualFold(imp, fqn) {
			return false
		}
	}
	return true
}

func useInsertion(v document.View, off uint) func(string) lsp.TextEdit {
	// Anchor imports inside the current namespace and after strict_types.
	var anchor *tree_sitter.Node
	var indent string
	root := v.Root
	for i := uint(0); i < root.ChildCount(); i++ {
		n := root.Child(i)
		if n.StartByte() >= off {
			break
		}
		switch n.Kind() {
		case "php_tag", "declare_statement", "namespace_use_declaration":
			if n.EndByte() <= off {
				anchor = n
			}
		case "namespace_definition":
			if body := n.ChildByFieldName("body"); body != nil {
				if off >= body.EndByte() {
					anchor = nil
					continue
				}
				root = body
				anchor = body.Child(0)
				indent = "    "
				i = 0 // Continue with the first child following the opening brace.
			} else {
				anchor = n
			}
		}
	}
	if anchor == nil || anchor.EndByte() > off {
		return nil
	}
	eol := "\n"
	if bytes.Contains(v.Src, []byte("\r\n")) {
		eol = "\r\n"
	}
	end := anchor.EndByte()
	if next := anchor.NextNamedSibling(); next != nil && next.Kind() == "comment" && next.StartPosition().Row == anchor.EndPosition().Row && next.EndByte() <= off {
		end = next.EndByte()
	}
	rng := v.Lines.RangeFromBytes(end, end, v.Encoding)
	return func(fqn string) lsp.TextEdit {
		return lsp.TextEdit{Range: rng, NewText: eol + indent + "use " + fqn + ";"}
	}
}

func splitTrailingIdent(s string) (ident, before string) {
	i := len(s)
	for i > 0 {
		ch := rune(s[i-1])
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_' {
			i--
		} else {
			break
		}
	}
	return s[i:], strings.TrimRight(s[:i], " \t")
}

func splitLeadingIdent(s string) (ident, rest string) {
	i := 0
	for i < len(s) {
		ch := rune(s[i])
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_' {
			i++
		} else {
			break
		}
	}
	return s[:i], s[i:]
}

func trailingClassToken(s string) string {
	i := len(s)
	for i > 0 {
		ch := rune(s[i-1])
		if unicode.IsLetter(ch) || unicode.IsDigit(ch) || ch == '_' || ch == '\\' {
			i--
		} else {
			break
		}
	}
	return s[i:]
}

func extractUseLinePrefix(before string) (string, bool) {
	lineStart := strings.LastIndexAny(before, "\r\n") + 1
	line := strings.TrimSpace(before[lineStart:])
	if !strings.HasPrefix(line, "use ") {
		return "", false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(line, "use "))
	if rest == "" || strings.ContainsAny(rest, ";{}") {
		return "", false
	}
	return rest, true
}

// Keep slices import available when future ranking rules need it.
var _ = slices.Contains[[]string, string]
