package analysis

import (
	"bytes"
	"fmt"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// A failed lookup alone is insufficient evidence: framework receivers may
// forward the call at runtime, or part of the declaration may be unavailable.
func (f *flowCheck) member(n *tree_sitter.Node, s *locals) {
	src := f.v.Src
	name := n.ChildByFieldName("name")
	if name == nil || n.HasError() {
		return
	}
	method := n.ChildByFieldName("arguments") != nil
	scope := n.ChildByFieldName("scope")
	static := scope != nil
	if static && !method {
		if name.Kind() != "variable_name" {
			return
		}
	} else if name.Kind() != "name" {
		return
	}
	obj := n.ChildByFieldName("object")
	var class string
	if static {
		if scope.Kind() != "relative_scope" && scope.Kind() != "name" && scope.Kind() != "qualified_name" {
			return
		}
		class = resolveScopeClass(scope, src, f.scope, f.class, f.idx)
	} else {
		if obj == nil {
			return
		}
		if !method && obj.Kind() != "variable_name" && propertyWrite(n) {
			return
		}
		if !method && obj.Kind() == "variable_name" {
			property := obj.Utf8Text(src) + "->" + name.Utf8Text(src)
			// A write can introduce a dynamic instance property.
			if propertyWrite(n) {
				if s.properties == nil {
					s.properties = map[string]bool{}
				}
				if !s.properties[property] && !f.targetVersion.LessThan(config.PHP82) {
					f.dynamicWrite(obj, name, s)
				}
				s.properties[property] = true
				return
			}
			if s.properties[property] {
				return
			}
		}
		r := typeResolver{src: src, scope: f.scope, class: f.class, idx: f.idx, remaining: 256, locals: s}
		class = r.expression(obj, 0)
	}
	if class == "" || strings.ContainsAny(class, "|&<:") {
		return
	}
	key := name.Utf8Text(src)
	if static && !f.targetVersion.LessThan(config.PHP81) {
		if t := f.idx.FindType(class); t != nil && t.IsTrait {
			f.deprecated(name, "Direct static access on a trait is deprecated since PHP 8.1. Use the class that imports it.")
		}
	}
	if method {
		if sym := f.idx.FindMethod(class, key); sym != nil {
			f.deprecatedSymbol(name, sym)
			f.checkArguments(n, sym, s)
			return
		}
		if static && scope.Utf8Text(src) == "static" && f.idx.HasChildMethod(class, key) {
			return
		}
	} else if p := f.idx.FindProperty(class, key); p != nil {
		f.deprecatedSymbol(name, p)
		return
	} else if optionalRead(n, src) {
		return
	}
	if !f.closedType(class, key, method, static, map[string]bool{}) {
		return
	}
	if !static && f.guarded(n, obj.Utf8Text(src), key, method) {
		return
	}
	if !static && !method {
		if obj.Utf8Text(src) == "$this" && f.siblingProperty(n, key) {
			return
		}
		if f.idx.HasContextWrite(class, key) {
			return
		}
	}
	if !static && f.anonymousMember(class, key) {
		return
	}
	if method && strings.EqualFold(f.scope.ClassImports["mockery"], "Mockery") {
		switch strings.ToLower(key) {
		case "shouldreceive", "shouldnotreceive", "allows", "expects", "makepartial", "shouldhavereceived", "shouldnothavereceived":
			return
		}
	}

	if method {
		f.report(name, "undefined-method", fmt.Sprintf("Undefined method %s::%s()", class, key), lsp.SeverityWarning)
	} else {
		f.report(name, "undefined-property", fmt.Sprintf("Undefined property %s::$%s", class, strings.TrimPrefix(key, "$")), lsp.SeverityWarning)
	}
}

func (f *flowCheck) closedType(class, member string, method, static bool, seen map[string]bool) bool {
	key := strings.ToLower(class)
	if seen[key] {
		return true
	}
	switch key {
	case "stdclass", "illuminate\\database\\eloquent\\model", "illuminate\\database\\eloquent\\builder", "illuminate\\database\\query\\builder", "illuminate\\support\\facades\\facade", "illuminate\\support\\traits\\macroable":
		return false
	}
	ts := f.idx.FindType(class)
	if ts == nil || ts.IsBuiltin || len(seen) == 0 && (ts.IsTrait || ts.IsAbstract) || strings.Contains(ts.Doc, "@mixin") {
		return false
	}
	seen[key] = true
	if method {
		if _, ok := ts.TraitAliases[strings.ToLower(member)]; ok {
			return false
		}
		if static && ts.Methods["__callstatic"] != nil || !static && ts.Methods["__call"] != nil {
			return false
		}
	} else if !static && (member == "" && (ts.AllowsDynamic || ts.IsReadonly || ts.Incomplete) || ts.DynamicProperties[member] || ts.Methods["__get"] != nil || ts.Methods["__set"] != nil || ts.IsEnum) {
		return false
	}
	for _, base := range bases(ts) {
		if !f.closedType(base, member, method, static, seen) {
			return false
		}
	}
	return true
}

func propertyWrite(n *tree_sitter.Node) bool {
	for p := n.Parent(); p != nil; p = n.Parent() {
		if p.Kind() == "assignment_expression" {
			return fieldEqual(p, "left", n)
		}
		if p.Kind() != "subscript_expression" || p.NamedChild(0).Id() != n.Id() {
			return false
		}
		n = p
	}
	return false
}

// By-reference parameters may initialize a previously undefined argument.
func (f *flowCheck) outputParameter(v *tree_sitter.Node) bool {
	arg := v.Parent()
	if arg == nil || arg.Kind() != "argument" || f.idx == nil {
		return false
	}
	args := arg.Parent()
	if args == nil || args.Parent() == nil {
		return false
	}
	call := args.Parent()
	src := f.v.Src
	var sym *index.Symbol
	switch call.Kind() {
	case "function_call_expression":
		if name := call.ChildByFieldName("function"); name != nil {
			sym = f.idx.FindFunction(f.scope.ResolveFunctionCandidates(name.Utf8Text(src)))
		}
	case "scoped_call_expression", "member_call_expression", "nullsafe_member_call_expression":
		var class string
		if scope := call.ChildByFieldName("scope"); scope != nil {
			class = resolveScopeClass(scope, src, f.scope, f.class, f.idx)
		} else {
			class = inferExprClass(call.ChildByFieldName("object"), src, f.scope, f.class, f.idx)
		}
		if name := call.ChildByFieldName("name"); class != "" && name != nil {
			if strings.EqualFold(class, "Mockery") && name.Utf8Text(src) == "capture" && args.NamedChildCount() == 1 {
				return true
			}
			sym = f.idx.FindMethod(class, name.Utf8Text(src))
		}
	}
	if sym != nil {
		for i, p := range sym.Params {
			if p.ByReference {
				if value := argumentValue(call, uint(i), "$"+p.Name, src); value != nil && value.Id() == v.Id() {
					return true
				}
			}
		}
	}
	return false
}

// An anonymous subclass may add members absent from a factory's declared
// return type. Collect only explicit declarations for that base in this file.
func (f *flowCheck) anonymousMember(class, key string) bool {
	if f.anonymous == nil {
		f.anonymous = map[string]bool{}
		src := f.v.Src
		if bytes.Contains(src, []byte("new class")) {
			var visit func(*tree_sitter.Node)
			visit = func(n *tree_sitter.Node) {
				if n.Kind() == "anonymous_class" {
					base, body := findFirstNamedChild(n, "base_clause"), n.ChildByFieldName("body")
					if base == nil || base.NamedChildCount() == 0 || body == nil {
						return
					}
					sc := index.ParseFileScope(f.v.Root, src, n.StartByte())
					owner := sc.ResolveClass(base.NamedChild(0).Utf8Text(src))
					for i := uint(0); i < body.NamedChildCount(); i++ {
						m := body.NamedChild(i)
						if m.Kind() == "method_declaration" {
							if name := m.ChildByFieldName("name"); name != nil {
								f.anonymous[owner+"::"+name.Utf8Text(src)] = true
							}
						}
						if m.Kind() == "property_declaration" {
							for j := uint(0); j < m.NamedChildCount(); j++ {
								if name := m.NamedChild(j).ChildByFieldName("name"); name != nil {
									f.anonymous[owner+"::"+strings.TrimPrefix(name.Utf8Text(src), "$")] = true
								}
							}
						}
					}
					return
				}
				for i := uint(0); i < n.NamedChildCount(); i++ {
					visit(n.NamedChild(i))
				}
			}
			visit(f.v.Root)
		}
	}
	return f.anonymous[class+"::"+key]
}

// Helpers and callbacks may run after another method initialized the object.
// For public entry points require a direct call to the writer in __construct.
// The write itself still receives a PHP 8.2 dynamic property diagnostic.
func (f *flowCheck) siblingProperty(n *tree_sitter.Node, key string) bool {
	fn := findEnclosingCallable(n)
	callback := false
	for fn != nil && (fn.Kind() == "anonymous_function" || fn.Kind() == "arrow_function") {
		callback = true
		fn = findEnclosingCallable(fn.Parent())
	}
	if fn == nil || fn.Kind() != "method_declaration" || fn.ChildByFieldName("name") == nil {
		return false
	}
	method := f.idx.FindMethod(f.class, fn.ChildByFieldName("name").Utf8Text(f.v.Src))
	if method == nil || strings.EqualFold(method.Name, "__construct") {
		return false
	}
	members := fn.Parent()
	for i := uint(0); i < members.NamedChildCount(); i++ {
		m := members.NamedChild(i)
		if m.Id() == fn.Id() || m.Kind() != "method_declaration" || m.ChildByFieldName("name") == nil {
			continue
		}
		body := m.ChildByFieldName("body")
		if body == nil || !bytes.Contains(f.v.Src[body.StartByte():body.EndByte()], []byte(key)) {
			continue
		}
		for j := uint(0); j < body.NamedChildCount(); j++ {
			stmt := body.NamedChild(j)
			if stmt.Kind() != "expression_statement" {
				continue
			}
			a := expressionChild(stmt)
			if a == nil || a.Kind() != "assignment_expression" {
				continue
			}
			if left := a.ChildByFieldName("left"); left != nil && left.Kind() == "member_access_expression" && left.Utf8Text(f.v.Src) == "$this->"+key {
				if callback || method.Visibility == "private" || constructorCalls(members, m.ChildByFieldName("name").Utf8Text(f.v.Src), f.v.Src) {
					return true
				}
			}
		}
	}
	return false
}

func constructorCalls(members *tree_sitter.Node, method string, src []byte) bool {
	for i := uint(0); i < members.NamedChildCount(); i++ {
		m := members.NamedChild(i)
		name, body := m.ChildByFieldName("name"), m.ChildByFieldName("body")
		if m.Kind() != "method_declaration" || name == nil || body == nil || !strings.EqualFold(name.Utf8Text(src), "__construct") {
			continue
		}
		for j := uint(0); j < body.NamedChildCount(); j++ {
			stmt := body.NamedChild(j)
			if stmt.Kind() != "expression_statement" {
				continue
			}
			call := expressionChild(stmt)
			if call == nil || call.Kind() != "member_call_expression" {
				continue
			}
			obj, key := call.ChildByFieldName("object"), call.ChildByFieldName("name")
			if obj != nil && obj.Utf8Text(src) == "$this" && key != nil && key.Kind() == "name" && strings.EqualFold(key.Utf8Text(src), method) {
				return true
			}
		}
	}
	return false
}
