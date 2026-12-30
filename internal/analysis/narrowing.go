package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// A backward lookup encounters the innermost tests first. Replay them from
// the last assignment forward, so a fresh write cancels older refinements.
type refinement struct {
	condition   *tree_sitter.Node
	truth       bool
	alternative string
	fields      []fieldWrite
}

func includesNode(parent, child *tree_sitter.Node) bool {
	return parent != nil && parent.StartByte() <= child.StartByte() && parent.EndByte() >= child.EndByte()
}

func (r *typeResolver) enclosingTests(cur, node *tree_sitter.Node, tests []refinement) []refinement {
	switch cur.Kind() {
	case "if_statement", "else_if_clause", "conditional_expression", "while_statement":
		if includesNode(cur.ChildByFieldName("body"), node) {
			return append(tests, refinement{condition: cur.ChildByFieldName("condition"), truth: true})
		}
		if cur.Kind() == "conditional_expression" && includesNode(cur.ChildByFieldName("alternative"), node) {
			return append(tests, refinement{condition: cur.ChildByFieldName("condition")})
		}
		if cur.Kind() == "if_statement" && node.StartByte() > cur.StartByte() {
			for i := cur.NamedChildCount(); i > 0; i-- {
				alt := cur.NamedChild(i - 1)
				if alt.Kind() == "else_if_clause" && alt.EndByte() <= node.StartByte() {
					tests = append(tests, refinement{condition: alt.ChildByFieldName("condition")})
				}
			}
			if body := cur.ChildByFieldName("body"); body != nil && node.StartByte() >= body.EndByte() {
				tests = append(tests, refinement{condition: cur.ChildByFieldName("condition")})
			}
		}
	case "match_conditional_expression", "match_default_expression":
		block := cur.Parent()
		if block == nil || block.Parent() == nil || !includesNode(cur.ChildByFieldName("return_expression"), node) {
			return tests
		}
		cond := block.Parent().ChildByFieldName("condition")
		if cond == nil || cond.Kind() != "parenthesized_expression" {
			return tests
		}
		literal := expressionChild(cond)
		if literal == nil || !strings.EqualFold(literal.Utf8Text(r.src), "true") {
			return tests
		}
		// A default arm runs only after all other arms fail, regardless of its position.
		for i := block.NamedChildCount(); i > 0; i-- {
			arm := block.NamedChild(i - 1)
			if arm.StartByte() > cur.StartByte() && cur.Kind() != "match_default_expression" {
				continue
			}
			conditions := arm.ChildByFieldName("conditional_expressions")
			if conditions == nil {
				continue
			}
			if arm.Id() == cur.Id() {
				if conditions.NamedChildCount() == 1 {
					tests = append(tests, refinement{condition: conditions.NamedChild(0), truth: true})
				}
			} else {
				for j := uint(0); j < conditions.NamedChildCount(); j++ {
					tests = append(tests, refinement{condition: conditions.NamedChild(j)})
				}
			}
		}
	case "binary_expression":
		if op := cur.ChildByFieldName("operator"); op != nil && (op.Kind() == "&&" || op.Kind() == "||") && includesNode(cur.ChildByFieldName("right"), node) {
			tests = append(tests, refinement{condition: cur.ChildByFieldName("left"), truth: op.Kind() == "&&"})
		}
	}
	return tests
}

func (r *typeResolver) narrow(typ, name string, n *tree_sitter.Node, truth bool, depth int) string {
	if n == nil || r.remaining <= 0 || depth >= 24 || !bytes.Contains(r.src[n.StartByte():n.EndByte()], []byte(name)) {
		return typ
	}
	r.remaining--
	switch n.Kind() {
	case "parenthesized_expression":
		return r.narrow(typ, name, expressionChild(n), truth, depth+1)
	case "unary_op_expression":
		if op := n.ChildByFieldName("operator"); op != nil && op.Kind() == "!" {
			return r.narrow(typ, name, n.ChildByFieldName("argument"), !truth, depth+1)
		}
	case "function_call_expression":
		fn := n.ChildByFieldName("function")
		if fn == nil || fn.Kind() != "name" && fn.Kind() != "qualified_name" {
			return typ
		}
		raw := fn.Utf8Text(r.src)
		key := strings.ToLower(strings.TrimPrefix(raw, "\\"))
		if !strings.HasPrefix(key, "is_") || !r.globalBuiltin(raw, r.idx.FindFunction(r.scope.ResolveFunctionCandidates(raw))) {
			return typ
		}
		arg := argumentValue(n, 0, "$value", r.src)
		if arg != nil && arg.Kind() == "variable_name" && arg.Utf8Text(r.src) == name {
			return narrowValue(typ, key[3:], truth)
		}
	case "binary_expression":
		op, left, right := n.ChildByFieldName("operator"), n.ChildByFieldName("left"), n.ChildByFieldName("right")
		if op == nil || left == nil || right == nil {
			return typ
		}
		switch op.Kind() {
		case "===", "!==":
			if left.Kind() == "null" || left.Kind() == "boolean" {
				left, right = right, left
			}
			if (right.Kind() == "null" || right.Kind() == "boolean") && left.Kind() == "variable_name" && left.Utf8Text(r.src) == name {
				return narrowValue(typ, strings.ToLower(right.Utf8Text(r.src)), (op.Kind() == "===") == truth)
			}
		case "&&", "||":
			a := r.narrow(typ, name, left, truth, depth+1)
			if (op.Kind() == "&&") == truth {
				return r.narrow(a, name, right, truth, depth+1)
			}
			b := r.narrow(typ, name, right, truth, depth+1)
			if a == typ || b == typ {
				return typ
			}
			return index.MergeTypes(a, b)
		case "instanceof":
			if left.Kind() == "variable_name" && left.Utf8Text(r.src) == name && (right.Kind() == "name" || right.Kind() == "qualified_name" || right.Kind() == "relative_scope") {
				target := resolveScopeClass(right, r.src, r.scope, r.class, r.idx)
				if target != "" {
					return r.narrowClass(typ, target, truth)
				}
			}
		}
	}
	return typ
}

