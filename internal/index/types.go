package index

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Only record direct assignments in the method body. In particular, writing
// $this->ctx->package->items does not establish a write to ctx->package.
func (ts *TypeSymbol) collectContextWrites(body *tree_sitter.Node, src []byte) {
	if body == nil || !bytes.Contains(src[body.StartByte():body.EndByte()], []byte("$this->")) {
		return
	}
	for i := uint(0); i < body.NamedChildCount(); i++ {
		stmt := body.NamedChild(i)
		if stmt.Kind() != "expression_statement" {
			continue
		}
		a := stmt.NamedChild(0)
		if a == nil || a.Kind() != "assignment_expression" || a.HasError() {
			continue
		}
		left := a.ChildByFieldName("left")
		if left == nil || left.Kind() != "member_access_expression" {
			continue
		}
		obj, name := left.ChildByFieldName("object"), left.ChildByFieldName("name")
		if obj == nil || obj.Kind() != "member_access_expression" || name == nil || name.Kind() != "name" {
			continue
		}
		base, field := obj.ChildByFieldName("object"), obj.ChildByFieldName("name")
		if base == nil || base.Utf8Text(src) != "$this" || field == nil || field.Kind() != "name" {
			continue
		}
		if ts.ContextWrites == nil {
			ts.ContextWrites = make(map[string][]string)
		}
		key := name.Utf8Text(src)
		ts.ContextWrites[key] = append(ts.ContextWrites[key], field.Utf8Text(src))
	}
}

// ObjectType resolves names where they were declared, not in the caller's file.
// Keep late-bound static until the receiver is known. Unknown or ambiguous
// types must not supply the members of an arbitrary class.
func (sc *FileScope) ObjectType(raw string) string {
	if strings.ContainsAny(raw, "|&") {
		// Keep an object-only disjunctive normal form. A scalar alternative
		// cannot safely contribute members. Nullable access is handled separately.
		if len(raw) > 2048 || strings.Count(raw, "|")+strings.Count(raw, "&") >= 24 {
			return ""
		}
		var alternatives []string
		for _, part := range strings.Split(raw, "|") {
			part = strings.TrimSpace(part)
			if strings.EqualFold(part, "null") {
				continue
			}
			if strings.HasPrefix(part, "(") && strings.HasSuffix(part, ")") {
				part = part[1 : len(part)-1]
			}
			var group []string
			for _, atom := range strings.Split(part, "&") {
				name := sc.ObjectType(strings.TrimSpace(atom))
				if !className.MatchString(name) {
					return ""
				}
				group = append(group, name)
			}
			alternatives = append(alternatives, strings.Join(group, "&"))
		}
		return MergeTypes(alternatives...)
	}
	name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "?"))
	if strings.ContainsAny(name, "[]<>&(){}:,- ") {
		return ""
	}
	switch strings.ToLower(name) {
	case "", "null", "bool", "boolean", "true", "false", "int", "integer", "float", "double", "string", "array", "object", "mixed", "callable", "iterable", "resource", "void", "never", "scalar":
		return ""
	case "self", "static", "parent":
		return strings.ToLower(name)
	case "$this":
		return "static"
	}
	return sc.ResolveClass(name)
}

// DocType extracts a named @param / @var, or an unqualified @return / @var.
func DocType(doc, tag, variable string) string {
	lines := strings.Split(doc, "\n")
	for i, line := range lines {
		fields := strings.Fields(strings.TrimLeft(line, " \t/*"))
		if len(fields) < 2 || fields[0] != tag {
			continue
		}
		// Continue a balanced generic or array shape across PHPDoc lines.
		next, balance := 1, 0
		for next < len(fields) && next <= 512 {
			word := fields[next]
			balance += strings.Count(word, "{") + strings.Count(word, "<") - strings.Count(word, "}") - strings.Count(word, ">")
			next++
			if balance <= 0 {
				if next < len(fields) && (strings.HasSuffix(word, "|") || strings.HasSuffix(word, "&") || strings.HasPrefix(fields[next], "|") || strings.HasPrefix(fields[next], "&")) {
					continue
				}
				break
			}
			if next == len(fields) && i+1 < len(lines) {
				i++
				line := strings.TrimLeft(lines[i], " \t/*")
				if strings.HasPrefix(line, "@") {
					break
				}
				fields = append(fields, strings.Fields(line)...)
			}
		}
		if balance != 0 {
			continue
		}
		typ := strings.Join(fields[1:next], "")
		if variable == "" || (next < len(fields) && fields[next] == variable) {
			return typ
		}
		if tag == "@var" && len(fields) >= 3 && fields[1] == variable {
			return fields[2]
		}
	}
	return ""
}

