package analysis

import (
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// InlayHints computes local type and parameter name hints for positional arguments in rng.
func InlayHints(v document.View, idx *index.Index, rng lsp.Range) []lsp.InlayHint {
	hints := make([]lsp.InlayHint, 0)
	if v.Root == nil || idx == nil {
		return hints
	}

	startOff := uint(v.Lines.OffsetFromPosition(rng.Start, v.Encoding))
	endOff := uint(v.Lines.OffsetFromPosition(rng.End, v.Encoding))
	if endOff < startOff {
		return hints
	}

	var walk func(n *tree_sitter.Node)
	walk = func(n *tree_sitter.Node) {
		if n.EndByte() < startOff || n.StartByte() > endOff {
			return
		}
		if n.IsError() || n.IsMissing() {
			return
		}

		switch n.Kind() {
		case "assignment_expression":
			left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if left != nil && left.Kind() == "variable_name" && right != nil && left.EndByte() >= startOff && left.EndByte() <= endOff {
				switch right.Kind() {
				case "function_call_expression", "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression", "member_access_expression", "nullsafe_member_access_expression", "subscript_expression", "conditional_expression", "match_expression":
					emitTypeHint(left, v, idx, &hints)
				}
			}
		case "foreach_statement":
			if target := foreachValue(n); target != nil && target.Kind() == "variable_name" && target.EndByte() >= startOff && target.EndByte() <= endOff {
				emitTypeHint(target, v, idx, &hints)
			}
		case "function_call_expression", "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression", "object_creation_expression":
			emitCallHints(n, v, idx, &hints, startOff, endOff)
		}

		for i := uint(0); i < n.NamedChildCount(); i++ {
			if c := n.NamedChild(i); c != nil {
				walk(c)
			}
		}
	}
	walk(v.Root)
	return hints
}

func emitCallHints(call *tree_sitter.Node, v document.View, idx *index.Index, out *[]lsp.InlayHint, startOff, endOff uint) {
	args := call.ChildByFieldName("arguments")
	if args == nil || args.NamedChildCount() == 0 {
		return
	}

	sc := index.ParseFileScope(v.Root, v.Src, call.StartByte())
	enclosingClass := enclosingClassFQN(call, v.Src, sc)
	sym := resolveCallSymbol(call, v.Src, sc, enclosingClass, idx)
	if sym == nil || len(sym.Params) == 0 {
		return
	}

	slot := 0
	for i := uint(0); i < args.NamedChildCount() && slot < len(sym.Params); i++ {
		arg := args.NamedChild(i)
		if arg.Kind() == "comment" {
			continue
		}
		if arg.Kind() != "argument" || arg.NamedChildCount() == 0 || arg.ChildByFieldName("name") != nil {
			break
		}
		expr := arg.NamedChild(arg.NamedChildCount() - 1)
		if expr.Kind() == "variadic_unpacking" {
			break
		}
		param := sym.Params[slot]
		slot++
		if arg.StartByte() < startOff || arg.StartByte() >= endOff || param.Name == "" {
			continue
		}
		// Property names are often already visible at the call site. For a
		// single nested call, leave the outer name in signature help.
		switch expr.Kind() {
		case "variable_name":
			if strings.EqualFold(strings.TrimPrefix(expr.Utf8Text(v.Src), "$"), param.Name) {
				continue
			}
		case "member_access_expression", "nullsafe_member_access_expression", "scoped_property_access_expression":
			if name := expr.ChildByFieldName("name"); name != nil && strings.EqualFold(strings.TrimPrefix(name.Utf8Text(v.Src), "$"), param.Name) {
				continue
			}
		case "object_creation_expression", "function_call_expression", "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression", "subscript_expression":
			if len(sym.Params) == 1 {
				continue
			}
		}
		pos := v.Lines.PositionFromOffset(int(arg.StartByte()), v.Encoding)
		*out = append(*out, lsp.InlayHint{
			Position:     pos,
			Label:        param.Name + ":",
			Tooltip:      &lsp.MarkupContent{Kind: lsp.MarkupMarkdown, Value: codeLabel(param.Label) + " · phplsp"},
			Kind:         lsp.InlayHintParameter,
			PaddingRight: true,
		})
	}
}

func resolveCallSymbol(call *tree_sitter.Node, src []byte, sc *index.FileScope, enclosingClass string, idx *index.Index) *index.Symbol {
	switch call.Kind() {
	case "function_call_expression":
		fn := call.ChildByFieldName("function")
		if fn == nil {
			return nil
		}
		return idx.FindFunction(sc.ResolveFunctionCandidates(fn.Utf8Text(src)))
	case "member_call_expression", "nullsafe_member_call_expression":
		obj := call.ChildByFieldName("object")
		name := call.ChildByFieldName("name")
		if obj == nil || name == nil {
			return nil
		}
		cls := inferExprClass(obj, src, sc, enclosingClass, idx)
		if cls == "" {
			return nil
		}
		return idx.FindMethodFrom(cls, name.Utf8Text(src), enclosingClass)
	case "scoped_call_expression":
		scope := call.ChildByFieldName("scope")
		name := call.ChildByFieldName("name")
		if scope == nil || name == nil {
			return nil
		}
		cls := resolveScopeClass(scope, src, sc, enclosingClass, idx)
		if cls == "" {
			return nil
		}
		return idx.FindMethodFrom(cls, name.Utf8Text(src), enclosingClass)
	case "object_creation_expression":
		for i := uint(0); i < call.NamedChildCount(); i++ {
			c := call.NamedChild(i)
			if c != nil && (c.Kind() == "name" || c.Kind() == "qualified_name") {
				return idx.FindMethod(sc.ResolveClass(c.Utf8Text(src)), "__construct")
			}
		}
	}
	return nil
}

func variableType(v document.View, idx *index.Index, variable *tree_sitter.Node) string {
	if variable == nil || variable.Parent() == nil {
		return ""
	}
	parent := variable.Parent()
	switch parent.Kind() {
	case "property_element", "scoped_property_access_expression":
		return ""
	}
	sc := index.ParseFileScope(v.Root, v.Src, variable.StartByte())
	class := enclosingClassFQN(variable, v.Src, sc)
	r := typeResolver{src: v.Src, scope: sc, class: class, idx: idx, remaining: 256, display: &flowCheck{v: v, idx: idx, scope: sc, class: class}}
	if parent.Kind() == "assignment_expression" && fieldEqual(parent, "left", variable) {
		return r.assignmentType(parent, variable.Utf8Text(v.Src), 0)
	}
	return r.expression(variable, 0)
}

var namespacePart = regexp.MustCompile("[\\pL_][\\pL_0-9]*\\\\")

func emitTypeHint(variable *tree_sitter.Node, v document.View, idx *index.Index, out *[]lsp.InlayHint) {
	typ := variableType(v, idx, variable)
	if typ == "" || typ == "mixed" || typ == "void" || typ == "null" {
		return
	}
	label := namespacePart.ReplaceAllString(typ, "")
	if len(label) > 80 {
		return
	}
	*out = append(*out, lsp.InlayHint{Position: v.Lines.PositionFromOffset(int(variable.EndByte()), v.Encoding), Kind: lsp.InlayHintType, Label: ": " + label, Tooltip: &lsp.MarkupContent{Kind: lsp.MarkupMarkdown, Value: codeLabel(typ) + " · phplsp"}})
}
