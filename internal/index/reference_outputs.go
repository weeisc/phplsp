package index

import (
	"bytes"
	"maps"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// ReferenceOutput survives cache reloads without retaining a syntax tree.
// A $parameter (optionally with a literal offset) is bound at the call site.
type ReferenceOutput struct {
	Type   string
	Prior  bool
	Fields []ShapeField
	Append string
}

func constantKey(n *tree_sitter.Node, src []byte) string {
	if n != nil && n.Kind() == "integer" {
		return ShapeKey(n.Utf8Text(src))
	}
	return ShapeKey(literal(n, src))
}

type outputFlow struct {
	scope   *FileScope
	src     []byte
	name    string
	budget  int
	returns map[string]string
}

// Missing entries mean unchanged on this path. An empty value is an unknown
// write. Keep the distinction when merging both normal and early returns.
func joinOutputs(a, b map[string]string) map[string]string {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := maps.Clone(a)
	for k, v := range a {
		w, ok := b[k]
		if !ok {
			w = k
		}
		out[k] = MergeTypes(v, w)
	}
	for k, v := range b {
		if _, ok := a[k]; !ok {
			out[k] = MergeTypes(k, v)
		}
	}
	return out
}

func (sc *FileScope) referenceOutput(fn *tree_sitter.Node, src []byte, name string) *ReferenceOutput {
	doc := PrecedingPHPDoc(fn, src)
	for _, tag := range []string{"@param-out", "@phpstan-param-out", "@psalm-param-out"} {
		if raw := DocType(doc, tag, name); raw != "" {
			if ValueAtom(raw) {
				return &ReferenceOutput{Type: raw}
			}
			return &ReferenceOutput{Type: sc.DocumentedType(raw)}
		}
	}
	body := fn.ChildByFieldName("body")
	if body == nil || !bytes.Contains(src[body.StartByte():body.EndByte()], []byte(name)) {
		return nil
	}
	f := outputFlow{scope: sc, src: src, name: name, budget: 384}
	vars := map[string]string{}
	params := fn.ChildByFieldName("parameters")
	for i := uint(0); i < params.NamedChildCount(); i++ {
		if p := params.NamedChild(i).ChildByFieldName("name"); p != nil && p.Utf8Text(src) != name {
			key := p.Utf8Text(src)
			vars[key] = key
		}
	}
	end := f.walk(body, vars, 0)
	if f.budget <= 0 {
		return nil
	}
	state := joinOutputs(f.returns, end)
	var out ReferenceOutput
	var keys []string
	for k := range state {
		if k == name || strings.HasPrefix(k, name+"[") {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 || len(keys) > 32 {
		return nil
	}
	slices.Sort(keys)
	for _, k := range keys {
		parts := SplitType(state[k], '|')
		prior := slices.Contains(parts, k)
		parts = slices.DeleteFunc(parts, func(s string) bool { return s == k })
		typ := strings.Join(parts, "|")
		switch k {
		case name:
			out.Type = typ
			out.Prior = prior
		case name + "[]":
			out.Append = typ
		default:
			out.Fields = append(out.Fields, ShapeField{Key: k[len(name)+1 : len(k)-1], Type: typ, Optional: prior})
		}
	}
	return &out
}

func (f *outputFlow) walk(n *tree_sitter.Node, vars map[string]string, depth int) map[string]string {
	if n == nil || vars == nil {
		return vars
	}
	f.budget--
	if f.budget <= 0 || depth > 24 {
		f.budget = 0
		return nil
	}
	switch n.Kind() {
	case "compound_statement":
		for i := uint(0); i < n.NamedChildCount() && vars != nil; i++ {
			vars = f.walk(n.NamedChild(i), vars, depth+1)
		}
	case "return_statement":
		f.returns = joinOutputs(f.returns, vars)
		return nil
	case "if_statement":
		combined := f.walk(n.ChildByFieldName("body"), maps.Clone(vars), depth+1)
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.Kind() == "else_if_clause" || c.Kind() == "else_clause" {
				combined = joinOutputs(combined, f.walk(c.ChildByFieldName("body"), maps.Clone(vars), depth+1))
				if c.Kind() == "else_clause" {
					return combined
				}
			}
		}
		return joinOutputs(combined, vars)
	case "foreach_statement", "for_statement", "while_statement", "do_statement":
		return joinOutputs(vars, f.walk(n.ChildByFieldName("body"), maps.Clone(vars), depth+1))
	case "unset_statement", "switch_statement", "try_statement":
		if bytes.Contains(f.src[n.StartByte():n.EndByte()], []byte(f.name)) {
			f.budget = 0
			return nil
		}
	case "expression_statement":
		a := n.NamedChild(0)
		if a == nil {
			return vars
		}
		if a.Kind() == "throw_expression" {
			return nil
		}
		if a.Kind() != "assignment_expression" && a.Kind() != "reference_assignment_expression" && a.Kind() != "augmented_assignment_expression" {
			return vars
		}
		left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if left == nil || right == nil {
			return vars
		}
		key := left.Utf8Text(f.src)
		if left.Kind() == "subscript_expression" && left.NamedChildCount() > 0 && left.NamedChild(0).Utf8Text(f.src) == f.name {
			offset := constantKey(left.NamedChild(1), f.src)
			if left.NamedChildCount() > 1 && offset == "" {
				return vars
			}
			key = f.name + "[" + offset + "]"
		} else if left.Kind() != "variable_name" {
			return vars
		}
		if key == f.name {
			if a.Kind() == "reference_assignment_expression" {
				f.budget = 0
				return nil
			}
			for k := range vars {
				if strings.HasPrefix(k, f.name+"[") {
					delete(vars, k)
				}
			}
		}
		typ := ""
		if a.Kind() == "assignment_expression" {
			typ = f.value(right, vars, 0)
		}
		if key == f.name+"[]" {
			if old, ok := vars[key]; ok {
				typ = MergeTypes(old, typ)
			}
		}
		vars[key] = typ
	}
	return vars
}

func (f *outputFlow) value(n *tree_sitter.Node, vars map[string]string, depth int) string {
	if n == nil || depth > 8 {
		return ""
	}
	switch n.Kind() {
	case "string", "encapsed_string", "heredoc", "nowdoc":
		return "string"
	case "integer":
		return "int"
	case "boolean":
		return "bool"
	case "float", "null":
		return n.Kind()
	case "cast_expression":
		if t := n.ChildByFieldName("type"); t != nil && ValueAtom(t.Utf8Text(f.src)) {
			return t.Utf8Text(f.src)
		}
	case "variable_name":
		return vars[n.Utf8Text(f.src)]
	case "subscript_expression":
		if n.NamedChildCount() == 2 {
			base := vars[n.NamedChild(0).Utf8Text(f.src)]
			if k := constantKey(n.NamedChild(1), f.src); k != "" && strings.HasPrefix(base, "$") && !strings.ContainsAny(base, "[|") {
				return base + "[" + k + "]"
			}
		}
	case "object_creation_expression":
		if c := n.NamedChild(0); c != nil && (c.Kind() == "name" || c.Kind() == "qualified_name" || c.Kind() == "relative_scope") {
			return f.scope.ObjectType(c.Utf8Text(f.src))
		}
	case "conditional_expression":
		return MergeTypes(f.value(n.ChildByFieldName("body"), vars, depth+1), f.value(n.ChildByFieldName("alternative"), vars, depth+1))
	case "array_creation_expression":
		if n.NamedChildCount() == 0 || n.NamedChildCount() > 16 {
			return "array"
		}
		var fields []ShapeField
		for i := uint(0); i < n.NamedChildCount(); i++ {
			e := n.NamedChild(i)
			if e.NamedChildCount() != 2 {
				return "array"
			}
			key := constantKey(e.NamedChild(0), f.src)
			if key == "" {
				return "array"
			}
			typ := f.value(e.NamedChild(1), vars, depth+1)
			if typ == "" || strings.Contains(typ, "$") {
				typ = "mixed"
			}
			fields = append(fields, ShapeField{Key: key, Type: typ})
		}
		return ShapeType(fields)
	}
	return ""
}

// Avoid resolving every method receiver in a large block when only a few
// methods in the workspace write through a reference.
func (idx *Index) trackOutputs(ts *TypeSymbol, delta int) {
	for _, m := range ts.Methods {
		for _, p := range m.Params {
			if p.Output != nil {
				key := strings.ToLower(m.Name)
				idx.outputMethods[key] += delta
				if idx.outputMethods[key] == 0 {
					delete(idx.outputMethods, key)
				}
				break
			}
		}
	}
}

// MayWriteOutput checks whether any indexed method of this name writes a reference.
func (idx *Index) MayWriteOutput(method string) bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.outputMethods[strings.ToLower(method)] > 0
}
