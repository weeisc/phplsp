package analysis

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

// DocumentHighlight returns same-file highlight ranges for the symbol under pos.
func DocumentHighlight(v document.View, pos lsp.Position) []lsp.DocumentHighlight {
	out := make([]lsp.DocumentHighlight, 0)
	if v.Root == nil {
		return out
	}
	off := v.Lines.OffsetFromPosition(pos, v.Encoding)
	node := nodeAtOffset(v.Root, uint(off))
	if node == nil {
		return out
	}

	// Local variables: scope strictly to the enclosing callable (or program root).
	if varNode := findAncestorKind(node, "variable_name"); varNode != nil {
		target := varNode.Utf8Text(v.Src)
		scope := findEnclosingCallable(varNode)
		if scope == nil {
			scope = v.Root
		}
		walkHighlight(scope, "variable_name", target, true, v, &out)
		return out
	}

	if node.Kind() == "name" {
		target := node.Utf8Text(v.Src)
		if target == "" {
			return out
		}
		// Avoid highlighting trivial PHP keywords or tiny tokens.
		walkHighlight(v.Root, "name", target, false, v, &out)
	}
	return out
}

func walkHighlight(n *tree_sitter.Node, kind, target string, caseSensitive bool, v document.View, out *[]lsp.DocumentHighlight) {
	if n.Kind() == kind {
		txt := n.Utf8Text(v.Src)
		matched := txt == target
		if !caseSensitive {
			matched = strings.EqualFold(txt, target)
		}
		if matched {
			hlKind := lsp.HighlightRead
			if kind == "variable_name" && isWriteTarget(n) {
				hlKind = lsp.HighlightWrite
			}
			*out = append(*out, lsp.DocumentHighlight{
				Range: v.Lines.RangeFromNode(n, v.Encoding),
				Kind:  hlKind,
			})
		}
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil && !(kind == "variable_name" && isCallable(c)) {
			walkHighlight(c, kind, target, caseSensitive, v, out)
		}
	}
}

func isWriteTarget(varNode *tree_sitter.Node) bool {
	p := varNode.Parent()
	if p == nil {
		return false
	}
	if p.Kind() == "assignment_expression" {
		if left := p.ChildByFieldName("left"); left != nil && left.Id() == varNode.Id() {
			return true
		}
	}
	if p.Kind() == "simple_parameter" || p.Kind() == "property_promotion_parameter" {
		if name := p.ChildByFieldName("name"); name != nil && name.Id() == varNode.Id() {
			return true
		}
	}
	return false
}
