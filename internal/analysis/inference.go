package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

type typeResolver struct {
	src             []byte
	scope           *index.FileScope
	class           string
	idx             *index.Index
	remaining       int
	locals          *locals // Active only during the forward diagnostic pass.
	active          map[uintptr]bool
	loopInput       *loopFeedback
	displayCall     uintptr
	callbackID      uintptr
	callbackElement string
	display         *flowCheck // Native scalar fallback only when displaying local types.
}

func inferExprClass(expr *tree_sitter.Node, src []byte, sc *index.FileScope, class string, idx *index.Index) string {
	r := typeResolver{src: src, scope: sc, class: class, idx: idx, remaining: 256}
	return r.expression(expr, 0)
}

func (r *typeResolver) bind(typ, owner, receiver string) string {
	if index.CompositeType(typ) {
		groups := index.SplitType(typ, '|')
		for i, group := range groups {
			parts := index.SplitType(group, '&')
			for j, atom := range parts {
				parts[j] = r.bind(atom, owner, receiver)
				if parts[j] == "" {
					return ""
				}
			}
			groups[i] = strings.Join(parts, "&")
		}
		return index.MergeTypes(groups...)
	}
	switch typ {
	case "self":
		return owner
	case "static":
		return receiver
	case "parent":
		if ts := r.idx.FindType(owner); ts != nil {
			return ts.Parent
		}
		return ""
	}
	return typ
}

func (r *typeResolver) result(sym *index.Symbol, receiver string) string {
	if sym == nil {
		return ""
	}
	if f := sym.Factory; f != nil {
		m := r.idx.FindMethod(f.Classes, f.Method)
		if m != nil && m.IsStatic && m.Visibility == "public" && m.ObjectType != "" {
			return r.bind(m.ObjectType, m.Container, f.Classes)
		}
	}
	typ := r.bind(sym.ObjectType, sym.Container, receiver)
	if typ == "" && index.ValueAtom(sym.NativeType) {
		return sym.NativeType
	}
	if strings.ContainsAny(typ, "<{|&") {
		return typ
	}
	if sym.IsPromoted || sym.Kind == lsp.SymbolProperty && !sym.Virtual {
		return r.idx.BoundType(typ)
	}
	return typ
}

