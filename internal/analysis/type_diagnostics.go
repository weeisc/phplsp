package analysis

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func expressionChild(n *tree_sitter.Node) *tree_sitter.Node {
	for i := n.NamedChildCount(); i > 0; i-- {
		if c := n.NamedChild(i - 1); c.Kind() != "comment" {
			return c
		}
	}
	return nil
}

// A generator's return expression supplies Generator::getReturn(), not the
// value returned by the function call. Nested generators have their own scope.
func isGenerator(body *tree_sitter.Node, src []byte) bool {
	if !bytes.Contains(bytes.ToLower(src[body.StartByte():body.EndByte()]), []byte("yield")) {
		return false
	}
	var visit func(*tree_sitter.Node) bool
	visit = func(n *tree_sitter.Node) bool {
		if isCallable(n) {
			return false
		}
		if n.Kind() == "yield_expression" {
			return true
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if visit(n.NamedChild(i)) {
				return true
			}
		}
		return false
	}
	return visit(body)
}

func (f *flowCheck) bindNative(typ, owner string) string {
	if !strings.Contains(typ, "self") && !strings.Contains(typ, "parent") && !strings.Contains(typ, "static") {
		return typ
	}
	parts := strings.Split(typ, "|")
	for i, p := range parts {
		switch p {
		case "parent", "self", "static":
			if owner == "" || f.idx == nil {
				return ""
			}
			ts := f.idx.FindType(owner)
			if ts == nil || ts.IsTrait {
				return ""
			}
			name := ts.FQN
			if p == "parent" {
				name = ts.Parent
			}
			if name == "" {
				return ""
			}
			parts[i] = "\\" + name
		}
	}
	return strings.Join(parts, "|")
}

func (f *flowCheck) callSymbol(n *tree_sitter.Node) *index.Symbol {
	if n.Kind() == "object_creation_expression" {
		cls := inferExprClass(n, f.v.Src, f.scope, f.class, f.idx)
		if cls == "" {
			return nil
		}
		return f.idx.FindMethod(cls, "__construct")
	}
	if n.Kind() == "function_call_expression" {
		fn := n.ChildByFieldName("function")
		if fn == nil || fn.Kind() != "name" && fn.Kind() != "qualified_name" {
			return nil
		}
	}
	return resolveCallSymbol(n, f.v.Src, f.scope, f.class, f.idx)
}

func (f *flowCheck) checkArguments(n *tree_sitter.Node, sym *index.Symbol, s *locals) {
	if sym == nil || sym.Virtual || len(sym.Definitions) > 0 || len(sym.Params) == 0 || n.HasError() {
		return
	}
	args := n.ChildByFieldName("arguments")
	if args == nil {
		args = findFirstNamedChild(n, "arguments")
	}
	if args == nil {
		return
	}
	slot := 0
	for i := uint(0); i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Kind() != "argument" {
			continue
		}
		value := expressionChild(arg)
		if value == nil || value.Kind() == "variadic_unpacking" {
			return
		}
		pos := slot
		if name := arg.ChildByFieldName("name"); name != nil {
			pos = -1
			for j, p := range sym.Params {
				if p.Name == name.Utf8Text(f.v.Src) || p.Variadic {
					pos = j
					break
				}
			}
			if pos < 0 {
				continue
			}
		} else if pos < len(sym.Params) && !sym.Params[pos].Variadic {
			slot++
		}
		if pos >= len(sym.Params) {
			continue
		}
		p := sym.Params[pos]
		if p.NativeType != "" {
			want := f.bindNative(p.NativeType, sym.Container)
			if sym.IsBuiltin {
				// implode(array $pieces) and implode(string $separator, array $pieces).
				if sym.FQN == "implode" && pos == 0 && slot == 1 && args.NamedChildCount() == 1 {
					want = "array"
				}
				// Older internal functions accept null for scalars in coercive mode.
				if !f.strict && (want == "string" || want == "int" || want == "bool" || want == "float") {
					if value.Kind() == "null" && !f.targetVersion.LessThan(config.PHP81) {
						f.deprecated(value, fmt.Sprintf("Passing null to %s($%s) of type %s is deprecated since PHP 8.1", sym.FQN, p.Name, want))
					}
					want += "|null"
				}
			}
			f.checkValue(s, value, want, "argument", sym.FQN+"($"+p.Name+")", f.strict)
		}
		if p.ByReference && value.Kind() == "variable_name" {
			s.variable(value.Utf8Text(f.v.Src)).typ = ""
		}
	}
}

