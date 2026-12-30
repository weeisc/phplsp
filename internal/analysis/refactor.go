package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func editBytes(v document.View, start, end uint, text string) lsp.TextEdit {
	return lsp.TextEdit{Range: v.Lines.RangeFromBytes(start, end, v.Encoding), NewText: text}
}

func lineEnding(v document.View) string {
	if bytes.Contains(v.Src, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func indentAt(v document.View, off uint) string {
	start := bytes.LastIndexByte(v.Src[:off], '\n') + 1
	end := start
	for end < int(off) && (v.Src[end] == ' ' || v.Src[end] == '\t') {
		end++
	}
	return string(v.Src[start:end])
}

func indentUnit(v document.View, n *tree_sitter.Node) string {
	outer := indentAt(v, n.StartByte())
	if body := n.ChildByFieldName("body"); body != nil && body.NamedChildCount() > 0 {
		inner := indentAt(v, body.NamedChild(0).StartByte())
		if strings.HasPrefix(inner, outer) && inner != outer {
			return inner[len(outer):]
		}
	}
	if strings.Contains(outer, "\t") {
		return "\t"
	}
	return "    "
}

func declarationAt(v document.View, at uint) *tree_sitter.Node {
	for n := nodeAtOffset(v.Root, at); n != nil; n = n.Parent() {
		switch n.Kind() {
		case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration", "method_declaration", "function_definition", "property_declaration", "const_declaration":
			return n
		case "anonymous_class", "anonymous_function", "arrow_function":
			return nil
		}
	}
	return nil
}

func inHeader(n *tree_sitter.Node, off uint) bool {
	if n == nil {
		return false
	}
	body := n.ChildByFieldName("body")
	return body == nil || off < body.StartByte()
}

func refactorContext(v document.View, p lsp.CodeActionParams) bool {
	if v.Root == nil || v.Root.HasError() {
		return false
	}
	if p.Range.Start != p.Range.End {
		return true
	}
	off := uint(v.Lines.OffsetFromPosition(p.Range.Start, v.Encoding))
	n := declarationAt(v, off)
	return inHeader(n, off) || n != nil && n.Kind() == "method_declaration" && strings.EqualFold(n.ChildByFieldName("name").Utf8Text(v.Src), "__construct")
}

func refactorActions(v document.View, idx *index.Index, p lsp.CodeActionParams, version config.PHPVersion, wants func(string) bool) []lsp.CodeAction {
	if !editableURI(v.URI, "") {
		return nil
	}
	var out []lsp.CodeAction
	add := func(kind, title string, edits ...lsp.TextEdit) {
		if len(edits) > 0 && wants(kind) {
			out = append(out, lsp.CodeAction{Title: title, Kind: kind, Edit: &lsp.WorkspaceEdit{Changes: map[string][]lsp.TextEdit{v.URI: edits}}})
		}
	}
	start, end := uint(v.Lines.OffsetFromPosition(p.Range.Start, v.Encoding)), uint(v.Lines.OffsetFromPosition(p.Range.End, v.Encoding))
	if end < start {
		return nil
	}
	for start < end && strings.ContainsRune(" \t\r\n", rune(v.Src[start])) {
		start++
	}
	for end > start && strings.ContainsRune(" \t\r\n", rune(v.Src[end-1])) {
		end--
	}
	decl := declarationAt(v, start)
	if decl == nil {
		return nil
	}
	if end > start && wants("refactor.extract.function") {
		title, edits := extractFunction(v, idx, decl, start, end)
		add("refactor.extract.function", title, edits...)
	}
	header := inHeader(decl, start)
	if header && wants("refactor.rewrite.phpdoc") {
		add("refactor.rewrite.phpdoc", "Generate PHPDoc", generateDoc(v, decl)...)
	}
	if header && wants("refactor.rewrite.psr") {
		if a := psrAction(v, idx, decl, start); a != nil {
			out = append(out, *a)
		}
	}
	if !header && !wants("refactor.rewrite.promote") {
		return out
	}
	class := findAncestorKind(decl, "class_declaration")
	if class == nil {
		return out
	}
	sc := index.ParseFileScope(v.Root, v.Src, class.StartByte())
	t := idx.FindType(sc.ResolveClass(class.ChildByFieldName("name").Utf8Text(v.Src)))
	if t == nil || t.Incomplete || document.NormalizeURI(t.URI) != document.NormalizeURI(v.URI) || t.Range != v.Lines.RangeFromNode(class, v.Encoding) {
		return out
	}
	if class.Id() == decl.Id() && header && wants("quickfix") {
		add("quickfix", "Implement missing methods", implementMethods(v, idx, class, t)...)
	}
	if wants("refactor.extract.interface") && header && (decl.Id() == class.Id() || decl.Kind() == "method_declaration" && end > start) {
		if a := extractInterface(v, idx, sc, class, t, start, end); a != nil {
			out = append(out, *a)
		}
	}
	if wants("refactor.rewrite.promote") && !version.LessThan(config.PHP80) && (decl.Kind() == "property_declaration" || decl.Kind() == "method_declaration" && strings.EqualFold(decl.ChildByFieldName("name").Utf8Text(v.Src), "__construct")) {
		for _, a := range promotions(v, class, t, sc, start, version) {
			add("refactor.rewrite.promote", "Promote constructor property "+a.name, a.edits...)
		}
	}
	return out
}

func generateDoc(v document.View, n *tree_sitter.Node) []lsp.TextEdit {
	if index.PrecedingPHPDoc(n, v.Src) != "" {
		return nil
	}
	if prev := n.PrevNamedSibling(); prev != nil && prev.Kind() == "comment" && strings.HasPrefix(prev.Utf8Text(v.Src), "/**") {
		return nil
	}
	var lines []string
	switch n.Kind() {
	case "function_definition", "method_declaration":
		params := n.ChildByFieldName("parameters")
		if params == nil {
			return nil
		}
		for i := uint(0); i < params.NamedChildCount(); i++ {
			param := params.NamedChild(i)
			name := param.ChildByFieldName("name")
			if name == nil {
				continue
			}
			label := name.Utf8Text(v.Src)
			if param.Kind() == "variadic_parameter" {
				label = "..." + label
			}
			typ := docNative(param.ChildByFieldName("type"), v.Src)
			if d := param.ChildByFieldName("default_value"); d != nil && d.Kind() == "null" && typ != "mixed" && !strings.Contains(typ, "null") {
				typ += "|null"
			}
			lines = append(lines, "@param "+typ+" "+label)
		}
		name := strings.ToLower(n.ChildByFieldName("name").Utf8Text(v.Src))
		if name != "__construct" && name != "__destruct" {
			typ := docNative(n.ChildByFieldName("return_type"), v.Src)
			if body := n.ChildByFieldName("body"); body != nil && n.ChildByFieldName("return_type") == nil {
				if isGenerator(body, v.Src) {
					typ = "\\Generator"
				} else if !returnsValue(body) {
					typ = "void"
				}
			}
			lines = append(lines, "@return "+typ)
		}
	case "property_declaration", "const_declaration":
		lines = []string{"@var " + docNative(n.ChildByFieldName("type"), v.Src)}
	}
	if len(lines) == 0 {
		return nil
	}
	sep := lineEnding(v) + indentAt(v, n.StartByte())
	text := "/**" + sep + " * " + strings.Join(lines, sep+" * ") + sep + " */" + sep
	return []lsp.TextEdit{editBytes(v, n.StartByte(), n.StartByte(), text)}
}

func returnsValue(n *tree_sitter.Node) bool {
	if isCallable(n) {
		return false
	}
	if n.Kind() == "return_statement" {
		return expressionChild(n) != nil
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if returnsValue(n.NamedChild(i)) {
			return true
		}
	}
	return false
}

func docNative(n *tree_sitter.Node, src []byte) string {
	if n == nil {
		return "mixed"
	}
	raw := strings.Join(strings.Fields(n.Utf8Text(src)), "")
	if strings.HasPrefix(raw, "?") {
		return raw[1:] + "|null"
	}
	return raw
}