func (r *typeResolver) expression(expr *tree_sitter.Node, depth int) string {
	// Bound work for deeply nested expressions and long assignment chains.
	if expr == nil || depth >= 64 || r.remaining <= 0 {
		return ""
	}
	r.remaining--
	switch expr.Kind() {
	case "cast_expression":
		if cast := expr.ChildByFieldName("type"); cast != nil {
			switch name := strings.ToLower(cast.Utf8Text(r.src)); name {
			case "integer":
				return "int"
			case "real", "double":
				return "float"
			case "boolean":
				return "bool"
			case "binary":
				return "string"
			case "int", "bool", "string", "float", "array":
				return name
			}
		}
	case "integer":
		return "int"
	case "float":
		return "float"
	case "boolean":
		return strings.ToLower(expr.Utf8Text(r.src))
	case "string", "encapsed_string", "heredoc", "nowdoc":
		return "string"
	case "conditional_expression":
		left, right := expr.ChildByFieldName("body"), expr.ChildByFieldName("alternative")
		if left == nil {
			left = expr.ChildByFieldName("condition")
		}
		if left != nil && (left.Kind() == "null" || left.Kind() == "throw_expression") {
			return r.expression(right, depth+1)
		}
		if right != nil && (right.Kind() == "null" || right.Kind() == "throw_expression") {
			return r.expression(left, depth+1)
		}
		return index.MergeTypes(r.expression(left, depth+1), r.expression(right, depth+1))
	case "match_expression":
		if body := expr.ChildByFieldName("body"); body != nil {
			var results []string
			for i := uint(0); i < body.NamedChildCount(); i++ {
				arm := body.NamedChild(i)
				if arm.Kind() == "comment" {
					continue
				}
				value := arm.ChildByFieldName("return_expression")
				if value != nil && (value.Kind() == "null" || value.Kind() == "throw_expression") {
					continue
				}
				results = append(results, r.expression(value, depth+1))
			}
			return index.MergeTypes(results...)
		}
	case "binary_expression":
		if op := expr.ChildByFieldName("operator"); op != nil && op.Kind() == "??" {
			left, right := expr.ChildByFieldName("left"), expr.ChildByFieldName("right")
			a := r.expression(left, depth+1)
			b := r.expression(right, depth+1)
			if a == b || left != nil && left.Kind() == "null" {
				return b
			}
			if right != nil && (right.Kind() == "null" || right.Kind() == "array_creation_expression" && right.NamedChildCount() == 0 && strings.HasPrefix(a, "array<")) {
				return a
			}
			return index.MergeTypes(a, b)
		}
	case "array_creation_expression":
		return r.genericArgument(expr, depth+1)
	case "subscript_expression":
		if expr.NamedChildCount() == 2 && expr.NamedChild(0).Kind() == "variable_name" {
			if typ := r.cachedValue(expr, depth+1); typ != "" {
				return typ
			}
		}
		typ := r.expression(expr.NamedChild(0), depth+1)
		if strings.HasPrefix(typ, "array{") {
			if expr.NamedChildCount() != 2 {
				return ""
			}
			if keys := r.keys(expr.NamedChild(1), depth+1); keys != "" {
				return knownOffsetType(typ, keys)
			}
			return r.runtimeOffset(expr, typ, depth+1)
		}
		if typ == "" || typ == "array" || strings.HasPrefix(typ, "array<") {
			if value := r.runtimeOffset(expr, typ, depth+1); value != "" {
				return value
			}
		}
		return index.CollectionElement(typ)
	case "clone_expression", "parenthesized_expression":
		return r.expression(expr.NamedChild(0), depth+1)
	case "object_creation_expression":
		for i := uint(0); i < expr.NamedChildCount(); i++ {
			c := expr.NamedChild(i)
			switch c.Kind() {
			case "name", "qualified_name", "relative_scope":
				return r.constructed(resolveScopeClass(c, r.src, r.scope, r.class, r.idx), expr, depth)
			}
		}
	case "variable_name":
		return r.variable(expr, depth+1)
	case "function_call_expression":
		if fn := expr.ChildByFieldName("function"); fn != nil && (fn.Kind() == "name" || fn.Kind() == "qualified_name") {
			raw := fn.Utf8Text(r.src)
			declared := r.idx.FindFunction(r.scope.ResolveFunctionCandidates(raw))
			helper := strings.ToLower(strings.TrimPrefix(raw, "\\"))
			// Test fixtures can shadow Laravel's request() only in the test bootstrap.
			if helper == "request" && declared != nil && declared.ObjectType == "" && r.scope.FunctionImports[helper] == "" {
				if root, _, ok := strings.Cut(strings.ToLower(declared.URI), "/tests/fixtures/"); ok {
					if owner := r.idx.FindType(r.class); owner != nil && strings.HasPrefix(strings.ToLower(owner.URI), root+"/app/") {
						declared = r.idx.FindFunction([]string{helper})
					}
				}
			}
			if (declared == nil || declared.ObjectType == "" && strings.EqualFold(declared.FQN, helper)) && r.scope.FunctionImports[helper] == "" {
				args := expr.ChildByFieldName("arguments")
				if args != nil && args.NamedChildCount() == 0 {
					switch helper {
					case "geoip":
						const geo = "Torann\\GeoIP\\GeoIP"
						if declared == nil && r.idx.FindType(geo) != nil {
							return geo
						}
					case "auth":
						return "Illuminate\\Contracts\\Auth\\Factory"
					case "logger":
						return "Illuminate\\Log\\LogManager"
					case "request":
						return "Illuminate\\Http\\Request"
					case "response":
						return "Illuminate\\Contracts\\Routing\\ResponseFactory"
					case "now", "today":
						return "Illuminate\\Support\\Carbon"
					}
				}
			}
			if strings.HasPrefix(helper, "array_") && r.globalBuiltin(raw, declared) {
				if result := r.arrayResult(expr, helper, depth); result != "" {
					return result
				}
			}
			if helper == "collect" && (declared == nil || declared.ObjectType == index.SupportCollection && strings.EqualFold(declared.FQN, "collect")) && r.scope.FunctionImports[helper] == "" {
				if elem := index.IterableElement(r.genericArgument(argumentValue(expr, 0, "$value", r.src), depth+1)); elem != "" {
					return index.SupportCollection + "<" + elem + ">"
				}
				return index.SupportCollection
			}
			if (helper == "app" || helper == "resolve") && (declared == nil || declared.ObjectType == "" && strings.EqualFold(declared.FQN, helper)) && r.scope.FunctionImports[helper] == "" {
				if key := index.ArgumentKey(expr, 0, r.src, r.scope); key != "" {
					return r.idx.BoundType(key)
				}
				if args := expr.ChildByFieldName("arguments"); helper == "app" && args != nil && args.NamedChildCount() == 0 {
					return index.ContainerClass
				}
			}
			return r.specializedResult(declared, "", expr, depth)
		}
	case "member_call_expression", "nullsafe_member_call_expression", "member_access_expression", "nullsafe_member_access_expression", "scoped_call_expression", "scoped_property_access_expression":
		name := expr.ChildByFieldName("name")
		if name == nil {
			return ""
		}
		var receiver string
		if scope := expr.ChildByFieldName("scope"); scope != nil {
			if scope.Kind() == "variable_name" {
				receiver = r.staticVariable(scope, depth+1)
			} else {
				receiver = resolveScopeClass(scope, r.src, r.scope, r.class, r.idx)
			}
		} else {
			receiver = r.expression(expr.ChildByFieldName("object"), depth+1)
		}
		if receiver == "" {
			return ""
		}
		if expr.ChildByFieldName("arguments") != nil {
			method := name.Utf8Text(r.src)
			if strings.EqualFold(receiver, "Illuminate\\Support\\Facades\\Bus") && strings.EqualFold(method, "dispatched") {
				if job := index.ClassLiteral(argumentValue(expr, 0, "$command", r.src), r.src, r.scope); job != "" {
					return index.SupportCollection + "<" + job + ">"
				}
			}
			if (receiver == index.ContainerClass || receiver == "Illuminate\\Foundation\\Application" || receiver == "Illuminate\\Container\\Container" || receiver == "Illuminate\\Support\\Facades\\App") && (method == "make" || method == "makeWith" || method == "get") {
				if key := index.ArgumentKey(expr, 0, r.src, r.scope); key != "" {
					return r.idx.BoundType(key)
				}
			}
			if receiver == "Illuminate\\Support\\Facades\\Cache" && method == "store" && index.ArgumentKey(expr, 0, r.src, r.scope) == "redis" {
				return index.RedisCache
			}
			if index.IsCollection(receiver) && (strings.EqualFold(method, "map") || strings.EqualFold(method, "flatMap")) {
				return r.mappedCollection(expr, receiver, strings.EqualFold(method, "flatMap"), depth)
			}
			if result := r.idx.LaravelResult(receiver, method); result != "" {
				return result
			}
			sym := r.idx.FindMethodFrom(receiver, method, r.class)
			if sym != nil {
				source := sym
				if f := sym.Factory; f != nil && f.Forwards {
					source = r.idx.FindMethod(f.Classes, f.Method)
				}
				if source != nil && len(source.ClassColumns) > 0 {
					key := index.ArgumentKey(expr, 1, r.src, r.scope)
					return source.ClassColumns[key]
				}
			}
			if sym != nil && sym.ReturnsQuery {
				if args := expr.ChildByFieldName("arguments"); args != nil && args.NamedChildCount() > 0 {
					if first := args.NamedChild(0); first.Kind() == "argument" && first.ChildByFieldName("name") == nil {
						if q := r.expression(first.NamedChild(0), depth+1); index.IsModelQuery(q) {
							return q
						}
					}
				}
			}
			return r.specializedResult(sym, receiver, expr, depth)
		}
		prop := r.idx.FindPropertyFrom(receiver, name.Utf8Text(r.src), r.class)
		if name.Utf8Text(r.src) == "app" && r.idx.IsProvider(receiver) {
			return index.ContainerClass
		}
		return r.specializedResult(prop, receiver, expr, depth)
	case "class_constant_access_expression":
		if expr.NamedChildCount() >= 2 {
			if cls := index.ClassLiteral(expr, r.src, r.scope); cls != "" {
				return cls + "::class"
			}
			scope := expr.NamedChild(0)
			if scope.Kind() == "variable_name" {
				return ""
			}
			receiver := resolveScopeClass(scope, r.src, r.scope, r.class, r.idx)
			return r.result(r.idx.FindClassConst(receiver, expr.NamedChild(1).Utf8Text(r.src)), receiver)
		}
	}
	return ""
}

