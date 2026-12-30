package index

import (
	"bytes"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Keep only type evidence for direct external calls, never source text or AST
// nodes. An empty argument is significant: another caller may pass anything.
type argumentHint struct{ Class, Property, Cache string }

func (f *fileSymbols) collectArguments(root *tree_sitter.Node, src []byte, sc *FileScope) {
	// Multiple namespace blocks need distinct imports.
	multiple := bytes.Count(src, []byte("namespace ")) > 1 || sc.Namespace == "" && bytes.Contains(src, []byte("namespace "))
	canCache := bytes.Contains(src, []byte("::remember("))
	for _, op := range []string{"::", ")->"} {
		for start := 0; start < len(src); {
			off := bytes.Index(src[start:], []byte(op))
			if off < 0 {
				break
			}
			start += off + len(op)
			if start == len(src) || src[start] == '$' {
				continue
			}
			call := root.NamedDescendantForByteRange(uint(start-2), uint(start))
			if call == nil {
				continue
			}
			if multiple {
				sc = ParseFileScope(root, src, call.StartByte())
			}
			var class string
			switch call.Kind() {
			case "scoped_call_expression":
				scope := call.ChildByFieldName("scope")
				if scope == nil || scope.Kind() != "name" && scope.Kind() != "qualified_name" {
					continue
				}
				class = sc.ResolveClass(scope.Utf8Text(src))
			case "member_call_expression":
				obj := call.ChildByFieldName("object")
				if obj == nil || obj.Kind() != "parenthesized_expression" || obj.NamedChildCount() != 1 || obj.NamedChild(0).Kind() != "object_creation_expression" {
					continue
				}
				class = factoryType(obj.NamedChild(0), src, sc)
			default:
				continue
			}
			name, args := call.ChildByFieldName("name"), call.ChildByFieldName("arguments")
			if class == "" || name == nil || name.Kind() != "name" || args == nil {
				continue
			}
			key := strings.ToLower(class + "::" + name.Utf8Text(src))
			if f.Calls == nil {
				f.Calls = map[string][][]argumentHint{}
			}
			var hints []argumentHint
			for j := uint(0); j < args.NamedChildCount() && j < 24; j++ {
				arg := args.NamedChild(j)
				if arg.Kind() == "comment" {
					continue
				}
				if arg.Kind() != "argument" || arg.ChildByFieldName("name") != nil {
					break
				}
				v := arg.NamedChild(0)
				if v != nil && v.Kind() == "array_creation_expression" {
					f.collectOptions(v, src, sc, class, name.Utf8Text(src), len(hints))
				}
				if !canCache && v != nil && v.Kind() == "variable_name" {
					hints = append(hints, argumentHint{})
					continue
				}
				hints = append(hints, sc.argumentHint(v, src))
			}
			f.Calls[key] = append(f.Calls[key], hints)
		}
	}
}

func (sc *FileScope) argumentHint(v *tree_sitter.Node, src []byte) argumentHint {
	if v == nil {
		return argumentHint{}
	}
	switch v.Kind() {
	case "object_creation_expression":
		return argumentHint{Class: factoryType(v, src, sc)}
	case "class_constant_access_expression":
		if c := ClassLiteral(v, src, sc); c != "" {
			return argumentHint{Class: c + "::class"}
		}
	case "scoped_property_access_expression":
		scope, name := v.ChildByFieldName("scope"), v.ChildByFieldName("name")
		if scope != nil && (scope.Kind() == "name" || scope.Kind() == "qualified_name") && name != nil {
			return argumentHint{Class: sc.ResolveClass(scope.Utf8Text(src)), Property: name.Utf8Text(src)}
		}
	case "variable_name":
		// Recognize a single cached model assignment within the same function.
		fn := v.Parent()
		for fn != nil && fn.Kind() != "method_declaration" && fn.Kind() != "function_definition" {
			if fn.Kind() == "anonymous_function" || fn.Kind() == "arrow_function" {
				return argumentHint{}
			}
			fn = fn.Parent()
		}
		if fn == nil || !bytes.Contains(src[fn.StartByte():v.StartByte()], []byte("::remember(")) {
			return argumentHint{}
		}
		body := fn.ChildByFieldName("body")
		if body == nil {
			return argumentHint{}
		}
		var hint argumentHint
		for i := uint(0); i < body.NamedChildCount(); i++ {
			stmt := body.NamedChild(i)
			if stmt.EndByte() > v.StartByte() {
				break
			}
			if stmt.Kind() != "expression_statement" {
				continue
			}
			a := stmt.NamedChild(0)
			if a == nil || a.Kind() != "assignment_expression" {
				continue
			}
			lhs := a.ChildByFieldName("left")
			if lhs != nil && lhs.Utf8Text(src) == v.Utf8Text(src) {
				hint = sc.cachedModel(a.ChildByFieldName("right"), src)
			}
		}
		return hint
	}
	return argumentHint{}
}

func (sc *FileScope) cachedModel(call *tree_sitter.Node, src []byte) argumentHint {
	if call == nil || call.Kind() != "scoped_call_expression" {
		return argumentHint{}
	}
	scope, name, args := call.ChildByFieldName("scope"), call.ChildByFieldName("name"), call.ChildByFieldName("arguments")
	if scope == nil || name == nil || name.Utf8Text(src) != "remember" || args == nil || args.NamedChildCount() != 3 {
		return argumentHint{}
	}
	fn := args.NamedChild(2).NamedChild(0)
	if fn == nil || fn.ChildByFieldName("body") == nil {
		return argumentHint{}
	}
	value := singleReturn(fn.ChildByFieldName("body"))
	if value == nil || value.Kind() != "member_call_expression" || value.ChildByFieldName("name") == nil || value.ChildByFieldName("name").Utf8Text(src) != "first" {
		return argumentHint{}
	}
	query := value.ChildByFieldName("object")
	for query != nil && query.Kind() == "member_call_expression" {
		n := query.ChildByFieldName("name")
		if n == nil || !isFluent(n.Utf8Text(src)) {
			return argumentHint{}
		}
		query = query.ChildByFieldName("object")
	}
	if query == nil || query.Kind() != "scoped_call_expression" {
		return argumentHint{}
	}
	cls, method := query.ChildByFieldName("scope"), query.ChildByFieldName("name")
	if cls == nil || method == nil || method.Utf8Text(src) != "query" {
		return argumentHint{}
	}
	return argumentHint{Class: sc.ResolveClass(cls.Utf8Text(src)), Cache: sc.ResolveClass(scope.Utf8Text(src))}
}

// MergeCallerArguments combines local evidence with indexed calls after
// releasing the index lock, since a referenced property may load a class.
func (idx *Index) MergeCallerArguments(class, method string, slot uint, types []string) string {
	key := strings.ToLower(class + "::" + method)
	idx.mu.RLock()
	var hints []argumentHint
	files := idx.byName[nameKey(method)]
	if len(files) <= 512 {
		for file := range files {
			for _, args := range idx.files[file].Calls[key] {
				if int(slot) >= len(args) || args[slot].Class == "" || len(hints) >= 32 {
					idx.mu.RUnlock()
					return ""
				}
				hints = append(hints, args[slot])
			}
		}
	}
	idx.mu.RUnlock()
	for _, h := range hints {
		typ := h.Class
		if h.Property != "" {
			prop := idx.FindProperty(h.Class, h.Property)
			if prop == nil || prop.ClassString == "" {
				return ""
			}
			typ = prop.ClassString + "::class"
		}
		if h.Cache != "" {
			if h.Cache != "Illuminate\\Support\\Facades\\Cache" {
				ts := idx.FindType(h.Cache)
				if ts == nil || !idx.derivesFrom(h.Cache, facadeClass) || !strings.Contains(ts.Doc, "Illuminate\\Contracts\\Cache\\Repository") {
					return ""
				}
			}
			if !idx.IsModel(typ) {
				return ""
			}
		}
		types = append(types, typ)
	}
	slices.Sort(types)
	return MergeTypes(types...)
}
