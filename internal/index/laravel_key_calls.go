package index

import (
	"bytes"
	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"strings"
)

func keyArgument(call *tree_sitter.Node, slot int, label string, src []byte) *tree_sitter.Node {
	args := call.ChildByFieldName("arguments")
	if args == nil {
		return nil
	}
	for i := uint(0); i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Kind() != "argument" || arg.NamedChildCount() == 0 {
			continue
		}
		if n := arg.ChildByFieldName("name"); n != nil {
			if n.Utf8Text(src) != label {
				continue
			}
		} else if slot != 0 {
			slot--
			continue
		}
		return arg.NamedChild(arg.NamedChildCount() - 1)
	}
	return nil
}

func routeAs(array *tree_sitter.Node, src []byte) *tree_sitter.Node {
	if array == nil || array.Kind() != "array_creation_expression" {
		return nil
	}
	for i := uint(0); i < array.NamedChildCount(); i++ {
		p := array.NamedChild(i)
		if p.Kind() == "array_element_initializer" && p.NamedChildCount() == 2 && literal(p.NamedChild(0), src) == "as" {
			return p.NamedChild(1)
		}
	}
	return nil
}

func routePrefix(call *tree_sitter.Node, src []byte, sc *FileScope) (string, bool) {
	prefix := ""
	for n := call.Parent(); n != nil; n = n.Parent() {
		if n.Kind() != "member_call_expression" && n.Kind() != "scoped_call_expression" {
			continue
		}
		method := n.ChildByFieldName("name")
		if method == nil || !strings.EqualFold(method.Utf8Text(src), "group") || !IsRouterCall(n, src, sc) {
			continue
		}
		for link := n; link != nil && link.ChildByFieldName("name") != nil; link = link.ChildByFieldName("object") {
			var part *tree_sitter.Node
			switch strings.ToLower(link.ChildByFieldName("name").Utf8Text(src)) {
			case "group":
				part = routeAs(keyArgument(link, 0, "attributes", src), src)
			case "name", "as":
				if link.Id() == call.Id() {
					return "", false
				}
				part = keyArgument(link, 0, "name", src)
			}
			if part != nil {
				value := literal(part, src)
				if value == "" {
					return "", false
				}
				prefix = value + prefix
			}
		}
	}
	return prefix, true
}

func keyFacade(call *tree_sitter.Node, src []byte, sc *FileScope) string {
	scope := call.ChildByFieldName("scope")
	if scope == nil {
		return ""
	}
	raw := strings.ToLower(scope.Utf8Text(src))
	fqn := strings.ToLower(sc.ResolveClass(raw))
	if name, ok := strings.CutPrefix(fqn, "illuminate\\support\\facades\\"); ok {
		return name
	}
	if !strings.Contains(fqn, "\\") {
		return fqn
	}
	if !strings.Contains(raw, "\\") && sc.ClassImports[raw] == "" {
		return raw
	}
	return ""
}

func keyHelper(call *tree_sitter.Node, src []byte, sc *FileScope, method string) string {
	switch call.Kind() {
	case "function_call_expression":
		name := call.ChildByFieldName("function")
		if name == nil || name.Kind() != "name" && name.Kind() != "qualified_name" {
			return ""
		}
		options := sc.ResolveFunctionCandidates(name.Utf8Text(src))
		if len(options) == 0 {
			return ""
		}
		switch strings.ToLower(options[len(options)-1]) {
		case "env", "config", "view", "route":
			return method
		case "__", "trans", "trans_choice":
			return "trans"
		case "to_route":
			return "route"
		}
	case "scoped_call_expression":
		switch keyFacade(call, src, sc) + "::" + method {
		case "config::get", "config::has", "config::set":
			return "config"
		case "view::make", "view::exists", "response::view":
			return "view"
		case "lang::get", "lang::has", "lang::choice":
			return "trans"
		case "route::has", "url::route", "redirect::route":
			return "route"
		}
	case "member_call_expression":
		obj := call.ChildByFieldName("object")
		if obj != nil && obj.Kind() == "function_call_expression" {
			switch obj.Utf8Text(src) + "->" + method {
			case "redirect()->route", "url()->route":
				return "route"
			case "config()->get", "config()->has", "config()->set":
				return "config"
			case "view()->make", "view()->exists", "response()->view":
				return "view"
			}
		}
	}
	return ""
}

// Probe only likely call names. Verify each with the syntax tree so ordinary
// strings, comments, extra parameters and dynamic expressions are excluded.
func collectKeyCalls(root *tree_sitter.Node, src []byte, sc *FileScope, add func(string, string, *tree_sitter.Node, bool)) {
	multiple := bytes.Count(src, []byte("namespace ")) > 1
	for off := 0; off < len(src); {
		i := bytes.IndexByte(src[off:], '(')
		if i < 0 {
			return
		}
		end := off + i
		off = end + 1
		for end > 0 && src[end-1] <= ' ' {
			end--
		}
		start := end
		for start > 0 && identifierByte(src[start-1]) {
			start--
		}
		if start == end {
			continue
		}
		method := strings.ToLower(string(src[start:end]))
		switch method {
		case "env", "config", "view", "__", "trans", "trans_choice", "route", "to_route", "get", "set", "has", "make", "exists", "choice", "name", "post", "put", "patch", "delete", "options", "match", "any", "addroute":
		default:
			continue
		}
		name := root.NamedDescendantForByteRange(uint(start), uint(end))
		if name == nil || name.Kind() != "name" {
			continue
		}
		call := name.Parent()
		if call != nil && call.Kind() == "qualified_name" {
			call = call.Parent()
		}
		if call == nil {
			continue
		}
		if multiple {
			sc = ParseFileScope(root, src, call.StartByte())
		}
		if kind := keyHelper(call, src, sc, method); kind != "" {
			label := "key"
			if kind == "route" {
				label = "name"
			} else if kind == "view" {
				label = "view"
			}
			n := keyArgument(call, 0, label, src)
			if n != nil && (n.Kind() == "string" || n.Kind() == "encapsed_string") {
				key := literal(n, src)
				if kind == "view" {
					key = strings.ReplaceAll(key, "/", ".")
				}
				if key != "" || n.EndByte() == n.StartByte()+2 {
					add(kind, key, n, false)
				}
			}
			continue
		}
		if !IsRouterCall(call, src, sc) {
			continue
		}
		var n *tree_sitter.Node
		switch method {
		case "name":
			n = keyArgument(call, 0, "name", src)
		case "get", "post", "put", "patch", "delete", "options", "any":
			n = routeAs(keyArgument(call, 1, "action", src), src)
		case "match", "addroute":
			n = routeAs(keyArgument(call, 2, "action", src), src)
		}
		if key := literal(n, src); key != "" {
			if prefix, ok := routePrefix(call, src, sc); ok {
				add("route", prefix+key, n, true)
			}
		}
	}
}
