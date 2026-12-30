package analysis

import (
	"strconv"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func literalKey(n *tree_sitter.Node, src []byte) string {
	if n == nil {
		return ""
	}
	switch n.Kind() {
	case "integer", "string", "encapsed_string":
		return index.ShapeKey(n.Utf8Text(src))
	}
	return ""
}

// A quoted literal is a completion site only when it is the actual offset,
// not an argument, a string within a nested expression, or part of the receiver.
func keySite(node *tree_sitter.Node, off uint) (*tree_sitter.Node, *tree_sitter.Node) {
	sub := findAncestorKind(node, "subscript_expression")
	if sub == nil || sub.NamedChildCount() != 2 {
		return nil, nil
	}
	key := sub.NamedChild(1)
	if key.Kind() != "string" && key.Kind() != "encapsed_string" || off <= key.StartByte() || off >= key.EndByte() {
		return nil, nil
	}
	return sub.NamedChild(0), key
}

func keySuggestions(typ, prefix string) []lsp.CompletionItem {
	var items []lsp.CompletionItem
	for _, f := range index.CommonFields(typ) {
		if !strings.HasPrefix(f.Key, prefix) {
			continue
		}
		detail := f.Type
		if f.Optional {
			detail += " (optional)"
		}
		items = append(items, lsp.CompletionItem{Kind: lsp.CompletionField, Label: f.Key, Detail: detail})
	}
	return items
}

func tupleElement(list *tree_sitter.Node, name, typ string, src []byte) string {
	slot := 0
	for i := uint(0); i < list.ChildCount(); i++ {
		child := list.Child(i)
		if child.Kind() == "," {
			slot++
			continue
		}
		if child.Kind() == "=>" {
			return ""
		}
		if child.Kind() == "variable_name" && child.Utf8Text(src) == name {
			for _, field := range index.CommonFields(typ) {
				if field.Key == strconv.Itoa(slot) {
					return field.Type
				}
			}
			if !strings.HasPrefix(typ, "array{") {
				return index.CollectionElement(typ)
			}
			return ""
		}
	}
	return ""
}