func (f *flowCheck) checkReturn(s *locals, stmt, value *tree_sitter.Node) {
	if s.result == "" || stmt.HasError() {
		return
	}
	if s.result == "never" || s.result == "void" && value != nil || value == nil && s.result != "void" {
		at := value
		if at == nil {
			at = stmt
		}
		f.report(at, "return-type-mismatch", "Return: expected "+s.result+", invalid return statement", lsp.SeverityWarning)
		return
	}
	if value != nil {
		f.checkValue(s, value, f.bindNative(s.result, f.class), "return", "Return", f.strict)
	}
}

func (f *flowCheck) propertyDefaults(n *tree_sitter.Node, s *locals) {
	typ := f.bindNative(f.scope.NativeType(n.ChildByFieldName("type"), f.v.Src), f.class)
	if typ == "" || n.HasError() {
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		elem := n.NamedChild(i)
		if elem.Kind() == "property_element" {
			name := elem.ChildByFieldName("name")
			if value := elem.ChildByFieldName("default_value"); name != nil && value != nil {
				f.checkValue(s, value, typ, "property", name.Utf8Text(f.v.Src), true)
			}
		}
	}
}

func (f *flowCheck) property(n *tree_sitter.Node) *index.Symbol {
	if f.idx == nil {
		return nil
	}
	name := n.ChildByFieldName("name")
	if name == nil {
		return nil
	}
	var cls string
	if n.Kind() == "scoped_property_access_expression" && name.Kind() == "variable_name" {
		cls = resolveScopeClass(n.ChildByFieldName("scope"), f.v.Src, f.scope, f.class, f.idx)
	} else if name.Kind() == "name" {
		cls = inferExprClass(n.ChildByFieldName("object"), f.v.Src, f.scope, f.class, f.idx)
	}
	if cls == "" || strings.ContainsAny(cls, "|<:") {
		return nil
	}
	p := f.idx.FindProperty(cls, name.Utf8Text(f.v.Src))
	if p == nil || p.Virtual || p.NativeType == "" || p.Visibility != "public" && !strings.EqualFold(p.Container, f.class) {
		return nil
	}
	return p
}

func (f *flowCheck) assignmentTypes(n, left, right *tree_sitter.Node, s *locals) {
	if left == nil || right == nil || left.Kind() != "member_access_expression" && left.Kind() != "scoped_property_access_expression" || n.HasError() {
		return
	}
	if p := f.property(left); p != nil {
		f.checkValue(s, right, f.bindNative(p.NativeType, p.Container), "property", p.FQN, f.strict)
	}
}

// Only retain unconditional, straight-line assignments. A conditional write
// clears the previous type in write(), even if the branch is not taken.
func directAssignment(n *tree_sitter.Node) bool {
	stmt := n.Parent()
	if stmt == nil || stmt.Kind() != "expression_statement" {
		return false
	}
	block := stmt.Parent()
	return block != nil && (block.Kind() == "program" || block.Kind() == "compound_statement" && block.Parent() != nil && isCallable(block.Parent()))
}

func (f *flowCheck) checkValue(s *locals, n *tree_sitter.Node, want, kind, where string, strict bool) {
	if want == "" || want == "mixed" || n.HasError() {
		return
	}
	got := f.valueType(n, s, 0)
	if got == "" || got == "mixed" || got == "never" {
		return
	}
	// A union is unsafe to flag if any alternative can satisfy the declaration.
	for _, actual := range strings.Split(got, "|") {
		for _, expected := range strings.Split(want, "|") {
			if f.compatible(n, actual, expected, strict) {
				return
			}
		}
	}
	if n.Kind() == "variable_name" && f.withinGuard(n, func(cond *tree_sitter.Node, positive bool) bool {
		return f.typeGuard(cond, positive, n.Utf8Text(f.v.Src), want, strict)
	}) {
		return
	}
	f.report(n, kind+"-type-mismatch", fmt.Sprintf("%s: expected %s, got %s", where, want, got), lsp.SeverityWarning)
}

