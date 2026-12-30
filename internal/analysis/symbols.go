package analysis

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

// DocumentSymbols extracts a hierarchical LSP DocumentSymbol tree for a PHP file.
func DocumentSymbols(v document.View) []lsp.DocumentSymbol {
	symbols := make([]lsp.DocumentSymbol, 0)
	if v.Root == nil {
		return symbols
	}

	var activeNS *lsp.DocumentSymbol
	for i := uint(0); i < v.Root.NamedChildCount(); i++ {
		child := v.Root.NamedChild(i)
		if child == nil {
			continue
		}

		if child.Kind() == "namespace_definition" {
			nsSym, isSemicolon := buildNamespaceSymbol(child, v)
			if isSemicolon {
				symbols = append(symbols, nsSym)
				activeNS = &symbols[len(symbols)-1]
			} else {
				activeNS = nil
				symbols = append(symbols, nsSym)
			}
			continue
		}

		extracted := extractTopLevelOrMember(child, v)
		if len(extracted) == 0 {
			continue
		}
		if activeNS != nil {
			activeNS.Children = append(activeNS.Children, extracted...)
			extendRangeEnd(&activeNS.Range, extracted[len(extracted)-1].Range.End)
		} else {
			symbols = append(symbols, extracted...)
		}
	}

	return symbols
}

func extendRangeEnd(r *lsp.Range, end lsp.Position) {
	if end.Line > r.End.Line || (end.Line == r.End.Line && end.Character > r.End.Character) {
		r.End = end
	}
}

func buildNamespaceSymbol(n *tree_sitter.Node, v document.View) (lsp.DocumentSymbol, bool) {
	nameNode := n.ChildByFieldName("name")
	name := "(global)"
	selNode := n
	if nameNode != nil {
		if t := strings.TrimSpace(nameNode.Utf8Text(v.Src)); t != "" {
			name = t
		}
		selNode = nameNode
	}

	sym := lsp.DocumentSymbol{
		Name:           name,
		Kind:           lsp.SymbolNamespace,
		Range:          v.Lines.RangeFromNode(n, v.Encoding),
		SelectionRange: v.Lines.RangeFromNode(selNode, v.Encoding),
	}

	body := n.ChildByFieldName("body")
	if body == nil {
		return sym, true
	}

	for i := uint(0); i < body.NamedChildCount(); i++ {
		if c := body.NamedChild(i); c != nil {
			sym.Children = append(sym.Children, extractTopLevelOrMember(c, v)...)
		}
	}
	return sym, false
}

func extractTopLevelOrMember(n *tree_sitter.Node, v document.View) []lsp.DocumentSymbol {
	switch n.Kind() {
	case "class_declaration":
		return []lsp.DocumentSymbol{buildTypeSymbol(n, lsp.SymbolClass, v)}
	case "interface_declaration":
		return []lsp.DocumentSymbol{buildTypeSymbol(n, lsp.SymbolInterface, v)}
	case "trait_declaration":
		return []lsp.DocumentSymbol{buildTypeSymbol(n, lsp.SymbolClass, v)}
	case "enum_declaration":
		return []lsp.DocumentSymbol{buildTypeSymbol(n, lsp.SymbolEnum, v)}
	case "function_definition":
		return []lsp.DocumentSymbol{buildCallableSymbol(n, lsp.SymbolFunction, v)}
	case "method_declaration":
		return []lsp.DocumentSymbol{buildMethodSymbol(n, v)}
	case "property_declaration":
		return buildPropertySymbols(n, v)
	case "const_declaration":
		return buildConstSymbols(n, v)
	case "enum_case":
		return []lsp.DocumentSymbol{buildEnumCaseSymbol(n, v)}
	default:
		return nil
	}
}

func buildTypeSymbol(n *tree_sitter.Node, kind lsp.SymbolKind, v document.View) lsp.DocumentSymbol {
	nameNode := n.ChildByFieldName("name")
	name := "<anonymous>"
	selNode := n
	if nameNode != nil {
		name = nameNode.Utf8Text(v.Src)
		selNode = nameNode
	}

	detail := ""
	if n.Kind() == "trait_declaration" {
		detail = "trait"
	} else if n.Kind() == "enum_declaration" {
		if t := findFirstNamedChild(n, "primitive_type"); t != nil {
			detail = ": " + t.Utf8Text(v.Src)
		}
	}

	sym := lsp.DocumentSymbol{
		Name:           name,
		Detail:         detail,
		Kind:           kind,
		Range:          v.Lines.RangeFromNode(n, v.Encoding),
		SelectionRange: v.Lines.RangeFromNode(selNode, v.Encoding),
	}

	body := n.ChildByFieldName("body")
	if body == nil {
		return sym
	}

	for i := uint(0); i < body.NamedChildCount(); i++ {
		if member := body.NamedChild(i); member != nil {
			sym.Children = append(sym.Children, extractTopLevelOrMember(member, v)...)
		}
	}
	return sym
}

