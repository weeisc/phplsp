package index

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/lsp"
)

// Walk a single method, never attributing nested declarations to its owner.
func walkBody(n *tree_sitter.Node, visit func(*tree_sitter.Node)) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "anonymous_class", "class_declaration", "function_definition", "anonymous_function", "anonymous_function_creation_expression", "arrow_function":
		return
	}
	visit(n)
	for i := uint(0); i < n.NamedChildCount(); i++ {
		walkBody(n.NamedChild(i), visit)
	}
}

func classMap(value *tree_sitter.Node, src []byte, sc *FileScope) string {
	if value == nil || value.Kind() != "array_creation_expression" {
		return ""
	}
	var types []string
	for i := uint(0); i < value.NamedChildCount(); i++ {
		entry := value.NamedChild(i)
		if entry.Kind() == "comment" {
			continue
		}
		if entry.Kind() != "array_element_initializer" || entry.NamedChildCount() == 0 {
			return ""
		}
		v := entry.NamedChild(entry.NamedChildCount() - 1)
		cls := ClassLiteral(v, src, sc)
		if cls == "" {
			cls = trimFQN(literal(v, src))
		}
		if !className.MatchString(cls) {
			return ""
		}
		types = append(types, cls)
	}
	return MergeTypes(types...)
}

func (ts *TypeSymbol) inferDispatch(body *tree_sitter.Node, src []byte, sc *FileScope) {
	var getter string
	maps := map[string]string{}
	for i := uint(0); i < body.NamedChildCount(); i++ {
		p := body.NamedChild(i)
		if p.Kind() != "property_declaration" || !hasChildKind(p, "static_modifier") {
			continue
		}
		for j := uint(0); j < p.NamedChildCount(); j++ {
			el := p.NamedChild(j)
			if el.Kind() == "property_element" && el.NamedChildCount() == 2 {
				maps["self::"+el.NamedChild(0).Utf8Text(src)] = classMap(el.NamedChild(1), src, sc)
			}
		}
	}
	for i := uint(0); i < body.NamedChildCount(); i++ {
		fn := body.NamedChild(i)
		if fn.Kind() != "method_declaration" || fn.ChildByFieldName("name") == nil {
			continue
		}
		name := strings.ToLower(fn.ChildByFieldName("name").Utf8Text(src))
		m := ts.Methods[name]
		block := fn.ChildByFieldName("body")
		if m == nil || block == nil {
			continue
		}
		if name == "__call" && len(m.Params) == 2 {
			getter = forwardedGetter(block, "$"+m.Params[0].Name, src)
		} else if m.ObjectType == "" && fn.ChildByFieldName("return_type") == nil && DocType(m.Doc, "@return", "") == "" {
			m.ObjectType = cachedFactory(block, maps, src, sc)
		}
	}
	if target := ts.Methods[getter]; target != nil {
		ts.Proxy = target.ObjectType
	}
}

// Require the same cache element on all non-null returns. Ignore the cache
// hit only when all writes establish concrete object types.
func cachedFactory(block *tree_sitter.Node, maps map[string]string, src []byte, sc *FileScope) string {
	var key string
	writes := map[string][]string{}
	valid := true
	walkBody(block, func(n *tree_sitter.Node) {
		switch n.Kind() {
		case "return_statement":
			v := n.NamedChild(0)
			if v != nil && v.Kind() == "null" {
				return
			}
			if v == nil || v.Kind() != "subscript_expression" || !strings.HasPrefix(v.Utf8Text(src), "$this->") || key != "" && key != v.Utf8Text(src) {
				valid = false
				return
			}
			key = v.Utf8Text(src)
		case "assignment_expression":
			left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if left == nil || left.Kind() != "subscript_expression" || right == nil {
				return
			}
			typ := ""
			if right.Kind() == "object_creation_expression" {
				typ = factoryType(right, src, sc)
				if expr := right.NamedChild(0); expr != nil && expr.Kind() == "parenthesized_expression" {
					if sub := expr.NamedChild(0); sub != nil && sub.Kind() == "subscript_expression" && sub.NamedChildCount() == 2 {
						typ = maps[sub.NamedChild(0).Utf8Text(src)]
					}
				}
			}
			k := left.Utf8Text(src)
			writes[k] = append(writes[k], typ)
		}
	})
	if !valid || key == "" {
		return ""
	}
	return MergeTypes(writes[key]...)
}

// Match $obj=$this->factory(...); $obj->{$name}(...), with the original
// __call method-name parameter. Unrelated dynamic calls are not proxies.
func forwardedGetter(body *tree_sitter.Node, param string, src []byte) string {
	getters := map[string]string{}
	var target string
	valid := true
	walkBody(body, func(n *tree_sitter.Node) {
		switch n.Kind() {
		case "assignment_expression":
			lhs, rhs := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if lhs == nil || lhs.Kind() != "variable_name" {
				return
			}
			key := lhs.Utf8Text(src)
			if key == param {
				valid = false
			}
			if _, ok := getters[key]; ok {
				getters[key] = ""
				return
			}
			getters[key] = ""
			if rhs == nil || rhs.Kind() != "member_call_expression" {
				return
			}
			obj, name := rhs.ChildByFieldName("object"), rhs.ChildByFieldName("name")
			if obj != nil && obj.Utf8Text(src) == "$this" && name != nil && name.Kind() == "name" {
				getters[key] = strings.ToLower(name.Utf8Text(src))
			}
		case "member_call_expression":
			obj, name := n.ChildByFieldName("object"), n.ChildByFieldName("name")
			if obj != nil && name != nil && name.Utf8Text(src) == param {
				if target != "" {
					valid = false
				}
				target = getters[obj.Utf8Text(src)]
				if target == "" {
					valid = false
				}
			}
		}
	})
	if !valid {
		return ""
	}
	return target
}

func (idx *Index) proxyMethod(ts *TypeSymbol, name string) *Symbol {
	if ts == nil || ts.Proxy == "" || strings.HasPrefix(name, "__") {
		return nil
	}
	m := idx.commonMethod(strings.Split(ts.Proxy, "|"), name)
	if m == nil || m.IsStatic || m.Kind != lsp.SymbolMethod {
		return nil
	}
	m.Virtual = true
	m.ObjectType = "" // __call need not return the forwarded result.
	m.FQN = ts.FQN + "::" + name
	return m
}
