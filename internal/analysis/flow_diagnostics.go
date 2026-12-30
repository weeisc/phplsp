package analysis

import (
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// FlowDiagnostics runs on the current snapshot. A nil index permits local
// checks while the workspace is still being populated.
func FlowDiagnostics(v document.View, idx *index.Index) []lsp.Diagnostic {
	if v.Root == nil || strings.HasSuffix(strings.ToLower(v.URI), ".blade.php") {
		return nil
	}
	f := flowCheck{v: v, idx: idx, scope: index.NewFileScope()}
	if idx != nil {
		f.targetVersion = idx.PHPVersion()
	}
	global := newLocals(nil)
	f.walk(v.Root, global)
	f.unused(global)
	slices.SortStableFunc(f.out, func(a, b lsp.Diagnostic) int {
		if a.Range.Start.Line != b.Range.Start.Line {
			return int(a.Range.Start.Line) - int(b.Range.Start.Line)
		}
		return int(a.Range.Start.Character) - int(b.Range.Start.Character)
	})
	return f.out
}

type flowCheck struct {
	v             document.View
	idx           *index.Index
	scope         *index.FileScope
	class         string
	strict        bool
	targetVersion config.PHPVersion
	out           []lsp.Diagnostic
	anonymous     map[string]bool
}

func (f *flowCheck) report(n *tree_sitter.Node, code, msg string, severity lsp.DiagnosticSeverity) {
	if len(f.out) >= 100 && severity == lsp.SeverityHint || len(f.out) >= 200 {
		return
	}
	f.out = append(f.out, lsp.Diagnostic{Range: f.v.Lines.RangeFromNode(n, f.v.Encoding), Source: "phplsp", Code: "php-" + code, Message: msg, Severity: severity})
}

type localVar struct {
	assignment              *tree_sitter.Node
	typ                     string
	parameter               bool
	defined, used, reported bool
}

type locals struct {
	result     string
	outer      *locals // Only arrow functions capture implicitly.
	vars       map[string]*localVar
	assigned   []string // Preserve source order when limiting unused-variable hints.
	dynamic    bool
	properties map[string]bool
}

func newLocals(outer *locals) *locals { return &locals{outer: outer, vars: make(map[string]*localVar)} }

func (s *locals) variable(name string) *localVar {
	if s.vars[name] == nil {
		s.vars[name] = &localVar{}
	}
	return s.vars[name]
}

func (f *flowCheck) write(s *locals, n *tree_sitter.Node, hint bool) {
	if n == nil {
		return
	}
	name := n.Utf8Text(f.v.Src)
	v := s.variable(name)
	if hint && !v.defined && !strings.HasPrefix(name, "$_") {
		v.assignment = n
		s.assigned = append(s.assigned, name)
	}
	v.defined = true
	v.typ = ""
	v.parameter = false
	if s.properties != nil {
		for key := range s.properties {
			if strings.HasPrefix(key, name+"->") {
				delete(s.properties, key)
			}
		}
	}
}

func (f *flowCheck) read(s *locals, n *tree_sitter.Node, optional bool) {
	name := n.Utf8Text(f.v.Src)
	switch name {
	case "$this", "$GLOBALS", "$_SERVER", "$_GET", "$_POST", "$_FILES", "$_COOKIE", "$_SESSION", "$_REQUEST", "$_ENV", "$http_response_header", "$argc", "$argv":
		return
	}
	for s.outer != nil && s.vars[name] == nil {
		s = s.outer
	}
	v := s.variable(name)
	v.used = true
	if !v.defined && !v.reported && !s.dynamic && !optional {
		if f.outputParameter(n) {
			v.defined = true
			return
		}
		if f.guarded(n, name, "", false) {
			return
		}
		f.report(n, "undefined-variable", "Undefined variable "+name, lsp.SeverityWarning)
		v.reported = true
	}
}

func (f *flowCheck) callable(fn *tree_sitter.Node, outer *locals) {
	body := fn.ChildByFieldName("body")
	if body == nil || body.HasError() {
		return
	}
	s := newLocals(nil)
	s.result = f.scope.NativeType(fn.ChildByFieldName("return_type"), f.v.Src)
	if s.result != "" && isGenerator(body, f.v.Src) {
		s.result = ""
	}
	if fn.Kind() == "arrow_function" {
		s.outer = outer
	}
	if ps := fn.ChildByFieldName("parameters"); ps != nil {
		for i := uint(0); i < ps.NamedChildCount(); i++ {
			p := ps.NamedChild(i)
			name := p.ChildByFieldName("name")
			if name == nil {
				continue
			}
			f.write(s, name, false)
			typ := f.scope.ParameterType(p, f.v.Src)
			if p.Kind() == "variadic_parameter" {
				typ = "array"
			}
			param := s.variable(name.Utf8Text(f.v.Src))
			param.typ = f.bindNative(typ, f.class)
			param.parameter = true
		}
	}
	for i := uint(0); i < fn.NamedChildCount(); i++ {
		use := fn.NamedChild(i)
		if use.Kind() != "anonymous_function_use_clause" {
			continue
		}
		for j := uint(0); j < use.NamedChildCount(); j++ {
			v := use.NamedChild(j)
			ref := v.Kind() == "by_ref"
			if ref {
				v = v.NamedChild(0)
			}
			if v == nil || v.Kind() != "variable_name" {
				continue
			}
			if ref {
				f.write(outer, v, false)
			}
			f.read(outer, v, false)
			f.write(s, v, false)
		}
	}
	if fn.Kind() == "arrow_function" {
		f.checkReturn(s, body, body)
	}
	f.walk(body, s)
	f.unused(s)
}

func (f *flowCheck) unused(s *locals) {
	if !s.dynamic {
		for _, name := range s.assigned {
			v := s.vars[name]
			if !v.used {
				f.report(v.assignment, "unused-variable", "Unused variable "+name, lsp.SeverityHint)
			}
		}
	}
}

func (f *flowCheck) block(block *tree_sitter.Node, s *locals) {
	dead, reported := false, false
	for i := uint(0); i < block.NamedChildCount(); i++ {
		n := block.NamedChild(i)
		switch n.Kind() {
		case "comment", "empty_statement":
			continue
		case "named_label_statement":
			dead, reported = false, false
		case "function_definition", "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration":
			f.walk(n, s)
			continue
		}
		if dead {
			if !reported {
				f.report(n, "unreachable", "Unreachable code", lsp.SeverityHint)
				reported = true
			}
			continue
		}
		f.walk(n, s)
		dead = terminates(n, f.v.Src)
	}
}

func terminates(n *tree_sitter.Node, src []byte) bool {
	if n == nil {
		return false
	}
	switch n.Kind() {
	case "return_statement", "break_statement", "continue_statement", "exit_statement", "throw_expression":
		return true
	case "expression_statement":
		v := n.NamedChild(0)
		if v == nil {
			return false
		}
		if v.Kind() == "throw_expression" {
			return true
		}
		if v.Kind() == "function_call_expression" {
			v = v.ChildByFieldName("function")
		}
		return v != nil && v.Kind() == "name" && strings.EqualFold(v.Utf8Text(src), "die")
	case "compound_statement":
		for i := n.NamedChildCount(); i > 0; i-- {
			last := n.NamedChild(i - 1)
			if last.Kind() != "comment" {
				return terminates(last, src)
			}
		}
	case "if_statement":
		if !terminates(n.ChildByFieldName("body"), src) {
			return false
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			if c.Kind() == "else_if_clause" && !terminates(c.ChildByFieldName("body"), src) {
				return false
			}
			if c.Kind() == "else_clause" {
				return terminates(c.ChildByFieldName("body"), src)
			}
		}
	}
	return false
}

func (f *flowCheck) walk(n *tree_sitter.Node, s *locals) {
	if n == nil || n.IsError() || n.IsMissing() {
		return
	}
	src := f.v.Src
	if isCallable(n) {
		f.callable(n, s)
		return
	}
	switch n.Kind() {
	case "while_statement", "do_statement", "for_statement", "foreach_statement":
		f.invalidateLoopWrites(n, s)
	}
	switch n.Kind() {
	case "declare_directive":
		if n.ChildCount() > 0 && n.Child(0).Kind() == "strict_types" && n.NamedChildCount() > 0 {
			f.strict = n.NamedChild(n.NamedChildCount()-1).Utf8Text(src) == "1"
		}
		return
	case "return_statement":
		if s.result != "" {
			f.checkReturn(s, n, expressionChild(n))
		}
	case "namespace_definition":
		prev := f.scope
		f.scope = index.ParseFileScope(f.v.Root, src, n.StartByte())
		if n.ChildByFieldName("body") != nil {
			defer func() { f.scope = prev }()
		}
	case "namespace_use_declaration":
		f.scope.AddImports(n, src)
		return
	case "class_declaration", "interface_declaration", "trait_declaration", "anonymous_class", "enum_declaration":
		prev := f.class
		f.class = enclosingClassFQN(n, src, f.scope)
		if n.Kind() == "anonymous_class" || n.Kind() == "trait_declaration" {
			f.class = ""
		}
		f.walk(n.ChildByFieldName("body"), s)
		f.class = prev
		return
	case "property_declaration":
		f.propertyDefaults(n, s)
		return
	case "const_declaration", "enum_case", "attribute_list", "comment":
		return
	case "program", "compound_statement", "case_statement", "default_statement":
		f.block(n, s)
		return
	case "variable_name":
		f.read(s, n, optionalRead(n, src))
		return
	case "assignment_expression", "reference_assignment_expression":
		left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
		if n.Kind() == "reference_assignment_expression" && right != nil && right.Kind() == "variable_name" {
			f.write(s, right, false)
		}
		f.assignmentTypes(n, left, right, s)
		f.walk(right, s)
		f.target(left, s, n.Kind() == "assignment_expression")
		if left != nil && left.Kind() == "variable_name" && n.Kind() == "assignment_expression" && directAssignment(n) {
			s.variable(left.Utf8Text(src)).typ = f.valueType(right, s, 0)
		}
		return
	case "augmented_assignment_expression":
		if left := n.ChildByFieldName("left"); left != nil && left.Kind() == "variable_name" {
			s.variable(left.Utf8Text(src)).typ = ""
		}
		if op := n.ChildByFieldName("operator"); op != nil && op.Kind() == "??=" {
			f.assignmentTypes(n, n.ChildByFieldName("left"), n.ChildByFieldName("right"), s)
			f.walk(n.ChildByFieldName("right"), s)
			f.target(n.ChildByFieldName("left"), s, false)
			return
		}
	case "global_declaration":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			f.write(s, n.NamedChild(i), false)
		}
		return
	case "static_variable_declaration", "catch_clause":
		name := n.ChildByFieldName("name")
		f.write(s, name, false)
		f.walk(n.ChildByFieldName("value"), s)
		f.walk(n.ChildByFieldName("body"), s)
		return
	case "for_statement":
		// The update expression runs after the loop body.
		for _, field := range []string{"initialize", "condition", "body", "update"} {
			f.walk(n.ChildByFieldName(field), s)
		}
		return
	case "foreach_statement":
		after := false
		for i := uint(0); i < n.ChildCount(); i++ {
			child := n.Child(i)
			if child.Kind() == "as" {
				after = true
				continue
			}
			if !child.IsNamed() || child.Kind() == "comment" {
				continue
			}
			if after {
				f.target(child, s, false)
				after = false
			} else {
				f.walk(child, s)
			}
		}
		return
	case "name", "qualified_name", "class_constant_access_expression":
		if f.idx != nil {
			f.checkConstant(n)
		}
	case "dynamic_variable_name", "include_expression", "require_expression", "include_once_expression", "require_once_expression", "eval_expression":
		s.dynamic = true
	case "object_creation_expression", "function_call_expression":
		if f.idx != nil {
			sym := f.callSymbol(n)
			f.checkArguments(n, sym, s)
			f.checkCall(n, sym)
		}
		if n.Kind() == "function_call_expression" {
			f.functionEffects(n, s)
		}
	case "member_call_expression", "nullsafe_member_call_expression", "member_access_expression", "nullsafe_member_access_expression", "scoped_call_expression", "scoped_property_access_expression":
		if f.idx != nil {
			f.member(n, s)
		}
		f.walk(n.ChildByFieldName("object"), s)
		f.walk(n.ChildByFieldName("scope"), s)
		if n.Kind() != "scoped_property_access_expression" {
			f.walk(n.ChildByFieldName("name"), s)
		}
		f.walk(n.ChildByFieldName("arguments"), s)
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		f.walk(n.NamedChild(i), s)
	}
}