func (r *typeResolver) parameter(params *tree_sitter.Node, name string, depth int) string {
	if params == nil {
		return ""
	}
	var slot uint
	for i := uint(0); i < params.NamedChildCount(); i++ {
		param := params.NamedChild(i)
		if param.Kind() == "comment" {
			continue
		}
		if pn := param.ChildByFieldName("name"); pn != nil && pn.Utf8Text(r.src) == name {
			doc := index.PrecedingPHPDoc(params.Parent(), r.src)
			typ := r.scope.DeclaredType(param, r.src, doc, "@param", name)
			if strings.ContainsAny(typ, "<{|&") {
				result := r.bind(typ, r.class, r.class)
				if result != "" && r.display != nil && !strings.HasSuffix(result, "|null") {
					raw := index.DocType(doc, "@param", name)
					if native := r.scope.ParameterType(param, r.src); native != "" && native != "mixed" {
						raw = native
					}
					for _, part := range strings.Split(raw, "|") {
						if strings.EqualFold(part, "null") {
							return result + "|null"
						}
					}
				}
				return result
			}
			if typ == "" && param.ChildByFieldName("type") == nil {
				if raw := index.DocType(doc, "@param", name); index.ValueAtom(raw) {
					return raw
				}
			}
			if typ == "" && (r.display != nil || param.ChildByFieldName("type") != nil) {
				if native := r.scope.NativeType(param.ChildByFieldName("type"), r.src); native != "" && native != "mixed" {
					if r.display != nil || index.ValueAtom(native) {
						return native
					}
				}
			}
			if typ == "" && slot == 0 && param.ChildByFieldName("type") == nil && index.DocType(doc, "@param", name) == "" {
				if params.Parent().Id() == r.callbackID {
					return r.callbackElement
				}
				if query := r.queryParameter(params.Parent(), depth); query != "" {
					return query
				}
			}
			if typ != "" && param.ChildByFieldName("type") == nil && typ != "self" && typ != "static" && typ != "parent" && r.idx.FindType(typ) == nil {
				// Unresolved prose in a PHPDoc type position cannot supply a static receiver.
				if value := r.callerArgument(param, slot, name, depth); strings.HasSuffix(value, "::class") {
					return value
				}
			}
			if typ == "" {
				raw := index.DocType(doc, "@param", name)
				if n := param.ChildByFieldName("type"); n != nil {
					raw = n.Utf8Text(r.src)
				}
				if raw == "" || raw == "mixed" || raw == "object" || (param.ChildByFieldName("type") == nil && strings.Contains(raw, "|")) {
					if t := r.callbackArgument(params.Parent(), slot); t != "" {
						return t
					}
					return r.callerArgument(param, slot, name, depth)
				}
			}
			return r.idx.BoundType(r.bind(typ, r.class, r.class))
		}
		slot++
	}
	return ""
}

