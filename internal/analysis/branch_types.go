package analysis

import (
	"bytes"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

// An unchanged path needs the type before the statement. A write of unknown
// type is different: it must invalidate the previous receiver.
type branchValue struct {
	typ                   string
	written, prior, exits bool
}

func (v branchValue) join(other branchValue) branchValue {
	if v.exits {
		return other
	}
	if other.exits {
		return v
	}
	if !v.written {
		other.prior = true
		return other
	}
	if !other.written {
		v.prior = true
		return v
	}
	return branchValue{written: true, prior: v.prior || other.prior, typ: index.MergeTypes(v.typ, other.typ)}
}

func (v branchValue) then(next branchValue) branchValue {
	if v.exits {
		return v
	}
	if next.exits {
		return next
	}
	if !next.written {
		return v
	}
	if !next.prior || !v.written {
		return next
	}
	return branchValue{written: true, prior: v.prior, typ: index.MergeTypes(v.typ, next.typ)}
}

func (r *typeResolver) branchValue(n *tree_sitter.Node, name string, depth int) branchValue {
	return r.branchWrites(n, name, depth, nil)
}

// Reuse the same reachable paths for variable types and finite array keys.
func (r *typeResolver) branchWrites(n *tree_sitter.Node, name string, depth int, value func(*tree_sitter.Node, int) string) branchValue {
	if n == nil {
		return branchValue{}
	}
	if depth >= 48 || r.remaining <= 0 {
		return branchValue{written: true}
	}
	if terminates(n, r.src) {
		return branchValue{exits: true}
	}
	if n.Kind() != "case_statement" && n.Kind() != "default_statement" && !bytes.Contains(r.src[n.StartByte():n.EndByte()], []byte(name)) {
		return branchValue{}
	}
	r.remaining--
	switch n.Kind() {
	case "foreach_statement", "for_statement", "while_statement", "do_statement":
		if value != nil {
			return branchValue{written: true}
		}
		return r.loopValue(n, name, depth+1, false)
	case "expression_statement":
		a := n.NamedChild(0)
		if a == nil {
			return branchValue{}
		}
		for _, w := range r.callWrites(a, name, depth) {
			if w.arg.Kind() == "variable_name" && w.arg.Utf8Text(r.src) == name {
				if value != nil {
					return branchValue{written: true}
				}
				if left := a.ChildByFieldName("left"); left != nil && left.Utf8Text(r.src) == name {
					break
				}
				return branchValue{written: true, typ: r.outputType(w, depth+1)}
			}
		}
		switch a.Kind() {
		case "assignment_expression", "reference_assignment_expression", "augmented_assignment_expression":
			if left := a.ChildByFieldName("left"); left != nil && left.Utf8Text(r.src) == name {
				if a.Kind() != "assignment_expression" {
					return branchValue{written: true}
				}
				if value != nil {
					return branchValue{written: true, typ: value(a.ChildByFieldName("right"), depth+1)}
				}
				return branchValue{written: true, typ: r.assignmentType(a, name, depth+1)}
			}
			if value == nil && a.Kind() == "assignment_expression" {
				return r.appendedValue(a.ChildByFieldName("left"), a, name, depth)
			}
		}
	case "compound_statement", "case_statement", "default_statement":
		var state branchValue
		for i := uint(0); i < n.NamedChildCount(); i++ {
			child := n.NamedChild(i)
			if child.Kind() == "break_statement" && n.Kind() != "compound_statement" {
				break
			}
			state = state.then(r.branchWrites(child, name, depth+1, value))
			if state.exits {
				break
			}
		}
		return state
	case "if_statement", "try_statement":
		combined := r.branchWrites(n.ChildByFieldName("body"), name, depth+1, value)
		complete := n.Kind() == "try_statement"
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			switch c.Kind() {
			case "else_if_clause", "else_clause", "catch_clause":
				if c.Kind() == "else_clause" {
					complete = true
				}
				combined = combined.join(r.branchWrites(c.ChildByFieldName("body"), name, depth+1, value))
			case "finally_clause":
				combined = combined.then(r.branchWrites(c.ChildByFieldName("body"), name, depth+1, value))
			}
		}
		if !complete {
			combined = combined.join(branchValue{})
		}
		return combined
	case "switch_statement":
		body := n.ChildByFieldName("body")
		if body == nil {
			return branchValue{}
		}
		combined := branchValue{exits: true}
		complete := false
		var tail branchValue
		for i := body.NamedChildCount(); i > 0; i-- {
			c := body.NamedChild(i - 1)
			if c.Kind() == "comment" {
				continue
			}
			if c.Kind() == "default_statement" {
				complete = true
			}
			state := r.branchWrites(c, name, depth+1, value)
			last := expressionChild(c)
			if last == nil || last.Kind() != "break_statement" {
				state = state.then(tail)
			}
			combined = combined.join(state)
			tail = state
		}
		if !complete {
			combined = combined.join(branchValue{})
		}
		return combined
	}
	return branchValue{}
}