func (f *flowCheck) target(n *tree_sitter.Node, s *locals, hint bool) {
	if n == nil {
		return
	}
	switch n.Kind() {
	case "variable_name":
		f.write(s, n, hint)
	case "subscript_expression":
		f.target(n.NamedChild(0), s, false)
		for i := uint(1); i < n.NamedChildCount(); i++ {
			f.walk(n.NamedChild(i), s)
		}
	case "pair", "by_ref", "list_literal":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			f.target(n.NamedChild(i), s, false)
		}
	default:
		f.walk(n, s)
	}
}

// isset, empty, unset and the left operand of ?? deliberately tolerate
// missing names. Array indexes and function arguments are still evaluated.
func optionalRead(n *tree_sitter.Node, src []byte) bool {
	for p := n.Parent(); p != nil; p = n.Parent() {
		switch p.Kind() {
		case "subscript_expression":
			if p.NamedChild(0).Id() != n.Id() {
				return false
			}
		case "member_access_expression", "nullsafe_member_access_expression":
			if !fieldEqual(p, "object", n) {
				return false
			}
		case "parenthesized_expression", "argument":
		case "arguments":
			call := p.Parent()
			if call == nil || call.Kind() != "function_call_expression" {
				return false
			}
			fn := call.ChildByFieldName("function")
			return fn != nil && (strings.EqualFold(fn.Utf8Text(src), "isset") || strings.EqualFold(fn.Utf8Text(src), "empty"))
		case "unset_statement":
			return true
		case "binary_expression":
			op := p.ChildByFieldName("operator")
			return op != nil && op.Kind() == "??" && fieldEqual(p, "left", n)
		default:
			return false
		}
		n = p
	}
	return false
}

