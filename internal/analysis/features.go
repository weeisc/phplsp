package analysis

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Definition resolves the target definition location(s) for the symbol under pos.
func Definition(v document.View, idx *index.Index, pos lsp.Position) []lsp.Location {
	sym, localLoc := resolveAtPosition(v, idx, pos)
	if localLoc != nil {
		return []lsp.Location{*localLoc}
	}
	if sym != nil && len(sym.Definitions) > 0 {
		return sym.Definitions
	}
	if sym == nil || sym.URI == "" {
		return nil
	}
	return []lsp.Location{{URI: sym.URI, Range: sym.SelectionRange}}
}

// Hover returns a Markdown hover card for the symbol under pos.
func Hover(v document.View, idx *index.Index, pos lsp.Position) *lsp.Hover {
	sym, _ := resolveAtPosition(v, idx, pos)
	if sym == nil {
		if v.Root == nil || idx == nil {
			return nil
		}
		off := uint(v.Lines.OffsetFromPosition(pos, v.Encoding))
		variable := findAncestorKind(nodeAtOffset(v.Root, off), "variable_name")
		typ := variableType(v, idx, variable)
		if typ == "" {
			return nil
		}
		sym = &index.Symbol{Detail: typ + " " + variable.Utf8Text(v.Src)}
	}
	var b strings.Builder
	help := describeSymbol(sym)
	node := nodeAtOffset(v.Root, uint(v.Lines.OffsetFromPosition(pos, v.Encoding)))
	if sym.Container != "" {
		owner := sym.Container[strings.LastIndex(sym.Container, "\\")+1:]
		if sym.Kind == lsp.SymbolMethod && node != nil && node.Parent() != nil && node.Parent().Kind() == "scoped_call_expression" {
			if scope := node.Parent().ChildByFieldName("scope"); scope != nil && scope.Kind() == "name" {
				name := scope.Utf8Text(v.Src)
				if !strings.EqualFold(name, owner) {
					owner = name + " → " + owner
				}
			}
		}
		b.WriteString("**" + owner + "** · ")
	}
	b.WriteString("*phplsp*\n\n```php\n")
	b.WriteString(help.hoverSignature(sym, idx))
	b.WriteString("\n```")
	if sym.Generic != nil {
		if node != nil && node.Parent() != nil && node.Parent().ChildByFieldName("arguments") != nil {
			call := node.Parent()
			sc := index.ParseFileScope(v.Root, v.Src, call.StartByte())
			r := typeResolver{src: v.Src, scope: sc, class: enclosingClassFQN(call, v.Src, sc), idx: idx, remaining: 256, displayCall: call.Id()}
			if result := r.expression(call, 0); result != "" && result != sym.ObjectType {
				b.WriteString("\n\n→ " + "`" + result + "`")
			}
		}
	}
	if doc := help.documentation(true); doc != nil {
		b.WriteString("\n\n---\n\n" + doc.Value)
	}
	if source := hoverSource(sym, idx); source != "" {
		b.WriteString("\n\n" + source)
	}
	return &lsp.Hover{
		Contents: lsp.MarkupContent{
			Kind:  lsp.MarkupMarkdown,
			Value: b.String(),
		},
	}
}

