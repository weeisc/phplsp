package analysis

import (
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/weeisc/phplsp/internal/index"
)

var templateToken = regexp.MustCompile(`\$[\pL_][\pL_0-9]*`)

type typeBindings map[string]string

func (b typeBindings) substitute(pattern string) string {
	if !strings.Contains(pattern, "$") {
		return pattern
	}
	remaining := 2048 - len(pattern)
	result := templateToken.ReplaceAllStringFunc(pattern, func(key string) string {
		v := b[key]
		if v == "" {
			remaining = -1
		}
		remaining -= len(v)
		if remaining < 0 {
			return ""
		}
		return v
	})
	if remaining < 0 {
		return ""
	}
	return result
}

func (r *typeResolver) match(b typeBindings, pattern, actual string) bool {
	if actual == "" {
		return false
	}
	if strings.HasPrefix(pattern, "$") && !index.CompositeType(pattern) {
		if old := b[pattern]; old != "" && old != actual {
			return false
		}
		b[pattern] = actual
		return true
	}
	base, args := index.GenericParts(pattern)
	if base == "class-string" && len(args) == 1 {
		if cls, ok := strings.CutSuffix(actual, "::class"); ok {
			return r.match(b, args[0], cls)
		}
	}
	if base == "iterable" && len(args) == 1 {
		return r.match(b, args[0], index.IterableElement(actual))
	}
	if base == "array" && len(args) == 1 && strings.HasPrefix(actual, "array{") {
		return r.match(b, args[0], index.CollectionElement(actual))
	}
	name, values := index.GenericParts(actual)
	// A concrete subclass can bind a generic argument through @extends or @implements.
	if len(args) > 0 && !strings.EqualFold(base, name) && base != "array" && base != "class-string" {
		target := r.idx.FindType(base)
		if target == nil || len(target.Templates) != len(args) {
			return false
		}
		inherited := r.receiverBindings(actual, base, 0)
		for i, param := range target.Templates {
			if !r.match(b, args[i], inherited["$"+param.Name]) {
				return false
			}
		}
		return true
	}
	if !strings.EqualFold(base, name) || len(args) != len(values) {
		return false
	}
	for i, p := range args {
		if !r.match(b, p, values[i]) {
			return false
		}
	}
	return true
}

func (r *typeResolver) validBindings(b typeBindings, templates []index.Template) bool {
	for _, t := range templates {
		if t.Bound == "" {
			continue
		}
		for _, typ := range index.SplitType(b["$"+t.Name], '|') {
			actual, _, _ := strings.Cut(typ, "<")
			if actual != "" && (index.ValueAtom(actual) || !mayDerive(r.idx, actual, t.Bound, map[string]bool{})) {
				return false
			}
		}
	}
	return true
}

// Resolve in the declaring class's scope, including renamed parameters
// across @extends and @implements edges.
func (r *typeResolver) receiverBindings(receiver, owner string, depth int) typeBindings {
	if depth > 10 || r.remaining <= 0 || index.CompositeType(receiver) {
		return nil
	}
	r.remaining--
	base, args := index.GenericParts(receiver)
	t := r.idx.FindType(base)
	if t == nil {
		return nil
	}
	b := typeBindings{}
	if len(t.Templates) == len(args) {
		for i, param := range t.Templates {
			b["$"+param.Name] = args[i]
		}
	}
	if !r.validBindings(b, t.Templates) {
		return nil
	}
	if strings.EqualFold(t.FQN, owner) {
		return b
	}
	plainParent := t.Parent
	for _, parent := range t.GenericBases {
		if name, _, _ := strings.Cut(parent, "<"); strings.EqualFold(name, t.Parent) {
			plainParent = ""
		}
		if p := b.substitute(parent); p != "" {
			if values := r.receiverBindings(p, owner, depth+1); values != nil {
				return values
			}
		}
	}
	// A subclass need not repeat the concrete parent's own @extends mapping.
	if plainParent != "" {
		return r.receiverBindings(plainParent, owner, depth+1)
	}
	return nil
}

