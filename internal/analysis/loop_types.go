package analysis

import (
	"bytes"
	"strconv"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

func loopStatement(n *tree_sitter.Node) bool {
	switch n.Kind() {
	case "for_statement", "foreach_statement", "do_statement", "while_statement":
		return true
	}
	return false
}

// Most loops read many more variables than they write. Avoid walking a large
// body for each read. The AST below checks which variable is actually written.
func possibleLoopWrite(src []byte, name string) bool {
	needle := []byte(name)
	for len(needle) > 0 {
		i := bytes.Index(src, needle)
		if i < 0 {
			break
		}
		src = bytes.TrimLeft(src[i+len(needle):], " \t\r\n")
		if len(src) > 0 && (src[0] == '=' || bytes.HasPrefix(src, []byte("[]")) || len(src) > 1 && src[1] == '=') {
			return true
		}
	}
	return false
}

// Evaluate only dependencies actually read on a back edge. Separate the
// current variable from other loop variables so a = b; b = c can use the
// value of c from an earlier iteration without recursively scanning forever.
type loopFeedback struct {
	outer *loopFeedback
	id    uintptr
	name  string
	head  branchValue
	used  bool
}

func (r *typeResolver) loopValue(loop *tree_sitter.Node, name string, depth int, inside bool) branchValue {
	for f := r.loopInput; f != nil; f = f.outer {
		if f.id == loop.Id() && f.name == name {
			f.used = true
			return f.head
		}
	}
	if !r.loopRebind(loop, name) && !possibleLoopWrite(r.src[loop.StartByte():loop.EndByte()], name) {
		return branchValue{}
	}
	if depth >= 48 || r.remaining <= 0 {
		return branchValue{written: true}
	}
	input := loopFeedback{outer: r.loopInput, id: loop.Id(), name: name}
	r.loopInput = &input
	defer func() { r.loopInput = input.outer }()
	for pass := 0; pass < 5; pass++ {
		input.used = false
		head, out := r.loopStep(loop, name, depth, branchValue{}, nil)
		if !input.used || head == input.head {
			if inside {
				return head
			}
			return out
		}
		input.head = head
	}
	// A recursive container or an unstable chain cannot justify a concrete member.
	return branchValue{written: true}
}

func (r *typeResolver) loopRebind(loop *tree_sitter.Node, name string) bool {
	if loop.Kind() != "foreach_statement" {
		return false
	}
	target := foreachValue(loop)
	return target != nil && target.Utf8Text(r.src) == name
}

type jumpTarget struct {
	outer             *jumpTarget
	breaks, continues branchValue
}

func newJumpTarget(outer *jumpTarget) *jumpTarget {
	return &jumpTarget{outer: outer, breaks: branchValue{exits: true}, continues: branchValue{exits: true}}
}

func (r *typeResolver) loopStep(loop *tree_sitter.Node, name string, depth int, initial branchValue, outer *jumpTarget) (branchValue, branchValue) {
	assignment := func(n *tree_sitter.Node) branchValue {
		if n != nil && n.Kind() == "parenthesized_expression" {
			n = expressionChild(n)
		}
		if n != nil && n.Kind() == "assignment_expression" {
			if left := n.ChildByFieldName("left"); left != nil && left.Utf8Text(r.src) == name {
				return branchValue{written: true, typ: r.assignmentType(n, name, depth+1)}
			}
		}
		return branchValue{}
	}
	entry := initial.then(assignment(loop.ChildByFieldName("initialize")))
	condition := assignment(loop.ChildByFieldName("condition"))
	if condition.written && loop.Kind() != "do_statement" {
		entry = condition
	}
	target := newJumpTarget(outer)
	var walk func(*tree_sitter.Node, branchValue, int) branchValue
	walk = func(n *tree_sitter.Node, in branchValue, d int) branchValue {
		if n == nil || in.exits {
			return in
		}
		if d >= 48 || r.remaining <= 0 {
			return branchValue{written: true}
		}
		r.remaining--
		switch n.Kind() {
		case "break_statement", "continue_statement":
			dest := target
			if arg := expressionChild(n); arg != nil {
				levels, err := strconv.Atoi(arg.Utf8Text(r.src))
				if err != nil || levels <= 0 {
					return branchValue{written: true}
				}
				for ; levels > 1 && dest != nil; levels-- {
					dest = dest.outer
				}
			}
			if dest != nil {
				if n.Kind() == "break_statement" {
					dest.breaks = dest.breaks.join(in)
				} else {
					dest.continues = dest.continues.join(in)
				}
			}
			return branchValue{exits: true}
		case "while_statement", "for_statement", "do_statement", "foreach_statement":
			_, after := r.loopStep(n, name, d+1, in, target)
			return after
		case "switch_statement":
			block := n.ChildByFieldName("body")
			if block == nil {
				return in
			}
			target = newJumpTarget(target)
			fall := branchValue{exits: true}
			hasDefault := false
			for i := uint(0); i < block.NamedChildCount(); i++ {
				arm := block.NamedChild(i)
				if arm.Kind() == "comment" {
					continue
				}
				hasDefault = hasDefault || arm.Kind() == "default_statement"
				fall = walk(arm, fall.join(in), d+1)
			}
			if !hasDefault {
				fall = fall.join(in)
			}
			// PHP counts a switch as a level. A local continue leaves the switch.
			out := fall.join(target.breaks).join(target.continues)
			target = target.outer
			return out
		case "compound_statement", "case_statement", "default_statement":
			for i := uint(0); !in.exits && i < n.NamedChildCount(); i++ {
				in = walk(n.NamedChild(i), in, d+1)
			}
			return in
		case "if_statement":
			out := walk(n.ChildByFieldName("body"), in, d+1)
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				if c.Kind() == "else_if_clause" || c.Kind() == "else_clause" {
					out = out.join(walk(c.ChildByFieldName("body"), in, d+1))
					if c.Kind() == "else_clause" {
						return out
					}
				}
			}
			return out.join(in)
		}
		return in.then(r.branchValue(n, name, d+1))
	}
	start := entry
	if r.loopRebind(loop, name) {
		start = branchValue{written: true, typ: index.IterableElement(r.genericArgument(loop.NamedChild(0), depth+1))}
	}
	next := walk(loop.ChildByFieldName("body"), start, depth+1)
	next = next.join(target.continues).then(assignment(loop.ChildByFieldName("update"))).then(condition)
	head := entry.join(next)
	if loop.Kind() != "do_statement" {
		next = head
	}
	return head, next.join(target.breaks)
}

// A write through [] contributes a possible element without erasing earlier
// elements. Don't infer a type for an unknown or a multidimensional write.
func (r *typeResolver) appendedValue(left, assign *tree_sitter.Node, name string, depth int) branchValue {
	if left == nil || left.Kind() != "subscript_expression" || left.NamedChildCount() != 1 || left.NamedChild(0).Utf8Text(r.src) != name {
		return branchValue{}
	}
	item := r.genericArgument(assign.ChildByFieldName("right"), depth+1)
	if item == "" {
		return branchValue{written: true}
	}
	return branchValue{written: true, prior: true, typ: "array<" + item + ">"}
}