func (r *typeResolver) staticVariable(node *tree_sitter.Node, depth int) string {
	if cls := loopClassTarget(node, r.src, r.scope); cls != "" {
		return cls
	}
	classes := strings.Split(r.expression(node, depth+1), "|")
	for i, typ := range classes {
		if !strings.HasSuffix(typ, "::class") {
			return ""
		}
		classes[i] = strings.TrimSuffix(typ, "::class")
	}
	return index.MergeTypes(classes...)
}

func (r *typeResolver) variable(node *tree_sitter.Node, depth int) string {
	typ := r.lookupVariable(node, depth)
	if typ == "" {
		return typ
	}
	for cur := node.Parent(); cur != nil && !isCallable(cur); cur = cur.Parent() {
		var condition *tree_sitter.Node
		switch cur.Kind() {
		case "binary_expression":
			op, right := cur.ChildByFieldName("operator"), cur.ChildByFieldName("right")
			if op == nil || op.Kind() != "&&" || right == nil || node.StartByte() < right.StartByte() {
				continue
			}
			condition = cur.ChildByFieldName("left")
		case "if_statement", "else_if_clause":
			body := cur.ChildByFieldName("body")
			if body == nil || node.StartByte() < body.StartByte() || node.EndByte() > body.EndByte() {
				continue
			}
			condition = cur.ChildByFieldName("condition")
		default:
			continue
		}
		if method := r.guardedMethod(condition, node.Utf8Text(r.src)); method != "" {
			// A guard on the old value cannot narrow a subsequent assignment.
			for off := condition.EndByte(); off < node.StartByte(); {
				pos := bytes.Index(r.src[off:node.StartByte()], r.src[node.StartByte():node.EndByte()])
				if pos < 0 || node.EndByte() == node.StartByte() {
					break
				}
				begin := off + uint(pos)
				off = begin + node.EndByte() - node.StartByte()
				if v := cur.NamedDescendantForByteRange(begin, off); v != nil && isWriteTarget(v) {
					return typ
				}
			}
			if len(index.SplitType(typ, '|')) == 1 {
				if narrowed := r.idx.GuardedImplementations(typ, method); narrowed != "" {
					return narrowed
				}
				continue
			}
			var candidates []string
			for _, cls := range index.SplitType(typ, '|') {
				if m := r.idx.FindMethod(cls, method); m != nil && m.Visibility == "public" {
					candidates = append(candidates, cls)
				}
			}
			if len(candidates) > 0 {
				return index.MergeTypes(candidates...)
			}
		}
	}
	return typ
}

