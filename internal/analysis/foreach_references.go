package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

// foreach binds the value variable to a new element at each iteration.
// The binding survives normal exit and break, until unset or a rebind.
// Track one representative element, keeping skipped and stopped paths apart.
func (r *typeResolver) foreachOutput(loop, before *tree_sitter.Node, name string, depth int) (string, bool) {
	base := loop.NamedChild(0)
	if base == nil || base.Kind() != "variable_name" || base.Utf8Text(r.src) != name || depth > 40 || r.remaining <= 0 {
		return "", false
	}
	target := foreachValue(loop)
	if target == nil || target.Kind() != "variable_name" || target.Parent().Kind() != "by_ref" {
		return "", false
	}
	handle := target.Utf8Text(r.src)
	if !bytes.Contains(r.src[target.EndByte():before.StartByte()], []byte(handle)) {
		return "", false
	}
	original := r.expression(base, depth+1)
	fields := index.ShapeFields(original)
	item := index.CollectionElement(original)
	if len(fields) == 0 && (item == "" || !strings.HasPrefix(original, "array<")) {
		return "", false
	}

	// Only a literal with no intervening use proves iteration order. A
	// PHPDoc shape describes the fields but makes no order guarantee.
	ordered := false
	for prev := loop.PrevNamedSibling(); prev != nil; prev = prev.PrevNamedSibling() {
		if !bytes.Contains(r.src[prev.StartByte():prev.EndByte()], []byte(name)) {
			continue
		}
		if prev.Kind() == "expression_statement" {
			if a := prev.NamedChild(0); a != nil && a.Kind() == "assignment_expression" {
				left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
				ordered = left != nil && left.Utf8Text(r.src) == name && right != nil && right.Kind() == "array_creation_expression" && int(right.NamedChildCount()) == len(fields)
			}
		}
		break
	}
	jump := &aliasJump{}
	f := aliasFlow{r: r, names: map[string]bool{handle: true}, depth: depth, budget: 128, jump: jump}
	initial := aliasValue{node: target}
	paths := []aliasPath{{handle: initial, "element": initial}}
	paths = f.step(loop.ChildByFieldName("body"), paths, 0)
	paths = f.add(paths, jump.continues)
	// Apply subsequent writes only to the element at which iteration ended.
	last := cloneBindings(paths)
	stopped := jump.breaks
	for n := loop.NextNamedSibling(); n != nil && n.StartByte() < before.StartByte(); n = n.NextNamedSibling() {
		if !f.relevant(n) {
			continue
		}
		last = f.step(n, last, 0)
		stopped = f.step(n, stopped, 0)
	}
	if f.budget <= 0 {
		return "", true
	}
	value := func(states []aliasPath, previous string) string {
		var types []string
		for _, p := range states {
			v := p["element"]
			if v == initial {
				types = append(types, previous)
			} else if v.call != nil {
				types = append(types, r.outputType(*v.call, depth+1))
			} else if v.node.Kind() == "assignment_expression" {
				types = append(types, r.assignmentType(v.node, handle, depth+1))
			} else {
				return ""
			}
		}
		return index.MergeTypes(types...)
	}
	if len(fields) == 0 {
		all := f.add(last, paths)
		if len(stopped) > 0 {
			all = f.add(all, stopped)
			all = f.add(all, []aliasPath{{"element": initial}})
		}
		if t := value(all, item); t != "" {
			return "array<" + t + ">", true
		}
		return "", true
	}
	for i, field := range fields {
		var possible []aliasPath
		if !ordered || i == 0 || len(paths) > 0 {
			possible = f.add(possible, stopped)
		}
		if !ordered || i+1 == len(fields) {
			possible = f.add(possible, last)
		}
		if !ordered || i+1 < len(fields) {
			possible = f.add(possible, paths)
		}
		if len(stopped) > 0 && (!ordered || i > 0) {
			possible = append(possible, aliasPath{"element": initial})
		}
		if t := value(possible, field.Type); t != "" {
			fields[i].Type = t
		} else {
			fields[i].Type = "mixed"
		}
	}
	return index.ShapeType(fields), true
}
