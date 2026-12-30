package analysis

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

func (f *flowCheck) guarded(n *tree_sitter.Node, object, key string, method bool) bool {
	return f.withinGuard(n, func(cond *tree_sitter.Node, positive bool) bool {
		return f.matchesGuard(cond, positive, object, key, method)
	})
}

// Follow the taken branch, including short-circuit expressions. A check
// before an early return can also protect the following statements.
func (f *flowCheck) withinGuard(n *tree_sitter.Node, match func(*tree_sitter.Node, bool) bool) bool {
	for cur := n; cur != nil && !isCallable(cur); cur = cur.Parent() {
		p := cur.Parent()
		if p == nil {
			break
		}
		var cond *tree_sitter.Node
		positive := true
		switch p.Kind() {
		case "compound_statement", "program":
			prev := cur.PrevNamedSibling()
			for prev != nil && prev.Kind() == "comment" {
				prev = prev.PrevNamedSibling()
			}
			if prev != nil && prev.Kind() == "if_statement" && prev.ChildByFieldName("alternative") == nil && terminates(prev.ChildByFieldName("body"), f.v.Src) {
				cond = prev.ChildByFieldName("condition")
				positive = false
			}
		case "if_statement", "else_if_clause", "conditional_expression":
			if fieldEqual(p, "body", cur) {
				cond = p.ChildByFieldName("condition")
			} else if fieldEqual(p, "alternative", cur) {
				cond = p.ChildByFieldName("condition")
				positive = false
			}
		case "binary_expression":
			if op := p.ChildByFieldName("operator"); op != nil && fieldEqual(p, "right", cur) && (op.Kind() == "&&" || op.Kind() == "||") {
				cond = p.ChildByFieldName("left")
				positive = op.Kind() == "&&"
			}
		}
		if cond != nil && match(cond, positive) {
			return true
		}
	}
	return false
}

func (f *flowCheck) matchesGuard(n *tree_sitter.Node, positive bool, object, key string, method bool) bool {
	if n == nil {
		return false
	}
	src := f.v.Src
	switch n.Kind() {
	case "parenthesized_expression":
		return f.matchesGuard(n.NamedChild(0), positive, object, key, method)
	case "unary_op_expression":
		if n.Child(0) != nil && n.Child(0).Kind() == "!" {
			return f.matchesGuard(n.ChildByFieldName("argument"), !positive, object, key, method)
		}
	case "binary_expression":
		left, op, right := n.ChildByFieldName("left"), n.ChildByFieldName("operator"), n.ChildByFieldName("right")
		if op == nil || left == nil || right == nil {
			return false
		}
		if op.Kind() == "&&" && positive || op.Kind() == "||" && !positive {
			return f.matchesGuard(left, positive, object, key, method) || f.matchesGuard(right, positive, object, key, method)
		}
		if (op.Kind() == "===" || op.Kind() == "==") && right.Kind() == "boolean" {
			return f.matchesGuard(left, positive == strings.EqualFold(right.Utf8Text(src), "true"), object, key, method)
		}
		if positive && op.Kind() == "instanceof" && key != "" && left.Utf8Text(src) == object {
			class := resolveScopeClass(right, src, f.scope, f.class, f.idx)
			if method {
				return f.idx.FindMethod(class, key) != nil
			}
			return f.idx.FindProperty(class, key) != nil
		}
	case "function_call_expression":
		fn, args := n.ChildByFieldName("function"), n.ChildByFieldName("arguments")
		if fn == nil || args == nil {
			return false
		}
		switch strings.ToLower(strings.TrimPrefix(fn.Utf8Text(src), "\\")) {
		case "isset", "empty":
			if method || positive != strings.EqualFold(fn.Utf8Text(src), "isset") {
				return false
			}
			if key != "" {
				object += "->" + key
			}
			for i := uint(0); i < args.NamedChildCount(); i++ {
				v := args.NamedChild(i).NamedChild(0)
				// A successful isset($row->id) or !empty($row->id)
				// also establishes the receiver, never the index expression.
				for v != nil {
					if v.Utf8Text(src) == object {
						return true
					}
					switch v.Kind() {
					case "subscript_expression":
						v = v.NamedChild(0)
					case "member_access_expression", "nullsafe_member_access_expression":
						v = v.ChildByFieldName("object")
					default:
						v = nil
					}
				}
			}
		case "property_exists", "method_exists":
			return positive && key != "" && method == strings.EqualFold(strings.TrimPrefix(fn.Utf8Text(src), "\\"), "method_exists") && args.NamedChildCount() == 2 && args.NamedChild(0).Utf8Text(src) == object && index.ArgumentKey(n, 1, src, f.scope) == key
		}
	}
	return false
}