func (sc *FileScope) DeclaredType(node *tree_sitter.Node, src []byte, doc, tag, variable string) string {
	field := "type"
	if tag == "@return" {
		field = "return_type"
	}
	constraint := DocType(doc, tag, variable)
	if tag == "@param" && strings.Contains(doc, "@template") {
		for _, t := range sc.templates(doc) {
			if strings.TrimSuffix(strings.TrimPrefix(constraint, "?"), "|null") == t.Name {
				constraint = ""
				if t.Bound != "" {
					constraint = "\\" + t.Bound
				}
				break
			}
		}
	}
	if typ := node.ChildByFieldName(field); typ != nil {
		raw := typ.Utf8Text(src)
		if !strings.EqualFold(raw, "mixed") && !strings.EqualFold(raw, "object") {
			native := sc.ObjectType(raw)
			if native == "" && strings.Contains(raw, "|") {
				return sc.DocumentedType(raw)
			}
			if strings.ContainsAny(constraint, "<[{") {
				t := sc.DocumentedType(constraint)
				if strings.HasPrefix(t, "array{") && strings.EqualFold(strings.TrimPrefix(raw, "?"), "array") {
					return t
				}
				if base, _, ok := strings.Cut(t, "<"); ok && (strings.EqualFold(base, native) || (base == "array" || base == "iterable") && strings.EqualFold(strings.TrimPrefix(raw, "?"), base)) {
					return t
				}
			}
			return native
		}
	}
	return sc.DocumentedType(constraint)
}

// PropertyGetter records a constructor dependency resolved after indexing.
type PropertyGetter struct{ Property, Method string }

// Infer untyped properties assigned a concrete object in the constructor.
// Conflicting or unknown writes cancel the inference.
func (ts *TypeSymbol) inferConstructorProperties(body *tree_sitter.Node, src []byte, sc *FileScope) {
	type assignment struct {
		typ    string
		getter PropertyGetter
	}
	assigned := map[string]assignment{}
	var visit func(*tree_sitter.Node)
	visit = func(n *tree_sitter.Node) {
		switch n.Kind() {
		case "anonymous_function", "anonymous_function_creation_expression", "arrow_function", "function_definition", "anonymous_class", "class_declaration":
			return
		case "assignment_expression":
			left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if left == nil || left.Kind() != "member_access_expression" {
				return
			}
			obj, name := left.ChildByFieldName("object"), left.ChildByFieldName("name")
			if obj == nil || obj.Utf8Text(src) != "$this" || name == nil {
				return
			}
			key := name.Utf8Text(src)
			p := ts.Properties[key]
			if p == nil && name.Kind() == "name" {
				if ts.DynamicProperties == nil {
					ts.DynamicProperties = map[string]bool{}
				}
				ts.DynamicProperties[key] = true
				return
			}
			if p == nil || p.IsStatic || p.IsPromoted || p.ObjectType != "" || p.Detail != p.Name || DocType(p.Doc, "@var", "") != "" {
				return
			}
			var value assignment
			if right != nil {
				switch right.Kind() {
				case "object_creation_expression":
					value.typ = factoryType(right, src, sc)
				case "member_call_expression":
					obj, method := right.ChildByFieldName("object"), right.ChildByFieldName("name")
					if obj != nil && obj.Kind() == "member_access_expression" && method != nil && method.Kind() == "name" {
						source, field := obj.ChildByFieldName("object"), obj.ChildByFieldName("name")
						if source != nil && source.Utf8Text(src) == "$this" && field != nil && field.Kind() == "name" {
							value.getter = PropertyGetter{field.Utf8Text(src), method.Utf8Text(src)}
						}
					}
				}
			}
			if prev, ok := assigned[key]; ok && prev != value {
				value = assignment{}
			}
			assigned[key] = value
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			visit(n.NamedChild(i))
		}
	}
	visit(body)
	for key, value := range assigned {
		ts.Properties[key].ObjectType = value.typ
		if value.getter.Method != "" {
			ts.Properties[key].Getter = &value.getter
		}
	}
}

