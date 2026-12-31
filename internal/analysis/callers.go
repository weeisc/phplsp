package analysis

import (
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

// Only follow direct calls in the current class or calls of a local closure.
// The byte search is a prefilter. Confirm each hit against the current AST,
// sharing the expression budget across all callers and forwarding steps.
func (r *typeResolver) callerArgument(param *tree_sitter.Node, slot uint, name string, depth int) string {
	if param.Kind() == "variadic_parameter" || depth >= 64 || r.active[param.Id()] {
		return ""
	}
	fn := param.Parent().Parent()
	if fn == nil {
		return ""
	}
	scope := fn.Parent()
	if scope == nil {
		return ""
	}
	method := fn.Kind() == "method_declaration"
	var key string
	if method {
		n := fn.ChildByFieldName("name")
		if n == nil {
			return ""
		}
		key = "(?i)" + regexp.QuoteMeta(n.Utf8Text(r.src))
	} else {
		if scope.Kind() != "assignment_expression" || !fieldEqual(scope, "right", fn) {
			return ""
		}
		lhs := scope.ChildByFieldName("left")
		if lhs == nil || lhs.Kind() != "variable_name" {
			return ""
		}
		key = regexp.QuoteMeta(lhs.Utf8Text(r.src))
		scope = findEnclosingCallable(scope)
		if scope == nil {
			return ""
		}
	}
	if r.active == nil {
		r.active = map[uintptr]bool{}
	}
	r.active[param.Id()] = true
	defer delete(r.active, param.Id())
	start := scope.StartByte()
	hits := regexp.MustCompile(key).FindAllIndex(r.src[start:scope.EndByte()], 65)
	if len(hits) > 64 {
		return ""
	}
	var types []string
	for _, hit := range hits {
		a, b := start+uint(hit[0]), start+uint(hit[1])
		n := scope.NamedDescendantForByteRange(a, b)
		if n == nil || n.StartByte() != a || n.EndByte() != b {
			continue
		}
		call := n.Parent()
		if call == nil {
			continue
		}
		if method {
			if n.Kind() != "name" || !fieldEqual(call, "name", n) {
				continue
			}
			switch call.Kind() {
			case "member_call_expression":
				if obj := call.ChildByFieldName("object"); obj == nil || obj.Utf8Text(r.src) != "$this" {
					continue
				}
			case "scoped_call_expression":
				if obj := call.ChildByFieldName("scope"); obj == nil || obj.Kind() != "relative_scope" || strings.EqualFold(obj.Utf8Text(r.src), "parent") {
					continue
				}
			default:
				continue
			}
			if owner := findAncestorKind(call, "declaration_list"); owner == nil || owner.Id() != scope.Id() {
				continue
			}
		} else {
			if n.Kind() != "variable_name" || a < fn.EndByte() {
				continue
			}
			if owner := variableScope(n, n.Utf8Text(r.src), r.src); owner == nil || owner.Id() != scope.Id() {
				continue
			}
			if call.Kind() == "assignment_expression" && fieldEqual(call, "left", n) {
				return ""
			}
			if call.Kind() != "function_call_expression" || !fieldEqual(call, "function", n) {
				continue
			}
		}
		arg := argumentValue(call, slot, name, r.src)
		// Passing the same parameter back into this method adds no new
		// caller evidence. Keep independent callers as the source of its type.
		if method && param.ChildByFieldName("reference_modifier") != nil && arg != nil && arg.Kind() == "variable_name" && arg.Utf8Text(r.src) == name && includesNode(fn, call) {
			if branch := findAncestorKind(call, "if_statement"); branch != nil && includesNode(fn, branch) && findFirstVarAssignment(fn.ChildByFieldName("body"), name, r.src) == nil {
				continue
			}
		}
		typ := r.expression(arg, depth+1)
		if typ == "" {
			return ""
		}
		types = append(types, typ)
	}
	if method {
		return r.idx.MergeCallerArguments(r.class, fn.ChildByFieldName("name").Utf8Text(r.src), slot, types)
	}
	return index.MergeTypes(types...)
}

func argumentValue(call *tree_sitter.Node, slot uint, name string, src []byte) *tree_sitter.Node {
	args := call.ChildByFieldName("arguments")
	if args == nil && call.Kind() == "object_creation_expression" {
		args = findFirstNamedChild(call, "arguments")
	}
	if args == nil {
		return nil
	}
	var pos uint
	for i := uint(0); i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Kind() == "comment" {
			continue
		}
		if arg.Kind() != "argument" || arg.NamedChildCount() == 0 {
			return nil
		}
		value := arg.NamedChild(arg.NamedChildCount() - 1)
		if value.Kind() == "variadic_unpacking" {
			return nil
		}
		if label := arg.ChildByFieldName("name"); label != nil {
			if "$"+label.Utf8Text(src) == name {
				return value
			}
		} else if pos == slot {
			return value
		}
		pos++
	}
	return nil
}

func (r *typeResolver) callbackArgument(fn *tree_sitter.Node, slot uint) string {
	if fn == nil {
		return ""
	}
	arg := fn.Parent()
	if arg != nil && arg.Kind() == "return_statement" {
		owner := findEnclosingCallable(arg)
		if owner != nil && owner.Kind() == "method_declaration" && owner.ChildByFieldName("name") != nil {
			return r.idx.ReturnedCallback(r.class, owner.ChildByFieldName("name").Utf8Text(r.src), slot)
		}
	}
	if arg == nil || arg.Kind() != "argument" || arg.Parent() == nil {
		return ""
	}
	args := arg.Parent()
	call := args.Parent()
	if call == nil || call.Kind() != "scoped_call_expression" {
		return ""
	}
	name, scope := call.ChildByFieldName("name"), call.ChildByFieldName("scope")
	if name == nil || scope == nil || scope.Kind() == "variable_name" {
		return ""
	}
	owner := resolveScopeClass(scope, r.src, r.scope, r.class, r.idx)
	sym := r.idx.FindMethod(owner, name.Utf8Text(r.src))
	if sym == nil {
		return ""
	}
	for i, p := range sym.Params {
		if int(slot) >= len(p.Callback) {
			continue
		}
		value := argumentValue(call, uint(i), "$"+p.Name, r.src)
		if value != nil && value.Id() == fn.Id() {
			return r.idx.CallbackType(owner, p.Callback, slot)
		}
	}
	return ""
}
