package analysis

import (
	"bytes"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

// A path maps handles to immutable cells. Forking copies just the handles.
// A write replaces the cell of every handle sharing it on this path only.
type aliasValue struct {
	node  *tree_sitter.Node
	unset bool
	call  *callWrite
}
type aliasPath map[string]aliasValue

func (p aliasPath) write(key string, v aliasValue) {
	if old, ok := p[key]; ok {
		for k, c := range p {
			if c == old {
				p[k] = v
			}
		}
	}
	p[key] = v
}

type aliasFlow struct {
	r             *typeResolver
	names         map[string]bool
	jump          *aliasJump
	depth, budget int
}

// Restrict branching to bindings connected to the requested local, so
// unrelated ifs cannot multiply the number of possible alias states.
func (r *typeResolver) branchAliases(block, before *tree_sitter.Node, name string, depth int) (string, bool) {
	if depth > 40 || r.remaining <= 0 {
		return "", false
	}
	f := aliasFlow{r: r, names: map[string]bool{name: true}, depth: depth, budget: 256}
	limit := before.StartByte()
	if loopStatement(before) {
		limit = before.EndByte()
	}
	var edges [][2]string
	var scan func(*tree_sitter.Node, int)
	scan = func(n *tree_sitter.Node, d int) {
		if n == nil || d > 32 || n.StartByte() >= limit || isCallable(n) || len(edges) > 64 {
			return
		}
		if n.Kind() == "reference_assignment_expression" {
			left, right := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			if left != nil && right != nil {
				edges = append(edges, [2]string{r.location(left), r.location(right)})
			}
			return
		}
		if !bytes.Contains(r.src[n.StartByte():n.EndByte()], []byte("&")) {
			return
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			scan(n.NamedChild(i), d+1)
		}
	}
	scan(block, 0)
	if len(edges) > 64 {
		return "", false
	}
	for changed := true; changed; {
		changed = false
		for _, e := range edges {
			a, b := e[0], e[1]
			if a != "" && b != "" && f.names[a] != f.names[b] {
				f.names[a] = true
				f.names[b] = true
				changed = true
			}
		}
	}
	if len(f.names) < 2 {
		return "", false
	}
	paths := []aliasPath{{}}
	branched := false
	for i := uint(0); i < block.NamedChildCount(); i++ {
		n := block.NamedChild(i)
		if n.StartByte() >= before.StartByte() {
			break
		}
		if !f.relevant(n) {
			continue
		}
		switch n.Kind() {
		case "if_statement", "switch_statement", "try_statement", "foreach_statement", "for_statement", "while_statement", "do_statement":
			branched = true
		}
		paths = f.step(n, paths, 0)
		if f.budget <= 0 || len(paths) == 0 || len(paths) > 16 {
			return "", false
		}
	}
	if loopStatement(before) && f.relevant(before) {
		paths = f.loop(before, paths, 0, true)
		if f.budget <= 0 || len(paths) == 0 {
			return "", true
		}
		branched = true
	}
	if !branched {
		return "", false
	}
	var types []string
	seen := map[aliasValue]bool{}
	for _, p := range paths {
		v, ok := p[name]
		if !ok {
			if fn := block.Parent(); fn != nil && isCallable(fn) {
				types = append(types, r.parameter(fn.ChildByFieldName("parameters"), name, depth+1))
				continue
			}
			return "", true
		}
		if seen[v] {
			continue
		}
		seen[v] = true
		var typ string
		switch {
		case v.unset:
			return "", true
		case v.call != nil:
			typ = r.outputType(*v.call, depth+1)
		case v.node.Kind() == "assignment_expression":
			typ = r.assignmentType(v.node, name, depth+1)
		case v.node.Kind() == "variable_name" || v.node.Kind() == "subscript_expression":
			typ = r.expression(v.node, depth+1)
		}
		types = append(types, typ)
	}
	return index.MergeTypes(types...), true
}

func (f *aliasFlow) relevant(n *tree_sitter.Node) bool {
	src := f.r.src[n.StartByte():n.EndByte()]
	if !bytes.ContainsAny(src, "=()") {
		return false
	}
	for name := range f.names {
		if bytes.Contains(src, []byte(name)) {
			return true
		}
	}
	return false
}

func (f *aliasFlow) step(n *tree_sitter.Node, paths []aliasPath, d int) []aliasPath {
	if n == nil || len(paths) == 0 {
		return paths
	}
	f.budget--
	if f.budget <= 0 || d > 32 || len(paths) > 16 {
		f.budget = 0
		return nil
	}
	r := f.r
	switch n.Kind() {
	case "compound_statement", "case_statement", "default_statement":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			c := n.NamedChild(i)
			paths = f.step(c, paths, d+1)
			if len(paths) == 0 {
				break
			}
		}
	case "if_statement", "try_statement", "switch_statement":
		var next []aliasPath
		fork := func(body *tree_sitter.Node) []aliasPath {
			return f.step(body, cloneBindings(paths), d+1)
		}
		join := func(arm []aliasPath) { next = f.add(next, arm) }
		body := n.ChildByFieldName("body")
		if body == nil {
			return paths
		}
		complete := n.Kind() == "try_statement"
		if n.Kind() == "switch_statement" {
			target := &aliasJump{outer: f.jump}
			f.jump = target
			var tail []aliasPath
			for i := uint(0); i < body.NamedChildCount(); i++ {
				c := body.NamedChild(i)
				if c.Kind() == "comment" {
					continue
				}
				if c.Kind() == "default_statement" {
					complete = true
				}
				tail = f.step(c, f.add(tail, cloneBindings(paths)), d+1)
			}
			join(tail)
			join(target.breaks)
			join(target.continues)
			f.jump = target.outer
		} else {
			join(fork(body))
			for i := uint(0); i < n.NamedChildCount(); i++ {
				c := n.NamedChild(i)
				switch c.Kind() {
				case "else_if_clause", "else_clause", "catch_clause":
					if c.Kind() == "else_clause" {
						complete = true
					}
					join(fork(c.ChildByFieldName("body")))
				case "finally_clause":
					next = f.step(c.ChildByFieldName("body"), next, d+1)
				}
			}
		}
		if !complete {
			join(paths)
		}
		return next
	case "unset_statement":
		for i := uint(0); i < n.NamedChildCount(); i++ {
			k := r.location(n.NamedChild(i))
			for _, p := range paths {
				p[k] = aliasValue{node: n.NamedChild(i), unset: true}
			}
		}
	case "expression_statement":
		if terminates(n, r.src) {
			return nil
		}
		a := n.NamedChild(0)
		if a == nil {
			return paths
		}
		for _, w := range r.callWrites(a, "$", f.depth) {
			if k := r.location(w.arg); f.names[k] {
				for _, p := range paths {
					p.write(k, aliasValue{call: &w})
				}
			}
		}
		if a.Kind() != "assignment_expression" && a.Kind() != "reference_assignment_expression" && a.Kind() != "augmented_assignment_expression" {
			return paths
		}
		left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if left == nil || right == nil {
			return paths
		}
		k := r.location(left)
		if !f.names[k] {
			return paths
		}
		if a.Kind() == "reference_assignment_expression" {
			target := r.location(right)
			for _, p := range paths {
				v, ok := p[target]
				if !ok {
					v = aliasValue{node: right}
					if target != "" {
						p[target] = v
					}
				}
				p[k] = v
			}
		} else {
			for _, p := range paths {
				p.write(k, aliasValue{node: a})
			}
		}
	case "return_statement", "throw_expression", "exit_statement":
		return nil
	case "break_statement", "continue_statement":
		f.jumpTo(n, paths)
		return nil
	case "foreach_statement", "for_statement", "while_statement", "do_statement":
		return f.loop(n, paths, d+1, false)
	}
	return paths
}
