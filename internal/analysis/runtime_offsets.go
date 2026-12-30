package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

// An unknown key can be used to read back a write to the same offset, but
// only while both operands remain stable. Do not turn it into a shape key.
func (r *typeResolver) runtimeOffset(sub *tree_sitter.Node, typ string, depth int) string {
	if sub.NamedChildCount() != 2 || sub.NamedChild(0).Kind() != "variable_name" || sub.NamedChild(1).Kind() != "variable_name" || depth > 44 || r.remaining <= 0 {
		return ""
	}
	base, key := sub.NamedChild(0).Utf8Text(r.src), sub.NamedChild(1).Utf8Text(r.src)
	if base == key {
		return ""
	}
	for cur := sub; cur != nil && !isCallable(cur); cur = cur.Parent() {
		if includesNode(cur.ChildByFieldName("body"), sub) {
			switch cur.Kind() {
			case "foreach_statement":
				if pair := findFirstNamedChild(cur, "pair"); pair != nil && pair.NamedChildCount() >= 2 && pair.NamedChild(0).Utf8Text(r.src) == key {
					if cur.NamedChild(0).Utf8Text(r.src) == base {
						return index.CollectionElement(typ)
					}
					return ""
				}
			case "if_statement", "else_if_clause", "while_statement":
				if keys, exists := r.guardedKeys(cur.ChildByFieldName("condition"), base, key, depth); exists {
					if keys == "" {
						return index.CollectionElement(typ)
					}
					return knownOffsetType(typ, keys)
				}
			}
		}
		if block := cur.Parent(); block != nil && (block.Kind() == "compound_statement" || block.Kind() == "program") {
			if value, found := r.offsetWrite(block, cur, base, key, depth); found {
				return value
			}
		}

	}
	return ""
}

func (r *typeResolver) guardedKeys(cond *tree_sitter.Node, base, key string, depth int) (string, bool) {
	for cond != nil && cond.Kind() == "parenthesized_expression" {
		cond = expressionChild(cond)
	}
	if cond == nil || depth > 48 {
		return "", false
	}
	if cond.Kind() == "binary_expression" {
		op, left, right := cond.ChildByFieldName("operator"), cond.ChildByFieldName("left"), cond.ChildByFieldName("right")
		if op == nil || left == nil || right == nil {
			return "", false
		}
		switch op.Kind() {
		case "&&":
			if keys, ok := r.guardedKeys(right, base, key, depth+1); ok {
				return keys, true
			}
			return r.guardedKeys(left, base, key, depth+1)
		case "===":
			if right.Utf8Text(r.src) == key {
				left, right = right, left
			}
			if left.Utf8Text(r.src) == key {
				keys := r.keys(right, depth+1)
				return keys, keys != ""
			}
		}
	}
	if cond.Kind() != "function_call_expression" {
		return "", false
	}
	fn := cond.ChildByFieldName("function")
	if fn == nil {
		return "", false
	}
	arg := func(i uint) *tree_sitter.Node { return argumentValue(cond, i, "", r.src) }
	first := arg(0)
	if first == nil {
		return "", false
	}
	switch strings.TrimPrefix(strings.ToLower(fn.Utf8Text(r.src)), "\\") {
	case "isset":
		return "", r.matchesOffset(first, base, key)
	case "array_key_exists", "key_exists":
		return "", first.Utf8Text(r.src) == key && arg(1) != nil && arg(1).Utf8Text(r.src) == base
	case "in_array":
		list, strict := arg(1), arg(2)
		if first.Utf8Text(r.src) != key || list == nil || list.Kind() != "array_creation_expression" || list.NamedChildCount() > 24 || strict == nil || strict.Utf8Text(r.src) != "true" {
			return "", false
		}
		var values []string
		for i := uint(0); i < list.NamedChildCount(); i++ {
			e := list.NamedChild(i)
			if e.Kind() != "array_element_initializer" || e.NamedChildCount() != 1 {
				return "", false
			}
			values = append(values, r.keys(e.NamedChild(0), depth+1))
		}
		keys := index.MergeTypes(values...)
		return keys, keys != ""
	}
	return "", false
}

func (r *typeResolver) matchesOffset(n *tree_sitter.Node, base, key string) bool {
	return n.Kind() == "subscript_expression" && n.NamedChildCount() == 2 && n.NamedChild(0).Utf8Text(r.src) == base && n.NamedChild(1).Utf8Text(r.src) == key
}

func (r *typeResolver) offsetWrite(block, before *tree_sitter.Node, base, key string, depth int) (string, bool) {
	prefix := r.src[block.StartByte():before.StartByte()]
	if !bytes.Contains(prefix, []byte(key)) && !bytes.Contains(prefix, []byte(base)) {
		return "", false
	}
	var last *tree_sitter.Node
	var output *callWrite
	aliases := map[string]bool{}
	changed := false
	reset := func() { last = nil; output = nil; clear(aliases); changed = true }
	for i := uint(0); i < block.NamedChildCount(); i++ {
		stmt := block.NamedChild(i)
		if stmt.StartByte() >= before.StartByte() {
			break
		}
		if i >= 192 || r.remaining <= 0 {
			return "", true
		}
		text := r.src[stmt.StartByte():stmt.EndByte()]
		if len(aliases) == 0 && !bytes.Contains(text, []byte(key)) && !bytes.Contains(text, []byte(base)) {
			continue
		}
		if stmt.Kind() == "unset_statement" {
			for j := uint(0); j < stmt.NamedChildCount(); j++ {
				n := stmt.NamedChild(j)
				name := n.Utf8Text(r.src)
				if name == base || name == key || r.matchesOffset(n, base, key) {
					reset()
				}
				delete(aliases, name)
			}
			continue
		}
		if stmt.Kind() != "expression_statement" {
			if bytes.ContainsAny(text, "=&") && stmt.Kind() != "comment" {
				reset()
			}
			continue
		}
		a := stmt.NamedChild(0)
		if a == nil {
			continue
		}
		for _, w := range r.callWrites(a, "$", depth+1) {
			name := w.arg.Utf8Text(r.src)
			if name == base || name == key {
				reset()
			} else if r.matchesOffset(w.arg, base, key) || aliases[name] {
				last = nil
				output = &w
			}
		}
		left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if left == nil || right == nil {
			if a.Kind() == "update_expression" && bytes.Contains(text, []byte(key)) {
				reset()
			}
			continue
		}
		name := left.Utf8Text(r.src)
		switch a.Kind() {
		case "reference_assignment_expression":
			if name == key || name == base || r.matchesOffset(left, base, key) {
				reset()
				continue
			}
			aliases[name] = r.matchesOffset(right, base, key) || aliases[right.Utf8Text(r.src)]
		case "assignment_expression", "augmented_assignment_expression":
			if name == key || name == base {
				reset()
				continue
			}
			if aliases[name] || r.matchesOffset(left, base, key) {
				if a.Kind() == "assignment_expression" {
					last = a
					output = nil
				} else {
					reset()
				}
			} else if left.Kind() == "subscript_expression" && left.NamedChildCount() > 0 && left.NamedChild(0).Utf8Text(r.src) == base {
				reset()
			}
		}
	}
	if output != nil {
		return r.outputType(*output, depth+1), true
	}
	if last != nil {
		return r.assignmentType(last, "", depth+1), true
	}
	return "", changed
}