func (f *flowCheck) valueType(n *tree_sitter.Node, s *locals, depth int) string {
	if n == nil || depth > 12 {
		return ""
	}
	src := f.v.Src
	switch n.Kind() {
	case "integer":
		return "int"
	case "float", "null":
		return n.Kind()
	case "boolean":
		return strings.ToLower(n.Utf8Text(src))
	case "array_creation_expression":
		return "array"
	case "string", "encapsed_string", "heredoc", "nowdoc":
		return "string"
	case "anonymous_function", "anonymous_function_creation_expression", "arrow_function":
		return "\\Closure"
	case "parenthesized_expression", "clone_expression":
		return f.valueType(expressionChild(n), s, depth+1)
	case "unary_op_expression":
		if op := n.ChildByFieldName("operator"); op != nil {
			if op.Kind() == "!" {
				return "bool"
			}
			if op.Kind() == "-" || op.Kind() == "+" {
				if t := f.valueType(n.ChildByFieldName("argument"), s, depth+1); t == "int" || t == "float" {
					return t
				}
			}
		}
	case "conditional_expression":
		left := n.ChildByFieldName("body")
		if left == nil {
			left = n.ChildByFieldName("condition")
		}
		return mergeValues(f.valueType(left, s, depth+1), f.valueType(n.ChildByFieldName("alternative"), s, depth+1))
	case "match_expression":
		if body := n.ChildByFieldName("body"); body != nil {
			result := "never"
			for i := uint(0); i < body.NamedChildCount(); i++ {
				arm := body.NamedChild(i)
				if arm.Kind() == "comment" {
					continue
				}
				result = mergeValues(result, f.valueType(arm.ChildByFieldName("return_expression"), s, depth+1))
				if result == "" {
					return ""
				}
			}
			return result
		}
	case "throw_expression":
		return "never"
	case "binary_expression":
		if op := n.ChildByFieldName("operator"); op != nil {
			switch strings.ToLower(op.Utf8Text(src)) {
			case ".":
				return "string"
			case "==", "===", "!=", "!==", "<", ">", "<=", ">=", "&&", "||", "and", "or", "xor", "instanceof":
				return "bool"
			case "<=>":
				return "int"
			}
		}
	case "cast_expression":
		if cast := n.ChildByFieldName("type"); cast != nil {
			switch strings.ToLower(cast.Utf8Text(src)) {
			case "bool", "boolean":
				return "bool"
			case "int", "integer":
				return "int"
			case "float", "double", "real":
				return "float"
			case "string", "binary":
				return "string"
			case "array":
				return "array"
			case "object":
				return "object"
			}
		}
	case "class_constant_access_expression":
		if n.NamedChildCount() == 2 && strings.EqualFold(n.NamedChild(1).Utf8Text(src), "class") {
			return "string"
		}
	case "variable_name":
		name := n.Utf8Text(src)
		if name == "$this" && f.class != "" {
			return "\\" + f.class
		}
		if !s.dynamic && s.vars[name] != nil {
			return s.vars[name].typ
		}
	case "object_creation_expression":
		if f.idx != nil {
			if cls := inferExprClass(n, src, f.scope, f.class, f.idx); cls != "" {
				base, _, _ := strings.Cut(cls, "<")
				return "\\" + base
			}
		}
	case "member_access_expression", "scoped_property_access_expression":
		if p := f.property(n); p != nil {
			return f.bindNative(p.NativeType, p.Container)
		}
	case "function_call_expression", "member_call_expression", "scoped_call_expression":
		if f.idx == nil {
			return ""
		}
		if args := n.ChildByFieldName("arguments"); args != nil && args.NamedChildCount() == 1 && args.NamedChild(0).Kind() == "variadic_placeholder" {
			return "\\Closure"
		}
		if m := f.callSymbol(n); m != nil && !m.Virtual && len(m.Definitions) == 0 {
			if m.NativeType == "void" {
				return "null"
			}
			return f.bindNative(m.NativeType, m.Container)
		}
	}
	return ""
}

// For weak numeric arguments only reject plain literals known not to be numeric.
// Interpolation, escape sequences and arbitrary string values remain unknown.
var numericLiteral = regexp.MustCompile("^[+-]?([0-9]+(\\.[0-9]*)?|\\.[0-9]+)([eE][+-]?[0-9]+)?$")

func (f *flowCheck) compatible(n *tree_sitter.Node, got, want string, strict bool) bool {
	if got == want || want == "mixed" || got == "mixed" || got == "never" {
		return true
	}
	if got == "null" || want == "null" {
		return false
	}
	if strings.Contains(want, "&") {
		for _, part := range strings.Split(want, "&") {
			if !f.compatible(n, got, part, strict) {
				return false
			}
		}
		return true
	}
	if strings.Contains(got, "&") {
		return true
	}
	obj := strings.HasPrefix(got, "\\") || got == "object"
	switch want {
	case "object":
		return obj || got == "iterable" || got == "callable"
	case "iterable":
		return obj || got == "array" || got == "callable"
	case "callable":
		return obj || got == "string" || got == "array" || got == "iterable"
	case "array":
		return got == "iterable" || got == "callable"
	case "true", "false":
		return got == "bool"
	case "bool":
		if got == "true" || got == "false" {
			return true
		}
	case "float":
		if got == "int" {
			return true
		}
	}
	if strings.HasPrefix(want, "\\") {
		if got == "object" || got == "iterable" || got == "callable" {
			return true
		}
		return obj && f.classCompatible(n, got[1:], want[1:])
	}
	if strict {
		return got == "callable" && want == "string"
	}
	if obj {
		return want == "string"
	}
	if got == "array" {
		return false
	}
	if got == "string" && (want == "int" || want == "float") && (n.Kind() == "string" || n.Kind() == "encapsed_string") {
		raw := n.Utf8Text(f.v.Src)
		if len(raw) >= 2 && (raw[0] == '\'' || raw[0] == '"') && !strings.ContainsAny(raw, "\\$") {
			return numericLiteral.MatchString(strings.TrimSpace(raw[1 : len(raw)-1]))
		}
	}
	return true
}

