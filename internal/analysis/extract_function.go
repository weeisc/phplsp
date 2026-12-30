package analysis

import (
	"bytes"
	"fmt"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Only extract whole, straight-line statements or an entire expression.
// Inputs are read before a local write. Return assigned locals to the caller
// rather than silently changing their scope.
func extractFunction(v document.View, idx *index.Index, fn *tree_sitter.Node, start, end uint) (string, []lsp.TextEdit) {
	if fn.Kind() != "function_definition" && fn.Kind() != "method_declaration" || findFirstNamedChild(fn, "reference_modifier") != nil {
		return "", nil
	}
	body := fn.ChildByFieldName("body")
	if body == nil || start <= body.StartByte() || end >= body.EndByte() {
		return "", nil
	}
	selected := body.NamedDescendantForByteRange(start, end)
	if selected == nil {
		return "", nil
	}
	var nodes []*tree_sitter.Node
	expression := false
	switch selected.Kind() {
	case "compound_statement":
		for i := uint(0); i < selected.NamedChildCount(); i++ {
			n := selected.NamedChild(i)
			if n.StartByte() >= start && n.EndByte() <= end {
				nodes = append(nodes, n)
			}
		}
	case "expression_statement", "return_statement":
		nodes = []*tree_sitter.Node{selected}
	case "binary_expression", "conditional_expression", "parenthesized_expression", "function_call_expression", "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression", "array_creation_expression", "object_creation_expression", "match_expression", "cast_expression":
		expression = true
		nodes = []*tree_sitter.Node{selected}
	default:
		return "", nil
	}
	if len(nodes) == 0 || nodes[0].StartByte() != start || nodes[len(nodes)-1].EndByte() != end {
		return "", nil
	}
	sc := index.ParseFileScope(v.Root, v.Src, start)
	class := enclosingClassFQN(fn, v.Src, sc)
	check := flowCheck{v: v, idx: idx, scope: sc, class: class}
	var inputs, outputs []string
	written, read := map[string]bool{}, map[string]bool{}
	var analyze func(*tree_sitter.Node) bool
	analyze = func(n *tree_sitter.Node) bool {
		if n == nil || isCallable(n) {
			return false
		}
		switch n.Kind() {
		case "assignment_expression", "reference_assignment_expression", "augmented_assignment_expression", "update_expression", "yield_expression", "dynamic_variable_name", "by_ref", "anonymous_class", "heredoc", "nowdoc", "include_expression", "require_expression", "include_once_expression", "require_once_expression":
			return false
		case "string", "encapsed_string":
			if bytes.ContainsAny(v.Src[n.StartByte():n.EndByte()], "\r\n") {
				return false
			}
		case "name":
			switch strings.ToLower(n.Utf8Text(v.Src)) {
			case "__function__", "__method__", "__line__":
				return false
			}
		case "function_call_expression":
			f := n.ChildByFieldName("function")
			if f == nil || f.Kind() != "name" && f.Kind() != "qualified_name" {
				return false
			}
			switch strings.ToLower(strings.TrimPrefix(f.Utf8Text(v.Src), "\\")) {
			case "func_num_args", "func_get_args", "func_get_arg", "extract", "compact", "get_defined_vars", "eval", "isset", "empty", "sort", "rsort", "asort", "arsort", "ksort", "krsort", "usort", "array_pop", "array_shift", "array_push", "array_unshift", "array_splice", "array_walk", "preg_match", "preg_match_all", "parse_str", "reset", "next", "end", "current", "prev":
				return false
			}
		case "variable_name":
			key := n.Utf8Text(v.Src)
			if key == "$this" {
				return true
			}
			if key == "$GLOBALS" || strings.HasPrefix(key, "$_") || check.outputParameter(n) {
				return false
			}
			if !written[key] && !read[key] {
				loc := findLocalVarDefinition(n, key, v)
				if loc == nil || v.Lines.OffsetFromPosition(loc.Range.Start, v.Encoding) >= int(start) {
					return false
				}
				inputs = append(inputs, key)
				read[key] = true
			}
			return true
		}
		for j := uint(0); j < n.NamedChildCount(); j++ {
			if !analyze(n.NamedChild(j)) {
				return false
			}
		}
		return true
	}
	returns := false
	for i, n := range nodes {
		if !expression {
			switch n.Kind() {
			case "comment":
				continue
			case "return_statement":
				if i != len(nodes)-1 || expressionChild(n) == nil || len(outputs) > 0 {
					return "", nil
				}
				returns = true
			case "expression_statement":
				a := expressionChild(n)
				if a == nil {
					return "", nil
				}
				if a.Kind() == "assignment_expression" {
					left := a.ChildByFieldName("left")
					if left == nil || left.Kind() != "variable_name" || !analyze(a.ChildByFieldName("right")) {
						return "", nil
					}
					key := left.Utf8Text(v.Src)
					if key == "$this" || key == "$GLOBALS" || strings.HasPrefix(key, "$_") {
						return "", nil
					}
					if !written[key] {
						outputs = append(outputs, key)
						written[key] = true
					}
					continue
				}
			default:
				return "", nil
			}
		}
		if !analyze(n) {
			return "", nil
		}
	}
	// Returning an assigned local after the call would hide intermediate
	// writes to reference parameters from other aliases and exception handlers.
	if params := fn.ChildByFieldName("parameters"); len(outputs) > 0 && params != nil {
		for i := uint(0); i < params.NamedChildCount(); i++ {
			p := params.NamedChild(i)
			if n := p.ChildByFieldName("name"); n != nil && written[n.Utf8Text(v.Src)] && p.ChildByFieldName("reference_modifier") != nil {
				return "", nil
			}
		}
	}
	name, receiver, modifier := "extractedFunction", "", ""
	method := fn.Kind() == "method_declaration"
	if method {
		if class == "" {
			return "", nil
		}
		name, receiver, modifier = "extractedMethod", "$this->", "private "
		if findFirstNamedChild(fn, "static_modifier") != nil {
			receiver, modifier = "self::", "private static "
		}
	} else if parent := fn.Parent(); parent == nil || parent.Kind() != "program" && (parent.Kind() != "compound_statement" || parent.Parent().Kind() != "namespace_definition") {
		return "", nil
	}
	base := name
	for i := 2; ; i++ {
		taken := false
		if method {
			taken = idx.FindMethod(class, name) != nil
		} else {
			taken = idx.FindFunction(sc.ResolveFunctionCandidates(name)) != nil || sc.FunctionImports[strings.ToLower(name)] != ""
		}
		if !taken {
			break
		}
		name = fmt.Sprintf("%s%d", base, i)
	}
	args := "(" + strings.Join(inputs, ", ") + ")"
	call := receiver + name + args
	nl := lineEnding(v)
	indent := indentAt(v, fn.StartByte())
	inner := indent + indentUnit(v, fn)
	text := string(v.Src[start:end])
	old := indentAt(v, start)
	text = strings.ReplaceAll(text, nl+old, nl+inner)
	if expression {
		text = "return " + text + ";"
	} else {
		call += ";"
		if returns {
			call = "return " + call
		}
		if len(outputs) > 0 {
			result := outputs[0]
			if len(outputs) > 1 {
				result = "[" + strings.Join(outputs, ", ") + "]"
			}
			call = result + " = " + call
			text += nl + inner + "return " + result + ";"
		}
	}
	addition := nl + nl + indent + modifier + "function " + name + args + nl + indent + "{" + nl + inner + text + nl + indent + "}"
	return "Extract function " + name, []lsp.TextEdit{editBytes(v, start, end, call), editBytes(v, fn.EndByte(), fn.EndByte(), addition)}
}