func (r *typeResolver) guardedMethod(n *tree_sitter.Node, variable string) string {
	if n == nil {
		return ""
	}
	switch n.Kind() {
	case "parenthesized_expression":
		return r.guardedMethod(n.NamedChild(0), variable)
	case "binary_expression":
		if op := n.ChildByFieldName("operator"); op != nil && op.Kind() == "&&" {
			if m := r.guardedMethod(n.ChildByFieldName("left"), variable); m != "" {
				return m
			}
			return r.guardedMethod(n.ChildByFieldName("right"), variable)
		}
	case "function_call_expression":
		fn := n.ChildByFieldName("function")
		arg := argumentValue(n, 0, "$object_or_class", r.src)
		if fn != nil && strings.EqualFold(strings.TrimPrefix(fn.Utf8Text(r.src), "\\"), "method_exists") && arg != nil && arg.Utf8Text(r.src) == variable {
			return index.ArgumentKey(n, 1, r.src, r.scope)
		}
	}
	return ""
}

func (r *typeResolver) lookupVariable(node *tree_sitter.Node, depth int) (typ string) {
	name := node.Utf8Text(r.src)
	if name == "$this" {
		if target := r.macroReceiver(node); target != "" {
			return target
		}
		if base, ok := strings.CutPrefix(r.class, index.AnonymousScope); ok {
			return base
		}
		typ = r.idx.TraitReceiver(r.class)
		if typ == r.class {
			return typ
		}
		var tests []refinement
		for cur := node; cur != nil && !isCallable(cur); cur = cur.Parent() {
			tests = r.enclosingTests(cur, node, tests)
		}
		for i := len(tests) - 1; i >= 0; i-- {
			typ = r.narrow(typ, name, tests[i].condition, tests[i].truth, 0)
		}
		return typ
	}
	var tests []refinement
	defer func() {
		for i := len(tests); i > 0; i-- {
			step := tests[i-1]
			if len(step.fields) > 0 {
				typ = r.updateFields(typ, step.fields, depth)
			} else if step.alternative != "" {
				typ = index.MergeTypes(typ, step.alternative)
			} else {
				typ = r.narrow(typ, name, step.condition, step.truth, 0)
			}
		}
	}()
	// Look backwards within the same callable. Stop at a new assignment even
	// if its value is unknown, so an older type cannot leak past it.
	for cur := node; cur != nil; cur = cur.Parent() {
		tests = r.enclosingTests(cur, node, tests)
		if cur.Kind() == "catch_clause" {
			if caught := cur.ChildByFieldName("name"); caught != nil && caught.Utf8Text(r.src) == name {
				if typ := cur.ChildByFieldName("type"); typ != nil {
					caughtTypes := strings.Split(r.scope.ObjectType(typ.Utf8Text(r.src)), "|")
					// Every caught exception implements Throwable, including unindexed dependencies.
					for i, cls := range caughtTypes {
						if cls == "" {
							return "Throwable"
						}
						if !r.knownSubtype(cls, "Throwable", 0) {
							caughtTypes[i] += "&Throwable"
						}
					}
					return index.MergeTypes(caughtTypes...)
				}
			}
		}
		if cur.Kind() == "foreach_statement" {
			if target := foreachValue(cur); target != nil && node.StartByte() >= target.StartByte() && loopVariable(target, name, r.src) != nil {
				elem := index.IterableElement(r.genericArgument(cur.NamedChild(0), depth+1))
				if target.Kind() == "list_literal" {
					return tupleElement(target, name, elem, r.src)
				}
				return elem
			}
		}
		if loopStatement(cur) && includesNode(cur.ChildByFieldName("body"), node) {
			if block := cur.Parent(); block != nil && block.Kind() == "compound_statement" && bytes.Contains(r.src[block.StartByte():cur.EndByte()], []byte("&")) {
				if t, ok := r.branchAliases(block, cur, name, depth+1); ok {
					return t
				}
			}
			if v := r.loopValue(cur, name, depth+1, true); v.written {
				if !v.prior || v.typ == "" {
					return v.typ
				}
				tests = append(tests, refinement{alternative: v.typ})
			}
		}
		if isCallable(cur) && !capturesVariable(cur, name, r.src) {
			return r.parameter(cur.ChildByFieldName("parameters"), name, depth)
		}
		// An unchanged parameter already has a type in the forward pass.
		// Avoid rescanning all previous statements for each call in a large block.
		if r.locals != nil && !r.locals.dynamic {
			if v := r.locals.vars[name]; v != nil && v.parameter && strings.HasPrefix(v.typ, "\\") && !strings.ContainsAny(v.typ, "|&") {
				if block := cur.Parent(); block != nil && block.Kind() == "compound_statement" && block.Parent() != nil && isCallable(block.Parent()) {
					return r.idx.BoundType(v.typ[1:])
				}
			}
		}
		effects := r.blockWrites(cur, name, depth)
		if effects.alias != nil {
			return *effects.alias
		}
		if len(effects.fields) > 0 {
			tests = append(tests, refinement{fields: effects.fields})
		}
		for prev := cur.PrevNamedSibling(); prev != nil; prev = prev.PrevNamedSibling() {
			if prev.Kind() == "unset_statement" {
				for j := uint(0); j < prev.NamedChildCount(); j++ {
					if prev.NamedChild(j).Utf8Text(r.src) == name {
						return ""
					}
				}
			}
			if effects.shared != nil && effects.shared.Id() == prev.Id() {
				if effects.call != nil {
					return r.outputType(*effects.call, depth+1)
				}
				if prev.Kind() != "expression_statement" || prev.NamedChild(0).Kind() != "assignment_expression" {
					return ""
				}
				return r.assignmentType(prev.NamedChild(0), name, depth)
			}
			// While typing an unclosed function, tree-sitter can keep
			// the parameters and expression as siblings under ERROR.
			if prev.Kind() == "formal_parameters" && prev.Parent().IsError() {
				return r.parameter(prev, name, depth)
			}
			if prev.Kind() == "comment" && strings.HasPrefix(prev.Utf8Text(r.src), "/**") {
				if raw := index.DocType(prev.Utf8Text(r.src), "@var", name); raw != "" {
					return r.bind(r.scope.DocumentedType(raw), r.class, r.class)
				}
			}
			switch prev.Kind() {
			case "if_statement", "try_statement", "switch_statement", "foreach_statement", "for_statement", "while_statement", "do_statement":
				if !bytes.Contains(r.src[prev.StartByte():prev.EndByte()], []byte(name)) {
					continue
				}
				if prev.Kind() == "foreach_statement" {
					if t, ok := r.foreachOutput(prev, cur, name, depth+1); ok {
						return t
					}
				}
				body := r.src[prev.StartByte():prev.EndByte()]
				if prev.Kind() == "foreach_statement" || bytes.Contains(body, []byte("=")) || possibleArgument(body, name) {
					v := r.branchValue(prev, name, depth+1)
					if v.written {
						if !v.prior || v.typ == "" {
							return v.typ
						}
						tests = append(tests, refinement{alternative: v.typ})
					}
				}
				if prev.Kind() == "if_statement" {
					alt := prev.ChildByFieldName("alternative")
					if alt == nil || alt.Kind() == "else_clause" {
						yes := terminates(prev.ChildByFieldName("body"), r.src)
						no := alt != nil && terminates(alt.ChildByFieldName("body"), r.src)
						if yes != no {
							tests = append(tests, refinement{condition: prev.ChildByFieldName("condition"), truth: no})
						}
					}
				}
			}
			if prev.Kind() != "expression_statement" {
				continue
			}
			assign := prev.NamedChild(0)
			if assign != nil && assign.Kind() == "scoped_call_expression" {
				if method := assign.ChildByFieldName("name"); method != nil && strings.EqualFold(method.Utf8Text(r.src), "assertInstanceOf") {
					scope := assign.ChildByFieldName("scope")
					actual := argumentValue(assign, 1, "$actual", r.src)
					if scope != nil && strings.EqualFold(scope.Utf8Text(r.src), "self") && actual != nil && actual.Utf8Text(r.src) == name && r.knownSubtype(r.class, "PHPUnit\\Framework\\TestCase", 0) {
						if target := index.ClassLiteral(argumentValue(assign, 0, "$expected", r.src), r.src, r.scope); target != "" {
							return target
						}
					}
				}
			}
			if assign != nil && assign.Kind() == "binary_expression" && emptyCheck(assign.ChildByFieldName("left"), name, r.src) {
				if op := assign.ChildByFieldName("operator"); op != nil && op.Kind() == "&&" && staticLocal(prev, name, r.src) {
					assign = assign.ChildByFieldName("right")
				}
			}
			if assign == nil || assign.Kind() != "assignment_expression" && assign.Kind() != "reference_assignment_expression" {
				continue
			}
			left := assign.ChildByFieldName("left")
			if left == nil || left.Utf8Text(r.src) != name {
				continue
			}
			if len(tests) > 0 && strings.HasPrefix(tests[len(tests)-1].alternative, "array<") {
				if rhs := assign.ChildByFieldName("right"); rhs != nil && rhs.Kind() == "array_creation_expression" && rhs.NamedChildCount() == 0 {
					return tests[len(tests)-1].alternative
				}
			}
			return r.assignmentType(assign, name, depth)
		}
	}
	return ""
}