func (f *flowCheck) functionEffects(n *tree_sitter.Node, s *locals) {
	src := f.v.Src
	fn := n.ChildByFieldName("function")
	args := n.ChildByFieldName("arguments")
	if fn == nil || args == nil {
		return
	}
	switch strings.ToLower(strings.TrimPrefix(fn.Utf8Text(src), "\\")) {
	case "extract", "get_defined_vars", "eval":
		s.dynamic = true
	case "compact":
		for i := uint(0); i < args.NamedChildCount(); i++ {
			if key := index.ArgumentKey(n, i, src, f.scope); key != "" {
				s.variable("$" + key).used = true
			} else {
				s.dynamic = true
			}
		}
	case "preg_match", "preg_match_all", "proc_open":
		f.outputArgument(args, s, 2)
	case "exec", "stream_socket_server", "stream_socket_client":
		f.outputArgument(args, s, 1)
		f.outputArgument(args, s, 2)
	case "fsockopen", "pfsockopen":
		f.outputArgument(args, s, 2)
		f.outputArgument(args, s, 3)
	case "curl_multi_exec", "curl_multi_info_read":
		f.outputArgument(args, s, 1)
	case "parse_str", "mb_parse_str", "openssl_random_pseudo_bytes", "system", "passthru":
		f.outputArgument(args, s, 1)
	}
}

func (f *flowCheck) outputArgument(args *tree_sitter.Node, s *locals, i uint) {
	if i < args.NamedChildCount() {
		if v := args.NamedChild(i).NamedChild(0); v != nil && v.Kind() == "variable_name" {
			f.write(s, v, false)
		}
	}
}
