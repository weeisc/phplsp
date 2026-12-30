package analysis

import (
	"strings"
	"unicode"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

type importClause struct {
	node        *tree_sitter.Node
	kind, alias string
	unused      bool
}

type importGroup struct {
	decl    *tree_sitter.Node
	clauses []importClause
}

func readImports(decl *tree_sitter.Node, src []byte) importGroup {
	group := importGroup{decl: decl}
	body := decl.ChildByFieldName("body")
	if body == nil {
		body = decl
	}
	for i := uint(0); i < body.NamedChildCount(); i++ {
		c := body.NamedChild(i)
		if c.Kind() != "namespace_use_clause" || c.NamedChildCount() == 0 {
			continue
		}
		name := c.NamedChild(0).Utf8Text(src)
		alias := name[strings.LastIndexByte(name, '\\')+1:]
		if a := c.ChildByFieldName("alias"); a != nil {
			alias = a.Utf8Text(src)
		}
		group.clauses = append(group.clauses, importClause{node: c, kind: index.ImportKind(decl, c), alias: alias})
	}
	return group
}

// Classify unqualified names by syntax, keeping the three PHP import spaces
// distinct. A method, local variable or argument label cannot use an import.
func nameUseKind(n *tree_sitter.Node) string {
	p := n.Parent()
	if p == nil {
		return ""
	}
	switch p.Kind() {
	case "named_type", "base_clause", "class_interface_clause", "use_declaration", "attribute", "object_creation_expression", "type_list", "use_instead_of_clause":
		return "class"
	case "class_constant_access_expression":
		if p.NamedChild(0).Id() == n.Id() {
			return "class"
		}
		return ""
	case "scoped_call_expression", "scoped_property_access_expression":
		if fieldEqual(p, "scope", n) {
			return "class"
		}
		return ""
	case "function_call_expression":
		if fieldEqual(p, "function", n) {
			return "function"
		}
	case "binary_expression":
		if op := p.ChildByFieldName("operator"); op != nil && op.Kind() == "instanceof" && fieldEqual(p, "right", n) {
			return "class"
		}
	case "argument":
		if fieldEqual(p, "name", n) {
			return ""
		}
	case "variable_name", "namespace_name", "qualified_name", "relative_name", "namespace_use_clause", "member_call_expression", "member_access_expression", "nullsafe_member_call_expression", "nullsafe_member_access_expression", "method_declaration", "function_definition", "class_declaration", "trait_declaration", "enum_declaration", "interface_declaration", "enum_case", "named_label_statement", "goto_statement":
		return ""
	case "const_element":
		if p.NamedChild(0).Id() == n.Id() {
			return ""
		}
	}
	return "const"
}

func importKey(kind, name string) string {
	if kind != "const" {
		name = strings.ToLower(name)
	}
	return kind + ":" + name
}

func unusedImports(v document.View) []importGroup {
	if v.Root == nil || v.Root.HasError() {
		return nil
	}
	var result []importGroup
	var scan func(*tree_sitter.Node)
	scan = func(root *tree_sitter.Node) {
		var groups []importGroup
		used := map[string]bool{}
		docs := map[string]bool{}
		finish := func() {
			for _, g := range groups {
				// Never remove comments embedded between grouped clauses.
				text := g.decl.Utf8Text(v.Src)
				if strings.Contains(text, "/*") || strings.Contains(text, "//") || strings.Contains(text, "#") {
					continue
				}
				anyUnused := false
				for i, c := range g.clauses {
					if !used[importKey(c.kind, c.alias)] && !docs[strings.ToLower(c.alias)] {
						g.clauses[i].unused = true
						anyUnused = true
					}
				}
				if anyUnused {
					result = append(result, g)
				}
			}
			groups = nil
			clear(used)
			clear(docs)
		}
		var visit func(*tree_sitter.Node)
		visit = func(n *tree_sitter.Node) {
			switch n.Kind() {
			case "comment":
				raw := n.Utf8Text(v.Src)
				if strings.HasPrefix(raw, "/**") {
					for _, word := range strings.FieldsFunc(raw, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r < 128 }) {
						docs[strings.ToLower(word)] = true
					}
				}
				return
			case "qualified_name":
				raw := n.Utf8Text(v.Src)
				if first, _, ok := strings.Cut(raw, "\\"); ok && first != "" {
					used[importKey("class", first)] = true
				}
				return
			case "name":
				if kind := nameUseKind(n); kind != "" {
					used[importKey(kind, n.Utf8Text(v.Src))] = true
				}
				return
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				visit(n.NamedChild(i))
			}
		}
		for i := uint(0); i < root.NamedChildCount(); i++ {
			n := root.NamedChild(i)
			switch n.Kind() {
			case "namespace_definition":
				finish()
				if body := n.ChildByFieldName("body"); body != nil {
					scan(body)
				}
			case "namespace_use_declaration":
				groups = append(groups, readImports(n, v.Src))
			default:
				if len(groups) > 0 {
					visit(n)
				}
			}
		}
		finish()
	}
	scan(v.Root)
	return result
}

func (c importClause) diagnostic(v document.View) lsp.Diagnostic {
	return lsp.Diagnostic{Range: v.Lines.RangeFromNode(c.node, v.Encoding), Severity: lsp.SeverityHint, Source: "phplsp", Code: "php-unused-import", Message: "Unused import: " + c.alias}
}

func ImportDiagnostics(v document.View) []lsp.Diagnostic {
	var result []lsp.Diagnostic
	for _, g := range unusedImports(v) {
		for _, c := range g.clauses {
			if c.unused {
				result = append(result, c.diagnostic(v))
			}
		}
	}
	return result
}

// Remove adjacent unused clauses as one edit so comma ranges never overlap.
// Only consume the newline when the whole line belongs to this declaration.
func (g importGroup) edits(v document.View, only *tree_sitter.Node) []lsp.TextEdit {
	var edits []lsp.TextEdit
	remove := func(c importClause) bool { return c.unused && (only == nil || c.node.Id() == only.Id()) }
	for i := 0; i < len(g.clauses); {
		if !remove(g.clauses[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(g.clauses) && remove(g.clauses[j]) {
			j++
		}
		start, end := g.clauses[i].node.StartByte(), g.clauses[j-1].node.EndByte()
		switch {
		case j < len(g.clauses):
			if i == 0 && g.decl.ChildByFieldName("body") == nil {
				// Keep the shared function/const keyword for surviving clauses.
				start = g.clauses[0].node.NamedChild(0).StartByte()
			}
			end = g.clauses[j].node.StartByte()
		case i > 0:
			start = g.clauses[i-1].node.EndByte()
		default:
			start, end = g.decl.StartByte(), g.decl.EndByte()
			left, right := start, end
			for left > 0 && (v.Src[left-1] == ' ' || v.Src[left-1] == '\t') {
				left--
			}
			for right < uint(len(v.Src)) && (v.Src[right] == ' ' || v.Src[right] == '\t') {
				right++
			}
			if (left == 0 || v.Src[left-1] == '\n') && (right == uint(len(v.Src)) || v.Src[right] == '\r' || v.Src[right] == '\n') {
				start, end = left, right
				if end < uint(len(v.Src)) && v.Src[end] == '\r' {
					end++
				}
				if end < uint(len(v.Src)) && v.Src[end] == '\n' {
					end++
				}
			}
		}
		edits = append(edits, lsp.TextEdit{Range: v.Lines.RangeFromBytes(start, end, v.Encoding)})
		i = j
	}
	return edits
}