// A static factory can be declared in another file. Resolve its return type
// at request time, after all possible receivers have been indexed.
type FactoryCall struct {
	Classes, Method string
	Forwards        bool
}

func (sc *FileScope) methodBodyType(body *tree_sitter.Node, src []byte) (string, *FactoryCall) {
	if body == nil || body.NamedChildCount() == 0 {
		return "", nil
	}
	last := body.NamedChild(body.NamedChildCount() - 1)
	if last.Kind() != "return_statement" && last.Kind() != "switch_statement" {
		return "", nil
	}
	var results, classes []string
	var method string
	var add func(*tree_sitter.Node) bool
	add = func(value *tree_sitter.Node) bool {
		if value == nil {
			return false
		}
		switch value.Kind() {
		case "null", "throw_expression":
			return true
		case "match_expression":
			arms := value.ChildByFieldName("body")
			if arms == nil {
				return false
			}
			for i := uint(0); i < arms.NamedChildCount(); i++ {
				arm := arms.NamedChild(i)
				if arm.Kind() != "comment" && !add(arm.ChildByFieldName("return_expression")) {
					return false
				}
			}
		case "object_creation_expression":
			class := value.NamedChild(0)
			if class == nil || class.Kind() != "name" && class.Kind() != "qualified_name" && class.Kind() != "relative_scope" {
				return false
			}
			results = append(results, sc.ObjectType(class.Utf8Text(src)))
		case "class_constant_access_expression":
			class := ClassLiteral(value, src, sc)
			if class == "" {
				return false
			}
			results = append(results, class+"::class")
		case "scoped_call_expression":
			scope, n := value.ChildByFieldName("scope"), value.ChildByFieldName("name")
			if scope == nil || scope.Kind() != "name" && scope.Kind() != "qualified_name" || n == nil || n.Kind() != "name" {
				return false
			}
			if method != "" && method != n.Utf8Text(src) {
				return false
			}
			method = n.Utf8Text(src)
			classes = append(classes, sc.ObjectType(scope.Utf8Text(src)))
		case "variable_name":
			if value.Utf8Text(src) != "$this" {
				return false
			}
			results = append(results, "static")
		default:
			return false
		}
		return true
	}
	var visit func(*tree_sitter.Node) bool
	visit = func(n *tree_sitter.Node) bool {
		switch n.Kind() {
		case "anonymous_function", "anonymous_function_creation_expression", "arrow_function", "function_definition", "anonymous_class", "class_declaration":
			return true
		case "break_statement":
			prev := n.PrevNamedSibling()
			return prev != nil && prev.Kind() == "return_statement"
		case "yield_expression", "continue_statement":
			return false
		case "return_statement":
			return add(n.NamedChild(0))
		case "switch_statement":
			block := n.ChildByFieldName("body")
			if block == nil || !hasChildKind(block, "default_statement") {
				return false
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if !visit(n.NamedChild(i)) {
				return false
			}
		}
		return true
	}
	if !visit(body) {
		return "", nil
	}
	if method != "" {
		receivers := MergeTypes(classes...)
		if len(results) != 0 || receivers == "" {
			return "", nil
		}
		return "", &FactoryCall{Classes: receivers, Method: method}
	}
	return MergeTypes(results...), nil
}

// A helper such as applyFilters(Builder $q): Builder may keep the model
// argument when every return is $q and $q is not reassigned.
func (sc *FileScope) returnsQuery(m *tree_sitter.Node, src []byte) bool {
	params, body := m.ChildByFieldName("parameters"), m.ChildByFieldName("body")
	if params == nil || params.NamedChildCount() == 0 || body == nil {
		return false
	}
	first := params.NamedChild(0)
	name := first.ChildByFieldName("name")
	if name == nil || sc.DeclaredType(first, src, "", "@param", "") != builder {
		return false
	}
	key := name.Utf8Text(src)
	found := false
	var walk func(*tree_sitter.Node) bool
	walk = func(n *tree_sitter.Node) bool {
		switch n.Kind() {
		case "return_statement":
			found = true
			v := n.NamedChild(0)
			return v != nil && v.Utf8Text(src) == key
		case "assignment_expression", "augmented_assignment_expression", "reference_assignment_expression":
			if left := n.ChildByFieldName("left"); left != nil && left.Utf8Text(src) == key {
				return false
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if !walk(n.NamedChild(i)) {
				return false
			}
		}
		return true
	}
	return walk(body) && found
}

// NativeType preserves scalar, nullable and composite types for diagnostics.
// Prefix class names with "\" to distinguish them from scalar names and
// resolve imports at the declaration, even when the caller is in another file.
func (sc *FileScope) NativeType(n *tree_sitter.Node, src []byte) string {
	if n == nil || n.HasError() {
		return ""
	}
	switch n.Kind() {
	case "optional_type", "union_type", "intersection_type", "disjunctive_normal_form_type":
		var parts []string
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.Kind() == "comment" {
				continue
			}
			part := sc.NativeType(c, src)
			if part == "" {
				return ""
			}
			parts = append(parts, part)
		}
		if n.Kind() == "optional_type" {
			parts = append(parts, "null")
		}
		if n.Kind() == "intersection_type" {
			return strings.Join(parts, "&")
		}
		return strings.Join(parts, "|")
	}
	raw := n.Utf8Text(src)
	switch lower := strings.ToLower(raw); lower {
	case "int", "float", "string", "bool", "true", "false", "array", "iterable", "callable", "object", "null", "mixed", "never", "void", "self", "static", "parent":
		return lower
	}
	return "\\" + sc.ResolveClass(raw)
}

func (sc *FileScope) ParameterType(p *tree_sitter.Node, src []byte) string {
	typ := sc.NativeType(p.ChildByFieldName("type"), src)
	if d := p.ChildByFieldName("default_value"); typ != "" && d != nil && d.Kind() == "null" && !strings.Contains(typ, "null") {
		typ += "|null"
	}
	return typ
}

// A class-keyed singleton may expose the base return type while constructing
// the called subclass. Require the guard, assignment and return to refer to
// exactly the same slot. A plain factory returning self is not late-bound.
func lateStaticSingleton(body *tree_sitter.Node, src []byte) bool {
	if body == nil || body.NamedChildCount() != 3 || body.HasError() {
		return false
	}
	first, guard, last := body.NamedChild(0), body.NamedChild(1), body.NamedChild(2)
	if first.Kind() != "expression_statement" || guard.Kind() != "if_statement" || last.Kind() != "return_statement" || last.NamedChildCount() != 1 {
		return false
	}
	ret := last.NamedChild(0)
	if ret.Kind() != "subscript_expression" || ret.NamedChildCount() != 2 || ret.NamedChild(0).Kind() != "scoped_property_access_expression" || ret.NamedChild(1).Kind() != "variable_name" {
		return false
	}
	name := ret.NamedChild(1).Utf8Text(src)
	compact := func(n *tree_sitter.Node) string { return strings.Join(strings.Fields(n.Utf8Text(src)), "") }
	slot := compact(ret)
	return compact(first) == name+"=get_called_class();" && (strings.HasPrefix(slot, "self::$") || strings.HasPrefix(slot, "static::$")) && compact(guard) == "if(!isset("+slot+")){"+slot+"=new"+name+"();}"
}

// Infer an untyped factory only when it guards, writes and returns the same slot.
func cachedSelf(body *tree_sitter.Node, src []byte) bool {
	if body == nil || body.NamedChildCount() != 2 || body.HasError() {
		return false
	}
	guard, ret := body.NamedChild(0), body.NamedChild(1)
	if guard.Kind() != "if_statement" || ret.Kind() != "return_statement" || ret.NamedChildCount() != 1 || ret.NamedChild(0).Kind() != "scoped_property_access_expression" {
		return false
	}
	slot := ret.NamedChild(0).Utf8Text(src)
	if !strings.HasPrefix(slot, "self::$") {
		return false
	}
	block := guard.ChildByFieldName("body")
	if block == nil || block.NamedChildCount() != 1 || guard.ChildByFieldName("alternative") != nil {
		return false
	}
	stmt := block.NamedChild(0)
	if stmt.Kind() != "expression_statement" || stmt.NamedChildCount() != 1 {
		return false
	}
	assign := stmt.NamedChild(0)
	if assign.Kind() != "assignment_expression" || assign.ChildByFieldName("left").Utf8Text(src) != slot {
		return false
	}
	rhs := assign.ChildByFieldName("right")
	cond := guard.ChildByFieldName("condition")
	return rhs.Kind() == "object_creation_expression" && rhs.NamedChildCount() > 0 && rhs.NamedChild(0).Utf8Text(src) == "self" && strings.Join(strings.Fields(cond.Utf8Text(src)), "") == "(is_null("+slot+"))"
}