func buildCallableSymbol(n *tree_sitter.Node, kind lsp.SymbolKind, v document.View) lsp.DocumentSymbol {
	nameNode := n.ChildByFieldName("name")
	name := "<anonymous>"
	selNode := n
	if nameNode != nil {
		name = nameNode.Utf8Text(v.Src)
		selNode = nameNode
	}

	detail := buildSignatureDetail(n, v)
	return lsp.DocumentSymbol{
		Name:           name,
		Detail:         detail,
		Kind:           kind,
		Range:          v.Lines.RangeFromNode(n, v.Encoding),
		SelectionRange: v.Lines.RangeFromNode(selNode, v.Encoding),
	}
}

func buildMethodSymbol(n *tree_sitter.Node, v document.View) lsp.DocumentSymbol {
	nameNode := n.ChildByFieldName("name")
	kind := lsp.SymbolMethod
	if nameNode != nil && strings.EqualFold(nameNode.Utf8Text(v.Src), "__construct") {
		kind = lsp.SymbolConstructor
	}
	sym := buildCallableSymbol(n, kind, v)

	// Surface PHP 8.0+ constructor promoted properties as children or siblings?
	// Nesting under __construct keeps the outline accurate to the AST span.
	if kind == lsp.SymbolConstructor {
		if params := n.ChildByFieldName("parameters"); params != nil {
			for i := uint(0); i < params.NamedChildCount(); i++ {
				p := params.NamedChild(i)
				if p == nil || p.Kind() != "property_promotion_parameter" {
					continue
				}
				pName := p.ChildByFieldName("name")
				if pName == nil {
					continue
				}
				detail := ""
				if pType := p.ChildByFieldName("type"); pType != nil {
					detail = pType.Utf8Text(v.Src)
				}
				sym.Children = append(sym.Children, lsp.DocumentSymbol{
					Name:           pName.Utf8Text(v.Src),
					Detail:         detail,
					Kind:           lsp.SymbolProperty,
					Range:          v.Lines.RangeFromNode(p, v.Encoding),
					SelectionRange: v.Lines.RangeFromNode(pName, v.Encoding),
				})
			}
		}
	}

	return sym
}

func buildPropertySymbols(n *tree_sitter.Node, v document.View) []lsp.DocumentSymbol {
	var out []lsp.DocumentSymbol
	typeDetail := ""
	if t := n.ChildByFieldName("type"); t != nil {
		typeDetail = t.Utf8Text(v.Src)
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child == nil || child.Kind() != "property_element" {
			continue
		}
		nameNode := child.ChildByFieldName("name")
		if nameNode == nil {
			continue
		}
		out = append(out, lsp.DocumentSymbol{
			Name:           nameNode.Utf8Text(v.Src),
			Detail:         typeDetail,
			Kind:           lsp.SymbolProperty,
			Range:          v.Lines.RangeFromNode(child, v.Encoding),
			SelectionRange: v.Lines.RangeFromNode(nameNode, v.Encoding),
		})
	}
	return out
}

func buildConstSymbols(n *tree_sitter.Node, v document.View) []lsp.DocumentSymbol {
	var out []lsp.DocumentSymbol
	typeDetail := ""
	if t := n.ChildByFieldName("type"); t != nil {
		typeDetail = t.Utf8Text(v.Src)
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		child := n.NamedChild(i)
		if child == nil || child.Kind() != "const_element" {
			continue
		}
		nameNode := child.NamedChild(0)
		if nameNode == nil {
			continue
		}
		out = append(out, lsp.DocumentSymbol{
			Name:           nameNode.Utf8Text(v.Src),
			Detail:         typeDetail,
			Kind:           lsp.SymbolConstant,
			Range:          v.Lines.RangeFromNode(child, v.Encoding),
			SelectionRange: v.Lines.RangeFromNode(nameNode, v.Encoding),
		})
	}
	return out
}

func buildEnumCaseSymbol(n *tree_sitter.Node, v document.View) lsp.DocumentSymbol {
	nameNode := n.ChildByFieldName("name")
	name := "<case>"
	selNode := n
	if nameNode != nil {
		name = nameNode.Utf8Text(v.Src)
		selNode = nameNode
	}
	detail := ""
	if val := n.ChildByFieldName("value"); val != nil {
		detail = "= " + val.Utf8Text(v.Src)
	}
	return lsp.DocumentSymbol{
		Name:           name,
		Detail:         detail,
		Kind:           lsp.SymbolEnumMember,
		Range:          v.Lines.RangeFromNode(n, v.Encoding),
		SelectionRange: v.Lines.RangeFromNode(selNode, v.Encoding),
	}
}

func buildSignatureDetail(n *tree_sitter.Node, v document.View) string {
	var b strings.Builder
	if params := n.ChildByFieldName("parameters"); params != nil {
		b.WriteString(strings.ReplaceAll(strings.ReplaceAll(params.Utf8Text(v.Src), "\r\n", " "), "\n", " "))
	} else {
		b.WriteString("()")
	}
	if ret := n.ChildByFieldName("return_type"); ret != nil {
		b.WriteString(": ")
		b.WriteString(ret.Utf8Text(v.Src))
	}
	return b.String()
}

func findFirstNamedChild(n *tree_sitter.Node, kind string) *tree_sitter.Node {
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && c.Kind() == kind {
			return c
		}
	}
	return nil
}
