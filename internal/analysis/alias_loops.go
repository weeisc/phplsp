package analysis

import (
	"maps"
	"slices"
	"strconv"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

type aliasJump struct {
	outer             *aliasJump
	breaks, continues []aliasPath
}

// Tree-sitter may return different Go pointers to one syntax node on each
// iteration. Compare source identities as well as the sharing relationship.
func sameBindings(a, b aliasPath) bool {
	if len(a) != len(b) {
		return false
	}
	for name, x := range a {
		y, ok := b[name]
		if !ok || x.unset != y.unset {
			return false
		}
		if x.call != nil || y.call != nil {
			if x.call == nil || y.call == nil || x.call.arg.Id() != y.call.arg.Id() {
				return false
			}
		} else if x.node.Id() != y.node.Id() {
			return false
		}
		for k, other := range a {
			if (other == x) != (b[k] == y) {
				return false
			}
		}
	}
	return true
}

func (f *aliasFlow) add(paths []aliasPath, candidates []aliasPath) []aliasPath {
	for _, p := range candidates {
		if !slices.ContainsFunc(paths, func(q aliasPath) bool { return sameBindings(p, q) }) {
			if len(paths) >= 16 {
				f.budget = 0
				return nil
			}
			paths = append(paths, p)
		}
	}
	return paths
}

func cloneBindings(paths []aliasPath) []aliasPath {
	out := make([]aliasPath, len(paths))
	for i, p := range paths {
		out[i] = maps.Clone(p)
	}
	return out
}

// Visit only newly reachable bindings on each back edge. Entry is also an
// exit for a possibly empty loop. A do loop executes its body at least once.
func (f *aliasFlow) loop(n *tree_sitter.Node, entry []aliasPath, d int, inside bool) []aliasPath {
	target := &aliasJump{outer: f.jump}
	f.jump = target
	defer func() { f.jump = target.outer }()
	heads := entry
	var exits []aliasPath
	if n.Kind() != "do_statement" {
		exits = f.add(exits, entry)
	}
	pending := entry
	for pass := 0; pass < 5 && f.budget > 0; pass++ {
		target.continues = nil
		iteration := cloneBindings(pending)
		if n.Kind() == "foreach_statement" {
			if handle := foreachValue(n); handle != nil && handle.Parent().Kind() == "by_ref" {
				// Each element rebinds the handle, detaching any previous local.
				key := handle.Utf8Text(f.r.src)
				for _, p := range iteration {
					delete(p, key)
				}
			}
		}
		next := f.step(n.ChildByFieldName("body"), iteration, d+1)
		next = f.add(next, target.continues)
		exits = f.add(exits, next)
		size := len(heads)
		heads = f.add(heads, next)
		if f.budget <= 0 {
			return nil
		}
		if len(heads) == size {
			if inside {
				return heads
			}
			return f.add(exits, target.breaks)
		}
		pending = heads[size:]
	}
	f.budget = 0
	return nil
}

func (f *aliasFlow) jumpTo(n *tree_sitter.Node, paths []aliasPath) {
	level := 1
	if arg := expressionChild(n); arg != nil {
		level, _ = strconv.Atoi(arg.Utf8Text(f.r.src))
	}
	target := f.jump
	for ; level > 1 && target != nil; level-- {
		target = target.outer
	}
	if target == nil || level != 1 {
		f.budget = 0
		return
	}
	if n.Kind() == "break_statement" {
		target.breaks = f.add(target.breaks, paths)
	} else {
		target.continues = f.add(target.continues, paths)
	}
}