// Infer untyped callback parameters only from a known query or collection receiver
// and the callback's position in the call.
func (r *typeResolver) queryParameter(fn *tree_sitter.Node, depth int) string {
	if fn == nil || depth >= 64 {
		return ""
	}
	if fn.Kind() == "method_declaration" {
		if n := fn.ChildByFieldName("name"); n != nil {
			return r.idx.LaravelParameter(r.class, n.Utf8Text(r.src))
		}
		return ""
	}
	arg := fn.Parent()
	if arg == nil || arg.Kind() != "argument" {
		return ""
	}
	args := arg.Parent()
	if args == nil || args.Kind() != "arguments" {
		return ""
	}
	call := args.Parent()
	if call != nil && call.Kind() == "function_call_expression" {
		name := call.ChildByFieldName("function")
		if name == nil || args.NamedChildCount() != 2 {
			return ""
		}
		raw := name.Utf8Text(r.src)
		key := strings.ToLower(strings.TrimPrefix(raw, "\\"))
		if (key != "array_map" && key != "array_filter") || !r.globalBuiltin(raw, r.idx.FindFunction(r.scope.ResolveFunctionCandidates(raw))) {
			return ""
		}
		slot := uint(0)
		if key == "array_map" {
			slot = 1
		}
		cb := argumentValue(call, 1-slot, "$callback", r.src)
		if cb == nil || cb.Id() != fn.Id() {
			return ""
		}
		items := r.genericArgument(argumentValue(call, slot, "$array", r.src), depth+1)
		if strings.HasPrefix(items, "array<") {
			return index.CollectionElement(items)
		}
		return ""
	}
	if call == nil || call.Kind() != "member_call_expression" && call.Kind() != "nullsafe_member_call_expression" {
		return ""
	}
	method := call.ChildByFieldName("name")
	if method == nil {
		return ""
	}
	var slot uint
	join := false
	switch method.Utf8Text(r.src) {
	case "each", "filter", "map", "flatMap", "reject", "keyBy", "groupBy", "sortBy", "sortByDesc", "first", "last":
		if args.NamedChild(0).Id() != arg.Id() {
			return ""
		}
		return index.CollectionElement(r.expression(call.ChildByFieldName("object"), depth+1))
	case "where", "orWhere":
	case "when", "chunk", "chunkById", "chunkByIdDesc":
		slot = 1
	case "join", "leftJoin":
		slot = 1
		join = true
	case "joinSub", "leftJoinSub":
		slot = 2
		join = true
	default:
		return ""
	}
	if args.NamedChildCount() <= slot || args.NamedChild(slot).Id() != arg.Id() {
		return ""
	}
	q := r.expression(call.ChildByFieldName("object"), depth+1)
	if !index.IsQuery(q) {
		return ""
	}
	if join {
		return index.JoinClause
	}
	if strings.HasPrefix(method.Utf8Text(r.src), "chunk") {
		return r.idx.LaravelResult(q, "get")
	}
	return q
}