func (r *typeResolver) genericArgument(arg *tree_sitter.Node, depth int) string {
	if arg == nil || depth >= 64 || r.remaining <= 0 {
		return ""
	}
	if arg.Kind() != "array_creation_expression" {
		return r.expression(arg, depth+1)
	}
	if arg.NamedChildCount() > 16 {
		return ""
	}
	var item string
	var fields []index.ShapeField
	for i := uint(0); i < arg.NamedChildCount(); i++ {
		element := arg.NamedChild(i)
		if element.Kind() == "comment" {
			continue
		}
		if element.Kind() != "array_element_initializer" {
			return ""
		}
		v := expressionChild(element)
		got := r.genericArgument(v, depth+1)
		if element.NamedChildCount() == 2 {
			if key := r.singleKey(element.NamedChild(0)); key != "" {
				if v != nil && v.Kind() == "array_creation_expression" && v.NamedChildCount() == 0 {
					got = "array"
				} else if got == "" {
					got = "mixed"
				}
				fields = append(fields, index.ShapeField{Key: key, Type: got})
			}
		}
		if got == "" {
			return ""
		}
		if item == "" {
			item = got
		} else if item != got {
			item = index.MergeTypes(item, got)
			if item == "" || len(item) > 2048 {
				return ""
			}
		}
	}
	if len(fields) > 0 && len(fields) == int(arg.NamedChildCount()) {
		return index.ShapeType(fields)
	}
	if item == "" {
		return ""
	}
	return "array<" + item + ">"
}

func (r *typeResolver) bindCall(b typeBindings, sym *index.Symbol, call *tree_sitter.Node, depth int) bool {
	g := sym.Generic
	for _, t := range g.Templates {
		delete(b, "$"+t.Name)
	}
	for i, p := range g.Params {
		if !strings.Contains(p, "$") {
			continue
		}
		if i >= len(sym.Params) {
			return false
		}
		arg := argumentValue(call, uint(i), "$"+sym.Params[i].Name, r.src)
		if arg == nil {
			continue
		}
		if !r.match(b, p, r.genericArgument(arg, depth+1)) {
			return false
		}
	}
	return r.validBindings(b, g.Templates)
}

func (r *typeResolver) specializedResult(sym *index.Symbol, receiver string, call *tree_sitter.Node, depth int) string {
	result := r.callResult(sym, receiver, call, depth)
	if result == "" && sym != nil && r.displayCall == call.Id() && sym.NativeType == "" {
		if raw := index.DocType(sym.Doc, "@return", ""); index.ValueAtom(raw) {
			return raw
		}
	}
	if result != "" && sym != nil && r.displayCall == call.Id() && !strings.HasSuffix(result, "|null") {
		raw := index.DocType(sym.Doc, "@return", "")
		if strings.Contains(sym.NativeType, "|null") || strings.HasPrefix(sym.NativeType, "null|") || strings.HasPrefix(raw, "?") || strings.HasSuffix(raw, "|null") || strings.HasPrefix(raw, "null|") {
			return result + "|null"
		}
	}
	return result
}

func (r *typeResolver) callResult(sym *index.Symbol, receiver string, call *tree_sitter.Node, depth int) string {
	if sym == nil || sym.Generic == nil {
		return r.result(sym, receiver)
	}
	b := typeBindings{}
	if receiver != "" {
		if values := r.receiverBindings(receiver, sym.Container, 0); values != nil {
			b = values
		}
	}
	if r.bindCall(b, sym, call, depth) {
		result := b.substitute(sym.Generic.Result)
		if result != "" && r.matchesNative(result, sym) {
			return result
		}
	}
	return r.result(sym, receiver)
}

func (r *typeResolver) matchesNative(result string, sym *index.Symbol) bool {
	native := strings.TrimSuffix(strings.TrimPrefix(sym.NativeType, "null|"), "|null")
	base, _, _ := strings.Cut(result, "<")
	switch native {
	case "", "mixed":
		return true
	case "object":
		return base != "array" && base != "iterable" && base != "class-string"
	case "array":
		return base == "array" || strings.HasPrefix(result, "array{")
	case "iterable":
		return index.IterableElement(result) != ""
	case "self", "static":
		return strings.EqualFold(base, sym.Container)
	}
	return strings.HasPrefix(native, "\\") && !strings.ContainsAny(native, "|&") && base != "array" && mayDerive(r.idx, base, native[1:], map[string]bool{})
}

func (r *typeResolver) constructed(class string, call *tree_sitter.Node, depth int) string {
	if call.NamedChildCount() < 2 {
		return class
	}
	if index.IsCollection(class) {
		if elem := index.IterableElement(r.genericArgument(argumentValue(call, 0, "$items", r.src), depth+1)); elem != "" {
			return class + "<" + elem + ">"
		}
	}
	t := r.idx.FindType(class)
	if t == nil || len(t.Templates) == 0 {
		return class
	}
	ctor := t.Methods["__construct"]
	b := typeBindings{}
	if ctor == nil || ctor.Generic == nil || !r.bindCall(b, ctor, call, depth) || !r.validBindings(b, t.Templates) {
		return class
	}
	args := make([]string, len(t.Templates))
	for i, param := range t.Templates {
		args[i] = b["$"+param.Name]
		if args[i] == "" {
			return class
		}
	}
	return class + "<" + strings.Join(args, ",") + ">"
}