func resolveAtPosition(v document.View, idx *index.Index, pos lsp.Position) (*index.Symbol, *lsp.Location) {
	if v.Root == nil || idx == nil {
		return nil, nil
	}
	off := v.Lines.OffsetFromPosition(pos, v.Encoding)
	node := nodeAtOffset(v.Root, uint(off))
	if node == nil {
		return nil, nil
	}

	sc := index.ParseFileScope(v.Root, v.Src, uint(off))
	enclosingClass := enclosingClassFQN(node, v.Src, sc)

	if node.Kind() == "comment" {
		return docTarget(node, v.Src, off, sc, enclosingClass, idx), nil
	}
	if base, key := keySite(node, uint(off)); key != nil {
		want := literalKey(key, v.Src)
		for _, f := range index.CommonFields(inferExprClass(base, v.Src, sc, enclosingClass, idx)) {
			if f.Key == want {
				label := f.Key
				if f.Optional {
					label += "?"
				}
				return &index.Symbol{Detail: label + ": " + f.Type, Virtual: true}, nil
			}
		}
	}

	if class, method := routeAction(node, v.Src, sc, idx, uint(off)); class != "" {
		if method == "" {
			return nil, nil
		}
		if method == "::class" {
			if ts := idx.FindType(class); ts != nil {
				return &ts.Symbol, nil
			}
		}
		if m := idx.FindMethod(class, method); m != nil && m.Visibility == "public" {
			return m, nil
		}
		return nil, nil
	}

	// 1. Inside a `use` import declaration -> jump to imported class/function/const.
	if useTarget := resolveUseImportTarget(node, v.Src, idx); useTarget != nil {
		return useTarget, nil
	}

	// A property name includes the '$' token, including on static access.
	if p := node.Parent(); p != nil && p.Kind() == "variable_name" {
		node = p
	}
	if parent := node.Parent(); parent != nil {
		raw := node.Utf8Text(v.Src)
		switch parent.Kind() {
		case "method_declaration":
			if fieldEqual(parent, "name", node) {
				return idx.FindMethod(enclosingClass, raw), nil
			}
		case "function_definition":
			if fieldEqual(parent, "name", node) {
				return idx.FindFunction([]string{sc.Namespace + "\\" + raw}), nil
			}
		case "property_element", "property_promotion_parameter":
			if fieldEqual(parent, "name", node) {
				return idx.FindProperty(enclosingClass, raw), nil
			}
		case "const_element", "enum_case":
			if first := parent.NamedChild(0); first != nil && first.Id() == node.Id() {
				if enclosingClass != "" {
					return idx.FindClassConst(enclosingClass, raw), nil
				}
				return idx.FindConst([]string{sc.Namespace + "\\" + raw}), nil
			}
		}
	}

	// 2. Member call/access: $obj->foo() / $obj->bar / $this->foo
	if parent := node.Parent(); parent != nil {
		switch parent.Kind() {
		case "member_call_expression", "nullsafe_member_call_expression":
			if fieldEqual(parent, "name", node) {
				if cls := inferExprClass(parent.ChildByFieldName("object"), v.Src, sc, enclosingClass, idx); cls != "" {
					if sym := idx.FindMethodFrom(cls, node.Utf8Text(v.Src), enclosingClass); sym != nil {
						return sym, nil
					}
				}
				return nil, nil
			}
		case "member_access_expression", "nullsafe_member_access_expression":
			if fieldEqual(parent, "name", node) {
				if cls := inferExprClass(parent.ChildByFieldName("object"), v.Src, sc, enclosingClass, idx); cls != "" {
					if sym := idx.FindPropertyFrom(cls, node.Utf8Text(v.Src), enclosingClass); sym != nil {
						return sym, nil
					}
				}
				return nil, nil
			}
		case "scoped_call_expression":
			if fieldEqual(parent, "name", node) {
				if cls := resolveScopeClass(parent.ChildByFieldName("scope"), v.Src, sc, enclosingClass, idx); cls != "" {
					if sym := idx.FindMethodFrom(cls, node.Utf8Text(v.Src), enclosingClass); sym != nil {
						return sym, nil
					}
				}
				return nil, nil
			}
		case "class_constant_access_expression":
			if parent.NamedChildCount() >= 2 && parent.NamedChild(1).Id() == node.Id() {
				if cls := resolveScopeClass(parent.NamedChild(0), v.Src, sc, enclosingClass, idx); cls != "" {
					name := node.Utf8Text(v.Src)
					if strings.EqualFold(name, "class") {
						if routeCall(parent.Parent(), v.Src, sc) != nil {
							if invoke := idx.FindMethod(cls, "__invoke"); invoke != nil && invoke.Visibility == "public" {
								return invoke, nil
							}
						}
						if ts := idx.FindType(cls); ts != nil {
							return &ts.Symbol, nil
						}
					}
					if sym := idx.FindClassConst(cls, name); sym != nil {
						return sym, nil
					}
				}
				return nil, nil
			}
		case "scoped_property_access_expression":
			if fieldEqual(parent, "name", node) || node.Kind() == "variable_name" {
				if cls := resolveScopeClass(parent.ChildByFieldName("scope"), v.Src, sc, enclosingClass, idx); cls != "" {
					if sym := idx.FindPropertyFrom(cls, node.Utf8Text(v.Src), enclosingClass); sym != nil {
						return sym, nil
					}
				}
				return nil, nil
			}
		case "function_call_expression":
			if fieldEqual(parent, "function", node) {
				if sym := idx.FindFunction(sc.ResolveFunctionCandidates(node.Utf8Text(v.Src))); sym != nil {
					return sym, nil
				}
				return nil, nil
			}
		}

		// Handle qualified name inside function_call_expression: \App\foo()
		if parent.Kind() == "qualified_name" {
			if gp := parent.Parent(); gp != nil && gp.Kind() == "function_call_expression" && fieldEqual(gp, "function", parent) {
				if sym := idx.FindFunction(sc.ResolveFunctionCandidates(parent.Utf8Text(v.Src))); sym != nil {
					return sym, nil
				}
				return nil, nil
			}
			if nameUseKind(parent) == "const" {
				return idx.FindConst(sc.ResolveConstCandidates(parent.Utf8Text(v.Src))), nil
			}
			// Class/interface/trait/enum qualified name reference.
			if ts := idx.FindType(sc.ResolveClass(parent.Utf8Text(v.Src))); ts != nil {
				return &ts.Symbol, nil
			}
		}
	}

	// 3. Local variable or parameter inside enclosing function/method.
	if varNode := findAncestorKind(node, "variable_name"); varNode != nil {
		varName := varNode.Utf8Text(v.Src)
		if varName == "$this" && enclosingClass != "" {
			if ts := idx.FindType(enclosingClass); ts != nil {
				return &ts.Symbol, nil
			}
		}
		if loc := findLocalVarDefinition(varNode, varName, v); loc != nil {
			if enclosingClass != "" {
				if field := idx.FindProperty(enclosingClass, varName); field != nil && field.IsPromoted && field.SelectionRange == loc.Range && document.NormalizeURI(field.URI) == document.NormalizeURI(v.URI) {
					return field, nil
				}
			}
			return nil, loc
		}
	}

	// 4. Plain class / type / global constant reference.
	if node.Kind() == "name" {
		raw := node.Utf8Text(v.Src)
		if strings.EqualFold(raw, "self") || strings.EqualFold(raw, "static") {
			if ts := idx.FindType(enclosingClass); ts != nil {
				return &ts.Symbol, nil
			}
		}
		if strings.EqualFold(raw, "parent") && enclosingClass != "" {
			if ts := idx.FindType(enclosingClass); ts != nil && ts.Parent != "" {
				if p := idx.FindType(ts.Parent); p != nil {
					return &p.Symbol, nil
				}
			}
		}
		if nameUseKind(node) == "const" {
			if sym := idx.FindConst(sc.ResolveConstCandidates(raw)); sym != nil {
				return sym, nil
			}
		}
		if ts := idx.FindType(sc.ResolveClass(raw)); ts != nil {
			return &ts.Symbol, nil
		}
		if sym := idx.FindConst(sc.ResolveConstCandidates(raw)); sym != nil {
			return sym, nil
		}
	}

	return nil, nil
}