// Consider the last direct assignment in each branch. An incomplete if
// cannot establish a new type for the code after it.
// The framework rebinds a macro closure to its actual receiver.
func (r *typeResolver) macroReceiver(node *tree_sitter.Node) string {
	fn := findEnclosingCallable(node)
	if fn == nil || fn.Kind() == "method_declaration" {
		return ""
	}
	arg := fn.Parent()
	if arg == nil || arg.Kind() != "argument" {
		return ""
	}
	args := arg.Parent()
	if args == nil || args.Kind() != "arguments" || args.NamedChildCount() != 2 || args.NamedChild(1).Id() != arg.Id() {
		return ""
	}
	call := args.Parent()
	if call == nil || call.Kind() != "scoped_call_expression" {
		return ""
	}
	name := call.ChildByFieldName("name")
	if name == nil || name.Utf8Text(r.src) != "macro" || !r.idx.IsProvider(r.class) {
		return ""
	}
	return resolveScopeClass(call.ChildByFieldName("scope"), r.src, r.scope, r.class, r.idx)
}

func emptyCheck(n *tree_sitter.Node, name string, src []byte) bool {
	if n == nil {
		return false
	}
	if n.Kind() == "parenthesized_expression" {
		n = n.NamedChild(0)
	}
	return n != nil && n.Utf8Text(src) == "empty("+name+")"
}

