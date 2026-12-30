package analysis

import (
	"strings"

	"github.com/weeisc/phplsp/internal/index"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Only infer special behavior for the actual global functions.
// An imported or namespaced function with the same short name may do something else.
func (r *typeResolver) globalBuiltin(raw string, declared *index.Symbol) bool {
	return (strings.HasPrefix(raw, "\\") || r.scope.FunctionImports[strings.ToLower(raw)] == "") &&
		(declared == nil || declared.IsBuiltin && strings.EqualFold(declared.FQN, strings.TrimPrefix(raw, "\\")))
}

func (r *typeResolver) arrayResult(call *tree_sitter.Node, helper string, depth int) string {
	switch helper {
	case "array_map":
		if args := call.ChildByFieldName("arguments"); args == nil || args.NamedChildCount() != 2 {
			return ""
		}
		if elem := r.mappedValue(argumentValue(call, 0, "$callback", r.src), depth+1); elem != "" {
			return "array<" + elem + ">"
		}
	case "array_values", "array_filter", "array_reverse", "array_slice", "array_unique", "array_chunk":
		items := r.genericArgument(argumentValue(call, 0, "$array", r.src), depth+1)
		if strings.HasPrefix(items, "array<") {
			if helper == "array_chunk" {
				return "array<" + items + ">"
			}
			return items
		}
	}
	return ""
}

func (r *typeResolver) mappedValue(fn *tree_sitter.Node, depth int) string {
	if fn == nil || depth >= 64 || r.remaining <= 0 || (fn.Kind() != "arrow_function" && fn.Kind() != "anonymous_function") {
		return ""
	}
	if typ := fn.ChildByFieldName("return_type"); typ != nil {
		raw := typ.Utf8Text(r.src)
		if raw != "mixed" && raw != "object" && raw != "array" {
			return r.bind(r.scope.ObjectType(raw), r.class, r.class)
		}
	}
	body := fn.ChildByFieldName("body")
	if body == nil {
		return ""
	}
	if isGenerator(body, r.src) {
		return ""
	}
	if body.Kind() != "compound_statement" {
		return r.genericArgument(body, depth+1)
	}
	// Require an unconditional final return and the same inferred value type at
	// each early return. Do not consume returns from closures nested in the mapper.
	if last := expressionChild(body); last == nil || last.Kind() != "return_statement" {
		return ""
	}
	var result string
	var visit func(*tree_sitter.Node) bool
	visit = func(n *tree_sitter.Node) bool {
		if r.remaining <= 0 {
			return false
		}
		r.remaining--
		switch n.Kind() {
		case "comment", "expression_statement":
			return true
		case "return_statement":
			typ := r.genericArgument(expressionChild(n), depth+1)
			if typ == "" || result != "" && result != typ {
				return false
			}
			result = typ
			return true
		case "if_statement", "else_if_clause", "else_clause":
			branch := n.ChildByFieldName("body")
			if branch == nil || !visit(branch) {
				return false
			}
			for i := uint(0); i < n.NamedChildCount(); i++ {
				child := n.NamedChild(i)
				if (child.Kind() == "else_if_clause" || child.Kind() == "else_clause") && !visit(child) {
					return false
				}
			}
			return true
		case "compound_statement":
			for i := uint(0); i < n.NamedChildCount(); i++ {
				if !visit(n.NamedChild(i)) {
					return false
				}
			}
			return true
		}
		return false
	}
	if !visit(body) {
		return ""
	}
	return result
}

func (r *typeResolver) mappedCollection(call *tree_sitter.Node, receiver string, flat bool, depth int) string {
	fn := argumentValue(call, 0, "$callback", r.src)
	if fn == nil {
		return index.SupportCollection
	}
	// The receiver was already resolved. Rewalking it for each callback
	// parameter makes a chain of identity maps exponential.
	prevID, prevElem := r.callbackID, r.callbackElement
	r.callbackID, r.callbackElement = fn.Id(), index.CollectionElement(receiver)
	elem := r.mappedValue(fn, depth+1)
	r.callbackID, r.callbackElement = prevID, prevElem
	if flat {
		elem = index.CollectionElement(elem)
	}
	if elem == "" {
		return index.SupportCollection
	}
	return index.SupportCollection + "<" + elem + ">"
}