func resolveUseImportTarget(node *tree_sitter.Node, src []byte, idx *index.Index) *index.Symbol {
	clause := findAncestorKind(node, "namespace_use_clause")
	if clause == nil {
		return nil
	}
	decl := findAncestorKind(clause, "namespace_use_declaration")
	if decl == nil {
		return nil
	}
	prefix := ""
	for i := uint(0); i < decl.NamedChildCount(); i++ {
		if c := decl.NamedChild(i); c.Kind() == "namespace_name" {
			prefix = strings.Trim(c.Utf8Text(src), `\`)
		}
	}
	if clause.NamedChildCount() == 0 {
		return nil
	}
	raw := strings.Trim(clause.NamedChild(0).Utf8Text(src), `\`)
	fqn := raw
	if prefix != "" {
		fqn = prefix + `\` + raw
	}
	switch index.ImportKind(decl, clause) {
	case "function":
		return idx.FindFunction([]string{fqn})
	case "const":
		return idx.FindConst([]string{fqn})
	default:
		if ts := idx.FindType(fqn); ts != nil {
			return &ts.Symbol
		}
	}
	return nil
}

func resolveScopeClass(scope *tree_sitter.Node, src []byte, sc *index.FileScope, enclosingClass string, idx *index.Index) string {
	if scope == nil {
		return ""
	}
	if scope.Kind() == "variable_name" {
		r := typeResolver{src: src, scope: sc, class: enclosingClass, idx: idx, remaining: 256}
		return r.staticVariable(scope, 0)
	}
	if scope.Kind() == "scoped_property_access_expression" {
		owner := scope.ChildByFieldName("scope")
		name := scope.ChildByFieldName("name")
		if owner != nil && name != nil {
			cls := resolveStaticTargetClass(owner.Utf8Text(src), sc, enclosingClass, idx)
			if p := idx.FindPropertyFrom(cls, name.Utf8Text(src), enclosingClass); p != nil {
				return p.ClassString
			}
		}
		return ""
	}
	return resolveStaticTargetClass(strings.TrimSpace(scope.Utf8Text(src)), sc, enclosingClass, idx)
}

func findLocalVarDefinition(from *tree_sitter.Node, varName string, v document.View) *lsp.Location {
	fn := variableScope(from, varName, v.Src)
	if fn == nil {
		if assign := findFirstVarAssignment(v.Root, varName, v.Src); assign != nil {
			return &lsp.Location{URI: v.URI, Range: v.Lines.RangeFromNode(assign, v.Encoding)}
		}
		return nil
	}
	if params := fn.ChildByFieldName("parameters"); params != nil {
		for i := uint(0); i < params.NamedChildCount(); i++ {
			p := params.NamedChild(i)
			if p == nil {
				continue
			}
			if pn := p.ChildByFieldName("name"); pn != nil && pn.Utf8Text(v.Src) == varName {
				return &lsp.Location{URI: v.URI, Range: v.Lines.RangeFromNode(pn, v.Encoding)}
			}
		}
	}
	if body := fn.ChildByFieldName("body"); body != nil {
		if assign := findFirstVarAssignment(body, varName, v.Src); assign != nil {
			return &lsp.Location{URI: v.URI, Range: v.Lines.RangeFromNode(assign, v.Encoding)}
		}
	}
	return nil
}

func findFirstVarAssignment(n *tree_sitter.Node, varName string, src []byte) *tree_sitter.Node {
	if isCallable(n) {
		return nil
	}
	if n.Kind() == "catch_clause" {
		if name := n.ChildByFieldName("name"); name != nil && name.Utf8Text(src) == varName {
			return name
		}
	}
	if n.Kind() == "foreach_statement" {
		for i := uint(0); i < n.ChildCount(); i++ {
			if n.Child(i).Kind() == "as" {
				if target := n.Child(i).NextNamedSibling(); target != nil {
					if found := loopVariable(target, varName, src); found != nil {
						return found
					}
				}
				break
			}
		}
	}
	if n.Kind() == "assignment_expression" {
		if left := n.ChildByFieldName("left"); left != nil && left.Kind() == "variable_name" && left.Utf8Text(src) == varName {
			return left
		}
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil {
			if found := findFirstVarAssignment(c, varName, src); found != nil {
				return found
			}
		}
	}
	return nil
}

func loopVariable(n *tree_sitter.Node, name string, src []byte) *tree_sitter.Node {
	switch n.Kind() {
	case "variable_name":
		if n.Utf8Text(src) == name {
			return n
		}
	case "pair", "by_ref", "list_literal":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			if found := loopVariable(n.NamedChild(i), name, src); found != nil {
				return found
			}
		}
	}
	return nil
}

func enclosingClassFQN(n *tree_sitter.Node, src []byte, sc *index.FileScope) string {
	for cur := n; cur != nil; cur = cur.Parent() {
		switch cur.Kind() {
		case "anonymous_class":
			if base := findFirstNamedChild(cur, "base_clause"); base != nil && base.NamedChildCount() > 0 {
				return index.AnonymousScope + sc.ResolveClass(base.NamedChild(0).Utf8Text(src))
			}
			return ""
		case "class_declaration", "interface_declaration", "trait_declaration", "enum_declaration":
			if nn := cur.ChildByFieldName("name"); nn != nil {
				name := nn.Utf8Text(src)
				if sc.Namespace != "" {
					return sc.Namespace + `\` + name
				}
				return name
			}
		}
	}
	return ""
}

func isCallable(n *tree_sitter.Node) bool {
	switch n.Kind() {
	case "method_declaration", "function_definition", "anonymous_function", "anonymous_function_creation_expression", "arrow_function":
		return true
	}
	return false
}

func findEnclosingCallable(n *tree_sitter.Node) *tree_sitter.Node {
	for cur := n; cur != nil; cur = cur.Parent() {
		if isCallable(cur) {
			return cur
		}
	}
	return nil
}

func findAncestorKind(n *tree_sitter.Node, kind string) *tree_sitter.Node {
	for cur := n; cur != nil; cur = cur.Parent() {
		if cur.Kind() == kind {
			return cur
		}
	}
	return nil
}

func fieldEqual(parent *tree_sitter.Node, field string, target *tree_sitter.Node) bool {
	f := parent.ChildByFieldName(field)
	return f != nil && f.Id() == target.Id()
}

func nodeAtOffset(root *tree_sitter.Node, off uint) *tree_sitter.Node {
	if root == nil {
		return nil
	}
	n := root.NamedDescendantForByteRange(off, off)
	if n == nil {
		return nil
	}
	// If cursor sits right at the end of a name/variable (e.g. "User|->"), nudge 1 byte left.
	if off > 0 && n.Kind() != "name" && n.Kind() != "variable_name" {
		if prev := root.NamedDescendantForByteRange(off-1, off-1); prev != nil && (prev.Kind() == "name" || prev.Kind() == "variable_name") {
			return prev
		}
	}
	return n
}

// Only follow a foreach class variable when every element is a class literal.
func loopClassTarget(node *tree_sitter.Node, src []byte, sc *index.FileScope) string {
	name := node.Utf8Text(src)
	for cur := node; cur != nil; cur = cur.Parent() {
		if isCallable(cur) && !capturesVariable(cur, name, src) {
			break
		}
		if cur.Kind() == "foreach_statement" {
			list, target := cur.NamedChild(0), cur.NamedChild(1)
			if target == nil || target.Kind() != "variable_name" || target.Utf8Text(src) != name {
				continue
			}
			if list == nil || list.Kind() != "array_creation_expression" {
				return ""
			}
			var classes []string
			for i := uint(0); i < list.NamedChildCount(); i++ {
				el := list.NamedChild(i)
				if el.Kind() == "comment" {
					continue
				}
				if el.Kind() != "array_element_initializer" || el.NamedChildCount() != 1 {
					return ""
				}
				cls := index.ClassLiteral(el.NamedChild(0), src, sc)
				if cls == "" {
					return ""
				}
				classes = append(classes, cls)
			}
			return index.MergeTypes(classes...)
		}
		for prev := cur.PrevNamedSibling(); prev != nil; prev = prev.PrevNamedSibling() {
			if prev.Kind() == "expression_statement" {
				if a := prev.NamedChild(0); a != nil && a.Kind() == "assignment_expression" {
					if left := a.ChildByFieldName("left"); left != nil && left.Utf8Text(src) == name {
						return ""
					}
				}
			}
		}
	}
	return ""
}