func staticLocal(before *tree_sitter.Node, name string, src []byte) bool {
	for s := before.PrevNamedSibling(); s != nil; s = s.PrevNamedSibling() {
		if s.Kind() != "function_static_declaration" {
			continue
		}
		for i := uint(0); i < s.NamedChildCount(); i++ {
			if v := s.NamedChild(i).ChildByFieldName("name"); v != nil && v.Utf8Text(src) == name {
				return true
			}
		}
	}
	return false
}

// Only reuse the very same static cache slot tested and initialized above.
func (r *typeResolver) cachedValue(node *tree_sitter.Node, depth int) string {
	stmt := findAncestorKind(node, "expression_statement")
	if stmt == nil {
		return ""
	}
	name := node.Utf8Text(r.src)
	root := node.NamedChild(0).Utf8Text(r.src)
	for s := stmt.PrevNamedSibling(); s != nil; s = s.PrevNamedSibling() {
		if s.Kind() == "if_statement" && s.ChildByFieldName("alternative") == nil && emptyCheck(s.ChildByFieldName("condition"), name, r.src) && staticLocal(s, root, r.src) {
			body := s.ChildByFieldName("body")
			if body != nil && body.NamedChildCount() == 1 && body.NamedChild(0).Kind() == "expression_statement" {
				a := body.NamedChild(0).NamedChild(0)
				if a != nil && a.Kind() == "assignment_expression" {
					if left := a.ChildByFieldName("left"); left != nil && left.Utf8Text(r.src) == name {
						return r.expression(a.ChildByFieldName("right"), depth)
					}
				}
			}
		}
		if strings.Contains(s.Utf8Text(r.src), root) {
			break
		}
	}
	return ""
}

func foreachValue(n *tree_sitter.Node) *tree_sitter.Node {
	for i := uint(0); i < n.ChildCount(); i++ {
		if n.Child(i).Kind() == "as" {
			target := n.Child(i).NextNamedSibling()
			if target != nil && target.Kind() == "pair" && target.NamedChildCount() > 1 {
				target = target.NamedChild(1)
			}
			if target != nil && target.Kind() == "by_ref" {
				target = target.NamedChild(0)
			}
			return target
		}
	}
	return nil
}

func (r *typeResolver) assignmentType(assign *tree_sitter.Node, name string, depth int) string {
	doc := index.PrecedingPHPDoc(assign.Parent(), r.src)
	raw := index.DocType(doc, "@var", name)
	if fields := strings.Fields(doc); raw == "" && len(fields) == 2 && fields[0] == "@var" {
		raw = fields[1]
	}
	if raw != "" {
		return r.bind(r.scope.DocumentedType(raw), r.class, r.class)
	}
	right := assign.ChildByFieldName("right")
	if right == nil {
		return ""
	}
	display := r.display
	if display != nil {
		r.display = nil
		r.displayCall = right.Id()
	}
	typ := r.genericArgument(right, depth)
	if display != nil {
		r.display = display
		r.displayCall = 0
	}
	if typ == "" && display != nil && right.Kind() == "binary_expression" {
		op := right.ChildByFieldName("operator")
		left := right.ChildByFieldName("left")
		if op != nil && op.Kind() == "+" && left != nil && left.Kind() == "array_creation_expression" {
			return "array"
		}
	}
	if typ == "" && display != nil {
		typ = strings.TrimPrefix(r.display.valueType(right, newLocals(nil), 0), "\\")
	}
	return typ
}
