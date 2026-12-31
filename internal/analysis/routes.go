package analysis

import (
	"sort"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Accept only an action argument of a router call. URI strings and ordinary
// arrays may contain exactly the same text as the action.
func routeCall(arg *tree_sitter.Node, src []byte, sc *index.FileScope) *tree_sitter.Node {
	if arg == nil || arg.Kind() != "argument" {
		return nil
	}
	args := arg.Parent()
	if args == nil || args.Kind() != "arguments" {
		return nil
	}
	call := args.Parent()
	if !isRouterCall(call, src, sc) {
		return nil
	}
	slot := uint(1)
	switch strings.ToLower(call.ChildByFieldName("name").Utf8Text(src)) {
	case "get", "post", "put", "patch", "delete", "options", "any":
	case "match", "addroute":
		slot = 2
	case "fallback":
		slot = 0
	default:
		return nil
	}
	if action := argumentValue(call, slot, "$action", src); action != nil && action.Parent().Id() == arg.Id() {
		return call
	}
	return nil
}

// An invokable controller can be the action itself or the value of "uses".
func routeInvokeArg(value *tree_sitter.Node, src []byte) *tree_sitter.Node {
	if value == nil {
		return nil
	}
	arg := value.Parent()
	if arg != nil && arg.Kind() == "array_element_initializer" && arg.NamedChildCount() == 2 && arg.NamedChild(1).Id() == value.Id() && routeString(arg.NamedChild(0), src) == "uses" {
		if arr := arg.Parent(); arr != nil && arr.Kind() == "array_creation_expression" {
			arg = arr.Parent()
		}
	}
	if arg != nil && arg.Kind() == "argument" {
		return arg
	}
	return nil
}

func isRouterCall(call *tree_sitter.Node, src []byte, sc *index.FileScope) bool {
	for call != nil && call.ChildByFieldName("name") != nil {
		switch call.Kind() {
		case "scoped_call_expression":
			scope := call.ChildByFieldName("scope")
			if scope == nil {
				return false
			}
			raw := scope.Utf8Text(src)
			class := sc.ResolveClass(raw)
			return strings.EqualFold(class, "Illuminate\\Support\\Facades\\Route") || strings.EqualFold(class, "Route") || raw == "Route" && sc.ClassImports["route"] == ""
		case "member_call_expression":
			call = call.ChildByFieldName("object")
			if call != nil && call.Kind() == "variable_name" {
				return call.Utf8Text(src) == "$router" || call.Utf8Text(src) == "$route"
			}
		default:
			return false
		}
	}
	return false
}

func routeString(n *tree_sitter.Node, src []byte) string {
	if n == nil || n.Kind() != "string" && n.Kind() != "encapsed_string" {
		return ""
	}
	s := n.Utf8Text(src)
	if len(s) < 2 || strings.Contains(s, "$") {
		return ""
	}
	return strings.ReplaceAll(s[1:len(s)-1], "\\\\", "\\")
}

// Only pass PHP class names from string literals to the Composer resolver.
func validControllerName(name string) bool {
	for _, part := range strings.Split(strings.TrimPrefix(name, "\\"), "\\") {
		if !identifier.MatchString(part) {
			return false
		}
	}
	return true
}

func controllerClass(n *tree_sitter.Node, src []byte, sc *index.FileScope) string {
	if name := routeString(n, src); name != "" && validControllerName(name) {
		return strings.TrimPrefix(name, "\\")
	}
	if n != nil && n.Kind() == "class_constant_access_expression" && n.NamedChildCount() == 2 && strings.EqualFold(n.NamedChild(1).Utf8Text(src), "class") {
		cls := n.NamedChild(0)
		if cls.Kind() == "name" || cls.Kind() == "qualified_name" {
			return sc.ResolveClass(cls.Utf8Text(src))
		}
	}
	return ""
}

// Walk outward through group callbacks, keeping the innermost controller.
func routeGroup(call *tree_sitter.Node, src []byte, sc *index.FileScope) (controller, namespace string) {
	for n := call; n != nil; n = n.Parent() {
		if n != call {
			name := n.ChildByFieldName("name")
			if name == nil || name.Utf8Text(src) != "group" || !isRouterCall(n, src, sc) {
				continue
			}
		}
		for link := n; link != nil; link = link.ChildByFieldName("object") {
			args, name := link.ChildByFieldName("arguments"), link.ChildByFieldName("name")
			if args == nil || name == nil || args.NamedChildCount() == 0 {
				break
			}
			first := argumentValue(link, 0, "", src)
			set := func(key string, value *tree_sitter.Node) {
				switch key {
				case "controller":
					if controller == "" {
						controller = controllerClass(value, src, sc)
					}
				case "namespace":
					if part := strings.Trim(routeString(value, src), "\\"); part != "" {
						namespace = part + "\\" + namespace
					}
				}
			}
			if first != nil && first.Kind() == "array_creation_expression" && name.Utf8Text(src) == "group" {
				for i := uint(0); i < first.NamedChildCount(); i++ {
					pair := first.NamedChild(i)
					if pair.Kind() == "array_element_initializer" && pair.NamedChildCount() == 2 {
						set(routeString(pair.NamedChild(0), src), pair.NamedChild(1))
					}
				}
			} else {
				set(name.Utf8Text(src), first)
			}
		}
	}
	return
}

func routeAction(node *tree_sitter.Node, src []byte, sc *index.FileScope, idx *index.Index, off uint) (class, method string) {
	if node == nil {
		return "", ""
	}
	if node.Kind() == "string_content" || node.Kind() == "escape_sequence" {
		node = node.Parent()
	}
	if node == nil || node.Kind() != "string" && node.Kind() != "encapsed_string" {
		return "", ""
	}
	text := routeString(node, src)
	if text == "" && node.EndByte()-node.StartByte() != 2 {
		return "", ""
	}
	arg := node.Parent()
	if arg != nil && arg.Kind() == "binary_expression" && fieldEqual(arg, "right", node) && strings.HasPrefix(text, "@") {
		op := arg.ChildByFieldName("operator")
		if op == nil || op.Utf8Text(src) != "." {
			return "", ""
		}
		class = controllerClass(arg.ChildByFieldName("left"), src, sc)
		if class == "" {
			return "", ""
		}
		text = text[1:]
		arg = arg.Parent()
	}
	for arg != nil && arg.Kind() == "array_element_initializer" {
		arr := arg.Parent()
		if arr == nil || arr.Kind() != "array_creation_expression" {
			return "", ""
		}
		if arg.NamedChildCount() == 1 {
			if class != "" {
				return "", ""
			}
			var first *tree_sitter.Node
			for i := uint(0); i < arr.NamedChildCount(); i++ {
				el := arr.NamedChild(i)
				if el.Kind() == "comment" {
					continue
				}
				if el.Kind() != "array_element_initializer" || el.NamedChildCount() != 1 {
					return "", ""
				}
				if first == nil {
					first = el
					continue
				}
				if class != "" {
					return "", ""
				}
				class = controllerClass(first.NamedChild(0), src, sc)
				if first.Id() == arg.Id() {
					text = "::class"
				} else if el.Id() != arg.Id() {
					return "", ""
				}
			}
			if class == "" {
				return "", ""
			}
		} else if arg.NamedChildCount() != 2 || routeString(arg.NamedChild(0), src) != "uses" || arg.NamedChild(0).Id() == node.Id() {
			return "", ""
		}
		arg = arr.Parent()
	}
	call := routeCall(arg, src, sc)
	if call == nil {
		return "", ""
	}
	if class != "" {
		return class, text
	}
	group, ns := routeGroup(call, src, sc)
	name, action, legacy := strings.Cut(text, "@")
	if !legacy {
		if group != "" {
			return group, text
		}
		action = "__invoke"
	}
	if name == "" {
		return "", ""
	}
	if legacy && off <= node.StartByte()+1+uint(strings.IndexByte(node.Utf8Text(src)[1:], '@')) {
		action = "::class"
	}
	candidates := []string{strings.TrimPrefix(name, "\\"), sc.ResolveClass(name)}
	if !strings.HasPrefix(name, "\\") {
		candidates = append(candidates, ns+name, "App\\Http\\Controllers\\"+ns+name)
	}
	for _, candidate := range candidates {
		if !validControllerName(candidate) {
			continue
		}
		if ts := idx.FindType(candidate); ts != nil {
			return ts.FQN, action
		}
	}
	return "", ""
}

func routeCompletions(idx *index.Index, class, prefix string) []lsp.CompletionItem {
	methods, _, _ := idx.CollectMembers(class, "")
	items := make([]lsp.CompletionItem, 0, len(methods))
	for _, m := range methods {
		if m.Visibility != "public" || strings.HasPrefix(m.Name, "__") || !strings.HasPrefix(strings.ToLower(m.Name), strings.ToLower(prefix)) {
			continue
		}
		items = append(items, lsp.CompletionItem{Label: m.Name, Kind: lsp.CompletionMethod, Detail: m.Detail, InsertText: m.Name})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Label < items[j].Label })
	return items
}