func narrowValue(typ, test string, truth bool) string {
	switch test {
	case "integer", "long":
		test = "int"
	case "double", "real":
		test = "float"
	case "int", "string", "float", "array", "object", "bool", "scalar", "null", "false", "true", "resource":
	default:
		return typ
	}
	if (typ == "" || typ == "mixed") && truth && test != "object" && test != "scalar" {
		return test
	}
	var keep []string
	for _, part := range index.SplitType(typ, '|') {
		base, _, _ := strings.Cut(part, "<")
		if strings.HasPrefix(part, "array{") {
			base = "array"
		}
		if base == "iterable" || base == "mixed" || base == "callable" {
			return typ
		}
		if base == "class-string" || strings.HasSuffix(base, "::class") {
			base = "string"
		}
		match := base == test
		switch test {
		case "object":
			match = !index.ValueAtom(base)
		case "scalar":
			match = index.ValueAtom(base) && base != "array" && base != "null" && base != "resource"
		case "bool":
			match = match || base == "true" || base == "false"
		case "true", "false":
			if base == "bool" {
				if (test == "true") == truth {
					keep = append(keep, "true")
				} else {
					keep = append(keep, "false")
				}
				continue
			}
		}
		if match == truth {
			keep = append(keep, part)
		}
	}
	return index.MergeTypes(keep...)
}

// Unlike compatibility checks, eliminating an alternative needs a proven
// inheritance edge. An unindexed parent is not proof of a match.
func (r *typeResolver) knownSubtype(child, parent string, depth int) bool {
	if strings.EqualFold(child, parent) {
		return true
	}
	if depth >= 12 || r.remaining <= 0 {
		return false
	}
	r.remaining--
	t := r.idx.FindType(child)
	if t == nil {
		return false
	}
	for _, base := range bases(t) {
		if r.knownSubtype(base, parent, depth+1) {
			return true
		}
	}
	return false
}

func (r *typeResolver) narrowClass(typ, target string, truth bool) string {
	if typ == "" || strings.Contains(typ, ":") {
		if truth {
			return target
		}
		return typ
	}
	var choices []string
	for _, group := range index.SplitType(typ, '|') {
		matches := false
		for _, atom := range index.SplitType(group, '&') {
			base, _, _ := strings.Cut(atom, "<")
			if r.knownSubtype(base, target, 0) {
				matches = true
				break
			}
		}
		base, _, _ := strings.Cut(group, "<")
		if index.ValueAtom(base) && truth {
			continue
		}
		if matches == truth {
			choices = append(choices, group)
			continue
		}
		if !truth {
			continue
		}
		// Two unrelated concrete classes cannot describe one PHP object.
		// An interface test can add a second guarantee to a known receiver.
		targetType := r.idx.FindType(target)
		if targetType == nil {
			choices = append(choices, target)
			continue
		}
		possible := true
		parts := []string{target}
		for _, atom := range index.SplitType(group, '&') {
			base, _, _ := strings.Cut(atom, "<")
			if r.knownSubtype(target, base, 0) {
				continue
			}
			t := r.idx.FindType(base)
			if t == nil {
				continue
			}
			if t.Kind != lsp.SymbolInterface && targetType.Kind != lsp.SymbolInterface || t.IsFinal || targetType.IsFinal {
				possible = false
				break
			}
			parts = append(parts, atom)
		}
		if possible && len(parts) <= 12 {
			choices = append(choices, strings.Join(parts, "&"))
		}
	}
	if len(choices) == 0 && truth {
		return target
	}
	return index.MergeTypes(choices...)
}