// An interface or base-typed expression may hold a more specific instance.
// A missing ancestor also prevents proving that two classes are unrelated.
func (f *flowCheck) classCompatible(n *tree_sitter.Node, got, want string) bool {
	if strings.EqualFold(got, want) || f.idx == nil {
		return true
	}
	target := f.idx.FindType(want)
	if target == nil || target.IsBuiltin {
		return true
	}
	exact := n.Kind() == "object_creation_expression"
	seen := map[string]bool{}
	var inherits func(string, string) bool
	inherits = func(name, base string) bool {
		if strings.EqualFold(name, base) {
			return true
		}
		if seen[name] {
			return false
		}
		seen[name] = true
		t := f.idx.FindType(name)
		if t == nil || t.IsBuiltin {
			return true
		}
		for _, i := range t.Interfaces {
			if inherits(i, base) {
				return true
			}
		}
		return t.Parent != "" && inherits(t.Parent, base)
	}
	if inherits(got, want) {
		return true
	}
	if exact {
		return false
	}
	if actual := f.idx.FindType(got); actual == nil || target.Kind == lsp.SymbolInterface || actual.Kind == lsp.SymbolInterface {
		return true
	}
	clear(seen)
	return inherits(want, got)
}

func mergeValues(a, b string) string {
	if a == "" || b == "" {
		return ""
	}
	if a == "never" || a == b {
		return b
	}
	if b == "never" {
		return a
	}
	return a + "|" + b
}

// A write later in the loop can reach the first statement on the next pass.
// Forget its entry type before checking any use in the body.
func (f *flowCheck) invalidateLoopWrites(n *tree_sitter.Node, s *locals) {
	if isCallable(n) {
		return
	}
	switch n.Kind() {
	case "assignment_expression", "augmented_assignment_expression", "reference_assignment_expression", "update_expression":
		left := n.ChildByFieldName("left")
		if n.Kind() == "update_expression" {
			left = n.ChildByFieldName("argument")
		}
		if left != nil && left.Kind() == "variable_name" {
			if v := s.vars[left.Utf8Text(f.v.Src)]; v != nil {
				v.typ = ""
			}
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		f.invalidateLoopWrites(n.NamedChild(i), s)
	}
}

// Only suppress an apparent mismatch in the branch where the predicate
// proves compatibility. Do not change the variable's type after the branch.
func (f *flowCheck) typeGuard(n *tree_sitter.Node, positive bool, name, want string, strict bool) bool {
	if n == nil {
		return false
	}
	switch n.Kind() {
	case "parenthesized_expression":
		return f.typeGuard(n.NamedChild(0), positive, name, want, strict)
	case "unary_op_expression":
		if op := n.ChildByFieldName("operator"); op != nil && op.Kind() == "!" {
			return f.typeGuard(n.ChildByFieldName("argument"), !positive, name, want, strict)
		}
	case "binary_expression":
		op := n.ChildByFieldName("operator")
		if op != nil && (op.Kind() == "&&" && positive || op.Kind() == "||" && !positive) {
			return f.typeGuard(n.ChildByFieldName("left"), positive, name, want, strict) || f.typeGuard(n.ChildByFieldName("right"), positive, name, want, strict)
		}
	case "function_call_expression":
		fn, args := n.ChildByFieldName("function"), n.ChildByFieldName("arguments")
		if !positive || fn == nil || args == nil || args.NamedChildCount() != 1 || args.NamedChild(0).Utf8Text(f.v.Src) != name {
			return false
		}
		typ := strings.TrimPrefix(strings.ToLower(fn.Utf8Text(f.v.Src)), "\\")
		switch typ {
		case "is_string", "is_int", "is_bool", "is_array", "is_float", "is_object", "is_null", "is_callable", "is_iterable":
			for _, expected := range strings.Split(want, "|") {
				if f.compatible(n, typ[3:], expected, strict) {
					return true
				}
			}
		}
	}
	return false
}
